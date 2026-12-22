package parse

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2/v2"
)

// Languages are upstream Language enum member names; the two apps name a
// few differently (Sonarr PortugueseBrazil, Radarr PortugueseBR).

type langWord struct {
	words []string
	lang  string
}

// Substring checks of LanguageParser.ParseLanguages, in upstream order.
var (
	sonarrWords = words(`spanish:Spanish danish:Danish dutch:Dutch japanese:Japanese icelandic:Icelandic
		mandarin,cantonese,chinese:Chinese korean:Korean russian:Russian polish:Polish vietnamese:Vietnamese
		swedish:Swedish norwegian:Norwegian finnish:Finnish turkish:Turkish portuguese:Portuguese
		hungarian:Hungarian hebrew:Hebrew arabic:Arabic hindi:Hindi malayalam:Malayalam ukrainian:Ukrainian
		bulgarian:Bulgarian slovak:Slovak brazilian,dublado:PortugueseBrazil latino:SpanishLatino
		latvian:Latvian azerbaijani,azerbaijan:Azerbaijani uzbek,uzbekistan:Uzbek`)
	radarrWords = words(`english:English spanish:Spanish danish:Danish dutch:Dutch japanese:Japanese
		icelandic:Icelandic mandarin,cantonese,chinese:Chinese korean:Korean russian:Russian romanian:Romanian
		hindi:Hindi arabic:Arabic thai:Thai bulgarian:Bulgarian polish:Polish vietnamese:Vietnamese
		swedish:Swedish norwegian:Norwegian finnish:Finnish turkish:Turkish portuguese:Portuguese
		brazilian:PortugueseBR hungarian:Hungarian hebrew:Hebrew ukrainian:Ukrainian persian:Persian
		bengali:Bengali slovak:Slovak latvian:Latvian latino:SpanishLatino tamil:Tamil telugu:Telugu
		malayalam:Malayalam kannada:Kannada albanian:Albanian afrikaans:Afrikaans marathi:Marathi
		tagalog:Tagalog`)

	// Named groups of CaseSensitiveLanguageRegex and LanguageRegex, in upstream order.
	sonarrCaseGroups  = groups(`lithuanian:Lithuanian czech:Czech polish:Polish bulgarian:Bulgarian slovak:Slovak german:German`)
	radarrCaseGroups  = groups(`english:English lithuanian:Lithuanian czech:Czech polish:Polish bulgarian:Bulgarian slovak:Slovak spanish:Spanish german:German`)
	sonarrRegexGroups = groups(`english:English italian:Italian german:German flemish:Flemish greek:Greek french:French
		russian:Russian dutch:Dutch hungarian:Hungarian hebrew:Hebrew polish:Polish chinese:Chinese bulgarian:Bulgarian
		ukrainian:Ukrainian spanish:Spanish thai:Thai romanian:Romanian catalan:Catalan latvian:Latvian turkish:Turkish
		urdu:Urdu romansh:Romansh georgian:Georgian irish:Irish japanese:Japanese portuguese:Portuguese original:Original`)
	radarrRegexGroups = groups(`english:English italian:Italian german:German flemish:Flemish greek:Greek french:French
		russian:Russian bulgarian:Bulgarian brazilian:PortugueseBR dutch:Dutch hungarian:Hungarian hebrew:Hebrew
		polish:Polish chinese:Chinese spanish:Spanish catalan:Catalan ukrainian:Ukrainian latvian:Latvian
		romanian:Romanian telugu:Telugu vietnamese:Vietnamese japanese:Japanese korean:Korean urdu:Urdu
		romansh:Romansh mongolian:Mongolian georgian:Georgian irish:Irish original:Original`)
)

func words(spec string) []langWord {
	var out []langWord
	for _, f := range strings.Fields(spec) {
		w, lang, _ := strings.Cut(f, ":")
		out = append(out, langWord{strings.Split(w, ","), lang})
	}
	return out
}

func groups(spec string) [][2]string {
	var out [][2]string
	for _, f := range strings.Fields(spec) {
		g, lang, _ := strings.Cut(f, ":")
		out = append(out, [2]string{g, lang})
	}
	return out
}

// ParseLanguages is LanguageParser.ParseLanguages of Sonarr or Radarr.
func ParseLanguages(kind, title string) []string {
	return appFor(kind).parseLanguages(title)
}

func (a *app) parseLanguages(title string) []string {
	for _, r := range a.lCleanSeriesTitle {
		if r.tryReplace(&title) {
			break
		}
	}
	lower := strings.ToLower(title)
	var langs []string
	fromWords := func(list []langWord) {
		for _, w := range list {
			if slices.ContainsFunc(w.words, func(s string) bool { return strings.Contains(lower, s) }) {
				langs = append(langs, w.lang)
			}
		}
	}
	fromGroups := func(ms []*regexp2.Match, gs [][2]string) {
		for _, m := range ms {
			for _, g := range gs {
				if ok(group(m, g[0])) {
					langs = append(langs, g[1])
				}
			}
		}
	}

	if a.movie {
		fromWords(radarrWords)
		fromGroups(matches(a.lCaseSensitive, title), radarrCaseGroups)
		fromGroups(matches(a.lRegex, title), radarrRegexGroups)
	} else {
		fromWords(sonarrWords)
		// Sonarr takes only the first case-sensitive match.
		var first []*regexp2.Match
		if m := match(a.lCaseSensitive, title); m != nil {
			first = append(first, m)
		}
		fromGroups(first, sonarrCaseGroups)
		fromGroups(matches(a.lRegex, title), sonarrRegexGroups)
		if strings.Contains(lower, "english") {
			langs = append(langs, "English")
		}
	}

	if len(langs) == 0 {
		langs = []string{"Unknown"}
	}
	if len(langs) == 1 && langs[0] == "German" {
		if isMatch(a.lGermanDual, title) {
			langs = append(langs, "Original")
		} else if isMatch(a.lGermanMulti, title) {
			langs = append(langs, "Original", "English")
		}
	}
	var out []string
	for _, l := range langs {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// Language IDs as used by custom-format LanguageSpecification values, from
// each app's Languages/Language.cs.
var languageIDs = map[string]map[string]int{
	"series": ids(`Unknown:0 English:1 French:2 Spanish:3 German:4 Italian:5 Danish:6 Dutch:7 Japanese:8
		Icelandic:9 Chinese:10 Russian:11 Polish:12 Vietnamese:13 Swedish:14 Norwegian:15 Finnish:16 Turkish:17
		Portuguese:18 Flemish:19 Greek:20 Korean:21 Hungarian:22 Hebrew:23 Lithuanian:24 Czech:25 Arabic:26
		Hindi:27 Bulgarian:28 Malayalam:29 Ukrainian:30 Slovak:31 Thai:32 PortugueseBrazil:33 SpanishLatino:34
		Romanian:35 Latvian:36 Persian:37 Catalan:38 Croatian:39 Serbian:40 Bosnian:41 Estonian:42 Tamil:43
		Indonesian:44 Macedonian:45 Slovenian:46 Azerbaijani:47 Uzbek:48 Malay:49 Urdu:50 Romansh:51
		Georgian:52 Irish:53 Original:-2`),
	"movie": ids(`Unknown:0 English:1 French:2 Spanish:3 German:4 Italian:5 Danish:6 Dutch:7 Japanese:8
		Icelandic:9 Chinese:10 Russian:11 Polish:12 Vietnamese:13 Swedish:14 Norwegian:15 Finnish:16 Turkish:17
		Portuguese:18 Flemish:19 Greek:20 Korean:21 Hungarian:22 Hebrew:23 Lithuanian:24 Czech:25 Hindi:26
		Romanian:27 Thai:28 Bulgarian:29 PortugueseBR:30 Arabic:31 Ukrainian:32 Persian:33 Bengali:34 Slovak:35
		Latvian:36 SpanishLatino:37 Catalan:38 Croatian:39 Serbian:40 Bosnian:41 Estonian:42 Tamil:43
		Indonesian:44 Telugu:45 Macedonian:46 Slovenian:47 Malayalam:48 Kannada:49 Albanian:50 Afrikaans:51
		Marathi:52 Tagalog:53 Urdu:54 Romansh:55 Mongolian:56 Georgian:57 Irish:58 Any:-1 Original:-2`),
}

func ids(spec string) map[string]int {
	m := map[string]int{}
	for _, f := range strings.Fields(spec) {
		name, id, _ := strings.Cut(f, ":")
		n, _ := strconv.Atoi(id)
		m[name] = n
	}
	return m
}

// LanguageID returns the upstream ID of a language name for kind.
func LanguageID(kind, name string) (int, bool) {
	id, ok := languageIDs[kind][name]
	return id, ok
}

// ISO 639 codes per app (IsoLanguages.cs): "two:country:three:Language".
var isoLanguages = map[string][][4]string{
	"series": isos(`en::eng:English fr:fr:fra:French es::spa:Spanish de:de:deu:German it::ita:Italian
		da::dan:Danish nl::nld:Dutch ja::jpn:Japanese is::isl:Icelandic zh:cn:zho:Chinese ru::rus:Russian
		pl::pol:Polish vi::vie:Vietnamese sv::swe:Swedish no::nor:Norwegian nb::nob:Norwegian fi::fin:Finnish
		tr::tur:Turkish pt:pt:por:Portuguese nl::nld:Flemish el::ell:Greek ko::kor:Korean hu::hun:Hungarian
		he::heb:Hebrew lt::lit:Lithuanian cs::ces:Czech ar::ara:Arabic hi::hin:Hindi bg::bul:Bulgarian
		ml::mal:Malayalam uk::ukr:Ukrainian sk::slk:Slovak th:th:tha:Thai pt:br:por:PortugueseBrazil
		es:mx:spa:SpanishLatino ro::ron:Romanian lv::lav:Latvian fa::fas:Persian ca::cat:Catalan hr::hrv:Croatian
		sr::srp:Serbian bs::bos:Bosnian et::est:Estonian ta::tam:Tamil id::ind:Indonesian mk::mkd:Macedonian
		sl::slv:Slovenian az::aze:Azerbaijani uz::uzb:Uzbek ms::msa:Malay ur::urd:Urdu rm::roh:Romansh
		ka::kat:Georgian ga::gle:Irish`),
	"movie": isos(`en::eng:English fr:fr:fra:French es::spa:Spanish de:de:deu:German it::ita:Italian
		da::dan:Danish nl::nld:Dutch ja::jpn:Japanese is::isl:Icelandic zh:cn:zho:Chinese ru::rus:Russian
		pl::pol:Polish vi::vie:Vietnamese sv::swe:Swedish no::nor:Norwegian nb::nob:Norwegian fi::fin:Finnish
		tr::tur:Turkish pt:pt:por:Portuguese el::ell:Greek ko::kor:Korean hu::hun:Hungarian he::heb:Hebrew
		cs::ces:Czech hi::hin:Hindi th::tha:Thai bg::bul:Bulgarian ro::ron:Romanian pt:br::PortugueseBR
		ar::ara:Arabic uk::ukr:Ukrainian fa::fas:Persian bn::ben:Bengali lt::lit:Lithuanian sk::slk:Slovak
		lv::lav:Latvian es:mx:spa:SpanishLatino ca::cat:Catalan hr::hrv:Croatian sr::srp:Serbian bs::bos:Bosnian
		et::est:Estonian ta::tam:Tamil id::ind:Indonesian te::tel:Telugu mk::mkd:Macedonian sl::slv:Slovenian
		ml::mal:Malayalam kn::kan:Kannada sq::sqi:Albanian af::afr:Afrikaans mr::mar:Marathi tl::tgl:Tagalog
		ur::urd:Urdu rm::roh:Romansh mn::mon:Mongolian ka::kat:Georgian ga::gle:Irish`),
}

func isos(spec string) [][4]string {
	var out [][4]string
	for _, f := range strings.Fields(spec) {
		p := strings.SplitN(f, ":", 4)
		out = append(out, [4]string{p[0], p[1], p[2], p[3]})
	}
	return out
}

// LanguageFromISO maps an ISO 639-1/639-2 code, optionally with a country
// ("pt-br"), to kind's language name; "Unknown" when not listed.
func LanguageFromISO(kind, code string) string {
	lang, country, _ := strings.Cut(strings.ToLower(code), "-")
	col := 2
	if len(lang) == 2 {
		col = 0
	}
	first := ""
	for _, l := range isoLanguages[kind] {
		if l[col] != lang {
			continue
		}
		if country != "" && l[1] == country {
			return l[3]
		}
		if first == "" {
			first = l[3]
		}
	}
	if first == "" {
		return "Unknown"
	}
	return first
}

// LanguageByName finds kind's language name case-insensitively (IsoLanguages.FindByName).
func LanguageByName(kind, name string) (string, bool) {
	for n := range languageIDs[kind] {
		if strings.EqualFold(n, name) {
			return n, true
		}
	}
	return "", false
}

var sSubtitleLanguage = rx("sonarr/LanguageParser.SubtitleLanguageRegex")

// SubtitleLanguage is Sonarr ParseSubtitleLanguage and ParseLanguageTags for
// a subtitle file name: its language as a two-letter code ("" when unknown)
// and its tags (forced, sdh, …), from "<name>.en.forced.srt" or a name
// ending in a language ("2_English.srt").
func SubtitleLanguage(file string) (string, []string) {
	name := strings.TrimSuffix(file, pathExtension(file))
	var tags []string
	if m := match(sSubtitleLanguage, name); m != nil {
		for _, c := range group(m, "tags").Captures {
			tags = append(tags, strings.ToLower(c.String()))
		}
		return isoTwo(group(m, "iso_code").String()), tags
	}
	for _, l := range isoLanguages["series"] {
		if len(name) >= len(l[3]) && strings.EqualFold(name[len(name)-len(l[3]):], l[3]) {
			return l[0], nil
		}
	}
	return "", nil
}

// isoTwo is IsoLanguages.Find: the two-letter code of a two- or three-letter
// one, "" when unlisted.
func isoTwo(code string) string {
	code = strings.ToLower(code)
	for _, l := range isoLanguages["series"] {
		if l[0] == code || l[2] == code {
			return l[0]
		}
	}
	return ""
}

// LanguageCode is the two-letter code of a language name ("Japanese": "ja"),
// "" when unlisted.
func LanguageCode(name string) string {
	for _, l := range isoLanguages["series"] {
		if strings.EqualFold(l[3], name) {
			return l[0]
		}
	}
	return ""
}
