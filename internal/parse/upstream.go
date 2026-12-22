package parse

import (
	"time"

	"github.com/dlclark/regexp2/v2"
)

type upstreamRegex struct {
	re   *regexp2.Regexp
	repl *string // RegexReplace replacement; nil for a plain Regex
}

func ptr(s string) *string { return &s }

// Release titles come from indexers; bound backtracking on hostile input.
const matchTimeout = 250 * time.Millisecond

func compile(key string) []*regexp2.Regexp {
	defs, ok := upstreamRegexes[key]
	if !ok {
		panic("parse: no upstream regex " + key)
	}
	out := make([]*regexp2.Regexp, len(defs))
	for i, d := range defs {
		d.re.MatchTimeout = matchTimeout
		out[i] = d.re
	}
	return out
}

// rx returns the single regex declared as key ("<app>/<Class>.<Field>").
func rx(key string) *regexp2.Regexp {
	res := compile(key)
	if len(res) != 1 {
		panic("parse: " + key + " is not a single regex")
	}
	return res[0]
}

type replacer struct {
	re   *regexp2.Regexp
	with string
}

func replacers(key string) []replacer {
	res := compile(key)
	out := make([]replacer, len(res))
	for i, re := range res {
		out[i] = replacer{re, *upstreamRegexes[key][i].repl}
	}
	return out
}

func (r replacer) replace(s string) string {
	out, err := r.re.Replace(s, r.with, -1, -1)
	if err != nil {
		return s
	}
	return out
}

// tryReplace mirrors RegexReplace.TryReplace: it reports whether the regex
// matched and always applies the replacement.
func (r replacer) tryReplace(s *string) bool {
	out := r.replace(*s)
	if out != *s {
		*s = out
		return true
	}
	return isMatch(r.re, *s) // unchanged: matched only if the replacement equals the match
}

func isMatch(re *regexp2.Regexp, s string) bool {
	ok, err := re.MatchString(s)
	return err == nil && ok
}

func match(re *regexp2.Regexp, s string) *regexp2.Match {
	m, err := re.FindStringMatch(s)
	if err != nil {
		return nil
	}
	return m
}

// matches returns every successive match, like .NET Regex.Matches.
func matches(re *regexp2.Regexp, s string) []*regexp2.Match {
	var out []*regexp2.Match
	m, err := re.FindStringMatch(s)
	for err == nil && m != nil {
		out = append(out, m)
		m, err = re.FindNextMatch(m)
	}
	return out
}

// group returns the named group of m; a nil m or missing group yields a
// group with no captures.
func group(m *regexp2.Match, name string) *regexp2.Group {
	if m == nil {
		return &regexp2.Group{}
	}
	if g := m.GroupByName(name); g != nil {
		return g
	}
	return &regexp2.Group{}
}

func ok(g *regexp2.Group) bool { return len(g.Captures) > 0 }

// end is the index just past the group's last capture (.NET EndIndex()).
func end(g *regexp2.Group) int {
	if !ok(g) {
		return 0
	}
	c := g.Captures[len(g.Captures)-1]
	return c.RuneIndex + c.RuneLength
}

// lastMatch is Matches(s).LastOrDefault().
func lastMatch(re *regexp2.Regexp, s string) *regexp2.Match {
	ms := matches(re, s)
	if len(ms) == 0 {
		return nil
	}
	return ms[len(ms)-1]
}

// split is .NET Regex.Split without capture groups.
func split(re *regexp2.Regexp, s string) []string {
	rs := []rune(s)
	var out []string
	prev := 0
	for _, m := range matches(re, s) {
		out = append(out, string(rs[prev:m.RuneIndex]))
		prev = m.RuneIndex + m.RuneLength
	}
	return append(out, string(rs[prev:]))
}
