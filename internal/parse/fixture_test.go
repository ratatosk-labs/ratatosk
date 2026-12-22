package parse

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var updateKnown = flag.Bool("update-known", false, "rewrite testdata/parse/known_failures.yaml from the current failures")

// fixture mirrors test/arrport.Case.
type fixture struct {
	Method          string     `json:"method"`
	Title           string     `json:"title"`
	Path            string     `json:"path"`
	Direct          bool       `json:"direct"`
	Folder          bool       `json:"folder"`
	Unparsable      *bool      `json:"unparsable"`
	Series          *string    `json:"series"`
	SeriesClean     *string    `json:"series_clean"`
	SeriesNoYear    *string    `json:"series_no_year"`
	Movie           *string    `json:"movie"`
	Year            *int       `json:"year"`
	Seasons         *[]int     `json:"seasons"`
	Episodes        *[]int     `json:"episodes"`
	Absolute        *[]int     `json:"absolute"`
	SpecialAbsolute *[]float64 `json:"special_absolute"`
	AirDate         *string    `json:"air_date"`
	DailyPart       *int       `json:"daily_part"`
	FullSeason      *bool      `json:"full_season"`
	Special         *bool      `json:"special"`
	SplitEpisode    *bool      `json:"split_episode"`
	SeasonExtra     *bool      `json:"season_extra"`
	PartialSeason   *bool      `json:"partial_season"`
	SeasonPart      *int       `json:"season_part"`
	MultiSeason     *bool      `json:"multi_season"`
	Quality         *string    `json:"quality"`
	Version         *int       `json:"version"`
	Repack          *bool      `json:"repack"`
	Group           *string    `json:"group"`
	Languages       []string   `json:"languages"`
	LanguagesExact  bool       `json:"languages_exact"`
	Edition         *string    `json:"edition"`
	TmdbID          *int       `json:"tmdb_id"`
	ImdbID          *string    `json:"imdb_id"`
	Titles          []string   `json:"titles"`
	HardcodedSubs   *string    `json:"hardcoded_subs"`
}

type mismatch struct{ field, want, got string }

func (f fixture) check(kind string) []mismatch {
	var r *Result
	var ok bool
	switch {
	case f.Direct:
		r, ok = Info(kind, f.Title), true
	case f.SeriesClean != nil:
		if w, g := CleanTitle(*f.SeriesClean), CleanTitle(SeriesName(f.Title)); w != g {
			return []mismatch{{"series_clean", w, g}}
		}
		return nil
	case f.Folder:
		r, ok = MovieFolder(f.Title)
	case f.Path != "":
		r, ok = Path(kind, f.Path)
	case kind == "movie":
		r, ok = Movie(f.Title)
	default:
		r, ok = Series(f.Title)
	}
	if f.Unparsable != nil {
		if *f.Unparsable == ok {
			return []mismatch{{"parsable", fmt.Sprint(!*f.Unparsable), fmt.Sprint(ok)}}
		}
		return nil
	}
	if !ok {
		return []mismatch{{"parsable", "true", "false"}}
	}
	var out []mismatch
	cmp := func(field string, want, got any) {
		w, g := fmt.Sprint(want), fmt.Sprint(got)
		if w != g {
			out = append(out, mismatch{field, w, g})
		}
	}
	sorted := func(v []int) []int { v = slices.Clone(v); sort.Ints(v); return v }
	if f.Series != nil {
		cmp("series", *f.Series, r.Title)
	}
	if f.SeriesClean != nil {
		cmp("series_clean", CleanTitle(*f.SeriesClean), CleanTitle(r.Title))
	}
	if f.SeriesNoYear != nil {
		cmp("series_no_year", *f.SeriesNoYear, TitleWithoutYear(r.Title))
	}
	if f.Movie != nil {
		cmp("movie", *f.Movie, r.Title)
	}
	if f.Year != nil {
		cmp("year", *f.Year, r.Year)
	}
	if f.Seasons != nil {
		cmp("seasons", *f.Seasons, r.Seasons)
	}
	if f.Episodes != nil {
		cmp("episodes", sorted(*f.Episodes), sorted(r.Episodes))
	}
	if f.Absolute != nil {
		cmp("absolute", sorted(*f.Absolute), sorted(r.Absolute))
	}
	if f.SpecialAbsolute != nil {
		cmp("special_absolute", *f.SpecialAbsolute, r.SpecialAbsolute)
	}
	for _, b := range []struct {
		name string
		want *bool
		got  bool
	}{
		{"full_season", f.FullSeason, r.FullSeason}, {"special", f.Special, r.Special},
		{"split_episode", f.SplitEpisode, r.SplitEpisode}, {"season_extra", f.SeasonExtra, r.SeasonExtra},
		{"partial_season", f.PartialSeason, r.PartialSeason}, {"multi_season", f.MultiSeason, r.MultiSeason},
		{"repack", f.Repack, r.Quality.Repack},
	} {
		if b.want != nil {
			cmp(b.name, *b.want, b.got)
		}
	}
	if f.AirDate != nil {
		cmp("air_date", *f.AirDate, r.AirDate)
	}
	if f.DailyPart != nil {
		cmp("daily_part", *f.DailyPart, r.DailyPart)
	}
	if f.SeasonPart != nil {
		cmp("season_part", *f.SeasonPart, r.SeasonPart)
	}
	if f.Quality != nil {
		cmp("quality", *f.Quality, r.Quality.Name)
	}
	if f.Version != nil {
		cmp("version", *f.Version, r.Quality.Version)
	}
	if f.Group != nil {
		cmp("group", *f.Group, r.Group)
	}
	if f.Languages != nil {
		if f.LanguagesExact {
			cmp("languages", sortedS(f.Languages), sortedS(r.Languages))
		} else {
			for _, l := range f.Languages {
				if !slices.Contains(r.Languages, l) {
					out = append(out, mismatch{"languages", "contains " + l, fmt.Sprint(r.Languages)})
				}
			}
		}
	}
	if f.Edition != nil {
		cmp("edition", *f.Edition, r.Edition)
	}
	if f.TmdbID != nil {
		cmp("tmdb_id", *f.TmdbID, r.TmdbID)
	}
	if f.ImdbID != nil {
		cmp("imdb_id", *f.ImdbID, r.ImdbID)
	}
	if f.Titles != nil {
		if kind == "movie" {
			cmp("titles", f.Titles, r.Titles)
		} else { // Sonarr asserts BeEquivalentTo
			cmp("titles", sortedS(f.Titles), sortedS(r.Titles))
		}
	}
	if f.HardcodedSubs != nil {
		cmp("hardcoded_subs", *f.HardcodedSubs, r.HardcodedSubs)
	}
	return out
}

func sortedS(v []string) []string { v = slices.Clone(v); sort.Strings(v); return v }

func (f fixture) key(file string) string {
	t := f.Title
	if f.Path != "" {
		t = f.Path
	}
	return file + " " + f.Method + " " + t
}

func loadFixtures(t *testing.T) map[string][]fixture {
	files, _ := filepath.Glob("../../testdata/parse/*/*.yaml")
	if len(files) == 0 {
		t.Fatal("no parser fixtures")
	}
	out := map[string][]fixture{}
	for _, path := range files {
		fh, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(nil, 1<<20)
		rel := filepath.ToSlash(strings.TrimPrefix(path, "../../testdata/parse/"))
		for sc.Scan() {
			line, ok := strings.CutPrefix(sc.Text(), "- ")
			if !ok {
				continue
			}
			var f fixture
			if err := json.Unmarshal([]byte(line), &f); err != nil {
				t.Fatalf("%s: %v", rel, err)
			}
			out[rel] = append(out[rel], f)
		}
		fh.Close()
	}
	return out
}

const knownPath = "../../testdata/parse/known_failures.yaml"

// TestFixtures runs every ported Sonarr/Radarr case. Cases listed in
// known_failures.yaml must fail; one that passes must be removed from the
// list, so the list only shrinks.
func TestFixtures(t *testing.T) {
	known := map[string]string{}
	if data, err := os.ReadFile(knownPath); err == nil {
		if err := yaml.Unmarshal(data, &known); err != nil {
			t.Fatal(err)
		}
	}
	failures := map[string]string{}
	total, failed := 0, map[string]int{}
	for file, cases := range loadFixtures(t) {
		kind := "series"
		if strings.HasPrefix(file, "radarr/") {
			kind = "movie"
		}
		for _, f := range cases {
			total++
			k := f.key(file)
			ms := f.check(kind)
			if len(ms) == 0 {
				if _, ok := known[k]; ok && !*updateKnown {
					t.Errorf("now passes, remove from known_failures.yaml: %s", k)
				}
				continue
			}
			var parts []string
			for _, m := range ms {
				parts = append(parts, fmt.Sprintf("%s: want %s, got %s", m.field, m.want, m.got))
				failed[m.field]++
			}
			failures[k] = strings.Join(parts, "; ")
			if _, ok := known[k]; !ok && !*updateKnown {
				t.Errorf("%s\n    %s", k, failures[k])
			}
		}
	}
	t.Logf("%d/%d cases pass; failures by field: %v", total-len(failures), total, failed)
	if *updateKnown {
		writeKnown(t, failures, known)
	}
}

// writeKnown keeps existing reasons and records new failures with the
// mismatch as the reason.
func writeKnown(t *testing.T, failures, known map[string]string) {
	keys := make([]string, 0, len(failures))
	for k := range failures {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Parser fixture cases expected to fail, with the reason. This list may only shrink.\n")
	b.WriteString("# Key: <file> <method> <title>. Regenerate with: go test ./internal/parse -update-known\n")
	for _, k := range keys {
		reason := known[k]
		if reason == "" {
			reason = failures[k]
		}
		kb, _ := json.Marshal(k)
		rb, _ := json.Marshal(reason)
		fmt.Fprintf(&b, "%s: %s\n", kb, rb)
	}
	if err := os.WriteFile(knownPath, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
