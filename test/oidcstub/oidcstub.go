// Package oidcstub is a minimal OpenID Connect provider for development and
// tests. There are no passwords: the login page lists preset users and
// picking one logs in as them. It never belongs in a deployment.
//
// Supported: discovery, JWKS, authorization code flow with PKCE (S256 only),
// client_secret_basic / client_secret_post, userinfo, RP-initiated logout.
package oidcstub

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

type User struct {
	Sub    string
	Name   string
	Email  string
	Groups []string
}

// DefaultUsers cover each ratatosk role (groups match the dev config).
var DefaultUsers = []User{
	{Sub: "admin", Name: "Ada Admin", Email: "admin@example.com", Groups: []string{"ratatosk_admins"}},
	{Sub: "viewer", Name: "Vic Viewer", Email: "viewer@example.com", Groups: []string{"ratatosk"}},
	{Sub: "outsider", Name: "Olly Outsider", Email: "outsider@example.com"},
}

type Options struct {
	ClientID     string
	ClientSecret string // empty: any secret is accepted
	Users        []User // default DefaultUsers
	// AutoLogin logs in as this subject without showing the picker.
	AutoLogin string
}

type Provider struct {
	issuer string
	opts   Options
	key    *rsa.PrivateKey
	signer jose.Signer
	mux    *http.ServeMux

	mu     sync.Mutex
	codes  map[string]grant
	tokens map[string]string // access token -> sub
}

type grant struct {
	sub, redirectURI, nonce, challenge string
	exp                                time.Time
}

const keyID = "stub"

// New creates a provider whose issuer is the given base URL.
func New(issuer string, o Options) (*Provider, error) {
	if o.Users == nil {
		o.Users = DefaultUsers
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", keyID))
	if err != nil {
		return nil, err
	}
	p := &Provider{
		issuer: strings.TrimRight(issuer, "/"), opts: o, key: key, signer: signer,
		codes: map[string]grant{}, tokens: map[string]string{}, mux: http.NewServeMux(),
	}
	p.mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	p.mux.HandleFunc("GET /jwks", p.jwks)
	p.mux.HandleFunc("GET /authorize", p.authorize)
	p.mux.HandleFunc("POST /token", p.token)
	p.mux.HandleFunc("GET /userinfo", p.userinfo)
	p.mux.HandleFunc("GET /logout", p.logout)
	return p, nil
}

// NewServer starts a provider on a local test server, closed with the test.
func NewServer(t testing.TB, o Options) (*Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	p, err := New("http://"+srv.Listener.Addr().String(), o)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = p
	srv.Start()
	t.Cleanup(srv.Close)
	return p, srv
}

func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) { p.mux.ServeHTTP(w, r) }

func (p *Provider) Issuer() string { return p.issuer }

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.issuer,
		"authorization_endpoint":                p.issuer + "/authorize",
		"token_endpoint":                        p.issuer + "/token",
		"userinfo_endpoint":                     p.issuer + "/userinfo",
		"jwks_uri":                              p.issuer + "/jwks",
		"end_session_endpoint":                  p.issuer + "/logout",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"scopes_supported":                      []string{"openid", "profile", "email", "groups"},
		"claims_supported":                      []string{"sub", "name", "email", "preferred_username", "groups"},
	})
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &p.key.PublicKey, KeyID: keyID, Algorithm: "RS256", Use: "sig"},
	}})
}

var picker = template.Must(template.New("").Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>OIDC stub login</title>
<style>body{font:16px system-ui;max-width:28rem;margin:4rem auto;padding:0 1rem}
a{display:block;padding:.75rem 1rem;margin:.5rem 0;border:1px solid #8884;border-radius:.5rem;text-decoration:none;color:inherit}
a:hover{background:#8882}small{opacity:.7}</style>
<h1>Sign in as</h1>
<p><small>Development OIDC stub. No passwords.</small></p>
{{range .}}<a href="{{.URL}}"><b>{{.Name}}</b> <small>{{.Sub}} · groups: {{if .Groups}}{{range $i, $g := .Groups}}{{if $i}}, {{end}}{{$g}}{{end}}{{else}}none{{end}}</small></a>
{{end}}`))

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect := q.Get("redirect_uri")
	if u, err := url.Parse(redirect); err != nil || !u.IsAbs() {
		http.Error(w, "redirect_uri must be an absolute URL", http.StatusBadRequest)
		return
	}
	switch {
	case q.Get("client_id") != p.opts.ClientID:
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	case q.Get("response_type") != "code":
		http.Error(w, "only response_type=code is supported", http.StatusBadRequest)
		return
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		http.Error(w, "PKCE with S256 is required", http.StatusBadRequest)
		return
	case !slices.Contains(strings.Fields(q.Get("scope")), "openid"):
		http.Error(w, "scope must include openid", http.StatusBadRequest)
		return
	}

	sub := q.Get("user")
	if sub == "" {
		sub = p.opts.AutoLogin
	}
	if sub == "" {
		type choice struct {
			User
			URL string
		}
		var choices []choice
		for _, u := range p.opts.Users {
			cq := r.URL.Query()
			cq.Set("user", u.Sub)
			choices = append(choices, choice{u, "/authorize?" + cq.Encode()})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		picker.Execute(w, choices)
		return
	}
	if _, ok := p.user(sub); !ok {
		http.Error(w, "unknown user "+sub, http.StatusBadRequest)
		return
	}

	code := randomString()
	p.mu.Lock()
	p.codes[code] = grant{sub: sub, redirectURI: redirect, nonce: q.Get("nonce"),
		challenge: q.Get("code_challenge"), exp: time.Now().Add(time.Minute)}
	p.mu.Unlock()

	u, _ := url.Parse(redirect)
	rq := u.Query()
	rq.Set("code", code)
	if s := q.Get("state"); s != "" {
		rq.Set("state", s)
	}
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	fail := func(code, desc string) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code, "error_description": desc})
	}
	if err := r.ParseForm(); err != nil {
		fail("invalid_request", err.Error())
		return
	}
	id, secret, ok := r.BasicAuth()
	if ok {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != p.opts.ClientID || (p.opts.ClientSecret != "" &&
		subtle.ConstantTimeCompare([]byte(secret), []byte(p.opts.ClientSecret)) != 1) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		fail("unsupported_grant_type", "only authorization_code")
		return
	}

	// A code is consumed only by a successful exchange: oauth2 clients that
	// auto-detect the auth style retry a failed exchange with the same code.
	p.mu.Lock()
	g, ok := p.codes[r.PostForm.Get("code")]
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	switch {
	case !ok || time.Now().After(g.exp):
		fail("invalid_grant", "unknown, used or expired code")
		return
	case r.PostForm.Get("redirect_uri") != g.redirectURI:
		fail("invalid_grant", "redirect_uri mismatch")
		return
	case base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge:
		fail("invalid_grant", "PKCE verification failed")
		return
	}

	user, _ := p.user(g.sub)
	now := time.Now()
	claims := p.claims(user)
	claims["iss"], claims["aud"] = p.issuer, p.opts.ClientID
	claims["iat"], claims["exp"], claims["auth_time"] = now.Unix(), now.Add(time.Hour).Unix(), now.Unix()
	if g.nonce != "" {
		claims["nonce"] = g.nonce
	}
	payload, _ := json.Marshal(claims)
	jws, err := p.signer.Sign(payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idToken, _ := jws.CompactSerialize()

	access := randomString()
	p.mu.Lock()
	if _, ok := p.codes[r.PostForm.Get("code")]; !ok {
		p.mu.Unlock()
		fail("invalid_grant", "code already used")
		return
	}
	delete(p.codes, r.PostForm.Get("code"))
	p.tokens[access] = user.Sub
	p.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": 3600, "id_token": idToken,
	})
}

func (p *Provider) userinfo(w http.ResponseWriter, r *http.Request) {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	p.mu.Lock()
	sub, ok := p.tokens[tok]
	p.mu.Unlock()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	u, _ := p.user(sub)
	writeJSON(w, http.StatusOK, p.claims(u))
}

func (p *Provider) logout(w http.ResponseWriter, r *http.Request) {
	if next := r.URL.Query().Get("post_logout_redirect_uri"); next != "" {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	w.Write([]byte("signed out\n"))
}

func (p *Provider) claims(u User) map[string]any {
	groups := u.Groups
	if groups == nil {
		groups = []string{}
	}
	return map[string]any{
		"sub": u.Sub, "name": u.Name, "preferred_username": u.Sub,
		"email": u.Email, "email_verified": true, "groups": groups,
	}
}

func (p *Provider) user(sub string) (User, bool) {
	i := slices.IndexFunc(p.opts.Users, func(u User) bool { return u.Sub == sub })
	if i < 0 {
		return User{}, false
	}
	return p.opts.Users[i], true
}

func randomString() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
