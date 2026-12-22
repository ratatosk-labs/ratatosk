package naming

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"ratatosk/internal/parse"
	"ratatosk/internal/tracks"
)

// Data is what a name is built from.
type Data struct {
	Title    string // series or movie title
	Year     int
	TvdbID   int
	TmdbID   int
	ImdbID   string
	Provider string // a series' metadata provider (tmdb, tvdb), for {Series ProviderId}
	Episodes []Episode
	Quality  parse.Quality
	Group    string
	// ReleaseTitle is the original release name; it decides x264 or AVC,
	// Atmos and the DTS profile with the media info. FileName (without
	// extension) stands in when it is unknown.
	ReleaseTitle string
	FileName     string
	Edition      string
	Formats      []string       // custom formats included when renaming
	Media        *tracks.Tracks // nil when the file was not read
}

type Episode struct {
	Season, Number, Absolute int
	AirDate                  string // YYYY-MM-DD
	Title                    string
}

const maxName = 255

// ellipsis stands in for "..." until separators are cleaned up.
const ellipsis = "\x00\x00\x00"

type handler func(t Token) (string, bool) // false keeps the token as written

type handlers map[string]handler

func (h handlers) set(name string, f func(t Token) string) {
	h[Key(name)] = func(t Token) (string, bool) { return f(t), true }
}

var episodePrefixRe = regexp.MustCompile(`(?i)([ex])\{episode(?::0+)?\}`)

// EpisodeFile is "<season folder>/<file name><ext>" relative to the series
// folder. Formats: season folder and the episode format for the series type
// (anime falls back to the standard format without absolute numbers).
// Multi-episode style is "prefixed range", colons are replaced smartly.
func EpisodeFile(seasonFormat, format, seriesType string, d Data, ext string) string {
	first, last := d.Episodes[0], d.Episodes[len(d.Episodes)-1]
	prefix := ""
	if m := episodePrefixRe.FindStringSubmatch(format); m != nil {
		prefix = m[1]
	}
	h := handlers{}
	seriesTokens(h, d)
	h.set("season", func(t Token) string { return padded(first.Season, t.Format) })
	h.set("episode", func(t Token) string {
		if len(d.Episodes) == 1 {
			return padded(first.Number, t.Format)
		}
		return padded(first.Number, t.Format) + "-" + prefix + padded(last.Number, t.Format)
	})
	h.set("absolute", func(t Token) string {
		if first.Absolute == 0 || seriesType != "anime" {
			return ""
		}
		if len(d.Episodes) == 1 || first.Absolute == last.Absolute {
			return padded(first.Absolute, t.Format)
		}
		return padded(first.Absolute, t.Format) + "-" + padded(last.Absolute, t.Format)
	})
	h.set("Air Date", func(Token) string {
		if first.AirDate == "" {
			return "Unknown"
		}
		return strings.ReplaceAll(first.AirDate, "-", " ")
	})
	fileTokens(h, d, seriesType == "anime")

	// The episode title goes in last, cut to what is left of 255 bytes.
	keep := func(Token) (string, bool) { return "", false }
	h[Key("Episode Title")], h[Key("Episode CleanTitle")] = keep, keep
	name := replace(format, h, true)
	empty := handlers{}
	empty.set("Episode Title", func(Token) string { return "" })
	empty.set("Episode CleanTitle", func(Token) string { return "" })
	room := maxName - len(ext) - len(unescape(replace(name, empty, false)))
	titles := episodeTitles(d.Episodes)
	h.set("Episode Title", func(t Token) string { return episodeTitle(titles, "+", room, t.Format) })
	h.set("Episode CleanTitle", func(t Token) string {
		clean := make([]string, len(titles))
		for i, s := range titles {
			clean[i] = CleanTitle(s)
		}
		return episodeTitle(clean, "and", room, t.Format)
	})
	file := finish(replace(name, h, false))

	folder := "Specials"
	if first.Season != 0 {
		folder = folderName(replace(seasonFormat, h, false))
	}
	return folder + "/" + file + ext
}

// SeriesFolder is a series folder name.
func SeriesFolder(format string, d Data) string {
	h := handlers{}
	seriesTokens(h, d)
	return folderName(replace(format, h, false))
}

// MovieFolder is a movie folder name.
func MovieFolder(format string, d Data) string {
	h := handlers{}
	movieTokens(h, d)
	return folderName(replace(format, h, false))
}

// MovieFile is a movie file name with its extension.
func MovieFile(format string, d Data, ext string) string {
	h := handlers{}
	movieTokens(h, d)
	if d.Edition != "" {
		h.set("Edition Tags", func(t Token) string { return truncate(editionToken(d.Edition), t.Format) })
	}
	fileTokens(h, d, false)
	return finish(replace(format, h, false)) + ext
}

func seriesTokens(h handlers, d Data) {
	t := d.Title
	title := func(name string, f func() string) {
		h.set(name, func(tk Token) string { return truncate(f(), tk.Format) })
	}
	title("Series Title", func() string { return t })
	title("Series CleanTitle", func() string { return CleanTitle(t) })
	title("Series TitleYear", func() string { return titleYear(t, d.Year) })
	title("Series CleanTitleYear", func() string { return CleanTitle(titleYear(t, d.Year)) })
	title("Series TitleWithoutYear", func() string { return titleWithoutYear(t) })
	title("Series CleanTitleWithoutYear", func() string { return CleanTitle(titleWithoutYear(t)) })
	title("Series TitleThe", func() string { return titleThe(t) })
	title("Series CleanTitleThe", func() string { return cleanTitleThe(t) })
	title("Series TitleTheYear", func() string { return titleYear(titleThe(t), d.Year) })
	title("Series CleanTitleTheYear", func() string { return cleanTitleTheYear(t, d.Year) })
	title("Series TitleTheWithoutYear", func() string { return titleWithoutYear(titleThe(t)) })
	title("Series CleanTitleTheWithoutYear", func() string { return cleanTitleThe(titleWithoutYear(t)) })
	title("Series TitleFirstCharacter", func() string { return firstCharacter(titleThe(t)) })
	h.set("Series Year", func(Token) string { return yearStr(d.Year) })
	h.set("Year", func(Token) string { return yearStr(d.Year) })
	idTokens(h, d)
}

func movieTokens(h handlers, d Data) {
	t := d.Title
	title := func(name string, f func() string) {
		h.set(name, func(tk Token) string { return truncate(f(), tk.Format) })
	}
	title("Movie Title", func() string { return t })
	title("Movie CleanTitle", func() string { return CleanTitle(t) })
	title("Movie TitleThe", func() string { return titleThe(t) })
	title("Movie CleanTitleThe", func() string { return cleanTitleThe(t) })
	h.set("Movie TitleFirstCharacter", func(Token) string { return firstCharacter(titleThe(t)) })
	h.set("Release Year", func(Token) string { return yearStr(d.Year) })
	h.set("Year", func(Token) string { return yearStr(d.Year) })
	idTokens(h, d)
}

func idTokens(h handlers, d Data) {
	h.set("ImdbId", func(Token) string { return d.ImdbID })
	h.set("TvdbId", func(Token) string { return idStr(d.TvdbID) })
	h.set("TmdbId", func(Token) string { return idStr(d.TmdbID) })
	h.set("Series ProviderId", func(Token) string { // ratatosk's: the id the series' metadata comes by
		if d.Provider == "tmdb" && d.TmdbID > 0 {
			return "tmdbid-" + idStr(d.TmdbID)
		}
		if d.TvdbID > 0 {
			return "tvdbid-" + idStr(d.TvdbID)
		}
		return ""
	})
}

func fileTokens(h handlers, d Data, anime bool) {
	scene := d.ReleaseTitle
	if strings.TrimSpace(scene) == "" {
		scene = d.FileName
	}
	q := d.Quality
	h.set("Quality Full", func(Token) string { return qualityFull(q, anime) })
	h.set("Quality Title", func(Token) string { return q.Name })
	h.set("Quality Proper", func(Token) string { return qualityProper(q, anime) })
	h.set("Quality Real", func(Token) string {
		if q.Real > 0 {
			return "REAL"
		}
		return ""
	})
	h.set("Release Group", func(t Token) string { return truncate(d.Group, t.Format) })
	h.set("Original Title", func(Token) string { return cleanFileName(scene) })
	h.set("Original Filename", func(Token) string { return d.FileName })
	h.set("Custom Formats", func(t Token) string { return customFormats(d.Formats, t.Format) })
	h.set("Custom Format", func(t Token) string {
		if t.Format != "" && slices.Contains(d.Formats, t.Format) {
			return t.Format
		}
		return ""
	})
	m := d.Media
	if m == nil {
		return
	}
	video, audio := m.VideoCodec(scene), m.AudioCodec(scene)
	h.set("MediaInfo Video", func(Token) string { return video })
	h.set("MediaInfo VideoCodec", func(Token) string { return video })
	h.set("MediaInfo VideoBitDepth", func(Token) string { return m.VideoBitDepth() })
	h.set("MediaInfo Audio", func(Token) string { return audio })
	h.set("MediaInfo AudioCodec", func(Token) string { return audio })
	h.set("MediaInfo AudioChannels", func(Token) string { return m.AudioChannels() })
	h.set("MediaInfo AudioLanguages", func(Token) string { return m.AudioLanguages() })
	h.set("MediaInfo AudioLanguagesAll", func(Token) string { return m.AudioLanguagesAll() })
	h.set("MediaInfo SubtitleLanguages", func(Token) string { return m.SubtitleLanguages() })
	h.set("MediaInfo SubtitleLanguagesAll", func(Token) string { return m.SubtitleLanguages() })
	h.set("MediaInfo Simple", func(Token) string { return video + " " + audio })
	h.set("MediaInfo Full", func(Token) string {
		return video + " " + audio + m.AudioLanguages() + " " + m.SubtitleLanguages()
	})
	h.set("MediaInfo VideoDynamicRange", func(Token) string { return m.DynamicRange() })
	h.set("MediaInfo VideoDynamicRangeType", func(Token) string { return m.DynamicRangeType(scene) })
	h.set("MediaInfo 3D", func(Token) string {
		if m.Video != nil && m.Video.ThreeD {
			return "3D"
		}
		return ""
	})
}

// Braces in values are escaped during the first pass, so that only the
// format's own tokens are replaced in the second.
const lbrace, rbrace = "", ""

func unescape(s string) string {
	return strings.NewReplacer(lbrace, "{", rbrace, "}").Replace(s)
}

// replace fills the tokens of a format (FileNameBuilder.ReplaceToken).
// Unknown tokens are empty.
func replace(format string, h handlers, escape bool) string {
	runes := []rune(format)
	var b strings.Builder
	last := 0
	for _, t := range Tokens(format) {
		b.WriteString(string(runes[last:t.index]))
		last = t.index + t.length
		f, ok := h[t.Key()]
		if !ok {
			continue
		}
		v, keep := f(t)
		if !keep {
			b.WriteString(t.Text)
			continue
		}
		v = strings.TrimSpace(v)
		switch k := t.Key(); {
		case k == "season" || k == "episode" || k == "absolute": // numbers; "01-E02" keeps its E
		case isCase(t.Name, false):
			v = strings.ToLower(v)
		case isCase(t.Name, true):
			v = strings.ToUpper(v)
		}
		if strings.TrimSpace(t.Separator) != "" {
			v = strings.ReplaceAll(v, " ", t.Separator)
		}
		v = cleanFileName(v)
		if strings.TrimSpace(v) != "" {
			v = t.Tag + t.Prefix + v + t.Suffix
		}
		if escape {
			v = strings.NewReplacer("{", lbrace, "}", rbrace).Replace(v)
		}
		b.WriteString(v)
	}
	b.WriteString(string(runes[last:]))
	if !escape {
		return unescape(b.String())
	}
	return b.String()
}

// isCase reports a token written all in upper (or lower) case letters.
func isCase(name string, upper bool) bool {
	for _, r := range name {
		if (upper && r >= 'a' && r <= 'z') || (!upper && r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

var (
	trimSepRe  = regexp.MustCompile(`[- ._]+$`)
	reservedRe = regexp.MustCompile(`(?i)^(?:aux|com[1-9]|con|lpt[1-9]|nul|prn)\.`)
)

// collapse replaces runs of one separator character with one
// (FileNameCleanupRegex).
func collapse(s string) string {
	var b strings.Builder
	var prev rune
	for _, r := range s {
		if r == prev && strings.ContainsRune("- ._", r) {
			continue
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

func finish(s string) string {
	s = trimSepRe.ReplaceAllString(collapse(strings.TrimSpace(s)), "")
	s = strings.ReplaceAll(s, ellipsis, "...")
	return reservedRe.ReplaceAllStringFunc(s, func(m string) string { return strings.ReplaceAll(m, ".", "_") })
}

// folderName is CleanFolderName after filling the tokens.
func folderName(s string) string {
	return strings.Trim(strings.ReplaceAll(collapse(strings.TrimSpace(s)), ellipsis, "..."), " .")
}

var badChars = strings.NewReplacer(`\`, "+", "/", "+", "<", "", ">", "", "?", "!", "*", "-", "|", "", `"`, "")

// cleanFileName is FileNameBuilder.CleanFileName with smart colon
// replacement.
func cleanFileName(s string) string {
	s = strings.ReplaceAll(s, ": ", " - ")
	s = strings.ReplaceAll(s, ":", "-")
	return strings.TrimRight(strings.TrimLeft(badChars.Replace(s), " ."), " ")
}

func qualityProper(q parse.Quality, anime bool) string {
	switch {
	case q.Version <= 1:
		return ""
	case anime:
		return "v" + strconv.Itoa(q.Version)
	case q.Repack:
		return "Repack"
	}
	return "Proper"
}

func qualityFull(q parse.Quality, anime bool) string {
	real := ""
	if q.Real > 0 {
		real = "REAL"
	}
	return strings.Join(strings.Fields(q.Name+" "+qualityProper(q, anime)+" "+real), " ")
}

// customFormats is the Custom Formats token: names joined by spaces,
// filtered by "a,b" or excluded by "-a,b".
func customFormats(names []string, filter string) string {
	var out []string
	for _, n := range names {
		switch {
		case filter == "":
		case strings.HasPrefix(filter, "-"):
			if slices.Contains(strings.Split(filter[1:], ","), n) {
				continue
			}
		case !slices.Contains(strings.Split(filter, ","), n):
			continue
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

var (
	ordinalRe  = regexp.MustCompile(`(?i)\b(\d{1,3}(?:st|th|rd|nd|mm))\b`)
	editionUpp = regexp.MustCompile(`(?i)\b(IMAX|3D|SDR|HDR|DV)\b`)
)

// editionToken is Radarr's GetEditionToken: title case, ordinals lower,
// IMAX/3D/SDR/HDR/DV upper.
func editionToken(e string) string {
	words := strings.Fields(strings.ToLower(e))
	for i, w := range words {
		r := []rune(w)
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
		words[i] = string(r)
	}
	s := strings.Join(words, " ")
	s = ordinalRe.ReplaceAllStringFunc(s, strings.ToLower)
	return editionUpp.ReplaceAllStringFunc(s, strings.ToUpper)
}

func padded(n int, format string) string {
	if strings.Trim(format, "0") == "" && format != "" {
		return fmt.Sprintf("%0*d", len(format), n)
	}
	return strconv.Itoa(n)
}

func yearStr(y int) string {
	if y == 0 {
		return ""
	}
	return strconv.Itoa(y)
}

func idStr(id int) string {
	if id == 0 {
		return ""
	}
	return strconv.Itoa(id)
}
