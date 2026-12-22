package parse

import (
	"path"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2/v2"
)

// Port of Radarr's Parser.ParseMovieTitle / ParseMoviePath.

var (
	mReportEdition        = rx("radarr/Parser.ReportEditionRegex")
	mReportTitle          = compile("radarr/Parser.ReportMovieTitleRegex")
	mReportTitleFolder    = compile("radarr/Parser.ReportMovieTitleFolderRegex")
	mRejectHashed         = compile("radarr/Parser.RejectHashedReleasesRegex")
	mReversedTitle        = rx("radarr/Parser.ReversedTitleRegex")
	mNormalizeAlternative = rx("radarr/Parser.NormalizeAlternativeTitleRegex")
	mImdbID               = rx("radarr/Parser.ReportImdbId")
	mTmdbID               = rx("radarr/Parser.ReportTmdbId")
	mSimpleTitle          = replacers("radarr/Parser.SimpleTitleRegex")[0]
	mSimpleReleaseTitle   = rx("radarr/Parser.SimpleReleaseTitleRegex")
	mCleanQualityBrackets = rx("radarr/Parser.CleanQualityBracketsRegex")
	mRequestInfo          = rx("radarr/Parser.RequestInfoRegex")
	mAlternativeTitle     = rx("radarr/Parser.AlternativeTitleRegex")
	mBracketedAlternative = rx("radarr/Parser.BracketedAlternativeTitleRegex")
	mHardcodedSubs        = rx("radarr/Parser.HardcodedSubsRegex")
)

// Movie parses a release title as a movie release (Radarr ParseMovieTitle).
func Movie(title string) (*Result, bool) {
	r := parseMovie(title, false)
	return r, r != nil
}

// MovieFolder parses a movie folder name (Radarr ParseMovieTitle with isDir).
func MovieFolder(name string) (*Result, bool) {
	r := parseMovie(name, true)
	return r, r != nil
}

func parseMovie(title string, isDir bool) *Result {
	a := radarr
	if !validateBeforeParsing(a, title, mRejectHashed) {
		return nil
	}
	if isMatch(mReversedTitle, title) {
		// Radarr interpolates the reversed char[] itself, yielding its type
		// name; kept for fidelity.
		base := a.removeFileExtension(title)
		title = "System.Char[]" + title[len(base):]
	}
	releaseTitle := strings.Trim(a.removeFileExtension(title), "-_")
	releaseTitle = strings.NewReplacer("【", "[", "】", "]").Replace(releaseTitle)
	for _, r := range a.preSub {
		r.tryReplace(&releaseTitle)
	}
	simple := mSimpleTitle.replace(releaseTitle)
	simple = a.websitePrefix.replace(simple)
	simple = a.websitePostfx.replace(simple)
	simple = a.cleanTorrentSuffix.replace(simple)
	simple = cleanQualityBrackets(a, mCleanQualityBrackets, simple)

	regexes := mReportTitle
	if isDir {
		regexes = append(regexes[:len(regexes):len(regexes)], mReportTitleFolder...)
	}
	for _, re := range regexes {
		ms := matches(re, simple)
		if len(ms) == 0 {
			continue
		}
		res := movieFromMatch(ms[0])
		if res == nil {
			continue
		}
		srt := mustReplace(mSimpleReleaseTitle, releaseTitle, "")
		t := group(ms[0], "title")
		replace := res.Title
		if ok(t) {
			replace = t.String()
		}
		if strings.TrimSpace(replace) != "" {
			stand := "A Movie"
			if strings.Contains(replace, ".") {
				stand = "A.Movie"
			}
			if ok(t) {
				rs := []rune(srt)
				if t.RuneIndex+t.RuneLength <= len(rs) {
					srt = string(rs[:t.RuneIndex]) + stand + string(rs[t.RuneIndex+t.RuneLength:])
				}
			} else {
				srt = strings.ReplaceAll(srt, replace, stand)
			}
		}
		res.Group = a.parseReleaseGroup(srt)
		if g := group(ms[0], "subgroup"); ok(g) && strings.TrimSpace(g.String()) != "" {
			res.Group = g.String()
		}
		res.HardcodedSubs = parseHardcodedSubs(title)
		langTitle := srt
		if strings.TrimSpace(res.Group) != "" {
			langTitle = strings.ReplaceAll(srt, res.Group, "RlsGrp")
		}
		res.Languages = a.parseLanguages(langTitle)
		res.Quality = a.parseQuality(title)
		if strings.TrimSpace(res.Edition) == "" {
			res.Edition = parseEdition(srt)
		}
		res.ReleaseTitle = srt
		res.ImdbID = parseImdbID(srt)
		res.TmdbID = parseTmdbID(srt)
		return res
	}
	return nil
}

func movieFromMatch(m *regexp2.Match) *Result {
	t := group(m, "title")
	if !ok(t) || t.String() == "(" {
		return nil
	}
	name := strings.ReplaceAll(t.String(), "_", " ")
	name = mustReplace(mNormalizeAlternative, name, " AKA ")
	name = strings.Trim(mustReplace(mRequestInfo, name, ""), " ")

	// Keep dots inside acronyms (S.H.I.E.L.D.), turn the others into spaces.
	parts := strings.Split(name, ".")
	var b strings.Builder
	acronym := false
	for n, part := range parts {
		next := ""
		if n+1 < len(parts) {
			next = parts[n+1]
		}
		lower := strings.ToLower(part)
		switch {
		case len([]rune(part)) == 1 && lower != "a" && !isInt(part) &&
			(acronym || n < len(parts)-1) && (acronym || len([]rune(next)) != 1 || !isInt(next)):
			b.WriteString(part + ".")
			acronym = true
		case lower == "a" && (acronym || len([]rune(next)) == 1):
			b.WriteString(part + ".")
			acronym = true
		case lower == "dr":
			b.WriteString(part + ".")
			acronym = true
		default:
			if acronym {
				b.WriteString(" ")
				acronym = false
			}
			b.WriteString(part + " ")
		}
	}
	r := &Result{Title: strings.Trim(b.String(), " ")}
	r.Titles = []string{r.Title}
	for _, alt := range split(mAlternativeTitle, mustReplace(mBracketedAlternative, r.Title, "$1 AKA $2")) {
		if strings.TrimSpace(alt) != "" && alt != r.Title {
			r.Titles = append(r.Titles, alt)
		}
	}
	r.Year, _ = strconv.Atoi(group(m, "year").String())
	if e := group(m, "edition"); ok(e) {
		r.Edition = strings.ReplaceAll(e.String(), ".", " ")
	}
	return r
}

func isInt(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

func parseEdition(s string) string {
	if e := group(match(mReportEdition, s), "edition").String(); strings.TrimSpace(e) != "" {
		return strings.ReplaceAll(e, ".", " ")
	}
	return ""
}

func parseImdbID(s string) string {
	g := group(match(mImdbID, s), "imdbid")
	if g.RuneLength == 9 || g.RuneLength == 10 {
		return g.String()
	}
	return ""
}

func parseTmdbID(s string) int {
	n, _ := strconv.Atoi(group(match(mTmdbID, s), "tmdbid").String())
	return n
}

// moviePath is Radarr ParseMoviePath.
func moviePath(p string) *Result {
	dir, file := path.Base(path.Dir(p)), path.Base(p)
	if r := parseMovie(file, true); r != nil {
		return r
	}
	if r := parseMovie(dir+" "+file, false); r != nil {
		return r
	}
	return parseMovie(dir+pathExtension(file), false)
}

// Path parses a file path of kind ("series" or "movie").
func Path(kind, p string) (*Result, bool) {
	var r *Result
	if kind == "movie" {
		r = moviePath(p)
	} else {
		r = seriesPath(p)
	}
	return r, r != nil
}

// Info runs only the title-independent parsers (quality, release group,
// languages) on title, as upstream's QualityParser, ReleaseGroupParser and
// LanguageParser do when called directly.
func Info(kind, title string) *Result {
	a := appFor(kind)
	return &Result{
		Quality:   a.parseQuality(title),
		Group:     a.parseReleaseGroup(title),
		Languages: a.parseLanguages(title),
	}
}

func parseHardcodedSubs(title string) string {
	m := lastMatch(mHardcodedSubs, title)
	switch {
	case ok(group(m, "hcsub")):
		return group(m, "hcsub").String()
	case ok(group(m, "hc")):
		return "Generic Hardcoded Subs"
	}
	return ""
}

var (
	mNormalize = rx("radarr/Parser.NormalizeRegex")
	umlauts    = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue", "ß", "ss")
)

// CleanMovieTitle normalises a movie title for matching (Radarr CleanMovieTitle).
func CleanMovieTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return title
	}
	if _, err := strconv.ParseInt(title, 10, 64); err == nil {
		return title
	}
	return removeDiacritics(umlauts.Replace(strings.ToLower(mustReplace(mNormalize, title, ""))))
}
