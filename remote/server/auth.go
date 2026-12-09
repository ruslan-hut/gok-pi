package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	headerAuthToken = "X-Auth-Token"
	sessionDuration = 24 * time.Hour

	// oauthRecheck bounds how long a role read from evsys-back is trusted;
	// the access token (≤ 1 h) is refreshed before it runs out in any case.
	oauthRecheck      = 30 * time.Minute
	oauthRecheckEarly = 5 * time.Minute
	oauthRetry        = time.Minute
)

// role is what a UI session may do; a higher role includes the lower ones.
type role int

const (
	roleNone role = iota
	roleOperator
	roleAdmin
)

func (r role) String() string {
	switch r {
	case roleAdmin:
		return "admin"
	case roleOperator:
		return "operator"
	}
	return "none"
}

// parseRole maps an evsys-back role; anything but admin and operator has no access.
func parseRole(s string) role {
	switch s {
	case "admin":
		return roleAdmin
	case "operator":
		return roleOperator
	}
	return roleNone
}

// Where a session came from.
const (
	sourceWattbrews = "wattbrews"
	sourceLocal     = "local"
)

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type LoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AuthMe is who the session belongs to, for the UI.
type AuthMe struct {
	Username  string     `json:"username"`
	Name      string     `json:"name,omitempty"`
	Role      string     `json:"role"`
	Source    string     `json:"source"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// AuthMethods tells the sign-in page which ways in exist.
type AuthMethods struct {
	Wattbrews bool `json:"wattbrews"`
	Local     bool `json:"local"`
}

type session struct {
	token     string
	username  string
	name      string
	role      role
	source    string
	expiresAt time.Time

	// Wattbrews sessions: the tokens stay here, the browser only holds the
	// session token.
	accessToken  string
	refreshToken string
	recheckAt    time.Time
	rechecking   bool
}

func (s *session) me() AuthMe {
	m := AuthMe{Username: s.username, Name: s.name, Role: s.role.String(), Source: s.source}
	if !s.expiresAt.IsZero() {
		at := s.expiresAt
		m.ExpiresAt = &at
	}
	return m
}

// authManager holds UI sessions in memory: a restart signs everyone out.
type authManager struct {
	username string
	password string
	oauth    *oauthClient
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	sessions map[string]*session

	// Failed fallback sign-ins in the current window; past loginFailLimit
	// the fallback refuses everyone until the window ends.
	failMu     sync.Mutex
	failWindow time.Time
	failCount  int
}

const (
	loginFailWindow = time.Minute
	loginFailLimit  = 10
)

func newAuthManager(username, password string, oauth *oauthClient, log *slog.Logger) *authManager {
	return &authManager{
		username: username,
		password: password,
		oauth:    oauth,
		log:      log,
		now:      time.Now,
		sessions: make(map[string]*session),
	}
}

func (am *authManager) localEnabled() bool { return am.username != "" && am.password != "" }

// configured reports whether anyone can sign in at all. Without it the
// dashboard is closed: there is no public mode.
func (am *authManager) configured() bool { return am.localEnabled() || am.oauth != nil }

// loginThrottled counts a failed fallback sign-in, or with failed=false only
// checks, and reports whether the fallback is closed for the current window.
func (am *authManager) loginThrottled(failed bool) bool {
	am.failMu.Lock()
	defer am.failMu.Unlock()
	now := am.now()
	if now.Sub(am.failWindow) > loginFailWindow {
		am.failWindow, am.failCount = now, 0
	}
	if failed {
		am.failCount++
	}
	return am.failCount >= loginFailLimit
}

func (am *authManager) newSession(s *session) (string, error) {
	token, err := randomString(32)
	if err != nil {
		return "", err
	}
	s.token = token
	s.expiresAt = am.now().Add(sessionDuration)
	am.mu.Lock()
	am.sessions[token] = s
	am.mu.Unlock()
	am.log.Info("ui sign-in", slog.String("user", s.username), slog.String("role", s.role.String()), slog.String("source", s.source))
	return token, nil
}

// loginLocal is the fallback sign-in from the config; it is an admin.
func (am *authManager) loginLocal(username, password string) (string, time.Time, error) {
	if !am.localEnabled() {
		return "", time.Time{}, errors.New("fallback sign-in not configured")
	}
	// Constant time, both checks always run: timing must not tell which half was wrong.
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(am.username)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(password), []byte(am.password)) == 1
	if !userOK || !passOK {
		return "", time.Time{}, errors.New("invalid credentials")
	}
	s := &session{username: username, role: roleAdmin, source: sourceLocal}
	token, err := am.newSession(s)
	return token, s.expiresAt, err
}

// authenticate resolves a session token.
func (am *authManager) authenticate(token string) (AuthMe, role, bool) {
	if token == "" {
		return AuthMe{}, roleNone, false
	}
	am.mu.Lock()
	defer am.mu.Unlock()
	s, ok := am.sessions[token]
	if !ok {
		return AuthMe{}, roleNone, false
	}
	if am.now().After(s.expiresAt) {
		delete(am.sessions, token)
		return AuthMe{}, roleNone, false
	}
	return s.me(), s.role, true
}

// remove ends a session and returns it, so its tokens can be revoked.
func (am *authManager) remove(token string) *session {
	am.mu.Lock()
	defer am.mu.Unlock()
	s, ok := am.sessions[token]
	if !ok {
		return nil
	}
	delete(am.sessions, token)
	return s
}

func (am *authManager) sweep() {
	now := am.now()
	am.mu.Lock()
	defer am.mu.Unlock()
	for token, s := range am.sessions {
		if now.After(s.expiresAt) {
			delete(am.sessions, token)
		}
	}
}

// recheck refreshes the tokens of Wattbrews sessions that are due and reads
// the role again. A refused refresh, a revoked grant or a role without access
// ends the session; a network failure is retried a minute later.
func (am *authManager) recheck(ctx context.Context) {
	if am.oauth == nil {
		return
	}
	now := am.now()
	type due struct{ token, refresh string }
	var list []due
	am.mu.Lock()
	for token, s := range am.sessions {
		if s.source == sourceWattbrews && !s.rechecking && !now.Before(s.recheckAt) {
			s.rechecking = true
			list = append(list, due{token, s.refreshToken})
		}
	}
	am.mu.Unlock()

	for _, d := range list {
		tokens, info, err := am.fetchRole(ctx, d.refresh)
		am.mu.Lock()
		s, ok := am.sessions[d.token]
		if !ok {
			// Signed out meanwhile: the refresh rotated the grant, revoke the new one.
			am.mu.Unlock()
			am.revokeAsync(tokens.RefreshToken)
			continue
		}
		s.rechecking = false
		r := parseRole(info.Role)
		switch {
		case err != nil && !errors.Is(err, errOAuthRefused):
			// A refresh that went through spent the old refresh token: keep
			// the new pair, or the retry would be refused and sign the user out.
			if tokens.RefreshToken != "" {
				s.accessToken, s.refreshToken = tokens.AccessToken, tokens.RefreshToken
			}
			s.recheckAt = am.now().Add(oauthRetry)
			am.mu.Unlock()
			am.log.Warn("ui session recheck failed; retrying", slog.String("user", s.username), slog.Any("error", err))
			continue
		case err != nil || r == roleNone:
			delete(am.sessions, d.token)
			am.mu.Unlock()
			am.log.Info("ui session ended by wattbrews", slog.String("user", s.username), slog.String("role", info.Role), slog.Any("error", err))
			am.revokeAsync(tokens.RefreshToken)
			continue
		}
		if r != s.role {
			am.log.Info("ui session role changed", slog.String("user", s.username), slog.String("from", s.role.String()), slog.String("to", r.String()))
		}
		s.role = r
		s.name = info.Name
		s.accessToken = tokens.AccessToken
		if tokens.RefreshToken != "" {
			s.refreshToken = tokens.RefreshToken
		}
		s.recheckAt = am.now().Add(recheckAfter(tokens.ExpiresIn))
		am.mu.Unlock()
	}
}

func (am *authManager) fetchRole(ctx context.Context, refreshToken string) (oauthTokens, oauthUserInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, oauthTimeout)
	defer cancel()
	tokens, err := am.oauth.refresh(ctx, refreshToken)
	if err != nil {
		return oauthTokens{}, oauthUserInfo{}, err
	}
	info, err := am.oauth.userInfo(ctx, tokens.AccessToken)
	if err != nil {
		return tokens, oauthUserInfo{}, err
	}
	return tokens, info, nil
}

// recheckAfter is when to look again: well before the access token expires,
// and no later than oauthRecheck.
func recheckAfter(expiresIn int64) time.Duration {
	d := oauthRecheck
	if expiresIn > 0 {
		if left := time.Duration(expiresIn)*time.Second - oauthRecheckEarly; left < d {
			d = left
		}
	}
	return max(d, oauthRetry)
}

func (am *authManager) revokeAsync(token string) {
	if am.oauth == nil || token == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), oauthTimeout)
		defer cancel()
		if err := am.oauth.revoke(ctx, token); err != nil {
			am.log.Warn("revoke wattbrews token", slog.Any("error", err))
		}
	}()
}

// runAuth sweeps expired sessions, rechecks Wattbrews roles and closes UI
// sockets whose session has ended.
func (s *Server) runAuth(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.auth.sweep()
			s.auth.recheck(ctx)
			s.closeEndedUISockets()
		}
	}
}

// requireRole lets a request through with a session of at least min: no
// session is 401, a lower role 403.
func (s *Server) requireRole(min role, next http.HandlerFunc) http.HandlerFunc {
	return s.requireRoleFor(func(*http.Request) role { return min }, next)
}

func (s *Server) requireRoleFor(need func(*http.Request) role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, have, ok := s.auth.authenticate(r.Header.Get(headerAuthToken))
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if have < need(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// readOrWrite: reading needs an operator, anything else an admin.
func readOrWrite(r *http.Request) role {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return roleOperator
	}
	return roleAdmin
}

// agentRouteRole is readOrWrite for /api/agents/{id}/…, where logs and
// diagnostics are reads that may come as POST.
func agentRouteRole(r *http.Request) role {
	segs := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/agents/"), "/"), "/")
	if len(segs) == 2 && (segs[1] == "logs" || segs[1] == "diag") {
		return roleOperator
	}
	return readOrWrite(r)
}

func (s *Server) hasRole(r *http.Request, min role) bool {
	_, have, ok := s.auth.authenticate(r.Header.Get(headerAuthToken))
	return ok && have >= min
}

// handleLogin is the fallback sign-in with the username and password from the config.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.auth.localEnabled() {
		http.Error(w, "fallback sign-in not configured", http.StatusNotFound)
		return
	}
	if s.auth.loginThrottled(false) {
		http.Error(w, "too many failed sign-ins, try again later", http.StatusTooManyRequests)
		return
	}
	var req LoginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	token, expiresAt, err := s.auth.loginLocal(req.Username, req.Password)
	if err != nil {
		if s.auth.loginThrottled(true) {
			s.log.Warn("fallback sign-in closed for a minute after repeated failures")
		}
		s.log.Warn("fallback sign-in refused")
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	writeJSON(w, s.log, LoginResponse{Token: token, ExpiresAt: expiresAt})
}

func (s *Server) handleAuthMethods(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.log, AuthMethods{Wattbrews: s.auth.oauth != nil, Local: s.auth.localEnabled()})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	me, _, ok := s.auth.authenticate(r.Header.Get(headerAuthToken))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeJSON(w, s.log, me)
}

// handleAuthLogout ends the session and revokes its Wattbrews grant.
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if sess := s.auth.remove(r.Header.Get(headerAuthToken)); sess != nil {
		s.auth.revokeAsync(sess.refreshToken)
		s.log.Info("ui sign-out", slog.String("user", sess.username))
		s.closeEndedUISockets()
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleOAuthLogin sends the browser to evsys-back to sign in. ?return= is
// the page to come back to, a path on this site.
func (s *Server) handleOAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.auth.oauth == nil {
		redirectToLogin(w, r, "unavailable")
		return
	}
	target, state, err := s.auth.oauth.start(safeReturnPath(r.URL.Query().Get("return")))
	if err != nil {
		s.log.Error("start wattbrews sign-in", slog.Any("error", err))
		redirectToLogin(w, r, "failed")
		return
	}
	// The state is bound to this browser: a callback URL finished in another
	// browser (a forwarded or leaked link) is refused.
	http.SetCookie(w, s.auth.oauth.stateCookie(state, int(oauthPendingTTL/time.Second)))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

// handleOAuthCallback finishes the sign-in: the code is exchanged here with
// the client secret and PKCE verifier, the role read from userinfo, and the
// browser gets a gok-cs session token in the URL fragment of /login.
func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	oc := s.auth.oauth
	if oc == nil {
		redirectToLogin(w, r, "unavailable")
		return
	}
	q := r.URL.Query()
	state := q.Get("state")
	http.SetCookie(w, oc.stateCookie("", -1))
	if c, err := r.Cookie(oauthStateCookie); err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		redirectToLogin(w, r, "expired")
		return
	}
	pending, ok := oc.claim(state)
	if !ok {
		redirectToLogin(w, r, "expired")
		return
	}
	if e := q.Get("error"); e != "" {
		s.log.Info("wattbrews sign-in not completed", slog.String("error", e), slog.String("description", q.Get("error_description")))
		if e == "access_denied" {
			redirectToLogin(w, r, "denied")
		} else {
			redirectToLogin(w, r, "failed")
		}
		return
	}
	// evsys-back always sends iss (RFC 9207); a missing one is not trusted.
	if iss := q.Get("iss"); iss != oc.cfg.Issuer {
		s.log.Warn("wattbrews callback from another issuer", slog.String("iss", iss))
		redirectToLogin(w, r, "failed")
		return
	}
	code := q.Get("code")
	if code == "" {
		redirectToLogin(w, r, "failed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), oauthTimeout)
	defer cancel()
	tokens, err := oc.exchange(ctx, code, pending.verifier)
	if err != nil {
		s.log.Error("wattbrews code exchange", slog.Any("error", err))
		redirectToLogin(w, r, "failed")
		return
	}
	info, err := oc.userInfo(ctx, tokens.AccessToken)
	if err != nil {
		s.log.Error("wattbrews userinfo", slog.Any("error", err))
		s.auth.revokeAsync(tokens.RefreshToken)
		// evsys-back refuses userinfo to a user who is not admin or operator.
		if errors.Is(err, errOAuthRefused) {
			redirectToLogin(w, r, "forbidden")
		} else {
			redirectToLogin(w, r, "failed")
		}
		return
	}
	r0 := parseRole(info.Role)
	if r0 == roleNone {
		s.log.Info("wattbrews sign-in without access", slog.String("user", info.Username), slog.String("role", info.Role))
		s.auth.revokeAsync(tokens.RefreshToken)
		redirectToLogin(w, r, "forbidden")
		return
	}
	token, err := s.auth.newSession(&session{
		username:     info.Username,
		name:         info.Name,
		role:         r0,
		source:       sourceWattbrews,
		accessToken:  tokens.AccessToken,
		refreshToken: tokens.RefreshToken,
		recheckAt:    s.auth.now().Add(recheckAfter(tokens.ExpiresIn)),
	})
	if err != nil {
		s.log.Error("create ui session", slog.Any("error", err))
		redirectToLogin(w, r, "failed")
		return
	}
	// The fragment never reaches a server or a log; the UI takes the token
	// from it and replaces the URL.
	frag := url.Values{"session": {token}, "return": {pending.returnTo}}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login#"+frag.Encode(), http.StatusFound)
}

func redirectToLogin(w http.ResponseWriter, r *http.Request, reason string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login?error="+url.QueryEscape(reason), http.StatusFound)
}

// safeReturnPath keeps ?return= to a path on this site, so the sign-in cannot
// be used to redirect elsewhere.
func safeReturnPath(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") || strings.HasPrefix(p, "/login") {
		return "/overview"
	}
	return p
}
