package decide

import (
	"ratatosk/internal/scene"
	"strings"
	"testing"

	"ratatosk/internal/parse"
)

func TestSearchSpecs(t *testing.T) {
	s := show()
	other := &Series{ID: 2, TvdbID: 200, Title: "Other Show", CleanTitle: parse.CleanTitle("Other Show"), Type: "standard",
		Monitored: true, Profile: "hd", Runtime: 45, OriginalLanguage: "English"}
	other.Episodes = []*Episode{{ID: 90, Season: 1, Number: 1, Monitored: true, AirDateUTC: aired(30)}}
	s.Episodes[1].Monitored = false // 1x02
	lib := &Library{Series: []*Series{s, other}, Scenes: scene.New(nil)}
	e := engine(t, lib)
	single := &Criteria{Series: s, Episodes: []*Episode{s.Episodes[1]}, Type: "episode", Season: 1, Episode: 2, UserInvoked: true}
	season := &Criteria{Series: s, Episodes: s.Episodes[:3], Type: "season", Season: 1, UserInvoked: true}
	packs := &Criteria{Series: s, Episodes: s.Episodes[:3], Type: "season", Season: 1, UserInvoked: true, PacksOnly: true}
	missing := &Criteria{Series: s, Episodes: []*Episode{s.Episodes[1]}, Type: "episode", Season: 1, Episode: 2, MonitoredOnly: true}
	for _, c := range []struct {
		title string
		crit  *Criteria
		want  string
	}{
		{"The.Series.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", single, ""}, // unmonitored episode: user search ignores monitoring
		{"The.Series.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", missing, "EpisodeNotMonitored"},
		{"The.Series.S01E03.1080p.WEB-DL.DDP5.1.H.264-NTb", single, "WrongEpisode,WrongEpisode"},
		{"The.Series.S02E02.1080p.WEB-DL.DDP5.1.H.264-NTb", single, "WrongSeason,WrongEpisode"},
		{"The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", single, "FullSeason"},
		{"Other.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", single, "WrongSeries,WrongEpisode,WrongEpisode"},
		{"The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", season, ""},
		{"The.Series.S02.1080p.WEB-DL.DDP5.1.H.264-NTb", season, "WrongSeason,WrongEpisode"},
		{"The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", season, ""},
		{"The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", packs, "NotSeasonPack"},
		{"The.Series.S01.1080p.WEB-DL.DDP5.1.H.264-NTb", packs, ""},
	} {
		d := e.DecideSearch(rel(c.title, 2*float64(len(c.crit.Episodes))), c.crit)
		if got := reasons(d); got != c.want {
			t.Errorf("%s (%s): %q, want %q %v", c.title, c.crit.Type, got, c.want, d.Rejections)
		}
	}
}

func TestSearchSkipsHistoryAndMapsByID(t *testing.T) {
	s := show()
	lib := &Library{Series: []*Series{s}, Scenes: scene.New(nil),
		Grabs: []Grab{{ItemID: 1, EpisodeIDs: []int64{10}, Title: "The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb",
			Quality: parse.Quality{Name: "WEBDL-1080p", Resolution: 1080, Version: 1}, At: now.Add(-1e9), State: "imported",
			Group: "NTb", Languages: []string{"English"}, ReleaseTitle: "The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb"}}}
	e := engine(t, lib)
	r := rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2)
	if got := reasons(e.Decide(r, "series")); !strings.HasPrefix(got, "History") {
		t.Fatalf("RSS should reject because of history")
	}
	c := &Criteria{Series: s, Episodes: []*Episode{s.Episodes[0]}, Type: "episode", Season: 1, Episode: 1, UserInvoked: true}
	if d := e.DecideSearch(r, c); !d.Accepted() {
		t.Errorf("search: %v", d.Rejections)
	}
	// An alias the library does not know maps through the indexer's TVDB id.
	r = rel("Serie.Der.Welt.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2)
	r.TvdbID = 100
	if d := e.DecideSearch(r, c); d.Series != s || !d.Accepted() {
		t.Errorf("by tvdb id: %v %v", d.Series, d.Rejections)
	}
}

func TestMovieSearch(t *testing.T) {
	m := &Movie{ID: 7, TmdbID: 603, Title: "The Matrix", CleanTitle: parse.CleanMovieTitle("The Matrix"), Year: 1999,
		Monitored: false, Profile: "movies", Runtime: 136, OriginalLanguage: "English"}
	other := &Movie{ID: 8, TmdbID: 604, Title: "The Matrix Reloaded", CleanTitle: parse.CleanMovieTitle("The Matrix Reloaded"), Year: 2003,
		Monitored: true, Profile: "movies", Runtime: 138}
	e := engine(t, &Library{Movies: []*Movie{m, other}, Scenes: scene.New(nil)})
	c := &Criteria{Movie: m, Type: "movie", UserInvoked: true}
	if d := e.DecideSearch(rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), c); !d.Accepted() {
		t.Errorf("unmonitored, not yet available movie by user search: %v", d.Rejections)
	}
	if d := e.DecideSearch(rel("The.Matrix.Reloaded.2003.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), c); reasons(d) != "WrongMovie" {
		t.Errorf("other movie: %v", d.Rejections)
	}
	auto := &Criteria{Movie: m, Type: "movie"}
	if d := e.DecideSearch(rel("The.Matrix.1999.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", 8), auto); reasons(d) != "MovieNotMonitored,Availability" {
		t.Errorf("job search: %v", d.Rejections)
	}
}

// Releases that match the item but not its episodes have no profile; ranking
// them for interactive search must not crash (it did in M6).
func TestRankWithoutProfile(t *testing.T) {
	s := show()
	e := engine(t, &Library{Series: []*Series{s}, Scenes: scene.New(nil)})
	c := &Criteria{Series: s, Episodes: []*Episode{s.Episodes[0]}, Type: "episode", Season: 1, Episode: 1, UserInvoked: true}
	ds := []*Decision{
		e.DecideSearch(rel("The.Series.S09E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), c), // no such episode
		e.DecideSearch(rel("The.Series.S01E01.720p.HDTV.x264-LOL", 1), c),
		e.DecideSearch(rel("The.Series.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb", 2), c),
	}
	if ds[0].ItemID() == 0 || reasons(ds[0]) != "UnknownEpisode" {
		t.Fatalf("setup: %v %v", ds[0].ItemID(), ds[0].Rejections)
	}
	got := e.Rank(ds)
	if got[0] != ds[2] || got[2] != ds[0] {
		t.Errorf("order %s", strings.Join(titles(got), ", "))
	}
}
