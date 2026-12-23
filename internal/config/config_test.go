package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testEnv returns an environment with every secret the fixtures need.
func testEnv(overrides map[string]string) func(string) string {
	env := map[string]string{
		EnvOIDCClientSecret:               "oidc-secret",
		EnvSessionKey:                     "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=",
		"RATATOSK_INDEXER_MAIN_API_KEY":   "main",
		"RATATOSK_CLIENT_SAB_API_KEY":     "sab",
		"RATATOSK_CLIENT_NZBGET_USERNAME": "u",
		"RATATOSK_CLIENT_NZBGET_PASSWORD": "p",
	}
	for k, v := range overrides {
		env[k] = v
	}
	return func(k string) string { return env[k] }
}

// fixture is one testdata/config file and its header directives.
type fixture struct {
	Path string
	Want []string
	Env  map[string]string
}

// Fixtures reads testdata/config/<dir>/*.yaml. Header lines "# want: <text>"
// list expected error substrings; "# env: K=V" overrides the environment.
func fixtures(t *testing.T, dir string) []fixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures in %s: %v", dir, err)
	}
	var out []fixture
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f := fixture{Path: p, Env: map[string]string{}}
		for _, line := range strings.Split(string(data), "\n") {
			if v, ok := strings.CutPrefix(line, "# want: "); ok {
				f.Want = append(f.Want, v)
			} else if v, ok := strings.CutPrefix(line, "# env: "); ok {
				k, val, _ := strings.Cut(v, "=")
				f.Env[k] = val
			}
		}
		out = append(out, f)
	}
	return out
}

func TestValidFixtures(t *testing.T) {
	for _, f := range fixtures(t, "../../testdata/config/valid") {
		t.Run(filepath.Base(f.Path), func(t *testing.T) {
			if _, err := Load(f.Path, testEnv(f.Env)); err != nil {
				t.Fatalf("unexpected error:\n%v", err)
			}
		})
	}
}

func TestProfileGroups(t *testing.T) {
	c, err := Load("../../testdata/config/valid/full.yaml", testEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	m, hd := c.Profiles["movies"], c.Profiles["hd"]
	if m.Kind != "movie" || len(m.GroupFormats) != 1 || m.GroupFormats[0].Trash != "e7718d7a3ce595f289bfee26adc178f5" {
		t.Errorf("movies: %+v", m)
	}
	if hd.Kind != "series" || len(hd.GroupFormats) != 0 || len(hd.Formats) != 2 {
		t.Errorf("hd: %+v", hd)
	}
}

func TestInvalidFixtures(t *testing.T) {
	for _, f := range fixtures(t, "../../testdata/config/invalid") {
		t.Run(filepath.Base(f.Path), func(t *testing.T) {
			if data, _ := os.ReadFile(f.Path); strings.Contains(string(data), "\n# needs: trash\n") {
				t.Skip("checked by cmd/ratatosk against TRaSH data")
			}
			if len(f.Want) == 0 {
				t.Fatal("fixture has no '# want:' line")
			}
			_, err := Load(f.Path, testEnv(f.Env))
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, w := range f.Want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not contain %q:\n%v", w, err)
				}
			}
		})
	}
}

func TestDefaultsAndSecrets(t *testing.T) {
	c, err := Load("../../testdata/config/valid/minimal.yaml", testEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Listen != ":8080" || c.Indexers.RSSInterval != 15*time.Minute ||
		c.Import.Mode != "hardlink" {
		t.Errorf("defaults not applied: %+v", c)
	}
	if ix := c.Indexers.List[0]; ix.Priority != 25 || ix.Title != "main" || ix.Limits.Window != 24*time.Hour || ix.Limits.Spacing != 2*time.Second {
		t.Errorf("indexer defaults not applied: %+v", ix)
	}
	if c.Naming != defaults().Naming {
		t.Errorf("naming defaults not applied: %+v", c.Naming)
	}
	if len(c.Secrets.SessionKey) != 32 || c.Secrets.Clients["sab"].APIKey != "sab" {
		t.Errorf("secrets: %+v", c.Secrets)
	}
}

func TestPartialNamingKeepsDefaults(t *testing.T) {
	data, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	data = append(data, []byte("naming:\n  movie: \"{Movie Title}\"\n")...)
	c, err := Parse(data, testEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Naming.Movie != "{Movie Title}" || c.Naming.Episode != defaults().Naming.Episode {
		t.Errorf("naming: %+v", c.Naming)
	}
}

func TestReportsAllErrors(t *testing.T) {
	data, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	bad := strings.NewReplacer("type: sabnzbd", "type: nope", "series: /media/tv", "series: tv").Replace(string(data))
	_, err := Parse([]byte(bad), testEnv(map[string]string{EnvOIDCClientSecret: ""}))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, w := range []string{"clients[0].type", "paths.roots.series", "RATATOSK_OIDC_CLIENT_SECRET"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("missing %q in:\n%v", w, err)
		}
	}
}

func TestReload(t *testing.T) {
	good, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	path := filepath.Join(t.TempDir(), "ratatosk.yaml")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(string(good))
	cur, err := NewCurrent(path, testEnv(nil), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := cur.Get()

	cur.poll() // unchanged file: nothing happens
	if cur.Get() != first {
		t.Fatal("config replaced without a change")
	}

	write(strings.Replace(string(good), "type: sabnzbd", "type: torrent", 1))
	cur.poll()
	if cur.Get() != first || reloadFailed.Get() != 1 || !strings.Contains(cur.Problem(), "clients[0].type") {
		t.Fatalf("invalid config applied or not flagged (gauge %v, problem %q)", reloadFailed.Get(), cur.Problem())
	}

	write(strings.Replace(string(good), "cutoff: Bluray-1080p", "cutoff: WEBDL-1080p", 1))
	cur.poll()
	if cur.Get().Profiles["hd"].Cutoff != "WEBDL-1080p" || reloadFailed.Get() != 0 || cur.Problem() != "" {
		t.Fatalf("valid change not applied (gauge %v, problem %q)", reloadFailed.Get(), cur.Problem())
	}

	write(strings.Replace(string(good), "publicURL: https://ratatosk.example.com", "publicURL: https://media.example.com", 1))
	cur.poll()
	if !strings.Contains(cur.Problem(), "restart") {
		t.Errorf("server change: problem %q", cur.Problem())
	}
	write(string(good))
	cur.poll()
	if cur.Problem() != "" {
		t.Errorf("back to the started config: problem %q", cur.Problem())
	}
}

func TestAuthModes(t *testing.T) {
	data, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	oidc := "auth:\n  issuer: https://id.example.com\n  clientID: ratatosk\n  adminGroup: ratatosk_admins\n"
	noAuth := strings.Replace(string(data), oidc, "", 1)
	if noAuth == string(data) {
		t.Fatal("minimal.yaml has no auth block to remove")
	}
	// local is the default without OIDC settings; it needs neither the OIDC secret nor a session key
	c, err := Parse([]byte(noAuth), testEnv(map[string]string{EnvOIDCClientSecret: "", EnvSessionKey: ""}))
	if err != nil || c.Auth.Mode != AuthLocal || c.Secrets.SessionKey != nil {
		t.Fatalf("local: %+v %v", c, err)
	}
	if c, err = Parse(data, testEnv(nil)); err != nil || c.Auth.Mode != AuthOIDC {
		t.Fatalf("oidc: %v %v", c.Auth, err)
	}
	if _, err := Parse(data, testEnv(map[string]string{EnvOIDCClientSecret: ""})); err == nil || !strings.Contains(err.Error(), EnvOIDCClientSecret) {
		t.Errorf("oidc without its secret: %v", err)
	}
	if c, err = Parse([]byte(noAuth+"auth:\n  mode: none\n"), testEnv(nil)); err != nil || c.Auth.Mode != AuthNone {
		t.Errorf("none: %v %v", c, err)
	}
}

// Service secrets are optional: a set variable wins and cannot be replaced;
// the rest can be set (from the Status page, through an overlay).
func TestServiceSecrets(t *testing.T) {
	data, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	c, err := Parse(data, testEnv(map[string]string{"RATATOSK_INDEXER_MAIN_API_KEY": "", "RATATOSK_CLIENT_SAB_API_KEY": "from-env"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Metadata.URL != DefaultMetadataURL {
		t.Errorf("metadata url %q", c.Metadata.URL)
	}
	ss := c.ServiceSecrets() // the public yggdrasil holds the metadata keys
	if len(ss) != 2 || ss[0] != (ServiceSecret{Service: "indexer:main", Name: "RATATOSK_INDEXER_MAIN_API_KEY", Label: "API key"}) || ss[1] != (ServiceSecret{Service: "sab", Name: "RATATOSK_CLIENT_SAB_API_KEY", Label: "API key"}) {
		t.Fatalf("service secrets %+v", ss)
	}
	if c.Secrets.Env["RATATOSK_INDEXER_MAIN_API_KEY"] || !c.Secrets.Env["RATATOSK_CLIENT_SAB_API_KEY"] || c.Secret(ss[1], nil) != "from-env" {
		t.Errorf("env %+v", c.Secrets.Env)
	}
	v := "set-in-ui"
	if c.Secret(ss[0], &v); c.Secrets.Indexers["main"] != "set-in-ui" {
		t.Errorf("indexer key %q", c.Secrets.Indexers)
	}
	if c.Secret(ss[1], &v); c.Secrets.Clients["sab"].APIKey != "set-in-ui" {
		t.Errorf("client key %+v", c.Secrets.Clients)
	}
}

// Without yggdrasil (url: "") TMDB's key is a required service secret;
// TheTVDB's key and PIN are optional: unset, TheTVDB is off.
func TestTVDBSecrets(t *testing.T) {
	data, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	data = append(data, "metadata:\n  url: \"\"\n"...)
	c, err := Parse(data, testEnv(map[string]string{EnvTVDBAPIKey: "key", EnvTMDBAPIKey: "tmdb"}))
	if err != nil {
		t.Fatal(err)
	}
	ss := c.ServiceSecrets()
	if ss[1].Service != "tmdb" || ss[1].Optional || c.Secret(ss[1], nil) != "tmdb" ||
		ss[2].Service != "tvdb" || !ss[2].Optional || !ss[3].Optional || c.Secret(ss[2], nil) != "key" {
		t.Fatalf("metadata secrets %+v, %+v", ss[1:4], c.Secrets)
	}
	pin := "1234"
	if c.Secret(ss[3], &pin); c.Secrets.TVDBPIN != "1234" {
		t.Errorf("pin %q", c.Secrets.TVDBPIN)
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		root, p, rel string
		ok           bool
	}{
		{"/media/tv", "/media/tv", ".", true},
		{"/media/tv", "/media/tv/Show/S01", "Show/S01", true},
		{"/media/tv/", "/media/tv/..Show", "..Show", true}, // a name starting with dots is inside
		{"/media/tv", "/media/tv2/Show", "", false},
		{"/media/tv", "/media", "", false},
		{"", "/media/tv", "", false},
	} {
		if rel, ok := Within(c.root, c.p); rel != c.rel || ok != c.ok {
			t.Errorf("Within(%q, %q) = %q %v", c.root, c.p, rel, ok)
		}
	}
	if Inside("/media/tv", "/media/tv") || !Inside("/media/tv/Show", "/media/movies", "/media/tv") {
		t.Error("Inside")
	}
}
