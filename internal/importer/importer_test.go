package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

type fakeMeta struct{}

func (fakeMeta) Series(_ context.Context, id int) (*metadata.Series, error) {
	old := time.Now().AddDate(0, 0, -30).UTC().Format(time.RFC3339)
	eps := []metadata.Episode{}
	for i, t := range []string{"One", "Two", "Three", "Four", "Five"} {
		eps = append(eps, metadata.Episode{Season: 1, Number: i + 1, Title: t, AirDateUTC: old, AirDate: "2026-11-01"})
	}
	eps = append(eps, metadata.Episode{Season: 1, Number: 6, Title: "TBA", AirDateUTC: time.Now().UTC().Format(time.RFC3339)})
	return &metadata.Series{TvdbID: id, Title: "The Show", SortTitle: "show", Year: 2024, Runtime: 45,
		OriginalLanguage: "English", Seasons: []int{1}, Episodes: eps}, nil
}
func (fakeMeta) SearchSeries(context.Context, string) ([]metadata.Series, error) { return nil, nil }
func (fakeMeta) Movie(_ context.Context, id int) (*metadata.Movie, error) {
	return &metadata.Movie{TmdbID: id, Title: "The Film", Year: 2024, Runtime: 120, OriginalLanguage: "English",
		Status: "released", DigitalRelease: "2024-06-01"}, nil
}
func (fakeMeta) SearchMovies(context.Context, string) ([]metadata.Movie, error) { return nil, nil }

type env struct {
	t         *testing.T
	ctx       context.Context
	st        *store.Store
	lib       *library.Service
	im        *Importer
	cfg       *config.Config
	downloads string
	series    int64
	movie     int64
	eps       map[string]int64 // "1x2" -> id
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
	e := &env{t: t, ctx: ctx, st: st, downloads: filepath.Join(dir, "downloads"), eps: map[string]int64{}}
	e.cfg = &config.Config{
		Paths: config.Paths{Downloads: e.downloads,
			Roots: config.ByKind{Series: filepath.Join(dir, "tv"), Movie: filepath.Join(dir, "movies")}},
		Naming: config.Naming{Season: "Season {season:00}",
			Episode: "{Series Title} - S{season:00}E{episode:00} - {Episode Title} [{Quality Full}]",
			Movie:   "{Movie Title} ({Year}) [{Quality Full}]"},
		Import: config.Import{Mode: "hardlink"},
	}
	e.lib = &library.Service{Store: st, TVDB: fakeMeta{}, Movies: fakeMeta{}}
	e.series, err = e.lib.AddSeries(ctx, library.System, library.SeriesRef{Provider: library.TVDB, ID: 77}, library.SeriesOptions{Type: "standard", Profile: "hd",
		Path: filepath.Join(dir, "tv", "The Show (2024)"), Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	e.movie, err = e.lib.AddMovie(ctx, library.System, 603, library.MovieOptions{Profile: "movies",
		Path: filepath.Join(dir, "movies", "The Film (2024)"), Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := st.Q.ListEpisodes(ctx, e.series)
	for _, ep := range eps {
		e.eps[fmt.Sprintf("%dx%d", ep.Season, ep.Number)] = ep.ID
	}

	sonarr, err := cf.Load("../../testdata/trash", "series")
	if err != nil {
		t.Fatal(err)
	}
	hd, err := cf.Resolve("hd", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		Qualities: []string{"HDTV-720p", "HDTV-1080p", "WEBDL-1080p", "Bluray-1080p"}, Cutoff: "Bluray-1080p"}, sonarr)
	if err != nil {
		t.Fatal(err)
	}
	radarr, err := cf.Load("../../testdata/trash", "movie")
	if err != nil {
		t.Fatal(err)
	}
	movies, err := cf.Resolve("movies", config.Profile{Kind: "movie", Qualities: []string{"WEBDL-1080p", "Bluray-1080p"}, Cutoff: "Bluray-1080p"}, radarr)
	if err != nil {
		t.Fatal(err)
	}
	rules := &cf.RuleSet{Profiles: map[string]*cf.Profile{"hd": hd, "movies": movies}}
	e.im = &Importer{Store: st, Lib: e.lib, Config: func() *config.Config { return e.cfg },
		Rules: func() *cf.RuleSet { return rules }}
	return e
}

// grab records a download as the grab path would.
func (e *env) grab(title string, item int64, q parse.Quality, episodes ...string) db.Download {
	e.t.Helper()
	rel, _ := json.Marshal(map[string]any{"title": title, "indexer": "main", "guid": "g-" + title})
	r, _ := parse.Series(title)
	if item == e.movie {
		r, _ = parse.Movie(title)
	}
	info, _ := json.Marshal(map[string]any{"quality": q, "languages": []string{"English"}, "group": r.Group,
		"releaseTitle": r.ReleaseTitle, "score": 0})
	var ids []int64
	for _, ep := range episodes {
		ids = append(ids, e.eps[ep])
	}
	target, _ := json.Marshal(decide.Target{EpisodeIDs: ids})
	id, err := e.st.Q.InsertDownload(e.ctx, db.InsertDownloadParams{Client: "sab", ClientID: "nzo-" + title,
		ReleaseJson: string(rel), DecisionJson: string(info), ItemID: sql.NullInt64{Int64: item, Valid: true},
		TargetJson: string(target), State: "completed", GrabbedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), GrabbedBy: "system"})
	if err != nil {
		e.t.Fatal(err)
	}
	dls, _ := e.st.Q.ListActiveDownloads(e.ctx)
	for _, d := range dls {
		if d.ID == id {
			return d
		}
	}
	e.t.Fatal("download not found")
	return db.Download{}
}

// write creates files (name -> size) under downloads/<job>.
func (e *env) write(job string, files map[string]int) string {
	e.t.Helper()
	dir := filepath.Join(e.downloads, job)
	for name, size := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	return dir
}

func (e *env) files(item int64) []db.File {
	fs, _ := e.st.Q.ListFiles(e.ctx, item)
	return fs
}

func (e *env) episodeFile(ep string) int64 {
	eps, _ := e.st.Q.ListEpisodes(e.ctx, e.series)
	for _, x := range eps {
		if x.ID == e.eps[ep] {
			return x.FileID.Int64
		}
	}
	return 0
}

var web = parse.Quality{Name: "WEBDL-1080p", Version: 1}

func TestImportEpisodeHardlink(t *testing.T) {
	e := newEnv(t)
	title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
	dl := e.grab(title, e.series, web, "1x2")
	dir := e.write(title, map[string]int{title + ".mkv": 2000, "Sample/the.show.s01e02.sample.mkv": 10, title + ".nfo": 5})
	out, err := e.im.Import(e.ctx, dl, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(e.cfg.Paths.Roots.Series, "The Show (2024)", "Season 01", "The Show - S01E02 - Two [WEBDL-1080p].mkv")
	if !out.Complete || len(out.Imported) != 1 || out.Imported[0] != want || len(out.Rejected) != 0 {
		t.Fatalf("%+v", out)
	}
	a, _ := os.Stat(filepath.Join(dir, title+".mkv"))
	b, err := os.Stat(want)
	if err != nil || !os.SameFile(a, b) {
		t.Errorf("not hardlinked: %v", err)
	}
	fs := e.files(e.series)
	if len(fs) != 1 || fs[0].RelPath != "Season 01/The Show - S01E02 - Two [WEBDL-1080p].mkv" || fs[0].ReleaseTitle != title ||
		fs[0].Quality != "WEBDL-1080p" || fs[0].ReleaseGroup != "NTb" || fs[0].Size != 2000 {
		t.Errorf("files %+v", fs)
	}
	if e.episodeFile("1x2") != fs[0].ID {
		t.Error("episode not linked")
	}
	h, _ := e.st.Q.ListHistoryForItem(e.ctx, sql.NullInt64{Int64: e.series, Valid: true})
	if len(h) == 0 || h[0].Action != "download.imported" {
		t.Errorf("history %+v", h)
	}
}

func TestImportObfuscatedAndMultiEpisode(t *testing.T) {
	e := newEnv(t)
	title := "The.Show.S01E03E04.1080p.WEB-DL.DDP5.1.H.264-NTb"
	dl := e.grab(title, e.series, web, "1x3", "1x4")
	dir := e.write(title, map[string]int{"a8f3c9d2e1.mkv": 3000})
	out, err := e.im.Import(e.ctx, dl, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Complete || len(out.Imported) != 1 || !strings.HasSuffix(out.Imported[0], "Season 01/The Show - S01E03-E04 - Three + Four [WEBDL-1080p].mkv") {
		t.Fatalf("%+v", out)
	}
	if f := e.episodeFile("1x3"); f == 0 || f != e.episodeFile("1x4") {
		t.Error("both episodes should share the file")
	}
}

func TestImportUpgradeReplacesOldFile(t *testing.T) {
	e := newEnv(t)
	old := filepath.Join(e.cfg.Paths.Roots.Series, "The Show (2024)", "Season 01", "old.mkv")
	os.MkdirAll(filepath.Dir(old), 0o755)
	os.WriteFile(old, []byte("x"), 0o644)
	sub := filepath.Join(filepath.Dir(old), "old.en.srt") // goes with the replaced file
	os.WriteFile(sub, []byte("x"), 0o644)
	if _, err := e.lib.SetFile(e.ctx, library.System, e.series, library.FileInfo{RelPath: "Season 01/old.mkv", Size: 1,
		Quality: "HDTV-720p", Version: 1}, []int64{e.eps["1x1"]}); err != nil {
		t.Fatal(err)
	}
	title := "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb"
	out, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x1"), e.write(title, map[string]int{title + ".mkv": 100}))
	if err != nil || !out.Complete {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("replaced file still on disk")
	}
	if _, err := os.Stat(sub); !os.IsNotExist(err) {
		t.Error("replaced file's subtitles still on disk")
	}
	if fs := e.files(e.series); len(fs) != 1 || fs[0].Quality != "WEBDL-1080p" {
		t.Errorf("files %+v", fs)
	}
}

func TestImportRejectsDowngrade(t *testing.T) {
	e := newEnv(t)
	if _, err := e.lib.SetFile(e.ctx, library.System, e.series, library.FileInfo{RelPath: "Season 01/br.mkv", Size: 1,
		Quality: "Bluray-1080p", Version: 1}, []int64{e.eps["1x1"]}); err != nil {
		t.Fatal(err)
	}
	title := "The.Show.S01E01.720p.HDTV.x264-LOL"
	out, err := e.im.Import(e.ctx, e.grab(title, e.series, parse.Quality{Name: "HDTV-720p", Version: 1}, "1x1"),
		e.write(title, map[string]int{title + ".mkv": 100}))
	if err != nil {
		t.Fatal(err)
	}
	if out.Complete || out.Temporary || len(out.Imported) != 0 || len(out.Rejected) != 1 || !strings.Contains(out.Rejected[0], "Not an upgrade") {
		t.Errorf("%+v", out)
	}
}

func TestImportRejectsUngrabbedEpisode(t *testing.T) {
	e := newEnv(t)
	title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
	out, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x2"),
		e.write(title, map[string]int{"The.Show.S01E05.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv": 100}))
	if err != nil {
		t.Fatal(err)
	}
	if out.Complete || len(out.Rejected) != 1 || !strings.Contains(out.Rejected[0], "not grabbed") {
		t.Errorf("%+v", out)
	}
}

func TestImportWaitsForUnpackAndTitle(t *testing.T) {
	e := newEnv(t)
	title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
	out, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x2"),
		e.write(title, map[string]int{"_UNPACK_x/" + title + ".mkv": 100}))
	if err != nil || !out.Temporary || len(out.Imported) != 0 {
		t.Errorf("unpacking: %+v %v", out, err)
	}
	title = "The.Show.S01E06.1080p.WEB-DL.DDP5.1.H.264-NTb"
	out, err = e.im.Import(e.ctx, e.grab(title, e.series, web, "1x6"), e.write(title, map[string]int{title + ".mkv": 100}))
	if err != nil || !out.Temporary || len(out.Rejected) != 1 || !strings.Contains(out.Rejected[0], "TBA") {
		t.Errorf("tba: %+v %v", out, err)
	}
}

// A download for an item outside the library roots waits: nothing is
// written there, and it imports once the item's folder is in a root again.
func TestImportWaitsOutsideRoots(t *testing.T) {
	e := newEnv(t)
	e.lib.Roots = func() []string { r := e.cfg.Paths.Roots; return []string{r.Series, r.Movie} }
	series := e.cfg.Paths.Roots.Series
	e.cfg.Paths.Roots.Series = filepath.Join(filepath.Dir(series), "shows")
	title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
	dl := e.grab(title, e.series, web, "1x2")
	dir := e.write(title, map[string]int{title + ".mkv": 100})
	out, err := e.im.Import(e.ctx, dl, dir)
	if err != nil || !out.Temporary || len(out.Imported) != 0 || len(out.Rejected) != 1 || !strings.Contains(out.Rejected[0], "outside the library roots") {
		t.Errorf("outside: %+v %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(series, "The Show (2024)")); err == nil {
		t.Error("wrote outside the roots")
	}
	e.cfg.Paths.Roots.Series = series
	if out, err := e.im.Import(e.ctx, dl, dir); err != nil || len(out.Imported) != 1 {
		t.Errorf("back inside: %+v %v", out, err)
	}
}

func TestImportMovieCopy(t *testing.T) {
	e := newEnv(t)
	e.cfg.Import.Mode = "copy"
	title := "The.Film.2024.1080p.WEB-DL.DDP5.1.H.264-FLUX"
	dir := e.write(title, map[string]int{title + ".mkv": 500})
	out, err := e.im.Import(e.ctx, e.grab(title, e.movie, web), dir)
	if err != nil || !out.Complete {
		t.Fatalf("%+v %v", out, err)
	}
	want := filepath.Join(e.cfg.Paths.Roots.Movie, "The Film (2024)", "The Film (2024) [WEBDL-1080p].mkv")
	a, _ := os.Stat(filepath.Join(dir, title+".mkv"))
	b, err := os.Stat(want)
	if err != nil || os.SameFile(a, b) || b.Size() != 500 {
		t.Errorf("copy: %v", err)
	}
	if fs := e.files(e.movie); len(fs) != 1 || fs[0].RelPath != "The Film (2024) [WEBDL-1080p].mkv" {
		t.Errorf("files %+v", fs)
	}
}

func TestImportHardlinkAcrossFilesystems(t *testing.T) {
	e := newEnv(t)
	link = func(string, string) error { return &os.LinkError{Op: "link", Err: syscall.EXDEV} }
	defer func() { link = os.Link }()
	title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
	_, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x2"), e.write(title, map[string]int{title + ".mkv": 100}))
	if err == nil || !strings.Contains(err.Error(), "different filesystems") {
		t.Errorf("err %v", err)
	}
	if fs := e.files(e.series); len(fs) != 0 {
		t.Errorf("files %+v", fs)
	}
}

func TestImportOutsideDownloads(t *testing.T) {
	e := newEnv(t)
	title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
	if _, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x2"), "/etc"); err == nil {
		t.Error("imported from outside paths.downloads")
	}
}

// A download without video that holds an executable or potentially dangerous
// file fails (RejectedImportService with FailDownloads on); archives only warn.
func TestImportDangerousFiles(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		group string
		files map[string]int
		fail  string
	}{
		{"NTb", map[string]int{"setup.exe": 10, "readme.txt": 1}, "Caution: Found executable file with extension: '.exe'"},
		{"FLUX", map[string]int{"sub/The.Show.S01E02.lnk": 10}, "Caution: Found potentially dangerous file with extension: .lnk"},
		{"CMRG", map[string]int{"The.Show.S01E02.rar": 10}, ""},
	} {
		title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-" + c.group
		out, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x2"), e.write(title, c.files))
		if err != nil || out.Fail != c.fail || out.Complete {
			t.Errorf("%v: %+v %v", c.files, out, err)
		}
		if c.fail == "" && (len(out.Rejected) != 1 || !strings.Contains(out.Rejected[0], "archive")) {
			t.Errorf("archive: %+v", out)
		}
	}
	// Next to a video file an executable is ignored, as upstream.
	title := "The.Show.S01E03.1080p.WEB-DL.DDP5.1.H.264-NTb"
	out, err := e.im.Import(e.ctx, e.grab(title, e.series, web, "1x3"), e.write(title, map[string]int{title + ".mkv": 100, "x.exe": 1}))
	if err != nil || out.Fail != "" || !out.Complete {
		t.Errorf("video with exe: %+v %v", out, err)
	}
}

// A symlink in a download is never a candidate: it could point at any file
// ratatosk can read, which copy mode would put in the library.
func TestVideoFilesSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "ratatosk.db")
	os.WriteFile(secret, []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "The.Show.S01E01.1080p.WEB-DL-GRP.mkv"), make([]byte, 10), 0o644)
	if err := os.Symlink(secret, filepath.Join(dir, "The.Show.S01E02.1080p.WEB-DL-GRP.mkv")); err != nil {
		t.Fatal(err)
	}
	os.Symlink(secret, filepath.Join(dir, "The.Show.S01E01.1080p.WEB-DL-GRP.en.srt"))
	cands, err := videoFiles("series", dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 || !strings.HasSuffix(cands[0].path, "S01E01.1080p.WEB-DL-GRP.mkv") {
		t.Fatalf("candidates = %v, want only the regular file", cands)
	}
	if subs := importSubtitles("copy", filepath.Dir(dir), cands[0].path, filepath.Join(t.TempDir(), "Show - S01E01.mkv")); len(subs) != 0 {
		t.Fatalf("subtitles placed: %v", subs)
	}
}
