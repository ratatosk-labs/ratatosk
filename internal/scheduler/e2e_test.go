package scheduler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/importer"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// fakeSAB is a SABnzbd that finishes every job on the next history poll:
// "ok" jobs complete with a video file, others fail.
type fakeSAB struct {
	mu      sync.Mutex
	t       *testing.T
	root    string // complete dir
	jobs    map[string]string
	next    int
	deleted []string
}

func (s *fakeSAB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	switch q.Get("mode") {
	case "addfile":
		_, h, err := r.FormFile("name")
		if err != nil || q.Get("cat") != "tv" {
			s.t.Errorf("addfile %v %v", err, q)
		}
		id := fmt.Sprintf("nzo_%d", s.next)
		s.next++
		s.jobs[id] = strings.TrimSuffix(h.Filename, ".nzb")
		fmt.Fprintf(w, `{"status":true,"nzo_ids":[%q]}`, id)
	case "queue":
		if q.Get("name") == "delete" {
			s.deleted = append(s.deleted, q.Get("value"))
		}
		io.WriteString(w, `{"queue":{"paused":false,"slots":[]}}`)
	case "history":
		if q.Get("name") == "delete" {
			s.deleted = append(s.deleted, q.Get("value"))
			delete(s.jobs, q.Get("value"))
			io.WriteString(w, `{"status":true}`)
			return
		}
		var slots []string
		for id, title := range s.jobs {
			if strings.HasSuffix(title, "-FAKE") { // only an executable inside
				dir := filepath.Join(s.root, title)
				os.MkdirAll(dir, 0o755)
				os.WriteFile(filepath.Join(dir, "setup.exe"), make([]byte, 1000), 0o644)
				slots = append(slots, fmt.Sprintf(`{"nzo_id":%q,"name":%q,"category":"tv","status":"Completed","storage":%q,"bytes":1000}`, id, title, dir))
			} else if strings.Contains(title, "1080p") {
				dir := filepath.Join(s.root, title)
				os.MkdirAll(dir, 0o755)
				os.WriteFile(filepath.Join(dir, strings.ToLower(title)+".mkv"), make([]byte, 1000), 0o644)
				slots = append(slots, fmt.Sprintf(`{"nzo_id":%q,"name":%q,"category":"tv","status":"Completed","storage":%q,"bytes":1000}`,
					id, title, filepath.Join(dir, strings.ToLower(title)+".mkv")))
			} else {
				slots = append(slots, fmt.Sprintf(`{"nzo_id":%q,"name":%q,"category":"tv","status":"Failed","fail_message":"Out of retention","bytes":0}`, id, title))
			}
		}
		fmt.Fprintf(w, `{"history":{"slots":[%s]}}`, strings.Join(slots, ","))
	}
}

func TestGrabToImport(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lib := &library.Service{Store: st, TVDB: fakeMeta{}, Movies: fakeMeta{}}
	if _, err := lib.AddSeries(ctx, library.System, library.SeriesRef{Provider: library.TVDB, ID: 77}, library.SeriesOptions{Type: "standard", Profile: "hd",
		Path: filepath.Join(dir, "tv", "The Show"), Monitored: true}); err != nil {
		t.Fatal(err)
	}

	sab := &fakeSAB{t: t, root: filepath.Join(dir, "downloads", "complete"), jobs: map[string]string{}}
	sabSrv := httptest.NewServer(sab)
	defer sabSrv.Close()
	nzb := `<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file subject="x"/></nzb>`
	pub := time.Now().Add(-time.Hour).UTC().Format(time.RFC1123Z)
	var ixSrv *httptest.Server
	var extra string // more feed items for a later sync
	item := func(title string) string {
		return fmt.Sprintf(`<item><title>%s</title><guid>%s</guid><pubDate>%s</pubDate>
<enclosure url="%s/1/download?apikey=k&amp;t=%s" length="%d" type="application/x-nzb"/></item>`, title, title, pub, ixSrv.URL, title, 2<<30)
	}
	ixSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/1/download" && r.URL.Query().Get("apikey") != "k":
			http.Error(w, "no key", http.StatusUnauthorized)
		case r.URL.Path == "/1/download":
			io.WriteString(w, nzb)
		case r.URL.Query().Get("t") == "caps":
			fmt.Fprint(w, `<caps><searching><search available="yes"/><tv-search available="yes"/></searching><categories><category id="5000"/></categories></caps>`)
		case r.URL.Query().Get("t") == "search":
			fmt.Fprint(w, `<rss><channel>`+item("The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")+
				item("The.Show.S01E02.720p.HDTV.x264-LOL")+extra+`</channel></rss>`)
		default:
			fmt.Fprint(w, `<rss><channel></channel></rss>`)
		}
	}))
	defer ixSrv.Close()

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
	cfg := &config.Config{
		Clients: []config.Client{{Name: "sab", Type: "sabnzbd", URL: sabSrv.URL, Category: config.ByKind{Series: "tv"}}},
		Paths:   config.Paths{Downloads: filepath.Join(dir, "downloads"), Roots: config.ByKind{Series: filepath.Join(dir, "tv")}},
		Naming: config.Naming{Season: "Season {season:00}",
			Episode: "{Series Title} - S{season:00}E{episode:00} - {Episode Title} [{Quality Full}]"},
		Import:  config.Import{Mode: "hardlink"},
		Secrets: config.Secrets{Clients: map[string]config.ClientSecret{"sab": {APIKey: "k"}}},
	}
	getCfg := func() *config.Config { return cfg }
	getRules := func() *cf.RuleSet { return rules }
	ixc := testIndexers(ixSrv)
	rss := &RSS{Store: st, Indexer: ixc,
		Scenes: metadata.NewSceneSource(ixSrv.Client(), nil, "test", ixSrv.URL+"/xem/"),
		Rules:  getRules, Grab: (&Grabber{Store: st, Config: getCfg, Indexer: ixc, HTTP: http.DefaultClient}).Grab}
	if err := rss.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sab.jobs) != 2 {
		t.Fatalf("sent %v", sab.jobs)
	}
	queue := &Queue{Store: st, Config: getCfg, HTTP: http.DefaultClient,
		Importer: &importer.Importer{Store: st, Lib: lib, Config: getCfg, Rules: getRules}}
	if err := queue.Run(ctx); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(dir, "tv", "The Show", "Season 01", "The Show - S01E01 - [WEBDL-1080p].mkv")
	if _, err := os.Stat(dst); err != nil {
		t.Errorf("not imported: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sab.root, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")); !os.IsNotExist(err) {
		t.Errorf("download folder not cleaned up: %v", err)
	}
	dls, _ := st.Q.ListDownloadsSince(ctx, "")
	states := map[string]string{}
	for _, d := range dls {
		if !strings.Contains(d.ReleaseJson, "apikey={apikey}") || strings.Contains(d.ReleaseJson+d.DecisionJson, "apikey=k") {
			t.Errorf("an indexer key stored: %s", d.ReleaseJson)
		}
		states[d.ClientID] = d.State + " " + d.Error
	}
	if len(states) != 2 ||
		!strings.Contains(fmt.Sprint(states), "imported ") || !strings.Contains(fmt.Sprint(states), "failed Out of retention") {
		t.Errorf("states %v", states)
	}
	if bl, _ := st.Q.ListBlocklist(ctx); len(bl) != 1 || bl[0].ReleaseTitle != "The.Show.S01E02.720p.HDTV.x264-LOL" {
		t.Errorf("blocklist %+v", bl)
	}
	if len(sab.deleted) != 2 {
		t.Errorf("removed from client: %v", sab.deleted)
	}
	// Nothing active is left, so the next poll does not call the client.
	if err := queue.Run(ctx); err != nil {
		t.Error(err)
	}

	// A completed download holding no video but an executable fails like a
	// client failure: blocklisted and removed.
	extra = item("The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-FAKE")
	if err := rss.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := queue.Run(ctx); err != nil {
		t.Fatal(err)
	}
	dls, _ = st.Q.ListDownloadsSince(ctx, "")
	i := slices.IndexFunc(dls, func(d db.Download) bool { return strings.Contains(d.ReleaseJson, "-FAKE") })
	if i < 0 || dls[i].State != "failed" || dls[i].Error != "Caution: Found executable file with extension: '.exe'" {
		t.Errorf("fake download: %d %+v", i, dls)
	}
	if bl, _ := st.Q.ListBlocklist(ctx); len(bl) != 2 || len(sab.deleted) != 3 {
		t.Errorf("blocklist %+v, removed %v", bl, sab.deleted)
	}
}

// An automatic grab checks monitoring again: the decision was made on a copy
// of the library, and the series or episode may have been unmonitored since.
func TestGrabSkipsUnmonitoredSinceDecided(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lib := &library.Service{Store: st, TVDB: fakeMeta{}, Movies: fakeMeta{}}
	path := filepath.Join(dir, "tv", "The Show")
	id, err := lib.AddSeries(ctx, library.System, library.SeriesRef{Provider: library.TVDB, ID: 77}, library.SeriesOptions{Type: "standard", Profile: "hd", Path: path, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := st.Q.ListEpisodes(ctx, id)
	d := &decide.Decision{Series: &decide.Series{ID: id}, Episodes: []*decide.Episode{{ID: eps[0].ID}}}
	cfg := &config.Config{Clients: []config.Client{{Name: "sab", Type: "sabnzbd"}}}
	g := &Grabber{Store: st, Config: func() *config.Config { return cfg }}

	lib.SetEpisodeMonitored(ctx, library.System, id, eps[0].ID, false)
	if err := g.Grab(ctx, d); err == nil || !strings.Contains(err.Error(), "S01E01 is no longer monitored") {
		t.Errorf("episode unmonitored: %v", err)
	}
	lib.Settings(ctx, library.System, id, false, "hd", path, "standard")
	if err := g.Grab(ctx, d); err == nil || !strings.Contains(err.Error(), "is no longer monitored") {
		t.Errorf("series unmonitored: %v", err)
	}
}
