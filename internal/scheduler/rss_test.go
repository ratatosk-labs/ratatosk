package scheduler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"ratatosk/internal/scene"
	"strings"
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

type fakeMeta struct{}

func (fakeMeta) Series(_ context.Context, id int) (*metadata.Series, error) {
	aired := time.Now().AddDate(0, 0, -30).UTC().Format(time.RFC3339)
	return &metadata.Series{TvdbID: id, Title: "The Show", SortTitle: "show", Year: 2024, Runtime: 45, OriginalLanguage: "English",
		Seasons: []int{1}, Episodes: []metadata.Episode{{Season: 1, Number: 1, AirDateUTC: aired}, {Season: 1, Number: 2, AirDateUTC: aired}}}, nil
}
func (fakeMeta) SearchSeries(context.Context, string) ([]metadata.Series, error) { return nil, nil }
func (fakeMeta) Movie(_ context.Context, id int) (*metadata.Movie, error) {
	return nil, metadata.ErrNotFound
}
func (fakeMeta) SearchMovies(context.Context, string) ([]metadata.Movie, error) { return nil, nil }

// rssSetup is a library with The Show (1x01, 1x02, profile hd) and an
// indexer whose RSS feed has releases for it.
func rssSetup(t *testing.T) (*RSS, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	lib := &library.Service{Store: st, TVDB: fakeMeta{}, Movies: fakeMeta{}}
	if _, err := lib.AddSeries(ctx, library.System, library.SeriesRef{Provider: library.TVDB, ID: 77}, library.SeriesOptions{Type: "standard", Profile: "hd", Path: "/tv/The Show", Monitored: true}); err != nil {
		t.Fatal(err)
	}

	pub := time.Now().Add(-time.Hour).UTC().Format(time.RFC1123Z)
	item := func(title string, size int64) string {
		return fmt.Sprintf(`<item><title>%s</title><guid>%s</guid><pubDate>%s</pubDate>
<enclosure url="http://prowlarr/1/download?t=%s" length="%d" type="application/x-nzb"/></item>`, title, title, pub, title, size)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("t") == "caps":
			fmt.Fprint(w, `<caps><searching><search available="yes"/><tv-search available="yes"/><movie-search available="yes"/></searching>
				<categories><category id="5000"/><category id="2000"/></categories></caps>`)
		case r.URL.Query().Get("t") == "search":
			fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>`+
				item("The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2<<30)+
				item("The.Show.S01E01.1080p.HDTV.x264-LOL", 2<<30)+
				item("The.Show.S01E02.720p.WEB-DL.DDP5.1.H.264-NTb", 2<<30)+
				item("Other.Show.S01E01.1080p.WEB-DL-NTb", 2<<30)+`</channel></rss>`)
		default:
			fmt.Fprint(w, `<rss><channel></channel></rss>`)
		}
	}))
	t.Cleanup(srv.Close)

	trash, err := cf.Load("../../testdata/trash", "series")
	if err != nil {
		t.Fatal(err)
	}
	hd, err := cf.Resolve("hd", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		Qualities: []string{"HDTV-1080p", "WEBDL-1080p"}, Cutoff: "WEBDL-1080p"}, trash)
	if err != nil {
		t.Fatal(err)
	}
	rules := &cf.RuleSet{Profiles: map[string]*cf.Profile{"hd": hd}, Sizes: map[string]map[string]cf.Size{"series": trash.Sizes["series"]}}
	return &RSS{Store: st, Indexer: testIndexers(srv),
		Scenes: metadata.NewSceneSource(srv.Client(), nil, "test", srv.URL+"/xem/"),
		Rules:  func() *cf.RuleSet { return rules }, Grab: recordGrab(st)}, st
}

// recordGrab stores grabs as downloads rows without sending them anywhere.
func recordGrab(st *store.Store) func(context.Context, *decide.Decision) error {
	return func(ctx context.Context, d *decide.Decision) error {
		_, err := recordDownload(ctx, st, time.Now(), "test", d.Release.GUID, "queued", d, "")
		return err
	}
}

func TestRSSGrabs(t *testing.T) {
	ctx := context.Background()
	job, st := rssSetup(t)
	if err := job.Run(ctx); err != nil {
		t.Fatal(err)
	}
	grabs, _ := st.Q.ListDownloadsSince(ctx, "")
	if len(grabs) != 1 || !strings.Contains(grabs[0].ReleaseJson, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb") ||
		grabs[0].Client != "test" {
		t.Fatalf("grabs: %+v", grabs)
	}
	// The next sync sees its own grab in history and does not grab again.
	if err := job.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if grabs, _ = st.Q.ListDownloadsSince(ctx, ""); len(grabs) != 1 {
		t.Errorf("grabbed again: %d", len(grabs))
	}
}

// RSS grabs under the grab lock and decides its picks again against grabs
// made meanwhile (a search grabbing the same episode), as searches do.
func TestRSSSeesGrabsMadeMeanwhile(t *testing.T) {
	ctx := context.Background()
	job, st := rssSetup(t)
	rules := job.Rules()
	lib, err := decide.Load(ctx, st.Q, scene.New(nil), time.Now().Add(-14*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng := &decide.Engine{Lib: lib, Profiles: rules.Profiles, Sizes: rules.Sizes}
	rel := indexer.Release{Title: "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", GUID: "a", Indexer: "main",
		Size: 2 << 30, PublishDate: time.Now().Add(-time.Hour)}
	ds := []*decide.Decision{eng.Decide(rel, "series")}
	if !ds[0].Accepted() {
		t.Fatalf("not accepted: %+v", ds[0].Rejections)
	}
	other := rel
	other.Title, other.GUID = "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-FLUX", "b"
	if err := recordGrab(st)(ctx, eng.Decide(other, "series")); err != nil { // the search's grab
		t.Fatal(err)
	}
	picked, err := job.grabBest(ctx, eng, ds)
	if err != nil || len(picked) != 0 {
		t.Errorf("grabbed %d (%v)", len(picked), err)
	}
}

// One indexer down or left out does not fail the sync; none read does.
func TestRSSPartial(t *testing.T) {
	ctx := context.Background()
	job, st := rssSetup(t)
	ixs := job.Indexer.List()
	down := ixs[0]
	down.Name, down.Title, down.URL = "down", "Down", "http://127.0.0.1:1/api"
	nokey := ixs[0]
	nokey.Name, nokey.Title = "nokey", "No key"
	job.Indexer.List = func() []indexer.Indexer { return append([]indexer.Indexer{down, nokey}, ixs...) }
	job.Indexer.Key = func(name string) string {
		if name == "nokey" {
			return ""
		}
		return "k"
	}
	if err := job.Run(ctx); err != nil {
		t.Fatalf("one indexer read: %v", err)
	}
	if grabs, _ := st.Q.ListDownloadsSince(ctx, ""); len(grabs) != 1 {
		t.Errorf("grabs %d", len(grabs))
	}
	job.Indexer.List = func() []indexer.Indexer { return []indexer.Indexer{nokey} }
	if err := job.Run(ctx); err == nil || !strings.Contains(err.Error(), "no indexer could be read") {
		t.Errorf("none read: %v", err)
	}
}
