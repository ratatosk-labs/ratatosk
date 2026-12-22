package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ratatosk/internal/config"
	"ratatosk/test/oidcstub"
)

func setup(t *testing.T, sub string) (*Auth, *httptest.Server, *http.Client) {
	t.Helper()
	p, _ := oidcstub.NewServer(t, oidcstub.Options{ClientID: "ratatosk", ClientSecret: "s", AutoLogin: sub})
	srv := httptest.NewUnstartedServer(nil)
	auth := config.Auth{Mode: config.AuthOIDC, Issuer: p.Issuer(), ClientID: "ratatosk", AdminGroup: "ratatosk_admins", ViewerGroup: "ratatosk"}
	a, c := serve(t, srv, auth, memStore{})
	return a, srv, c
}

var testKey = []byte("0123456789abcdef0123456789abcdef")

// serve starts srv with an Auth of the given settings and a /me endpoint.
func serve(t *testing.T, srv *httptest.Server, auth config.Auth, st Store) (*Auth, *http.Client) {
	t.Helper()
	cfg := &config.Config{
		Server:  config.Server{PublicURL: "http://" + srv.Listener.Addr().String()},
		Auth:    auth,
		Secrets: config.Secrets{OIDCClientSecret: "s"},
	}
	a, err := New(context.Background(), cfg, testKey, st)
	if err != nil {
		t.Fatal(err)
	}
	a.failDelay = 0
	mux := http.NewServeMux()
	a.Routes(mux)
	mux.HandleFunc("GET /me", func(w http.ResponseWriter, r *http.Request) {
		u, ok := FromContext(r.Context())
		if !ok {
			http.Error(w, "anonymous", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(u)
	})
	srv.Config.Handler = a.Middleware(mux)
	srv.Start()
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return a, &http.Client{Jar: jar}
}

func get(t *testing.T, c *http.Client, u string) (int, string) {
	t.Helper()
	resp, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestLoginRoles(t *testing.T) {
	for sub, want := range map[string]string{"admin": `"role":"admin"`, "viewer": `"role":"viewer"`} {
		t.Run(sub, func(t *testing.T) {
			_, srv, c := setup(t, sub)
			if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusUnauthorized {
				t.Fatalf("before login: %d", code)
			}
			code, body := get(t, c, srv.URL+"/auth/login?next=/me")
			if code != http.StatusOK || !strings.Contains(body, want) || !strings.Contains(body, `"sub":"`+sub+`"`) {
				t.Fatalf("login: %d %s", code, body)
			}
			resp, err := c.Post(srv.URL+"/auth/logout", "", nil)
			if err != nil || resp.StatusCode != http.StatusNoContent {
				t.Fatalf("logout %v %v", resp, err)
			}
			if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusUnauthorized {
				t.Fatalf("after logout: %d", code)
			}
		})
	}
}

// errorRedirect is where a login that went wrong sends the browser: the login
// page, which explains the error.
func errorRedirect(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	nc := *c
	nc.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == "/login" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := nc.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("%s: %d, want a redirect to the login page", u, resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

func TestLoginOutsiderForbidden(t *testing.T) {
	_, srv, c := setup(t, "outsider")
	if loc := errorRedirect(t, c, srv.URL+"/auth/login"); !strings.HasPrefix(loc, "/login?error=forbidden&name=") {
		t.Fatalf("redirect %q", loc)
	}
	if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusUnauthorized {
		t.Fatalf("outsider got a session: %d", code)
	}
}

func TestCallbackNeedsState(t *testing.T) {
	_, srv, c := setup(t, "admin")
	if loc := errorRedirect(t, c, srv.URL+"/auth/callback?code=x&state=y"); loc != "/login?error=expired" {
		t.Fatalf("callback without login state: %q", loc)
	}
}

func TestOpenRedirect(t *testing.T) {
	_, srv, c := setup(t, "admin")
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.URL.Host == "evil.example" {
			t.Errorf("redirected to %s", r.URL)
			return http.ErrUseLastResponse
		}
		return nil
	}
	get(t, c, srv.URL+"/auth/login?next="+url.QueryEscape("//evil.example/x"))
}

func TestSessionExpiryAndRenewal(t *testing.T) {
	a, srv, c := setup(t, "admin")
	get(t, c, srv.URL+"/auth/login?next=/me")
	start := time.Now()
	a.now = func() time.Time { return start.Add(2 * 24 * time.Hour) }
	resp, err := c.Get(srv.URL + "/me")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal(resp, err)
	}
	if len(resp.Cookies()) != 1 {
		t.Fatalf("session not renewed: %v", resp.Header)
	}
	a.now = func() time.Time { return start.Add(8 * 24 * time.Hour) }
	if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusOK {
		t.Fatalf("renewed session expired: %d", code)
	}
	a.now = func() time.Time { return start.Add(20 * 24 * time.Hour) }
	if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusUnauthorized {
		t.Fatalf("expired session accepted: %d", code)
	}
}

// Browsers read a backslash as a slash, so "/\host" leaves the site like "//host".
func TestSafeNext(t *testing.T) {
	for next, want := range map[string]string{
		"/me": "/me", "/item/3?x=1": "/item/3?x=1", "": "/", "me": "/",
		"//evil.example": "/", `/\evil.example`: "/", `/x\y`: "/", "https://evil.example": "/", "/\tevil": "/",
	} {
		if got := safeNext(next); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", next, got, want)
		}
	}
}

// Renewal slides a session along, but never past 30 days from the login: a
// role taken away in the identity provider applies by then at the latest.
func TestSessionAbsoluteLimit(t *testing.T) {
	a, srv, c := setup(t, "admin")
	get(t, c, srv.URL+"/auth/login?next=/me")
	start := time.Now()
	for day := 2; day <= 28; day += 2 {
		a.now = func() time.Time { return start.Add(time.Duration(day) * 24 * time.Hour) }
		if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusOK {
			t.Fatalf("day %d: %d", day, code)
		}
	}
	a.now = func() time.Time { return start.Add(31 * 24 * time.Hour) }
	if code, _ := get(t, c, srv.URL+"/me"); code != http.StatusUnauthorized {
		t.Fatalf("session past 30 days accepted: %d", code)
	}
}
