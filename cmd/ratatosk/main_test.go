package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ratatosk/internal/api"
	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/store"
)

var testEnv = map[string]string{
	"RATATOSK_OIDC_CLIENT_SECRET":   "oidc-secret",
	"RATATOSK_SESSION_KEY":          "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=",
	"RATATOSK_INDEXER_MAIN_API_KEY": "main",
	"RATATOSK_CLIENT_SAB_API_KEY":   "sab",
}

func getenv(overrides map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := overrides[k]; ok {
			return v
		}
		return testEnv[k]
	}
}

// M0 acceptance: `ratatosk validate` rejects every file in testdata/config/invalid
// with the expected message.
func TestValidateCommand(t *testing.T) {
	invalid, _ := filepath.Glob("../../testdata/config/invalid/*.yaml")
	if len(invalid) == 0 {
		t.Fatal("no invalid fixtures")
	}
	for _, path := range invalid {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, _ := os.ReadFile(path)
			env := map[string]string{}
			var want []string
			for _, line := range strings.Split(string(data), "\n") {
				if v, ok := strings.CutPrefix(line, "# want: "); ok {
					want = append(want, v)
				} else if v, ok := strings.CutPrefix(line, "# env: "); ok {
					k, val, _ := strings.Cut(v, "=")
					env[k] = val
				}
			}
			var out, errb bytes.Buffer
			if code := run([]string{"validate", "--trash-dir", "../../testdata/trash", path}, &out, &errb, getenv(env)); code != 1 {
				t.Fatalf("exit %d, want 1\n%s", code, errb.String())
			}
			for _, w := range want {
				if !strings.Contains(errb.String(), w) {
					t.Errorf("stderr does not contain %q:\n%s", w, errb.String())
				}
			}
		})
	}

	valid, _ := filepath.Glob("../../testdata/config/valid/*.yaml")
	for _, path := range valid {
		var out, errb bytes.Buffer
		if code := run([]string{"validate", "--trash-dir", "../../testdata/trash", path}, &out, &errb, getenv(map[string]string{"RATATOSK_CLIENT_NZBGET_USERNAME": "u", "RATATOSK_CLIENT_NZBGET_PASSWORD": "p"})); code != 0 {
			t.Errorf("%s: exit %d\n%s", path, code, errb.String())
		}
	}
}

func TestUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(nil, &out, &errb, getenv(nil)); code != 2 {
		t.Errorf("no args: exit %d", code)
	}
	if code := run([]string{"version"}, &out, &errb, getenv(nil)); code != 0 || out.Len() == 0 {
		t.Errorf("version: exit %d, out %q", code, out.String())
	}
}

func TestRoutes(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, err := auth.New(t.Context(), &config.Config{Auth: config.Auth{Mode: config.AuthOIDC}}, make([]byte, 32), st)
	if err != nil {
		t.Fatal(err)
	}
	h := routes(st, a, &api.Server{Store: st})
	for path, want := range map[string]string{
		"/healthz": "ok",
		"/readyz":  "ok",
		"/metrics": "# TYPE ratatosk_config_reload_failed gauge\nratatosk_config_reload_failed 0",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body.String())
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: security headers %v", path, rec.Header())
		}
	}
	st.Close()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 503 {
		t.Errorf("/readyz with closed db: %d", rec.Code)
	}
}

func TestResetAdmin(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	if code := run([]string{"reset-admin", "--data-dir", dir}, &out, &errOut, nil); code != 1 {
		t.Errorf("without a database: exit %d", code)
	}
	st, err := store.Open(t.Context(), filepath.Join(dir, "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecret(t.Context(), auth.AdminSecret, "hash")
	st.Close()
	if code := run([]string{"reset-admin", "--data-dir", dir}, &out, &errOut, nil); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	st, _ = store.Open(t.Context(), filepath.Join(dir, "ratatosk.db"))
	defer st.Close()
	if v, _ := st.Secret(t.Context(), auth.AdminSecret); v != "" {
		t.Errorf("admin kept: %q", v)
	}
}
