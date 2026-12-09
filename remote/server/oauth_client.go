package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OAuthConfig is sign-in with Wattbrews accounts: gok-cs is a confidential
// client of the evsys-back authorization server. Endpoints are derived from
// Issuer, which is https://wattbrews.me/api/v1/oauth in production.
type OAuthConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURI is gok-cs's own /api/auth/callback as registered for the client.
	RedirectURI string
	// Resource is the audience the tokens are issued for; empty means the
	// origin of RedirectURI.
	Resource string
}

func (c OAuthConfig) enabled() bool {
	return c.Issuer != "" && c.ClientID != "" && c.ClientSecret != "" && c.RedirectURI != ""
}

const (
	oauthPendingTTL = 10 * time.Minute
	oauthMaxPending = 1000
	oauthTimeout    = 15 * time.Second
)

// errOAuthRefused marks an answer of the authorization server that will not
// change on retry: a bad grant, a revoked token, a user who lost access. Any
// other error (network, 5xx) is worth retrying.
var errOAuthRefused = errors.New("refused by the authorization server")

type oauthTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

type oauthUserInfo struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Role     string `json:"role"`
}

type pendingLogin struct {
	verifier  string
	returnTo  string
	expiresAt time.Time
}

// oauthClient runs the authorization code flow with PKCE against evsys-back.
// The PKCE verifier and the page to return to stay on the server, keyed by
// the state parameter.
type oauthClient struct {
	cfg  OAuthConfig
	http *http.Client
	log  *slog.Logger
	now  func() time.Time

	mu      sync.Mutex
	pending map[string]pendingLogin
}

func newOAuthClient(cfg OAuthConfig, log *slog.Logger) *oauthClient {
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	if cfg.Resource == "" {
		if u, err := url.Parse(cfg.RedirectURI); err == nil {
			cfg.Resource = u.Scheme + "://" + u.Host
		}
	}
	return &oauthClient{
		cfg:     cfg,
		http:    &http.Client{Timeout: oauthTimeout},
		log:     log,
		now:     time.Now,
		pending: make(map[string]pendingLogin),
	}
}

// oauthStateCookie carries the state of a sign-in in progress, so the
// callback is accepted only in the browser that started it.
const oauthStateCookie = "gok_oauth_state"

func (c *oauthClient) stateCookie(state string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     oauthStateCookie,
		Value:    state,
		Path:     "/api/auth/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   strings.HasPrefix(c.cfg.RedirectURI, "https://"),
		SameSite: http.SameSiteLaxMode,
	}
}

// start records a new sign-in and returns the authorize URL to send the
// browser to and the state to bind to the browser.
func (c *oauthClient) start(returnTo string) (string, string, error) {
	state, err := randomString(24)
	if err != nil {
		return "", "", err
	}
	verifier, err := randomString(48)
	if err != nil {
		return "", "", err
	}
	now := c.now()
	c.mu.Lock()
	for k, p := range c.pending {
		if now.After(p.expiresAt) {
			delete(c.pending, k)
		}
	}
	// Full: the oldest goes, so a flood of starts cannot lock everyone out.
	for len(c.pending) >= oauthMaxPending {
		var oldest string
		for k, p := range c.pending {
			if oldest == "" || p.expiresAt.Before(c.pending[oldest].expiresAt) {
				oldest = k
			}
		}
		delete(c.pending, oldest)
	}
	c.pending[state] = pendingLogin{verifier: verifier, returnTo: returnTo, expiresAt: now.Add(oauthPendingTTL)}
	c.mu.Unlock()

	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.cfg.ClientID},
		"redirect_uri":          {c.cfg.RedirectURI},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"resource":              {c.cfg.Resource},
	}
	return c.cfg.Issuer + "/authorize?" + q.Encode(), state, nil
}

// claim takes the pending sign-in for state; each state works once.
func (c *oauthClient) claim(state string) (pendingLogin, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pending[state]
	delete(c.pending, state)
	if !ok || c.now().After(p.expiresAt) {
		return pendingLogin{}, false
	}
	return p, true
}

func (c *oauthClient) exchange(ctx context.Context, code, verifier string) (oauthTokens, error) {
	return c.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {c.cfg.RedirectURI},
		"resource":      {c.cfg.Resource},
	})
}

// refresh trades a refresh token for a new pair; evsys-back rotates it, so
// the old one is spent whatever the outcome.
func (c *oauthClient) refresh(ctx context.Context, refreshToken string) (oauthTokens, error) {
	return c.token(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"resource":      {c.cfg.Resource},
	})
}

func (c *oauthClient) token(ctx context.Context, form url.Values) (oauthTokens, error) {
	var tokens oauthTokens
	if err := c.post(ctx, "/token", form, &tokens); err != nil {
		return oauthTokens{}, err
	}
	if tokens.AccessToken == "" {
		return oauthTokens{}, errors.New("token response without access_token")
	}
	return tokens, nil
}

func (c *oauthClient) userInfo(ctx context.Context, accessToken string) (oauthUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.Issuer+"/userinfo", nil)
	if err != nil {
		return oauthUserInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	var info oauthUserInfo
	if err := c.do(req, &info); err != nil {
		return oauthUserInfo{}, err
	}
	return info, nil
}

// revoke ends the grant behind token at evsys-back: both tokens of the pair.
func (c *oauthClient) revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return c.post(ctx, "/revoke", url.Values{"token": {token}}, nil)
}

func (c *oauthClient) post(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Issuer+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.cfg.ClientID, c.cfg.ClientSecret)
	return c.do(req, out)
}

func (c *oauthClient) do(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(body, &e)
		return fmt.Errorf("%w: %s %s: %d %s %s", errOAuthRefused, req.Method, req.URL.Path, resp.StatusCode, e.Error, e.Description)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: status %d", req.Method, req.URL.Path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s %s: decode: %w", req.Method, req.URL.Path, err)
	}
	return nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
