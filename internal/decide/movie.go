package decide

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ratatosk/internal/indexer"
	"ratatosk/internal/parse"
)

// Port of Radarr ParsingService.Map / MovieService.FindByTitle (RSS path).

// romanNumerals are Radarr's arabic -> roman mappings 1..20, in order.
var romanNumerals = func() [][2]string {
	var out [][2]string
	for n := 1; n <= 20; n++ {
		out = append(out, [2]string{strconv.Itoa(n), roman(n)})
	}
	return out
}()

func roman(n int) string {
	vals := []int{10, 9, 5, 4, 1}
	syms := []string{"X", "IX", "V", "IV", "I"}
	var b strings.Builder
	for i, v := range vals {
		for n >= v {
			b.WriteString(syms[i])
			n -= v
		}
	}
	return b.String()
}

// MapMovie finds the movie a parsed release is for, nil when none.
func (l *Library) MapMovie(r *parse.Result, rel *indexer.Release) (*Movie, error) {
	if rel == nil {
		rel = &indexer.Release{}
	}
	yearOK := func(m *Movie) bool { return r.Year < 1800 || m.Year == r.Year }
	if rel.ImdbID != "" && rel.ImdbID != "0" {
		for _, m := range l.Movies {
			if m.ImdbID == rel.ImdbID && yearOK(m) {
				return m, nil
			}
		}
	}
	if rel.TmdbID > 0 {
		for _, m := range l.Movies {
			if m.TmdbID == rel.TmdbID && yearOK(m) {
				return m, nil
			}
		}
	}
	titles := r.Titles
	if len(titles) == 0 {
		titles = []string{r.Title}
	}
	cands, other := l.titleCandidates(titles)
	year := 0
	if r.Year > 1800 {
		year = r.Year
	}
	return findByTitle(titles, year, other, cands)
}

func (l *Library) titleCandidates(titles []string) ([]*Movie, []string) {
	var lookup, other []string
	for _, t := range titles {
		clean := strings.ToLower(parse.CleanMovieTitle(t))
		romanT, arabicT := clean, clean
		for _, rn := range romanNumerals {
			romanT = strings.ReplaceAll(romanT, rn[0], rn[1])
			arabicT = strings.ReplaceAll(arabicT, rn[1], rn[0])
		}
		romanT = strings.ToLower(romanT)
		other = append(other, arabicT, romanT)
		lookup = append(lookup, clean, arabicT, romanT)
	}
	var out []*Movie
	for _, m := range l.Movies {
		hit := slices.Contains(lookup, m.CleanTitle) || (m.CleanOriginal != "" && slices.Contains(lookup, m.CleanOriginal))
		for _, a := range m.AltTitles {
			hit = hit || slices.Contains(lookup, a)
		}
		if hit {
			out = append(out, m)
		}
	}
	return out, other
}

func findByTitle(titles []string, year int, other []string, cands []*Movie) (*Movie, error) {
	var clean []string
	for _, t := range titles {
		clean = append(clean, strings.ToLower(parse.CleanMovieTitle(t)))
	}
	withYear := func(f func(*Movie) bool) []*Movie {
		var out []*Movie
		for _, m := range cands {
			if f(m) && (year == 0 || m.Year == year) {
				out = append(out, m)
			}
		}
		return out
	}
	res := withYear(func(m *Movie) bool {
		return slices.Contains(clean, m.CleanTitle) || (m.CleanOriginal != "" && slices.Contains(clean, m.CleanOriginal))
	})
	if len(res) == 0 {
		res = withYear(func(m *Movie) bool { return slices.Contains(other, m.CleanTitle) })
	}
	if len(res) == 0 {
		res = withYear(func(m *Movie) bool {
			return slices.ContainsFunc(m.AltTitles, func(a string) bool { return slices.Contains(clean, a) || slices.Contains(other, a) })
		})
	}
	switch len(res) {
	case 0:
		return nil, nil
	case 1:
		return res[0], nil
	}
	return nil, fmt.Errorf("expected one movie, found %d", len(res))
}
