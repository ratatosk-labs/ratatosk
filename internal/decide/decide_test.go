package decide

import (
	"fmt"
	"ratatosk/internal/scene"
	"strings"
	"testing"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/indexer"
	"ratatosk/internal/parse"
)

var now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

const gb = 1 << 30

func engine(t *testing.T, lib *Library) *Engine {
	t.Helper()
	libs := map[string]*cf.Library{}
	for _, k := range []string{"series", "movie"} {
		l, err := cf.Load("../../testdata/trash", k)
		if err != nil {
			t.Fatal(err)
		}
		libs[k] = l
	}
	hd, err := cf.Resolve("hd", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		Qualities: []string{"HDTV-1080p", "WEBRip-1080p", "WEBDL-1080p", "Bluray-1080p"}, Cutoff: "Bluray-1080p"}, libs["series"])
	if err != nil {
		t.Fatal(err)
	}
	movies, err := cf.Resolve("movies", config.Profile{Kind: "movie", TrashProfile: "e8c5acb741363a0dbda67d3978f4912f"}, libs["movie"])
	if err != nil {
		t.Fatal(err)
	}
	return &Engine{Lib: lib, Profiles: map[string]*cf.Profile{"hd": hd, "movies": movies},
		Sizes: map[string]map[string]cf.Size{"series": libs["series"].Sizes["series"], "anime": libs["series"].Sizes["anime"],
			"movie": libs["movie"].Sizes["movie"]},
		Now: func() time.Time { return now }}
}

func aired(days int) time.Time { return now.AddDate(0, 0, -days) }

// show: "The Series" (tvdb 100), seasons 1-2 of 3 episodes, all aired and monitored.
func show() *Series {
	s := &Series{ID: 1, TvdbID: 100, Title: "The Series", CleanTitle: parse.CleanTitle("The Series"), Year: 2020,
		Type: "standard", Monitored: true, Profile: "hd", Runtime: 45, OriginalLanguage: "English"}
	id := int64(10)
	for season := 1; season <= 2; season++ {
		for n := 1; n <= 3; n++ {
			s.Episodes = append(s.Episodes, &Episode{ID: id, Season: season, Number: n, Absolute: (season-1)*3 + n,
				AirDate: aired(60 - int(id)).Format("2006-01-02"), AirDateUTC: aired(60 - int(id)), Title: "Episode " + string(rune('A'+id-10)), Monitored: true})
			id++
		}
	}
	return s
}

func rel(title string, size float64) indexer.Release {
	return indexer.Release{Title: title, Size: int64(size * gb), PublishDate: now.Add(-2 * time.Hour), Indexer: "main", Priority: 25,
		DownloadURL: "http://x/" + title}
}

func reasons(d *Decision) string {
	var out []string
	for _, r := range d.Rejections {
		out = append(out, r.Reason)
	}
	return strings.Join(out, ",")
}

func episodes(d *Decision) string {
	var out []string
	for _, e := range d.Episodes {
		out = append(out, fmt.Sprintf("%dx%d", e.Season, e.Number))
	}
	return strings.Join(out, " ")
}

func itoa(n int) string { return strings.TrimSpace(strings.Repeat(" ", 0) + fmtInt(n)) }

func fmtInt(n int) string {
	if n < 0 {
		return "-" + fmtInt(-n)
	}
	if n < 10 {
		return string(rune('0' + n))
	}
	return fmtInt(n/10) + string(rune('0'+n%10))
}

func TestMapSeries(t *testing.T) {
	s := show()
	anime := &Series{ID: 2, TvdbID: 200, Title: "Kaiju Show", CleanTitle: parse.CleanTitle("Kaiju Show"), Type: "anime",
		Monitored: true, Profile: "hd", Runtime: 24}
	for i := 1; i <= 30; i++ {
		season, n := 1, i
		if i > 12 {
			season, n = 2, i-12
		}
		anime.Episodes = append(anime.Episodes, &Episode{ID: int64(100 + i), Season: season, Number: n, Absolute: i, Monitored: true, AirDateUTC: aired(400 - i)})
	}
	daily := &Series{ID: 3, TvdbID: 300, Title: "Late Show", CleanTitle: parse.CleanTitle("Late Show"), Type: "daily", Monitored: true, Profile: "hd"}
	daily.Episodes = []*Episode{{ID: 301, Season: 2026, Number: 50, AirDate: "2026-12-08"}}
	special := &Series{ID: 4, TvdbID: 400, Title: "Doctor Show", CleanTitle: parse.CleanTitle("Doctor Show"), Type: "standard", Monitored: true, Profile: "hd"}
	special.Episodes = []*Episode{{ID: 401, Season: 0, Number: 3, Title: "The Christmas Invasion"}, {ID: 402, Season: 1, Number: 1, Title: "Rose"}}
	// XEM: TVDB 2x01-2x03 are scene 3x01-3x03.
	for _, e := range s.Episodes[3:] {
		ss, se := 3, e.Number
		e.SceneSeason, e.SceneEpisode = &ss, &se
	}
	s.SceneNumbering = true
	scenes := scene.New([]*metadata.SceneMapping{
		{MappingID: "a", Title: "Series Alias", SearchTerm: "Series Alias", TvdbID: 100, Season: ptr(2), SceneSeason: ptr(1), SceneOrigin: "tvdb"},
		{MappingID: "x", Title: "Shiriizu", SearchTerm: "Shiriizu", TvdbID: 100, SceneSeason: ptr(-1), Type: "XemService"},
		{MappingID: "b", Title: "Kaiju Show Season 2", SearchTerm: "Kaiju Show Season 2", TvdbID: 200, Season: ptr(-1), SceneSeason: ptr(2)},
		{MappingID: "c", Title: "Twin", SearchTerm: "Twin", TvdbID: 900},
	})
	lib := &Library{Series: []*Series{s, anime, daily, special,
		{ID: 5, TvdbID: 500, Title: "Dupe", CleanTitle: "dupe", Profile: "hd"}, {ID: 6, TvdbID: 600, Title: "Dupe", CleanTitle: "dupe", Profile: "hd"}},
		Scenes: scenes}

	tests := []struct {
		title, series, eps string
		tvdb               int
	}{
		{"The.Series.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", "The Series", "1x2", 0},
		{"The.Series.2020.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", "The Series", "1x2", 0},
		{"The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", "The Series", "1x1 1x2 1x3", 0},
		{"The.Series.S03E02.1080p.WEB-DL.DDP5.1.H.264-NTb", "The Series", "2x2", 0}, // XEM scene numbering
		{"The.Series.S03.1080p.WEB-DL-NTb", "The Series", "2x1 2x2 2x3", 0},
		{"Series.Alias.S01E03.1080p.WEB-DL-NTb", "The Series", "2x3", 0}, // alias season 1 is TVDB season 2, tvdb origin
		{"Wrong.Name.S01E01.1080p.WEB-DL-NTb", "The Series", "1x1", 100}, // indexer tvdb id
		{"[SubsPlease] Kaiju Show - 14 (1080p) [ABCD1234].mkv", "Kaiju Show", "2x2", 0},
		{"[SubsPlease] Kaiju Show Season 2 - 02 (1080p) [ABCD1234].mkv", "Kaiju Show", "2x2", 0},
		{"Late.Show.2026.12.08.1080p.WEB.h264-EDITH", "Late Show", "2026x50", 0},
		{"Doctor.Show.The.Christmas.Invasion.1080p.WEB-DL-NTb", "Doctor Show", "0x3", 0},
		{"Unknown.Show.S01E01.1080p.WEB-DL-NTb", "", "", 0},
	}
	for _, tt := range tests {
		e := engine(t, lib)
		d := e.Decide(indexer.Release{Title: tt.title, TvdbID: tt.tvdb, Size: 2 * gb, PublishDate: now}, "series")
		got := ""
		if d.Series != nil {
			got = d.Series.Title
		}
		if got != tt.series || episodes(d) != tt.eps {
			t.Errorf("%s: %q %q (%s)", tt.title, got, episodes(d), reasons(d))
		}
	}

	e := engine(t, lib)
	if d := e.Decide(rel("Dupe.S01E01.1080p.WEB-DL-NTb", 2), "series"); reasons(d) != "MultipleSeries" {
		t.Errorf("ambiguous: %s", reasons(d))
	}
	if d := e.Decide(rel("Twin.S01E01.1080p.WEB-DL-NTb", 2), "series"); reasons(d) != "MatchesAnotherSeries" {
		t.Errorf("alias of another series: %s", reasons(d))
	}
	if d := e.Decide(rel("The.Series.S05E01.1080p.WEB-DL-NTb", 2), "series"); reasons(d) != "UnknownEpisode" {
		t.Errorf("unknown episode: %s", reasons(d))
	}
}

// A series on TMDB uses no scene numbering (SPEC M11): its numbers are
// taken as the release states them, and only XEM's whole-series names name it.
func TestMapSeriesOnTMDB(t *testing.T) {
	s := show()
	s.OnTMDB = true
	scenes := scene.New([]*metadata.SceneMapping{
		{MappingID: "a", Title: "Series Alias", SearchTerm: "Series Alias", TvdbID: 100, Season: ptr(2), SceneSeason: ptr(1), SceneOrigin: "tvdb"},
		{MappingID: "x", Title: "Shiriizu", SearchTerm: "Shiriizu", TvdbID: 100, SceneSeason: ptr(-1), Type: "XemService"},
	})
	lib := &Library{Series: []*Series{s}, Scenes: scenes}
	for _, tt := range []struct {
		title, series, eps string
		tvdb               int
	}{
		{"The.Series.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", "The Series", "1x2", 0},
		{"The.Series.S02E02.1080p.WEB-DL.DDP5.1.H.264-NTb", "The Series", "2x2", 0},
		// a season-bound name uses TVDB numbering: not for a TMDB series
		{"Series.Alias.S01E03.1080p.WEB-DL-NTb", "", "", 0},
		// a whole-series XEM name does, with the release's own numbers
		{"Shiriizu.S02E01.1080p.WEB-DL-NTb", "The Series", "2x1", 0},
		{"Wrong.Name.S01E01.1080p.WEB-DL-NTb", "The Series", "1x1", 100}, // indexer tvdb id still names it
	} {
		d := engine(t, lib).Decide(indexer.Release{Title: tt.title, TvdbID: tt.tvdb, Size: 2 * gb, PublishDate: now}, "series")
		got := ""
		if d.Series != nil {
			got = d.Series.Title
		}
		if got != tt.series || episodes(d) != tt.eps {
			t.Errorf("%s: %q %q (%s)", tt.title, got, episodes(d), reasons(d))
		}
	}

	// XEM confirms TheTVDB's numbers for it: season-bound names apply as on TVDB
	s.TvdbNumbering = true
	d := engine(t, lib).Decide(indexer.Release{Title: "Series.Alias.S01E02.1080p.WEB-DL-NTb", Size: 2 * gb, PublishDate: now}, "series")
	if d.Series == nil || episodes(d) != "2x2" {
		t.Errorf("tvdb numbering: %v %q (%s)", d.Series != nil, episodes(d), reasons(d))
	}
}

func ptr(n int) *int { return &n }

func TestSeriesSpecs(t *testing.T) {
	file := func(q string, version int, group string, imported time.Time, eps ...*Episode) {
		f := &File{ID: eps[0].ID, Quality: parse.Quality{Name: q, Version: version}, Group: group, Imported: imported, Languages: []string{"English"},
			ReleaseTitle: "The.Series.S01E01." + q + "-" + group}
		for _, e := range eps {
			e.File = f
			f.Episodes = append(f.Episodes, e.ID)
		}
	}
	tests := []struct {
		name    string
		setup   func(*Library)
		release indexer.Release
		want    string
	}{
		{"accepted", nil, rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), ""},
		{"quality not allowed", nil, rel("The.Series.S01E01.720p.WEB-DL.DDP5.1.H.264-NTb", 2), "QualityNotWanted"},
		{"too small", nil, rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 0.3), "BelowMinimumSize"},
		{"sample", nil, rel("The.Series.S01E01.1080p.WEB-DL.sample-NTb", 0.05), "BelowMinimumSize,Sample"},
		{"episode unmonitored", func(l *Library) { l.Series[0].Episodes[0].Monitored = false },
			rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "EpisodeNotMonitored"},
		{"series unmonitored", func(l *Library) { l.Series[0].Monitored = false },
			rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "SeriesNotMonitored"},
		{"upgrade of HDTV", func(l *Library) { file("HDTV-1080p", 1, "LOL", aired(3), l.Series[0].Episodes[0]) },
			rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), ""},
		{"same quality, same score", func(l *Library) { file("WEBDL-1080p", 1, "NTb", aired(3), l.Series[0].Episodes[0]) },
			rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "DiskCustomFormatScore"},
		{"lower quality than disk", func(l *Library) { file("Bluray-1080p", 1, "DON", aired(3), l.Series[0].Episodes[0]) },
			rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "DiskHigherPreference"},
		{"proper for recent file", func(l *Library) { file("WEBDL-1080p", 1, "NTb", aired(3), l.Series[0].Episodes[0]) },
			rel("The.Series.S01E01.PROPER.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), ""},
		{"proper for old file", func(l *Library) { file("WEBDL-1080p", 1, "NTb", aired(30), l.Series[0].Episodes[0]) },
			rel("The.Series.S01E01.PROPER.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "ProperForOldFile"},
		{"repack of another group", func(l *Library) { file("WEBDL-1080p", 1, "FLUX", aired(3), l.Series[0].Episodes[0]) },
			rel("The.Series.S01E01.REPACK.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "RepackReleaseGroupDoesNotMatch"},
		{"file has more episodes", func(l *Library) {
			file("HDTV-1080p", 1, "LOL", aired(3), l.Series[0].Episodes[0], l.Series[0].Episodes[1])
		}, rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "ExistingFileHasMoreEpisodes"},
		{"season not aired", func(l *Library) { l.Series[0].Episodes[2].AirDateUTC = now.AddDate(0, 0, 3) },
			rel("The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", 6), "FullSeasonNotAired"},
		{"season pack, one file at cutoff", func(l *Library) { file("Bluray-1080p", 1, "DON", aired(3), l.Series[0].Episodes[0]) },
			rel("The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", 6), "DiskNotUpgrade"},
		{"recent grab is as good", func(l *Library) {
			l.Grabs = []Grab{{ItemID: 1, EpisodeIDs: []int64{10}, Title: "The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-FLUX",
				Quality: parse.Quality{Name: "WEBDL-1080p", Version: 1, Resolution: 1080}, At: now.Add(-time.Hour), State: "ignored", Languages: []string{"English"}}}
		}, rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "HistoryCustomFormatScore"},
		{"old grab is ignored", func(l *Library) {
			l.Grabs = []Grab{{ItemID: 1, EpisodeIDs: []int64{10}, Title: "The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-FLUX",
				Quality: parse.Quality{Name: "WEBDL-1080p", Version: 1}, At: now.Add(-13 * time.Hour), State: "ignored"}}
		}, rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), ""},
		{"queued download is as good", func(l *Library) {
			l.Grabs = []Grab{{ItemID: 1, EpisodeIDs: []int64{10}, Title: "The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-FLUX",
				Quality: parse.Quality{Name: "WEBDL-1080p", Version: 1}, At: now.Add(-13 * time.Hour), State: "downloading", Languages: []string{"English"}}}
		}, rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "QueueCustomFormatScore"},
		{"blocklisted", func(l *Library) {
			l.Blocks = []Block{{ItemID: 1, Title: "The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb"}}
		},
			rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), "Blocklisted"},
	}
	for _, tt := range tests {
		lib := &Library{Series: []*Series{show()}}
		if tt.setup != nil {
			tt.setup(lib)
		}
		d := engine(t, lib).Decide(tt.release, "series")
		if got := reasons(d); got != tt.want {
			t.Errorf("%s: rejections %q, want %q (score %d %v)", tt.name, got, tt.want, d.Score, d.Rejections)
		}
	}
}

func TestSelect(t *testing.T) {
	lib := &Library{Series: []*Series{show()}}
	e := engine(t, lib)
	older := rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2)
	older.PublishDate = now.AddDate(0, 0, -3)
	lowPrio := rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2)
	lowPrio.Priority = 40
	var ds []*Decision
	for _, r := range []indexer.Release{
		rel("The.Series.S01E01.1080p.HDTV.x264-LOL", 2),
		older,
		lowPrio,
		rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2),
		rel("The.Series.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", 2),
		rel("The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", 6),
	} {
		ds = append(ds, e.Decide(r, "series"))
	}
	picked := e.Select(ds, nil)
	if len(picked) != 1 || picked[0].Release.Title != "The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb" {
		t.Fatalf("season pack not preferred: %v", titles(picked))
	}
	// Without the pack: best single episodes, newest and highest priority first.
	picked = e.Select(ds[:5], nil)
	if len(picked) != 2 || picked[0] != ds[3] || picked[1] != ds[4] {
		t.Errorf("picked %v", titles(picked))
	}
	// A failed grab (NZB gone, client down) falls through to the next best.
	var tried []*Decision
	picked = e.Select(ds, func(d *Decision) bool { tried = append(tried, d); return d != ds[5] })
	if len(picked) != 2 || picked[0] != ds[3] || picked[1] != ds[4] || tried[0] != ds[5] {
		t.Errorf("after failed pack grab: picked %v, tried %v", titles(picked), titles(tried))
	}
}

func titles(ds []*Decision) []string {
	var out []string
	for _, d := range ds {
		out = append(out, fmt.Sprintf("%s@%d", d.Release.Title, d.Release.Priority))
	}
	return out
}

func TestMovies(t *testing.T) {
	movie := func() *Movie {
		return &Movie{ID: 7, TmdbID: 603, ImdbID: "tt0133093", Title: "The Matrix", CleanTitle: parse.CleanMovieTitle("The Matrix"),
			AltTitles: []string{parse.CleanMovieTitle("Matrix")}, Year: 1999, Monitored: true, Profile: "movies", Runtime: 136,
			OriginalLanguage: "English", Digital: day("2001-03-19")}
	}
	tests := []struct {
		name  string
		setup func(*Movie)
		rel   indexer.Release
		want  string
	}{
		{"title and year", nil, rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), ""},
		{"alternative title", nil, rel("Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), ""},
		{"wrong year", nil, rel("The.Matrix.2003.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), "UnknownMovie"},
		{"not available", func(m *Movie) { m.Digital = now.AddDate(0, 0, 10) }, rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), "Availability"},
		{"cinema + 90 days", func(m *Movie) { m.Digital, m.Cinema = time.Time{}, now.AddDate(0, 0, -100) },
			rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), ""},
		{"hardcoded subs", nil, rel("The.Matrix.1999.1080p.KORSUB.WEB-DL.DDP5.1.H.264-NTb", 8), "HardcodeSubtitles"},
		{"original language wanted", nil, rel("The.Matrix.1999.GERMAN.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), "WantedLanguage"},
		{"unknown language is the original", func(m *Movie) { m.OriginalLanguage = "Japanese" },
			rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), ""},
		{"unmonitored", func(m *Movie) { m.Monitored = false }, rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), "MovieNotMonitored"},
	}
	for _, tt := range tests {
		m := movie()
		if tt.setup != nil {
			tt.setup(m)
		}
		d := engine(t, &Library{Movies: []*Movie{m}}).Decide(tt.rel, "movie")
		if got := reasons(d); got != tt.want {
			t.Errorf("%s: %q, want %q %v", tt.name, got, tt.want, d.Rejections)
		}
	}
	r := rel("Totally.Different.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8)
	r.ImdbID = "tt0133093"
	if d := engine(t, &Library{Movies: []*Movie{movie()}}).Decide(r, "movie"); d.Movie == nil {
		t.Errorf("imdb id from indexer: %s", reasons(d))
	}
}
