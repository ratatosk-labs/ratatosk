// Package naming builds file and folder names from Sonarr/Radarr naming
// formats (FileNameBuilder, Sonarr v5.0.0.3119 and Radarr v7.1.1.11035):
// tokens with optional prefix and suffix text kept only when the token has a
// value, Clean/The/Year title variants, MediaInfo and Custom Formats tokens.
package naming

import (
	"regexp"
	"strings"

	"github.com/dlclark/regexp2/v2"
)

// titleRe is Radarr's TitleRegex, a superset of Sonarr's: "{prefix Token
// Name:format suffix}", where the prefix may open with "{" and the suffix
// close with "}" ({{Edition Tags}}) and "{edition-{...}}"/"{imdb-{...}}" tag
// the value.
var titleRe = regexp2.MustCompile(`(?<tag>\{(?<prefix>[-{ ._\[(]*)(?:imdb(?:id)?-|edition-))?\{(?<prefix>[-{ ._\[(]*)(?<token>(?:[a-z0-9]+)(?:(?<separator>[- ._]+)(?:[a-z0-9]+))?)(?::(?<customFormat>[ ,a-z0-9|+-]+(?<![- ])))?(?<suffix>[-} ._)\]]*)\}`,
	regexp2.IgnoreCase)

// Token is one token of a format.
type Token struct {
	Text                           string // as written
	Tag, Prefix, Separator, Suffix string
	Name                           string // e.g. "Series CleanTitle"
	Format                         string // after ":", "" when none
	index, length                  int
}

// Key is the token name compared as upstream does: case and separators
// ignored (FileNameBuilderTokenEqualityComparer).
func (t Token) Key() string { return Key(t.Name) }

var simpleRe = regexp.MustCompile(`[\s_\W]`)

// Key simplifies a token name for lookup.
func Key(name string) string { return strings.ToLower(simpleRe.ReplaceAllString(name, "")) }

// Tokens lists the tokens of a format.
func Tokens(format string) []Token {
	var out []Token
	m, _ := titleRe.FindStringMatch(format)
	for m != nil {
		g := func(name string) string {
			// both prefix groups share a name; the token's is the last capture
			c := m.GroupByName(name).Captures
			if len(c) == 0 {
				return ""
			}
			return c[len(c)-1].String()
		}
		t := Token{Text: m.String(), Separator: g("separator"), Suffix: g("suffix"), Name: g("token"),
			Format: g("customFormat"), index: m.RuneIndex, length: m.RuneLength}
		if tag := m.GroupByName("tag"); tag.RuneLength > 0 {
			t.Tag = tag.String()
		}
		if c := m.GroupByName("prefix").Captures; len(c) > 0 {
			t.Prefix = c[len(c)-1].String()
		}
		out = append(out, t)
		m, _ = titleRe.FindNextMatch(m)
	}
	return out
}

// Strip removes the tokens of a format, leaving its literal text.
func Strip(format string) string {
	toks := Tokens(format)
	var b strings.Builder
	last := 0
	runes := []rune(format) // regexp2 indexes runes
	for _, t := range toks {
		b.WriteString(string(runes[last:t.index]))
		last = t.index + t.length
	}
	b.WriteString(string(runes[last:]))
	return b.String()
}

// Token sets per format, as keys.
var (
	seriesTitleTokens = []string{"Series Title", "Series CleanTitle", "Series TitleYear", "Series CleanTitleYear",
		"Series TitleWithoutYear", "Series CleanTitleWithoutYear", "Series TitleThe", "Series CleanTitleThe",
		"Series TitleTheYear", "Series CleanTitleTheYear", "Series TitleTheWithoutYear", "Series CleanTitleTheWithoutYear",
		"Series TitleFirstCharacter", "Series Year", "Year", "ImdbId", "TvdbId", "TmdbId", "Series ProviderId"}
	movieTitleTokens = []string{"Movie Title", "Movie CleanTitle", "Movie TitleThe", "Movie CleanTitleThe",
		"Movie TitleFirstCharacter", "Release Year", "Year", "ImdbId", "TmdbId"}
	fileTokenNames = []string{"Quality Full", "Quality Title", "Quality Proper", "Quality Real", "Release Group",
		"Original Title", "Original Filename", "Custom Formats", "Custom Format",
		"MediaInfo Video", "MediaInfo VideoCodec", "MediaInfo VideoBitDepth", "MediaInfo VideoDynamicRange",
		"MediaInfo VideoDynamicRangeType", "MediaInfo Audio", "MediaInfo AudioCodec", "MediaInfo AudioChannels",
		"MediaInfo AudioLanguages", "MediaInfo AudioLanguagesAll", "MediaInfo SubtitleLanguages",
		"MediaInfo SubtitleLanguagesAll", "MediaInfo Simple", "MediaInfo Full"}
	episodeTokens = []string{"season", "episode", "absolute", "Air Date", "Episode Title", "Episode CleanTitle"}
)

// Allowed returns the token keys a format accepts: "series" (folder),
// "season", "episode" (all episode formats), "movieFolder" or "movie".
func Allowed(kind string) map[string]bool {
	var names []string
	switch kind {
	case "series":
		names = seriesTitleTokens
	case "season":
		names = []string{"season"}
	case "episode":
		names = append(append(append([]string{}, seriesTitleTokens...), episodeTokens...), fileTokenNames...)
	case "movieFolder":
		names = movieTitleTokens
	case "movie":
		names = append(append([]string{"Edition Tags", "MediaInfo 3D"}, movieTitleTokens...), fileTokenNames...)
	}
	out := map[string]bool{}
	for _, n := range names {
		out[Key(n)] = true
	}
	return out
}
