package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ratatosk/internal/config"
)

type memStore map[string]string

func (m memStore) Secret(_ context.Context, name string) (string, error) { return m[name], nil }
func (m memStore) SetSecret(_ context.Context, name, value string) error {
	m[name] = value
	return nil
}

func post(t *testing.T, c *http.Client, u, body string) (int, string) {
	t.Helper()
	resp, err := c.Post(u, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func local(t *testing.T, st memStore) (*Auth, *httptest.Server, *http.Client) {
	srv := httptest.NewUnstartedServer(nil)
	a, c := serve(t, srv, config.Auth{Mode: config.AuthLocal}, st)
	return a, srv, c
}

func TestLocalSetupAndLogin(t *testing.T) {
	st := memStore{}
	a, srv, c := local(t, st)
	if a.setupCode == "" {
		t.Fatal("no setup code without an admin")
	}
	if _, body := get(t, c, srv.URL+"/auth/mode"); !strings.Contains(body, `"mode":"local","setup":true`) {
		t.Errorf("mode: %s", body)
	}
	if code, _ := post(t, c, srv.URL+"/auth/local", `{"code":"WRONG","password":"long enough pass"}`); code != http.StatusUnauthorized {
		t.Errorf("wrong code: %d", code)
	}
	if code, _ := post(t, c, srv.URL+"/auth/local", `{"code":"`+a.setupCode+`","password":"short"}`); code != http.StatusBadRequest {
		t.Errorf("short password: %d", code)
	}
	if code, body := post(t, c, srv.URL+"/auth/local", `{"code":" `+strings.ToLower(a.setupCode)+` ","password":"long enough pass"}`); code != http.StatusNoContent {
		t.Fatalf("setup: %d %s", code, body)
	}
	if code, body := get(t, c, srv.URL+"/me"); code != http.StatusOK || !strings.Contains(body, `"sub":"local:admin","name":"admin","role":"admin"`) {
		t.Fatalf("after setup: %d %s", code, body)
	}
	if a.setupCode != "" || !strings.HasPrefix(st[AdminSecret], "pbkdf2-sha256$600000$") {
		t.Errorf("code %q, stored %q", a.setupCode, st[AdminSecret])
	}
	if _, body := get(t, c, srv.URL+"/auth/mode"); !strings.Contains(body, `"setup":false`) {
		t.Errorf("mode after setup: %s", body)
	}

	// another browser: the password, not the code
	jar, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar}
	if code, _ := post(t, c2, srv.URL+"/auth/local", `{"password":"wrong password!"}`); code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", code)
	}
	if code, _ := post(t, c2, srv.URL+"/auth/local", `{"code":"`+a.setupCode+`","password":"another password"}`); code != http.StatusUnauthorized {
		t.Errorf("setup again: %d", code)
	}
	resp, err := c2.Post(srv.URL+"/auth/local", "text/plain", strings.NewReader(`{"password":"long enough pass"}`))
	if err != nil || resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %v %v", resp, err)
	}
	if code, _ := post(t, c2, srv.URL+"/auth/local", `{"password":"long enough pass"}`); code != http.StatusNoContent {
		t.Fatalf("login: %d", code)
	}

	// restart: same account, sessions kept
	srv.Close()
	a2, srv2, _ := local(t, st)
	if a2.setupCode != "" {
		t.Error("setup code with an admin")
	}
	moveJar(t, c, srv.URL, srv2.URL)
	if code, _ := get(t, c, srv2.URL+"/me"); code != http.StatusOK {
		t.Errorf("session after restart: %d", code)
	}

	// reset-admin, restart: old sessions end, a new code is logged
	st[AdminSecret] = ""
	srv2.Close()
	a3, srv3, _ := local(t, st)
	moveJar(t, c, srv2.URL, srv3.URL)
	if a3.setupCode == "" {
		t.Error("no setup code after reset")
	}
	if code, _ := get(t, c, srv3.URL+"/me"); code != http.StatusUnauthorized {
		t.Errorf("session survived a reset: %d", code)
	}
}

// moveJar copies the cookies of one test server to another (a restart).
func moveJar(t *testing.T, c *http.Client, from, to string) {
	t.Helper()
	f, _ := http.NewRequest("GET", from, nil)
	tr, _ := http.NewRequest("GET", to, nil)
	c.Jar.SetCookies(tr.URL, c.Jar.Cookies(f.URL))
}

func TestLocalFailuresWait(t *testing.T) {
	a, srv, c := local(t, memStore{})
	a.failDelay = 50 * time.Millisecond
	start := time.Now()
	done := make(chan struct{})
	for range 2 {
		go func() {
			post(t, c, srv.URL+"/auth/local", `{"code":"nope","password":"long enough pass"}`)
			done <- struct{}{}
		}()
	}
	<-done
	<-done
	if took := time.Since(start); took < 100*time.Millisecond {
		t.Errorf("two failed attempts took %s: not one at a time", took)
	}
}

func TestNoAuth(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	_, c := serve(t, srv, config.Auth{Mode: config.AuthNone}, memStore{})
	if code, body := get(t, c, srv.URL+"/me"); code != http.StatusOK || !strings.Contains(body, `"sub":"anonymous","name":"anonymous","role":"admin"`) {
		t.Errorf("me: %d %s", code, body)
	}
	if code, _ := post(t, c, srv.URL+"/auth/local", `{"password":"x"}`); code != http.StatusNotFound {
		t.Errorf("local login in mode none: %d", code)
	}
	if _, body := get(t, c, srv.URL+"/auth/mode"); !strings.Contains(body, `"mode":"none"`) {
		t.Errorf("mode: %s", body)
	}
}
