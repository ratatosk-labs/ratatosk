package parse

import (
	"crypto/md5"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hand ports of the upstream tests that depend on the clock or on generated
// input and so cannot live in testdata/parse.

func TestDailyDateLimits(t *testing.T) {
	today := time.Date(2026, 6, 15, 12, 0, 0, 0, time.Local)
	now = func() time.Time { return today }
	defer func() { now = time.Now }()

	title := func(d time.Time) string { return "A.Talk.Show." + d.Format("2006.01.02") + ".1080p.WEB-DL.H264-Sonarr" }
	for _, days := range []int{-30, 0, 2, 7, 14} { // released before their air date: accepted
		d := today.AddDate(0, 0, days)
		r, ok := Series(title(d))
		if !ok || r.AirDate != d.Format("2006-01-02") {
			t.Errorf("%+d days: %v %+v", days, ok, r)
		}
	}
	for _, days := range []int{15, 366} { // beyond the future limit
		if r, ok := Series(title(today.AddDate(0, 0, days))); ok {
			t.Errorf("%+d days parsed: %+v", days, r)
		}
	}
	templates := []string{ // DailyEpisodeParserFixture date-limit cases
		"A Late Talk Show {year} {month} {day} Emma Roberts HDTV XviD BFF",
		"A Late Talk Show {year} {month} {day} 1080i HDTV DD5 1 MPEG2 TrollHD",
		"A.Late.Talk.Show.{year}.{month}.{day}.Johnny.Knoxville.iTouch-MW",
		"A Late Talk Show - {year}-{month}-{day} - Gov. Deval Patrick",
		"{year}.{month}.{day} - A Late Talk Show  - HD TV.mkv",
		`A Late Talk Show - {year}-{month}-{day} - Larry David, "Bachelorette" Ashley Hebert, Pitbull with Ne-Yo`,
		"2020.NZ.{year}.{month}.{day}.PDTV.XviD-C4TV",
	}
	expand := func(tpl string, d time.Time) string {
		return strings.NewReplacer("{year}", d.Format("2006"), "{month}", d.Format("01"), "{day}", d.Format("02")).Replace(tpl)
	}
	for _, tpl := range templates {
		if r, ok := Series(expand(tpl, time.Date(1950, 10, 14, 0, 0, 0, 0, time.Local))); ok {
			t.Errorf("ancient %q parsed: %+v", tpl, r)
		}
		d := today.AddDate(0, 0, 2)
		if r, ok := Series(expand(tpl, d)); !ok || r.AirDate != d.Format("2006-01-02") {
			t.Errorf("within future limit %q: %v %+v", tpl, ok, r)
		}
	}
}

// CrapParserFixture.should_not_parse_md5 / should_not_parse_random.
func TestRejectsHashesAndNoise(t *testing.T) {
	hash := "CRAPPY TEST SEED"
	for range 100 {
		sum := md5.Sum([]byte(hash))
		hash = strings.ToUpper(fmt.Sprintf("%x", sum))
		if _, ok := Series(hash); ok {
			t.Errorf("series parsed md5 %s", hash)
		}
		if _, ok := Movie(hash); ok {
			t.Errorf("movie parsed md5 %s", hash)
		}
	}
	const charset = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	rng := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{32, 40} {
		for range 500 {
			b := make([]byte, n)
			for i := range b {
				b[i] = charset[rng.IntN(len(charset))]
			}
			if _, ok := Series(string(b)); ok {
				t.Errorf("series parsed random %s", b)
			}
			if _, ok := Movie(string(b)); ok {
				t.Errorf("movie parsed random %s", b)
			}
		}
	}
}

func TestPathUsesFolder(t *testing.T) {
	r, ok := Path("series", "/tv/Series Title/Season 2/05 - Episode Name.mkv")
	if !ok || fmt.Sprint(r.Seasons, r.Episodes) != "[2] [5]" {
		t.Errorf("season folder + episode file: %v %+v", ok, r)
	}
	m, ok := Path("movie", "/movies/Movie Title (2010)/movie.mkv")
	if !ok || m.Title != "Movie Title" || m.Year != 2010 {
		t.Errorf("movie folder: %v %+v", ok, m)
	}
}

// Every language the parsers can emit must have an ID for its kind.
func TestLanguageIDsCoverParserOutput(t *testing.T) {
	check := func(kind string, names ...string) {
		for _, n := range names {
			if _, ok := LanguageID(kind, n); !ok {
				t.Errorf("%s: no ID for %q", kind, n)
			}
		}
	}
	for kind, lists := range map[string][][2]string{"series": append(sonarrCaseGroups, sonarrRegexGroups...), "movie": append(radarrCaseGroups, radarrRegexGroups...)} {
		for _, g := range lists {
			check(kind, g[1])
		}
	}
	for _, w := range sonarrWords {
		check("series", w.lang)
	}
	for _, w := range radarrWords {
		check("movie", w.lang)
	}
	check("series", "Unknown", "English", "Original")
	check("movie", "Unknown", "English", "Original")
}

func TestSeasonTitle(t *testing.T) {
	r, ok := SeasonTitle("[SubsPlease] Series Title Second Season (1080p) [Batch]")
	if !ok || r.Title != "Series Title Second Season" || !r.FullSeason || r.Group != "SubsPlease" || r.Quality.Name != "HDTV-1080p" { // resolution without source, as Sonarr
		t.Errorf("%v %+v", ok, r)
	}
	for _, bad := range []string{"[Grp] Series Title OVA (1080p)", "[Grp] (1080p)", "Series [Title"} {
		if r, ok := SeasonTitle(bad); ok {
			t.Errorf("%q parsed: %+v", bad, r)
		}
	}
}

func TestLanguageFromISO(t *testing.T) {
	for _, c := range []struct{ kind, code, want string }{
		{"series", "eng", "English"}, {"series", "jpn", "Japanese"}, {"series", "nob", "Norwegian"},
		{"series", "pt-br", "PortugueseBrazil"}, {"movie", "pt-br", "PortugueseBR"}, {"movie", "ja", "Japanese"},
		{"movie", "xx", "Unknown"},
	} {
		if got := LanguageFromISO(c.kind, c.code); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.kind, c.code, got, c.want)
		}
	}
}

func TestCache(t *testing.T) {
	c := NewCache(2)
	a, ok := c.Series("Show.S01E01.1080p.WEB-DL-NTb")
	if !ok || a.Episodes[0] != 1 {
		t.Fatalf("%+v", a)
	}
	a.Episodes[0] = 99 // callers get copies
	if b, _ := c.Series("Show.S01E01.1080p.WEB-DL-NTb"); b.Episodes[0] != 1 {
		t.Error("cached result was modified through a returned copy")
	}
	if _, ok := c.Series("not a release"); ok {
		t.Error("unparsable title parsed")
	}
	c.Movie("Film.2020.1080p.WEB-DL-NTb") // evicts the oldest
	if c.ll.Len() != 2 {
		t.Errorf("cache holds %d entries", c.ll.Len())
	}
	if _, ok := c.items[cacheKey{"series", "Show.S01E01.1080p.WEB-DL-NTb"}]; ok {
		t.Error("least recently used entry kept")
	}
}

// CleanTitle runs from concurrent jobs (RSS, searches, imports); a shared
// transformer used to corrupt titles (go test -race catches it).
func TestCleanTitleConcurrent(t *testing.T) {
	want := CleanTitle("Pokémon Café")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				if got := CleanTitle("Pokémon Café"); got != want {
					t.Errorf("got %q, want %q", got, want)
					return
				}
			}
		}()
	}
	wg.Wait()
}
