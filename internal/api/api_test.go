package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"ratatosk/internal/scene"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/auth"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/importer"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

type fakeMeta struct{}

func (fakeMeta) Series(_ context.Context, id int) (*metadata.Series, error) {
	if id == 404 {
		return nil, metadata.ErrNotFound
	}
	old := time.Now().AddDate(0, 0, -30).UTC().Format(time.RFC3339)
	eps := []metadata.Episode{}
	for i, t := range []string{"One", "Two", "Three"} {
		eps = append(eps, metadata.Episode{Season: 1, Number: i + 1, Title: t, AirDateUTC: old, AirDate: "2026-11-01"})
	}
	eps = append(eps, metadata.Episode{Season: 2, Number: 1, Title: "Four", AirDateUTC: old})
	return &metadata.Series{TvdbID: id, Title: "The Show", SortTitle: "show", Year: 2024, Runtime: 45, Overview: "A show.",
		OriginalLanguage: "English", Seasons: []int{1, 2}, Episodes: eps}, nil
}
func (f fakeMeta) SearchSeries(ctx context.Context, term string) ([]metadata.Series, error) {
	s, _ := f.Series(ctx, 77)
	return []metadata.Series{*s}, nil
}
func (fakeMeta) Movie(_ context.Context, id int) (*metadata.Movie, error) {
	return &metadata.Movie{TmdbID: id, Title: "The Film", Year: 2024, Runtime: 120, OriginalLanguage: "English",
		Status: "released", DigitalRelease: "2024-06-01"}, nil
}
func (f fakeMeta) SearchMovies(ctx context.Context, _ string) ([]metadata.Movie, error) {
	m, _ := f.Movie(ctx, 603)
	return []metadata.Movie{*m}, nil
}

// fakeTMDB knows the show as TMDB 1077 (TVDB 77); its episode group "parts"
// puts season 2's episode first.
type fakeTMDB struct{}

func (fakeTMDB) Series(ctx context.Context, id int, group string) (*metadata.Series, error) {
	if id != 1077 {
		return nil, metadata.ErrNotFound
	}
	s, _ := fakeMeta{}.Series(ctx, 77)
	s.TmdbID = 1077
	if group == "parts" {
		eps := append([]metadata.Episode{}, s.Episodes...)
		eps[3].Season, eps[3].Number = 1, 0 // "Four" opens season 1
		for i := range eps {
			eps[i].Number++
			eps[i].Season = 1
		}
		s.Episodes, s.Seasons = eps, []int{1}
	}
	return s, nil
}
func (f fakeTMDB) SearchSeries(ctx context.Context, _ string) ([]metadata.Series, error) {
	s, _ := f.Series(ctx, 1077, "")
	return []metadata.Series{*s}, nil
}
func (fakeTMDB) EpisodeGroups(context.Context, int) ([]metadata.EpisodeGroup, error) {
	return []metadata.EpisodeGroup{{ID: "parts", Name: "Parts", Type: "Story arc", Episodes: 4, Seasons: 1}}, nil
}
func (fakeTMDB) FindByTvdb(_ context.Context, id int) (int, error) {
	if id == 77 {
		return 1077, nil
	}
	return 0, metadata.ErrNotFound
}

// fakeSAB keeps added jobs in its queue and reports one finished job.
type fakeSAB struct {
	mu       sync.Mutex
	jobs     []string
	complete string // storage path of the completed job "nzo_done"
	deleted  []string
}

func (s *fakeSAB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	switch q.Get("mode") {
	case "addfile":
		id := fmt.Sprintf("nzo_%d", len(s.jobs))
		s.jobs = append(s.jobs, id)
		fmt.Fprintf(w, `{"status":true,"nzo_ids":[%q]}`, id)
	case "queue":
		if q.Get("name") == "delete" {
			s.deleted = append(s.deleted, q.Get("value"))
		}
		var slots []string
		for _, id := range s.jobs {
			slots = append(slots, fmt.Sprintf(`{"nzo_id":%q,"filename":"x","cat":"tv","status":"Downloading","mb":"100","mbleft":"40"}`, id))
		}
		fmt.Fprintf(w, `{"queue":{"paused":false,"slots":[%s]}}`, strings.Join(slots, ","))
	case "history":
		if q.Get("name") == "delete" {
			s.deleted = append(s.deleted, q.Get("value"))
			io.WriteString(w, `{"status":true}`)
			return
		}
		fmt.Fprintf(w, `{"history":{"slots":[{"nzo_id":"nzo_done","name":"The.Show.S01E03.1080p.WEB-DL.DDP5.1.H.264-NTb","category":"tv","status":"Completed","storage":%q,"bytes":10}]}}`, s.complete)
	}
}

type env struct {
	t   *testing.T
	ctx context.Context
	dir string
	st  *store.Store
	srv *Server
	h   http.Handler
	cfg *config.Config
	sab *fakeSAB
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, ctx: ctx, dir: dir, st: st, sab: &fakeSAB{complete: filepath.Join(dir, "downloads", "The.Show.S01E03.1080p.WEB-DL.DDP5.1.H.264-NTb")}}
	sabSrv := httptest.NewServer(e.sab)
	t.Cleanup(sabSrv.Close)

	var ixSrv *httptest.Server
	ixSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/1/download":
			io.WriteString(w, `<nzb><file subject="x"/></nzb>`)
		case q.Get("t") == "caps":
			fmt.Fprint(w, `<caps><searching><search available="yes"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/><movie-search available="yes" supportedParams="q,tmdbid"/></searching><categories><category id="5000"/><category id="2000"/></categories></caps>`)
		default:
			pub := time.Now().Add(-time.Hour).UTC().Format(time.RFC1123Z)
			var items string
			for _, title := range []string{"The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", "The.Show.S01E01.720p.HDTV.x264-LOL",
				"The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", "The.Film.2024.1080p.WEB-DL.DDP5.1.H.264-NTb"} {
				items += fmt.Sprintf(`<item><title>%s</title><guid>%s</guid><pubDate>%s</pubDate>
<enclosure url="%s/1/download?t=%s" length="%d" type="application/x-nzb"/></item>`, title, title, pub, ixSrv.URL, title, 2<<30)
			}
			fmt.Fprint(w, `<rss><channel>`+items+`</channel></rss>`)
		}
	}))
	t.Cleanup(ixSrv.Close)

	e.cfg = &config.Config{
		Clients: []config.Client{{Name: "sab", Type: "sabnzbd", URL: sabSrv.URL, Category: config.ByKind{Series: "tv", Anime: "anime", Movie: "movies"}}},
		Paths: config.Paths{Downloads: filepath.Join(dir, "downloads"),
			Roots: config.ByKind{Series: filepath.Join(dir, "tv"), Anime: filepath.Join(dir, "anime"), Movie: filepath.Join(dir, "movies")}},
		Profiles: map[string]config.Profile{"hd": {Kind: "series"}, "hd2": {Kind: "series"}, "anime": {Kind: "anime"}, "movies": {Kind: "movie"}},
		Defaults: config.Defaults{SeriesProfile: "hd", AnimeProfile: "anime", MovieProfile: "movies"},
		Naming: config.Naming{Series: "{Series Title} ({Year}) [tvdbid-{TvdbId}]", Season: "Season {season:00}",
			Episode:     "{Series Title} - S{season:00}E{episode:00} - {Episode Title} [{Quality Full}]",
			MovieFolder: "{Movie Title} ({Year})", Movie: "{Movie Title} ({Year}) [{Quality Full}]"},
		Import: config.Import{Mode: "hardlink"},
		Trash:  config.Trash{Ref: "abc"},
		Indexers: config.Indexers{RSSInterval: 15 * time.Minute, List: []config.Indexer{{Name: "main", Title: "main", Priority: 25,
			URL: ixSrv.URL + "/1/api", Limits: config.Limits{Window: 24 * time.Hour}}}},
		Secrets: config.Secrets{OIDCClientSecret: "s", Indexers: map[string]string{"main": "k"}, Clients: map[string]config.ClientSecret{"sab": {APIKey: "k"}}},
	}
	getCfg := func() *config.Config { return e.cfg }
	sonarr, err := cf.Load("../../testdata/trash", "series")
	if err != nil {
		t.Fatal(err)
	}
	hd, err := cf.Resolve("hd", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		Qualities: []string{"HDTV-720p", "WEBDL-1080p"}, Cutoff: "WEBDL-1080p"}, sonarr)
	if err != nil {
		t.Fatal(err)
	}
	radarr, err := cf.Load("../../testdata/trash", "movie")
	if err != nil {
		t.Fatal(err)
	}
	movies, err := cf.Resolve("movies", config.Profile{Kind: "movie", Qualities: []string{"WEBDL-1080p"}, Cutoff: "WEBDL-1080p"}, radarr)
	if err != nil {
		t.Fatal(err)
	}
	rules := &cf.RuleSet{Profiles: map[string]*cf.Profile{"hd": hd, "hd2": hd, "anime": hd, "movies": movies}}
	getRules := func() *cf.RuleSet { return rules }
	lib := &library.Service{Store: st, TMDB: fakeTMDB{}, TVDB: fakeMeta{}, Movies: fakeMeta{},
		Roots: func() []string { r := e.cfg.Paths.Roots; return []string{r.Series, r.Anime, r.Movie} }}
	ixc := &indexer.Client{List: func() []indexer.Indexer { return indexer.Configured(e.cfg) }, Key: func(n string) string { return e.cfg.Secrets.Indexers[n] },
		HTTP: ixSrv.Client(), State: st, Requests: st}
	grabber := &scheduler.Grabber{Store: st, Config: getCfg, Indexer: ixc, HTTP: http.DefaultClient}
	searcher := &scheduler.Searcher{Store: st, Indexer: ixc,
		Scenes: func(context.Context) *scene.Scenes { return scene.New(nil) }, Rules: getRules, Grab: grabber.GrabAs}
	e.srv = &Server{Store: st, Lib: lib, Search: searcher, Config: getCfg, Rules: getRules, HTTP: http.DefaultClient,
		Importer: &importer.Importer{Store: st, Lib: lib, Config: getCfg, Rules: getRules}, Version: "test", DataDir: dir}
	mux := http.NewServeMux()
	e.srv.Routes(mux)
	e.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{Sub: "ada", Name: "Ada", Role: auth.Admin}))
		case "viewer":
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{Sub: "vic", Name: "Vic", Role: auth.Viewer}))
		case "app":
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{Sub: "api:app", Name: "app", Role: auth.Machine, Scope: config.ScopeRequests}))
		case "reader":
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{Sub: "api:scan", Name: "scan", Role: auth.Machine, Scope: config.ScopeRead}))
		}
		mux.ServeHTTP(w, r)
	})
	return e
}

// do sends a request as user ("" anonymous) and decodes the JSON answer into out.
func (e *env) do(user, method, path string, body any, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", user)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if out != nil && rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body.String())
		}
	}
	if rec.Code >= 400 {
		e.t.Logf("%s %s: %d %s", method, path, rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	return rec.Code
}

func (e *env) ok(method, path string, body any, out any) {
	e.t.Helper()
	if code := e.do("admin", method, path, body, out); code >= 300 {
		e.t.Fatalf("%s %s: %d", method, path, code)
	}
}

func (e *env) addSeries() int64 {
	var res struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 77, "monitored": true}, &res)
	return res.ID
}

func (e *env) history(action string) []history {
	var hs []history
	e.ok("GET", "/api/history?action="+action, nil, &hs)
	return hs
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	if code := e.do("", "GET", "/api/items", nil, nil); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
	if code := e.do("viewer", "GET", "/api/items", nil, nil); code != 200 {
		t.Errorf("viewer read: %d", code)
	}
	for _, r := range [][2]string{{"POST", "/api/items"}, {"GET", "/api/lookup?kind=series&term=x"}, {"DELETE", "/api/items/1"},
		{"POST", "/api/search"}, {"POST", "/api/manualimport"}, {"PUT", "/api/ui/background"}} {
		if code := e.do("viewer", r[0], r[1], map[string]any{}, nil); code != 403 {
			t.Errorf("viewer %s %s: %d", r[0], r[1], code)
		}
	}
	req := httptest.NewRequest("POST", "/api/items/1/refresh", strings.NewReader("a=b"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Test-User", "admin")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %d", rec.Code)
	}
	var me auth.User
	e.do("viewer", "GET", "/api/me", nil, &me)
	if me.Role != auth.Viewer {
		t.Errorf("me %+v", me)
	}
}

func TestLibraryActions(t *testing.T) {
	e := newEnv(t)
	var found []lookupResult
	e.ok("GET", "/api/lookup?kind=series&term=show", nil, &found)
	if len(found) != 1 || found[0].TvdbID != 77 || found[0].LibraryID != 0 {
		t.Fatalf("lookup %+v", found)
	}
	e.ok("GET", "/api/lookup?kind=series&term=tvdb:77", nil, &found)
	id := e.addSeries()
	e.ok("GET", "/api/lookup?kind=movie&term=tmdb:603", nil, &found)
	if code := e.do("admin", "POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 77}, nil); code != 409 {
		t.Errorf("second add: %d", code)
	}
	if code := e.do("admin", "POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 78, "profile": "movies"}, nil); code != 400 {
		t.Errorf("wrong kind of profile: %d", code)
	}
	var movie struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "movie", "tmdbId": 603, "monitored": true}, &movie)

	var items []item
	e.ok("GET", "/api/items", nil, &items)
	if len(items) != 2 || items[1].Path != filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]") ||
		items[0].Path != filepath.Join(e.dir, "movies", "The Film (2024)") || items[1].Episodes != 4 || items[1].Meta.Overview != "A show." {
		t.Fatalf("items %+v", items)
	}
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if len(d.Seasons) != 2 || len(d.Seasons[0].Episodes) != 3 {
		t.Fatalf("detail %+v", d)
	}
	ep1 := d.Seasons[0].Episodes[0].ID

	// Series: monitoring, profile, type, refresh, re-identify.
	e.ok("PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"monitored": false, "profile": "hd2"}, nil)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.Monitored || d.Profile != "hd2" {
		t.Errorf("after patch %+v", d.item)
	}
	// Profiles are per kind: a series takes no anime profile (moving between
	// libraries is TestMoveLibrary).
	if code := e.do("admin", "PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"profile": "anime"}, nil); code != 400 {
		t.Errorf("anime profile on a series: %d", code)
	}
	if code := e.do("admin", "POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 79, "seriesType": "anime", "profile": "hd"}, nil); code != 400 {
		t.Errorf("add anime with a series profile: %d", code)
	}
	if code := e.do("admin", "PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"seriesType": "weird"}, nil); code != 400 {
		t.Errorf("bad type: %d", code)
	}
	e.ok("POST", "/api/items/bulk", map[string]any{"ids": []int64{id, movie.ID}, "monitored": true, "search": false}, nil)
	e.ok("POST", fmt.Sprintf("/api/items/%d/refresh", id), nil, nil)
	e.ok("POST", fmt.Sprintf("/api/items/%d/refresh", movie.ID), nil, nil)
	e.ok("POST", fmt.Sprintf("/api/items/%d/reidentify", id), map[string]any{"id": 78}, nil)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.TvdbID != 78 {
		t.Errorf("reidentify: %d", d.TvdbID)
	}
	if code := e.do("admin", "POST", fmt.Sprintf("/api/items/%d/reidentify", id), map[string]any{"id": 404}, nil); code != 404 {
		t.Errorf("unknown id: %d", code)
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/reidentify", movie.ID), map[string]any{"id": 604}, nil)

	// Season and episode monitoring.
	e.ok("PUT", fmt.Sprintf("/api/items/%d/seasons/2", id), map[string]any{"monitored": false}, nil)
	e.ok("PUT", fmt.Sprintf("/api/episodes/%d", ep1), map[string]any{"monitored": false}, nil)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.Seasons[1].Monitored || d.Seasons[1].Episodes[0].Monitored || d.Seasons[0].Episodes[0].Monitored {
		t.Errorf("monitoring %+v", d.Seasons)
	}

	// Disk: a stray file is found by rescan, listed as unknown until then.
	sdir := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]", "Season 01")
	os.MkdirAll(sdir, 0o755)
	os.WriteFile(filepath.Join(sdir, "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), make([]byte, 10), 0o644)
	os.MkdirAll(filepath.Join(e.dir, "tv", "Stranger Folder"), 0o755)
	var unknown []unknownEntry
	e.ok("GET", "/api/library/unknown", nil, &unknown)
	if len(unknown) != 2 {
		t.Errorf("unknown %v", unknown)
	}
	var scan library.ScanResult
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, &scan)
	if scan.Added != 1 {
		t.Errorf("rescan %+v", scan)
	}
	var rescan TaskStarted
	e.ok("POST", "/api/library/rescan", nil, &rescan)
	if done := e.waitTask(rescan.Task.ID); done.Error != "" || !strings.HasPrefix(done.Result, "0 files found, 0 gone; 1 not scanned") {
		t.Errorf("library rescan %+v", done)
	}
	e.ok("GET", "/api/library/unknown", nil, &unknown)
	if len(unknown) != 1 {
		t.Errorf("unknown after rescan %v", unknown)
	}

	// File: rename with preview, reassign, delete.
	var plan []importer.Rename
	e.ok("GET", fmt.Sprintf("/api/items/%d/rename", id), nil, &plan)
	// reidentified as tvdb 78: the folder comes first, then the file
	if len(plan) != 2 || plan[0].FileID != 0 || filepath.Base(plan[0].To) != "The Show (2024) [tvdbid-78]" {
		t.Fatalf("rename plan %+v", plan)
	}
	plan = plan[1:]
	if len(plan) != 1 || plan[0].To != "Season 01/The Show - S01E02 - Two [WEBDL-1080p].mkv" {
		t.Fatalf("rename plan %+v", plan)
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/rename", id), map[string]any{"fileIds": []int64{plan[0].FileID}}, nil)
	if _, err := os.Stat(filepath.Join(sdir, "The Show - S01E02 - Two [WEBDL-1080p].mkv")); err != nil {
		t.Errorf("renamed file: %v", err)
	}
	ep3 := d.Seasons[0].Episodes[2].ID
	e.ok("PUT", fmt.Sprintf("/api/files/%d", plan[0].FileID), map[string]any{"itemId": id, "episodeIds": []int64{ep3}}, nil)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.Seasons[0].Episodes[2].FileID != plan[0].FileID || d.Seasons[0].Episodes[1].FileID != 0 {
		t.Errorf("reassign %+v", d.Seasons[0].Episodes)
	}
	e.ok("DELETE", fmt.Sprintf("/api/files/%d", plan[0].FileID), nil, nil)
	if _, err := os.Stat(filepath.Join(sdir, "The Show - S01E02 - Two [WEBDL-1080p].mkv")); !os.IsNotExist(err) {
		t.Errorf("file not deleted: %v", err)
	}

	// Mark as failed: the file is deleted, its release blocklisted and its episodes searched again.
	os.WriteFile(filepath.Join(sdir, "The.Show.S01E01.720p.HDTV.x264-LOL.mkv"), make([]byte, 10), 0o644)
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, &scan)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	fid := d.Seasons[0].Episodes[0].FileID
	var failed TaskStarted
	e.ok("POST", fmt.Sprintf("/api/files/%d/fail", fid), nil, &failed)
	if failed.Task.Label != "Search again for The.Show.S01E01.720p.HDTV.x264-LOL" {
		t.Errorf("fail task %+v", failed.Task)
	}
	e.waitTask(failed.Task.ID)
	if _, err := os.Stat(filepath.Join(sdir, "The.Show.S01E01.720p.HDTV.x264-LOL.mkv")); !os.IsNotExist(err) {
		t.Errorf("failed file not deleted: %v", err)
	}
	var blocked []struct{ Title, Reason string }
	e.ok("GET", "/api/blocklist", nil, &blocked)
	if !slices.ContainsFunc(blocked, func(b struct{ Title, Reason string }) bool { return b.Title == "The.Show.S01E01.720p.HDTV.x264-LOL" }) {
		t.Errorf("blocklist %+v", blocked)
	}
	if hs := e.history("release.failed"); len(hs) != 1 {
		t.Errorf("history %+v", hs)
	}

	// Mark several as failed: each file goes, each release is blocklisted, one search.
	for _, n := range []string{"The.Show.S01E01.1080p.WEB.h264-GRP.mkv", "The.Show.S01E02.1080p.WEB.h264-GRP.mkv"} {
		os.WriteFile(filepath.Join(sdir, n), make([]byte, 10), 0o644)
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, &scan)
	d = itemDetail{}
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	var fids []int64
	for _, ep := range d.Seasons[0].Episodes {
		if ep.FileID != 0 {
			fids = append(fids, ep.FileID)
		}
	}
	if len(fids) != 2 {
		t.Fatalf("files %v", fids)
	}
	var bulk struct {
		Failed  int
		Skipped []string
		Task    *Task
		Error   string
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/fail-files", id), map[string]any{"fileIds": fids}, &bulk)
	if bulk.Failed != 2 || bulk.Task == nil || bulk.Task.Label != "Search again for 2 failed files" || bulk.Error != "" {
		t.Fatalf("bulk fail %+v", bulk)
	}
	e.waitTask(bulk.Task.ID)
	blocked = nil
	e.ok("GET", "/api/blocklist", nil, &blocked)
	if len(blocked) != 3 {
		t.Errorf("blocklist after bulk %+v", blocked)
	}
	if code := e.do("admin", "POST", fmt.Sprintf("/api/items/%d/fail-files", id), map[string]any{"fileIds": []int64{}}, nil); code != 400 {
		t.Errorf("no files: %d", code)
	}

	// Delete with files.
	e.ok("DELETE", fmt.Sprintf("/api/items/%d?deleteFiles=true", id), nil, nil)
	if _, err := os.Stat(filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]")); !os.IsNotExist(err) {
		t.Errorf("folder kept: %v", err)
	}
	if code := e.do("admin", "GET", fmt.Sprintf("/api/items/%d", id), nil, nil); code != 404 {
		t.Errorf("deleted item: %d", code)
	}
	hs := e.history("series.deleted")
	if len(hs) != 1 || hs[0].Actor != "ada" || hs[0].ActorName != "Ada" {
		t.Errorf("history %+v", hs)
	}
	var all []history
	e.ok("GET", "/api/history?actor=ada&limit=500", nil, &all)
	if len(all) < 15 {
		t.Errorf("admin history has %d entries", len(all))
	}
	e.ok("GET", fmt.Sprintf("/api/history?item=%d", movie.ID), nil, &all)
	if len(all) == 0 || all[0].ItemID != movie.ID {
		t.Errorf("item history %+v", all)
	}
}

func TestSearchQueueAndImport(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	ep1, ep2 := d.Seasons[0].Episodes[0].ID, d.Seasons[0].Episodes[1].ID

	// Interactive: all releases, rejected included, with scores; grab a rejected one.
	// It runs in the background; the admin polls it.
	var sv sessionView
	e.ok("POST", "/api/search/interactive", map[string]any{"itemId": id, "episodeId": ep1}, &sv)
	path := fmt.Sprintf("/api/search/interactive/%d", sv.ID)
	for start := time.Now(); sv.Running && time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		e.ok("GET", path, nil, &sv)
	}
	var list []sessionView
	e.ok("GET", "/api/search/interactive", nil, &list)
	if sv.Running || sv.Failed || sv.Label != "The Show 1x01" || len(list) != 1 || list[0].Count != 4 || list[0].Results != nil {
		t.Fatalf("interactive search %+v, list %+v", sv, list)
	}
	res := sv.Results
	if len(res) != 4 || len(res[0].Rejections) != 0 || res[0].Quality != "WEBDL-1080p" || len(res[0].Formats) != len(res[0].FormatScores) {
		t.Fatalf("interactive %+v", res)
	}
	var rejected decisionView
	for _, r := range res {
		if r.Release.Title == "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb" {
			rejected = r
		}
	}
	if len(rejected.Rejections) == 0 {
		t.Fatalf("1x02 should be rejected in a 1x01 search: %+v", rejected)
	}
	e.ok("POST", "/api/search/grab", map[string]any{"key": rejected.Key}, nil)
	if code := e.do("admin", "POST", "/api/search/grab", map[string]any{"key": "nope"}, nil); code != 400 {
		t.Errorf("unknown key: %d", code)
	}
	// Pages, sorted on the server (grabbed first, rejected last); rank stays ratatosk's order.
	var page sessionView
	e.ok("GET", path+"?limit=3&sort=size&desc=false", nil, &page)
	if page.Count != 4 || len(page.Results) != 3 || page.Results[0].Key != rejected.Key || page.Results[0].Grabbed == "" || page.Results[1].Grabbed != "" ||
		len(page.Results[1].Rejections) != 0 || page.Results[1].Release.Size > page.Results[2].Release.Size && len(page.Results[2].Rejections) == 0 {
		t.Errorf("page %+v", page)
	}
	e.ok("GET", path+"?sort=rank", nil, &page)
	for i := 2; i < len(page.Results); i++ {
		a, b := page.Results[i-1], page.Results[i]
		if ra, rb := len(a.Rejections) > 0, len(b.Rejections) > 0; ra && !rb || ra == rb && a.Rank > b.Rank {
			t.Errorf("rank order: %d before %d", a.Rank, b.Rank)
		}
	}
	var packs sessionView
	e.ok("GET", path+"?packs=true", nil, &packs) // the indexer has no season packs
	if packs.Count != 0 || packs.Packs != 0 || len(packs.Results) != 0 {
		t.Errorf("season packs only %+v", packs)
	}
	// Filters: rejected hidden; every search term in the title, indexer or quality.
	for query, want := range map[string]int{"rejected=false": 2, "q=hdtv": 1, "q=NTb+1080p": 3, "q=ntb+webdl-1080p+main&rejected=false": 1, "q=nothing": 0} {
		var f sessionView
		e.ok("GET", path+"?"+query, nil, &f)
		if f.Count != want || len(f.Results) != want {
			t.Errorf("%s: %d (%d rows), want %d", query, f.Count, len(f.Results), want)
		}
	}
	if code := e.do("admin", "GET", path+"?sort=nope", nil, nil); code != 400 {
		t.Errorf("unknown sort: %d", code)
	}
	e.ok("DELETE", path, nil, nil)
	if code := e.do("admin", "GET", path, nil, nil); code != 404 {
		t.Errorf("stopped search: %d", code)
	}
	// A season pack search grabs no episode releases.
	var started TaskStarted
	e.ok("POST", "/api/search", map[string]any{"itemId": id, "season": 1, "packs": true}, &started)
	if done := e.waitTask(started.Task.ID); done.Result != "nothing grabbed" || done.Label != "Search The Show season 1 packs" {
		t.Errorf("season packs %+v", done)
	}
	// Automatic search for season 1: grabs 1x01 (1x02 is already queued).
	e.ok("POST", "/api/search", map[string]any{"itemId": id, "season": 1}, &started)
	if done := e.waitTask(started.Task.ID); done.Result != "grabbed The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb" || done.Label != "Search The Show season 1" || done.Target == nil || *done.Target.Season != 1 {
		t.Errorf("automatic %+v", done)
	}
	if hs := e.history("release.grabbed"); len(hs) != 2 || hs[1].Actor != "ada" {
		t.Errorf("grab history %+v", hs)
	}

	var q []queueEntry
	e.ok("GET", "/api/queue", nil, &q)
	if len(q) != 2 || q[0].Remaining == 0 || q[0].GrabbedBy != "ada" {
		t.Fatalf("queue %+v", q)
	}
	var act struct{ Queue queueSummary }
	e.ok("GET", "/api/activity", nil, &act)
	if act.Queue != (queueSummary{Count: 2}) {
		t.Errorf("activity queue %+v", act.Queue)
	}
	var found []lookupResult
	e.ok("GET", "/api/lookup?kind=series&term=show", nil, &found)
	if len(found) != 1 || found[0].LibraryID != id || found[0].Queued != 2 {
		t.Errorf("lookup marks %+v", found)
	}
	// Remove + blocklist + search again.
	e.ok("DELETE", fmt.Sprintf("/api/queue/%d?blocklist=true&search=true", q[1].ID), nil, nil)
	// the queue shows only active downloads; a removed one lives on in history
	var after []queueEntry
	e.ok("GET", "/api/queue", nil, &after)
	for _, x := range after {
		if x.ID == q[1].ID {
			t.Errorf("removed download still queued: %+v", x)
		}
	}
	var bl []struct {
		ID    int64
		Title string
	}
	e.ok("GET", "/api/blocklist", nil, &bl)
	if len(bl) != 1 || bl[0].Title != "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb" {
		t.Errorf("blocklist %+v", bl)
	}
	e.ok("DELETE", fmt.Sprintf("/api/blocklist/%d", bl[0].ID), nil, nil)
	e.ok("GET", "/api/blocklist", nil, &bl)
	if len(bl) != 0 || len(e.history("blocklist.removed")) != 1 || len(e.sab.deleted) == 0 {
		t.Errorf("unblock: %+v deleted %v", bl, e.sab.deleted)
	}

	// Retry import needs a completed download.
	if code := e.do("admin", "POST", fmt.Sprintf("/api/queue/%d/retry", q[0].ID), nil, nil); code != 409 {
		t.Errorf("retry of a queued download: %d", code)
	}
	e.st.Q.SetDownloadState(e.ctx, dbState(q[0].ID, "completed", "needs manual import: x"))
	e.ok("POST", fmt.Sprintf("/api/queue/%d/retry", q[0].ID), nil, nil)
	if rm, rt := e.history("download.removed"), e.history("download.retried"); len(rm) != 1 || rm[0].Actor != "ada" || len(rt) != 1 {
		t.Errorf("history: removed %+v, retried %+v", rm, rt)
	}

	// Manual import: from a path, mapping the obfuscated file by hand.
	dl := filepath.Join(e.dir, "downloads", "job")
	os.MkdirAll(dl, 0o755)
	os.WriteFile(filepath.Join(dl, "abc.mkv"), make([]byte, 10), 0o644)
	var cands struct {
		Files []importer.ManualFile
	}
	e.ok("GET", "/api/manualimport?path="+dl, nil, &cands)
	if len(cands.Files) != 1 || cands.Files[0].ItemID != 0 {
		t.Fatalf("candidates %+v", cands)
	}
	if code := e.do("admin", "GET", "/api/manualimport?path=/etc", nil, nil); code != 400 {
		t.Errorf("outside downloads: %d", code)
	}
	// A later file that fails does not hide the ones imported before it: the UI drops those rows.
	var imp struct {
		Imported, Paths []string
		Error           string
	}
	e.ok("POST", "/api/manualimport", []map[string]any{{"path": filepath.Join(dl, "abc.mkv"), "itemId": id,
		"episodeIds": []int64{ep2}, "quality": map[string]any{"Name": "HDTV-720p", "Version": 1}},
		{"path": filepath.Join(dl, "abc.mkv"), "itemId": 999}}, &imp)
	if len(imp.Imported) != 1 || !strings.HasSuffix(imp.Imported[0], "The Show - S01E02 - Two [HDTV-720p].mkv") ||
		len(imp.Paths) != 1 || imp.Paths[0] != filepath.Join(dl, "abc.mkv") || !strings.Contains(imp.Error, "item 999 not found") {
		t.Errorf("manual import %+v", imp)
	}
	if code := e.do("admin", "POST", "/api/manualimport", []map[string]any{{"path": filepath.Join(dl, "abc.mkv"), "itemId": 999}}, nil); code != 400 {
		t.Errorf("nothing imported: %d", code)
	}
	// From a download's output folder.
	os.MkdirAll(e.sab.complete, 0o755)
	os.WriteFile(filepath.Join(e.sab.complete, "the.show.s01e03.mkv"), make([]byte, 10), 0o644)
	id2, _ := e.st.Q.InsertDownload(e.ctx, dbDownload("nzo_done", id))
	e.ok("GET", fmt.Sprintf("/api/manualimport?downloadId=%d", id2), nil, &cands)
	if len(cands.Files) != 1 || cands.Files[0].ItemID != id || len(cands.Files[0].EpisodeIDs) != 1 {
		t.Errorf("download candidates %+v", cands)
	}
	if hs := e.history("file.imported"); len(hs) != 1 || hs[0].Actor != "ada" {
		t.Errorf("import history %+v", hs)
	}
}

func TestConfigStatusBackground(t *testing.T) {
	e := newEnv(t)
	var c struct {
		YAML     string
		TrashRef string
		Secrets  []struct {
			Name string
			Set  bool
		}
	}
	e.ok("GET", "/api/config", nil, &c)
	if !strings.Contains(c.YAML, "sabnzbd") || strings.Contains(c.YAML, "APIKey") || c.TrashRef != "abc" {
		t.Errorf("config yaml %s", c.YAML)
	}
	set := map[string]bool{}
	for _, s := range c.Secrets {
		set[s.Name] = s.Set
	}
	_, compat := set["RATATOSK_API_KEY"] // there is no compat API
	if !set["RATATOSK_CLIENT_SAB_API_KEY"] || !set["RATATOSK_INDEXER_MAIN_API_KEY"] || compat {
		t.Errorf("secrets %+v", c.Secrets)
	}
	var st struct {
		Connections []struct {
			Name string
			OK   bool
		}
	}
	e.ok("GET", "/api/status", nil, &st)
	if len(st.Connections) != 3 || st.Connections[0].Name != "tmdb" || st.Connections[1].Name != "tvdb" || !st.Connections[2].OK {
		t.Errorf("status %+v", st)
	}

	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...)
	req := httptest.NewRequest("PUT", "/api/ui/background", bytes.NewReader(png))
	req.Header.Set("X-Requested-With", "ratatosk")
	req.Header.Set("X-Test-User", "admin")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/ui/background", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("serve: %d %v", rec.Code, rec.Header())
	}
	// the UI's versioned URL is cached for good; a stale version is not
	for v, want := range map[string]string{rec.Header().Get("Last-Modified"): "public, max-age=31536000, immutable", "old": "no-cache"} {
		rec = httptest.NewRecorder()
		e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/ui/background?v="+url.QueryEscape(v), nil))
		if got := rec.Header().Get("Cache-Control"); got != want {
			t.Errorf("v=%s: Cache-Control %q, want %q", v, got, want)
		}
	}
	req = httptest.NewRequest("PUT", "/api/ui/background", strings.NewReader("<svg onload=alert(1)>"))
	req.Header.Set("X-Requested-With", "ratatosk")
	req.Header.Set("X-Test-User", "admin")
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("non-image upload: %d", rec.Code)
	}
	e.ok("DELETE", "/api/ui/background", nil, nil)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/ui/background", nil))
	if rec.Code != 404 || len(e.history("ui.background.set")) != 1 || len(e.history("ui.background.removed")) != 1 {
		t.Errorf("after remove: %d", rec.Code)
	}
}

func dbState(id int64, state, msg string) db.SetDownloadStateParams {
	return db.SetDownloadStateParams{ID: id, State: state, Error: msg}
}

func dbDownload(clientID string, item int64) db.InsertDownloadParams {
	return db.InsertDownloadParams{Client: "sab", ClientID: clientID, ReleaseJson: `{"title":"The.Show.S01E03.1080p.WEB-DL.DDP5.1.H.264-NTb"}`,
		DecisionJson: "{}", ItemID: sql.NullInt64{Int64: item, Valid: true}, TargetJson: "{}", State: "completed",
		GrabbedAt: time.Now().UTC().Format(time.RFC3339), GrabbedBy: "system"}
}

// waitTask polls /api/activity until the task finished.
func (e *env) waitTask(id int64) Task {
	e.t.Helper()
	for range 500 {
		var a struct{ Tasks []Task }
		e.ok("GET", "/api/activity", nil, &a)
		for _, t := range a.Tasks {
			if t.ID == id && t.Finished != nil {
				return t
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("task %d did not finish", id)
	return Task{}
}

func TestBulkDelete(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	var movie struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "movie", "tmdbId": 603, "monitored": true}, &movie)
	var m itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", movie.ID), nil, &m)
	os.MkdirAll(m.Path, 0o755)
	os.WriteFile(filepath.Join(m.Path, "film.mkv"), make([]byte, 10), 0o644)

	if code := e.do("viewer", "POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "delete": true}, nil); code != 403 {
		t.Errorf("viewer bulk delete: %d", code)
	}
	if code := e.do("admin", "POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "delete": true, "search": true}, nil); code != 400 {
		t.Errorf("delete combined with other changes: %d", code)
	}
	// a task; an id deleted already (a stale selection in the UI) is skipped, not an error
	var started TaskStarted
	e.ok("POST", "/api/items/bulk", map[string]any{"ids": []int64{id, 424242, movie.ID}, "delete": true, "deleteFiles": true}, &started)
	if tk := e.waitTask(started.Task.ID); tk.Error != "" || tk.Result != "deleted 2 items, 1 already gone" || tk.Done != 3 || tk.Total != 3 {
		t.Errorf("task %+v", tk)
	}
	var items []item
	e.ok("GET", "/api/items", nil, &items)
	if len(items) != 0 {
		t.Errorf("left %+v", items)
	}
	if _, err := os.Stat(m.Path); !os.IsNotExist(err) {
		t.Errorf("movie folder kept: %v", err)
	}
	if hs := e.history("movie.deleted"); len(hs) != 1 || hs[0].Actor != "ada" {
		t.Errorf("history %+v", hs)
	}
}

func TestMoveLibrary(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	old := d.Path
	os.MkdirAll(filepath.Join(old, "Season 01"), 0o755)
	os.WriteFile(filepath.Join(old, "Season 01", "x.mkv"), make([]byte, 10), 0o644)

	// Standard and daily stay in the series library; anime is another library.
	e.ok("PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"seriesType": "daily"}, nil)
	if code := e.do("admin", "PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"seriesType": "anime"}, nil); code != 400 {
		t.Errorf("patch to anime: %d", code)
	}
	if code := e.do("admin", "POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "seriesType": "anime"}, nil); code < 300 {
		t.Errorf("bulk to anime accepted: %d", code)
	}
	if code := e.do("admin", "POST", fmt.Sprintf("/api/items/%d/move", id), map[string]any{"seriesType": "anime", "profile": "hd"}, nil); code != 400 {
		t.Errorf("move with a series profile: %d", code)
	}

	e.ok("POST", fmt.Sprintf("/api/items/%d/move", id), map[string]any{"seriesType": "anime"}, nil)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	want := filepath.Join(e.dir, "anime", filepath.Base(old))
	if d.SeriesType != "anime" || d.Profile != "anime" || d.Path != want {
		t.Fatalf("after move %+v", d.item)
	}
	if _, err := os.Stat(filepath.Join(want, "Season 01", "x.mkv")); err != nil {
		t.Errorf("files not moved: %v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old folder left: %v", err)
	}
	if hs := e.history("series.moved"); len(hs) != 1 || hs[0].Actor != "ada" {
		t.Errorf("history %+v", hs)
	}
	// And back, choosing type and profile.
	e.ok("POST", fmt.Sprintf("/api/items/%d/move", id), map[string]any{"seriesType": "standard", "profile": "hd2"}, nil)
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.SeriesType != "standard" || d.Profile != "hd2" || d.Path != old {
		t.Errorf("after move back %+v", d.item)
	}
	var movie struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "movie", "tmdbId": 603}, &movie)
	if code := e.do("admin", "POST", fmt.Sprintf("/api/items/%d/move", movie.ID), map[string]any{"seriesType": "anime"}, nil); code != 400 {
		t.Errorf("move a movie: %d", code)
	}
}

// The series switch, also in bulk, leaves season and episode monitoring alone
// (a master switch, as in Sonarr); see also TestSeriesMonitorIsMaster.
func TestSeriesMonitoringKeepsSeasons(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	monitored := func() (seasons, episodes []bool) {
		var d itemDetail
		e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
		for _, s := range d.Seasons {
			seasons = append(seasons, s.Monitored)
			for _, ep := range s.Episodes {
				episodes = append(episodes, ep.Monitored)
			}
		}
		return
	}
	e.ok("PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"monitored": false}, nil)
	if s, eps := monitored(); fmt.Sprint(s, eps) != "[true true] [true true true true]" {
		t.Errorf("after unmonitor: %v %v", s, eps)
	}
	e.ok("POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "monitored": true}, nil)
	if s, eps := monitored(); fmt.Sprint(s, eps) != "[true true] [true true true true]" {
		t.Errorf("after monitor: %v %v", s, eps)
	}
	// Changing only the profile leaves season monitoring alone.
	e.ok("PUT", fmt.Sprintf("/api/items/%d/seasons/2", id), map[string]any{"monitored": false}, nil)
	e.ok("PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"profile": "hd2"}, nil)
	if s, _ := monitored(); fmt.Sprint(s) != "[true false]" {
		t.Errorf("profile change touched seasons: %v", s)
	}
}

func TestPanicIsAnError(t *testing.T) {
	e := newEnv(t)
	mux := http.NewServeMux()
	mux.Handle("GET /boom", e.srv.handle(auth.Viewer, func(*http.Request, auth.User) (any, error) { panic("boom") }))
	req := httptest.NewRequest("GET", "/boom", nil)
	req = req.WithContext(auth.WithUser(req.Context(), auth.User{Sub: "v", Role: auth.Viewer}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "internal error: boom") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestAddFromUnknownFolder(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.dir, "movies", "Suzume (2022)")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "Suzume.2022.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), make([]byte, 10), 0o644)
	os.MkdirAll(filepath.Join(e.dir, "anime", "Frieren [tvdbid-424536]"), 0o755)

	var unknown []unknownEntry
	e.ok("GET", "/api/library/unknown", nil, &unknown)
	want := []unknownEntry{{Path: filepath.Join(e.dir, "anime", "Frieren [tvdbid-424536]"), Kind: "anime", Term: "tvdb:424536", TvdbID: 424536},
		{Path: dir, Kind: "movie", Term: "Suzume (2022)"}}
	if fmt.Sprint(unknown) != fmt.Sprint(want) {
		t.Fatalf("unknown %+v", unknown)
	}

	// Added with its folder: the item keeps the folder and its file is scanned in.
	var res struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "movie", "tmdbId": 916224, "path": dir}, &res)
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", res.ID), nil, &d)
	if d.Path != dir || len(d.Files) != 1 {
		t.Errorf("added %+v", d)
	}
	// the sidebar's count follows in the background
	var a struct{ Unknown int }
	for deadline := time.Now().Add(5 * time.Second); a.Unknown != 1 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		e.ok("GET", "/api/activity", nil, &a)
	}
	if a.Unknown != 1 {
		t.Errorf("activity unknown %d", a.Unknown)
	}
	e.ok("GET", "/api/library/unknown", nil, &unknown)
	if len(unknown) != 1 {
		t.Errorf("unknown after add %+v", unknown)
	}

	// Only a folder directly in the item's root.
	for _, p := range []string{filepath.Join(e.dir, "tv", "Elsewhere"), filepath.Join(e.dir, "anime", "Frieren [tvdbid-424536]"), "/etc"} {
		if code := e.do("admin", "POST", "/api/items", map[string]any{"kind": "movie", "tmdbId": 1, "path": p}, nil); code != 400 {
			t.Errorf("path %s: %d", p, code)
		}
	}
}

func TestTopFolder(t *testing.T) {
	rs := config.ByKind{Series: "/media/tv", Movie: "/media/movies"}
	for p, want := range map[string]string{
		"/media/tv/Show [tvdbid-1]/Season 01/a.mkv": "/media/tv/Show [tvdbid-1]",
		"/media/tv/Show [tvdbid-1]/a.mkv":           "/media/tv/Show [tvdbid-1]",
		"/media/tv/Show [tvdbid-1]":                 "",
		"/media/tv/loose.mkv":                       "",
		"/elsewhere/x/y.mkv":                        "",
	} {
		if got := topFolder(p, rs); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
}

func TestFolderIDs(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		tvdb, tmdb int
	}{
		{"The Show (2024) [tvdbid-77]", "series", 77, 0},
		{"The Show {tmdb-1077} [tvdb-77]", "series", 77, 1077},
		{"The Film (2024) [tmdbid-603]", "movie", 0, 603},
		{"The Film (2024) [tvdbid-9]", "movie", 0, 0},
		{"The Show (2024)", "series", 0, 0},
	} {
		if tv, tm := folderIDs(c.name, c.kind); tv != c.tvdb || tm != c.tmdb {
			t.Errorf("%s: %d %d", c.name, tv, tm)
		}
	}
}

// Library import adds identified folders in one task: only what is on disk is
// monitored, nothing is searched, and unidentified folders are refused.
func TestLibraryImport(t *testing.T) {
	e := newEnv(t)
	show := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]")
	os.MkdirAll(filepath.Join(show, "Season 01"), 0o755)
	for n := 1; n <= 2; n++ {
		os.WriteFile(filepath.Join(show, "Season 01", fmt.Sprintf("The.Show.S01E0%d.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv", n)), make([]byte, 10), 0o644)
	}
	film := filepath.Join(e.dir, "movies", "The Film (2024) {tmdb-603}")
	os.MkdirAll(film, 0o755)
	os.WriteFile(filepath.Join(film, "The.Film.2024.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), make([]byte, 10), 0o644)
	mystery := filepath.Join(e.dir, "movies", "Mystery")
	os.MkdirAll(mystery, 0o755)

	var unknown []unknownEntry
	e.ok("GET", "/api/library/unknown", nil, &unknown)
	ids := map[string][2]int{}
	for _, u := range unknown {
		ids[u.Path] = [2]int{u.TvdbID, u.TmdbID}
	}
	if ids[show] != [2]int{77, 0} || ids[film] != [2]int{0, 603} || ids[mystery] != [2]int{} {
		t.Fatalf("unknown %+v", unknown)
	}

	for _, body := range [][]map[string]any{{{"path": mystery}}, {{"path": "/etc", "tmdbId": 1}}, {}} {
		if code := e.do("admin", "POST", "/api/library/import", body, nil); code != 400 {
			t.Errorf("import %v: %d", body, code)
		}
	}

	var task Task
	e.ok("POST", "/api/library/import", []map[string]any{{"path": show, "tvdbId": 77}, {"path": film, "tmdbId": 603}}, &task)
	waitTask(t, e, task.ID)

	var items []struct {
		ID        int64
		Kind      string
		Monitored bool
	}
	e.ok("GET", "/api/items", nil, &items)
	if len(items) != 2 {
		t.Fatalf("items %+v", items)
	}
	for _, it := range items {
		var d itemDetail
		e.ok("GET", fmt.Sprintf("/api/items/%d", it.ID), nil, &d)
		if !d.Monitored {
			t.Errorf("%s not monitored", d.Title)
		}
		if it.Kind == "movie" {
			if d.Path != film || len(d.Files) != 1 {
				t.Errorf("movie %+v", d)
			}
			continue
		}
		got := map[string]bool{}
		for _, s := range d.Seasons {
			got[fmt.Sprintf("S%d", s.Number)] = s.Monitored
			for _, ep := range s.Episodes {
				got[fmt.Sprintf("S%dE%d", ep.Season, ep.Number)] = ep.Monitored
			}
		}
		want := map[string]bool{"S1": true, "S1E1": true, "S1E2": true, "S1E3": false, "S2": false, "S2E1": false}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("monitoring %v", got)
		}
	}
	var q []any
	e.ok("GET", "/api/queue", nil, &q)
	if len(q) != 0 {
		t.Errorf("import searched: queue %v", q)
	}
	// monitor-on-disk resets hand-made monitoring to the files
	sid := items[0].ID
	if items[0].Kind != "series" {
		sid = items[1].ID
	}
	e.ok("PUT", fmt.Sprintf("/api/items/%d/seasons/2", sid), map[string]any{"monitored": true}, nil)
	e.ok("POST", fmt.Sprintf("/api/items/%d/monitor-on-disk", sid), nil, nil)
	var sd itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", sid), nil, &sd)
	for _, s := range sd.Seasons {
		for _, ep := range s.Episodes {
			if ep.Monitored != (ep.FileID != 0) {
				t.Errorf("after monitor-on-disk: %+v", ep)
			}
		}
	}
	// manual import of the imported folder offers only what the library lacks
	os.WriteFile(filepath.Join(show, "Season 01", "The.Show.S09E99.mkv"), make([]byte, 10), 0o644)
	var mi struct{ Files []importer.ManualFile }
	e.ok("GET", "/api/manualimport?path="+url.QueryEscape(show), nil, &mi)
	if len(mi.Files) != 1 || filepath.Base(mi.Files[0].Path) != "The.Show.S09E99.mkv" {
		t.Errorf("manual import of an imported folder: %+v", mi.Files)
	}

	// A folder whose series is already in the library fails alone; the task says so.
	again := filepath.Join(e.dir, "tv", "The Show again [tvdbid-77]")
	os.MkdirAll(again, 0o755)
	e.ok("POST", "/api/library/import", []map[string]any{{"path": again, "tvdbId": 77}}, &task)
	if done := waitTask(t, e, task.ID); !strings.Contains(done.Error, "1 failed") {
		t.Errorf("duplicate: %+v", done)
	}
}

// A source change renames the series' folder and files, so they carry the
// new provider's id and numbering.
func TestSourceChangeRenames(t *testing.T) {
	e := newEnv(t)
	e.cfg.Naming.Series = "{Series Title} ({Year}) [{Series ProviderId}]"
	old := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]")
	os.MkdirAll(filepath.Join(old, "Season 01"), 0o755)
	os.WriteFile(filepath.Join(old, "Season 01", "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), make([]byte, 10), 0o644)
	var res struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "series", "provider": "tvdb", "tvdbId": 77, "path": old, "monitored": true}, &res)

	e.ok("POST", fmt.Sprintf("/api/items/%d/source", res.ID), map[string]any{"provider": "tmdb"}, nil)
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", res.ID), nil, &d)
	want := filepath.Join(e.dir, "tv", "The Show (2024) [tmdbid-1077]")
	if d.Path != want || len(d.Files) != 1 {
		t.Fatalf("after source change %+v", d)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the old folder is still there")
	}
	rel := d.Files[0].Path
	if strings.Contains(rel, "WEB-DL.DDP5.1") {
		t.Errorf("file not renamed: %s", rel)
	}
	if _, err := os.Stat(filepath.Join(want, rel)); err != nil {
		t.Errorf("renamed file: %v", err)
	}
}

func waitTask(t *testing.T, e *env, id int64) Task {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var a struct{ Tasks []Task }
		e.ok("GET", "/api/activity", nil, &a)
		for _, tk := range a.Tasks {
			if tk.ID == id && tk.Finished != nil {
				return tk
			}
		}
	}
	t.Fatalf("task %d did not finish", id)
	return Task{}
}

func TestQueueSummary(t *testing.T) {
	ds := []db.Download{
		{State: "queued"}, {State: "queued", Error: "paused"},
		{State: "downloading"}, {State: "downloading", Error: "post-processing: unpacking"}, {State: "downloading", Error: "stalled"},
		{State: "completed", Error: "waiting: still unpacking"}, {State: "completed", Error: "needs manual import: no episodes matched"},
		{State: "importing"},
	}
	if got := summarize(ds); got != (queueSummary{Count: 8, Attention: 1, Warnings: 2}) {
		t.Errorf("%+v", got)
	}
}

func TestDeleteFiles(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	sdir := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]", "Season 01")
	os.MkdirAll(sdir, 0o755)
	for n := 1; n <= 3; n++ {
		os.WriteFile(filepath.Join(sdir, fmt.Sprintf("The.Show.S01E0%d.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv", n)), make([]byte, 10), 0o644)
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, nil)
	episodes := func() []episode {
		var d itemDetail
		e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
		return d.Seasons[0].Episodes
	}
	eps := episodes()
	if eps[0].FileID == 0 || eps[2].FileID == 0 {
		t.Fatalf("scan %+v", eps)
	}

	var res struct{ Deleted int }
	e.ok("POST", fmt.Sprintf("/api/items/%d/files/delete", id), map[string]any{"fileIds": []int64{eps[0].FileID, eps[1].FileID}, "unmonitor": true}, &res)
	after := episodes()
	if res.Deleted != 2 || after[0].FileID != 0 || after[0].Monitored || after[1].Monitored || after[2].FileID == 0 || !after[2].Monitored {
		t.Errorf("deleted %d: %+v", res.Deleted, after)
	}
	if _, err := os.Stat(filepath.Join(sdir, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv")); !os.IsNotExist(err) {
		t.Errorf("file still on disk: %v", err)
	}

	// Kept monitored when asked; another item's file is refused.
	e.ok("POST", fmt.Sprintf("/api/items/%d/files/delete", id), map[string]any{"fileIds": []int64{eps[2].FileID}}, &res)
	if after := episodes(); after[2].FileID != 0 || !after[2].Monitored {
		t.Errorf("kept monitored: %+v", after[2])
	}
	if code := e.do("admin", "POST", "/api/items/999/files/delete", map[string]any{"fileIds": []int64{eps[2].FileID}}, nil); code < 400 {
		t.Errorf("other item: %d", code)
	}
	if hs := e.history("file.removed"); len(hs) != 3 {
		t.Errorf("history %+v", hs)
	}
}

// A rescan reads the new files' tracks (languages, media info); subtitle files next to a
// file are listed with it.
func TestFileLanguages(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	sdir := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]", "Season 01")
	os.MkdirAll(sdir, 0o755)
	mkv, _ := os.ReadFile("../tracks/testdata/tracks.mkv")
	name := "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb"
	os.WriteFile(filepath.Join(sdir, name+".mkv"), mkv, 0o644)
	os.WriteFile(filepath.Join(sdir, name+".sv.srt"), nil, 0o644)
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, nil)
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if len(d.Files) != 1 || d.Files[0].Tracks == nil {
		t.Fatalf("files %+v", d.Files)
	}
	f := d.Files[0]
	if !slices.Equal(f.Tracks.Audio, []string{"ja", "en"}) || !slices.Equal(f.Tracks.Subs, []string{"en", "no", "?"}) || !slices.Equal(f.SubFiles, []string{"sv"}) {
		t.Errorf("tracks %+v, sub files %v", f.Tracks, f.SubFiles)
	}
	// the item page reads the stored list, not the folder: it changes on rescan
	os.Remove(filepath.Join(sdir, name+".sv.srt"))
	var stored itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &stored)
	if !slices.Equal(stored.Files[0].SubFiles, []string{"sv"}) {
		t.Errorf("sub files read from disk on page load: %v", stored.Files[0].SubFiles)
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, nil)
	var after itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &after)
	if len(after.Files[0].SubFiles) != 0 {
		t.Errorf("sub files after rescan: %v", after.Files[0].SubFiles)
	}
	if f.Media == nil || *f.Media != (media{Video: "h264", BitDepth: "8", Audio: "Opus", Channels: "1.0"}) {
		t.Errorf("media %+v", f.Media)
	}
}

// Renaming from the library: one task applies every selected item's plan.
func TestBulkRename(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	sdir := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]", "Season 01")
	os.MkdirAll(sdir, 0o755)
	for n := 1; n <= 2; n++ {
		os.WriteFile(filepath.Join(sdir, fmt.Sprintf("The.Show.S01E0%d.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv", n)), make([]byte, 10), 0o644)
	}
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, nil)
	var started TaskStarted
	e.ok("POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "rename": true}, &started)
	if task := e.waitTask(started.Task.ID); task.Error != "" || task.Result != "renamed 2 files" {
		t.Errorf("task %+v", task)
	}
	for _, name := range []string{"The Show - S01E01 - One [WEBDL-1080p].mkv", "The Show - S01E02 - Two [WEBDL-1080p].mkv"} {
		if _, err := os.Stat(filepath.Join(sdir, name)); err != nil {
			t.Error(err)
		}
	}
	if code := e.do("admin", "POST", "/api/items/bulk", map[string]any{"ids": []int64{id}, "rename": true, "delete": true}, nil); code != 400 {
		t.Errorf("rename with delete: %d", code)
	}
}

// The series switch is a master switch (Sonarr): turning it off and on again
// leaves which seasons and episodes are monitored as it was.
func TestSeriesMonitorIsMaster(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	ep := d.Seasons[0].Episodes[0].ID
	e.ok("PUT", fmt.Sprintf("/api/episodes/%d", ep), map[string]any{"monitored": false}, nil)
	monitored := func() map[int64]bool {
		e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
		m := map[int64]bool{}
		for _, s := range d.Seasons {
			for _, x := range s.Episodes {
				m[x.ID] = x.Monitored
			}
		}
		return m
	}
	before := monitored()
	e.ok("PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"monitored": false}, nil)
	if off := monitored(); d.Monitored || !maps.Equal(off, before) {
		t.Errorf("series off: monitored %v, episodes %v, want %v", d.Monitored, off, before)
	}
	e.ok("PATCH", fmt.Sprintf("/api/items/%d", id), map[string]any{"monitored": true}, nil)
	if on := monitored(); !d.Monitored || !maps.Equal(on, before) || on[ep] {
		t.Errorf("series on: monitored %v, episodes %v, want %v", d.Monitored, on, before)
	}
}

// Files with problems are listed for viewers and shown on their item.
func TestFileProblemsList(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	sdir := filepath.Join(e.dir, "tv", "The Show (2024) [tvdbid-77]", "Season 01")
	os.MkdirAll(sdir, 0o755)
	mkv, _ := os.ReadFile("../tracks/testdata/tracks.mkv")
	os.WriteFile(filepath.Join(sdir, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), mkv[:len(mkv)-100], 0o644)
	os.WriteFile(filepath.Join(sdir, "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), mkv, 0o644)
	e.ok("POST", fmt.Sprintf("/api/items/%d/rescan", id), nil, nil)

	var ps []fileProblem
	if code := e.do("viewer", "GET", "/api/files/problems", nil, &ps); code != 200 {
		t.Fatalf("viewer: %d", code)
	}
	if len(ps) != 1 || ps[0].ItemID != id || !strings.HasPrefix(ps[0].Problem, "file is cut off") || !strings.HasSuffix(ps[0].Path, "S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv") {
		t.Fatalf("problems %+v", ps)
	}
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	for _, f := range d.Files {
		if cut := f.ID == ps[0].ID; cut != (f.Problem != "") {
			t.Errorf("file %s: problem %q", f.Path, f.Problem)
		}
	}
}

// Tasks stop when ratatosk shuts down, and say so.
func TestTasksStopOnShutdown(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.srv.Ctx = ctx
	task := e.srv.start(auth.User{Sub: "ada", Name: "Ada"}, "Search", nil, func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	cancel()
	got := e.waitTask(task.ID)
	if got.Finished == nil || got.Error != "stopped: ratatosk shut down" {
		t.Errorf("task %+v", got)
	}
}

// A config file that is not in effect is shown to admins only.
func TestActivityConfigProblem(t *testing.T) {
	e := newEnv(t)
	e.srv.ConfigProblem = func() string { return "The config file has errors" }
	var a struct{ Config *string }
	e.ok("GET", "/api/activity", nil, &a)
	if a.Config == nil || *a.Config != "The config file has errors" {
		t.Errorf("admin: %v", a.Config)
	}
	a.Config = nil
	if code := e.do("viewer", "GET", "/api/activity", nil, &a); code != 200 || a.Config != nil {
		t.Errorf("viewer: %d %v", code, a.Config)
	}
}

// A library without a root is off: adding to it is refused.
func TestLibraryOff(t *testing.T) {
	e := newEnv(t)
	var res struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 77, "monitored": true}, &res)
	for e.srv.unknownCount.busy.Load() { // the background count reads the roots
		time.Sleep(time.Millisecond)
	}
	e.cfg.Paths.Roots.Series = ""
	if code := e.do("admin", "POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 78}, nil); code != 400 {
		t.Errorf("add to a library that is off: %d", code)
	}
}

// Series whose episode order needs a look are listed for viewers, shown on
// their item and counted for admins' Status dot.
func TestOrderChecksList(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	body := `{"group":"TVDB Order","missing":[{"season":1,"number":4,"airDate":"2026-07-08"}],"suggest":{"group":"g2","name":"Seasons"}}`
	if err := e.srv.Store.Q.SetOrderCheck(context.Background(), db.SetOrderCheckParams{OrderCheck: body, ID: id}); err != nil {
		t.Fatal(err)
	}
	var cs []orderCheck
	if code := e.do("viewer", "GET", "/api/series/order-checks", nil, &cs); code != 200 {
		t.Fatalf("viewer: %d", code)
	}
	if len(cs) != 1 || cs[0].ItemID != id || cs[0].Group != "TVDB Order" || len(cs[0].Missing) != 1 || cs[0].Suggest.Name != "Seasons" {
		t.Fatalf("checks %+v", cs)
	}
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.OrderCheck == nil || d.OrderCheck.Suggest.Group != "g2" {
		t.Errorf("item %+v", d.OrderCheck)
	}
	var a map[string]any
	e.ok("GET", "/api/activity", nil, &a)
	if a["groupsBehind"] != float64(1) {
		t.Errorf("activity %v", a["groupsBehind"])
	}

	// An admin dismisses the suggestion: the item says so, the Status list leaves it
	// out (the group behind stays), and undoing shows it again.
	if code := e.do("viewer", "PUT", fmt.Sprintf("/api/items/%d/order-suggestion", id), map[string]any{"dismissed": true}, nil); code != 403 {
		t.Errorf("viewer dismisses: %d", code)
	}
	e.ok("PUT", fmt.Sprintf("/api/items/%d/order-suggestion", id), map[string]any{"dismissed": true}, nil)
	d = itemDetail{}
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if !d.OrderCheck.Suggest.Dismissed {
		t.Errorf("dismissed %+v", d.OrderCheck.Suggest)
	}
	cs = nil
	e.ok("GET", "/api/series/order-checks", nil, &cs)
	if len(cs) != 1 || cs[0].Suggest != nil || len(cs[0].Missing) != 1 {
		t.Errorf("checks after dismiss %+v", cs)
	}
	e.ok("PUT", fmt.Sprintf("/api/items/%d/order-suggestion", id), map[string]any{"dismissed": false}, nil)
	d = itemDetail{}
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.OrderCheck.Suggest.Dismissed {
		t.Errorf("shown again %+v", d.OrderCheck.Suggest)
	}
}

// A search result from one provider can be added on the other: its id is looked up.
func TestAddOnOtherProvider(t *testing.T) {
	for _, c := range []struct {
		body           map[string]any
		provider       string
		tvdbID, tmdbID int64
	}{
		{map[string]any{"kind": "series", "provider": "tmdb", "tvdbId": 77}, "tmdb", 77, 1077},
		{map[string]any{"kind": "series", "provider": "tvdb", "tmdbId": 1077}, "tvdb", 77, 0}, // the fake TVDB has no TMDB id
		{map[string]any{"kind": "series", "tmdbId": 1077}, "tvdb", 77, 0},                     // TheTVDB by default while on
	} {
		e := newEnv(t)
		var res struct{ ID int64 }
		e.ok("POST", "/api/items", c.body, &res)
		it, err := e.st.Q.GetItem(e.ctx, res.ID)
		if err != nil {
			t.Fatal(err)
		}
		if it.Provider != c.provider || it.TvdbID.Int64 != c.tvdbID || it.TmdbID.Int64 != c.tmdbID {
			t.Errorf("%v: %s tvdb %d tmdb %d", c.body, it.Provider, it.TvdbID.Int64, it.TmdbID.Int64)
		}
	}
	e := newEnv(t)
	var found []struct{ Provider string }
	if e.ok("GET", "/api/lookup?kind=series&term=show", nil, &found); len(found) != 1 || found[0].Provider != "tvdb" {
		t.Errorf("lookup default: %+v", found)
	}
	if code := e.do("admin", "POST", "/api/items", map[string]any{"kind": "series", "provider": "tmdb", "tvdbId": 78}, nil); code != 400 {
		t.Errorf("unknown on TMDB: %d", code)
	}
	e.srv.Lib.TVDBOn = func() bool { return false } // TMDB, from a TVDB id
	var res struct{ ID int64 }
	e.ok("POST", "/api/items", map[string]any{"kind": "series", "tvdbId": 77}, &res)
	if it, _ := e.st.Q.GetItem(e.ctx, res.ID); it.Provider != "tmdb" || it.TmdbID.Int64 != 1077 {
		t.Errorf("TVDB off: %s tmdb %d", it.Provider, it.TmdbID.Int64)
	}
}

// The Status page's Indexers table: state, usage, where the key comes from,
// and Retry now.
func TestIndexersStatus(t *testing.T) {
	e := newEnv(t)
	e.cfg.Secrets.Env = map[string]bool{config.IndexerEnv("main"): true}
	var rows []struct {
		Name, Title, State string
		Queries            int
		Secret             *struct{ Name, Source string }
	}
	e.ok("GET", "/api/indexers", nil, &rows)
	if len(rows) != 1 || rows[0].State != "ok" || rows[0].Secret == nil || rows[0].Secret.Source != "env" ||
		rows[0].Secret.Name != "RATATOSK_INDEXER_MAIN_API_KEY" {
		t.Fatalf("rows %+v", rows)
	}
	e.ok("POST", "/api/indexers/main/retry", nil, &rows)
	if rows[0].State != "ok" {
		t.Errorf("after retry %+v", rows)
	}
	if code := e.do("admin", "POST", "/api/indexers/nope/retry", nil, nil); code != 404 {
		t.Errorf("unknown indexer: %d", code)
	}
	e.cfg.Secrets.Indexers = nil
	e.ok("GET", "/api/indexers", nil, &rows)
	if rows[0].State != "not set up" {
		t.Errorf("without a key %+v", rows)
	}
}

// An unknown API route is a JSON 404, not the UI's index.html.
func TestUnknownRoute(t *testing.T) {
	e := newEnv(t)
	if code := e.do("admin", "GET", "/api/nope", nil, nil); code != http.StatusNotFound {
		t.Errorf("status %d", code)
	}
}

// A title that names no folder must not make the root an item's folder.
func TestNewFolder(t *testing.T) {
	if _, err := newFolder("/media/tv", ""); err == nil {
		t.Error("empty name accepted")
	}
	if p, err := newFolder("/media/tv", "Show (2020)"); err != nil || p != "/media/tv/Show (2020)" {
		t.Errorf("%q %v", p, err)
	}
}

// An onDemand indexer is left out of an interactive search until the admin
// asks it (POST …/ask); its releases then join the results.
func TestInteractiveAskOnDemand(t *testing.T) {
	e := newEnv(t)
	e.cfg.Indexers.List[0].Mode = config.IndexerOnDemand
	id := e.addSeries()
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	var sv sessionView
	e.ok("POST", "/api/search/interactive", map[string]any{"itemId": id, "episodeId": d.Seasons[0].Episodes[0].ID}, &sv)
	path := fmt.Sprintf("/api/search/interactive/%d", sv.ID)
	wait := func() {
		for start := time.Now(); sv.Running && time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
			e.ok("GET", path, nil, &sv)
		}
		e.ok("GET", path, nil, &sv)
	}
	wait()
	if sv.Running || sv.Count != 0 || len(sv.OnDemand) != 1 || sv.OnDemand[0].Asked || sv.OnDemand[0].Min < 1 {
		t.Fatalf("before asking: %+v", sv)
	}
	name := sv.OnDemand[0].Name
	if code := e.do("admin", "POST", path+"/ask", map[string]any{"indexer": "nope"}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown indexer: %d", code)
	}
	if code := e.do("admin", "POST", "/api/search/interactive/999/ask", map[string]any{"indexer": name}, nil); code != http.StatusNotFound {
		t.Errorf("unknown search: %d", code)
	}
	e.ok("POST", path+"/ask", map[string]any{"indexer": name}, &sv)
	wait()
	if sv.Running || sv.Count != 4 || !sv.OnDemand[0].Asked {
		t.Fatalf("after asking: %+v", sv)
	}
}

// An item whose folder leaves the roots stays, flagged and left alone, until
// Library import gives it its folder again, with its file records.
func TestOutsideRoots(t *testing.T) {
	e := newEnv(t)
	film := filepath.Join(e.dir, "movies", "The Film (2024) {tmdb-603}")
	os.MkdirAll(film, 0o755)
	os.WriteFile(filepath.Join(film, "The.Film.2024.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"), make([]byte, 10), 0o644)
	var task Task
	e.ok("POST", "/api/library/import", []map[string]any{{"path": film, "tmdbId": 603}}, &task)
	waitTask(t, e, task.ID)
	var items []item
	e.ok("GET", "/api/items", nil, &items)
	if len(items) != 1 || items[0].Outside {
		t.Fatalf("items %+v", items)
	}
	id := items[0].ID

	films := filepath.Join(e.dir, "films")
	os.MkdirAll(films, 0o755)
	e.cfg.Paths.Roots.Movie = films
	e.ok("GET", "/api/items", nil, &items)
	if len(items) != 1 || !items[0].Outside {
		t.Fatalf("items after the root moved %+v", items)
	}
	var act map[string]any
	e.ok("GET", "/api/activity", nil, &act)
	if act["outside"] != float64(1) {
		t.Errorf("activity outside %v", act["outside"])
	}
	if code := e.do("admin", "POST", "/api/search", map[string]any{"itemId": id}, nil); code != 409 {
		t.Errorf("search outside the roots: %d", code)
	}
	var found []lookupResult
	e.ok("GET", "/api/lookup?kind=movie&term=tmdb:603", nil, &found)
	if len(found) != 1 || found[0].LibraryID != id || !found[0].Outside {
		t.Errorf("lookup %+v", found)
	}

	moved := filepath.Join(films, "The Film (2024) [tmdbid-603]")
	if err := os.Rename(film, moved); err != nil {
		t.Fatal(err)
	}
	e.ok("POST", "/api/library/import", []map[string]any{{"path": moved, "tmdbId": 603}}, &task)
	if done := waitTask(t, e, task.ID); done.Error != "" {
		t.Fatalf("import: %s", done.Error)
	}
	var d itemDetail
	e.ok("GET", fmt.Sprintf("/api/items/%d", id), nil, &d)
	if d.Path != moved || d.Outside || len(d.Files) != 1 {
		t.Errorf("after import: path %s, outside %v, files %d", d.Path, d.Outside, len(d.Files))
	}
	e.ok("GET", "/api/items", nil, &items)
	if len(items) != 1 {
		t.Errorf("import added another item: %+v", items)
	}
}
