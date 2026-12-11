// Package webserver serves the private, single-user investigation workspace.
package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/bondrenai/TriageLab/internal/agent"
	"github.com/bondrenai/TriageLab/internal/auth"
	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/investigation"
	"github.com/bondrenai/TriageLab/internal/kagent"
	"github.com/bondrenai/TriageLab/internal/report"
	"github.com/bondrenai/TriageLab/internal/telemetry"
	"github.com/bondrenai/TriageLab/internal/ticketflow"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const maxReportBytes = 64 << 20

var runID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type runningCase struct {
	cancel   context.CancelFunc
	done     chan struct{}
	wake     chan struct{}
	progress []string
}

type queuedOperation struct {
	id        string
	config    investigation.Config
	tools     []string
	actor     string
	trigger   string
	message   string
	operation func(context.Context, *investigation.Investigator) error
}

func (c *runningCase) notify() {
	if c == nil || c.wake == nil {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Server runs one active investigation at a time and can hold a bounded FIFO
// queue when max_queued_runs is configured. Completed reports are read from disk.
type Server struct {
	ctx             context.Context
	config          investigation.Config
	backend         investigation.Backend
	secrets         []string
	directory       string
	reports         *os.Root
	assets          *os.Root
	mu              sync.Mutex
	activeID        string
	active          *runningCase
	queue           []*queuedOperation
	actionErrors    map[string]string
	closed          bool
	cleaning        *runCleanup
	cleanupFailure  map[string]string
	secretMu        sync.Mutex
	auditMu         sync.Mutex
	oauthMu         sync.Mutex
	oauthInitiators map[string]oauthInitiator
	repoMu          sync.Mutex
	repoClient      repositoryClient
	ticketMu        sync.RWMutex
	ticketConns     []*ticketConn
	gitops          *gitopsSync
	deployments     *kagent.DeploymentReader
	runDeployments  map[string]*kagent.DeploymentReader
	resourceWrites  bool
	auth            *gate
	mcp             *mcpAccess
	chat            chatGenerator
	chatClose       func()
	chatActive      *chatJob
	chatErrors      map[string]string
}

// secretList returns the current redaction list. Stored ticket credentials
// join it at runtime, so reads copy under the secrets lock, which never nests
// inside the workspace state lock.
func (s *Server) secretList() []string {
	s.secretMu.Lock()
	defer s.secretMu.Unlock()
	return append([]string(nil), s.secrets...)
}

func (s *Server) addSecret(value string) {
	if value == "" {
		return
	}
	s.secretMu.Lock()
	for _, existing := range s.secrets {
		if existing == value {
			s.secretMu.Unlock()
			return
		}
	}
	s.secrets = append(s.secrets, value)
	s.secretMu.Unlock()
}

// AddSecret registers a credential for runtime report and log redaction.
// Used when kagent tokens rotate from a token file.
func (s *Server) AddSecret(value string) {
	s.addSecret(value)
}

func (s *Server) queuePositionLocked(id string) int {
	for i, item := range s.queue {
		if item.id == id {
			return i + 1
		}
	}
	return 0
}

// cancelQueuedReport records that the investigator never started this run.
func (s *Server) cancelQueuedReport(id string) error {
	saved, err := s.readSavedReport(id)
	if err != nil {
		return err
	}
	if saved.Status != investigation.StatusQueued && saved.Status != investigation.StatusCanceled {
		return errors.New("run is no longer waiting to start")
	}
	if saved.Status == investigation.StatusQueued {
		saved.Status = investigation.StatusCanceled
		finished := time.Now().UTC()
		saved.FinishedAt = &finished
	}
	return report.Write(filepath.Join(s.directory, id), saved, s.secretList()...)
}

// New requires a built UI and a backend; it does not contact the model or cluster.
func New(ctx context.Context, config investigation.Config, directory, assets string, backend investigation.Backend, secrets ...string) (*Server, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if backend == nil {
		return nil, fmt.Errorf("an investigation backend is required")
	}
	assetRoot, err := os.OpenRoot(assets)
	if err != nil {
		return nil, fmt.Errorf("built UI not found at %s; run make build-ui: %w", assets, err)
	}
	index, err := assetRoot.Stat("index.html")
	if err != nil || !index.Mode().IsRegular() {
		assetRoot.Close()
		return nil, fmt.Errorf("built UI is missing index.html; run make build-ui")
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		assetRoot.Close()
		return nil, err
	}
	if err = os.MkdirAll(directory, 0o700); err != nil {
		assetRoot.Close()
		return nil, fmt.Errorf("create report directory: %w", err)
	}
	// The operator chooses the parent path. Resolve it once; individual report
	// entries below it must never be links.
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		assetRoot.Close()
		return nil, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		assetRoot.Close()
		return nil, err
	}
	return &Server{ctx: ctx, repoClient: coderepo.NewClient(), config: config, backend: backend, secrets: append([]string(nil), secrets...), directory: directory, reports: root, assets: assetRoot}, nil
}

// Close rejects new work, cancels the active investigation, and waits for its
// separate cleanup deadline before closing report handles.
func (s *Server) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	active := s.active
	if active != nil {
		active.cancel()
	}
	queued := s.queue
	s.queue = nil
	cleaning := s.cleaning
	if cleaning != nil {
		cleaning.cancel()
	}
	chat := s.chatActive
	if chat != nil {
		chat.cancel()
	}
	s.mu.Unlock()
	var queueErr error
	for _, item := range queued {
		if err := s.cancelQueuedReport(item.id); err != nil {
			queueErr = errors.Join(queueErr, fmt.Errorf("could not save cancellation of queued run %s: %w", item.id, err))
		}
	}
	if s.gitops != nil {
		s.gitops.cancel()
		select {
		case <-s.gitops.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if active != nil {
		select {
		case <-active.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if cleaning != nil {
		select {
		case <-cleaning.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if chat != nil {
		select {
		case <-chat.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if s.chatClose != nil {
		s.chatClose()
	}
	var ticketErr error
	for _, conn := range s.ticketConnections() {
		ticketErr = errors.Join(ticketErr, conn.flow.Close())
	}
	return errors.Join(queueErr, ticketErr, s.reports.Close(), s.assets.Close())
}

// Serve runs a loopback-only HTTP server and waits for investigation cleanup on shutdown.
func Serve(ctx context.Context, listen string, s *Server, out io.Writer) (resultErr error) {
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 100*time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, s.Close(cleanup))
	}()
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("listen address must include a loopback host and port")
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("the UI must listen on a loopback address; use an SSH tunnel for remote access")
	}
	if s.auth == nil {
		return fmt.Errorf("the UI requires sign-in; create a local account (triagelab user add) or configure an identity provider")
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	for _, conn := range s.ticketConnections() {
		if conn.managed == nil {
			conn.flow.Start(ctx)
		}
	}
	server := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	fmt.Fprintf(out, "TriageLab UI: http://%s\n", listener.Addr())
	telemetry.Logger().Info("server started", "addr", listener.Addr().String())
	select {
	case err = <-result:
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = server.Shutdown(shutdown)
		cancel()
		err = <-result
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	telemetry.Logger().Info("server stopped")
	return err
}

func allowedHost(hostport string) bool {
	host := hostport
	if parsed, _, err := net.SplitHostPort(hostport); err == nil {
		host = parsed
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, map[string]string{"error": message})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route := routePattern(r.URL.Path)
	recorder := &statusRecorder{ResponseWriter: w}
	w = recorder
	start := time.Now()
	var span trace.Span
	if strings.HasPrefix(route, "/api/") || strings.HasPrefix(route, "/oauth/") {
		var spanCtx context.Context
		spanCtx, span = tracer().Start(r.Context(), "http "+route, trace.WithAttributes(
			attribute.String("http.request.method", r.Method),
			attribute.String("route", route),
		))
		r = r.WithContext(spanCtx)
	}
	defer func() {
		status := recorder.statusCode()
		if span != nil {
			span.SetAttributes(attribute.Int("http.response.status_code", status))
			span.End()
		}
		loadHTTPInstruments().request(r.Method, route, status, time.Since(start).Seconds())
	}()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	// Monaco uses runtime styles for layout and syntax colors. Scripts and workers
	// remain same-origin; no inline script, eval, blob worker, or CDN is allowed.
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; worker-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if !allowedHost(r.Host) {
		fail(w, http.StatusForbidden, "Only a loopback host is allowed")
		return
	}
	if r.URL.Path == "/mcp" {
		s.serveMCP(w, r)
		return
	}
	// OAuth is a top-level navigation from Zendesk. The callback has its
	// own exact host, one-time state and browser cookie checks.
	if r.URL.Path == ticketflow.OAuthCallbackPath {
		s.zendeskCallback(w, r)
		return
	}
	if r.URL.Path == "/healthz" {
		healthRoute(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" || u.Host != r.Host || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			fail(w, http.StatusForbidden, "Cross-origin requests are not allowed")
			return
		}
	}
	// Top-level document navigations from an identity provider or Zendesk
	// OAuth redirect carry a cross-site or same-site Sec-Fetch-Site through
	// the callback and onto the landing document. The OIDC callback checks
	// one-time state against the browser cookie before exchanging the code.
	crossSiteNav := r.Method == http.MethodGet &&
		r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" &&
		(r.URL.Path == "/tickets" || r.URL.Path == "/api/auth/oidc/callback" || r.URL.Path == "/" || r.URL.Path == "/login")
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" && !crossSiteNav {
		fail(w, http.StatusForbidden, "Cross-origin requests are not allowed")
		return
	}
	// The OAuth endpoints authenticate the caller in the request itself, so
	// they need no session and no cross-site request marker.
	if r.URL.Path == auth.OAuthTokenPath || r.URL.Path == auth.OAuthRevocationPath {
		if s.auth == nil || s.auth.oauth == nil {
			fail(w, http.StatusServiceUnavailable, "API clients are not configured for this workspace")
			return
		}
		s.auth.oauth.ServeHTTP(w, r)
		return
	}
	// A Bearer token is a credential in the request itself, so a cross-site
	// page cannot supply one and the request marker that protects session
	// cookies is not needed. Session routes under /api/auth/ keep the marker.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !bearerRequest(r) &&
		r.Header.Get("X-TriageLab-Request") != "1" {
		fail(w, http.StatusForbidden, "Missing request header")
		return
	}
	// Sign-in routes manage their own credentials; account management below
	// /api/auth/admin/ still requires an admin session. Everything else under
	// /api/ requires an authenticated session with the route's minimum role.
	if strings.HasPrefix(r.URL.Path, "/api/auth/admin/") {
		if !s.authorize(w, r, auth.RoleAdmin) {
			return
		}
	}
	if s.authRoute(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if !s.authorize(w, r, requiredRole(r.Method, r.URL.Path)) {
			return
		}
	}
	switch r.URL.Path {
	case "/api/agents/status":
		s.deploymentStatus(w, r, "agents")
		return
	case "/api/sandboxes/status":
		s.deploymentStatus(w, r, "sandboxtemplates")
		return
	case "/api/models/status":
		s.deploymentStatus(w, r, "modelconfigs")
		return
	case "/api/mcp-servers/status":
		s.deploymentStatus(w, r, "remotemcpservers")
		return
	case "/api/egress-policies/status":
		s.deploymentStatus(w, r, "egresspolicies")
		return
	case "/api/agents/manifest":
		renderManifest(w, r, s.config.Namespace, agent.RenderWorkspaceDefinition)
		return
	case "/api/models/manifest":
		renderManifest(w, r, s.config.Namespace, agent.RenderModelDefinition)
		return
	case "/api/mcp-servers/manifest":
		renderManifest(w, r, s.config.Namespace, agent.RenderWorkspaceMCPServer)
		return
	case "/api/sandboxes/manifest":
		renderManifest(w, r, s.config.Namespace, agent.RenderSandboxTemplateDefinition)
		return
	case "/api/egress-policies/manifest":
		renderManifest(w, r, s.config.Namespace, agent.RenderEgressPolicyDefinition)
		return
	case "/api/agents/definition":
		resourceDefinition(s, w, r, "agents", agent.RenderWorkspaceDefinition, func(d agent.Definition) string { return d.Name })
		return
	case "/api/models/definition":
		resourceDefinition(s, w, r, "modelconfigs", agent.RenderModelDefinition, func(d agent.ModelDefinition) string { return d.Name })
		return
	case "/api/mcp-servers/definition":
		resourceDefinition(s, w, r, "remotemcpservers", agent.RenderWorkspaceMCPServer, func(d agent.WorkspaceMCPServer) string { return d.Name })
		return
	case "/api/sandboxes/definition":
		resourceDefinition(s, w, r, "sandboxtemplates", agent.RenderSandboxTemplateDefinition, func(d agent.SandboxTemplateDefinition) string { return d.Name })
		return
	case "/api/egress-policies/definition":
		resourceDefinition(s, w, r, "egresspolicies", agent.RenderEgressPolicyDefinition, func(d agent.EgressPolicyDefinition) string { return d.Name })
		return
	}
	if r.URL.Path == "/api/repositories" || strings.HasPrefix(r.URL.Path, "/api/repositories/") {
		s.repositoryRoute(w, r)
		return
	}
	if r.URL.Path == "/api/settings" && r.Method == http.MethodGet {
		jsonResponse(w, http.StatusOK, map[string]any{"agent": s.config.Agent, "sandbox_template": s.config.Template, "repository_template": s.config.RepositoryTemplate, "namespace": s.config.Namespace, "run_namespaces": s.runNamespaceNames(), "resource_writes": s.resourceWrites, "manual_agents": s.manualAgentNames(), "max_file_bytes": casefile.MaxFileBytes, "max_total_bytes": casefile.MaxTotalBytes, "max_files": casefile.MaxFiles, "max_description_bytes": casefile.MaxDescriptionBytes, "max_experiments": s.config.MaxExperiments, "timeout_seconds": s.config.InvestigationTimeout, "max_queued_runs": s.config.MaxQueuedRuns})
		return
	}
	if r.URL.Path == "/api/runs" {
		switch r.Method {
		case http.MethodGet:
			s.listRuns(w, r)
		case http.MethodPost:
			s.startRun(w, r)
		default:
			fail(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/runs/") {
		s.runRoute(w, r)
		return
	}
	if r.URL.Path == "/api/tickets" || strings.HasPrefix(r.URL.Path, "/api/tickets/") {
		s.ticketRoute(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		fail(w, http.StatusNotFound, "API route not found")
		return
	}
	s.static(w, r)
}

func openRegular(root *os.Root, name string) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		file.Close()
		return nil, fmt.Errorf("file changed while opening")
	}
	return file, nil
}

func (s *Server) reportRoot(id string) (*os.Root, error) {
	if !runID.MatchString(id) {
		return nil, fs.ErrNotExist
	}
	before, err := s.reports.Lstat(id)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, fs.ErrNotExist
	}
	root, err := s.reports.OpenRoot(id)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		root.Close()
		return nil, fs.ErrNotExist
	}
	return root, nil
}

// readReport returns the redacted copy served to the browser. Mutating
// operations must use readSavedReport so redaction is never written back.
func (s *Server) readReport(id string) (map[string]any, error) {
	content, err := s.readReportFile(id)
	if err != nil {
		return nil, err
	}
	return s.decodeReport(content, id)
}

func (s *Server) readReportFile(id string) ([]byte, error) {
	root, err := s.reportRoot(id)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openRegular(root, "report.json")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	content, err := io.ReadAll(io.LimitReader(f, maxReportBytes+1))
	if err != nil || len(content) > maxReportBytes {
		return nil, fmt.Errorf("cannot read report")
	}
	return content, nil
}

func decodeSaved(content []byte, id string) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var saved map[string]any
	if err := decoder.Decode(&saved); err != nil || saved == nil || saved["run_id"] != id {
		return nil, fmt.Errorf("invalid report")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("invalid report")
	}
	return saved, nil
}

func (s *Server) decodeReport(content []byte, id string) (map[string]any, error) {
	saved, err := decodeSaved(content, id)
	if err != nil {
		return nil, err
	}
	return report.Redact(saved, s.secretList()...).(map[string]any), nil
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	directory, err := s.reports.Open(".")
	if err != nil {
		fail(w, 500, "Could not read report history")
		return
	}
	defer directory.Close()
	entries, err := directory.ReadDir(-1)
	if err != nil {
		fail(w, 500, "Could not read report history")
		return
	}
	s.mu.Lock()
	activeID := s.activeID
	queuePositions := make(map[string]int, len(s.queue))
	for i, item := range s.queue {
		queuePositions[item.id] = i + 1
	}
	failedActions := make(map[string]bool, len(s.actionErrors))
	for id := range s.actionErrors {
		failedActions[id] = true
	}
	s.mu.Unlock()
	runs := []runSummary{}
	for _, entry := range entries {
		if !entry.IsDir() || !runID.MatchString(entry.Name()) {
			continue
		}
		saved, err := s.readReport(entry.Name())
		if err != nil {
			continue
		}
		// A client without read scope sees only the runs it started.
		if grant, client := clientFrom(r.Context()); client && !grant.Allows(auth.ScopeRead) &&
			saved["started_by"] != auth.ClientActor(grant.ClientID) {
			continue
		}
		s.projectLifecycle(entry.Name(), saved, entry.Name() == activeID)
		runs = append(runs, summarizeRun(entry.Name(), saved, entry.Name() == activeID, queuePositions[entry.Name()], failedActions[entry.Name()]))
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].StartedAt > runs[j].StartedAt })
	jsonResponse(w, 200, map[string]any{"runs": runs})
}

func (s *Server) runRoute(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/")
	// Every run directory is joined from this exact value, so the allow-list
	// check governs the variable that is used, not a separate read of it.
	id := parts[0]
	if len(parts) > 2 || !runID.MatchString(id) {
		fail(w, 404, "Run not found")
		return
	}
	if len(parts) == 2 && parts[1] == "chat" {
		s.chatRoute(w, r, id)
		return
	}
	if len(parts) == 2 && r.Method == http.MethodPost {
		switch parts[1] {
		case "pause":
			s.pauseRun(w, r, id)
			return
		case "steer":
			s.steerRun(w, r, id)
			return
		case "resume", "close":
			s.continueRun(w, r, id, parts[1])
			return
		}
	}
	if len(parts) == 2 && parts[1] == "ticket-note" && r.Method == http.MethodPost {
		s.postTicketNote(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "cleanup" && r.Method == http.MethodPost {
		s.startCleanup(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost {
		s.mu.Lock()
		if s.activeID == id && s.active != nil {
			if r.URL.Query().Get("queued") == "true" {
				s.mu.Unlock()
				fail(w, http.StatusConflict, "This investigation has already started")
				return
			}
			s.active.cancel()
			s.mu.Unlock()
			s.recordAudit(actorFrom(r.Context()), "run.cancel", id, "accepted", "")
			jsonResponse(w, 202, map[string]string{"id": id})
			return
		}
		if pos := s.queuePositionLocked(id); pos > 0 {
			s.queue = slices.Delete(s.queue, pos-1, pos)
			err := s.cancelQueuedReport(id)
			s.mu.Unlock()
			if err != nil {
				s.recordAudit(actorFrom(r.Context()), "run.cancel", id, "failed", "could not save queued cancellation")
				fail(w, http.StatusInternalServerError, "The run was removed from the queue, but its cancellation could not be saved")
				return
			}
			s.recordAudit(actorFrom(r.Context()), "run.cancel", id, "accepted", "queued")
			jsonResponse(w, 202, map[string]string{"id": id})
			return
		}
		s.mu.Unlock()
		fail(w, 409, "This investigation is not active")
		return
	}
	if r.Method != http.MethodGet {
		fail(w, 405, "Method not allowed")
		return
	}
	if len(parts) == 2 {
		if parts[1] != "report.json" && parts[1] != "report.md" {
			fail(w, 404, "Report not found")
			return
		}
		s.download(w, r, id, parts[1])
		return
	}
	saved, err := s.readReport(id)
	if err != nil {
		fail(w, 404, "Report not found or unreadable")
		return
	}
	s.mu.Lock()
	saved["active"] = s.activeID == id
	queuePos := s.queuePositionLocked(id)
	if queuePos > 0 {
		saved["queued"] = true
		saved["queue_position"] = queuePos
	}
	saved["cleanup_running"] = s.cleaning != nil && s.cleaning.id == id
	if message := s.cleanupFailure[id]; message != "" {
		saved["cleanup_error"] = message
	}
	saved["progress"] = []string{}
	delete(saved, "action_error")
	if message := s.actionErrors[id]; message != "" {
		saved["action_error"] = message
	}
	if s.activeID == id && s.active != nil {
		saved["progress"] = append([]string{}, s.active.progress...)
	} else if queuePos > 0 {
		saved["progress"] = []string{fmt.Sprintf("Queued for execution (position %d)", queuePos)}
	}
	s.mu.Unlock()
	s.projectLifecycle(id, saved, saved["active"] == true)
	if saved["active"] == false && saved["queued"] != true {
		for _, conn := range s.ticketConnections() {
			if note := conn.flow.NotePreview(id, saved); note != nil {
				saved["ticket_note"] = note
				break
			}
		}
	}
	jsonResponse(w, 200, saved)
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, id, name string) {
	root, err := s.reportRoot(id)
	if err != nil {
		fail(w, 404, "Report not found")
		return
	}
	defer root.Close()
	file, err := openRegular(root, name)
	if err != nil {
		fail(w, 404, "Report not found")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > maxReportBytes {
		fail(w, 500, "Report is too large to download")
		return
	}
	content, err := io.ReadAll(io.LimitReader(file, maxReportBytes+1))
	if err != nil || len(content) > maxReportBytes {
		fail(w, 500, "Could not read report for download")
		return
	}
	// Reapply the current server's secret filter to historical files too. JSON
	// is decoded with UseNumber so redaction does not round canonical values.
	if name == "report.json" {
		saved, decodeErr := s.decodeReport(content, id)
		if decodeErr != nil {
			fail(w, 404, "Report not found or unreadable")
			return
		}
		content, err = json.MarshalIndent(saved, "", "  ")
		if err != nil {
			fail(w, 500, "Could not encode report for download")
			return
		}
		content = append(content, '\n')
		w.Header().Set("Content-Type", "application/json")
	} else {
		content = []byte(report.Redact(string(content), s.secretList()...).(string))
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="triagelab-%s-%s"`, id, name))
	// The response also depends on current secrets, not only the file's mtime.
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
}

// safeUploadName reports whether a multipart filename may become an
// attachment inventory path and a file below the temporary upload directory.
// fs.ValidPath is the stricter inventory rule; filepath.IsLocal restates the
// containment rule for the file write in the form static analysis recognizes.
func safeUploadName(name string) bool {
	return name != "." && fs.ValidPath(name) && filepath.IsLocal(name) &&
		!strings.Contains(name, `\`) && strings.IndexFunc(name, unicode.IsControl) < 0 && len(name) <= 512 && strings.Count(name, "/") < 16
}

func (s *Server) ingestUpload(w http.ResponseWriter, r *http.Request) (casefile.Case, error) {
	return s.ingestRunUpload(w, r, nil)
}

func (s *Server) ingestRunUpload(w http.ResponseWriter, r *http.Request, selections *[]coderepo.Selection) (casefile.Case, error) {
	// Multipart headers count towards this limit as well as bounded file bodies.
	r.Body = http.MaxBytesReader(w, r.Body, casefile.MaxTotalBytes+casefile.MaxDescriptionBytes+(128<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return casefile.Case{}, fmt.Errorf("Use a multipart form with a description and optional files")
	}
	temp, err := os.MkdirTemp(s.directory, ".upload-")
	if err != nil {
		return casefile.Case{}, fmt.Errorf("Cannot prepare attachments")
	}
	defer os.RemoveAll(temp)
	seen := map[string]bool{}
	description := ""
	hasDescription := false
	total := 0
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return casefile.Case{}, fmt.Errorf("Could not read upload or upload exceeds the size limit")
		}
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			part.Close()
			return casefile.Case{}, fmt.Errorf("Invalid attachment header")
		}
		if params["name"] == "repositories" && params["filename"] == "" && selections != nil {
			body, readErr := io.ReadAll(io.LimitReader(part, (32<<10)+1))
			part.Close()
			d := json.NewDecoder(bytes.NewReader(body))
			d.DisallowUnknownFields()
			if *selections != nil || readErr != nil || len(body) > 32<<10 || d.Decode(selections) != nil || *selections == nil || len(*selections) > coderepo.MaxSelections || d.Decode(new(any)) != io.EOF {
				return casefile.Case{}, errors.New("invalid or duplicate repository selection")
			}
			continue
		}
		if params["name"] == "description" && params["filename"] == "" {
			content, readErr := io.ReadAll(io.LimitReader(part, casefile.MaxDescriptionBytes+1))
			part.Close()
			if hasDescription || readErr != nil || len(content) > casefile.MaxDescriptionBytes {
				return casefile.Case{}, fmt.Errorf("Description is duplicated or exceeds 64 KiB")
			}
			description = string(content)
			hasDescription = true
			continue
		}
		name := params["filename"]
		if params["name"] != "files" || !safeUploadName(name) {
			part.Close()
			return casefile.Case{}, fmt.Errorf("Unsafe attachment path or unexpected form field")
		}
		if seen[name] || len(seen) >= casefile.MaxFiles {
			part.Close()
			return casefile.Case{}, fmt.Errorf("Duplicate attachment path or more than 64 files")
		}
		content, readErr := io.ReadAll(io.LimitReader(part, casefile.MaxFileBytes+1))
		part.Close()
		total += len(content)
		if readErr != nil || len(content) > casefile.MaxFileBytes || total > casefile.MaxTotalBytes {
			return casefile.Case{}, fmt.Errorf("Attachments exceed 1 MiB per file or 4 MiB total")
		}
		destination := filepath.Join(temp, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return casefile.Case{}, fmt.Errorf("Conflicting attachment paths")
		}
		if err = os.WriteFile(destination, content, 0o600); err != nil {
			return casefile.Case{}, fmt.Errorf("Could not save attachment")
		}
		seen[name] = true
	}
	c, err := casefile.Ingest(description, temp, nil, nil)
	if err != nil {
		return casefile.Case{}, err
	}
	if len(c.Attachments) != len(seen) {
		return casefile.Case{}, fmt.Errorf("Attachments inside ignored build or dependency directories are not accepted")
	}
	c.Source = map[string]any{"kind": "upload"}
	c.Environment = map[string]any{}
	return c, nil
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	busy, closed := s.active != nil && len(s.queue) >= s.config.MaxQueuedRuns, s.closed
	s.mu.Unlock()
	if closed {
		fail(w, 503, "The workspace is shutting down")
		return
	}
	if busy {
		s.writeLaunchError(w, ticketflow.ErrBusy)
		return
	}
	var namespace string
	if values := r.Header.Values("X-TriageLab-Namespace"); len(values) > 0 {
		if len(values) != 1 || values[0] == "" {
			fail(w, http.StatusBadRequest, "Choose exactly one run namespace")
			return
		}
		namespace = values[0]
		if !s.config.AllowsNamespace(namespace) {
			fail(w, http.StatusBadRequest, "Choose a namespace configured for this workspace")
			return
		}
	}
	if namespace == "" {
		namespace = s.config.Namespace
	}
	var name string
	if names := r.Header.Values("X-TriageLab-Agent"); len(names) > 0 {
		if len(names) != 1 || names[0] == "" {
			fail(w, http.StatusBadRequest, "Choose exactly one configured agent")
			return
		}
		name = names[0]
	}
	config, extraTools, err := s.selectInvestigator(r.Context(), name, namespace)
	if err != nil {
		switch {
		case errors.Is(err, kagent.ErrAgentNotReady):
			fail(w, http.StatusConflict, err.Error())
		case errors.Is(err, kagent.ErrResourceNotFound):
			fail(w, http.StatusBadRequest, "Choose a saved agent or an agent configured for manual investigations.")
		default:
			fail(w, http.StatusBadRequest, "Could not verify the selected agent. Check the agent picker or Deployment status.")
		}
		return
	}
	var sandbox string
	if sandboxes := r.Header.Values("X-TriageLab-Sandbox"); len(sandboxes) > 0 {
		if len(sandboxes) != 1 || sandboxes[0] == "" {
			fail(w, http.StatusBadRequest, "Choose exactly one sandbox template")
			return
		}
		sandbox = sandboxes[0]
	}
	config.Namespace = namespace
	// The allowlist is workspace launch policy, not a run setting; keeping it
	// out of the saved config lets runs resume across allowlist edits.
	config.RunNamespaces = nil
	var selections []coderepo.Selection
	c, err := s.ingestRunUpload(w, r, &selections)
	if err != nil {
		fail(w, 400, fmt.Sprint(report.Redact(err.Error(), s.secretList()...)))
		return
	}
	if r.Context().Err() != nil {
		return
	}
	actor := actorFrom(r.Context())
	trigger := "ui"
	if _, client := clientFrom(r.Context()); client {
		trigger = "api"
	} else if actor.Via == "mcp" {
		trigger = "mcp"
	}
	if len(selections) > 0 && trigger != "ui" {
		fail(w, http.StatusForbidden, "Repository selection requires an interactive workspace account")
		return
	}
	if len(selections) > 0 && sandbox != "" && sandbox != config.RepositoryTemplate {
		fail(w, 400, "Select the repository search sandbox for repository-enabled runs")
		return
	}
	if len(selections) == 0 {
		config.Template, err = s.selectSandbox(r.Context(), sandbox, namespace)
		if err != nil {
			switch {
			case errors.Is(err, errSandboxForbidden):
				fail(w, http.StatusForbidden, err.Error())
			case errors.Is(err, kagent.ErrResourceNotFound):
				fail(w, http.StatusBadRequest, "Choose a saved sandbox template or the workspace default.")
			default:
				fail(w, http.StatusBadRequest, "Could not verify the selected sandbox template. Check the sandbox picker or Deployment status.")
			}
			return
		}
	}
	plan, err := investigation.SelectRepositories(&c, &config, s.directory, selections, s.repoClient)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err := s.launchRun(c, nil, config, extraTools, actor.Username, trigger, plan); err != nil {
		s.writeLaunchError(w, err)
		return
	}
	jsonResponse(w, 202, map[string]string{"id": c.ID})
}

var errWorkspaceClosed = errors.New("the workspace is shutting down")
var errRunStore = errors.New("could not save the initial report")

func (s *Server) writeLaunchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ticketflow.ErrBusy):
		if s.config.MaxQueuedRuns > 0 {
			fail(w, 409, "The investigation queue is full")
		} else {
			fail(w, 409, "An investigation is already running")
		}
	case errors.Is(err, errWorkspaceClosed):
		fail(w, 503, err.Error())
	default:
		fail(w, 500, "Could not save the initial report")
	}
}

func (s *Server) launchTicketAs(actor string) ticketflow.Launch {
	return func(c casefile.Case, target ticketflow.RunTarget, reserve func() error) error {
		config := s.config
		config.Agent, config.Template = target.Agent, target.Sandbox
		if target.Namespace != "" {
			config.Namespace = target.Namespace
		}
		config.RunNamespaces = nil
		return s.launchRun(c, reserve, config, target.Tools, actor, "ticket", nil)
	}
}

func (s *Server) launchRun(c casefile.Case, reserve func() error, config investigation.Config, extraTools []string, actor, trigger string, plan *investigation.RepositoryPlan) error {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return errWorkspaceClosed
	}
	if s.active != nil && len(s.queue) >= s.config.MaxQueuedRuns {
		s.mu.Unlock()
		return ticketflow.ErrBusy
	}
	dir := filepath.Join(s.directory, c.ID)
	if err := s.reports.Mkdir(c.ID, 0o700); err != nil {
		s.mu.Unlock()
		return errRunStore
	}
	queued := investigation.QueuedReport(c, config)
	queued.StartedBy = actor
	if err := report.Write(dir, queued, s.secretList()...); err != nil {
		_ = s.reports.RemoveAll(c.ID)
		s.mu.Unlock()
		return errRunStore
	}
	if reserve != nil {
		if err := reserve(); err != nil {
			// Keep the report if the durable ticket reservation was uncertain.
			s.mu.Unlock()
			return err
		}
	}
	op := func(ctx context.Context, runner *investigation.Investigator) error {
		runner.RepositoryPlan = plan
		_, err := runner.Run(ctx, c, dir)
		return err
	}
	if s.active == nil {
		s.startOperationLocked(c.ID, config, extraTools, actor, trigger, "Investigation queued", op)
		s.mu.Unlock()
		s.recordAudit(auth.Identity{Username: actor, Via: trigger}, "run.start", c.ID, "accepted", "")
		return nil
	}
	s.queue = append(s.queue, &queuedOperation{
		id:        c.ID,
		config:    config,
		tools:     append([]string(nil), extraTools...),
		actor:     actor,
		trigger:   trigger,
		message:   "Investigation queued",
		operation: op,
	})
	pos := len(s.queue)
	s.mu.Unlock()
	s.recordAudit(auth.Identity{Username: actor, Via: trigger}, "run.queue", c.ID, "accepted", fmt.Sprintf("position=%d", pos))
	return nil
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		fail(w, 405, "Method not allowed")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if !fs.ValidPath(name) || strings.Contains(name, `\`) {
		http.NotFound(w, r)
		return
	}
	file, err := s.assets.Open(name)
	if errors.Is(err, fs.ErrNotExist) && path.Ext(name) == "" {
		name = "index.html"
		file, err = s.assets.Open(name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, name, info.ModTime(), file)
}
