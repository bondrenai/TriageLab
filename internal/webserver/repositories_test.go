package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/auth"
	"github.com/bondrenai/TriageLab/internal/casefile"
	"github.com/bondrenai/TriageLab/internal/coderepo"
	"github.com/bondrenai/TriageLab/internal/investigation"
)

// The HTTP tests observe the GitHub request boundary without network access.
type repositoryRecorder struct {
	refs     []string
	resolves [][]coderepo.Selection
}

func (r *repositoryRecorder) Refs(_ context.Context, e coderepo.Entry) (coderepo.Refs, error) {
	r.refs = append(r.refs, e.ID)
	return coderepo.Refs{DefaultBranch: "main", Tags: []string{"v2"}}, nil
}

func (r *repositoryRecorder) Resolve(_ context.Context, _ []coderepo.Entry, selections []coderepo.Selection) ([]casefile.Repository, error) {
	r.resolves = append(r.resolves, slices.Clone(selections))
	return nil, errors.New("fixture stopped after repository resolution")
}

func TestRepositoryRegistryAccessAndCredentials(t *testing.T) {
	s := newTestServer(t, nil)
	client := &repositoryRecorder{}
	s.repoClient = client
	viewer := loginAs(t, s, "observer", "viewer-password-1")
	user := loginAs(t, s, "worker", "user-password-1")
	const endpoint = "/api/repositories"
	const secret = "repository-fixture-credential"
	create := `{"repository":"example/checkout","token":"` + secret + `","include":["src/**"],"default_role":"Checkout API","default_enabled":true}`
	w := request(s, "POST", endpoint, strings.NewReader(create))
	var registry struct {
		Entries []struct {
			ID       string `json:"id"`
			HasToken bool   `json:"has_token"`
		} `json:"repositories"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &registry) != nil || len(registry.Entries) != 1 ||
		registry.Entries[0].ID == "" || !registry.Entries[0].HasToken || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("create did not return a redacted repository view: HTTP %d", w.Code)
	}
	id := registry.Entries[0].ID
	item := endpoint + "/" + id
	for _, check := range []struct {
		cookie *http.Cookie
		method string
		path   string
		want   int
	}{
		{nil, "GET", endpoint, 401}, {viewer, "GET", endpoint, 403},
		{viewer, "GET", item + "/refs", 403}, {user, "POST", endpoint, 403},
		{user, "PUT", item, 403}, {user, "DELETE", item, 403},
	} {
		if got := requestAs(s, check.cookie, check.method, check.path, nil); got.Code != check.want {
			t.Fatalf("%s %s: got %d, want %d", check.method, check.path, got.Code, check.want)
		}
	}
	view := requestAs(s, user, "GET", endpoint, nil)
	if view.Code != 200 || !strings.Contains(view.Body.String(), "example/checkout") || !strings.Contains(view.Body.String(), "Checkout API") {
		t.Fatalf("user choices: HTTP %d %s", view.Code, view.Body)
	}
	for _, private := range []string{"token", "include", "exclude", "src/**", secret} {
		if strings.Contains(view.Body.String(), private) {
			t.Fatal("private registry field in user listing")
		}
	}
	if len(client.refs) != 0 {
		t.Fatal("listing repositories contacted GitHub")
	}
	w = requestAs(s, user, "GET", item+"/refs", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"tags":["v2"]`) || !slices.Equal(client.refs, []string{id}) {
		t.Fatalf("tag selection: HTTP %d %s", w.Code, w.Body)
	}

	root := filepath.Join(s.directory, ".repos")
	for _, check := range []struct{ change, wantToken, wantEnv string }{
		{`{"repository":"example/checkout","default_role":"Payment service"}`, secret, ""},
		{`{"repository":"example/checkout","token_env":"TEST_GITHUB_TOKEN"}`, "", "TEST_GITHUB_TOKEN"},
		{`{"repository":"example/checkout","token":"replacement"}`, "replacement", ""},
		{`{"repository":"example/checkout","clear_token":true}`, "", ""},
	} {
		w := request(s, "PUT", item, strings.NewReader(check.change))
		entries, err := coderepo.Load(root)
		if w.Code != 200 || err != nil || len(entries) != 1 || entries[0].Token != check.wantToken || entries[0].TokenEnv != check.wantEnv {
			t.Fatalf("credential update failed: HTTP %d", w.Code)
		}
		if check.wantToken != "" && strings.Contains(w.Body.String(), check.wantToken) {
			t.Fatal("updated token in response")
		}
	}
	w = request(s, "GET", endpoint+"/configmap", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"ConfigMap"`) || !strings.Contains(w.Body.String(), "example/checkout") || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("allowlist configmap: HTTP %d %s", w.Code, w.Body)
	}
	w = request(s, "PUT", item, strings.NewReader(`{"repository":"example/other"}`))
	if w.Code != 400 {
		t.Fatalf("repository identity changed: %d", w.Code)
	}
	if w := request(s, "DELETE", item, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"repositories":[]`) {
		t.Fatalf("remove repository: HTTP %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, user, "GET", item+"/refs", nil); w.Code != 404 || len(client.refs) != 1 {
		t.Fatalf("deleted repository lookup: HTTP %d", w.Code)
	}
}

func repositoryRunForm(t *testing.T, selections ...string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("description", "Checkout times out"); err != nil {
		t.Fatal(err)
	}
	for _, selection := range selections {
		if err := form.WriteField("repositories", selection); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost:8080/api/runs", &body)
	r.Header.Set("X-TriageLab-Request", "1")
	r.Header.Set("Content-Type", form.FormDataContentType())
	return r
}

func TestRunRepositorySelectionScopesAndOptOut(t *testing.T) {
	cfg := investigation.DefaultConfig()
	backend := testBackend{call: func(context.Context, string, map[string]any) (map[string]any, error) {
		return nil, errors.New("fixture stopped at sandbox creation")
	}}
	s := newTestServerWithConfig(t, cfg, backend)
	client := &repositoryRecorder{}
	s.repoClient = client
	const id = "01020304"
	entry := coderepo.Entry{Repository: coderepo.Repository{ID: id, Repository: "example/checkout", DefaultEnabled: true}}
	if err := coderepo.Save(filepath.Join(s.directory, ".repos"), []coderepo.Entry{entry}); err != nil {
		t.Fatal(err)
	}
	user := loginAs(t, s, "worker", "user-password-1")
	const selected = `[{"id":"01020304","ref":"v2","role":"Emits the error"}]`
	submit := func(fields ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := repositoryRunForm(t, fields...)
		r.AddCookie(user)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, fields := range [][]string{
		{"null"}, {"{}"}, {"[] trailing"}, {"[]", "[]"}, {`[{"repository":"example/checkout"}]`},
		{`[{"id":"badc0ffe"}]`}, {`[{"id":"01020304"},{"id":"01020304"}]`}, {strings.Repeat(" ", 32<<10) + "[]"},
	} {
		if got := submit(fields...); got.Code != 400 {
			t.Fatalf("invalid repository input admitted: HTTP %d", got.Code)
		}
	}
	secrets := enableClients(t, s, clientGrantSpec{"repo-test", []auth.Scope{auth.ScopeRun, auth.ScopeRead}})
	token := clientToken(t, s, "repo-test", secrets["repo-test"], "")
	r := repositoryRunForm(t, selected)
	r.AddCookie(user)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("API client granted repository access: HTTP %d", w.Code)
	}
	if w := bearer(s, "GET", "/api/repositories", token, nil); w.Code != 403 {
		t.Fatalf("API client could list repositories: %d", w.Code)
	}
	mcpRequireError(t, mcpCall(t, s.newMCPHandler(), mcpIdentity(auth.RoleUser), "start_investigation",
		map[string]any{"description": "Checkout timed out", "repositories": []any{map[string]any{"id": id}}}), "validating")
	if len(client.resolves) != 0 {
		t.Fatal("rejected launch contacted GitHub")
	}

	for _, check := range []struct {
		fields   []string
		selected bool
	}{
		{nil, false}, {[]string{"[]"}, false}, {[]string{selected}, true},
	} {
		w := submit(check.fields...)
		var run struct{ ID string }
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &run) != nil || run.ID == "" {
			t.Fatalf("launch: HTTP %d %s", w.Code, w.Body)
		}
		settleRun(t, s)
		detail := requestAs(s, user, "GET", "/api/runs/"+run.ID, nil)
		var saved investigation.Report
		if detail.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &saved) != nil || saved.SandboxTemplate != cfg.Template {
			t.Fatalf("saved run template: %d, %q, want %q", detail.Code, saved.SandboxTemplate, cfg.Template)
		}
		if !check.selected {
			if len(client.resolves) != 0 || len(saved.Case.Repositories) != 0 {
				t.Fatal("opt-out resolved or recorded repository code")
			}
		} else if len(client.resolves) != 1 || !slices.Equal(client.resolves[0], []coderepo.Selection{{ID: id, Ref: "v2", Role: "Emits the error"}}) ||
			len(saved.Case.Repositories) != 1 || saved.Case.Repositories[0].Repository != "example/checkout" {
			t.Fatal("run selection did not reach its repository resolver and report")
		}
	}
}
