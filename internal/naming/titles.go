package naming

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dlclark/regexp2/v2"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

var (
	scenifyRemove = regexp2.MustCompile(`(?<=\s)(,|<|>|\/|\\|;|:|'|"|\||`+"`"+`|’|~|!|\?|@|$|%|^|\*|-|_|=){1}(?=\s)|('|`+"`"+`|’|:|\?|,)(?=(?:(?:s|m|t|ve|ll|d|re)\s)|\s|$)|(\(|\)|\[|\]|\{|\})`,
		regexp2.IgnoreCase)
	titlePrefixRe = regexp2.MustCompile(`^(The|An|A) (.*?)((?: *\([^)]+\))*)$`, regexp2.IgnoreCase)
	yearRe        = regexp.MustCompile(`\(\d{4}\)$`)
	multiPartRe   = regexp.MustCompile(`(?i)(?:\:?\s?(?:\(\d+\)|(Part|Pt\.?)\s?\d+))$`)
)

// CleanTitle is FileNameBuilder.CleanTitle: "&" as "and", "/" as a space,
// scene-unfriendly punctuation and diacritics removed.
func CleanTitle(s string) string {
	s = strings.ReplaceAll(s, "&", "and")
	s = strings.ReplaceAll(s, "/", " ")
	s, _ = scenifyRemove.Replace(s, "", -1, -1)
	return removeDiacritics(s)
}

func removeDiacritics(s string) string {
	out, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), s)
	if err != nil {
		return s
	}
	return out
}

func titleThe(s string) string {
	out, _ := titlePrefixRe.Replace(s, "$2, $1$3", -1, -1)
	return out
}

func cleanTitleThe(s string) string {
	if m, _ := titlePrefixRe.FindStringMatch(s); m != nil {
		g := m.Groups()
		return strings.TrimSpace(CleanTitle(g[2].String())) + ", " + g[1].String() + CleanTitle(g[3].String())
	}
	return CleanTitle(s)
}

func titleYear(s string, year int) string {
	if year == 0 || yearRe.MatchString(s) {
		return s
	}
	return s + " (" + strconv.Itoa(year) + ")"
}

func cleanTitleTheYear(s string, year int) string {
	if year == 0 {
		return cleanTitleThe(s)
	}
	if loc := yearRe.FindStringIndex(s); loc != nil {
		return cleanTitleThe(strings.TrimSpace(s[:loc[0]])) + " " + s[loc[0]+1:loc[1]-1]
	}
	return cleanTitleThe(s) + " " + strconv.Itoa(year)
}

func titleWithoutYear(s string) string { return yearRe.ReplaceAllString(s, "") }

func firstCharacter(s string) string {
	r := []rune(s)
	for i := 0; i < 2 && i < len(r); i++ {
		if unicode.IsLetter(r[i]) || unicode.IsDigit(r[i]) {
			return removeDiacritics(strings.ToUpper(string(r[i])))
		}
	}
	return "_"
}

// truncate cuts a title to the length a ":N" format gives (from the end
// for a negative N), marking the cut with an ellipsis.
func truncate(s, format string) string {
	n, _ := strconv.Atoi(format)
	r := []rune(s)
	if strings.TrimSpace(s) == "" || n == 0 || len(r) <= abs(n) {
		return s
	}
	if n < 0 {
		return ellipsis + strings.TrimLeft(string(r[len(r)-(-n-3):]), " .")
	}
	return strings.TrimRight(string(r[:n-3]), " .") + ellipsis
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func episodeTitles(eps []Episode) []string {
	trim := func(s string) string { return strings.TrimRight(s, " .?") }
	if len(eps) == 1 {
		return []string{trim(eps[0].Title)}
	}
	var titles, raw []string
	for _, e := range eps {
		t := trim(e.Title)
		raw = appendNew(raw, t)
		titles = appendNew(titles, strings.TrimSpace(multiPartRe.ReplaceAllString(t, "")))
	}
	if !slices.ContainsFunc(titles, func(t string) bool { return strings.TrimSpace(t) != "" }) {
		return raw
	}
	return titles
}

func appendNew(ss []string, s string) []string {
	if slices.Contains(ss, s) {
		return ss
	}
	return append(ss, s)
}

// episodeTitle joins titles with " + " (" and " for clean titles), cut to
// max bytes or a shorter ":N" format, as Sonarr's GetEpisodeTitle.
func episodeTitle(titles []string, sep string, max int, format string) string {
	if len(titles) == 0 {
		return ""
	}
	if n, _ := strconv.Atoi(format); n > 0 {
		max = min(max, n)
	}
	joined := strings.Join(titles, " "+sep+" ")
	if len(joined) <= max {
		return joined
	}
	first, last := titles[0], titles[len(titles)-1]
	if len(titles) >= 2 && len(first)+len(last)+3 <= max {
		return strings.TrimRight(first, " .") + ellipsis + last
	}
	if len(titles) > 1 && len(first)+3 <= max {
		return strings.TrimRight(first, " .") + ellipsis
	}
	if len(titles) == 1 && len(first) <= max {
		return first
	}
	cut := max - 3
	for cut > 0 && cut < len(first) && first[cut]&0xC0 == 0x80 {
		cut--
	}
	if cut <= 0 {
		return ""
	}
	return strings.TrimRight(first[:min(cut, len(first))], " .") + ellipsis
}
