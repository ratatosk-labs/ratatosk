package parse

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dlclark/regexp2/v2"
)

// Port of Sonarr's Parser.ParseTitle / ParsePath.

var (
	sReportTitle          = compile("sonarr/Parser.ReportTitleRegex")
	sRejectHashed         = compile("sonarr/Parser.RejectHashedReleasesRegexes")
	sSeasonFolders        = compile("sonarr/Parser.SeasonFolderRegexes")
	sReversedTitle        = rx("sonarr/Parser.ReversedTitleRegex")
	sNormalize            = replacers("sonarr/Parser.NormalizeRegex")[0]
	sPercent              = rx("sonarr/Parser.PercentRegex")
	sSimpleTitle          = replacers("sonarr/Parser.SimpleTitleRegex")[0]
	sSixDigitAirDate      = rx("sonarr/Parser.SixDigitAirDateRegex")
	sCleanQualityBrackets = rx("sonarr/Parser.CleanQualityBracketsRegex")
	sYearInTitle          = rx("sonarr/Parser.YearInTitleRegex")
	sSeasonFolder         = rx("sonarr/Parser.SeasonFolderRegex")
	sSimpleEpisodeNumber  = rx("sonarr/Parser.SimpleEpisodeNumberRegex")
	sRequestInfo          = rx("sonarr/Parser.RequestInfoRegex")
	sPathPreSub           = replacers("sonarr/ParserCommon.PathPreSubstitutionRegex")
	sTitleComponents      = rx("sonarr/Parser.TitleComponentsRegex")
)

var shortMonths = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}

// now is replaceable in tests; daily air dates are checked against it.
var now = time.Now

// Series parses a release title as a TV release (Sonarr ParseTitle).
func Series(title string) (*Result, bool) {
	r := parseSeries(title)
	return r, r != nil
}

func validateBeforeParsing(a *app, title string, rejects ...[]*regexp2.Regexp) bool {
	lower := strings.ToLower(title)
	if strings.Contains(lower, "password") && strings.Contains(lower, "yenc") {
		return false
	}
	if !hasLetterOrDigit(title) {
		return false
	}
	base := a.removeFileExtension(title)
	for _, list := range rejects {
		for _, re := range list {
			if isMatch(re, base) {
				return false
			}
		}
	}
	return true
}

func parseSeries(title string) *Result {
	a := sonarr
	if !validateBeforeParsing(a, title, sRejectHashed, sSeasonFolders) {
		return nil
	}
	if isMatch(sReversedTitle, title) {
		base := a.removeFileExtension(title)
		title = reverse(base) + title[len(base):]
	}
	releaseTitle := a.removeFileExtension(title)
	releaseTitle = strings.NewReplacer("【", "[", "】", "]").Replace(releaseTitle)
	for _, r := range a.preSub {
		r.tryReplace(&releaseTitle)
	}

	simple := sSimpleTitle.replace(releaseTitle)
	simple = a.websitePrefix.replace(simple)
	simple = a.websitePostfx.replace(simple)
	simple = a.cleanTorrentSuffix.replace(simple)
	simple = cleanQualityBrackets(a, sCleanQualityBrackets, simple)

	if m := match(sSixDigitAirDate, simple); m != nil {
		y, mo, d := group(m, "airyear").String(), group(m, "airmonth").String(), group(m, "airday").String()
		if mo != "00" || d != "00" {
			simple = strings.Replace(simple, group(m, "airdate").String(), fmt.Sprintf("20%s.%s.%s", y, mo, d), -1)
		}
	}

	for _, re := range sReportTitle {
		ms := matches(re, simple)
		if len(ms) == 0 {
			continue
		}
		res, err := seriesFromMatches(ms, releaseTitle)
		if err != nil { // invalid dates and bad numbers end parsing, as upstream
			return nil
		}
		if res == nil {
			continue
		}
		if res.FullSeason && strings.Contains(strings.ToLower(res.releaseTokens), "special") {
			res.FullSeason, res.Special = false, true
		}
		res.Languages = a.parseLanguages(res.releaseTokens)
		res.Quality = a.parseQuality(title)
		res.Group = a.parseReleaseGroup(releaseTitle)
		if g := group(ms[0], "subgroup"); ok(g) && strings.TrimSpace(g.String()) != "" {
			res.Group = g.String()
		}
		return res
	}
	return nil
}

// cleanQualityBrackets removes a trailing [..] block when it names a quality.
func cleanQualityBrackets(a *app, re *regexp2.Regexp, s string) string {
	out, err := re.ReplaceFunc(s, func(m regexp2.Match) string {
		if a.parseQualityName(m.String()).Name != "Unknown" {
			return ""
		}
		return m.String()
	}, -1, -1)
	if err != nil {
		return s
	}
	return out
}

type errInvalidDate struct{ msg string }

func (e errInvalidDate) Error() string { return e.msg }

func seriesFromMatches(ms []*regexp2.Match, releaseTitle string) (*Result, error) {
	m0 := ms[0]
	name := strings.NewReplacer(".", " ", "_", " ").Replace(group(m0, "title").String())
	name = strings.Trim(mustReplace(sRequestInfo, name, ""), " ")
	airYear, _ := strconv.Atoi(group(m0, "airyear").String())
	lastIndex := end(group(m0, "title"))

	var r *Result
	if airYear < 1900 {
		r = &Result{Seasons: []int{0}, Episodes: []int{}, Absolute: []int{}}
		for _, m := range ms {
			eps := group(m, "episode").Captures
			abs := group(m, "absoluteepisode").Captures
			if len(eps) > 0 {
				first, err1 := parseNumber(eps[0].String())
				last, err2 := parseNumber(eps[len(eps)-1].String())
				if err1 != nil || err2 != nil {
					return nil, cmp.Or(err1, err2) // upstream aborts the whole parse
				}
				if first > last {
					return nil, nil
				}
				r.Episodes = seq(first, last)
				lastIndex = max(lastIndex, eps[len(eps)-1].RuneIndex+eps[len(eps)-1].RuneLength)
				if ok(group(m, "special")) {
					r.Special = true
				}
				if ok(group(m, "splitepisode")) {
					r.SplitEpisode = true
				}
			}
			if len(abs) > 0 {
				first, err1 := strconv.ParseFloat(toNumerals(abs[0].String()), 64)
				last, err2 := strconv.ParseFloat(toNumerals(abs[len(abs)-1].String()), 64)
				if err1 != nil || err2 != nil {
					return nil, cmp.Or(err1, err2)
				}
				if first > last {
					return nil, nil
				}
				if first != float64(int(first)) || last != float64(int(last)) {
					if len(abs) != 1 {
						return nil, nil
					}
					r.SpecialAbsolute = []float64{first}
					r.Special = true
					lastIndex = max(lastIndex, abs[0].RuneIndex+abs[0].RuneLength)
				} else {
					r.Absolute = seq(int(first), int(last))
					if ok(group(m, "special")) {
						r.Special = true
					}
					lastIndex = max(lastIndex, abs[len(abs)-1].RuneIndex+abs[len(abs)-1].RuneLength)
				}
			}
			if len(eps) == 0 && len(abs) == 0 {
				if strings.TrimSpace(group(m0, "extras").String()) != "" {
					r.SeasonExtra = true
				}
				if part := strings.TrimSpace(group(m0, "seasonpart").String()); part != "" {
					r.SeasonPart, _ = strconv.Atoi(part)
					r.PartialSeason = true
				} else if ok(group(m0, "special")) {
					r.Special = true
				} else {
					r.FullSeason = true
				}
			}
			if count := group(m0, "episodecount"); len(eps) == 2 && ok(count) && eps[1].String() == count.String() {
				r.Episodes, r.FullSeason = []int{}, true
			}
		}

		var seasons []int
		for _, c := range group(m0, "season").Captures {
			if n, err := strconv.Atoi(c.String()); err == nil {
				seasons = append(seasons, n)
				lastIndex = max(lastIndex, c.RuneIndex+c.RuneLength)
			}
		}
		sort.Ints(seasons)
		seasons = slices.Compact(seasons)
		switch {
		case len(seasons) == 1 || len(seasons) > 2:
			r.Seasons = seasons
		case len(seasons) == 2:
			r.Seasons = seq(seasons[0], seasons[1])
		case len(r.Absolute) == 0 && len(r.Episodes) > 0:
			r.Seasons, r.miniSeries = []int{1}, true
		}
	} else {
		var month, day int
		amb := func(g string) int { n, _ := strconv.Atoi(group(m0, g).String()); return n }
		switch {
		case ok(group(m0, "ambiguousairmonth")) && ok(group(m0, "ambiguousairday")):
			month, day = amb("ambiguousairmonth"), amb("ambiguousairday")
			if day <= 12 && month <= 12 {
				return nil, errInvalidDate{"ambiguous date"}
			}
		case ok(group(m0, "shortairmonth")):
			mo, found := shortMonths[strings.ToLower(group(m0, "shortairmonth").String())]
			if !found {
				return nil, errInvalidDate{"unknown month"}
			}
			month, day = mo, amb("airday")
		default:
			month, day = amb("airmonth"), amb("airday")
		}
		if month > 12 {
			month, day = day, month
		}
		date := time.Date(airYear, time.Month(month), day, 0, 0, 0, 0, time.Local)
		if month < 1 || month > 12 || day < 1 || date.Day() != day {
			return nil, errInvalidDate{"invalid date"}
		}
		today := now()
		if date.After(time.Date(today.Year(), today.Month(), today.Day()+14, 0, 0, 0, 0, time.Local)) {
			return nil, errInvalidDate{"date too far in the future"}
		}
		if date.Year() < 1970 && strings.TrimSpace(group(m0, "titleyear").String()) == "" {
			return nil, errInvalidDate{"date before 1970"}
		}
		for _, g := range []string{"airyear", "airmonth", "airday"} {
			lastIndex = max(lastIndex, end(group(m0, g)))
		}
		r = &Result{Seasons: []int{0}, AirDate: date.Format("2006-01-02")}
		if p := group(m0, "part"); ok(p) {
			r.DailyPart, _ = strconv.Atoi(p.String())
		}
	}

	// Upstream indexes releaseTitle with positions from the simplified title.
	rt := []rune(releaseTitle)
	if lastIndex < len(rt) {
		r.releaseTokens = string(rt[lastIndex:])
	} else {
		r.releaseTokens = releaseTitle
	}
	r.Title = name
	r.ReleaseTitle = releaseTitle
	r.MultiSeason = len(r.Seasons) > 1
	r.TitleWithoutYear, r.Year = titleYear(name)
	if tc := group(match(sTitleComponents, r.TitleWithoutYear), "title"); ok(tc) {
		for _, c := range tc.Captures {
			r.Titles = append(r.Titles, c.String())
		}
	} else if ts := group(m0, "title").Captures; len(ts) > 1 {
		for _, c := range ts {
			r.Titles = append(r.Titles, strings.NewReplacer(".", " ", "_", " ").Replace(c.String()))
		}
	}
	return r, nil
}

// titleYear is GetSeriesTitleInfo's year split.
func titleYear(title string) (string, int) {
	m := match(sYearInTitle, title)
	if m == nil {
		return title, 0
	}
	y, _ := strconv.Atoi(group(m, "year").String())
	return group(m, "title").String(), y
}

func seq(first, last int) []int {
	out := make([]int, 0, last-first+1)
	for n := first; n <= last; n++ {
		out = append(out, n)
	}
	return out
}

func parseNumber(s string) (int, error) {
	if n, err := strconv.Atoi(toNumerals(s)); err == nil {
		return n, nil
	}
	if i := slices.Index(numberWords, strings.ToLower(s)); i >= 0 {
		return i, nil
	}
	return 0, fmt.Errorf("%q isn't a number", s)
}

func mustReplace(re *regexp2.Regexp, s, with string) string {
	out, err := re.Replace(s, with, -1, -1)
	if err != nil {
		return s
	}
	return out
}

// CleanTitle normalises a series title for matching (Sonarr CleanSeriesTitle).
func CleanTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return title
	}
	if _, err := strconv.ParseInt(title, 10, 64); err == nil {
		return title
	}
	title = mustReplace(sPercent, title, "percent")
	return removeDiacritics(strings.ToLower(sNormalize.replace(title)))
}

// TitleWithoutYear strips a trailing year from a series title.
func TitleWithoutYear(title string) string {
	t, _ := titleYear(title)
	return t
}

// seriesPath is Sonarr ParsePath: the file name, helped by its folder.
func seriesPath(p string) *Result {
	dir, file := path.Base(path.Dir(p)), path.Base(p)
	for _, r := range sPathPreSub {
		r.tryReplace(&file)
	}
	res := parseSeries(file)

	if em := match(sSimpleEpisodeNumber, file); em != nil && dir != "." && dir != "/" &&
		(res == nil || res.miniSeries || len(res.Absolute) > 0) {
		if sm := match(sSeasonFolder, dir); sm != nil && ok(group(sm, "season")) {
			eps := group(em, "episode").Captures
			first, _ := parseNumber(eps[0].String())
			last, _ := parseNumber(eps[len(eps)-1].String())
			t := fmt.Sprintf("S%sE%02d", group(sm, "season").String(), first)
			if first != last {
				t += fmt.Sprintf("-E%02d", last)
			}
			if rem := group(em, "remaining"); ok(rem) {
				t += " " + rem.String()
			}
			return parseSeries(t)
		}
	}

	ext := pathExtension(file)
	if n, err := strconv.Atoi(strings.TrimSuffix(file, ext)); res == nil && err == nil {
		res = parseSeries(dir)
		switch {
		case res != nil && slices.Contains(res.Absolute, n):
			res.Absolute = []int{n}
		case res != nil && slices.Contains(res.Episodes, n):
			res.Episodes = []int{n}
		default:
			res = nil
		}
	}
	if res == nil {
		res = parseSeries(dir + " " + file)
	}
	if res == nil {
		res = parseSeries(dir + ext)
	}
	return res
}

// SeriesName is Sonarr ParseSeriesName: the parsed series title, or the
// cleaned input when it does not parse.
func SeriesName(title string) string {
	if r := parseSeries(title); r != nil {
		return r.Title
	}
	return CleanTitle(title)
}

var (
	sAnimeSpecialMarker = rx("sonarr/Parser.AnimeSpecialMarkerRegex")
	sAnimeSeasonMeta    = rx("sonarr/Parser.AnimeSeasonReleaseMetadataRegex")
	sDuplicateSpaces    = rx("sonarr/Parser.DuplicateSpacesRegex")
)

// SeasonTitle is Sonarr ParseSeasonTitle, the fallback when a title does not
// parse: anime season packs named after the season, without numbers. The
// series and season are resolved later from scene mappings.
func SeasonTitle(title string) (*Result, bool) {
	a := sonarr
	releaseTitle := a.removeFileExtension(title)
	if isMatch(sAnimeSpecialMarker, releaseTitle) {
		return nil, false
	}
	name := strings.TrimSpace(mustReplace(sDuplicateSpaces, mustReplace(sAnimeSeasonMeta, releaseTitle, " "), " "))
	if name == "" || strings.ContainsAny(name, "[](){}") {
		return nil, false
	}
	return &Result{
		Title: name, TitleWithoutYear: name, ReleaseTitle: releaseTitle,
		Seasons: []int{}, Episodes: []int{}, Absolute: []int{}, FullSeason: true, IsSeasonTitle: true,
		Languages: a.parseLanguages(releaseTitle),
		Quality:   a.parseQuality(title),
		Group:     a.parseReleaseGroup(releaseTitle),
	}, true
}

var (
	sSpecialEpisodeTitle = compile("sonarr/Parser.SpecialEpisodeTitleRegex")
	sPart                = rx("sonarr/Parser.PartRegex")
	sPunctuation         = rx("sonarr/Parser.PunctuationRegex")
)

// SimplifyTitle is Sonarr Parser.SimplifyTitle (scene mapping filter regexes
// match against it).
func SimplifyTitle(title string) string {
	a := sonarr
	if !validateBeforeParsing(a, title, sRejectHashed, sSeasonFolders) {
		return title
	}
	if isMatch(sReversedTitle, title) {
		base := a.removeFileExtension(title)
		title = reverse(base) + title[len(base):]
	}
	title = a.websitePrefix.replace(title)
	title = a.websitePostfx.replace(title)
	return a.cleanTorrentSuffix.replace(title)
}

// NormalizeEpisodeTitle is Sonarr Parser.NormalizeEpisodeTitle.
func NormalizeEpisodeTitle(title string) string {
	for _, re := range sSpecialEpisodeTitle {
		if m := match(re, title); m != nil {
			title = group(m, "episodetitle").String()
			break
		}
	}
	title = mustReplace(sPart, title, "")
	title = mustReplace(sPunctuation, title, " ")
	title = mustReplace(sDuplicateSpaces, title, " ")
	return strings.ToLower(strings.TrimSpace(title))
}

// IsSceneTitle is Sonarr SceneChecker.IsSceneTitle: a dotted name without
// spaces that parses with a series title, a release group and a known quality.
func IsSceneTitle(title string) bool {
	if !strings.Contains(title, ".") || strings.Contains(title, " ") {
		return false
	}
	r := parseSeries(title)
	return r != nil && r.Group != "" && r.Quality.Name != "Unknown" && strings.TrimSpace(r.Title) != ""
}

// BareNumber reads a file name that is only an episode number, as "E213.mkv",
// "07.mkv" or "e05 - Title.mkv" (Sonarr's SimpleEpisodeNumberRegex, one
// episode). Season packs from some groups name their files so; the importer
// places the number with the folder's season or the grab (SPEC §8 import).
func BareNumber(file string) (int, bool) {
	m := match(sSimpleEpisodeNumber, file)
	if m == nil {
		return 0, false
	}
	eps := group(m, "episode").Captures
	first, err := parseNumber(eps[0].String())
	if err != nil || len(eps) > 1 && eps[len(eps)-1].String() != eps[0].String() {
		return 0, false
	}
	return first, true
}
