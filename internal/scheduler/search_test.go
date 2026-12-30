package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"ratatosk/internal/scene"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
)

func ptr(n int) *int { return &n }

func describe(ss []search) string {
	var out []string
	for _, s := range ss {
		q := s.q
		d := fmt.Sprintf("%s s%d", q.Type, q.Season)
		switch q.Type {
		case "episode":
			d += fmt.Sprintf("e%d", q.Episode)
		case "anime":
			d = fmt.Sprintf("anime #%d", q.Absolute)
		case "daily":
			d = "daily " + q.AirDate.Format("2006-01-02")
		case "dailySeason":
			d = fmt.Sprintf("dailySeason %d", q.Year)
		case "special":
			d = "special " + strings.Join(q.Queries, "|")
		}
		if q.TitleOnly {
			d += " titleOnly"
		}
		d += " [" + strings.Join(q.Titles, "|") + fmt.Sprintf("] eps=%d", len(s.c.Episodes))
		out = append(out, d)
	}
	return strings.Join(out, "; ")
}

func TestPlanner(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	ep := func(id int64, season, n int) *decide.Episode {
		return &decide.Episode{ID: id, Season: season, Number: n, Absolute: n, Monitored: true, AirDateUTC: now.AddDate(0, 0, -30),
			AirDate: now.AddDate(0, 0, -int(id)).Format("2006-01-02"), Title: fmt.Sprintf("Title %d", id)}
	}
	std := &decide.Series{ID: 1, TvdbID: 100, Title: "The Show", CleanTitle: "show", Type: "standard",
		Episodes: []*decide.Episode{ep(1, 0, 1), ep(2, 1, 1), ep(3, 1, 2), ep(4, 2, 1)}, UnmonitoredSeasons: map[int]bool{0: true}}
	std.Episodes[3].SceneSeason, std.Episodes[3].SceneEpisode = ptr(3), ptr(5) // XEM: 2x01 is scene 3x05
	anime := &decide.Series{ID: 2, TvdbID: 200, Title: "Kaiju", CleanTitle: "kaiju", Type: "anime",
		Episodes: []*decide.Episode{ep(10, 1, 1), ep(11, 1, 2)}}
	anime.Episodes[1].AirDateUTC = now.AddDate(0, 0, 3) // not aired: the season is not complete
	daily := &decide.Series{ID: 3, TvdbID: 300, Title: "Late Show", CleanTitle: "lateshow", Type: "daily",
		Episodes: []*decide.Episode{ep(20, 2026, 1), ep(21, 2026, 2)}}
	movie := &decide.Movie{ID: 4, TmdbID: 603, ImdbID: "tt0133093", Title: "The Matrix", Year: 1999}
	scenes := scene.New([]*metadata.SceneMapping{
		{MappingID: "a", Title: "Show Alias", SearchTerm: "Show Alias", TvdbID: 100, Season: ptr(-1), SceneOrigin: "tvdb"},
		{MappingID: "b", Title: "Kaiju Season 2", SearchTerm: "Kaiju Season 2", TvdbID: 200, Season: ptr(2), SceneSeason: ptr(1)},
	})
	lib := &decide.Library{Series: []*decide.Series{std, anime, daily}, Movies: []*decide.Movie{movie}, Scenes: scenes}
	p := planner{lib: lib, now: now, user: true}
	for _, c := range []struct {
		name string
		t    Target
		want string
	}{
		{"episode", Target{ItemID: 1, EpisodeID: 2}, "episode s1e1 [Show Alias|The Show] eps=1"},
		{"scene numbered episode", Target{ItemID: 1, EpisodeID: 4}, "episode s2e1 [Show Alias] eps=1; episode s3e5 [The Show] eps=1"},
		{"special", Target{ItemID: 1, EpisodeID: 1}, "special Show Title+1 [The Show] eps=1; episode s0e1 [Show Alias|The Show] eps=1"},
		{"picked episodes", Target{ItemID: 1, EpisodeIDs: []int64{2, 3}},
			"episode s1e1 [Show Alias|The Show] eps=1; episode s1e2 [Show Alias|The Show] eps=1"},
		{"season", Target{ItemID: 1, Season: ptr(1)}, "season s1 [Show Alias|The Show] eps=2"},
		{"series skips unmonitored season 0", Target{ItemID: 1},
			"season s1 [Show Alias|The Show] eps=2; episode s2e1 [Show Alias] eps=1; episode s3e5 [The Show] eps=1"},
		{"season packs", Target{ItemID: 1, Season: ptr(1), Packs: true}, "season s1 [Show Alias|The Show] eps=2"},
		{"season packs for a one-episode season", Target{ItemID: 1, Season: ptr(2), Packs: true},
			"season s2 [Show Alias] eps=1; season s3 [The Show] eps=1"},
		{"anime season packs", Target{ItemID: 2, Season: ptr(1), Packs: true}, "animeSeason s1 [Kaiju] eps=1"},
		{"anime episode", Target{ItemID: 2, EpisodeID: 10}, "anime #1 [Kaiju Season 2|Kaiju] eps=1"},
		{"anime season", Target{ItemID: 2, Season: ptr(1)}, "animeSeason s1 [Kaiju] eps=1; anime #1 [Kaiju Season 2|Kaiju] eps=1"},
		{"daily", Target{ItemID: 3, EpisodeID: 20}, "daily " + now.AddDate(0, 0, -20).Format("2006-01-02") + " [Late Show] eps=1"},
		{"daily season", Target{ItemID: 3, Season: ptr(2026)}, "dailySeason 2026 [Late Show] eps=2"},
		{"movie", Target{ItemID: 4}, "movie s0 [The Matrix] eps=0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ss, err := p.target(c.t)
			if err != nil {
				t.Fatal(err)
			}
			if got := describe(ss); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
	if _, err := p.target(Target{ItemID: 1, EpisodeIDs: []int64{2, 99}}); err == nil {
		t.Error("unknown picked episode")
	}
	if _, err := p.target(Target{ItemID: 99}); err == nil {
		t.Error("unknown item")
	}
	for _, bad := range []Target{{ItemID: 1, Packs: true}, {ItemID: 1, EpisodeID: 2, Season: ptr(1), Packs: true}, {ItemID: 1, Season: ptr(0), Packs: true}} {
		if _, err := p.target(bad); err == nil {
			t.Errorf("season packs for %+v", bad)
		}
	}
	if ss, _ := p.target(Target{ItemID: 1, Season: ptr(1), Packs: true}); !ss[0].c.PacksOnly {
		t.Error("pack search criteria accept episodes")
	}
}

// Sonarr's MissingEpisodeSearch for one series (its search on add): monitored,
// aired episodes without a file and not queued, per season, a season search
// for more than one episode (SearchForBulkEpisodes).
func TestPlannerMissing(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	ep := func(id int64, season, n int) *decide.Episode {
		return &decide.Episode{ID: id, Season: season, Number: n, Monitored: true, AirDateUTC: now.AddDate(0, 0, -30), Title: "x"}
	}
	s := &decide.Series{ID: 1, TvdbID: 100, Title: "The Show", CleanTitle: "show", Type: "standard", Episodes: []*decide.Episode{
		ep(1, 1, 1), ep(2, 1, 2), ep(3, 1, 3), // season 1: two missing, one with a file
		ep(4, 2, 1), ep(5, 2, 2), // season 2: one missing, one queued
		ep(6, 3, 1), ep(7, 3, 2), // season 3: unmonitored, not aired
	}}
	s.Episodes[2].File = &decide.File{}
	s.Episodes[5].Monitored = false
	s.Episodes[6].AirDateUTC = now.AddDate(0, 0, 7)
	lib := &decide.Library{Series: []*decide.Series{s}, Scenes: scene.New(nil),
		Grabs: []decide.Grab{{ItemID: 1, EpisodeIDs: []int64{5}, State: "queued"}, {ItemID: 1, EpisodeIDs: []int64{4}, State: "failed"}}}
	p := planner{lib: lib, now: now, user: true}
	ss, err := p.target(Target{ItemID: 1, Missing: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := describe(ss), "season s1 [The Show] eps=2; episode s2e1 [The Show] eps=1"; got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	s.Episodes[0].File, s.Episodes[1].File, s.Episodes[3].File = &decide.File{}, &decide.File{}, &decide.File{}
	if ss, err := p.target(Target{ItemID: 1, Missing: true}); err != nil || len(ss) != 0 {
		t.Errorf("nothing missing: %s %v", describe(ss), err)
	}
}

// fakeIndexers are the configured indexers: the nth at /n/api on the fake server.
var fakeIndexers = []string{"main"}

func testIndexers(srv *httptest.Server) *indexer.Client {
	return &indexer.Client{HTTP: srv.Client(), Key: func(string) string { return "k" },
		List: func() []indexer.Indexer {
			var out []indexer.Indexer
			for i, n := range fakeIndexers {
				out = append(out, indexer.Indexer{Name: n, Title: n, Priority: 25, URL: fmt.Sprintf("%s/%d/api", srv.URL, i+1),
					Limits: indexer.Limits{Window: 24 * time.Hour}})
			}
			return out
		}}
}

// fakeIndexer answers every tv search with the given titles.
func fakeIndexer(t *testing.T, titles ...string) (*httptest.Server, *[]string) {
	var queries []string
	var mu sync.Mutex
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/1/download":
			io.WriteString(w, `<nzb><file subject="x"/></nzb>`)
		case q.Get("t") == "caps":
			fmt.Fprint(w, `<caps><searching><search available="yes"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/></searching><categories><category id="5000"/></categories></caps>`)
		default:
			mu.Lock()
			queries = append(queries, r.URL.Path[:2]+" "+q.Get("t")+" "+q.Get("tvdbid")+" s"+q.Get("season")+"e"+q.Get("ep"))
			mu.Unlock()
			pub := time.Now().Add(-time.Hour).UTC().Format(time.RFC1123Z)
			var items string
			for _, title := range titles {
				items += fmt.Sprintf(`<item><title>%s</title><guid>%s</guid><pubDate>%s</pubDate>
<enclosure url="%s/1/download?t=%s" length="%d" type="application/x-nzb"/></item>`, title, title, pub, srv.URL, title, 2<<30)
			}
			fmt.Fprint(w, `<rss><channel>`+items+`</channel></rss>`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &queries
}

func searchSetup(t *testing.T, titles ...string) (*Searcher, *store.Store, *[]string, *[]string) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	lib := &library.Service{Store: st, TVDB: fakeMeta{}, Movies: fakeMeta{}}
	if _, err := lib.AddSeries(ctx, library.System, library.SeriesRef{Provider: library.TVDB, ID: 77}, library.SeriesOptions{Type: "standard", Profile: "hd",
		Path: filepath.Join(dir, "tv", "The Show"), Monitored: true}); err != nil {
		t.Fatal(err)
	}
	trash, err := cf.Load("../../testdata/trash", "series")
	if err != nil {
		t.Fatal(err)
	}
	hd, err := cf.Resolve("hd", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		Qualities: []string{"HDTV-720p", "WEBDL-1080p"}, Cutoff: "WEBDL-1080p"}, trash)
	if err != nil {
		t.Fatal(err)
	}
	rules := &cf.RuleSet{Profiles: map[string]*cf.Profile{"hd": hd}}
	srv, queries := fakeIndexer(t, titles...)
	var grabbed []string
	s := &Searcher{Store: st, Indexer: testIndexers(srv),
		Scenes: func(context.Context) *scene.Scenes { return scene.New(nil) },
		Rules:  func() *cf.RuleSet { return rules },
		Grab: func(ctx context.Context, d *decide.Decision, a library.Actor) error {
			grabbed = append(grabbed, a.ID+" "+d.Release.Title)
			_, err := recordDownload(ctx, st, time.Now(), "sab", d.Release.GUID, "queued", d, a.ID)
			return err
		}}
	return s, st, queries, &grabbed
}

func TestInteractiveAndOverride(t *testing.T) {
	ctx := context.Background()
	s, _, queries, grabbed := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb",
		"The.Show.S01E01.2160p.WEB-DL.DDP5.1.H.265-NTb", "Other.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	st := interactive(t, s, false)
	if st.Error != "" || st.Failed {
		t.Fatal(st.Error)
	}
	ds := st.Results
	if len(*queries) != 1 || (*queries)[0] != "/1 tvsearch 77 s1e1" {
		t.Errorf("queries %v", *queries)
	}
	var got []string
	for _, d := range ds {
		got = append(got, fmt.Sprintf("%s:%v", d.Release.Title, d.Accepted()))
	}
	want := "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb:true The.Show.S01E01.2160p.WEB-DL.DDP5.1.H.265-NTb:false Other.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb:false"
	if strings.Join(got, " ") != want {
		t.Errorf("results\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	admin := library.Actor{ID: "admin", Name: "Ada"}
	if _, err := s.GrabResult(ctx, ReleaseKey(ds[2]), admin); err == nil {
		t.Error("an unknown series cannot be grabbed")
	}
	if _, err := s.GrabResult(ctx, ReleaseKey(ds[1]), admin); err != nil {
		t.Errorf("override grab of a rejected release: %v", err)
	}
	if _, err := s.GrabResult(ctx, "1/nope", admin); err == nil {
		t.Error("unknown key")
	}
	if strings.Join(*grabbed, ",") != "admin The.Show.S01E01.2160p.WEB-DL.DDP5.1.H.265-NTb" {
		t.Errorf("grabbed %v", *grabbed)
	}
}

func TestAutomaticAndWanted(t *testing.T) {
	ctx := context.Background()
	s, st, queries, grabbed := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", "The.Show.S01E02.720p.HDTV.x264-LOL")
	picked, err := s.Automatic(ctx, Target{ItemID: 1, EpisodeID: 1}, library.Actor{ID: "admin"})
	if err != nil || len(picked) != 1 {
		t.Fatalf("automatic: %v %v", picked, err)
	}
	// Wanted: 1x01 is queued now, 1x02 is missing; one season search for the rest.
	*queries, *grabbed = nil, nil
	if err := s.Wanted(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*queries, ",") != "/1 tvsearch 77 s1e2" || strings.Join(*grabbed, ",") != "system The.Show.S01E02.720p.HDTV.x264-LOL" {
		t.Errorf("wanted: queries %v grabbed %v", *queries, *grabbed)
	}
	eps, _ := st.Q.ListEpisodes(ctx, 1)
	for _, e := range eps {
		if !e.LastSearchAt.Valid {
			t.Errorf("episode %dx%d: no last search", e.Season, e.Number)
		}
	}
}

// Nothing is searched for an item outside the library roots: not by an
// admin, not by the wanted job.
func TestNoSearchOutsideRoots(t *testing.T) {
	ctx := context.Background()
	s, _, queries, grabbed := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	s.Outside = func(string) bool { return true }
	if _, err := s.Automatic(ctx, Target{ItemID: 1, EpisodeID: 1}, library.Actor{ID: "admin"}); err == nil || !strings.Contains(err.Error(), "outside the library roots") {
		t.Errorf("automatic: %v", err)
	}
	if err := s.Wanted(ctx); err != nil {
		t.Fatal(err)
	}
	if len(*queries) != 0 || len(*grabbed) != 0 {
		t.Errorf("queries %v grabbed %v", *queries, *grabbed)
	}
}

// A long search decides against the library as it was when it started; a
// grab another search made meanwhile must still count as queued when it grabs
// (else the same NZB is sent twice and the client's rejection makes the next
// releases for those episodes grabbed too).
func TestAutomaticSeesGrabsMadeWhileSearching(t *testing.T) {
	ctx := context.Background()
	s, _, _, grabbed := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	admin := library.Actor{ID: "admin"}
	target := Target{ItemID: 1, EpisodeID: 1}
	stale, err := s.engine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := planner{lib: stale.Lib, now: s.now(), user: true}
	searches, err := p.target(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Automatic(ctx, target, admin); err != nil || len(*grabbed) != 1 {
		t.Fatalf("first search: %v %v", *grabbed, err)
	}
	*grabbed = nil
	if _, _, err := s.searchAndGrab(ctx, stale, searches, admin); err != nil || len(*grabbed) != 0 {
		t.Errorf("second search grabbed %v (%v)", *grabbed, err)
	}
}

// interactive runs an interactive search for 1x01 and waits for it.
func interactive(t *testing.T, s *Searcher, force bool) SessionState {
	t.Helper()
	ss := s.StartInteractive(Target{ItemID: 1, EpisodeID: 1}, "ada", "Search The Show 1x01", force)
	select {
	case <-ss.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("interactive search did not finish")
	}
	return ss.State()
}

func TestReleaseCache(t *testing.T) {
	ctx := context.Background()
	s, _, queries, grabbed := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", "The.Show.S01E01.720p.HDTV.x264-LOL")
	now := time.Now()
	s.Now = func() time.Time { return now }
	t.Cleanup(func() { fakeIndexers = []string{"main"} })
	count := func(step string, want int, st SessionState, cached bool) {
		t.Helper()
		if len(*queries) != want || len(st.Results) == 0 || st.Running || (st.CachedAt != nil) != cached {
			t.Errorf("%s: queries %v, %d results, running %v, cached %v", step, *queries, len(st.Results), st.Running, st.CachedAt)
		}
	}
	first := interactive(t, s, false)
	count("first search", 1, first, false)
	again := interactive(t, s, false)
	count("same search again", 1, again, true)
	if again.ID == first.ID || len(s.Sessions("ada")) != 1 {
		t.Errorf("a finished search is replaced by the new one: %d %d %d", first.ID, again.ID, len(s.Sessions("ada")))
	}

	// Automatic search for the same episode decides the cached releases afresh.
	picked, err := s.Automatic(ctx, Target{ItemID: 1, EpisodeID: 1}, library.Actor{ID: "admin"})
	if err != nil || len(picked) != 1 || len(*queries) != 1 || (*grabbed)[0] != "admin The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb" {
		t.Fatalf("automatic from cache: %v %v %v %v", picked, err, *queries, *grabbed)
	}
	for _, d := range interactive(t, s, false).Results {
		if d.Accepted() {
			t.Errorf("%s: 1x01 is queued now; cached releases are decided again", d.Release.Title)
		}
	}

	count("forced", 2, interactive(t, s, true), false)

	// A new indexer is searched alone; the cached answer of the old one is used.
	fakeIndexers = []string{"main", "backup"}
	st := interactive(t, s, false)
	count("new indexer", 3, st, true)
	if (*queries)[2] != "/2 tvsearch 77 s1e1" || len(st.Results) != 4 {
		t.Errorf("new indexer: queries %v, %d results", *queries, len(st.Results))
	}

	now = now.Add(resultsTTL + time.Minute)
	last := interactive(t, s, false)
	count("expired", 5, last, false)

	if !s.Stop(last.ID, "ada") || s.Session(last.ID, "ada") != nil || len(s.Sessions("ada")) != 0 {
		t.Error("stop forgets the search")
	}
}

// With every indexer left out nothing is searched: the episodes keep their
// place in the wanted order.
func TestSearchNoIndexer(t *testing.T) {
	ctx := context.Background()
	s, st, queries, _ := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	s.Indexer.Key = func(string) string { return "" }
	_, err := s.Automatic(ctx, Target{ItemID: 1, EpisodeID: 1}, library.System)
	if !errors.Is(err, errNoIndexer) || !strings.Contains(err.Error(), "not set up") || len(*queries) != 0 {
		t.Fatalf("%v %v", err, *queries)
	}
	if ep, _ := st.Q.GetEpisode(ctx, 1); ep.LastSearchAt.Valid {
		t.Errorf("marked searched: %+v", ep.LastSearchAt)
	}
	if ss := interactive(t, s, false); !ss.Failed || len(ss.Skipped) != 1 {
		t.Errorf("interactive %+v", ss)
	}
}

// Two searches asking the same query at once share one indexer request.
func TestFetchShared(t *testing.T) {
	var mu sync.Mutex
	searches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			fmt.Fprint(w, `<caps><searching><search available="yes"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/></searching><categories><category id="5000"/></categories></caps>`)
			return
		}
		mu.Lock()
		searches++
		mu.Unlock()
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(w, `<rss><channel></channel></rss>`)
	}))
	defer srv.Close()
	ixc := testIndexers(srv)
	s := &Searcher{Indexer: ixc}
	ix := ixc.Indexers()[0]
	q := indexer.Query{Type: "episode", TvdbID: 1, Season: 1, Episode: 2, Titles: []string{"Show"}}
	if _, _, err := s.fetch(context.Background(), ix, q, true, false); err != nil { // one search alone
		t.Fatal(err)
	}
	one := searches
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, _, err := s.fetch(context.Background(), ix, q, true, false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if searches != 2*one {
		t.Errorf("%d indexer requests for two searches at once, want %d", searches-one, one)
	}
}
