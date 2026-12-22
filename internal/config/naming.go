package config

import (
	"regexp"
	"slices"
	"strings"

	"ratatosk/internal/naming"
)

var numericTokens = []string{"season", "episode", "absolute"}

var zeros = regexp.MustCompile(`^0+$`)

type template struct {
	path, value, kind string // kind: a naming.Allowed set
	// needs lists alternatives; each alternative is a set of required token keys.
	needs [][]string
}

func (n Naming) validate() []error {
	tpls := []template{
		{"naming.series", n.Series, "series", nil},
		{"naming.season", n.Season, "season", [][]string{{"season"}}},
		{"naming.episode", n.Episode, "episode", [][]string{{"season", "episode"}}},
		{"naming.daily", n.Daily, "episode", [][]string{{"airdate"}, {"season", "episode"}}},
		{"naming.anime", n.Anime, "episode", [][]string{{"absolute"}, {"season", "episode"}}},
		{"naming.movieFolder", n.MovieFolder, "movieFolder", nil},
		{"naming.movie", n.Movie, "movie", nil},
	}
	var errs []error
	for _, t := range tpls {
		errs = append(errs, t.validate()...)
	}
	return errs
}

func (t template) validate() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, errf(t.path, format, args...)) }
	if strings.TrimSpace(t.value) == "" {
		add("is required")
		return errs
	}
	if strings.ContainsAny(t.value, `/\`) {
		add("must not contain path separators")
	}
	allowed := naming.Allowed(t.kind)
	used := map[string]bool{}
	for _, tok := range naming.Tokens(t.value) {
		k := tok.Key()
		switch {
		case !allowed[k]:
			add("unknown token %s", tok.Text)
		case slices.Contains(numericTokens, k) && tok.Format != "" && !zeros.MatchString(tok.Format):
			add("token %s takes only a zero padding like :00", tok.Text)
		}
		used[k] = true
	}
	if strings.ContainsAny(naming.Strip(t.value), "{}") {
		add("unbalanced or malformed braces in %q", t.value)
	}
	if len(t.needs) > 0 && !slices.ContainsFunc(t.needs, func(set []string) bool {
		return !slices.ContainsFunc(set, func(tok string) bool { return !used[tok] })
	}) {
		var alts []string
		for _, set := range t.needs {
			alts = append(alts, "{"+strings.Join(set, "} + {")+"}")
		}
		add("must contain %s", strings.Join(alts, " or "))
	}
	return errs
}
