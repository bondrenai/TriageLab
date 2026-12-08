// Package kagent implements the pinned public kagent MCP contract. It does not
// execute commands locally or implement an agent or sandbox backend.
package kagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	Version            = "v1.0.0+bondrenai.048e1016"
	ControllerRevision = "048e1016d50b209dba01065d0d10dfd80b78fb41"
	MCPVersion         = "2026-07-28"
	tasksExtension     = "io.modelcontextprotocol/tasks"
	maxResponseBytes   = 12 << 20
	maxTranscriptBytes = 16 << 20
	maxTokenFileBytes  = 64 << 10
)

// Error is an upstream failure. Mutations are never automatically retried.
type Error struct {
	Kind    string
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

func protocolError(message string) error { return &Error{Kind: "protocol", Message: message} }

// Client uses kagent's stateless MCP 2026-07-28 API, including metadata on every
// request. Plain HTTP is restricted to loopback port forwards unless the
// explicit AllowClusterHTTP option covers an in-cluster service endpoint. user
// is only an identity hint for development authentication, never an
// authentication token.
type Client struct {
	endpoint    string
	user        string
	token       string
	tokenFile   string
	onToken     func(string)
	tokenMu     sync.Mutex
	cachedToken string
	version     string
	http        *http.Client
}

// Option adjusts New.
type Option func(*options)

type options struct {
	allowClusterHTTP bool
	version          string
	tokenFile        string
	onToken          func(string)
}

// AllowClusterHTTP permits plain HTTP to in-cluster Kubernetes service
// endpoints (*.svc, *.svc.cluster.local). It exists for a dedicated
// single-user deployment whose pod network is the trust boundary.
func AllowClusterHTTP() Option {
	return func(o *options) { o.allowClusterHTTP = true }
}

// ClientVersion sets the TriageLab build version announced in MCP clientInfo.
// The composing command supplies it; without it the client announces "unknown".
func ClientVersion(version string) Option {
	return func(o *options) { o.version = version }
}

// TokenFile reloads the bearer token from path on demand, following symlinks
// (as used by Kubernetes projected ServiceAccount token volumes). When onToken
// is non-nil, it is called before a changed token is used so callers
// can register rotated credentials for redaction.
func TokenFile(path string, onToken func(string)) Option {
	return func(o *options) {
		o.tokenFile = path
		o.onToken = onToken
	}
}

// CheckEndpoint applies the endpoint policy shared by configuration validation
// and New: HTTP(S) without credentials, query, or fragment, and plain HTTP only
// on loopback or, when allowClusterHTTP is set, on in-cluster service names.
func CheckEndpoint(endpoint string, allowClusterHTTP bool) error {
	_, err := parseEndpoint(endpoint, allowClusterHTTP)
	return err
}

func parseEndpoint(endpoint string, allowClusterHTTP bool) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("kagent endpoint must be HTTP(S) without credentials, query, or fragment")
	}
	if u.Scheme == "https" {
		return u, nil
	}
	// IP-literal and public names stay excluded so the cluster opt-in cannot
	// hide a broader network exposure.
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "localhost" || host == "127.0.0.1" || host == "::1":
	case !allowClusterHTTP:
		return nil, fmt.Errorf("plain HTTP is allowed only on loopback; use a loopback port-forward or SSH tunnel, or allow_cluster_http inside a dedicated cluster")
	case !strings.HasSuffix(host, ".svc") && !strings.HasSuffix(host, ".svc.cluster.local"):
		return nil, fmt.Errorf("allow_cluster_http permits plain HTTP only on *.svc and *.svc.cluster.local service endpoints")
	}
	return u, nil
}

// New creates a bounded, TLS-verifying client. endpoint may be a controller base
// URL or its complete /mcp URL. Redirects and ambient HTTP proxies are disabled.
func New(endpoint, user, token string, timeout time.Duration, opts ...Option) (*Client, error) {
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}
	if o.version == "" {
		o.version = "unknown"
	}
	u, err := parseEndpoint(endpoint, o.allowClusterHTTP)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("HTTP timeout must be positive")
	}
	if user == "" || !printable(user, true) {
		return nil, fmt.Errorf("kagent user ID must be nonempty printable ASCII")
	}
	if token != "" && !printable(token, false) {
		return nil, fmt.Errorf("kagent token must not contain whitespace or controls")
	}
	endpoint = strings.TrimRight(endpoint, "/")
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/mcp") {
		endpoint += "/mcp"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &Client{
		endpoint:  endpoint,
		user:      user,
		token:     token,
		tokenFile: o.tokenFile,
		onToken:   o.onToken,
		version:   o.version,
		http: &http.Client{
			Timeout: timeout, Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if client.tokenFile != "" {
		if _, err := client.currentToken(); err != nil {
			return nil, err
		}
	}
	return client, nil
}

// currentToken returns the static bearer token or reloads it from tokenFile.
// Symlinks are followed so Kubernetes projected ServiceAccount token volumes
// rotate seamlessly without restarting the process.
func (c *Client) currentToken() (string, error) {
	if c.tokenFile == "" {
		return c.token, nil
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	info, err := os.Stat(c.tokenFile)
	if err != nil || !info.Mode().IsRegular() {
		return "", &Error{Kind: "auth", Message: "kagent token file must be a readable regular file"}
	}
	f, err := os.OpenFile(c.tokenFile, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", &Error{Kind: "auth", Message: "could not read kagent token file"}
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxTokenFileBytes {
		return "", &Error{Kind: "auth", Message: "kagent token file must be a regular file of at most 64 KiB"}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes+1))
	if err != nil || len(data) > maxTokenFileBytes {
		return "", &Error{Kind: "auth", Message: "kagent token file could not be read or exceeds 64 KiB"}
	}
	tok := strings.TrimRight(string(data), "\r\n")
	if tok == "" || !printable(tok, false) {
		return "", &Error{Kind: "auth", Message: "kagent token file must contain a nonempty printable token without whitespace"}
	}
	if tok != c.cachedToken {
		// Register the credential before another request can use it.
		if c.onToken != nil {
			c.onToken(tok)
		}
		c.cachedToken = tok
	}
	return tok, nil
}

func printable(value string, allowSpace bool) bool {
	minimum := rune(33)
	if allowSpace {
		minimum = 32
	}
	for _, char := range value {
		if char < minimum || char > 126 {
			return false
		}
	}
	return true
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

// rpc wraps one MCP round trip with telemetry. The span and metrics carry
// only the fixed method/tool vocabulary and error kind; params and results,
// which contain case content and credentials, are never recorded.
func (c *Client) rpc(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	call := method
	if method == "tools/call" {
		if name, ok := params["name"].(string); ok {
			call = name
		}
	}
	start := time.Now()
	ctx, span := tracer().Start(ctx, "kagent.rpc", trace.WithAttributes(attribute.String("mcp.call", call)))
	result, err := c.rpcCall(ctx, method, params)
	if err != nil {
		kind := errorKind(err)
		span.SetStatus(codes.Error, "kagent "+call+" failed")
		span.SetAttributes(attribute.String("kagent.error.kind", kind))
		loadInstruments().rpcEnded(call, time.Since(start).Seconds(), true)
	} else {
		loadInstruments().rpcEnded(call, time.Since(start).Seconds(), false)
	}
	span.End()
	return result, err
}

func (c *Client) rpcCall(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(random)
	// A size hint only; the _meta member below may grow the map by one entry.
	requestParams := make(map[string]any, len(params))
	for key, value := range params {
		requestParams[key] = value
	}
	requestParams["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    MCPVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "triagelab", "version": c.version},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{tasksExtension: map[string]any{}}},
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": requestParams})
	if err != nil {
		return nil, fmt.Errorf("encode kagent request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, protocolError("could not construct kagent request")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", c.user)
	req.Header.Set("Mcp-Protocol-Version", MCPVersion)
	req.Header.Set("Mcp-Method", method)
	token, err := c.currentToken()
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == "tools/call" {
		req.Header.Set("Mcp-Name", fmt.Sprint(params["name"]))
	}
	if strings.HasPrefix(method, "tasks/") {
		req.Header.Set("Mcp-Name", fmt.Sprint(params["taskId"]))
	}
	// Propagate the active trace so an instrumented controller can correlate.
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := c.http.Do(req)
	if err != nil {
		kind := "transport"
		if timeout, ok := err.(interface{ Timeout() bool }); (ok && timeout.Timeout()) || ctx.Err() != nil {
			kind = "timeout"
		}
		return nil, &Error{Kind: kind, Message: "kagent " + method + " request failed; outcome may be uncertain; check controller and port-forward"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Kind: "http", Code: resp.StatusCode, Message: fmt.Sprintf("kagent HTTP %d during %s; check endpoint and access", resp.StatusCode, method)}
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, &Error{Kind: "transport", Message: "kagent response was interrupted; outcome may be uncertain"}
	}
	if len(body) > maxResponseBytes {
		return nil, protocolError("kagent response exceeds transport byte limit")
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		return sseResult(body, id)
	}
	if mediaType != "application/json" {
		return nil, protocolError("kagent returned an unsupported HTTP content type")
	}
	return unwrap(body, id)
}

func sseResult(body []byte, id string) (map[string]any, error) {
	scanner := bufio.NewScanner(bytes.NewReader(append(body, '\n', '\n')))
	scanner.Buffer(make([]byte, 4096), maxResponseBytes+2)
	var data []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		} else if line == "" && len(data) > 0 {
			event := []byte(strings.Join(data, "\n"))
			data = nil
			var envelope map[string]any
			if err := json.Unmarshal(event, &envelope); err != nil {
				return nil, protocolError("kagent SSE contains invalid JSON")
			}
			if _, present := envelope["id"]; present {
				return unwrap(event, id)
			}
		}
	}
	if scanner.Err() != nil {
		return nil, protocolError("kagent SSE event exceeds transport limit")
	}
	return nil, protocolError("kagent SSE ended without a JSON-RPC response")
}

func unwrap(body []byte, id string) (map[string]any, error) {
	var envelope map[string]any
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, protocolError("kagent returned invalid JSON")
	}
	if envelope["jsonrpc"] != "2.0" || envelope["id"] != id {
		return nil, protocolError("kagent response has an invalid envelope or request ID")
	}
	if value, present := envelope["error"]; present {
		code := 0
		if remote, ok := value.(map[string]any); ok {
			if number, ok := remote["code"].(float64); ok {
				code = int(number)
			}
		}
		// Remote error messages can echo case content or credentials; don't log them.
		return nil, &Error{Kind: "rpc", Code: code, Message: fmt.Sprintf("kagent JSON-RPC error %d", code)}
	}
	result, ok := envelope["result"].(map[string]any)
	if !ok {
		return nil, protocolError("kagent response is missing an object result")
	}
	return result, nil
}

// CallTool returns declared structured output; text is never promoted to trusted
// evidence. invoke_agent task receipts become verified session/task identifiers.
// read_sandbox_file is the upstream's content-only exception.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	result, err := c.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return nil, err
	}
	if failed, _ := result["isError"].(bool); failed {
		return nil, &Error{Kind: "tool", Message: "kagent tool " + name + " failed; inspect controller diagnostics"}
	}
	if name == "invoke_agent" {
		return invocationTask(result, args)
	}
	if output, ok := result["structuredContent"].(map[string]any); ok {
		return output, nil
	}
	if name == "read_sandbox_file" {
		if content, ok := result["content"].([]any); ok {
			return map[string]any{"content": content}, nil
		}
	}
	return nil, protocolError("kagent tool " + name + " omitted structured output; check pinned version")
}

type taskReference struct {
	Session string `json:"sessionId"`
	Task    string `json:"taskId"`
}

var taskUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// The advertised tasks extension makes invoke_agent return an asynchronous
// receipt, not a tool result. Its IDs identify accepted work; decoding must not
// cause another invocation when a receipt is malformed or the response is lost.
func invocationTask(result, args map[string]any) (map[string]any, error) {
	if result["resultType"] != "task" {
		return nil, protocolError("kagent invocation omitted its task receipt; check pinned version")
	}
	value, ok := result["taskId"].(string)
	if !ok || len(value) > 1024 {
		return nil, protocolError("kagent invocation returned an invalid task reference")
	}
	prefix, encoded, ok := strings.Cut(value, ".")
	if !ok || prefix != "v1" {
		return nil, protocolError("kagent invocation returned an invalid task reference")
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != encoded {
		return nil, protocolError("kagent invocation returned an invalid task reference")
	}
	var reference taskReference
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reference); err != nil {
		return nil, protocolError("kagent invocation returned an invalid task reference")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, protocolError("kagent invocation returned an invalid task reference")
	}
	for _, id := range []string{reference.Session, reference.Task} {
		if !taskUUID.MatchString(id) || id == "00000000-0000-0000-0000-000000000000" {
			return nil, protocolError("kagent invocation returned invalid session or task IDs")
		}
	}
	if session, ok := args["session_id"].(string); !ok || session != reference.Session {
		return nil, protocolError("kagent invocation task does not match the requested session")
	}
	return map[string]any{"session_id": reference.Session, "task_id": reference.Task}, nil
}

// TaskItems reads complete durable A2A messages/artifacts. Any omitted evidence
// or non-advancing pagination fails closed. It does not interpret model prose.
func (c *Client) TaskItems(ctx context.Context, session, task string) ([]map[string]any, error) {
	var items []map[string]any
	cursor, totalBytes := 0, 0
	for {
		page, err := c.CallTool(ctx, "get_task", map[string]any{"session_id": session, "task_id": task, "from_item": cursor, "max_bytes": 4 << 20})
		if err != nil {
			return nil, err
		}
		if page["session_id"] != session || page["task_id"] != task {
			return nil, protocolError("kagent transcript does not match requested task")
		}
		entries, ok := page["items"].([]any)
		if !ok && page["items"] != nil {
			return nil, protocolError("kagent transcript items are invalid")
		}
		for _, value := range entries {
			entry, ok := value.(map[string]any)
			if !ok || nonzero(entry["omitted_bytes"]) {
				return nil, protocolError("kagent omitted transcript evidence")
			}
			index, ok := intValue(entry["index"])
			if !ok || index != len(items) {
				return nil, protocolError("kagent transcript item indexes are not contiguous")
			}
			encoded, _ := json.Marshal(entry)
			totalBytes += len(encoded)
			items = append(items, entry)
			if len(items) > 4096 || totalBytes > maxTranscriptBytes {
				return nil, protocolError("kagent transcript exceeds evidence limit")
			}
		}
		next := 0
		if raw, present := page["next_item"]; present {
			next, ok = intValue(raw)
			if !ok {
				return nil, protocolError("kagent transcript cursor is invalid")
			}
		}
		if next == 0 {
			total, valid := intValue(page["total_items"])
			if page["truncated"] == true || !valid || total != len(items) {
				return nil, protocolError("kagent returned an incomplete transcript")
			}
			return items, nil
		}
		if next <= cursor || next != len(items) {
			return nil, protocolError("kagent transcript pagination did not advance correctly")
		}
		cursor = next
	}
}

func intValue(value any) (int, bool) {
	switch number := value.(type) {
	case int:
		return number, true
	case float64:
		if number >= 0 && number < 1<<31 && float64(int(number)) == number {
			return int(number), true
		}
	}
	return 0, false
}

func nonzero(value any) bool {
	if value == nil {
		return false
	}
	number, ok := intValue(value)
	return !ok || number != 0
}

// SandboxRetention reports whether the connected controller's create_sandbox
// accepts retain_while_suspended. Only the TriageLab controller fork advertises
// that input, so this distinguishes the fork from a release controller before
// any sandbox exists. Release controllers still run investigations; they just
// cannot retain a suspended sandbox beyond its original TTL.
func (c *Client) SandboxRetention(ctx context.Context) (bool, error) {
	cursor := ""
	for pages := 0; ; pages++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		result, err := c.rpc(ctx, "tools/list", params)
		if err != nil {
			return false, err
		}
		tools, ok := result["tools"].([]any)
		if !ok {
			return false, protocolError("kagent tool list is invalid")
		}
		for _, value := range tools {
			tool, ok := value.(map[string]any)
			if !ok || tool["name"] != "create_sandbox" {
				continue
			}
			schema, _ := tool["inputSchema"].(map[string]any)
			properties, _ := schema["properties"].(map[string]any)
			if properties == nil {
				return false, protocolError("kagent create_sandbox schema is invalid")
			}
			_, supported := properties["retain_while_suspended"]
			return supported, nil
		}
		next, _ := result["nextCursor"].(string)
		if next == "" {
			return false, protocolError("kagent does not expose create_sandbox")
		}
		if next == cursor || pages >= 16 {
			return false, protocolError("kagent tool list pagination did not advance")
		}
		cursor = next
	}
}

// CancelTask uses the kagent 1.0.0 MCP task extension reference. The caller must observe
// cancellation before declaring the task stopped; acknowledgement alone is not exit.
func (c *Client) CancelTask(ctx context.Context, session, task string) error {
	if session == "" || task == "" {
		return fmt.Errorf("session and task IDs are required")
	}
	reference, err := json.Marshal(taskReference{Session: session, Task: task})
	if err != nil {
		return err
	}
	_, err = c.rpc(ctx, "tasks/cancel", map[string]any{"taskId": "v1." + base64.RawURLEncoding.EncodeToString(reference)})
	return err
}
