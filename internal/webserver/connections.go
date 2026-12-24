package webserver

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bondrenai/TriageLab/internal/report"
	"github.com/bondrenai/TriageLab/internal/telemetry"
	"github.com/bondrenai/TriageLab/internal/ticketflow"
)

// A workspace keeps several ticket connections open at once. The registry
// file under .tickets is the durable record; the live entries hold the open
// flow for each record. A record without a live flow could not open at startup;
// ticketErrors holds the reason, and an edit or the next start retries it.
type ticketConn struct {
	id      string
	label   string
	flow    *ticketflow.Flow
	managed *managedTicket
}

var connectionIDPath = regexp.MustCompile(`^[0-9a-f]{8}$`)

func (s *Server) ticketRoot() string { return filepath.Join(s.directory, ".tickets") }

func (s *Server) ticketConnections() []*ticketConn {
	s.ticketMu.RLock()
	defer s.ticketMu.RUnlock()
	return append([]*ticketConn(nil), s.ticketConns...)
}

func (s *Server) ticketConnection(id string) *ticketConn {
	s.ticketMu.RLock()
	defer s.ticketMu.RUnlock()
	for _, conn := range s.ticketConns {
		if conn.id == id {
			return conn
		}
	}
	return nil
}

// replaceTicketConnection swaps the live entry for a connection id.
func (s *Server) replaceTicketConnection(id string, next *ticketConn) {
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	delete(s.ticketErrors, id)
	replaced := false
	for i, conn := range s.ticketConns {
		if conn.id == id {
			if next == nil {
				s.ticketConns = append(s.ticketConns[:i], s.ticketConns[i+1:]...)
			} else {
				s.ticketConns[i] = next
			}
			replaced = true
			break
		}
	}
	if !replaced && next != nil {
		s.ticketConns = append(s.ticketConns, next)
	}
}

// reportTicketError keeps the reason a saved connection has no live flow.
func (s *Server) reportTicketError(record ticketflow.Connection, err error) {
	message := s.connectionError(err, record.Config, record.Token)
	s.ticketMu.Lock()
	defer s.ticketMu.Unlock()
	if s.ticketErrors == nil {
		s.ticketErrors = map[string]string{}
	}
	s.ticketErrors[record.ID] = message
}

func (s *Server) ticketError(id string) string {
	s.ticketMu.RLock()
	defer s.ticketMu.RUnlock()
	return s.ticketErrors[id]
}

// SkippedTicketConnections describes each saved connection that could not
// open, for the operator who starts the workspace.
func (s *Server) SkippedTicketConnections() []string {
	s.ticketMu.RLock()
	defer s.ticketMu.RUnlock()
	var skipped []string
	for id, message := range s.ticketErrors {
		skipped = append(skipped, "Ticket connection "+id+" is not running: "+message)
	}
	slices.Sort(skipped)
	return skipped
}

// checkTokenEnv keeps the credentials this process uses itself from being sent
// to a ticket source. Reserved names are collected before serving starts.
func (s *Server) checkTokenEnv(config ticketflow.Config) error {
	if config.TokenEnv != "" && (config.TokenEnv == s.config.TokenEnv || slices.Contains(s.reservedEnv, config.TokenEnv)) {
		return errors.New("token_env names a credential of this workspace; give the ticket source its own variable")
	}
	return nil
}

var errManualDefault = errors.New("the default agent for ticket investigations must be separate from manual_agents")

// openTicketConnection validates a record, opens its flow with the standard
// run wiring, and registers any stored credential for redaction.
func (s *Server) openTicketConnection(record ticketflow.Connection) (*ticketConn, error) {
	if _, manual := s.config.ManualAgents[s.config.Agent]; manual {
		return nil, errManualDefault
	}
	if err := s.checkTokenEnv(record.Config); err != nil {
		return nil, err
	}
	config, err := record.Prepared()
	if err != nil {
		return nil, err
	}
	stateDir, err := ticketflow.ConnectionStateDir(s.ticketRoot(), record.ID)
	if err != nil {
		return nil, err
	}
	flow, err := ticketflow.Open(config, stateDir, s.config)
	if err != nil {
		return nil, err
	}
	flow.SecretSource = s.secretList
	flow.ResolveTarget = s.resolveTicketTarget
	if config.Policy.AutoRuns {
		flow.AutoLaunch = s.launchTicketAs("ticket policy")
	}
	s.addSecret(record.Token)
	return &ticketConn{id: record.ID, label: record.Label, flow: flow}, nil
}

// EnableTicketConnections opens every saved ticket connection. The optional
// bootstrap configurations seed an empty registry the first time the
// workspace starts; after that the registry is canonical and the workspace
// UI owns the connections. A connection that cannot open is skipped and
// reported; a registry or workspace configuration problem is an error.
func (s *Server) EnableTicketConnections(bootstrap []ticketflow.Config) (opened int, seeded bool, err error) {
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil {
		return 0, false, err
	}
	if len(records) == 0 && len(bootstrap) > 0 {
		for _, config := range bootstrap {
			id, idErr := ticketflow.NewConnectionID()
			if idErr != nil {
				return 0, false, idErr
			}
			records = append(records, ticketflow.Connection{ID: id, Config: config})
		}
		if err = ticketflow.SaveConnections(s.ticketRoot(), records); err != nil {
			return 0, false, err
		}
		seeded = true
	}
	for _, record := range records {
		conn, openErr := s.openTicketConnection(record)
		if errors.Is(openErr, errManualDefault) {
			// The workspace configuration is wrong, not this connection.
			return 0, seeded, openErr
		}
		if openErr != nil {
			s.reportTicketError(record, openErr)
			telemetry.Logger().Warn("ticket connection could not open", "connection", record.ID)
			continue
		}
		s.replaceTicketConnection(record.ID, conn)
		opened++
	}
	return opened, seeded, nil
}

// connectionStatus is the admin projection of a saved connection. The stored
// credential value never appears; only how the connection authorizes.
type connectionStatus struct {
	ID         string `json:"id"`
	Label      string `json:"label,omitempty"`
	Source     string `json:"source"`
	Account    string `json:"account"`
	Running    bool   `json:"running"`
	Connected  bool   `json:"connected"`
	ManagedBy  string `json:"managed_by,omitempty"`
	Error      string `json:"error,omitempty"`
	Credential struct {
		Mode string `json:"mode"`
		Env  string `json:"env,omitempty"`
	} `json:"credential"`
	Config ticketflow.Config       `json:"config"`
	OAuth  *ticketflow.OAuthStatus `json:"oauth,omitempty"`
}

type connectionInput struct {
	Label        string            `json:"label"`
	Config       ticketflow.Config `json:"config"`
	Token        *string           `json:"token"`
	ConfirmReset bool              `json:"confirm_reset"`
}

func (s *Server) connectionsRoute(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/tickets/connections")
	path = strings.Trim(path, "/")
	if path == "" {
		switch r.Method {
		case http.MethodGet:
			s.listConnections(w)
		case http.MethodPost:
			s.createConnection(w, r)
		default:
			fail(w, 405, "Method not allowed")
		}
		return
	}
	if path == "test" {
		if r.Method != http.MethodPost {
			fail(w, 405, "Method not allowed")
			return
		}
		input, ok := decodeConnectionInput(w, r, 32<<10)
		if !ok {
			return
		}
		s.testConnection(w, r, "new", input.Config, derefToken(input.Token))
		return
	}
	parts := strings.Split(path, "/")
	if !connectionIDPath.MatchString(parts[0]) {
		fail(w, 404, "Unknown ticket connection route")
		return
	}
	if s.gitopsOwns(parts[0]) {
		fail(w, http.StatusConflict, "This connection is managed by GitOps. Edit its Kubernetes resources.")
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodPut:
		s.updateConnection(w, r, parts[0])
	case len(parts) == 1 && r.Method == http.MethodDelete:
		s.deleteConnection(w, r, parts[0])
	case len(parts) == 2 && parts[1] == "test" && r.Method == http.MethodPost:
		s.testSavedConnection(w, r, parts[0])
	default:
		fail(w, 404, "Unknown ticket connection route")
	}
}

func (s *Server) listConnections(w http.ResponseWriter) {
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil {
		fail(w, 500, "Could not read the ticket connection registry")
		return
	}
	live := map[string]*ticketConn{}
	for _, conn := range s.ticketConnections() {
		live[conn.id] = conn
	}
	statuses := make([]connectionStatus, 0, len(records))
	for _, record := range records {
		status := connectionStatus{ID: record.ID, Label: record.Label, Source: record.Config.Provider(),
			Account: ticketflow.SourceAccount(record.Config), Config: record.Config,
			Running: false, Connected: false, Error: s.ticketError(record.ID)}
		status.Credential.Mode = record.CredentialMode()
		status.Credential.Env = record.Config.TokenEnv
		if conn, ok := live[record.ID]; ok {
			status.Running = true
			status.Connected = true
			if conn.flow.Provider() == "zendesk" {
				oauth := conn.flow.OAuthStatus()
				status.Connected = oauth.Connected
				status.OAuth = &oauth
			}
		}
		statuses = append(statuses, status)
	}
	statuses = append(statuses, s.gitopsStatuses()...)
	jsonResponse(w, 200, map[string]any{"connections": statuses})
}

func decodeConnectionInput(w http.ResponseWriter, r *http.Request, limit int64) (connectionInput, bool) {
	var input connectionInput
	if !decodeTicketInput(w, r, &input, limit) {
		return input, false
	}
	return input, true
}

func (s *Server) createConnection(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeConnectionInput(w, r, 32<<10)
	if !ok {
		return
	}
	id, err := ticketflow.NewConnectionID()
	if err != nil {
		fail(w, 500, "Could not allocate a ticket connection")
		return
	}
	record := ticketflow.Connection{ID: id, Label: input.Label, Config: input.Config, Token: derefToken(input.Token)}
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil {
		fail(w, 500, "Could not read the ticket connection registry")
		return
	}
	records = append(records, record)
	if _, err = record.Prepared(); err == nil {
		err = ticketflow.ValidateConnections(records)
	}
	if err != nil {
		fail(w, 400, s.connectionError(err, record.Config, record.Token))
		return
	}
	conn, err := s.openTicketConnection(record)
	if err != nil {
		s.removeTicketState(id)
		fail(w, 400, s.connectionError(err, record.Config, record.Token))
		return
	}
	if err := ticketflow.SaveConnections(s.ticketRoot(), records); err != nil {
		_ = conn.flow.Close()
		s.removeTicketState(id)
		fail(w, 500, "Could not save the ticket connection registry")
		return
	}
	s.replaceTicketConnection(id, conn)
	conn.flow.Start(s.ctx)
	s.recordAudit(actorFrom(r.Context()), "ticket.connection.create", id, "ok", record.Config.Provider())
	jsonResponse(w, 201, map[string]string{"id": id})
}

func (s *Server) updateConnection(w http.ResponseWriter, r *http.Request, id string) {
	input, ok := decodeConnectionInput(w, r, 32<<10)
	if !ok {
		return
	}
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil {
		fail(w, 500, "Could not read the ticket connection registry")
		return
	}
	position := -1
	for i, record := range records {
		if record.ID == id {
			position = i
			break
		}
	}
	if position < 0 {
		fail(w, 404, "Ticket connection not found")
		return
	}
	previous := records[position]
	if previous.Config.Provider() != input.Config.Provider() {
		fail(w, 400, "The ticket source of a connection cannot change. Remove it and add a new connection.")
		return
	}
	record := ticketflow.Connection{ID: id, Label: input.Label, Config: input.Config,
		Token: previous.Token}
	if input.Token != nil {
		record.Token = *input.Token
	} else if input.Config.TokenEnv != "" {
		record.Token = ""
	}
	config, err := record.Prepared()
	if err != nil {
		fail(w, 400, s.connectionError(err, record.Config, record.Token))
		return
	}
	if ticketflow.SourceAccount(record.Config) != ticketflow.SourceAccount(previous.Config) && !input.ConfirmReset {
		fail(w, 409, "Changing the account or repository resets this connection's tracked cases and procedure. Confirm the reset to continue.")
		return
	}
	if input.Token == nil && record.Token != "" && !sameTicketAccount(record.Config, previous.Config) {
		fail(w, 400, tokenAgain)
		return
	}
	// Refuse everything that can be checked while the live flow still runs.
	records[position] = record
	if err = ticketflow.ValidateConnections(records); err == nil {
		err = s.checkTokenEnv(record.Config)
	}
	if existing := s.ticketConnection(id); err == nil && existing != nil {
		err = existing.flow.CheckConfig(config)
	}
	if err == nil {
		err = s.swapTicketConnection(previous, record, records)
	}
	if err != nil {
		s.recordAudit(actorFrom(r.Context()), "ticket.connection.update", id, "error", record.Config.Provider())
		if errors.Is(err, errTicketRegistry) {
			fail(w, 500, err.Error())
			return
		}
		fail(w, 400, s.connectionError(err, record.Config, record.Token))
		return
	}
	s.recordAudit(actorFrom(r.Context()), "ticket.connection.update", id, "ok", record.Config.Provider())
	jsonResponse(w, 200, map[string]string{"id": id})
}

var errTicketRegistry = errors.New("Could not save the ticket connection registry")

// swapTicketConnection replaces a connection's live flow, state, and record
// together. A state directory admits one open flow, so the old flow closes
// first. On failure it reopens with its record and state unchanged.
func (s *Server) swapTicketConnection(previous, record ticketflow.Connection, records []ticketflow.Connection) (err error) {
	stateDir, err := ticketflow.ConnectionStateDir(s.ticketRoot(), record.ID)
	if err != nil {
		return err
	}
	existing := s.ticketConnection(record.ID)
	if existing != nil {
		_ = existing.flow.Close()
		s.replaceTicketConnection(record.ID, nil)
	}
	var conn *ticketConn
	retired := ""
	defer func() {
		if err == nil {
			return
		}
		if conn != nil {
			_ = conn.flow.Close()
		}
		if retired != "" {
			_ = os.RemoveAll(stateDir)
			_ = os.Rename(retired, stateDir)
		}
		if existing == nil {
			return
		}
		restored, openErr := s.openTicketConnection(previous)
		if openErr != nil {
			s.reportTicketError(previous, openErr)
			return
		}
		s.replaceTicketConnection(record.ID, restored)
		restored.flow.Start(s.ctx)
	}()
	if !sameTicketAccount(record.Config, previous.Config) {
		// Keep the old account's state until the new record is saved.
		if err := os.RemoveAll(stateDir + retiredState); err != nil {
			return errTicketRegistry
		}
		switch err := os.Rename(stateDir, stateDir+retiredState); {
		case err == nil:
			retired = stateDir + retiredState
		case !errors.Is(err, os.ErrNotExist):
			return errTicketRegistry
		}
	}
	if conn, err = s.openTicketConnection(record); err != nil {
		return err
	}
	if ticketflow.SaveConnections(s.ticketRoot(), records) != nil {
		return errTicketRegistry
	}
	if retired != "" {
		_ = os.RemoveAll(retired)
	}
	s.replaceTicketConnection(record.ID, conn)
	conn.flow.Start(s.ctx)
	return nil
}

const retiredState = ".reset"

func (s *Server) removeTicketState(id string) {
	if stateDir, err := ticketflow.ConnectionStateDir(s.ticketRoot(), id); err == nil {
		_ = os.RemoveAll(stateDir)
		_ = os.RemoveAll(stateDir + retiredState)
	}
}

const tokenAgain = "Enter the token again. A saved token is only used with the account it was saved for."

func sameTicketAccount(a, b ticketflow.Config) bool {
	return a.Provider() == b.Provider() && ticketflow.SourceAccount(a) == ticketflow.SourceAccount(b)
}

func (s *Server) deleteConnection(w http.ResponseWriter, r *http.Request, id string) {
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil {
		fail(w, 500, "Could not read the ticket connection registry")
		return
	}
	remaining := records[:0]
	found := false
	for _, record := range records {
		if record.ID == id {
			found = true
			continue
		}
		remaining = append(remaining, record)
	}
	if !found {
		fail(w, 404, "Ticket connection not found")
		return
	}
	if err := ticketflow.SaveConnections(s.ticketRoot(), remaining); err != nil {
		fail(w, 500, "Could not save the ticket connection registry")
		return
	}
	if existing := s.ticketConnection(id); existing != nil {
		_ = existing.flow.Close()
	}
	s.replaceTicketConnection(id, nil)
	s.removeTicketState(id)
	s.recordAudit(actorFrom(r.Context()), "ticket.connection.delete", id, "ok", "")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) connectionError(err error, config ticketflow.Config, token string) string {
	if errors.Is(err, ticketflow.ErrInvalidProcedure) {
		return "The saved procedures use a write, limit, namespace, or filter that these settings do not allow. " +
			"Keep the settings they need, or change the procedures first. If the connection is not running, remove it and add it again."
	}
	secrets := append(s.secretList(), token, os.Getenv(config.TokenEnv))
	detail, _ := report.Redacted(err.Error(), secrets...)
	return detail
}

func (s *Server) testConnection(w http.ResponseWriter, r *http.Request, id string, config ticketflow.Config, token string) {
	probe, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	err := s.checkTokenEnv(config)
	if err == nil {
		err = ticketflow.VerifySource(probe, config.WithToken(token))
	}
	// A test sends a credential, so the log names where it went.
	outcome, detail := "ok", "invalid settings"
	if err != nil {
		outcome = "error"
	}
	if _, invalid := (ticketflow.Connection{Config: config, Token: token}).Prepared(); invalid == nil {
		detail = config.Provider() + " " + ticketflow.SourceAccount(config)
	}
	s.recordAudit(actorFrom(r.Context()), "ticket.connection.test", id, outcome, detail)
	if err != nil {
		if probe.Err() != nil {
			fail(w, 504, "The source did not answer the connection test in time")
			return
		}
		jsonResponse(w, 200, map[string]any{"ok": false, "detail": s.connectionError(err, config, token)})
		return
	}
	if config.Provider() == "zendesk" {
		jsonResponse(w, 200, map[string]any{"ok": true, "detail": "Settings check out. Connect Zendesk through its authorization page after saving."})
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true})
}

func (s *Server) testSavedConnection(w http.ResponseWriter, r *http.Request, id string) {
	input, ok := decodeConnectionInput(w, r, 32<<10)
	if !ok {
		return
	}
	token := derefToken(input.Token)
	if input.Token == nil && input.Config.TokenEnv == "" {
		if records, err := ticketflow.LoadConnections(s.ticketRoot()); err == nil {
			for _, record := range records {
				if record.ID != id || record.Token == "" {
					continue
				}
				if !sameTicketAccount(record.Config, input.Config) {
					fail(w, 400, tokenAgain)
					return
				}
				token = record.Token
			}
		}
	}
	s.testConnection(w, r, id, input.Config, token)
}

func derefToken(token *string) string {
	if token == nil {
		return ""
	}
	return *token
}
