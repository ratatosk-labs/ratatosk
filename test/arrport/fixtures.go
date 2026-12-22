// portFixtures ports Sonarr/Radarr parser test cases into
// testdata/parse/{sonarr,radarr}/*.yaml (one JSON object per line).
//
//	go run ./test/arrport fixtures -src DIR -sonarr-sha SHA -radarr-sha SHA -out testdata/parse
//
// DIR holds sonarr/ and radarr/ with the upstream ParserTests/*.cs fixtures
// and each app's Qualities/Quality.cs as Quality.cs (see `just port-fixtures`).
// Methods without a mapping below are listed in the generated README.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Case is one expectation. Unset fields are not checked.
type Case struct {
	Method          string     `json:"method"`
	Title           string     `json:"title"`
	Path            string     `json:"path,omitempty"`   // parse as a file path instead
	Direct          bool       `json:"direct,omitempty"` // upstream calls the quality/group/language parser directly
	Folder          bool       `json:"folder,omitempty"` // Radarr parses it as a folder name (isDir)
	Unparsable      *bool      `json:"unparsable,omitempty"`
	Series          *string    `json:"series,omitempty"`
	SeriesClean     *string    `json:"series_clean,omitempty"`
	SeriesNoYear    *string    `json:"series_no_year,omitempty"`
	Movie           *string    `json:"movie,omitempty"`
	Year            *int       `json:"year,omitempty"`
	Seasons         *[]int     `json:"seasons,omitempty"`
	Episodes        *[]int     `json:"episodes,omitempty"`
	Absolute        *[]int     `json:"absolute,omitempty"`
	SpecialAbsolute *[]float64 `json:"special_absolute,omitempty"`
	AirDate         *string    `json:"air_date,omitempty"`
	DailyPart       *int       `json:"daily_part,omitempty"`
	FullSeason      *bool      `json:"full_season,omitempty"`
	Special         *bool      `json:"special,omitempty"`
	SplitEpisode    *bool      `json:"split_episode,omitempty"`
	SeasonExtra     *bool      `json:"season_extra,omitempty"`
	PartialSeason   *bool      `json:"partial_season,omitempty"`
	SeasonPart      *int       `json:"season_part,omitempty"`
	MultiSeason     *bool      `json:"multi_season,omitempty"`
	Quality         *string    `json:"quality,omitempty"`
	Version         *int       `json:"version,omitempty"`
	Repack          *bool      `json:"repack,omitempty"`
	Group           *string    `json:"group,omitempty"` // "" = no group
	Languages       []string   `json:"languages,omitempty"`
	LanguagesExact  bool       `json:"languages_exact,omitempty"`
	Edition         *string    `json:"edition,omitempty"`
	TmdbID          *int       `json:"tmdb_id,omitempty"`
	ImdbID          *string    `json:"imdb_id,omitempty"`
	Titles          []string   `json:"titles,omitempty"` // Sonarr AllTitles / Radarr MovieTitles
	HardcodedSubs   *string    `json:"hardcoded_subs,omitempty"`
}

func p[T any](v T) *T { return &v }

// args gives typed access to one [TestCase] by parameter name.
type args map[string]any

func (a args) s(k string) string { v, _ := a[k].(string); return v }
func (a args) i(k string) int {
	switch v := a[k].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return 0
}
func (a args) f(k string) float64 {
	switch v := a[k].(type) {
	case int:
		return float64(v)
	case float64:
		return v
	}
	return 0
}
func (a args) b(k string) bool { v, _ := a[k].(bool); return v }
func (a args) ints(k string) []int {
	var out []int
	for _, v := range a[k].([]any) {
		out = append(out, v.(int))
	}
	return out
}
func (a args) strs(k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, x := range v {
			out = append(out, x.(string))
		}
	case string:
		out = append(out, v)
	}
	return out
}

type mapper func(a args, c *Case)

func ep(a args, c *Case, season int, eps []int) {
	c.Series, c.Seasons, c.Episodes = p(a.s("title")), &[]int{season}, &eps
	c.Absolute, c.FullSeason = &[]int{}, p(false)
}

func standard(extra func(*Case)) mapper {
	return func(a args, c *Case) {
		ep(a, c, a.i("seasonNumber"), []int{a.i("episodeNumber")})
		if extra != nil {
			extra(c)
		}
	}
}

func group(field string) mapper {
	return func(a args, c *Case) { c.Group = p(a.s(field)) }
}

func noGroup(a args, c *Case) { c.Group = p("") }

func unparsable(a args, c *Case) { c.Unparsable = p(true) }

func daily(a args, c *Case) {
	c.Series = p(a.s("title"))
	c.AirDate = p(fmt.Sprintf("%04d-%02d-%02d", a.i("year"), a.i("month"), a.i("day")))
	c.Episodes, c.Absolute, c.FullSeason = &[]int{}, &[]int{}, p(false)
}

func fullSeason(extra func(*Case)) mapper {
	return func(a args, c *Case) {
		c.Series, c.Seasons = p(a.s("title")), &[]int{a.i("season")}
		c.Episodes, c.Absolute, c.FullSeason = &[]int{}, &[]int{}, p(true)
		if extra != nil {
			extra(c)
		}
	}
}

func anime(absField string) mapper {
	return func(a args, c *Case) {
		c.Series, c.FullSeason = p(a.s("title")), p(false)
		if _, ok := a[absField].([]any); ok {
			c.Absolute = p(a.ints(absField))
		} else {
			c.Absolute = &[]int{a.i(absField)}
		}
		if g := a.s("subgroup"); g != "" {
			c.Group = p(g)
		}
	}
}

// The first argument of every case becomes Case.Title (or Path).
var mappings = map[string]map[string]mapper{
	"sonarr/SingleEpisodeParserFixture": {
		"should_parse_single_episode":               standard(nil),
		"should_parse_japanese_variety_show_format": standard(nil),
		"should_parse_decimal_number_as_special":    standard(func(c *Case) { c.Special = p(true) }),
		"should_parse_split_episode":                standard(func(c *Case) { c.SplitEpisode = p(true) }),
	},
	"sonarr/MultiEpisodeParserFixture": {
		"should_parse_multiple_episodes": func(a args, c *Case) { ep(a, c, a.i("season"), a.ints("episodes")) },
	},
	"sonarr/AbsoluteEpisodeNumberParserFixture": {
		"should_parse_absolute_numbers": func(a args, c *Case) {
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &[]int{a.i("absoluteEpisodeNumber")}, p(false)
			c.Seasons, c.Episodes = &[]int{a.i("seasonNumber")}, &[]int{}
			if e := a.i("episodeNumber"); e != 0 {
				c.Episodes = &[]int{e}
			}
		},
		"should_parse_absolute_specials": func(a args, c *Case) {
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &[]int{a.i("absoluteEpisodeNumber")}, p(false)
			c.Seasons, c.Episodes, c.Special = &[]int{0}, &[]int{}, p(true)
		},
		"should_parse_absolute_specials_without_absolute_number": func(a args, c *Case) {
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &[]int{}, p(false)
			c.Seasons, c.Episodes, c.Special = &[]int{0}, &[]int{}, p(true)
		},
		"should_parse_multi_episode_absolute_numbers": func(a args, c *Case) {
			var abs []int
			for n := a.i("firstAbsoluteEpisodeNumber"); n <= a.i("lastAbsoluteEpisodeNumber"); n++ {
				abs = append(abs, n)
			}
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &abs, p(false)
		},
		"should_parse_anime_season_packs": func(a args, c *Case) {
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &[]int{}, p(true)
			c.Seasons = &[]int{a.i("seasonNumber")}
		},
		"should_handle_anime_recap_numbering": func(a args, c *Case) {
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &[]int{}, p(false)
			c.SpecialAbsolute = &[]float64{a.f("specialEpisodeNumber")}
		},
		"should_handle_ambiguously_named_anime_files_in_batch_release": func(a args, c *Case) {
			c.Path = a.s("releaseName") + "/" + a.s("filename")
			c.Series, c.Absolute, c.FullSeason = p(a.s("title")), &[]int{a.i("absoluteEpisodeNumber")}, p(false)
			c.Seasons, c.Episodes = &[]int{0}, &[]int{}
		},
		"should_parse_absolute_followed_by_standard_as_standard": func(a args, c *Case) {
			ep(a, c, a.i("seasonNumber"), []int{a.i("episodeNumber")})
			c.SpecialAbsolute = &[]float64{a.f("specialEpisodeNumber")}
		},
	},
	"sonarr/SeasonParserFixture": {
		"should_parse_full_season_release": fullSeason(nil),
		"should_parse_season_extras":       fullSeason(func(c *Case) { c.SeasonExtra = p(true) }),
		"should_parse_season_subpack":      fullSeason(func(c *Case) { c.SeasonExtra = p(true) }),
		"should_parse_partial_season_release": func(a args, c *Case) {
			c.Series, c.Seasons = p(a.s("title")), &[]int{a.i("season")}
			c.Episodes, c.Absolute, c.FullSeason = &[]int{}, &[]int{}, p(false)
			c.PartialSeason, c.SeasonPart = p(true), p(a.i("seasonPart"))
		},
		"should_parse_multi_season_release": func(a args, c *Case) {
			c.Series, c.Seasons = p(a.s("title")), p(a.ints("expectedSeasons"))
			c.Episodes, c.Absolute, c.FullSeason = &[]int{}, &[]int{}, p(true)
			c.PartialSeason, c.MultiSeason = p(false), p(true)
		},
		"should_not_be_multi_season_for_a_single_season_release": func(a args, c *Case) {
			c.MultiSeason, c.Seasons = p(false), &[]int{a.i("season")}
		},
	},
	"sonarr/MiniSeriesEpisodeParserFixture": {
		"should_parse_mini_series_episode":   func(a args, c *Case) { ep(a, c, 1, []int{a.i("episodeNumber")}) },
		"should_parse_korean_series_episode": func(a args, c *Case) { ep(a, c, 1, []int{a.i("episodeNumber")}) },
	},
	"sonarr/DailyEpisodeParserFixture": {
		"should_parse_daily_episode":                          daily,
		"should_parse_daily_episode_using_short_month_format": daily,
		"should_parse_daily_episode_with_multiple_parts":      func(a args, c *Case) { daily(a, c); c.DailyPart = p(a.i("part")) },
		"should_not_parse_ambiguous_daily_episode":            unparsable,
	},
	"sonarr/AnimeVersionFixture": {
		"should_be_able_to_parse_repack": func(a args, c *Case) { c.Version = p(a.i("version")) },
	},
	"sonarr/CrapParserFixture": {
		"should_not_parse_crap":                             unparsable,
		"should_not_parse_file_name_without_proper_spacing": unparsable,
		"should_not_parse_invalid_release_name":             unparsable,
		"should_not_parse_special_with_part_number":         unparsable,
		"should_parse_unknown_formats_without_error":        func(a args, c *Case) { c.Unparsable = p(false) },
	},
	"sonarr/ParserFixture": {
		"should_parse_series_name": func(a args, c *Case) { c.SeriesClean = p(a.s("title")) },
		"should_parse_series_title_info": func(a args, c *Case) {
			c.SeriesNoYear, c.Year = p(a.s("titleWithoutYear")), p(a.i("year"))
		},
		"should_remove_request_info_from_title": func(a args, c *Case) { c.Series = p(a.s("title")) },
		"should_parse_multiple_series_titles":   func(a args, c *Case) { c.Titles = a.strs("titles") },
		"should_parse_language_after_parsing_title": func(a args, c *Case) {
			c.Languages, c.LanguagesExact = []string{a.s("expectedLanguage")}, true
		},
	},
	"sonarr/UnicodeReleaseParserFixture": {
		"should_parse_chinese_anime_releases":                anime("absoluteEpisodeNumber"),
		"should_parse_chinese_anime_season_episode_releases": anime("absoluteEpisodeNumber"),
		"should_parse_unbracketed_chinese_anime_releases":    anime("absoluteEpisodeNumber"),
		"should_parse_chinese_multiepisode_releases":         anime("absoluteEpisodeNumbers"),
		"should_parse_false_positive_chinese_anime_releases": anime("absoluteEpisodeNumber"),
		"should_parse_unicode_digits":                        anime("absoluteEpisodeNumber"),
		"should_parse_gm_team_releases_and_files": func(a args, c *Case) {
			anime("absoluteEpisodeNumber")(a, c)
			c.Group = p("GM-Team")
		},
		"should_parse_full_season_releases": func(a args, c *Case) {
			fullSeason(nil)(a, c)
			c.Group = p(a.s("releaseGroup"))
		},
		"should_parse_multi_episode_release": func(a args, c *Case) {
			ep(a, c, a.i("season"), a.ints("episodes"))
			c.Group = p(a.s("releaseGroup"))
		},
	},
	"sonarr/ReleaseGroupParserFixture": releaseGroups,
	"radarr/ReleaseGroupParserFixture": releaseGroups,
	"sonarr/QualityParserFixture": {
		"should_be_able_to_parse_repack": func(a args, c *Case) {
			c.Version, c.Repack = p(a.i("version")), p(a.b("isRepack"))
		},
		"should_be_able_to_parse_anime_version": func(a args, c *Case) { c.Version = p(a.i("version")) },
	},
	"radarr/QualityParserFixture": {
		"should_be_able_to_parse_repack": func(a args, c *Case) {
			c.Version, c.Repack = p(a.i("version")), p(a.b("isRepack"))
		},
	},
	"radarr/AnimeVersionFixture": {
		"should_be_able_to_parse_repack": func(a args, c *Case) { c.Version = p(a.i("version")) },
	},
	"radarr/CrapParserFixture": {
		"should_not_parse_crap":                             unparsable,
		"should_not_parse_file_name_without_proper_spacing": unparsable,
		"should_not_parse_invalid_release_name":             unparsable,
	},
	"radarr/EditionParserFixture": {
		"should_parse_edition":     func(a args, c *Case) { c.Edition = p(a.s("edition")) },
		"should_not_parse_edition": func(a args, c *Case) { c.Edition = p("") },
	},
	"radarr/ParserFixture": {
		"should_parse_movie_title":       func(a args, c *Case) { c.Movie = p(a.s("title")) },
		"should_parse_movie_folder_name": func(a args, c *Case) { c.Movie = p(a.s("title")) },
		"should_parse_anime_movie_title": func(a args, c *Case) {
			c.Movie, c.Group, c.Year = p(a.s("title")), p(a.s("releaseGroup")), p(a.i("year"))
		},
		"should_parse_anime_movie_title_without_year": func(a args, c *Case) {
			c.Movie, c.Group = p(a.s("title")), p(a.s("releaseGroup"))
		},
		"should_parse_german_movie": func(a args, c *Case) {
			c.Movie, c.Edition, c.Year = p(a.s("title")), p(a.s("edition")), p(a.i("year"))
		},
		"should_parse_movie_year":    func(a args, c *Case) { c.Year = p(a.i("year")) },
		"should_parse_tmdb_id":       func(a args, c *Case) { c.TmdbID = p(a.i("tmdbId")) },
		"should_parse_imdb_in_title": func(a args, c *Case) { c.ImdbID = p(a.s("imdb")) },
		"should_not_parse_wrong_language_in_title": func(a args, c *Case) {
			c.Languages, c.LanguagesExact = []string{"Unknown"}, true
		},
		"should_parse_movie_alternative_titles": func(a args, c *Case) { c.Titles = a.strs("parsedTitles") },
		"should_parse_hardcoded_subs":           func(a args, c *Case) { c.HardcodedSubs = p(a.s("sub")) },
	},
}

var releaseGroups = map[string]mapper{
	"should_parse_release_group":                      group("expected"),
	"should_parse_exception_release_group":            group("expected"),
	"should_not_include_extension_in_release_group":   group("expected"),
	"should_not_include_language_in_release_group":    group("expected"),
	"should_not_include_repost_in_release_group":      group("expected"),
	"should_not_include_bad_suffix_in_release_group":  group("expected"),
	"should_parse_anime_release_groups":               group("expected"),
	"should_not_parse_anime_hash_as_release_group":    noGroup,
	"should_not_parse_episode_title_as_release_group": noGroup,
}

var (
	sonarrQualityRe = regexp.MustCompile(`ParseAndVerifyQuality\(title, Quality\.(\w+), (proper|true|false)\)`)
	radarrQualityRe = regexp.MustCompile(`ParseAndVerifyQuality\(title, QualitySource\.(\w+), (proper|true|false), Resolution\.(\w+)(?:, Modifier\.(\w+))?\)`)
	langContainRe   = regexp.MustCompile(`\.Should\(\)\.Contain\(Language\.(\w+)\)`)
	langFirstRe     = regexp.MustCompile(`\.First\(\)\.Id\.Should\(\)\.Be\(Language\.(\w+)\.Id\)`)
	langEquivRe     = regexp.MustCompile(`\.Should\(\)\.BeEquivalentTo\(new\[\] \{([^}]*)\}\)`)
	langCountRe     = regexp.MustCompile(`Languages\.Count\.Should\(\)\.Be\((\d+)\)`)
	langParseRe     = regexp.MustCompile(`ParseLanguages\(postTitle\)|ParseTitle\(postTitle\)|ParseMovieTitle\(postTitle(, true)?\)`)
	directRe        = regexp.MustCompile(`LanguageParser\.ParseLanguages\(|QualityParser\.ParseQuality\(|ReleaseGroupParser\.ParseReleaseGroup\(|ParseAndVerifyQuality\(`)
	qualityDefRe    = regexp.MustCompile(`public static Quality (\w+)\s*(?:=>|\{\s*get\s*\{\s*return)\s*new Quality\((\d+),\s*"([^"]+)",\s*QualitySource\.(\w+),\s*(\d+)(?:,\s*Modifier\.(\w+))?`)
)

type qdef struct {
	name, source, modifier string
	res                    int
}

func loadQualities(path string) (byMember map[string]qdef, all []qdef) {
	src, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	byMember = map[string]qdef{}
	for _, m := range qualityDefRe.FindAllStringSubmatch(string(src), -1) {
		var res int
		fmt.Sscan(m[5], &res)
		d := qdef{name: m[3], source: m[4], res: res, modifier: m[6]}
		byMember[m[1]] = d
		all = append(all, d)
	}
	return byMember, all
}

// radarrQuality maps the attributes a Radarr test asserts to a quality name.
func radarrQuality(all []qdef, source, res, modifier string) (string, error) {
	var r int
	fmt.Sscanf(res, "R%dp", &r)
	if modifier == "NONE" {
		modifier = ""
	}
	var cands []qdef
	for _, d := range all {
		if d.source == source && d.modifier == modifier {
			cands = append(cands, d)
		}
	}
	if len(cands) == 1 {
		return cands[0].name, nil
	}
	for _, d := range cands {
		if d.res == r {
			return d.name, nil
		}
	}
	return "", fmt.Errorf("no Radarr quality for %s/%s/%s", source, res, modifier)
}

type report struct {
	file    string
	ported  map[string]int
	skipped map[string]int
}

func portFixtures(argv []string) {
	fs := flag.NewFlagSet("fixtures", flag.ExitOnError)
	src := fs.String("src", "", "directory with sonarr/ and radarr/ fixture sources")
	out := fs.String("out", "testdata/parse", "output directory")
	shas := map[string]*string{
		"sonarr": fs.String("sonarr-sha", "", "Sonarr commit the sources come from"),
		"radarr": fs.String("radarr-sha", "", "Radarr commit the sources come from"),
	}
	fs.Parse(argv)

	var reports []report
	for _, app := range []string{"sonarr", "radarr"} {
		members, all := loadQualities(filepath.Join(*src, app, "Quality.cs"))
		files, _ := filepath.Glob(filepath.Join(*src, app, "*Fixture.cs"))
		if err := os.MkdirAll(filepath.Join(*out, app), 0o755); err != nil {
			log.Fatal(err)
		}
		for _, f := range files {
			base := strings.TrimSuffix(filepath.Base(f), ".cs")
			data, err := os.ReadFile(f)
			if err != nil {
				log.Fatal(err)
			}
			methods, err := parseFixture(string(data))
			if err != nil {
				log.Fatalf("%s: %v", f, err)
			}
			rep := report{file: app + "/" + base, ported: map[string]int{}, skipped: map[string]int{}}
			var cases []Case
			for _, m := range methods {
				if len(m.Cases) == 0 {
					continue
				}
				mp := mappings[app+"/"+base][m.Name]
				if mp == nil {
					mp = bodyMapper(app, m, members, all)
				}
				if mp == nil {
					rep.skipped[m.Name] += len(m.Cases)
					continue
				}
				for _, raw := range m.Cases {
					a := args{}
					for i, v := range raw {
						if i < len(m.Params) {
							a[m.Params[i]] = v
						}
					}
					if n := len(m.Params); n > 0 && len(raw) > n { // params T[] rest
						a[m.Params[n-1]] = raw[n-1:]
					}
					title, _ := raw[0].(string)
					c := Case{Method: m.Name, Title: title, Direct: directRe.MatchString(m.Body), Folder: strings.Contains(m.Body, "ParseMovieTitle(postTitle, true)")}
					mp(a, &c)
					if c.Path != "" {
						c.Title = ""
					}
					cases = append(cases, c)
				}
				rep.ported[m.Name] += len(m.Cases)
			}
			reports = append(reports, rep)
			if len(cases) > 0 {
				writeCases(filepath.Join(*out, app, snake(strings.TrimSuffix(base, "Fixture"))+".yaml"), app, base, *shas[app], cases)
			}
		}
	}
	writeReadme(filepath.Join(*out, "README.md"), reports, shas)
}

// bodyMapper handles families recognised from the method body: quality
// and language assertions.
func bodyMapper(app string, m method, members map[string]qdef, all []qdef) mapper {
	if len(m.Params) <= 2 && (len(m.Params) == 1 || m.Params[1] == "proper") {
		if q := sonarrQualityRe.FindStringSubmatch(m.Body); app == "sonarr" && q != nil {
			name := members[q[1]].name
			return func(a args, c *Case) {
				c.Quality, c.Version = p(name), p(version(q[2], a))
			}
		}
		if q := radarrQualityRe.FindStringSubmatch(m.Body); app == "radarr" && q != nil {
			name, err := radarrQuality(all, q[1], q[3], q[4])
			if err != nil {
				log.Printf("%s: %v", m.Name, err)
				return nil
			}
			return func(a args, c *Case) {
				c.Quality, c.Version = p(name), p(version(q[2], a))
			}
		}
	}
	if len(m.Params) == 1 && langParseRe.MatchString(m.Body) {
		var langs []string
		exact := false
		for _, l := range langContainRe.FindAllStringSubmatch(m.Body, -1) {
			langs = append(langs, l[1])
		}
		if f := langFirstRe.FindStringSubmatch(m.Body); f != nil {
			langs = append(langs, f[1])
		}
		if e := langEquivRe.FindStringSubmatch(m.Body); e != nil {
			for _, l := range strings.Split(e[1], ",") {
				langs = append(langs, strings.TrimPrefix(strings.TrimSpace(l), "Language."))
			}
			exact = true
		}
		if n := langCountRe.FindStringSubmatch(m.Body); n != nil && n[1] == fmt.Sprint(len(langs)) {
			exact = true
		}
		if len(langs) > 0 {
			return func(a args, c *Case) { c.Languages, c.LanguagesExact = langs, exact }
		}
	}
	if len(m.Params) == 2 && strings.Contains(m.Body, "l.Name == languageName") {
		return func(a args, c *Case) { c.Languages = []string{a.s("languageName")} }
	}
	return nil
}

func version(arg string, a args) int {
	if arg == "true" || (arg == "proper" && a.b("proper")) {
		return 2
	}
	return 1
}

func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func writeCases(path, app, base, sha string, cases []Case) {
	repo := map[string]string{"sonarr": "Sonarr/Sonarr", "radarr": "Radarr/Radarr"}[app]
	var b strings.Builder
	fmt.Fprintf(&b, "# Ported from https://github.com/%s/blob/%s/src/NzbDrone.Core.Test/ParserTests/%s.cs\n", repo, sha, base)
	b.WriteString("# Generated by `just port-fixtures`. Do not edit; record failures in ../known_failures.yaml.\n")
	for _, c := range cases {
		j, err := json.Marshal(c)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Fprintf(&b, "- %s\n", j)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
}

func writeReadme(path string, reports []report, shas map[string]*string) {
	var b strings.Builder
	b.WriteString("# Parser fixtures\n\nGenerated by `just port-fixtures` from Sonarr ")
	fmt.Fprintf(&b, "`%s` and Radarr `%s`.\n\n", *shas["sonarr"], *shas["radarr"])
	b.WriteString("Each line of `sonarr/*.yaml` (parsed as a series) and `radarr/*.yaml` (parsed as a movie)\n")
	b.WriteString("is one upstream test case; only the fields it sets are checked.\n")
	b.WriteString("Expected failures live in `known_failures.yaml`, which may only shrink.\n\n")
	b.WriteString("| Fixture | Ported | Not ported (no mapping in test/arrport) |\n|---|---|---|\n")
	sort.Slice(reports, func(i, j int) bool { return reports[i].file < reports[j].file })
	for _, r := range reports {
		var ported, skipped int
		var names []string
		for _, n := range r.ported {
			ported += n
		}
		for m, n := range r.skipped {
			skipped += n
			names = append(names, fmt.Sprintf("%s (%d)", m, n))
		}
		if ported+skipped == 0 {
			continue
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "| %s | %d | %s |\n", r.file, ported, strings.Join(names, ", "))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		log.Fatal(err)
	}
}
