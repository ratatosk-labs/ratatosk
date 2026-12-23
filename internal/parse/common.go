package parse

import (
	"strings"
	"unicode"

	"github.com/dlclark/regexp2/v2"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// app holds one upstream application's compiled regexes. Sonarr and Radarr
// share most parser code but differ in patterns and small rules.
type app struct {
	movie bool

	preSub                       []replacer
	websitePrefix, websitePostfx replacer
	cleanTorrentSuffix           replacer
	fileExtension                *regexp2.Regexp
	mediaExt                     map[string]string // extension -> quality name

	// QualityParser
	qSource, qRawHD, qMPEG2, qProper, qRepack, qVersion, qReal *regexp2.Regexp
	qResolution, qAltResolution, qCodec, qOtherSource          *regexp2.Regexp
	qAnimeBluray, qAnimeWebDL, qHighDefPdtv, qRemux            *regexp2.Regexp
	qBRDisk, qGermanRemux                                      *regexp2.Regexp // Radarr only

	// ReleaseGroupParser
	gRelease, gInvalid, gAnime, gExceptionExact, gException *regexp2.Regexp
	gClean                                                  replacer

	// LanguageParser
	lRegex, lCaseSensitive, lGermanDual, lGermanMulti *regexp2.Regexp
	lCleanSeriesTitle                                 []replacer // Sonarr only
}

func newApp(name string) *app {
	k := func(class, field string) string { return name + "/" + class + "." + field }
	a := &app{
		movie:              name == "radarr",
		preSub:             replacers(k("ParserCommon", "PreSubstitutionRegex")),
		websitePrefix:      replacers(k("ParserCommon", "WebsitePrefixRegex"))[0],
		websitePostfx:      replacers(k("ParserCommon", "WebsitePostfixRegex"))[0],
		cleanTorrentSuffix: replacers(k("ParserCommon", "CleanTorrentSuffixRegex"))[0],
		fileExtension:      rx(k("FileExtensions", "FileExtensionRegex")),

		qSource:        rx(k("QualityParser", "SourceRegex")),
		qRawHD:         rx(k("QualityParser", "RawHDRegex")),
		qMPEG2:         rx(k("QualityParser", "MPEG2Regex")),
		qProper:        rx(k("QualityParser", "ProperRegex")),
		qRepack:        rx(k("QualityParser", "RepackRegex")),
		qVersion:       rx(k("QualityParser", "VersionRegex")),
		qReal:          rx(k("QualityParser", "RealRegex")),
		qResolution:    rx(k("QualityParser", "ResolutionRegex")),
		qAltResolution: rx(k("QualityParser", "AlternativeResolutionRegex")),
		qCodec:         rx(k("QualityParser", "CodecRegex")),
		qOtherSource:   rx(k("QualityParser", "OtherSourceRegex")),
		qAnimeBluray:   rx(k("QualityParser", "AnimeBlurayRegex")),
		qAnimeWebDL:    rx(k("QualityParser", "AnimeWebDlRegex")),
		qHighDefPdtv:   rx(k("QualityParser", "HighDefPdtvRegex")),
		qRemux:         rx(k("QualityParser", "RemuxRegex")),

		gRelease:        rx(k("ReleaseGroupParser", "ReleaseGroupRegex")),
		gInvalid:        rx(k("ReleaseGroupParser", "InvalidReleaseGroupRegex")),
		gAnime:          rx(k("ReleaseGroupParser", "AnimeReleaseGroupRegex")),
		gExceptionExact: rx(k("ReleaseGroupParser", "ExceptionReleaseGroupRegexExact")),
		gException:      rx(k("ReleaseGroupParser", "ExceptionReleaseGroupRegex")),
		gClean:          replacers(k("ReleaseGroupParser", "CleanReleaseGroupRegex"))[0],

		lRegex:         rx(k("LanguageParser", "LanguageRegex")),
		lCaseSensitive: rx(k("LanguageParser", "CaseSensitiveLanguageRegex")),
		lGermanDual:    rx(k("LanguageParser", "GermanDualLanguageRegex")),
		lGermanMulti:   rx(k("LanguageParser", "GermanMultiLanguageRegex")),
	}
	if a.movie {
		a.qBRDisk = rx(k("QualityParser", "BRDISKRegex"))
		a.qGermanRemux = rx(k("QualityParser", "GermanRemuxRegex"))
		a.mediaExt = mediaExtensions(map[string]string{
			".mkv": "WEBDL-720p", ".mk3d": "WEBDL-720p", ".ts": "SDTV", ".wtv": "SDTV",
		})
	} else {
		a.lCleanSeriesTitle = replacers(k("LanguageParser", "CleanSeriesTitleRegex"))
		a.mediaExt = mediaExtensions(map[string]string{
			".mkv": "HDTV-720p", ".ts": "HDTV-720p", ".wtv": "HDTV-720p",
		})
	}
	return a
}

var (
	sonarr = newApp("sonarr")
	radarr = newApp("radarr")
)

func appFor(kind string) *app {
	if kind == "movie" {
		return radarr
	}
	return sonarr
}

// mediaExtensions is MediaFileExtensions.FileExtensions; the apps differ only
// in the entries passed as overrides.
func mediaExtensions(overrides map[string]string) map[string]string {
	m := map[string]string{".webm": "Unknown", ".img": "DVD", ".iso": "DVD", ".vob": "DVD", ".m2ts": "Bluray-720p"}
	for _, e := range strings.Fields(".m4v .3gp .nsv .ty .strm .rm .rmvb .m3u .ifo .mov .qt .divx .xvid .bivx " +
		".nrg .pva .wmv .asf .asx .ogm .ogv .m2v .avi .bin .dat .dvr-ms .mpg .mpeg .mp4 .avc .vp3 .svq3 .nuv " +
		".viv .dv .fli .flv .wpl") {
		m[e] = "SDTV"
	}
	for e, q := range overrides {
		m[e] = q
	}
	return m
}

// removeFileExtension strips a trailing media or usenet extension only.
func (a *app) removeFileExtension(title string) string {
	out, err := a.fileExtension.ReplaceFunc(title, func(m regexp2.Match) string {
		ext := strings.ToLower(m.String())
		if _, ok := a.mediaExt[ext]; ok || ext == ".par2" || ext == ".nzb" {
			return ""
		}
		return m.String()
	}, -1, -1)
	if err != nil {
		return title
	}
	return out
}

// pathExtension is .NET Path.GetExtension: the suffix from the last '.' of
// the final path element, or "" when there is none or it ends the name.
func pathExtension(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 || i == len(name)-1 || strings.ContainsRune(name[i:], '/') {
		return ""
	}
	return name[i:]
}

func (a *app) qualityForExtension(ext string) string {
	if q, ok := a.mediaExt[strings.ToLower(ext)]; ok {
		return q
	}
	return "Unknown"
}

var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}

// toNumerals normalises (NFKC) and maps any Unicode decimal digit to ASCII,
// like .NET's char.GetNumericValue as used by Sonarr's ParseNumber.
func toNumerals(s string) string {
	s = norm.NFKC.String(s)
	var b strings.Builder
	for _, r := range s {
		if r > unicode.MaxASCII && unicode.Is(unicode.Nd, r) {
			start := r
			for unicode.Is(unicode.Nd, start-1) {
				start--
			}
			r = '0' + (r-start)%10
		}
		b.WriteRune(r)
	}
	return b.String()
}

// removeDiacritics builds its transformer per call: a transform.Chain keeps
// state and must not be shared between goroutines.
func removeDiacritics(s string) string {
	out, _, err := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), s)
	if err != nil {
		return s
	}
	return out
}

func hasLetterOrDigit(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// IsVideo reports whether name has a media extension known to kind's app
// (to either app when kind is "").
func IsVideo(kind, name string) bool {
	if kind == "" {
		return IsVideo("series", name) || IsVideo("movie", name)
	}
	_, ok := appFor(kind).mediaExt[strings.ToLower(pathExtension(name))]
	return ok
}

// RemoveAccent strips diacritics (Sonarr's RemoveAccent).
func RemoveAccent(s string) string { return removeDiacritics(s) }
