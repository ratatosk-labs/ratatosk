package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/config"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

type fakeSeries map[int]*metadata.Series

func (f fakeSeries) Series(_ context.Context, id int) (*metadata.Series, error) {
	if s, ok := f[id]; ok {
		return s, nil
	}
	return nil, metadata.ErrNotFound
}
func (f fakeSeries) SearchSeries(context.Context, string) ([]metadata.Series, error) { return nil, nil }

type fakeMovies map[int]*metadata.Movie

func (f fakeMovies) Movie(_ context.Context, id int) (*metadata.Movie, error) {
	if m, ok := f[id]; ok {
		return m, nil
	}
	return nil, metadata.ErrNotFound
}
func (f fakeMovies) SearchMovies(context.Context, string) ([]metadata.Movie, error) { return nil, nil }

func newService(t *testing.T) (*Service, fakeSeries, fakeMovies) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ratatosk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	series, movies := fakeSeries{}, fakeMovies{}
	roots := func() []string { return []string{os.TempDir()} }
	return &Service{Store: st, TVDB: series, Movies: movies, Roots: roots}, series, movies
}

var admin = Actor{ID: "sub-1", Name: "Admin"}

func TestSeriesLifecycle(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	series[1] = &metadata.Series{TvdbID: 1, Title: "The Show", SortTitle: "show", Year: 2020, Status: "continuing",
		Seasons: []int{0, 1}, Episodes: []metadata.Episode{
			{Season: 0, Number: 1, Title: "Special"},
			{Season: 1, Number: 1, Title: "Pilot", Absolute: 1, AirDate: "2020-01-01"},
			{Season: 1, Number: 2, Title: "Two", Absolute: 2, AirDate: "2020-01-08"},
		}}

	id, err := s.AddSeries(ctx, admin, SeriesRef{Provider: TVDB, ID: 1}, SeriesOptions{Type: "standard", Profile: "hd", Path: "/tv/The Show", Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSeries(ctx, admin, SeriesRef{Provider: TVDB, ID: 1}, SeriesOptions{}); !errors.Is(err, ErrExists) {
		t.Errorf("second add: %v", err)
	}
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	if len(eps) != 3 || eps[0].Monitored || !eps[1].Monitored {
		t.Fatalf("episodes after add (specials unmonitored): %+v", eps)
	}

	// Season 1 unmonitored (its episodes too): a new episode inherits it; a removed one goes.
	if err := s.SetSeasonMonitored(ctx, admin, id, 1, false); err != nil {
		t.Fatal(err)
	}
	series[1].Episodes = append(series[1].Episodes[:2], metadata.Episode{Season: 1, Number: 3, Title: "Three"})
	if err := s.RefreshSeries(ctx, System, id); err != nil {
		t.Fatal(err)
	}
	eps, _ = s.Store.Q.ListEpisodes(ctx, id)
	if len(eps) != 3 || eps[2].Number != 3 || eps[2].Monitored || eps[1].Monitored {
		t.Errorf("after refresh: %+v", eps)
	}

	// a scheduled refresh that changes nothing writes no history
	if err := s.RefreshSeries(ctx, System, id); err != nil {
		t.Fatal(err)
	}

	hist, _ := s.Store.Q.ListHistoryForItem(ctx, store.NullID(id))
	if len(hist) != 3 || hist[2].Action != "series.added" || hist[2].Actor != "sub-1" || hist[2].ActorName != "Admin" || hist[0].Actor != "system" {
		t.Errorf("history: %+v", hist)
	}
}

func TestScan(t *testing.T) {
	ctx := context.Background()
	s, series, movies := newService(t)
	root := t.TempDir()
	series[2] = &metadata.Series{TvdbID: 2, Title: "Series Title", SortTitle: "series title", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}, {Season: 1, Number: 2}, {Season: 1, Number: 3}}}
	dir := filepath.Join(root, "Series Title")
	id, err := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: dir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	write("Season 1/Series.Title.S01E01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv")
	write("Season 1/Series.Title.S01E03.1080p.WEB-DL.DDP5.1.H.264-NTb.sample.mkv")
	write("Season 1/Series.Title.S01E09.720p.HDTV.x264-GRP.mkv")
	write("Season 1/notes.txt")

	res, err := s.Scan(ctx, System, id)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || len(res.Unmatched) != 1 {
		t.Fatalf("scan: %+v", res)
	}
	files, _ := s.Store.Q.ListFiles(ctx, id)
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	if len(files) != 1 || files[0].Quality != "WEBDL-1080p" || files[0].ReleaseGroup != "NTb" ||
		eps[0].FileID.Int64 != files[0].ID || eps[1].FileID.Int64 != files[0].ID || eps[2].FileID.Valid {
		t.Errorf("multi-episode file not linked: %+v %+v", files, eps)
	}

	os.Remove(filepath.Join(dir, "Season 1", "Series.Title.S01E01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"))
	if res, _ := s.Scan(ctx, System, id); res.Removed != 1 {
		t.Errorf("missing file not removed: %+v", res)
	}
	if eps, _ := s.Store.Q.ListEpisodes(ctx, id); eps[0].FileID.Valid {
		t.Error("episode still linked to a removed file")
	}

	movies[603] = &metadata.Movie{TmdbID: 603, Title: "The Matrix", SortTitle: "matrix", Year: 1999, DigitalRelease: "1999-09-21"}
	mdir := filepath.Join(root, "The Matrix (1999)")
	mid, err := s.AddMovie(ctx, System, 603, MovieOptions{Profile: "movies", Path: mdir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	if meta, err := s.Store.Q.GetMovieMeta(ctx, mid); err != nil || meta.DigitalRelease.String != "1999-09-21" {
		t.Errorf("movie meta: %+v %v", meta, err)
	}
	os.MkdirAll(mdir, 0o755)
	os.WriteFile(filepath.Join(mdir, "The.Matrix.1999.1080p.BluRay.x264-GRP.mkv"), []byte("x"), 0o644)
	if res, _ := s.Scan(ctx, System, mid); res.Added != 1 {
		t.Errorf("movie scan: %+v", res)
	}
}

func TestAddSeriesUnmonitored(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	series[1] = &metadata.Series{TvdbID: 1, Title: "The Show", Seasons: []int{1, 2}, Episodes: []metadata.Episode{
		{Season: 1, Number: 1}, {Season: 2, Number: 1}}}
	id, err := s.AddSeries(ctx, admin, SeriesRef{Provider: TVDB, ID: 1}, SeriesOptions{Type: "standard", Profile: "hd", Path: "/tv/The Show"})
	if err != nil {
		t.Fatal(err)
	}
	seasons, _ := s.Store.Q.ListSeasons(ctx, id)
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	for _, x := range seasons {
		if x.Monitored {
			t.Errorf("season %d monitored", x.Number)
		}
	}
	for _, e := range eps {
		if e.Monitored {
			t.Errorf("episode %dx%d monitored", e.Season, e.Number)
		}
	}
}

func TestReadTracks(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	series[2] = &metadata.Series{TvdbID: 2, Title: "Series Title", SortTitle: "series title", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}, {Season: 1, Number: 2}}}
	dir := filepath.Join(t.TempDir(), "Series Title")
	id, err := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: dir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	mkv, _ := os.ReadFile("../tracks/testdata/tracks.mkv")
	os.MkdirAll(filepath.Join(dir, "Season 1"), 0o755)
	os.WriteFile(filepath.Join(dir, "Season 1", "S01E01.mkv"), mkv, 0o644)
	os.WriteFile(filepath.Join(dir, "Season 1", "S01E01.en.forced.srt"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "Season 1", "S01E01.de.srt"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "Season 1", "S01E02.avi"), []byte("x"), 0o644)
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	set := func(rel string, size int64, ep int64) {
		if _, err := s.SetFile(ctx, System, id, FileInfo{RelPath: rel, Size: size, Quality: "WEBDL-1080p"}, []int64{ep}); err != nil {
			t.Fatal(err)
		}
	}
	set("Season 1/S01E01.mkv", int64(len(mkv)), eps[0].ID)
	set("Season 1/S01E02.avi", 1, eps[1].ID)
	set("Season 1/S01E03.mkv", 1, eps[1].ID) // not on disk: stays unread

	tracksOf := func() map[string]string {
		files, _ := s.Store.Q.ListFiles(ctx, id)
		m := map[string]string{}
		for _, f := range files {
			m[f.RelPath] = f.TracksJson
		}
		return m
	}
	if n, err := s.ReadTracks(ctx); err != nil || n != 2 {
		t.Fatalf("read %d, %v", n, err)
	}
	want := map[string]string{
		"Season 1/S01E01.mkv": `{"audio":["ja","en"],"subs":["en","no","?"],"video":{"format":"h264","bitDepth":8},` +
			`"audioStreams":[{"format":"opus","channels":1,"language":"jpn"},{"format":"opus","channels":1,"language":"eng"}]}`,
		"Season 1/S01E02.avi": `{}`,
		"Season 1/S01E03.mkv": ``,
	}
	if got := tracksOf(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	set("Season 1/S01E01.mkv", int64(len(mkv)), eps[0].ID) // recorded again, same file
	os.WriteFile(filepath.Join(dir, "Season 1", "S01E02.avi"), []byte("xy"), 0o644)
	set("Season 1/S01E02.avi", 2, eps[1].ID) // replaced
	want["Season 1/S01E02.avi"] = ""
	if got := tracksOf(); !reflect.DeepEqual(got, want) {
		t.Errorf("after re-recording: got %v", got)
	}

	subs, _ := Sidecars(dir, []string{"Season 1/S01E01.mkv", "Season 1/S01E02.avi"})
	if want := map[string][]string{"Season 1/S01E01.mkv": {"de", "en"}}; !reflect.DeepEqual(subs, want) {
		t.Errorf("sidecars: %v", subs)
	}
}

// The tracks job records why a file cannot be used: missing on disk, cut off
// (tracks still stored) or unreadable. A file that reads fine again, or is
// replaced, loses its problem; unsupported containers have none.
func TestFileProblems(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	series[2] = &metadata.Series{TvdbID: 2, Title: "Series Title", SortTitle: "series title", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}, {Season: 1, Number: 2}, {Season: 1, Number: 3}, {Season: 1, Number: 4}, {Season: 1, Number: 5}}}
	dir := filepath.Join(t.TempDir(), "Series Title")
	id, err := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: dir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	mkv, _ := os.ReadFile("../tracks/testdata/tracks.mkv")
	sdir := filepath.Join(dir, "Season 1")
	os.MkdirAll(sdir, 0o755)
	write := func(name string, b []byte) { os.WriteFile(filepath.Join(sdir, name), b, 0o644) }
	write("S01E01.mkv", mkv)
	write("S01E02.mkv", mkv[:len(mkv)-10])
	write("S01E03.mp4", []byte("not a video at all, just some bytes"))
	write("S01E05.avi", []byte("x"))
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	set := func(rel string, size int64, ep int) {
		if _, err := s.SetFile(ctx, System, id, FileInfo{RelPath: "Season 1/" + rel, Size: size, Quality: "WEBDL-1080p"}, []int64{eps[ep].ID}); err != nil {
			t.Fatal(err)
		}
	}
	set("S01E01.mkv", int64(len(mkv)), 0)
	set("S01E02.mkv", int64(len(mkv)-10), 1)
	set("S01E03.mp4", 35, 2)
	set("S01E04.mkv", 1, 3) // not on disk
	set("S01E05.avi", 1, 4)
	problems := func() map[string]string {
		rows, err := s.Store.Q.ListFileProblems(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, r := range rows {
			m[r.RelPath] = r.Problem
		}
		return m
	}
	s.ReadTracks(ctx)
	want := map[string]string{
		"Season 1/S01E02.mkv": fmt.Sprintf("file is cut off: %d of %d bytes", len(mkv)-10, len(mkv)),
		"Season 1/S01E03.mp4": "cannot be read: mp4: no moov box",
		"Season 1/S01E04.mkv": "missing on disk",
	}
	if got := problems(); !reflect.DeepEqual(got, want) {
		t.Errorf("problems %v", got)
	}
	files, _ := s.Store.Q.ListFiles(ctx, id)
	for _, f := range files {
		if f.RelPath == "Season 1/S01E02.mkv" && !strings.Contains(f.TracksJson, `"audio":["ja","en"]`) {
			t.Errorf("cut-off file's tracks not stored: %q", f.TracksJson)
		}
	}

	write("S01E04.mkv", mkv) // the share was back, the file is there
	set("S01E02.mkv", int64(len(mkv)), 1)
	write("S01E02.mkv", mkv) // replaced by a whole file
	s.ReadTracks(ctx)
	if got := problems(); !reflect.DeepEqual(got, map[string]string{"Season 1/S01E03.mp4": "cannot be read: mp4: no moov box"}) {
		t.Errorf("after fixes: %v", got)
	}
	// Replaced in place behind ratatosk's back (another app grabbed a new one): the next run reads it again.
	mp4, _ := os.ReadFile("../tracks/testdata/tracks.mp4")
	write("S01E03.mp4", mp4)
	s.ReadTracks(ctx)
	if got := problems(); len(got) != 0 {
		t.Errorf("after the unreadable file was replaced: %v", got)
	}

	// Deleted after it was read: the hourly folder pass marks it, and clears it when back.
	os.Remove(filepath.Join(sdir, "S01E01.mkv"))
	if err := s.ReadSubFiles(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if got := problems(); got["Season 1/S01E01.mkv"] != ProblemMissing {
		t.Errorf("deleted file: %v", got)
	}
	write("S01E01.mkv", mkv)
	s.ReadSubFiles(ctx, 0)
	if got := problems(); got["Season 1/S01E01.mkv"] != "" {
		t.Errorf("file back: %v", got)
	}
	// An unmounted share (the root folder empty) marks nothing.
	os.RemoveAll(dir)
	s.ReadSubFiles(ctx, 0)
	if got := problems(); len(got) != 0 {
		t.Errorf("unmounted: %v", got)
	}
}

// A video's sidecars (subtitles, .nfo, thumbnail, Jellyfin's .trickplay
// folder) follow it when it is renamed and go with it when it is deleted;
// another video's and shared files stay.
func TestSidecars(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	series[2] = &metadata.Series{TvdbID: 2, Title: "Series Title", SortTitle: "series title", Seasons: []int{1, 2},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}, {Season: 1, Number: 2}}}
	dir := filepath.Join(t.TempDir(), "Series Title")
	id, err := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: dir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	for _, rel := range []string{
		"Season 1/Ep.mkv", "Season 1/Ep.en.srt", "Season 1/Ep.eng.sdh.srt", "Season 1/Ep.nfo", "Season 1/Ep-thumb.jpg",
		"Season 1/Ep.trickplay/320 - 10x10/0.jpg",
		"Season 1/Ep.Part.2.mkv", "Season 1/Ep.Part.2.en.srt", // another video sharing the name's start
		"Season 1/season.nfo", "Season 1/Ep2.en.srt",
	} {
		write(rel)
	}
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	fid, err := s.SetFile(ctx, System, id, FileInfo{RelPath: "Season 1/Ep.mkv", Size: 1, Quality: "WEBDL-1080p"}, []int64{eps[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RenameFile(ctx, System, fid, "Season 01/New [WEBDL-1080p].mkv"); err != nil {
		t.Fatal(err)
	}
	list := func() []string {
		var out []string
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, _ error) error {
			if !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				out = append(out, rel)
			}
			return nil
		})
		return out
	}
	want := []string{
		"Season 01/New [WEBDL-1080p]-thumb.jpg", "Season 01/New [WEBDL-1080p].en.srt", "Season 01/New [WEBDL-1080p].eng.sdh.srt",
		"Season 01/New [WEBDL-1080p].mkv", "Season 01/New [WEBDL-1080p].nfo", "Season 01/New [WEBDL-1080p].trickplay/320 - 10x10/0.jpg",
		"Season 1/Ep.Part.2.en.srt", "Season 1/Ep.Part.2.mkv", "Season 1/Ep2.en.srt", "Season 1/season.nfo",
	}
	if got := list(); !slices.Equal(got, want) {
		t.Errorf("after rename:\n got %q\nwant %q", got, want)
	}
	if err := s.DeleteFile(ctx, System, fid); err != nil {
		t.Fatal(err)
	}
	if got := list(); !slices.Equal(got, want[6:]) {
		t.Errorf("after delete: %q", got)
	}
}

// A scan of an item whose folder is gone keeps its file records when the root
// folder is missing or empty (an unmounted share), as Sonarr's DiskScanService;
// with the root there, the item's files really are gone.
func TestScanSkipsMissingRoot(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	root := filepath.Join(t.TempDir(), "tv")
	series[2] = &metadata.Series{TvdbID: 2, Title: "Series Title", SortTitle: "series title", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}}}
	dir := filepath.Join(root, "Series Title")
	id, err := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: dir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "Season 1", "Series.Title.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte("x"), 0o644)
	if res, _ := s.Scan(ctx, System, id); res.Added != 1 {
		t.Fatalf("scan: %+v", res)
	}
	files := func() int { fs, _ := s.Store.Q.ListFiles(ctx, id); return len(fs) }

	os.RemoveAll(root) // the share is not mounted
	if res, err := s.Scan(ctx, System, id); err != nil || res.Removed != 0 || res.Skipped == "" || files() != 1 {
		t.Errorf("root missing: %+v %v, %d files", res, err, files())
	}
	os.MkdirAll(root, 0o755) // mounted but empty
	if res, err := s.Scan(ctx, System, id); err != nil || res.Removed != 0 || res.Skipped == "" || files() != 1 {
		t.Errorf("root empty: %+v %v, %d files", res, err, files())
	}
	os.MkdirAll(filepath.Join(root, "Other Series"), 0o755) // the root is there, this folder is gone
	if res, err := s.Scan(ctx, System, id); err != nil || res.Removed != 1 || files() != 0 {
		t.Errorf("folder gone: %+v %v, %d files", res, err, files())
	}
}

// An item whose profile left the config moves to its kind's only profile; with
// several left it stays for the admin to pick.
func TestFixProfiles(t *testing.T) {
	ctx := context.Background()
	s, series, movies := newService(t)
	series[2] = &metadata.Series{TvdbID: 2, Title: "Some Anime", SortTitle: "some anime", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}}}
	series[3] = &metadata.Series{TvdbID: 3, Title: "Some Show", SortTitle: "some show", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}}}
	movies[603] = &metadata.Movie{TmdbID: 603, Title: "The Matrix", SortTitle: "matrix", Year: 1999}
	root := t.TempDir()
	anime, _ := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "anime", Profile: "[Anime] Remux-1080p", Path: filepath.Join(root, "a"), Monitored: true})
	show, _ := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 3}, SeriesOptions{Type: "standard", Profile: "Gone", Path: filepath.Join(root, "s"), Monitored: true})
	movie, _ := s.AddMovie(ctx, System, 603, MovieOptions{Profile: "HD", Path: filepath.Join(root, "m"), Monitored: true})
	cfg := &config.Config{Profiles: map[string]config.Profile{
		"Remux-1080p": {Kind: "anime"},
		"WEB-1080p":   {Kind: "series"},
		"WEB-2160p":   {Kind: "series"},
		"HD":          {Kind: "movie"},
	}}
	moved, stranded, err := s.FixProfiles(ctx, cfg)
	if err != nil || moved != 1 || !reflect.DeepEqual(stranded, map[string]int{"Gone": 1}) {
		t.Fatalf("moved %d, stranded %v, %v", moved, stranded, err)
	}
	profile := func(id int64) string { it, _ := s.Store.Q.GetItem(ctx, id); return it.Profile }
	if profile(anime) != "Remux-1080p" || profile(show) != "Gone" || profile(movie) != "HD" {
		t.Errorf("profiles: anime %q, show %q, movie %q", profile(anime), profile(show), profile(movie))
	}
	if moved, _, _ := s.FixProfiles(ctx, cfg); moved != 0 {
		t.Errorf("second run moved %d", moved)
	}
}

// Deleting an item with its files removes only a folder strictly inside a
// library root that holds no other item, and keeps the item when the folder
// cannot be removed, so the admin can try again.
func TestDeleteFolderGuard(t *testing.T) {
	ctx := context.Background()
	s, _, movies := newService(t)
	root := filepath.Join(t.TempDir(), "movies")
	s.Roots = func() []string { return []string{root} }
	add := func(id int, path string) int64 {
		movies[id] = &metadata.Movie{TmdbID: id, Title: fmt.Sprint("Movie ", id), Year: 2020}
		os.MkdirAll(path, 0o755)
		os.WriteFile(filepath.Join(path, "film.mkv"), []byte("x"), 0o644)
		itemID, err := s.AddMovie(ctx, admin, id, MovieOptions{Profile: "movies", Path: path})
		if err != nil {
			t.Fatal(err)
		}
		return itemID
	}
	exists := func(id int64) bool { _, err := s.Store.Q.GetItem(ctx, id); return err == nil }

	n := 0
	for name, path := range map[string]string{
		"the root itself":   root,
		"outside the roots": filepath.Join(t.TempDir(), "elsewhere"),
		"holding an item":   filepath.Join(root, "Box Set"),
	} {
		n++
		id := add(n, path)
		if name == "holding an item" {
			add(100, filepath.Join(root, "Box Set", "Part 2"))
		}
		if err := s.Delete(ctx, admin, id, true); err == nil {
			t.Errorf("%s: deleted", name)
		}
		if _, err := os.Stat(path); err != nil || !exists(id) {
			t.Errorf("%s: folder or item gone: %v %v", name, err, exists(id))
		}
	}

	ok := add(200, filepath.Join(root, "Fine (2020)"))
	locked := add(201, filepath.Join(root, "Locked (2020)"))
	os.Chmod(filepath.Join(root, "Locked (2020)"), 0o555) // its file cannot be removed
	t.Cleanup(func() { os.Chmod(filepath.Join(root, "Locked (2020)"), 0o755) })
	if err := s.Delete(ctx, admin, ok, true); err != nil || exists(ok) {
		t.Errorf("plain delete: %v, still there %v", err, exists(ok))
	}
	if _, err := os.Stat(filepath.Join(root, "Fine (2020)")); !os.IsNotExist(err) {
		t.Errorf("folder kept: %v", err)
	}
	if err := s.Delete(ctx, admin, locked, true); err == nil || !exists(locked) {
		t.Errorf("failed removal: %v, item kept %v", err, exists(locked))
	}
	// without files: no folder checks
	if err := s.Delete(ctx, admin, locked, false); err != nil || exists(locked) {
		t.Errorf("record only: %v", err)
	}
}

// A reassign the database refuses (the movie already has a file) leaves the
// file where it was.
func TestReassignRefusedKeepsFile(t *testing.T) {
	ctx := context.Background()
	s, _, movies := newService(t)
	root := t.TempDir()
	add := func(id int, name string) int64 {
		movies[id] = &metadata.Movie{TmdbID: id, Title: name, Year: 2020}
		dir := filepath.Join(root, name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name+".mkv"), []byte("x"), 0o644)
		itemID, err := s.AddMovie(ctx, admin, id, MovieOptions{Profile: "movies", Path: dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetFile(ctx, admin, itemID, FileInfo{RelPath: name + ".mkv", Size: 1, Quality: "WEBDL-1080p"}, nil); err != nil {
			t.Fatal(err)
		}
		return itemID
	}
	a, b := add(1, "Alpha"), add(2, "Beta")
	files, _ := s.Store.Q.ListFiles(ctx, a)
	if err := s.Reassign(ctx, admin, files[0].ID, b, "", nil); err == nil {
		t.Fatal("reassigned onto a movie with a file")
	}
	if _, err := os.Stat(filepath.Join(root, "Alpha", "Alpha.mkv")); err != nil {
		t.Errorf("file moved although refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Beta", "Alpha.mkv")); !os.IsNotExist(err) {
		t.Errorf("file left at the target: %v", err)
	}
}

// Moving a series to TMDB, or to another of its episode orders, re-matches
// its files by air date and title, never by number alone.
func TestChangeSource(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	tm := fakeTMDB{}
	s.TMDB = tm
	series[1] = &metadata.Series{TvdbID: 1, Title: "The Show", SortTitle: "show", Seasons: []int{1}, Episodes: []metadata.Episode{
		{Season: 1, Number: 1, Title: "Pilot", AirDate: "2020-01-01"},
		{Season: 1, Number: 2, Title: "Part 1", AirDate: "2020-01-08"},
		{Season: 1, Number: 3, Title: "Part 2", AirDate: "2020-01-08"},
		{Season: 1, Number: 4, Title: "Lost", AirDate: "2020-01-15"},
		{Season: 1, Number: 5, Title: "Unmatched"},
	}}
	// TMDB: the double episode is one, the rest is season 2, and "Lost" aired a day later.
	tm[10] = &metadata.Series{TmdbID: 10, TvdbID: 1, Title: "The Show", SortTitle: "show", Seasons: []int{1, 2}, Episodes: []metadata.Episode{
		{Season: 1, Number: 1, Title: "Pilot", AirDate: "2020-01-01"},
		{Season: 1, Number: 2, Title: "Part 1 & 2", AirDate: "2020-01-08"},
		{Season: 2, Number: 1, Title: "Lost", AirDate: "2020-01-16"},
		{Season: 2, Number: 2, Title: "New"},
	}}
	id, err := s.AddSeries(ctx, admin, SeriesRef{Provider: TVDB, ID: 1}, SeriesOptions{Type: "standard", Profile: "hd", Path: "/tv/The Show", Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	file := func(name string, idx ...int) {
		fid, err := s.Store.Q.UpsertFile(ctx, db.UpsertFileParams{ItemID: id, RelPath: name, Quality: "HDTV-720p", ImportedAt: "x"})
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range idx {
			s.Store.Q.SetEpisodeFile(ctx, db.SetEpisodeFileParams{FileID: sql.NullInt64{Int64: fid, Valid: true}, ID: eps[i].ID})
		}
	}
	file("s01e01.mkv", 0)
	file("s01e02-e03.mkv", 1, 2) // both TVDB parts air the same day: neither title matches TMDB's
	file("s01e04.mkv", 3)
	file("s01e05.mkv", 4)
	s.SetEpisodeMonitored(ctx, admin, id, eps[0].ID, false)

	plan, err := s.ChangeSource(ctx, admin, id, SeriesRef{Provider: TMDB, ID: 10}, true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range plan.Files {
		got = append(got, fmt.Sprintf("%s %v>%v", f.Path, f.From, f.To))
	}
	want := []string{"s01e01.mkv [S01E01]>[S01E01]", "s01e02-e03.mkv [S01E02 S01E03]>[]", "s01e04.mkv [S01E04]>[S02E01]", "s01e05.mkv [S01E05]>[]"}
	if !slices.Equal(got, want) || plan.Kept != 1 || plan.Moved != 1 || plan.Left != 2 {
		t.Fatalf("plan %q %+v, want %q", got, plan, want)
	}
	if it, _ := s.Store.Q.GetItem(ctx, id); it.Provider != TVDB {
		t.Fatal("a dry run changed the series")
	}

	if _, err := s.ChangeSource(ctx, admin, id, SeriesRef{Provider: TMDB, ID: 10}, false); err != nil {
		t.Fatal(err)
	}
	it, _ := s.Store.Q.GetItem(ctx, id)
	if it.Provider != TMDB || it.TmdbID.Int64 != 10 || it.TvdbID.Int64 != 1 {
		t.Errorf("item %+v", it)
	}
	eps, _ = s.Store.Q.ListEpisodes(ctx, id)
	got = nil
	for _, e := range eps {
		got = append(got, fmt.Sprintf("%dx%d file=%v mon=%v", e.Season, e.Number, e.FileID.Valid, e.Monitored))
	}
	want = []string{"1x1 file=true mon=false", "1x2 file=false mon=true", "2x1 file=true mon=true", "2x2 file=false mon=true"}
	if !slices.Equal(got, want) {
		t.Errorf("episodes %q, want %q", got, want)
	}
	if files, _ := s.Store.Q.ListFiles(ctx, id); len(files) != 4 {
		t.Errorf("files kept: %d", len(files))
	}
	if seasons, _ := s.Store.Q.ListSeasons(ctx, id); len(seasons) != 2 {
		t.Errorf("seasons %+v", seasons)
	}

	// While TheTVDB is off, it cannot be chosen, and series on it are moved in bulk.
	s.TVDBOn = func() bool { return false }
	if _, err := s.ChangeSource(ctx, admin, id, SeriesRef{Provider: TVDB, ID: 1}, true); !errors.Is(err, ErrTVDBOff) {
		t.Errorf("tvdb while off: %v", err)
	}
	s.TVDBOn = nil
	series[2] = &metadata.Series{TvdbID: 2, Title: "Other", SortTitle: "other"}
	s.AddSeries(ctx, admin, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: "/tv/Other"})
	s.TVDBOn = func() bool { return false }
	rep, err := s.MoveAllToTMDB(ctx, admin)
	if err != nil || len(rep.Moved) != 0 || len(rep.Failed) != 1 {
		t.Errorf("move all %+v %v", rep, err)
	}
}

// Season switches follow the episodes' monitoring after a source change: they
// are kept by number, while episodes move by air date to other seasons.
func TestChangeSourceSeasons(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	tm := fakeTMDB{}
	s.TMDB = tm
	series[1] = &metadata.Series{TvdbID: 1, Title: "The Show", SortTitle: "show", Seasons: []int{1, 2}, Episodes: []metadata.Episode{
		{Season: 1, Number: 1, Title: "Old", AirDate: "2020-01-01"},
		{Season: 2, Number: 1, Title: "New", AirDate: "2021-01-01"},
	}}
	tm[10] = &metadata.Series{TmdbID: 10, TvdbID: 1, Title: "The Show", SortTitle: "show", Seasons: []int{1, 2}, Episodes: []metadata.Episode{
		{Season: 1, Number: 1, Title: "New", AirDate: "2021-01-01"},
		{Season: 2, Number: 1, Title: "Old", AirDate: "2020-01-01"},
	}}
	id, err := s.AddSeries(ctx, admin, SeriesRef{Provider: TVDB, ID: 1}, SeriesOptions{Type: "standard", Profile: "hd", Path: "/tv/The Show", Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	s.Store.Q.SetSeasonMonitored(ctx, db.SetSeasonMonitoredParams{ItemID: id, Number: 1, Monitored: false})
	s.SetEpisodeMonitored(ctx, admin, id, eps[0].ID, false)
	if _, err := s.ChangeSource(ctx, admin, id, SeriesRef{Provider: TMDB, ID: 10}, false); err != nil {
		t.Fatal(err)
	}
	seasons, _ := s.Store.Q.ListSeasons(ctx, id)
	var got []string
	for _, se := range seasons {
		got = append(got, fmt.Sprintf("%d=%v", se.Number, se.Monitored))
	}
	if want := []string{"1=true", "2=false"}; !slices.Equal(got, want) {
		t.Errorf("seasons %q, want %q", got, want)
	}
}

type fakeTMDB map[int]*metadata.Series

func (f fakeTMDB) Series(_ context.Context, id int, group string) (*metadata.Series, error) {
	if s, ok := f[id]; ok && group == "" {
		c := *s
		return &c, nil
	}
	return nil, metadata.ErrNotFound
}
func (f fakeTMDB) SearchSeries(context.Context, string) ([]metadata.Series, error) { return nil, nil }
func (f fakeTMDB) EpisodeGroups(context.Context, int) ([]metadata.EpisodeGroup, error) {
	return nil, nil
}
func (f fakeTMDB) FindByTvdb(_ context.Context, tvdb int) (int, error) {
	for id, s := range f {
		if s.TvdbID == tvdb {
			return id, nil
		}
	}
	return 0, metadata.ErrNotFound
}

// The roots are the library: an item whose folder is outside them stays, with
// its file records, and is left alone until its folder is in a root again.
func TestOutsideRoots(t *testing.T) {
	ctx := context.Background()
	s, series, movies := newService(t)
	series[2] = &metadata.Series{TvdbID: 2, Title: "Kept", SortTitle: "kept", Seasons: []int{1}}
	movies[603] = &metadata.Movie{TmdbID: 603, Title: "Gone", SortTitle: "gone", Year: 1999}
	movies[604] = &metadata.Movie{TmdbID: 604, Title: "Renamed", SortTitle: "renamed", Year: 2003}
	tv, old, root := t.TempDir(), t.TempDir(), t.TempDir()
	mv := filepath.Join(root, "movies")
	kept, _ := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: filepath.Join(tv, "Kept"), Monitored: true})
	gone, _ := s.AddMovie(ctx, System, 603, MovieOptions{Profile: "hd", Path: filepath.Join(old, "Gone (1999)"), Monitored: true})
	renamed, _ := s.AddMovie(ctx, System, 604, MovieOptions{Profile: "hd", Path: filepath.Join(old, "Renamed (2003)"), Monitored: true})
	video := filepath.Join(old, "Gone (1999)", "Gone.mkv")
	os.MkdirAll(filepath.Dir(video), 0o755)
	os.WriteFile(video, []byte("x"), 0o644)
	fid, err := s.SetFile(ctx, System, gone, FileInfo{RelPath: "Gone.mkv", Size: 1, Quality: "Bluray-1080p",
		ReleaseTitle: "Gone.1999.1080p.BluRay.x264-GRP"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Paths: config.Paths{Roots: config.ByKind{Series: tv, Movie: mv}}}
	s.Roots = func() []string { r := cfg.Paths.Roots; return []string{r.Series, r.Movie} }

	moved, outside, err := s.Relocate(ctx, cfg)
	if err != nil || len(moved) != 0 || outside != 2 {
		t.Fatalf("relocate: moved %v, outside %d, %v", moved, outside, err)
	}
	for _, id := range []int64{kept, gone, renamed} {
		if _, err := s.Store.Q.GetItem(ctx, id); err != nil {
			t.Errorf("item %d: %v", id, err)
		}
	}
	if res, err := s.Scan(ctx, System, gone); err != nil || res.Skipped == "" {
		t.Errorf("scan outside the roots: %+v %v", res, err)
	}
	if err := s.DeleteFile(ctx, System, fid); !errors.Is(err, ErrOutside) {
		t.Errorf("delete a file outside the roots: %v", err)
	}
	if err := s.RenameFile(ctx, System, fid, "Other.mkv"); !errors.Is(err, ErrOutside) {
		t.Errorf("rename a file outside the roots: %v", err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Errorf("file outside the roots touched: %v", err)
	}

	// the root moved with its folders: the item takes the folder of its name
	os.MkdirAll(mv, 0o755)
	if err := os.Rename(filepath.Join(old, "Gone (1999)"), filepath.Join(mv, "Gone (1999)")); err != nil {
		t.Fatal(err)
	}
	moved, outside, err = s.Relocate(ctx, cfg)
	if err != nil || len(moved) != 1 || outside != 1 {
		t.Fatalf("relocate after the move: moved %v, outside %d, %v", moved, outside, err)
	}
	it, _ := s.Store.Q.GetItem(ctx, gone)
	if it.Path != filepath.Join(mv, "Gone (1999)") {
		t.Errorf("path %s", it.Path)
	}
	if f, err := s.Store.Q.GetFile(ctx, fid); err != nil || f.ReleaseTitle != "Gone.1999.1080p.BluRay.x264-GRP" || f.Quality != "Bluray-1080p" {
		t.Errorf("file record after relocating: %+v %v", f, err)
	}

	// a folder renamed too: Library import points the item at it. Its file
	// there has the old name but another size: not the same file, so it is
	// recorded from its own name, without the old release
	if _, err := s.SetFile(ctx, System, renamed, FileInfo{RelPath: "Renamed.2003.480p.mkv", Size: 1, Quality: "Bluray-1080p",
		ReleaseTitle: "Renamed.2003.1080p.BluRay.x264-GRP"}, nil); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(mv, "Renamed (2003) [tmdbid-604]")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "Renamed.2003.480p.mkv"), []byte("other"), 0o644)
	if err := s.Adopt(ctx, System, cfg, renamed, filepath.Join(tv, "Renamed")); err == nil {
		t.Error("adopted a folder in another library's root")
	}
	if err := s.Adopt(ctx, System, cfg, renamed, dir); err != nil {
		t.Fatal(err)
	}
	if it, _ := s.Store.Q.GetItem(ctx, renamed); it.Path != dir {
		t.Errorf("adopted path %s", it.Path)
	}
	if fs, _ := s.Store.Q.ListFiles(ctx, renamed); len(fs) != 1 || fs[0].Size != 5 || fs[0].Quality == "Bluray-1080p" ||
		fs[0].ReleaseTitle != "Renamed.2003.480p.mkv" {
		t.Errorf("another file at the same name: %+v", fs)
	}
	if err := s.Adopt(ctx, System, cfg, kept, filepath.Join(tv, "Other")); !errors.Is(err, ErrExists) {
		t.Errorf("adopt an item inside the roots: %v", err)
	}
}

func TestFingerprint(t *testing.T) {
	dir := t.TempDir()
	big := make([]byte, 1<<20)
	for i := range big {
		big[i] = byte(i * 7)
	}
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, b, 0o644)
		return p
	}
	fp := func(p string) string {
		f, err := Fingerprint(p)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a, b := fp(write("a", big)), fp(write("b", big))
	if a != b || !strings.HasPrefix(a, "1048576:") {
		t.Errorf("same bytes: %s %s", a, b)
	}
	middle := slices.Clone(big)
	middle[len(big)/2]++
	if fp(write("c", middle)) == a {
		t.Error("a change in the middle sample not seen")
	}
	if fp(write("d", []byte("small"))) == fp(write("e", []byte("smalL"))) {
		t.Error("small files hashed whole")
	}
	if _, err := Fingerprint(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}

// A file is known by its bytes: renamed by hand it gets its release back,
// replaced in place it is recorded again, and old records get fingerprints.
func TestFingerprintsKeepReleases(t *testing.T) {
	ctx := context.Background()
	s, series, _ := newService(t)
	series[2] = &metadata.Series{TvdbID: 2, Title: "Show", SortTitle: "show", Seasons: []int{1},
		Episodes: []metadata.Episode{{Season: 1, Number: 1}}}
	root := t.TempDir()
	s.Roots = func() []string { return []string{root} }
	dir := filepath.Join(root, "Show")
	id, err := s.AddSeries(ctx, System, SeriesRef{Provider: TVDB, ID: 2}, SeriesOptions{Type: "standard", Profile: "hd", Path: dir, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := s.Store.Q.ListEpisodes(ctx, id)
	os.MkdirAll(filepath.Join(dir, "Season 1"), 0o755)
	os.WriteFile(filepath.Join(dir, "Season 1", "Show - S01E01.mkv"), []byte("episode one"), 0o644)
	release := "Show.S01E01.1080p.BluRay.x264-GRP"
	if _, err := s.SetFile(ctx, System, id, FileInfo{RelPath: "Season 1/Show - S01E01.mkv", Size: 11, Quality: "Bluray-1080p",
		Group: "GRP", ReleaseTitle: release}, []int64{eps[0].ID}); err != nil {
		t.Fatal(err)
	}
	only := func() db.File {
		t.Helper()
		fs, _ := s.Store.Q.ListFiles(ctx, id)
		if len(fs) != 1 {
			t.Fatalf("files %+v", fs)
		}
		return fs[0]
	}
	if only().Fingerprint == "" {
		t.Fatal("recorded without a fingerprint")
	}

	os.Rename(filepath.Join(dir, "Season 1", "Show - S01E01.mkv"), filepath.Join(dir, "Season 1", "show s01e01 renamed.mkv"))
	if _, err := s.Scan(ctx, System, id); err != nil {
		t.Fatal(err)
	}
	if f := only(); f.RelPath != "Season 1/show s01e01 renamed.mkv" || f.ReleaseTitle != release || f.Quality != "Bluray-1080p" || f.ReleaseGroup != "GRP" {
		t.Errorf("renamed by hand: %+v", f)
	}

	os.WriteFile(filepath.Join(dir, "Season 1", "show s01e01 renamed.mkv"), []byte("episode 1!!"), 0o644) // same size
	if _, err := s.Scan(ctx, System, id); err != nil {
		t.Fatal(err)
	}
	if f := only(); f.ReleaseTitle == release || f.Quality == "Bluray-1080p" {
		t.Errorf("replaced in place: %+v", f)
	}

	// a record from before fingerprints gets one from the hourly job
	if err := s.Store.Q.SetFileFingerprint(ctx, db.SetFileFingerprintParams{Fingerprint: "", ID: only().ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.Fingerprints(ctx); err != nil {
		t.Fatal(err)
	}
	if f := only(); f.Fingerprint == "" {
		t.Error("not backfilled")
	}
}
