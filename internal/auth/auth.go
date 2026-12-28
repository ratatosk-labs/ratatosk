// Package auth signs users in through OIDC (authorization code +
// PKCE; the role comes from the groups claim at login), as the one local
// admin, or not at all, and keeps them in an encrypted session cookie.
package auth

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"ratatosk/internal/config"
)

type Role string

const (
	Admin  Role = "admin"
	Viewer Role = "viewer"
)

// User is the signed-in user of a request.
type User struct {
	Sub   string `json:"sub"`
	Name  string `json:"name"`
	Role  Role   `json:"role"`
	Scope string `json:"-"` // an API key's: config.ScopeRead or ScopeRequests
}

type session struct {
	User
	Exp   int64  `json:"exp"`
	Login int64  `json:"login"`        // when the user signed in: renewals stop maxSession after it
	PW    string `json:"pw,omitempty"` // local admin: the password it was issued under
}

type loginState struct {
	State, Nonce, Verifier, Next string
	Exp                          int64
}

const (
	sessionCookie = "ratatosk_session"
	stateCookie   = "ratatosk_login"
	sessionTTL    = 7 * 24 * time.Hour
	renewAfter    = 24 * time.Hour      // sliding expiry: re-issue at most daily
	maxSession    = 30 * 24 * time.Hour // sign in again after this, so roles from the provider apply
)

type Auth struct {
	cfg    config.Auth
	public string
	secret string
	aead   cipher.AEAD
	secure bool
	now    func() time.Time

	store     Store
	failDelay time.Duration

	mu        sync.Mutex
	provider  *oidc.Provider
	hash      string                // local admin's password hash
	setupCode string                // local, while no admin exists
	conf      func() *config.Config // the config in effect, for the declared API keys
	keyHashes map[string]string     // made keys' hashes by name, read on first use; "": none
	used      map[string]time.Time  // each key's last use

	loginMu sync.Mutex // local logins run one at a time
}

// Store keeps the local admin's password hash.
type Store interface {
	Secret(ctx context.Context, name string) (string, error)
	SetSecret(ctx context.Context, name, value string) error
}

// NewAEAD derives a key for purpose from the session key (HKDF-SHA256), so
// each use of the session key gets its own, and makes an AES-GCM of it.
func NewAEAD(sessionKey []byte, purpose string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, sessionKey, nil, purpose, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// New prepares login for the configured mode. An OIDC provider is
// discovered on first use, so ratatosk starts while the issuer is down.
// sessionKey encrypts cookies.
func New(ctx context.Context, c *config.Config, sessionKey []byte, st Store) (*Auth, error) {
	aead, err := NewAEAD(sessionKey, "ratatosk session cookies")
	if err != nil {
		return nil, err
	}
	public := strings.TrimRight(c.Server.PublicURL, "/")
	a := &Auth{cfg: c.Auth, public: public, secret: c.Secrets.OIDCClientSecret, aead: aead,
		secure: strings.HasPrefix(public, "https://"), now: time.Now, store: st, failDelay: time.Second}
	a.conf = func() *config.Config { return c }
	a.keyHashes, a.used = map[string]string{}, map[string]time.Time{}
	switch c.Auth.Mode {
	case config.AuthLocal:
		if a.hash, err = st.Secret(ctx, AdminSecret); err != nil {
			return nil, err
		}
		if a.hash == "" {
			a.setupCode = rand.Text()
			slog.Warn("no admin account yet: open ratatosk and create it with this setup code", "code", a.setupCode)
		}
	case config.AuthNone:
		slog.Warn("auth.mode is none: everyone who can reach ratatosk acts as admin")
	}
	return a, nil
}

func (a *Auth) oidc(ctx context.Context) (*oidc.Provider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.provider == nil {
		p, err := oidc.NewProvider(context.WithoutCancel(ctx), a.cfg.Issuer)
		if err != nil {
			return nil, err
		}
		a.provider = p
	}
	return a.provider, nil
}

func (a *Auth) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{ClientID: a.cfg.ClientID, ClientSecret: a.secret, Endpoint: p.Endpoint(),
		RedirectURL: a.public + "/auth/callback", Scopes: []string{oidc.ScopeOpenID, "profile", "email", "groups"}}
}

// Routes registers /auth/mode, /auth/logout and the mode's login routes.
func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/mode", a.mode)
	mux.HandleFunc("POST /auth/logout", a.logout)
	switch a.cfg.Mode {
	case config.AuthOIDC:
		mux.HandleFunc("GET /auth/login", a.login)
		mux.HandleFunc("GET /auth/callback", a.callback)
	case config.AuthLocal:
		mux.HandleFunc("POST /auth/local", a.localLogin)
	}
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	p, err := a.oidc(r.Context())
	if err != nil {
		slog.Error("oidc discovery", "err", err)
		loginError(w, r, "unavailable")
		return
	}
	st := loginState{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), Next: safeNext(r.URL.Query().Get("next")),
		Exp: a.now().Add(10 * time.Minute).Unix()}
	a.setCookie(w, stateCookie, st, 10*time.Minute)
	http.Redirect(w, r, a.oauth(p).AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	var st loginState
	if !a.readCookie(r, stateCookie, &st) || st.Exp < a.now().Unix() || r.URL.Query().Get("state") != st.State {
		loginError(w, r, "expired")
		return
	}
	a.clearCookie(w, stateCookie)
	if e := r.URL.Query().Get("error"); e != "" {
		slog.Warn("oidc callback", "error", e)
		loginError(w, r, "failed")
		return
	}
	p, err := a.oidc(r.Context())
	if err != nil {
		loginError(w, r, "unavailable")
		return
	}
	tok, err := a.oauth(p).Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		slog.Warn("oidc exchange", "err", err)
		loginError(w, r, "failed")
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.Verifier(&oidc.Config{ClientID: a.cfg.ClientID, Now: a.now}).Verify(r.Context(), raw)
	if err != nil || idt.Nonce != st.Nonce {
		slog.Warn("oidc id token", "err", err)
		loginError(w, r, "failed")
		return
	}
	var c struct {
		Name     string   `json:"name"`
		Username string   `json:"preferred_username"`
		Groups   []string `json:"groups"`
	}
	if err := idt.Claims(&c); err != nil {
		loginError(w, r, "failed")
		return
	}
	u := User{Sub: idt.Subject, Name: cmp.Or(c.Name, c.Username, idt.Subject)}
	switch {
	case slices.Contains(c.Groups, a.cfg.AdminGroup):
		u.Role = Admin
	case a.cfg.ViewerGroup != "" && slices.Contains(c.Groups, a.cfg.ViewerGroup):
		u.Role = Viewer
	default:
		slog.Info("login refused: no ratatosk group", "sub", u.Sub)
		loginError(w, r, "forbidden&name="+url.QueryEscape(u.Name))
		return
	}
	slog.Info("login", "sub", u.Sub, "role", u.Role)
	a.startSession(w, u, "")
	http.Redirect(w, r, st.Next, http.StatusFound)
}

func (a *Auth) startSession(w http.ResponseWriter, u User, pw string) {
	a.setCookie(w, sessionCookie, session{User: u, Exp: a.now().Add(sessionTTL).Unix(), Login: a.now().Unix(), PW: pw}, sessionTTL)
}

// safeNext is where a login may return to: a path on this site, else "/".
// Browsers read "\" as "/" and drop tabs and newlines, so "/\host" or
// "/\t/host" would leave the site as "//host" does.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.ContainsAny(next, "\\\t\r\n") {
		return "/"
	}
	return next
}

// loginError sends the browser back to the login page, which explains the
// error (codes: unavailable, expired, failed, forbidden with the user's name).
func loginError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/login?error="+code, http.StatusFound)
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	a.clearCookie(w, sessionCookie)
	w.WriteHeader(http.StatusNoContent)
}

// Middleware puts the session's user in the request context and renews
// the session cookie (sliding expiry). It does not reject anonymous requests.
// With auth.mode none every request is the anonymous admin.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r, sent := a.machine(r); sent { // the key decides, whatever the auth mode
			next.ServeHTTP(w, r)
			return
		}
		if a.cfg.Mode == config.AuthNone {
			next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), anonymous)))
			return
		}
		a.mu.Lock()
		pw := passwordTag(a.hash)
		a.mu.Unlock()
		var s session
		if a.readCookie(r, sessionCookie, &s) && s.Exp > a.now().Unix() && s.Role != "" && s.PW == pw {
			limit := time.Unix(s.Login, 0).Add(maxSession) // sessions from before Login was kept have 0: no more renewals
			if left := time.Unix(s.Exp, 0).Sub(a.now()); left < sessionTTL-renewAfter && a.now().Before(limit) {
				s.Exp = min(a.now().Add(sessionTTL).Unix(), limit.Unix())
				a.setCookie(w, sessionCookie, s, time.Unix(s.Exp, 0).Sub(a.now()))
			}
			r = r.WithContext(WithUser(r.Context(), s.User))
		}
		next.ServeHTTP(w, r)
	})
}

type ctxKey struct{}

func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// FromContext returns the signed-in user, if any.
func FromContext(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(ctxKey{}).(User)
	return u, ok
}

func (a *Auth) setCookie(w http.ResponseWriter, name string, v any, ttl time.Duration) {
	plain, _ := json.Marshal(v)
	nonce := make([]byte, a.aead.NonceSize())
	rand.Read(nonce)
	sealed := a.aead.Seal(nonce, nonce, plain, []byte(name))
	http.SetCookie(w, &http.Cookie{Name: name, Value: base64.RawURLEncoding.EncodeToString(sealed), Path: "/",
		MaxAge: int(ttl.Seconds()), HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode})
}

func (a *Auth) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode})
}

func (a *Auth) readCookie(r *http.Request, name string, v any) bool {
	c, err := r.Cookie(name)
	if err != nil {
		return false
	}
	sealed, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil || len(sealed) < a.aead.NonceSize() {
		return false
	}
	n := a.aead.NonceSize()
	plain, err := a.aead.Open(nil, sealed[:n], sealed[n:], []byte(name))
	if err != nil {
		return false
	}
	return json.Unmarshal(plain, v) == nil
}

// UseConfig follows the config in effect (hot reload) for the declared API keys.
func (a *Auth) UseConfig(cur func() *config.Config) { a.conf = cur }
