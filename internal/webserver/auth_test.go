package webserver

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bondrenai/TriageLab/internal/auth"
	"github.com/bondrenai/TriageLab/internal/investigation"
	"github.com/bondrenai/TriageLab/internal/ticketflow"
)

const workerUUID = "00000000-0000-4000-8000-000000000001"

func TestAPIRequiresSignIn(t *testing.T) {
	s := newTestServer(t, nil)
	if w := requestAs(s, nil, "GET", "/api/settings", nil); w.Code != 401 {
		t.Fatalf("unauthenticated settings: %d", w.Code)
	}
	forged := &http.Cookie{Name: auth.SessionCookie, Value: "forgery"}
	if w := requestAs(s, forged, "GET", "/api/settings", nil); w.Code != 401 {
		t.Fatalf("forged session: %d", w.Code)
	}
	// Static assets and health stay open for the sign-in page and probes.
	if w := requestAs(s, nil, "GET", "/", nil); w.Code != 200 {
		t.Fatalf("index: %d", w.Code)
	}
	probe := httptest.NewRequest(http.MethodGet, "http://localhost:8080/healthz", nil)
	pw := httptest.NewRecorder()
	s.ServeHTTP(pw, probe)
	if pw.Code != 200 {
		t.Fatalf("health: %d %s", pw.Code, pw.Body)
	}

	admin := loginAs(t, s, "admin", "admin-password-1")
	if w := requestAs(s, admin, "GET", "/api/settings", nil); w.Code != 200 {
		t.Fatalf("authenticated settings: %d %s", w.Code, w.Body)
	}
	// Logout revokes the session server-side.
	if w := requestAs(s, admin, "POST", "/api/auth/logout", nil); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := requestAs(s, admin, "GET", "/api/settings", nil); w.Code != 401 {
		t.Fatalf("session survived logout: %d", w.Code)
	}
}

// TestCookieSecureFollowsTransport checks every browser cookie: Secure only
// for a request that arrived over TLS. The loopback UI is plain HTTP, where a
// Secure cookie is dropped by browsers that distrust http://localhost.
func TestCookieSecureFollowsTransport(t *testing.T) {
	s := newTestServer(t, nil)
	login := func(url string, state *tls.ConnectionState) *http.Cookie {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, url, strings.NewReader(`{"username":"admin","password":"admin-password-1"}`))
		r.Header.Set("X-TriageLab-Request", "1")
		r.TLS = state
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("login %s: %d %s", url, w.Code, w.Body)
		}
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != auth.SessionCookie {
			t.Fatalf("login %s: unexpected cookies %v", url, cookies)
		}
		return cookies[0]
	}
	if login("http://localhost:8080/api/auth/login", nil).Secure {
		t.Fatal("a plain-HTTP sign-in must not mark its session cookie Secure")
	}
	if !login("https://localhost:8443/api/auth/login", &tls.ConnectionState{}).Secure {
		t.Fatal("a TLS sign-in must mark its session cookie Secure")
	}

	// The single-use OIDC state and Zendesk OAuth cookies, including the
	// cookies that clear them, share the rule.
	plain := httptest.NewRequest(http.MethodGet, "http://localhost:8080/", nil)
	overTLS := httptest.NewRequest(http.MethodGet, "https://localhost:8443/", nil)
	overTLS.TLS = &tls.ConnectionState{}
	for name, build := range map[string]func(value string, maxAge int, secure bool) *http.Cookie{
		"session":    auth.SessionCookieFor,
		"oidc state": oidcStateCookieFor,
		"zendesk":    oauthCookie,
	} {
		for _, issued := range []struct {
			value  string
			maxAge int
		}{{"value", 600}, {"", -1}} {
			if !build(issued.value, issued.maxAge, requestSecure(overTLS)).Secure {
				t.Fatalf("%s cookie (max-age %d) over TLS must be Secure", name, issued.maxAge)
			}
			if build(issued.value, issued.maxAge, requestSecure(plain)).Secure {
				t.Fatalf("%s cookie (max-age %d) over plain HTTP must not be Secure", name, issued.maxAge)
			}
		}
	}
}

func TestLoginFailuresAndLockout(t *testing.T) {
	s := newTestServer(t, nil)
	for i := 0; i < 5; i++ {
		if w := requestAs(s, nil, "POST", "/api/auth/login",
			strings.NewReader(`{"username":"admin","password":"wrong-password"}`)); w.Code != 401 {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := requestAs(s, nil, "POST", "/api/auth/login",
		strings.NewReader(`{"username":"admin","password":"admin-password-1"}`)); w.Code != 429 {
		t.Fatalf("lockout: %d %s", w.Code, w.Body)
	}
	// The message must not reveal whether the account exists.
	if w := requestAs(s, nil, "POST", "/api/auth/login",
		strings.NewReader(`{"username":"ghost","password":"whatever-1"}`)); w.Code != 401 ||
		w.Body.String() != `{"error":"Invalid username or password"}`+"\n" {
		t.Fatalf("unknown account: %d %s", w.Code, w.Body)
	}
	// An unknown name is also locked after its fifth failure.
	for range 4 {
		if w := requestAs(s, nil, "POST", "/api/auth/login",
			strings.NewReader(`{"username":"ghost","password":"whatever-1"}`)); w.Code != 401 {
			t.Fatalf("unknown account: %d %s", w.Code, w.Body)
		}
	}
	if w := requestAs(s, nil, "POST", "/api/auth/login",
		strings.NewReader(`{"username":"ghost","password":"whatever-1"}`)); w.Code != 429 {
		t.Fatalf("unknown account lockout: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, nil, "POST", "/api/auth/login", strings.NewReader(`not json`)); w.Code != 400 {
		t.Fatalf("malformed login: %d", w.Code)
	}
}

func TestParallelLoginsShareTheAttemptLimit(t *testing.T) {
	s := newTestServer(t, nil)
	codes := make(chan int)
	for i := range 16 {
		go func() {
			codes <- requestAs(s, nil, "POST", "/api/auth/login",
				strings.NewReader(fmt.Sprintf(`{"username":"admin","password":"wrong-password-%d"}`, i))).Code
		}()
	}
	counts := map[int]int{}
	for range 16 {
		counts[<-codes]++
	}
	if counts[401] != 5 || counts[429] != 11 {
		t.Fatalf("responses to 16 parallel guesses: %v", counts)
	}
}

func TestRoleEnforcement(t *testing.T) {
	s := newTestServer(t, nil)
	viewer := loginAs(t, s, "observer", "viewer-password-1")
	user := loginAs(t, s, "worker", "user-password-1")
	admin := loginAs(t, s, "admin", "admin-password-1")

	// Viewers read workspace state but cannot change it.
	if w := requestAs(s, viewer, "GET", "/api/settings", nil); w.Code != 200 {
		t.Fatalf("viewer read: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, viewer, "GET", "/api/tickets", nil); w.Code != 200 {
		t.Fatalf("viewer tickets: %d", w.Code)
	}
	for _, attempt := range []struct {
		method, path string
		body         io.Reader
	}{
		{"POST", "/api/runs", strings.NewReader("")},
		{"POST", "/api/runs/" + workerUUID + "/cancel", nil},
		{"POST", "/api/runs/" + workerUUID + "/cleanup", nil},
		{"POST", "/api/tickets/c/0a1b2c3d/1/preview", nil},
		{"POST", "/api/agents/definition", strings.NewReader(`{}`)},
		{"GET", "/api/auth/admin/users", nil},
		{"GET", "/api/tickets/connections", nil},
	} {
		if w := requestAs(s, viewer, attempt.method, attempt.path, attempt.body); w.Code != 403 {
			t.Fatalf("viewer mutation %s %s: %d %s", attempt.method, attempt.path, w.Code, w.Body)
		}
	}

	// Users may interact and steer runs but not define agents or procedures.
	if w := requestAs(s, user, "POST", "/api/runs/"+workerUUID+"/cancel", nil); w.Code != 409 {
		t.Fatalf("user cancel should pass the role gate: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, user, "POST", "/api/runs/"+workerUUID+"/cleanup", nil); w.Code != 404 {
		t.Fatalf("user cleanup retry should pass the role gate: %d %s", w.Code, w.Body)
	}
	for _, attempt := range []struct {
		method, path string
		body         io.Reader
	}{
		{"POST", "/api/agents/definition", strings.NewReader(`{"name":"x","model_ref":"m"}`)},
		{"POST", "/api/sandboxes/definition", strings.NewReader(`{}`)},
		{"POST", "/api/tickets/c/0a1b2c3d/procedure", strings.NewReader(`{}`)},
		{"POST", "/api/tickets/c/0a1b2c3d/1/procedure-preview", strings.NewReader(`{}`)},
		{"POST", "/api/tickets/c/0a1b2c3d/oauth/start", nil},
		{"POST", "/api/tickets/connections", strings.NewReader(`{}`)},
		{"DELETE", "/api/tickets/connections/0a1b2c3d", nil},
		{"GET", "/api/auth/admin/users", nil},
		{"POST", "/api/auth/admin/users", strings.NewReader(`{}`)},
	} {
		if w := requestAs(s, user, attempt.method, attempt.path, attempt.body); w.Code != 403 {
			t.Fatalf("user admin route %s %s: %d %s", attempt.method, attempt.path, w.Code, w.Body)
		}
	}

	// Previewing a ticket with its saved procedures stays open to users.
	if w := requestAs(s, user, "POST", "/api/tickets/c/0a1b2c3d/1/preview", nil); w.Code != 404 {
		t.Fatalf("user ticket preview should pass the role gate: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, admin, "POST", "/api/tickets/c/0a1b2c3d/1/procedure-preview", strings.NewReader(`{}`)); w.Code != 404 {
		t.Fatalf("admin procedure preview should pass the role gate: %d %s", w.Code, w.Body)
	}

	// Admins manage accounts and definitions (cluster errors differ from 403).
	if w := requestAs(s, admin, "GET", "/api/auth/admin/users", nil); w.Code != 200 {
		t.Fatalf("admin accounts: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, admin, "POST", "/api/agents/definition", strings.NewReader(`{}`)); w.Code == 401 || strings.Contains(w.Body.String(), "admin role") {
		t.Fatalf("admin definition blocked by roles: %d %s", w.Code, w.Body)
	}
}

func TestAccountManagementAPI(t *testing.T) {
	s := newTestServer(t, nil)
	admin := loginAs(t, s, "admin", "admin-password-1")
	viewer := loginAs(t, s, "observer", "viewer-password-1")

	create := func(body string) *httptest.ResponseRecorder {
		return requestAs(s, admin, "POST", "/api/auth/admin/users", strings.NewReader(body))
	}
	if w := create(`{"username":"pat.dev","password":"password-123","role":"user"}`); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if pat := loginAs(t, s, "pat.dev", "password-123"); pat == nil {
		t.Fatal("created account cannot sign in")
	}
	if w := create(`{"username":"pat.dev","password":"password-456","role":"user"}`); w.Code != 409 {
		t.Fatalf("duplicate: %d", w.Code)
	}
	if w := create(`{"username":"UPPER","password":"password-123","role":"user"}`); w.Code != 400 {
		t.Fatalf("bad name: %d", w.Code)
	}
	if w := create(`{"username":"ok.name","password":"password-123","role":"root"}`); w.Code != 400 {
		t.Fatalf("bad role: %d", w.Code)
	}
	if w := create(`{"username":"ok.name","password":"short","role":"user"}`); w.Code != 400 {
		t.Fatalf("weak password: %d", w.Code)
	}
	if w := create(`{"username":"ok.name","role":"admin"}`); w.Code != 400 {
		t.Fatalf("missing password: %d", w.Code)
	}
	// Clearing a password could leave the workspace without an admin who can
	// sign in.
	if w := requestAs(s, admin, "POST", "/api/auth/admin/users/admin/password",
		strings.NewReader(`{"password":""}`)); w.Code != 400 {
		t.Fatalf("empty password: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, admin, "GET", "/api/settings", nil); w.Code != 200 {
		t.Fatalf("a refused password change ended the session: %d", w.Code)
	}

	// Viewer sessions never touch account management.
	if w := requestAs(s, viewer, "GET", "/api/auth/admin/users", nil); w.Code != 403 {
		t.Fatalf("viewer accounts: %d", w.Code)
	}

	// Role change and disable.
	if w := requestAs(s, admin, "PUT", "/api/auth/admin/users/pat.dev",
		strings.NewReader(`{"role":"viewer"}`)); w.Code != 200 {
		t.Fatalf("role change: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, admin, "PUT", "/api/auth/admin/users/pat.dev",
		strings.NewReader(`{"disabled":true}`)); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, nil, "POST", "/api/auth/login",
		strings.NewReader(`{"username":"pat.dev","password":"password-123"}`)); w.Code != 401 {
		t.Fatalf("disabled account accepted: %d", w.Code)
	}

	// Password reset re-enables sign-in.
	if w := requestAs(s, admin, "POST", "/api/auth/admin/users/pat.dev/password",
		strings.NewReader(`{"password":"password-789"}`)); w.Code != 200 {
		t.Fatalf("password reset: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, nil, "POST", "/api/auth/login",
		strings.NewReader(`{"username":"pat.dev","password":"password-789"}`)); w.Code != 401 {
		t.Fatalf("disabled account accepted after reset: %d", w.Code)
	}

	// Self-management is refused so an admin cannot lock themselves out.
	if w := requestAs(s, admin, "PUT", "/api/auth/admin/users/admin",
		strings.NewReader(`{"role":"viewer"}`)); w.Code != 409 {
		t.Fatalf("self demotion: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, admin, "DELETE", "/api/auth/admin/users/admin", nil); w.Code != 409 {
		t.Fatalf("self removal: %d", w.Code)
	}

	// Removal works for other accounts.
	if w := requestAs(s, admin, "DELETE", "/api/auth/admin/users/pat.dev", nil); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, admin, "DELETE", "/api/auth/admin/users/pat.dev", nil); w.Code != 404 {
		t.Fatalf("double remove: %d", w.Code)
	}
	// Account listings never expose hash material.
	w := requestAs(s, admin, "GET", "/api/auth/admin/users", nil)
	if strings.Contains(w.Body.String(), "pbkdf2") || strings.Contains(w.Body.String(), `"password":"`) {
		t.Fatalf("hash leak: %s", w.Body)
	}
}

// oidcSessionCookie starts a session for an identity-provider account, which
// the local user store does not re-check.
func oidcSessionCookie(t *testing.T, s *Server, identity auth.Identity) *http.Cookie {
	t.Helper()
	token, err := s.auth.sessions.Start(identity)
	if err != nil {
		t.Fatal(err)
	}
	// Like every test request, this session is used over plain HTTP.
	return auth.SessionCookieFor(token, 3600, requestSecure(httptest.NewRequest(http.MethodGet, "http://localhost:8080/", nil)))
}

func TestLastLocalAdminGuard(t *testing.T) {
	s := newTestServer(t, nil)
	ssoAdmin := auth.Identity{Username: "sso.admin", Role: auth.RoleAdmin, Via: "oidc"}
	ssoCookie := oidcSessionCookie(t, s, ssoAdmin)
	// The sole local admin cannot be disabled, demoted, or removed by an
	// admin whose account lives in the identity provider.
	for _, request := range []struct{ method, body string }{
		{"PUT", `{"disabled":true}`},
		{"PUT", `{"role":"viewer"}`},
		{"DELETE", ""},
	} {
		if w := requestAs(s, ssoCookie, request.method, "/api/auth/admin/users/admin",
			strings.NewReader(request.body)); w.Code != 409 {
			t.Fatalf("last local admin %s %s: %d %s", request.method, request.body, w.Code, w.Body)
		}
	}
	// With a second local admin the change is allowed.
	if w := requestAs(s, ssoCookie, "POST", "/api/auth/admin/users",
		strings.NewReader(`{"username":"admin2","password":"password-123","role":"admin"}`)); w.Code != 200 {
		t.Fatalf("second admin: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, ssoCookie, "PUT", "/api/auth/admin/users/admin",
		strings.NewReader(`{"disabled":true}`)); w.Code != 200 {
		t.Fatalf("guard too strict with two admins: %d %s", w.Code, w.Body)
	}
	// Two handles on one file (web and CLI) racing to remove the remaining
	// admins cannot both succeed: the check runs inside the write lock.
	other, err := auth.OpenStore(s.auth.users.Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.ChangeAccount("admin", auth.AccountChange{Disabled: new(false)}); err != nil {
		t.Fatal(err)
	}
	viewer := auth.RoleViewer
	errs := make(chan error, 2)
	go func() {
		errs <- s.auth.users.ChangeAccount("admin", auth.AccountChange{Role: &viewer, KeepEnabledAdmin: true})
	}()
	go func() {
		errs <- other.ChangeAccount("admin2", auth.AccountChange{Role: &viewer, KeepEnabledAdmin: true})
	}()
	refused := 0
	for range 2 {
		if err := <-errs; errors.Is(err, auth.ErrLastAdmin) {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if refused != 1 || s.auth.users.CountEnabledAdmins() != 1 {
		t.Fatalf("refused %d, enabled admins %d", refused, s.auth.users.CountEnabledAdmins())
	}
}

func TestSessionEndpointReportsState(t *testing.T) {
	s := newTestServer(t, nil)
	w := requestAs(s, nil, "GET", "/api/auth/session", nil)
	var response struct {
		Authenticated bool   `json:"authenticated"`
		OIDCEnabled   bool   `json:"oidc_enabled"`
		Username      string `json:"username"`
		Role          string `json:"role"`
	}
	if err := json.NewDecoder(w.Body).Decode(&response); err != nil || w.Code != 200 {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if response.Authenticated || response.OIDCEnabled || response.Username != "" {
		t.Fatalf("anonymous session leaked state: %+v", response)
	}
	admin := loginAs(t, s, "admin", "admin-password-1")
	w = requestAs(s, admin, "GET", "/api/auth/session", nil)
	if err := json.NewDecoder(w.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if !response.Authenticated || response.Username != "admin" || response.Role != "admin" {
		t.Fatalf("session state: %+v", response)
	}
}

func TestOIDCRedirectGlue(t *testing.T) {
	// A provider whose token endpoint always rejects: the glue around the
	// redirect flow is under test here, not token verification.
	mux := http.NewServeMux()
	var exchanges atomic.Int32
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		exchanges.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	var issuerURL string
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			issuerURL, issuerURL+"/authorize", issuerURL+"/token", issuerURL+"/jwks")
	})
	idp := httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	issuerURL = idp.URL

	config := auth.OIDCConfig{Issuer: idp.URL, ClientID: "client", RedirectURI: "http://127.0.0.1:8080/api/auth/oidc/callback"}
	normalized, err := config.Validate("")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := auth.NewOIDCProvider(context.Background(), normalized)
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	assets := base + "/assets"
	if err := os.MkdirAll(assets, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assets+"/index.html", []byte("<html>workspace</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(context.Background(), investigation.DefaultConfig(), filepath.Join(base, "reports"), assets, testBackend{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	users, err := auth.OpenStore(filepath.Join(base, "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnableAuth(users, provider); err != nil {
		t.Fatal(err)
	}

	if s.checkTokenEnv(ticketflow.Config{TokenEnv: "TRIAGELAB_OIDC_CLIENT_SECRET"}) == nil {
		t.Fatal("a ticket source may name the single sign-on client secret")
	}

	// The session endpoint advertises single sign-on.
	w := requestAs(s, nil, "GET", "/api/auth/session", nil)
	if !strings.Contains(w.Body.String(), `"oidc_enabled":true`) {
		t.Fatalf("oidc not advertised: %s", w.Body)
	}

	// Starting single sign-on redirects to the provider with a state cookie.
	start := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/auth/oidc/start", nil)
	sw := httptest.NewRecorder()
	s.ServeHTTP(sw, start)
	if sw.Code != 303 || !strings.HasPrefix(sw.Header().Get("Location"), idp.URL+"/authorize?") {
		t.Fatalf("start: %d %s", sw.Code, sw.Header().Get("Location"))
	}
	cookies := sw.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "triagelab_oidc_state" || cookies[0].Value == "" {
		t.Fatalf("state cookie: %v", cookies)
	}

	// A callback without the matching state cookie fails closed.
	callback := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/auth/oidc/callback?state="+cookies[0].Value+"&code=x", nil)
	cw := httptest.NewRecorder()
	s.ServeHTTP(cw, callback)
	if cw.Code != 303 || cw.Header().Get("Location") != "/login?signin=failed" {
		t.Fatalf("forged callback: %d %s", cw.Code, cw.Header().Get("Location"))
	}

	// With the cookie, a provider error still fails closed (token endpoint 400).
	callback = httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/auth/oidc/callback?state="+cookies[0].Value+"&code=x", nil)
	callback.AddCookie(cookies[0])
	cw = httptest.NewRecorder()
	s.ServeHTTP(cw, callback)
	if cw.Code != 303 || cw.Header().Get("Location") != "/login?signin=failed" {
		t.Fatalf("failed exchange: %d %s", cw.Code, cw.Header().Get("Location"))
	}

	// Browser redirects from an external or different-port IdP carry
	// Sec-Fetch-Site: cross-site or same-site on the callback and landing pages.
	for _, site := range []string{"cross-site", "same-site"} {
		sw = httptest.NewRecorder()
		s.ServeHTTP(sw, start)
		stateCookies := sw.Result().Cookies()
		if sw.Code != 303 || len(stateCookies) != 1 {
			t.Fatalf("start for browser %s callback: %d %v", site, sw.Code, stateCookies)
		}
		stateCookie := stateCookies[0]
		before := exchanges.Load()
		browserCallback := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/auth/oidc/callback?state="+stateCookie.Value+"&code=x", nil)
		browserCallback.AddCookie(stateCookie)
		browserCallback.Header.Set("Sec-Fetch-Site", site)
		browserCallback.Header.Set("Sec-Fetch-Mode", "navigate")
		browserCallback.Header.Set("Sec-Fetch-Dest", "document")
		cw = httptest.NewRecorder()
		s.ServeHTTP(cw, browserCallback)
		if cw.Code != 303 || cw.Header().Get("Location") != "/login?signin=failed" {
			t.Fatalf("browser %s callback: %d %s", site, cw.Code, cw.Header().Get("Location"))
		}
		if exchanges.Load() != before+1 {
			t.Fatalf("browser %s callback did not reach the provider token endpoint", site)
		}
		for _, landing := range []string{"/", "/login?signin=failed"} {
			nav := httptest.NewRequest(http.MethodGet, "http://localhost:8080"+landing, nil)
			nav.Header.Set("Sec-Fetch-Site", site)
			nav.Header.Set("Sec-Fetch-Mode", "navigate")
			nav.Header.Set("Sec-Fetch-Dest", "document")
			nw := httptest.NewRecorder()
			s.ServeHTTP(nw, nav)
			if nw.Code != 200 {
				t.Fatalf("browser %s landing %s: %d %s", site, landing, nw.Code, nw.Body)
			}
		}
	}
	// Non-navigation cross-site requests to the callback stay rejected.
	fetchCallback := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/auth/oidc/callback?state=x&code=y", nil)
	fetchCallback.Header.Set("Sec-Fetch-Site", "cross-site")
	fetchCallback.Header.Set("Sec-Fetch-Mode", "cors")
	fetchCallback.Header.Set("Sec-Fetch-Dest", "empty")
	fw := httptest.NewRecorder()
	s.ServeHTTP(fw, fetchCallback)
	if fw.Code != 403 {
		t.Fatalf("non-navigation cross-site callback: %d %s", fw.Code, fw.Body)
	}
}

func TestPasswordResetRevokesActiveSession(t *testing.T) {
	s := newTestServer(t, nil)
	admin := loginAs(t, s, "admin", "admin-password-1")
	worker := loginAs(t, s, "worker", "user-password-1")
	if w := requestAs(s, worker, "GET", "/api/settings", nil); w.Code != 200 {
		t.Fatalf("worker before reset: %d %s", w.Code, w.Body)
	}
	// Admin password reset via API revokes active sessions for that user.
	if w := requestAs(s, admin, "POST", "/api/auth/admin/users/worker/password",
		strings.NewReader(`{"password":"user-password-2"}`)); w.Code != 200 {
		t.Fatalf("admin password reset: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, worker, "GET", "/api/settings", nil); w.Code != 401 {
		t.Fatalf("session survived admin password reset: %d %s", w.Code, w.Body)
	}
	// Signing in with the new password works, and an out-of-band CLI reset also revokes it.
	worker2 := loginAs(t, s, "worker", "user-password-2")
	other, err := auth.OpenStore(s.auth.users.Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.SetPassword("worker", "user-password-3"); err != nil {
		t.Fatal(err)
	}
	if w := requestAs(s, worker2, "GET", "/api/settings", nil); w.Code != 401 {
		t.Fatalf("session survived out-of-band password reset: %d %s", w.Code, w.Body)
	}
	if w := requestAs(s, worker2, "GET", "/api/auth/session", nil); w.Code != 200 || strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("session info stayed authenticated after reset: %d %s", w.Code, w.Body)
	}
}

func TestServeRequiresAuth(t *testing.T) {
	s := newTestServer(t, nil)
	s.auth = nil
	if err := Serve(context.Background(), "127.0.0.1:0", s, io.Discard); err == nil || !strings.Contains(err.Error(), "sign-in") {
		t.Fatalf("serve without auth: %v", err)
	}
}

func TestRunsRecordWhoStartedThem(t *testing.T) {
	backend := testBackend{call: func(context.Context, string, map[string]any) (map[string]any, error) {
		return map[string]any{}, nil
	}}
	s := newTestServer(t, backend)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, formRequest(t, s, "An issue"))
	if w.Code != 202 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(w.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		active := s.active
		s.mu.Unlock()
		if active == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run never settled")
		}
		time.Sleep(50 * time.Millisecond)
	}
	saved, err := s.readReport(started.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved["started_by"] != "admin" {
		t.Fatalf("started_by: %v", saved["started_by"])
	}
}
