package webserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bondrenai/TriageLab/internal/auth"
	"github.com/bondrenai/TriageLab/internal/resultchat"
	"github.com/bondrenai/TriageLab/internal/ticketflow"
)

// bondrenOrigin serves issue 42 for previews and refreshes.
func bondrenOrigin(t *testing.T) *httptest.Server {
	t.Helper()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/issues/00000000-0000-4000-8000-000000000042":
			_, _ = w.Write([]byte(`{"id":"00000000-0000-4000-8000-000000000042","number":42,"title":"Timeout",` +
				`"state":"on_you","operational_state":"native","requester_id":"00000000-0000-4000-8000-000000000010",` +
				`"requester_name":"Reporter","updated_at":"2026-11-09T12:00:00Z","tags":["reproduce"]}`))
		case "/api/v1/issues/00000000-0000-4000-8000-000000000042/messages":
			_, _ = w.Write([]byte(`{"items":[],"page_info":{"has_more":false}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(origin.Close)
	return origin
}

const issueReference = "00000000-0000-4000-8000-000000000042"

func createConnection(t *testing.T, s *Server, body string) (int, string) {
	t.Helper()
	w := request(s, http.MethodPost, "/api/tickets/connections", strings.NewReader(body))
	var created map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("create connection: HTTP %d %s", w.Code, w.Body)
	}
	id, _ := created["id"].(string)
	return w.Code, id
}

func TestConnectionsAreAdminOnlyAndNeverDiscloseTheStoredToken(t *testing.T) {
	s := newTestServer(t, nil)
	viewer := loginAs(t, s, "observer", "viewer-password-1")
	worker := loginAs(t, s, "worker", "user-password-1")
	if w := requestAs(s, viewer, http.MethodGet, "/api/tickets/connections", nil); w.Code != 403 {
		t.Fatalf("viewer listed connections: %d", w.Code)
	}
	if w := requestAs(s, worker, http.MethodGet, "/api/tickets/connections", nil); w.Code != 403 {
		t.Fatalf("user listed connections: %d", w.Code)
	}
	if w := requestAs(s, worker, http.MethodPost, "/api/tickets/connections",
		strings.NewReader(`{"config":{"source":"jira"}}`)); w.Code != 403 {
		t.Fatalf("user created a connection: %d %s", w.Code, w.Body)
	}
	const token = "fixture-jira-api-token"
	code, id := createConnection(t, s, `{"label":"Support desk","token":"`+token+`","config":{`+
		`"source":"jira","origin":"https://test-site.atlassian.net","email":"triagelab@example.com",`+
		`"policy":{"tag":"reproduce"}}}`)
	if code != 201 || id == "" {
		t.Fatalf("create connection: HTTP %d %s", code, id)
	}
	w := request(s, http.MethodGet, "/api/tickets/connections", nil)
	if strings.Contains(w.Body.String(), token) {
		t.Fatal("connection list disclosed the stored credential")
	}
	var list struct {
		Connections []struct {
			ID         string `json:"id"`
			Label      string `json:"label"`
			Source     string `json:"source"`
			Account    string `json:"account"`
			Running    bool   `json:"running"`
			Connected  bool   `json:"connected"`
			Credential struct {
				Mode string `json:"mode"`
			} `json:"credential"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Connections) != 1 {
		t.Fatalf("connection list: %s", w.Body)
	}
	connection := list.Connections[0]
	if connection.ID != id || connection.Label != "Support desk" || connection.Source != "jira" ||
		connection.Account != "https://test-site.atlassian.net" || !connection.Running || !connection.Connected ||
		connection.Credential.Mode != "stored" {
		t.Fatalf("wrong connection status: %+v", connection)
	}
}

func TestCreateRejectsInvalidInputWithoutEchoingTheCredential(t *testing.T) {
	s := newTestServer(t, nil)
	w := request(s, http.MethodPost, "/api/tickets/connections", strings.NewReader(
		`{"token":"not a valid token","config":{"source":"jira","origin":"https://test-site.atlassian.net",`+
			`"email":"triagelab@example.com","policy":{"tag":"reproduce"}}}`))
	if w.Code != 400 {
		t.Fatalf("invalid credential accepted: HTTP %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "not a valid token") {
		t.Fatal("create error disclosed the rejected credential")
	}
	w = request(s, http.MethodPost, "/api/tickets/connections", strings.NewReader(`{"config":{"source":"github"}}`))
	if w.Code != 400 {
		t.Fatalf("invalid configuration accepted: HTTP %d %s", w.Code, w.Body)
	}
}

func TestTwoConnectionsTrackTheSameCaseNumberIndependently(t *testing.T) {
	s := newTestServer(t, nil)
	first := bondrenOrigin(t)
	second := bondrenOrigin(t)
	_, firstID := createConnection(t, s, `{"token":"first-bondren-token","config":{"source":"bondren",`+
		`"origin":"`+first.URL+`","policy":{"tag":"reproduce"}}}`)
	_, secondID := createConnection(t, s, `{"token":"second-bondren-token","config":{"source":"bondren",`+
		`"origin":"`+second.URL+`","policy":{"tag":"reproduce"}}}`)
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("connection ids: %q %q", firstID, secondID)
	}
	var previews []ticketflow.Case
	for _, id := range []string{firstID, secondID} {
		w := request(s, http.MethodPost, "/api/tickets/c/"+id+"/"+issueReference+"/preview", nil)
		var c ticketflow.Case
		if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || w.Code != 200 || c.TicketID != 42 {
			t.Fatalf("preview through %s: HTTP %d %s", id, w.Code, w.Body)
		}
		previews = append(previews, c)
	}
	if previews[0].Account != first.URL || previews[1].Account != second.URL {
		t.Fatalf("case keys collided across connections: %+v %+v", previews[0], previews[1])
	}
	if first.URL == second.URL {
		t.Fatal("fixtures must use distinct origins")
	}
	// Each connection keeps its own state directory.
	for _, id := range []string{firstID, secondID} {
		if info, err := os.Stat(filepath.Join(s.directory, ".tickets", id)); err != nil || !info.IsDir() {
			t.Fatalf("state directory for %s: %v", id, err)
		}
	}
}

func TestUpdateConnectionResetsStateOnlyWithConfirmation(t *testing.T) {
	s := newTestServer(t, nil)
	origin := bondrenOrigin(t)
	_, id := createConnection(t, s, `{"token":"bondren-token","config":{"source":"bondren",`+
		`"origin":"`+origin.URL+`","policy":{"tag":"reproduce"}}}`)
	if _, err := os.Stat(filepath.Join(s.directory, ".tickets", id)); err != nil {
		t.Fatalf("state directory: %v", err)
	}
	replacement := bondrenOrigin(t)
	update := `{"config":{"source":"bondren","origin":"` + replacement.URL + `","policy":{"tag":"reproduce"}}}`
	w := request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(update))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "Confirm the reset") {
		t.Fatalf("account change without confirmation: HTTP %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(s.directory, ".tickets", id)); err != nil {
		t.Fatalf("unconfirmed change already reset state: %v", err)
	}
	update = `{"confirm_reset":true,"config":{"source":"bondren","origin":"` + replacement.URL + `","policy":{"tag":"reproduce"}}}`
	w = request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(update))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "token again") {
		t.Fatalf("stored token followed the connection to another account: HTTP %d %s", w.Code, w.Body)
	}
	update = `{"confirm_reset":true,"token":"replacement-token",` + strings.TrimPrefix(update, `{"confirm_reset":true,`)
	w = request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(update))
	if w.Code != 200 {
		t.Fatalf("confirmed reset rejected: HTTP %d %s", w.Code, w.Body)
	}
	workspace := request(s, http.MethodGet, "/api/tickets", nil)
	if !strings.Contains(workspace.Body.String(), replacement.URL) {
		t.Fatalf("workspace did not pick up the new account: %s", workspace.Body)
	}
	// The replaced flow's poller and lock are released; the new one serves.
	w = request(s, http.MethodPost, "/api/tickets/c/"+id+"/"+issueReference+"/preview", nil)
	if w.Code != 200 {
		t.Fatalf("preview after reset: HTTP %d %s", w.Code, w.Body)
	}
	// Changing the source type outright is refused.
	w = request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
		`{"config":{"source":"github","repository":"owner/repo","policy":{"tag":"reproduce"}}}`))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "cannot change") {
		t.Fatalf("source change accepted: HTTP %d %s", w.Code, w.Body)
	}
}

func TestUpdateConnectionKeepsStoredTokenWhenOmitted(t *testing.T) {
	s := newTestServer(t, nil)
	origin := bondrenOrigin(t)
	_, id := createConnection(t, s, `{"token":"bondren-token","config":{"source":"bondren",`+
		`"origin":"`+origin.URL+`","policy":{"tag":"reproduce"},"poll_seconds":60}}`)
	w := request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
		`{"config":{"source":"bondren","origin":"`+origin.URL+`","policy":{"tag":"reproduce"},"poll_seconds":120}}`))
	if w.Code != 200 {
		t.Fatalf("token-keeping update rejected: HTTP %d %s", w.Code, w.Body)
	}
	w = request(s, http.MethodPost, "/api/tickets/c/"+id+"/"+issueReference+"/preview", nil)
	if w.Code != 200 {
		t.Fatalf("preview with retained credential: HTTP %d %s", w.Code, w.Body)
	}
	// Clearing the token without a replacement environment leaves the record
	// without a credential and is rejected before anything changes.
	w = request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
		`{"token":"","config":{"source":"bondren","origin":"`+origin.URL+`","policy":{"tag":"reproduce"}}}`))
	if w.Code != 400 {
		t.Fatalf("credential removal accepted: HTTP %d %s", w.Code, w.Body)
	}
	w = request(s, http.MethodPost, "/api/tickets/c/"+id+"/"+issueReference+"/preview", nil)
	if w.Code != 200 {
		t.Fatalf("connection broke after a rejected update: HTTP %d %s", w.Code, w.Body)
	}
}

func TestDeleteConnectionRemovesRegistryAndState(t *testing.T) {
	s := newTestServer(t, nil)
	origin := bondrenOrigin(t)
	_, id := createConnection(t, s, `{"token":"bondren-token","config":{"source":"bondren",`+
		`"origin":"`+origin.URL+`","policy":{"tag":"reproduce"}}}`)
	w := request(s, http.MethodDelete, "/api/tickets/connections/"+id, nil)
	if w.Code != 204 {
		t.Fatalf("delete connection: HTTP %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(s.directory, ".tickets", id)); !os.IsNotExist(err) {
		t.Fatalf("state directory survived deletion: %v", err)
	}
	w = request(s, http.MethodGet, "/api/tickets", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("workspace after deletion: %s", w.Body)
	}
	if w := request(s, http.MethodDelete, "/api/tickets/connections/"+id, nil); w.Code != 404 {
		t.Fatalf("second delete: HTTP %d", w.Code)
	}
}

func TestEnableTicketConnectionsBootstrapsOnlyAnEmptyRegistry(t *testing.T) {
	s := newTestServer(t, nil)
	first := ticketflow.Config{Source: "github", Repository: "owner/first", Policy: ticketflow.Policy{Tag: "reproduce"}}
	opened, seeded, err := s.EnableTicketConnections([]ticketflow.Config{first})
	if err != nil || opened != 1 || !seeded {
		t.Fatalf("bootstrap: opened=%d seeded=%v err=%v", opened, seeded, err)
	}
	// A restart closes the old flows before the registry is read again.
	for _, conn := range s.ticketConnections() {
		_ = conn.flow.Close()
	}
	s.ticketMu.Lock()
	s.ticketConns = nil
	s.ticketMu.Unlock()
	replacement := ticketflow.Config{Source: "github", Repository: "owner/second", Policy: ticketflow.Policy{Tag: "reproduce"}}
	opened, seeded, err = s.EnableTicketConnections([]ticketflow.Config{replacement})
	if err != nil || opened != 1 || seeded {
		t.Fatalf("second start reseeded the registry: opened=%d seeded=%v err=%v", opened, seeded, err)
	}
	workspace := request(s, http.MethodGet, "/api/tickets", nil)
	if !strings.Contains(workspace.Body.String(), "owner/first") || strings.Contains(workspace.Body.String(), "owner/second") {
		t.Fatalf("registry is not canonical after seeding: %s", workspace.Body)
	}
}

func TestZendeskOAuthCookieRoutesToItsOwnConnection(t *testing.T) {
	s := newTestServer(t, nil)
	seedTickets(t, s, "0a1b2c3d", ticketflow.Config{Subdomain: "example", ClientID: "triagelab-local",
		RedirectURI: "http://127.0.0.1:8080" + ticketflow.OAuthCallbackPath, Policy: ticketflow.Policy{Tag: "reproduce"}})
	seedTickets(t, s, "0a1b2c3e", ticketflow.Config{Subdomain: "other", ClientID: "triagelab-local",
		RedirectURI: "http://127.0.0.1:8080" + ticketflow.OAuthCallbackPath, Policy: ticketflow.Policy{Tag: "support"}})
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/tickets/c/0a1b2c3e/oauth/start", nil)
	r.Header.Set("X-TriageLab-Request", "1")
	r.AddCookie(adminCookie(s))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("authorize second connection: %d %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !strings.HasPrefix(cookies[0].Value, "0a1b2c3e.") {
		t.Fatalf("cookie does not carry its connection id: %+v", cookies)
	}
	var body map[string]string
	if json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatal("authorize response")
	}
	state := strings.Split(body["url"], "state=")[1]
	callback := ticketflow.OAuthCallbackPath + "?state=" + state + "&error=access_denied"
	r = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+callback, nil)
	r.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 303 || w.Header().Get("Location") != "/tickets?zendesk=denied" {
		t.Fatalf("callback for the second connection: %d %s", w.Code, w.Body)
	}
	// A callback carrying the first connection's cookie targets only that one.
	r = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+callback, nil)
	r.AddCookie(&http.Cookie{Name: zendeskBrowserCookie, Value: "0a1b2c3d." + strings.SplitN(cookies[0].Value, ".", 2)[1], Path: ticketflow.OAuthCallbackPath})
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("state from another connection accepted: HTTP %d", w.Code)
	}
}

func TestUnsavedConnectionTestRoute(t *testing.T) {
	s := newTestServer(t, nil)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/v4/projects/acme%2Ftooling" {
			if r.Header.Get("PRIVATE-TOKEN") != "good-gl-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"id":1,"path_with_namespace":"acme/tooling"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(origin.Close)

	worker := loginAs(t, s, "worker", "user-password-1")
	if w := requestAs(s, worker, http.MethodPost, "/api/tickets/connections/test", strings.NewReader(`{}`)); w.Code != 403 {
		t.Fatalf("non-admin tested connection: %d", w.Code)
	}
	if w := request(s, http.MethodGet, "/api/tickets/connections/test", nil); w.Code != 405 {
		t.Fatalf("GET test route: %d", w.Code)
	}
	w := request(s, http.MethodPost, "/api/tickets/connections/test", strings.NewReader(
		`{"token":"good-gl-token","config":{"source":"gitlab","repository":"acme/tooling","origin":"`+origin.URL+`","policy":{"tag":"reproduce"}}}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("unsaved connection test failed: HTTP %d %s", w.Code, w.Body)
	}
	// A rejected provider credential produces a failed test result.
	w = request(s, http.MethodPost, "/api/tickets/connections/test", strings.NewReader(
		`{"token":"bad-secret-token-value","config":{"source":"gitlab","repository":"acme/tooling","origin":"`+origin.URL+`","policy":{"tag":"reproduce"}}}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) {
		t.Fatalf("unsaved connection test failure: HTTP %d %s", w.Code, w.Body)
	}

	// Use a fixture credential that also occurs in the validation message so
	// the test exercises redaction independently of provider error formatting.
	const secret = "GitLab"
	t.Setenv("TRIAGELAB_PROBE_TOKEN", secret)
	for _, credential := range []struct{ token, config string }{
		{token: `"token":"` + secret + `",`},
		{config: `"token_env":"TRIAGELAB_PROBE_TOKEN",`},
	} {
		w := request(s, http.MethodPost, "/api/tickets/connections/test", strings.NewReader(`{`+credential.token+
			`"config":{`+credential.config+`"source":"gitlab","policy":{"tag":"reproduce"}}}`))
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `"ok":false`) || !strings.Contains(body, "[REDACTED]") || strings.Contains(body, secret) {
			t.Fatalf("unsaved connection test did not redact its credential: HTTP %d %s", w.Code, body)
		}
	}
}

func TestUpdateConnectionClearsStoredTokenWhenSwitchingMode(t *testing.T) {
	s := newTestServer(t, nil)
	const secret = "stored-github-secret-value"
	code, id := createConnection(t, s, `{"label":"Repo","token":"`+secret+`","config":{`+
		`"source":"github","repository":"owner/repo","policy":{"tag":"reproduce"}}}`)
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	// Switching to an environment variable clears the stored token even if token is omitted.
	t.Setenv("TRIAGELAB_SWITCHED_GH_TOKEN", "env-token-value")
	w := request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
		`{"label":"Repo","config":{"source":"github","repository":"owner/repo","token_env":"TRIAGELAB_SWITCHED_GH_TOKEN","policy":{"tag":"reproduce"}}}`))
	if w.Code != 200 {
		t.Fatalf("switch to env: %d %s", w.Code, w.Body)
	}
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil || len(records) != 1 || records[0].Token != "" || records[0].CredentialMode() != "env" {
		t.Fatalf("stored token survived switch to env: %+v err=%v", records, err)
	}
	// Re-store a token, then explicitly clear it to anonymous read.
	w = request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
		`{"label":"Repo","token":"`+secret+`","config":{"source":"github","repository":"owner/repo","policy":{"tag":"reproduce"}}}`))
	if w.Code != 200 {
		t.Fatalf("re-store token: %d %s", w.Code, w.Body)
	}
	w = request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
		`{"label":"Repo","token":"","config":{"source":"github","repository":"owner/repo","policy":{"tag":"reproduce"}}}`))
	if w.Code != 200 {
		t.Fatalf("switch to anonymous: %d %s", w.Code, w.Body)
	}
	records, err = ticketflow.LoadConnections(s.ticketRoot())
	if err != nil || len(records) != 1 || records[0].Token != "" || records[0].CredentialMode() != "none" {
		t.Fatalf("stored token survived switch to anonymous: %+v err=%v", records, err)
	}
}

// expectWorkingConnection proves that a refused edit left the saved record,
// its token, its procedure, and the live flow in place.
func expectWorkingConnection(t *testing.T, s *Server, id string, want ticketflow.Connection, revision string) {
	t.Helper()
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil || len(records) != 1 || records[0].Token != want.Token || records[0].Config.Origin != want.Config.Origin ||
		records[0].Config.InternalNotes != want.Config.InternalNotes || records[0].Config.TokenEnv != want.Config.TokenEnv {
		t.Fatalf("a refused edit changed the registry: %+v %v", records, err)
	}
	w := request(s, http.MethodPost, "/api/tickets/c/"+id+"/"+issueReference+"/preview", nil)
	if w.Code != 200 {
		t.Fatalf("a refused edit stopped the connection: HTTP %d %s", w.Code, w.Body)
	}
	if got := s.ticketConnection(id).flow.Procedure().Revision; got != revision {
		t.Fatal("a refused edit lost the saved procedure")
	}
}

func notesConnection(t *testing.T, s *Server, origin string) (string, ticketflow.Connection, string) {
	t.Helper()
	code, id := createConnection(t, s, `{"token":"bondren-token","config":{"source":"bondren","origin":"`+origin+
		`","internal_notes":true,"policy":{"tag":"reproduce"}}}`)
	if code != 201 {
		t.Fatalf("create connection: HTTP %d", code)
	}
	version := s.ticketConnection(id).flow.Procedure()
	version.Procedure.Policy.AutoComments = true
	data, err := json.Marshal(version)
	if err != nil {
		t.Fatal(err)
	}
	w := request(s, http.MethodPost, "/api/tickets/c/"+id+"/procedure", bytes.NewReader(data))
	if w.Code != 200 {
		t.Fatalf("save procedure: HTTP %d %s", w.Code, w.Body)
	}
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil || len(records) != 1 {
		t.Fatalf("registry: %+v %v", records, err)
	}
	return id, records[0], s.ticketConnection(id).flow.Procedure().Revision
}

func TestRefusedConnectionEditKeepsTheLiveConnection(t *testing.T) {
	s := newTestServer(t, nil)
	origin := bondrenOrigin(t)
	id, saved, revision := notesConnection(t, s, origin.URL)
	live := s.ticketConnection(id)
	for name, edit := range map[string]struct{ config, want string }{
		"procedure needs notes": {`"internal_notes":false`, "saved procedures"},
		"unset environment":     {`"internal_notes":true,"token_env":"TRIAGELAB_TEST_UNSET_SOURCE_TOKEN"`, "environment variable"},
	} {
		w := request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(
			`{"config":{"source":"bondren","origin":"`+origin.URL+`","policy":{"tag":"reproduce"},`+edit.config+`}}`))
		if w.Code != 400 || !strings.Contains(w.Body.String(), edit.want) {
			t.Fatalf("%s: HTTP %d %s", name, w.Code, w.Body)
		}
		expectWorkingConnection(t, s, id, saved, revision)
		if s.ticketConnection(id) != live {
			t.Fatalf("%s: a refused edit restarted the connection", name)
		}
	}
	// The refused edits leave nothing that stops the next start.
	if err := live.flow.Close(); err != nil {
		t.Fatal(err)
	}
	s.replaceTicketConnection(id, nil)
	if opened, _, err := s.EnableTicketConnections(nil); err != nil || opened != 1 {
		t.Fatalf("restart after refused edits: opened=%d %v", opened, err)
	}
}

func TestFailedConnectionSwapRestoresStateAndRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	s := newTestServer(t, nil)
	origin, other := bondrenOrigin(t), bondrenOrigin(t)
	id, saved, revision := notesConnection(t, s, origin.URL)
	for name, body := range map[string]string{
		"same account": `{"config":{"source":"bondren","origin":"` + origin.URL + `","internal_notes":true,"poll_seconds":60,"policy":{"tag":"reproduce"}}}`,
		"new account": `{"confirm_reset":true,"token":"other-token","config":{"source":"bondren","origin":"` + other.URL +
			`","policy":{"tag":"reproduce"}}}`,
	} {
		// The registry directory refuses writes, so the edit cannot commit.
		if err := os.Chmod(s.ticketRoot(), 0o500); err != nil {
			t.Fatal(err)
		}
		w := request(s, http.MethodPut, "/api/tickets/connections/"+id, strings.NewReader(body))
		if err := os.Chmod(s.ticketRoot(), 0o700); err != nil {
			t.Fatal(err)
		}
		if w.Code != 500 {
			t.Fatalf("%s: HTTP %d %s", name, w.Code, w.Body)
		}
		expectWorkingConnection(t, s, id, saved, revision)
	}
}

func TestUnsavedAccountChangeBringsBackTheOldState(t *testing.T) {
	s := newTestServer(t, nil)
	origin, other := bondrenOrigin(t), bondrenOrigin(t)
	id, saved, revision := notesConnection(t, s, origin.URL)
	next := saved
	next.Config.Origin, next.Token = other.URL, "other-token"
	// A duplicated record opens but cannot be saved.
	if err := s.swapTicketConnection(saved, next, []ticketflow.Connection{next, next}); err == nil {
		t.Fatal("unsaved account change succeeded")
	}
	expectWorkingConnection(t, s, id, saved, revision)
	entries, err := os.ReadDir(s.ticketRoot())
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected ticket state after a failed change: %v %v", entries, err)
	}
}

func TestStartupSkipsAndReportsConnectionThatCannotOpen(t *testing.T) {
	s := newTestServer(t, nil)
	good := ticketflow.Connection{ID: "0a1b2c3d", Config: ticketflow.Config{Source: "github", Repository: "owner/good",
		Policy: ticketflow.Policy{Tag: "reproduce"}}}
	bad := ticketflow.Connection{ID: "0a1b2c3e", Label: "Broken", Config: ticketflow.Config{Source: "github", Repository: "owner/bad",
		TokenEnv: "TRIAGELAB_TEST_UNSET_SOURCE_TOKEN", Policy: ticketflow.Policy{Tag: "reproduce"}}}
	if err := ticketflow.SaveConnections(s.ticketRoot(), []ticketflow.Connection{bad, good}); err != nil {
		t.Fatal(err)
	}
	opened, _, err := s.EnableTicketConnections(nil)
	if err != nil || opened != 1 || s.ticketConnection(good.ID) == nil || s.ticketConnection(bad.ID) != nil {
		t.Fatalf("one bad connection stopped the others: opened=%d %v", opened, err)
	}
	if skipped := s.SkippedTicketConnections(); len(skipped) != 1 || !strings.Contains(skipped[0], bad.ID) ||
		!strings.Contains(skipped[0], "environment variable") {
		t.Fatalf("skipped connection not surfaced: %q", skipped)
	}
	list := func() (running bool, message string) {
		w := request(s, http.MethodGet, "/api/tickets/connections", nil)
		var body struct {
			Connections []connectionStatus `json:"connections"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Connections) != 2 {
			t.Fatalf("connection list: %s", w.Body)
		}
		return body.Connections[0].Running, body.Connections[0].Error
	}
	if running, message := list(); running || !strings.Contains(message, "environment variable") {
		t.Fatalf("skipped connection status: running=%v error=%q", running, message)
	}
	// Repairing the record brings the connection back without a restart.
	t.Setenv("TRIAGELAB_TEST_UNSET_SOURCE_TOKEN", "now-present-token")
	w := request(s, http.MethodPut, "/api/tickets/connections/"+bad.ID, strings.NewReader(
		`{"label":"Broken","config":{"source":"github","repository":"owner/bad","token_env":"TRIAGELAB_TEST_UNSET_SOURCE_TOKEN","policy":{"tag":"reproduce"}}}`))
	if w.Code != 200 {
		t.Fatalf("repair: HTTP %d %s", w.Code, w.Body)
	}
	if running, message := list(); !running || message != "" || len(s.SkippedTicketConnections()) != 0 {
		t.Fatalf("repaired connection status: running=%v error=%q", running, message)
	}
	// A registry that cannot be read is still a startup error.
	if err := os.WriteFile(filepath.Join(s.ticketRoot(), "registry.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.EnableTicketConnections(nil); err == nil {
		t.Fatal("unreadable registry accepted")
	}
}

func TestConcurrentConnectionChangesKeepEveryRecord(t *testing.T) {
	s := newTestServer(t, nil)
	var wait sync.WaitGroup
	for range 6 {
		wait.Go(func() {
			w := request(s, http.MethodPost, "/api/tickets/connections", strings.NewReader(
				`{"config":{"source":"github","repository":"owner/repo","policy":{"tag":"reproduce"}}}`))
			if w.Code != 201 {
				t.Errorf("create: HTTP %d %s", w.Code, w.Body)
			}
		})
	}
	wait.Wait()
	records, err := ticketflow.LoadConnections(s.ticketRoot())
	if err != nil || len(records) != 6 || len(s.ticketConnections()) != 6 {
		t.Fatalf("registry holds %d records for %d live connections: %v", len(records), len(s.ticketConnections()), err)
	}
	for _, record := range records {
		wait.Go(func() {
			if w := request(s, http.MethodDelete, "/api/tickets/connections/"+record.ID, nil); w.Code != 204 {
				t.Errorf("delete: HTTP %d %s", w.Code, w.Body)
			}
		})
	}
	wait.Wait()
	if records, err = ticketflow.LoadConnections(s.ticketRoot()); err != nil || len(records) != 0 {
		t.Fatalf("deleted records returned: %+v %v", records, err)
	}
}

func TestRefusedConnectionCreateNamesTheReasonAndLeavesNoState(t *testing.T) {
	s := newTestServer(t, nil)
	create := func(label, extra string) *httptest.ResponseRecorder {
		return request(s, http.MethodPost, "/api/tickets/connections", strings.NewReader(
			`{"label":"`+label+`","config":{"source":"github","repository":"owner/repo",`+extra+`"policy":{"tag":"reproduce"}}}`))
	}
	entries := func() int {
		found, err := os.ReadDir(s.ticketRoot())
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return len(found)
	}
	if w := create(strings.Repeat("x", 61), ""); w.Code != 400 || !strings.Contains(w.Body.String(), "60 plain characters") || entries() != 0 {
		t.Fatalf("long label: HTTP %d %s, %d entries", w.Code, w.Body, entries())
	}
	if w := create("env", `"token_env":"TRIAGELAB_TEST_UNSET_SOURCE_TOKEN",`); w.Code != 400 || entries() != 0 {
		t.Fatalf("unset environment: HTTP %d %s, %d entries", w.Code, w.Body, entries())
	}
	for range 8 {
		if w := create("ok", ""); w.Code != 201 {
			t.Fatalf("create: HTTP %d %s", w.Code, w.Body)
		}
	}
	before := entries()
	if w := create("ninth", ""); w.Code != 400 || !strings.Contains(w.Body.String(), "at most 8") || entries() != before {
		t.Fatalf("ninth connection: HTTP %d %s, entries %d to %d", w.Code, w.Body, before, entries())
	}
}

func TestTokenEnvCannotNameAServerCredential(t *testing.T) {
	s := newTestServer(t, nil)
	requests := 0
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.Error(w, "{}", http.StatusUnauthorized)
	}))
	t.Cleanup(collector.Close)
	names := []string{s.config.TokenEnv, "TRIAGELAB_TEST_MCP_TOKEN", "TRIAGELAB_TEST_CHAT_KEY"}
	for _, name := range append(names, "TRIAGELAB_TEST_SOURCE_TOKEN") {
		t.Setenv(name, "a-server-credential-of-at-least-32-characters")
	}
	if err := s.EnableMCP(MCPConfig{Principals: []MCPPrincipal{{Name: "reader", Role: auth.RoleViewer, TokenEnv: names[1]}}}); err != nil {
		t.Fatal(err)
	}
	chat := resultchat.DefaultConfig()
	chat.Endpoint, chat.Model, chat.APIKeyEnv = "http://127.0.0.1:9/v1/chat/completions", "test", names[2]
	if err := s.EnableChat(chat); err != nil {
		t.Fatal(err)
	}
	body := func(name string) *strings.Reader {
		return strings.NewReader(`{"config":{"source":"bondren","origin":"` + collector.URL + `","token_env":"` + name + `","policy":{"tag":"reproduce"}}}`)
	}
	for _, name := range names {
		w := request(s, http.MethodPost, "/api/tickets/connections/test", body(name))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), "its own variable") {
			t.Errorf("test with %s: HTTP %d %s", name, w.Code, w.Body)
		}
		if w = request(s, http.MethodPost, "/api/tickets/connections", body(name)); w.Code != 400 {
			t.Errorf("create with %s: HTTP %d %s", name, w.Code, w.Body)
		}
	}
	if requests != 0 {
		t.Fatalf("a server credential left the server %d times", requests)
	}
	if w := request(s, http.MethodPost, "/api/tickets/connections/test", body("TRIAGELAB_TEST_SOURCE_TOKEN")); w.Code != 200 || requests == 0 {
		t.Fatalf("a ticket variable was refused: HTTP %d %s", w.Code, w.Body)
	}
	entries, err := s.readAuditEntries(1)
	if err != nil || len(entries) != 1 || entries[0].Action != "ticket.connection.test" || entries[0].Actor != "admin" ||
		entries[0].Outcome != "error" || !strings.Contains(entries[0].Detail, collector.URL) {
		t.Fatalf("connection test not audited: %+v %v", entries, err)
	}
	code, id := createConnection(t, s, `{"token":"bondren-token","config":{"source":"bondren","origin":"`+collector.URL+`","policy":{"tag":"reproduce"}}}`)
	if code != 201 {
		t.Fatalf("create: HTTP %d", code)
	}
	if w := request(s, http.MethodPut, "/api/tickets/connections/"+id, body(names[0])); w.Code != 400 {
		t.Fatalf("update with the workspace token: HTTP %d %s", w.Code, w.Body)
	}
}

func TestStoredTokenIsOnlyTestedWithItsOwnAccount(t *testing.T) {
	s := newTestServer(t, nil)
	var received []string
	source := func() *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received = append(received, r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"items":[]}`))
		}))
		t.Cleanup(server.Close)
		return server
	}
	own, other := source(), source()
	_, id := createConnection(t, s, `{"token":"bondren-token","config":{"source":"bondren","origin":"`+own.URL+`","policy":{"tag":"reproduce"}}}`)
	test := func(token, config string) *httptest.ResponseRecorder {
		return request(s, http.MethodPost, "/api/tickets/connections/"+id+"/test", strings.NewReader(
			`{`+token+`"config":{`+config+`,"policy":{"tag":"reproduce"}}}`))
	}
	for _, config := range []string{
		`"source":"bondren","origin":"` + other.URL + `"`,
		`"source":"gitlab","repository":"acme/tooling","origin":"` + own.URL + `"`,
	} {
		if w := test("", config); w.Code != 400 || !strings.Contains(w.Body.String(), "token again") {
			t.Fatalf("stored token used for %s: HTTP %d %s", config, w.Code, w.Body)
		}
	}
	if len(received) != 0 {
		t.Fatalf("stored token left for another account: %d requests", len(received))
	}
	if w := test("", `"source":"bondren","origin":"`+own.URL+`/"`); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("own account: HTTP %d %s", w.Code, w.Body)
	}
	if w := test(`"token":"other-token",`, `"source":"bondren","origin":"`+other.URL+`"`); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("new token for another account: HTTP %d %s", w.Code, w.Body)
	}
	if len(received) != 2 || received[0] != "Bearer bondren-token" || received[1] != "Bearer other-token" {
		t.Fatalf("wrong credentials sent: %q", received)
	}
}
