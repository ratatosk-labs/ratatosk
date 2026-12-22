package profiles

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
	"ratatosk/internal/store"
)

const (
	refA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	refB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	sonarrWeb = "72dae194fc92bf828f32cde7744e51a1"
	radarrWeb = "e8c5acb741363a0dbda67d3978f4912f"
	webTier01 = "e6258996055b9fbab7e9cb2f75819294"
	av1       = "15a05bc7c1a36e2b57fd628f8977e2fc"
	sonarrAlt = "00000000000000000000000000000001" // a copy of WEB-1080p the archives add
)

// archive packs testdata/trash as a TRaSH repository archive; edit changes
// file contents (path relative to docs/json) for a later commit.
func archive(t *testing.T, ref string, edit func(path string, data []byte) []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	root := "../../testdata/trash"
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".json" {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		data, _ := os.ReadFile(p)
		if edit != nil {
			data = edit(filepath.ToSlash(rel), data)
		}
		tw.WriteHeader(&tar.Header{Name: "Guides-" + ref + "/docs/json/" + filepath.ToSlash(rel), Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg})
		tw.Write(data)
		if rel == filepath.Join("sonarr", "quality-profiles", "web-1080p.json") {
			alt := bytes.Replace(bytes.Replace(data, []byte(sonarrWeb), []byte(sonarrAlt), 1), []byte(`"WEB-1080p"`), []byte(`"WEB Alt"`), 1)
			tw.WriteHeader(&tar.Header{Name: "Guides-" + ref + "/docs/json/sonarr/quality-profiles/alt.json", Mode: 0o644, Size: int64(len(alt)), Typeflag: tar.TypeReg})
			tw.Write(alt)
		}
		return nil
	})
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// fakeGit serves a repository whose HEAD can move, with an archive per commit.
type fakeGit struct {
	mu       sync.Mutex
	head     string
	archives map[string][]byte
}

func (g *fakeGit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case r.URL.Path == "/Guides.git/info/refs":
		pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
		fmt.Fprint(w, pkt("# service=git-upload-pack\n")+"0000"+pkt(g.head+" HEAD\x00multi_ack symref=HEAD:refs/heads/master\n")+
			pkt(g.head+" refs/heads/master\n")+"0000")
	case strings.HasPrefix(r.URL.Path, "/Guides/archive/"):
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/Guides/archive/"), ".tar.gz")
		if a, ok := g.archives[ref]; ok {
			w.Write(a)
			return
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

type env struct {
	t    *testing.T
	git  *fakeGit
	srv  *httptest.Server
	st   *store.Store
	cfg  string // config file
	data string
	m    *Manager
	cur  *config.Current
}

func testEnv(k string) string {
	return map[string]string{"RATATOSK_INDEXER_MAIN_API_KEY": "p", "RATATOSK_CLIENT_SAB_API_KEY": "s", "RATATOSK_OIDC_CLIENT_SECRET": "o"}[k]
}

func newEnv(t *testing.T) *env {
	recommended[0].id, recommended[1].id, recommended[2].id = sonarrWeb, sonarrWeb, radarrWeb // the test data's profiles
	t.Cleanup(func() {
		recommended[0].id, recommended[1].id, recommended[2].id = "72dae194fc92bf828f32cde7744e51a1", "20e0fc959f1f1704bed501f23bdae76f", "d1d67249d3890e49bc12e275d989a7e9"
	})
	e := &env{t: t, data: t.TempDir()}
	edited := false
	e.git = &fakeGit{head: refA, archives: map[string][]byte{
		refA: archive(t, refA, nil),
		refB: archive(t, refB, func(p string, data []byte) []byte {
			if p == "sonarr/cf/web-tier-01.json" {
				edited = bytes.Contains(data, []byte(`"default": 1700`))
				return bytes.Replace(data, []byte(`"default": 1700`), []byte(`"default": 1800`), 1)
			}
			return data
		}),
	}}
	if !edited {
		t.Fatal("test data: WEB Tier 01 score is not 1700")
	}
	e.srv = httptest.NewServer(e.git)
	t.Cleanup(e.srv.Close)
	var err error
	if e.st, err = store.Open(context.Background(), filepath.Join(e.data, "ratatosk.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() })
	min, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	s := string(min)
	s = s[:strings.Index(s, "trash:")] + "trash:\n  repo: " + e.srv.URL + "/Guides\n"
	e.cfg = filepath.Join(e.data, "ratatosk.yaml")
	os.WriteFile(e.cfg, []byte(s), 0o600)
	e.start()
	return e
}

// start runs what serve does: Init, then the config with the overlay.
func (e *env) start() {
	e.t.Helper()
	e.m = &Manager{Store: e.st, HTTP: e.srv.Client(), CacheDir: e.data}
	pre, err := config.Load(e.cfg, testEnv)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.m.Init(context.Background(), pre); err != nil {
		e.t.Fatal(err)
	}
	e.cur, err = config.NewCurrent(e.cfg, testEnv, func(c *config.Config) error {
		_, err := cf.Rules(context.Background(), e.srv.Client(), c, e.data, "")
		return err
	}, e.m.Overlay)
	if err != nil {
		e.t.Fatal(err)
	}
	e.m.Cur = e.cur
}

var admin = library.Actor{ID: "a", Name: "ada"}

func TestProfiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := e.cur.Get()
	if !cfg.ProfilesManaged || len(cfg.Profiles) != 3 || cfg.Trash.Ref != refA ||
		cfg.Defaults != (config.Defaults{SeriesProfile: "WEB-1080p", AnimeProfile: "WEB-1080p (anime)", MovieProfile: "WEB 1080p"}) {
		t.Fatalf("first start: %+v %+v", cfg.Profiles, cfg.Defaults)
	}
	if p := cfg.Profiles["WEB-1080p"]; p.TrashProfile != sonarrWeb || p.TrashRef != refA || p.Kind != "series" {
		t.Errorf("series profile %+v", p)
	}

	v, err := e.m.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Managed || v.Official || len(v.Libs) != 3 || len(v.Libs[0].Profiles) != 2 || !find2(v, "series", sonarrWeb).Used ||
		find2(v, "series", sonarrWeb).Description != "Quality Profile that covers:\n- WEBDL: 1080p" || find2(v, "series", sonarrWeb).Update != nil {
		t.Fatalf("view %+v", v)
	}

	// TRaSH moves on: WEB Tier 01 scores 1800 now
	e.git.mu.Lock()
	e.git.head = refB
	e.git.mu.Unlock()
	if err := e.m.Check(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = e.m.View(ctx)
	u := find2(v, "series", sonarrWeb).Update
	if u == nil || u.Ref != refB || strings.Join(u.Summary, "; ") != "scores changed: WEB Tier 01" || u.Upgrades != 0 || u.Blocked != "" {
		t.Fatalf("update %+v", u)
	}
	if err := e.m.Update(ctx, admin, "series", sonarrWeb); err != nil {
		t.Fatal(err)
	}
	if p := e.cur.Get().Profiles["WEB-1080p"]; p.TrashRef != refB {
		t.Errorf("after update %+v", p)
	}
	if p := e.cur.Get().Profiles["WEB-1080p (anime)"]; p.TrashRef != refA {
		t.Errorf("the anime profile moved too: %+v", p)
	}
	if e.cur.Get().Trash.Ref != refB {
		t.Errorf("size limits from %s", e.cur.Get().Trash.Ref)
	}
	if v, _ = e.m.View(ctx); find2(v, "series", sonarrWeb).Update != nil || find2(v, "anime", sonarrWeb).Update == nil {
		t.Errorf("updates after taking one: %+v / %+v", find2(v, "series", sonarrWeb).Update, find2(v, "anime", sonarrWeb).Update)
	}

	// overrides
	score := 200
	if err := e.m.SetOverride(ctx, admin, "anime", sonarrWeb, av1, &score); err != nil {
		t.Fatal(err)
	}
	if f := e.cur.Get().Profiles["WEB-1080p (anime)"].Formats; len(f) != 1 || f[0].Trash != av1 || *f[0].Score != 200 {
		t.Errorf("override %+v", f)
	}
	v, _ = e.m.View(ctx)
	if o := find2(v, "anime", sonarrWeb).Overrides; len(o) != 1 || o[0].Name != "AV1" || o[0].Score != 200 {
		t.Errorf("override view %+v", o)
	}
	if err := e.m.SetOverride(ctx, admin, "anime", sonarrWeb, "nope", &score); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown format: %v", err)
	}
	fs, err := e.m.Formats(ctx, "anime", sonarrWeb)
	if err != nil || len(fs) < 30 || fs[0].Name != "1080p" {
		t.Errorf("formats %d %v", len(fs), err)
	}

	// guards
	if err := e.m.Stop(ctx, admin, "series", sonarrWeb, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("stopping the default: %v", err)
	}
	if err := e.m.Use(ctx, admin, "series", sonarrWeb); !errors.Is(err, ErrInvalid) {
		t.Errorf("using twice: %v", err)
	}
	if err := e.m.Use(ctx, admin, "series", radarrWeb); !errors.Is(err, ErrInvalid) {
		t.Errorf("a Radarr profile for series: %v", err)
	}
	if err := e.m.Update(ctx, admin, "series", sonarrWeb); !errors.Is(err, ErrInvalid) {
		t.Errorf("update without a newer commit: %v", err)
	}

	// a second series profile: used, given a score, stopped (its items move, its score is kept), used again
	if err := e.m.Use(ctx, admin, "series", sonarrAlt); err != nil {
		t.Fatal(err)
	}
	if err := e.m.SetOverride(ctx, admin, "series", sonarrAlt, av1, &score); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Stop(ctx, admin, "series", sonarrAlt, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.cur.Get().Profiles["WEB Alt"]; ok {
		t.Error("a stopped profile is still configured")
	}
	v, _ = e.m.View(ctx)
	if alt := find2(v, "series", sonarrAlt); alt == nil || alt.Used || len(alt.Overrides) != 1 || alt.Overrides[0].Score != 200 {
		t.Errorf("stopped profile view %+v", alt)
	}
	if err := e.m.SetDefault(ctx, admin, "series", sonarrAlt); err != nil { // "Make default" on a profile out of use
		t.Fatal(err)
	}
	c := e.cur.Get()
	if c.Defaults.SeriesProfile != "WEB Alt" || len(c.Profiles["WEB Alt"].Formats) != 1 || c.Profiles["WEB Alt"].TrashRef != refB {
		t.Errorf("used again as default: %+v %+v", c.Defaults, c.Profiles["WEB Alt"])
	}
	if err := e.m.SetDefault(ctx, admin, "series", sonarrWeb); err != nil {
		t.Fatal(err)
	}
	// reset drops every override; stopping a profile without overrides forgets it
	if err := e.m.ResetOverrides(ctx, admin, "series", sonarrAlt); err != nil {
		t.Fatal(err)
	}
	if f := e.cur.Get().Profiles["WEB Alt"].Formats; len(f) != 0 {
		t.Errorf("after reset %+v", f)
	}
	// its items: counted, and moved to the profile picked when it stops
	if _, err := e.st.DB.Exec(`INSERT INTO items (kind, series_type, title, sort_title, profile, path, added_at, added_by) VALUES ('series', 'standard', 'A', 'a', 'WEB Alt', '/tv/a', '2026-01-01T00:00:00Z', 'x')`); err != nil {
		t.Fatal(err)
	}
	v, _ = e.m.View(ctx)
	if alt := find2(v, "series", sonarrAlt); alt.Items != 1 || find2(v, "series", sonarrWeb).Items != 0 {
		t.Errorf("item counts %d %d", alt.Items, find2(v, "series", sonarrWeb).Items)
	}
	if err := e.m.Stop(ctx, admin, "series", sonarrAlt, "WEB-1080p (anime)"); !errors.Is(err, ErrInvalid) {
		t.Errorf("moving to another library's profile: %v", err)
	}
	if err := e.m.Stop(ctx, admin, "series", sonarrAlt, "WEB-1080p"); err != nil {
		t.Fatal(err)
	}
	var profile string
	e.st.DB.QueryRow(`SELECT profile FROM items WHERE path = '/tv/a'`).Scan(&profile)
	if profile != "WEB-1080p" {
		t.Errorf("item on %q", profile)
	}
	if find(e.m.Selections(), "series", sonarrAlt) >= 0 {
		t.Error("a stopped profile without overrides is kept")
	}

	// a restart keeps everything, and knows TRaSH's newest commit before any page is served
	e.start()
	if h := e.m.Head(); h.Ref != refB {
		t.Errorf("head after restart %+v", h)
	}
	if v, _ = e.m.View(ctx); find2(v, "anime", sonarrWeb).Update == nil {
		t.Error("no update offered right after a restart")
	}
	if p := e.cur.Get().Profiles; p["WEB-1080p"].TrashRef != refB || len(p["WEB-1080p (anime)"].Formats) != 1 {
		t.Errorf("after restart %+v", p)
	}
	var n int
	e.st.DB.QueryRow(`SELECT count(*) FROM history WHERE action LIKE 'profile.%'`).Scan(&n)
	if n != 10 { // recommended, updated, override; used, override, stopped, default ×2, reset, stopped (item.settings is not profile.*)
		t.Errorf("%d profile history entries", n)
	}
}

func find2(v *View, lib, id string) *ProfileView {
	for _, l := range v.Libs {
		for i, p := range l.Profiles {
			if l.Library == lib && p.TrashID == id {
				return &l.Profiles[i]
			}
		}
	}
	return nil
}

func TestFileProfilesReadOnly(t *testing.T) {
	e := newEnv(t)
	// a config file with profiles: the page shows them, changes are refused
	min, _ := os.ReadFile("../../testdata/config/valid/minimal.yaml")
	os.WriteFile(e.cfg, min, 0o600)
	cur, err := config.NewCurrent(e.cfg, func(k string) string {
		if k == config.EnvOIDCClientSecret {
			return "x"
		}
		return testEnv(k)
	}, nil, e.m.Overlay)
	if err != nil {
		t.Fatal(err)
	}
	e.m.Cur = cur
	if err := e.m.Use(context.Background(), admin, "series", sonarrWeb); !errors.Is(err, ErrFileManaged) {
		t.Errorf("change with file profiles: %v", err)
	}
	if cur.Get().ProfilesManaged || cur.Get().Profiles["hd"].Kind != "series" {
		t.Errorf("file profiles replaced: %+v", cur.Get().Profiles)
	}

	// a group's formats show as overrides of each of its profiles; a profile's own win
	grouped := strings.Replace(string(min), "  series:\n    hd:\n",
		"  series:\n    formats: [{ trash: b2550eb333d27b75833e25b8c2557b38, score: 200 }, { trash: 290078c8b266272a5cc8e251b5e2eb0b, score: 1 }]\n"+
			"    hd:\n      formats: [{ trash: 290078c8b266272a5cc8e251b5e2eb0b, score: -5 }]\n", 1)
	if grouped == string(min) {
		t.Fatal("minimal.yaml: no series group to add formats to")
	}
	os.WriteFile(e.cfg, []byte(grouped), 0o600)
	if e.m.Cur, err = config.NewCurrent(e.cfg, func(k string) string {
		if k == config.EnvOIDCClientSecret {
			return "x"
		}
		return testEnv(k)
	}, nil, e.m.Overlay); err != nil {
		t.Fatal(err)
	}
	v, err := e.m.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, l := range v.Libs {
		for _, p := range l.Profiles {
			if p.Name == "hd" {
				for _, o := range p.Overrides {
					got[o.Format] = o.Score
				}
			}
		}
	}
	if want := map[string]int{"b2550eb333d27b75833e25b8c2557b38": 200, "290078c8b266272a5cc8e251b5e2eb0b": -5}; !maps.Equal(got, want) {
		t.Errorf("hd overrides %v, want %v", got, want)
	}
}

func TestDescriptionText(t *testing.T) {
	if got := text("Covers:<br>- WEBDL &amp; <b>WEBRip</b><br/>"); got != "Covers:\n- WEBDL & WEBRip" {
		t.Errorf("%q", got)
	}
}

// An update that raises the cutoff score counts the monitored files that
// meet the old cutoff and not the new one.
func TestUpgrades(t *testing.T) {
	tiers := []cf.Tier{{Name: "WEB 1080p", Qualities: []string{"WEBRip-1080p", "WEBDL-1080p"}, Allowed: true}}
	a := &cf.Profile{Name: "p", Tiers: tiers, UpgradeAllowed: true, Scores: map[string]int{}}
	b := &cf.Profile{Name: "p", Tiers: tiers, UpgradeAllowed: true, Scores: map[string]int{}, CutoffScore: 100}
	file := func() *decide.File {
		return &decide.File{Quality: parse.Quality{Name: "WEBDL-1080p"}, ReleaseTitle: "Show.S01E01.1080p.WEB-DL-X"}
	}
	lib := &decide.Library{
		Series: []*decide.Series{
			{Profile: "p", Monitored: true, Episodes: []*decide.Episode{
				{Monitored: true, File: file()}, {Monitored: false, File: file()}, {Monitored: true}}},
			{Profile: "other", Monitored: true, Episodes: []*decide.Episode{{Monitored: true, File: file()}}},
		},
		Movies: []*decide.Movie{{Profile: "p", Monitored: true, File: file()}, {Profile: "p", Monitored: false, File: file()}},
	}
	if n := upgrades(lib, "p", a, b); n != 2 {
		t.Errorf("upgrades %d, want 2 (one episode, one movie)", n)
	}
	if n := upgrades(lib, "p", b, b); n != 0 {
		t.Errorf("no change: %d", n)
	}
}

// A library without a root is off: nothing is picked for it, it is not on
// the page and cannot be used. Turned on later, the next start picks for it.
func TestLibraryOff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	data, _ := os.ReadFile(e.cfg)
	moviesOnly := strings.NewReplacer("roots: { series: /media/tv, anime: /media/anime, movie: /media/movies }", "roots: { movie: /media/movies }",
		"category: { series: tv, anime: anime, movie: movies }", "category: { movie: movies }").Replace(string(data))
	os.WriteFile(e.cfg, []byte(moviesOnly), 0o600)
	e.st.DB.Exec(`DELETE FROM profile_selections`)
	e.start()
	if sels := e.m.Selections(); len(sels) != 1 || sels[0].Library != "movie" {
		t.Fatalf("movies only: %+v", sels)
	}
	if c := e.cur.Get(); len(c.Profiles) != 1 || c.Defaults.SeriesProfile != "" {
		t.Errorf("config %+v %+v", c.Profiles, c.Defaults)
	}
	if v, _ := e.m.View(ctx); len(v.Libs) != 1 || v.Libs[0].Library != "movie" {
		t.Errorf("page libraries %+v", v.Libs)
	}
	if err := e.m.Use(ctx, admin, "series", sonarrWeb); !errors.Is(err, ErrInvalid) {
		t.Errorf("use in a library that is off: %v", err)
	}
	// series turned on: the next start picks its recommended profile, nothing else changes
	os.WriteFile(e.cfg, []byte(strings.Replace(moviesOnly, "roots: { movie: /media/movies }", "roots: { series: /media/tv, movie: /media/movies }", 1)), 0o600)
	os.WriteFile(e.cfg, []byte(strings.Replace(strings.Replace(moviesOnly, "roots: { movie: /media/movies }", "roots: { series: /media/tv, movie: /media/movies }", 1),
		"category: { movie: movies }", "category: { series: tv, movie: movies }", 1)), 0o600)
	e.start()
	if c := e.cur.Get(); c.Defaults.SeriesProfile != "WEB-1080p" || c.Defaults.MovieProfile != "WEB 1080p" || len(c.Profiles) != 2 {
		t.Errorf("series turned on: %+v %+v", c.Profiles, c.Defaults)
	}
}
