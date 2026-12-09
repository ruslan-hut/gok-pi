package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// accessServer has the fallback sign-in configured, one stored site, and
// returns the real API routes with an operator and an admin session.
func accessServer(t *testing.T) (*Server, *http.ServeMux, string, string) {
	t.Helper()
	srv, _ := newServiceTestServer(t, testServiceToken)
	srv.auth = newAuthManager("u", "p", nil, testLogger())
	seedSite(t, srv, "agent-1")
	admin, _, err := srv.auth.loginLocal("u", "p")
	if err != nil {
		t.Fatal(err)
	}
	operator, err := srv.auth.newSession(&session{username: "op", role: roleOperator, source: sourceWattbrews, recheckAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return srv, srv.apiRoutes(), operator, admin
}

func call(mux http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if token != "" {
		req.Header.Set(headerAuthToken, token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestUIRoutesByRole covers every UI route: no session 401, a stale one 401,
// an operator reads (200) and is refused writes (403), an admin gets past the
// role check on writes.
func TestUIRoutesByRole(t *testing.T) {
	_, mux, operator, admin := accessServer(t)

	// Reads an operator gets 200 on. Logs and diagnostics ask the agent, which
	// is not connected here: 404 still means the role check passed.
	reads := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/agents", http.StatusOK},
		{http.MethodGet, "/api/agents/agent-1/config", http.StatusOK},
		{http.MethodGet, "/api/agents/agent-1/logs", http.StatusNotFound},
		{http.MethodPost, "/api/agents/agent-1/logs", http.StatusNotFound},
		{http.MethodGet, "/api/agents/agent-1/diag", http.StatusNotFound},
		{http.MethodGet, "/api/prices", http.StatusOK},
		{http.MethodGet, "/api/prices/export?start=2026-12-01&end=2026-12-02", http.StatusOK},
		{http.MethodGet, "/api/price-limits", http.StatusOK},
		{http.MethodGet, "/api/sessions", http.StatusOK},
		{http.MethodGet, "/api/history?agent_id=agent-1&battery=ess&hours=24", http.StatusOK},
		{http.MethodGet, "/api/history/coverage?agent_id=agent-1&battery=ess", http.StatusOK},
		{http.MethodGet, "/api/db-stats", http.StatusOK},
		{http.MethodGet, "/api/db/records", http.StatusOK},
		{http.MethodGet, "/api/email/status", http.StatusOK},
		{http.MethodGet, "/api/charger-links", http.StatusOK},
		{http.MethodGet, "/api/charger-sessions", http.StatusOK},
		{http.MethodGet, "/api/recommendation/sites", http.StatusOK},
	}
	writes := []struct{ method, path string }{
		{http.MethodPost, "/api/agents/agent-1/command"},
		{http.MethodPost, "/api/agents/agent-1"},
		{http.MethodPut, "/api/agents/agent-1/config"},
		{http.MethodPost, "/api/agents/agent-1/restart"},
		{http.MethodPost, "/api/agents/agent-1/scan-battery"},
		{http.MethodPost, "/api/agents/agent-1/email-test"},
		{http.MethodPut, "/api/price-limits"},
		{http.MethodPut, "/api/charger-links"},
		{http.MethodPost, "/api/recommendation?agent_id=agent-1&battery=ess"},
	}

	for _, tc := range reads {
		for _, tok := range []string{"", "stale"} {
			if rec := call(mux, tc.method, tc.path, tok); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s token=%q: %d, want 401", tc.method, tc.path, tok, rec.Code)
			}
		}
		if rec := call(mux, tc.method, tc.path, operator); rec.Code != tc.want {
			t.Errorf("%s %s operator: %d, want %d (%s)", tc.method, tc.path, rec.Code, tc.want, strings.TrimSpace(rec.Body.String()))
		}
		if rec := call(mux, tc.method, tc.path, admin); rec.Code != tc.want {
			t.Errorf("%s %s admin: %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
	for _, tc := range writes {
		if rec := call(mux, tc.method, tc.path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s anonymous: %d, want 401", tc.method, tc.path, rec.Code)
		}
		if rec := call(mux, tc.method, tc.path, operator); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s operator: %d, want 403", tc.method, tc.path, rec.Code)
		}
		// The admin gets past the role check; the handler may still refuse
		// the empty body or the missing agent.
		if rec := call(mux, tc.method, tc.path, admin); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("%s %s admin: %d", tc.method, tc.path, rec.Code)
		}
	}
}

// The services keep their own credentials: a UI session does not open them.
func TestServiceRoutesIgnoreUISessions(t *testing.T) {
	_, mux, _, admin := accessServer(t)
	for _, path := range []string{"/api/svc/v1/sites", "/api/site-power"} {
		if rec := call(mux, http.MethodGet, path, admin); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusNotFound {
			t.Errorf("GET %s with a UI session: %d, want 401 or 404", path, rec.Code)
		}
	}
}

func TestUISocketNeedsSession(t *testing.T) {
	srv, mux, operator, _ := accessServer(t)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	base := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ui"

	for _, tok := range []string{"", "stale"} {
		_, resp, err := websocket.DefaultDialer.Dial(base+"?token="+tok, nil)
		if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("token=%q: err=%v resp=%v, want 401", tok, err, resp)
		}
	}

	conn, _, err := websocket.DefaultDialer.Dial(base+"?token="+url.QueryEscape(operator), nil)
	if err != nil {
		t.Fatalf("operator: %v", err)
	}
	defer conn.Close()
	var first struct{ Type string }
	if err := conn.ReadJSON(&first); err != nil || first.Type != "agents.snapshot" {
		t.Fatalf("first message %q, %v", first.Type, err)
	}

	// Signing out closes the socket.
	srv.auth.remove(operator)
	srv.closeEndedUISockets()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
}

// TestNoSignInConfiguredIsClosed: a server with neither OAuth nor the
// fallback (a secret lost in a deploy) lets nobody in; there is no public mode.
func TestNoSignInConfiguredIsClosed(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	srv.auth = newAuthManager("", "", nil, testLogger())
	seedSite(t, srv, "agent-1")
	mux := srv.apiRoutes()
	for _, rt := range [][2]string{{http.MethodGet, "/api/agents"}, {http.MethodPut, "/api/charger-links"}, {http.MethodGet, "/api/auth/me"}} {
		if rec := call(mux, rt[0], rt[1], ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without sign-in configured: %d, want 401", rt[0], rt[1], rec.Code)
		}
	}
	if rec := call(mux, http.MethodPost, "/api/login", ""); rec.Code != http.StatusNotFound {
		t.Errorf("fallback without credentials: %d, want 404", rec.Code)
	}
}

func TestAgentRouteRole(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         role
	}{
		{http.MethodPost, "/api/agents/a1/logs", roleOperator},
		{http.MethodPost, "/api/agents/a1/diag", roleOperator},
		{http.MethodGet, "/api/agents/a1/config", roleOperator},
		{http.MethodPut, "/api/agents/a1/config", roleAdmin},
		{http.MethodPost, "/api/agents/a1/restart", roleAdmin},
		// An agent named like a read route is still a command.
		{http.MethodPost, "/api/agents/logs", roleAdmin},
		{http.MethodPost, "/api/agents/diag/", roleAdmin},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := agentRouteRole(r); got != tc.want {
			t.Errorf("%s %s = %s, want %s", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestSessionExpires(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	srv.auth = newAuthManager("u", "p", nil, testLogger())
	token, _, err := srv.auth.loginLocal("u", "p")
	if err != nil {
		t.Fatal(err)
	}
	mux := srv.apiRoutes()
	if rec := call(mux, http.MethodGet, "/api/agents", token); rec.Code != http.StatusOK {
		t.Fatalf("fresh session: %d", rec.Code)
	}
	srv.auth.now = func() time.Time { return time.Now().Add(sessionDuration + time.Minute) }
	if rec := call(mux, http.MethodGet, "/api/agents", token); rec.Code != http.StatusUnauthorized {
		t.Errorf("expired session: %d, want 401", rec.Code)
	}
}

func TestFallbackLoginThrottled(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	srv.auth = newAuthManager("u", "p", nil, testLogger())
	mux := srv.apiRoutes()
	post := func(body string) int {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body)))
		return rec.Code
	}
	for i := range loginFailLimit {
		if code := post(`{"username":"u","password":"guess"}`); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	if code := post(`{"username":"u","password":"p"}`); code != http.StatusTooManyRequests {
		t.Errorf("after %d failures: %d, want 429", loginFailLimit, code)
	}
	later := time.Now().Add(2 * loginFailWindow)
	srv.auth.now = func() time.Time { return later }
	if code := post(`{"username":"u","password":"p"}`); code != http.StatusOK {
		t.Errorf("after the window: %d, want 200", code)
	}
}

func TestSafeReturnPath(t *testing.T) {
	for in, want := range map[string]string{
		"/sessions":            "/sessions",
		"/devices/a/monitor?x": "/devices/a/monitor?x",
		"":                     "/overview",
		"https://evil.example": "/overview",
		"//evil.example":       "/overview",
		"/\\evil.example":      "/overview",
		"/login?returnUrl=/x":  "/overview",
	} {
		if got := safeReturnPath(in); got != want {
			t.Errorf("safeReturnPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRecheckAfter(t *testing.T) {
	for _, tc := range []struct {
		expiresIn int64
		want      time.Duration
	}{
		{0, oauthRecheck},
		{3600, oauthRecheck},
		{1200, 15 * time.Minute},
		{60, oauthRetry},
	} {
		if got := recheckAfter(tc.expiresIn); got != tc.want {
			t.Errorf("recheckAfter(%d) = %v, want %v", tc.expiresIn, got, tc.want)
		}
	}
}

// fakeIssuer is the part of the evsys-back authorization server gok-cs talks to.
type fakeIssuer struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	n       int
	codes   map[string][2]string // code → challenge, user
	access  map[string]string    // token → user
	refresh map[string]string
	roles   map[string]string
	revoked []string
	broken  bool // answer 500 everywhere
	// userinfoDown answers 502 on userinfo only: the refresh went through.
	userinfoDown bool
}

const (
	fakeClientID = "gok-pi"
	fakeSecret   = "0123456789abcdef0123456789abcdef"
	fakeRedirect = "https://bat.example/api/auth/callback"
)

func newFakeIssuer(t *testing.T) *fakeIssuer {
	f := &fakeIssuer{t: t, codes: map[string][2]string{}, access: map[string]string{}, refresh: map[string]string{}, roles: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/oauth/token", f.token)
	mux.HandleFunc("GET /api/v1/oauth/userinfo", f.userinfo)
	mux.HandleFunc("POST /api/v1/oauth/revoke", f.revoke)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) issuer() string { return f.srv.URL + "/api/v1/oauth" }

func (f *fakeIssuer) oauthError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// approve is the user signing in on the consent page: a code for challenge.
func (f *fakeIssuer) approve(challenge, user string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	code := fmt.Sprintf("code-%d", f.n)
	f.codes[code] = [2]string{challenge, user}
	return code
}

func (f *fakeIssuer) pairLocked(user string) map[string]any {
	f.n++
	at, rt := fmt.Sprintf("at-%d", f.n), fmt.Sprintf("rt-%d", f.n)
	f.access[at] = user
	f.refresh[rt] = user
	return map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": 3600}
}

func (f *fakeIssuer) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.broken {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok || id != fakeClientID || secret != fakeSecret {
		f.oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	_ = r.ParseForm()
	if r.Form.Get("resource") != "https://bat.example" {
		f.oauthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		c, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != c[0] || r.Form.Get("redirect_uri") != fakeRedirect {
			f.oauthError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		_ = json.NewEncoder(w).Encode(f.pairLocked(c[1]))
	case "refresh_token":
		user, ok := f.refresh[r.Form.Get("refresh_token")]
		delete(f.refresh, r.Form.Get("refresh_token"))
		if !ok {
			f.oauthError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		_ = json.NewEncoder(w).Encode(f.pairLocked(user))
	default:
		f.oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (f *fakeIssuer) userinfo(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.userinfoDown {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	user, ok := f.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		f.oauthError(w, http.StatusUnauthorized, "invalid_token")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"sub": user, "username": user, "name": "Name " + user, "role": f.roles[user]})
}

func (f *fakeIssuer) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	tok := r.Form.Get("token")
	f.revoked = append(f.revoked, tok)
	user := f.refresh[tok]
	for k, u := range f.refresh {
		if u == user {
			delete(f.refresh, k)
		}
	}
	for k, u := range f.access {
		if u == user {
			delete(f.access, k)
		}
	}
}

// revokeUser is an admin cutting the user off in evsys-back.
func (f *fakeIssuer) revokeUser(user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, u := range f.refresh {
		if u == user {
			delete(f.refresh, k)
		}
	}
}

func (f *fakeIssuer) setRole(user, r string) {
	f.mu.Lock()
	f.roles[user] = r
	f.mu.Unlock()
}

func (f *fakeIssuer) wasRevoked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.revoked)
}

func oauthServer(t *testing.T, f *fakeIssuer) (*Server, *http.ServeMux) {
	t.Helper()
	srv, _ := newServiceTestServer(t, testServiceToken)
	oc := newOAuthClient(OAuthConfig{Issuer: f.issuer(), ClientID: fakeClientID, ClientSecret: fakeSecret, RedirectURI: fakeRedirect}, testLogger())
	srv.auth = newAuthManager("u", "p", oc, testLogger())
	return srv, srv.apiRoutes()
}

// startSignIn is the browser opening /api/auth/login: it returns the
// authorize URL and the state cookie the browser now holds.
func startSignIn(t *testing.T, mux http.Handler, returnTo string) (*url.URL, *http.Cookie) {
	t.Helper()
	rec := call(mux, http.MethodGet, "/api/auth/login?return="+url.QueryEscape(returnTo), "")
	if rec.Code != http.StatusFound {
		t.Fatalf("login: %d", rec.Code)
	}
	auth, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oauthStateCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.Value != auth.Query().Get("state") || cookie.SameSite != http.SameSiteLaxMode || !cookie.Secure {
		t.Fatalf("state cookie %+v", cookie)
	}
	return auth, cookie
}

// callback is evsys-back sending the browser back, with the cookie it holds (or none).
func callback(mux http.Handler, query url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/auth/callback?"+query.Encode(), nil)
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// signIn walks the browser through /api/auth/login, the consent page and the
// callback, and returns where the callback sent it.
func signIn(t *testing.T, mux http.Handler, f *fakeIssuer, user, returnTo string) *url.URL {
	t.Helper()
	auth, cookie := startSignIn(t, mux, returnTo)
	q := auth.Query()
	if auth.Scheme+"://"+auth.Host+auth.Path != f.issuer()+"/authorize" {
		t.Fatalf("authorize URL %s", auth)
	}
	for k, want := range map[string]string{"response_type": "code", "client_id": fakeClientID, "redirect_uri": fakeRedirect, "code_challenge_method": "S256", "resource": "https://bat.example"} {
		if q.Get(k) != want {
			t.Errorf("authorize %s = %q, want %q", k, q.Get(k), want)
		}
	}
	code := f.approve(q.Get("code_challenge"), user)
	cb := url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {f.issuer()}}
	rec := callback(mux, cb, cookie)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback: %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func me(t *testing.T, mux http.Handler, token string) (AuthMe, int) {
	t.Helper()
	rec := call(mux, http.MethodGet, "/api/auth/me", token)
	var m AuthMe
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
	}
	return m, rec.Code
}

func TestWattbrewsSignIn(t *testing.T) {
	f := newFakeIssuer(t)
	f.setRole("ana", "admin")
	f.setRole("oleg", "operator")
	f.setRole("uma", "user")
	_, mux := oauthServer(t, f)

	for _, tc := range []struct{ user, role string }{{"ana", "admin"}, {"oleg", "operator"}} {
		loc := signIn(t, mux, f, tc.user, "/sessions")
		frag, _ := url.ParseQuery(loc.Fragment)
		if loc.Path != "/login" || frag.Get("session") == "" || frag.Get("return") != "/sessions" {
			t.Fatalf("%s: landed on %s", tc.user, loc)
		}
		m, code := me(t, mux, frag.Get("session"))
		if code != http.StatusOK || m.Role != tc.role || m.Username != tc.user || m.Source != sourceWattbrews {
			t.Errorf("%s: me = %+v (%d), want role %s", tc.user, m, code, tc.role)
		}
	}

	loc := signIn(t, mux, f, "uma", "/overview")
	if loc.Path != "/login" || loc.Query().Get("error") != "forbidden" || loc.Fragment != "" {
		t.Errorf("user role landed on %s, want /login?error=forbidden", loc)
	}
	waitFor(t, func() bool { return f.wasRevoked() == 1 }, "tokens of a user without access revoked")
}

func TestWattbrewsCallbackRefusesReplayAndForgery(t *testing.T) {
	f := newFakeIssuer(t)
	f.setRole("ana", "admin")
	_, mux := oauthServer(t, f)

	for name, q := range map[string]string{
		"unknown state":  "code=x&state=nope",
		"denied consent": "error=access_denied&state=",
	} {
		rec := call(mux, http.MethodGet, "/api/auth/callback?"+q, "")
		if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/login?error=") {
			t.Errorf("%s: %d %s", name, rec.Code, loc)
		}
	}

	auth, cookie := startSignIn(t, mux, "/")
	q := auth.Query()
	code := f.approve(q.Get("code_challenge"), "ana")
	good := url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {f.issuer()}}

	// Finished in another browser: no cookie, or the cookie of another sign-in.
	if loc := callback(mux, good, nil).Header().Get("Location"); loc != "/login?error=expired" {
		t.Errorf("callback without the state cookie: %s", loc)
	}
	if loc := callback(mux, good, &http.Cookie{Name: oauthStateCookie, Value: "other"}).Header().Get("Location"); loc != "/login?error=expired" {
		t.Errorf("callback with another state cookie: %s", loc)
	}

	// The issuer must say who it is; a missing or foreign iss is refused.
	for name, iss := range map[string]string{"foreign iss": "https://evil.example", "missing iss": ""} {
		a, c := startSignIn(t, mux, "/")
		cb := url.Values{"code": {f.approve(a.Query().Get("code_challenge"), "ana")}, "state": {a.Query().Get("state")}}
		if iss != "" {
			cb.Set("iss", iss)
		}
		if loc := callback(mux, cb, c).Header().Get("Location"); loc != "/login?error=failed" {
			t.Errorf("%s: %s", name, loc)
		}
	}

	// A state is good once: the forged callbacks above did not spend it, this one does.
	if loc := callback(mux, good, cookie).Header().Get("Location"); !strings.HasPrefix(loc, "/login#") || !strings.Contains(loc, "session=") {
		t.Errorf("first use of the state: %s", loc)
	}
	if loc := callback(mux, good, cookie).Header().Get("Location"); loc != "/login?error=expired" {
		t.Errorf("replayed state: %s", loc)
	}

	// A code issued for another sign-in's PKCE challenge is refused by the issuer.
	a, c := startSignIn(t, mux, "/")
	cb := url.Values{"code": {f.approve("not-this-challenge", "ana")}, "state": {a.Query().Get("state")}, "iss": {f.issuer()}}
	if loc := callback(mux, cb, c).Header().Get("Location"); loc != "/login?error=failed" {
		t.Errorf("code for another challenge: %s", loc)
	}
}

func TestWattbrewsRecheck(t *testing.T) {
	f := newFakeIssuer(t)
	f.setRole("ana", "admin")
	f.setRole("oleg", "admin")
	srv, mux := oauthServer(t, f)
	ctx := context.Background()

	session := func(user string) string {
		frag, _ := url.ParseQuery(signIn(t, mux, f, user, "/").Fragment)
		return frag.Get("session")
	}
	ana, oleg := session("ana"), session("oleg")

	later := time.Now().Add(time.Hour)
	srv.auth.now = func() time.Time { return later }

	// evsys-back unreachable: sessions stay and are retried.
	f.mu.Lock()
	f.broken = true
	f.mu.Unlock()
	srv.auth.recheck(ctx)
	if _, code := me(t, mux, ana); code != http.StatusOK {
		t.Fatalf("session dropped on a network error: %d", code)
	}
	f.mu.Lock()
	f.broken = false
	f.mu.Unlock()

	// The refresh goes through and rotates the tokens, then userinfo fails:
	// the new refresh token must be kept, or the retry signs the user out.
	f.mu.Lock()
	f.userinfoDown = true
	f.mu.Unlock()
	later = later.Add(2 * time.Minute)
	srv.auth.recheck(ctx)
	f.mu.Lock()
	f.userinfoDown = false
	f.mu.Unlock()
	later = later.Add(2 * time.Minute)
	srv.auth.recheck(ctx)
	if _, code := me(t, mux, ana); code != http.StatusOK {
		t.Fatalf("session lost after a userinfo blip: %d", code)
	}

	// ana is demoted, oleg cut off.
	f.setRole("ana", "operator")
	f.revokeUser("oleg")
	later = later.Add(time.Hour)
	srv.auth.recheck(ctx)

	if m, code := me(t, mux, ana); code != http.StatusOK || m.Role != "operator" {
		t.Errorf("demoted admin: %+v (%d), want operator", m, code)
	}
	if _, code := me(t, mux, oleg); code != http.StatusUnauthorized {
		t.Errorf("revoked user still signed in: %d", code)
	}

	// A role without access ends the session too.
	f.setRole("ana", "user")
	later = later.Add(time.Hour)
	srv.auth.recheck(ctx)
	if _, code := me(t, mux, ana); code != http.StatusUnauthorized {
		t.Errorf("user role still signed in: %d", code)
	}
}

func TestSignOutRevokes(t *testing.T) {
	f := newFakeIssuer(t)
	f.setRole("ana", "admin")
	_, mux := oauthServer(t, f)
	frag, _ := url.ParseQuery(signIn(t, mux, f, "ana", "/").Fragment)
	token := frag.Get("session")

	if rec := call(mux, http.MethodPost, "/api/auth/logout", token); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}
	if _, code := me(t, mux, token); code != http.StatusUnauthorized {
		t.Errorf("session alive after logout: %d", code)
	}
	waitFor(t, func() bool { return f.wasRevoked() == 1 }, "grant revoked on sign-out")
}

func TestAuthMethodsAndFallback(t *testing.T) {
	f := newFakeIssuer(t)
	_, mux := oauthServer(t, f)
	var m AuthMethods
	if err := json.Unmarshal(call(mux, http.MethodGet, "/api/auth/methods", "").Body.Bytes(), &m); err != nil || !m.Wattbrews || !m.Local {
		t.Errorf("methods = %+v, %v", m, err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"u","password":"p"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var lr LoginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lr); err != nil || lr.Token == "" {
		t.Fatalf("fallback login: %d %s", rec.Code, rec.Body)
	}
	if got, _ := me(t, mux, lr.Token); got.Role != "admin" || got.Source != sourceLocal {
		t.Errorf("fallback session = %+v, want admin/local", got)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"u","password":"x"}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", rec.Code)
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
