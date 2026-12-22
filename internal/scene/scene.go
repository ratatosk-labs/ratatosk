// Package scene matches release titles to series by their scene names
// (Sonarr SceneMappingService), from the names the metadata package fetches.
package scene

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dlclark/regexp2/v2"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/parse"
)

func orNeg(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

// ErrAmbiguousMapping is Sonarr's InvalidSceneMappingException: a title maps to
// several series.
var ErrAmbiguousMapping = errors.New("scene mapping matches several series")

// Scenes indexes scene mappings (SceneMappingService).
type Scenes struct {
	byTerm  map[string][]*metadata.SceneMapping
	byTvdb  map[int][]*metadata.SceneMapping
	filters map[*metadata.SceneMapping]*regexp2.Regexp // compiled FilterRegex
}

// New indexes mappings; ones without title or search term are dropped.
func New(mappings []*metadata.SceneMapping) *Scenes {
	s := &Scenes{byTerm: map[string][]*metadata.SceneMapping{}, byTvdb: map[int][]*metadata.SceneMapping{},
		filters: map[*metadata.SceneMapping]*regexp2.Regexp{}}
	for _, m := range mappings {
		if strings.TrimSpace(m.Title) == "" || strings.TrimSpace(m.SearchTerm) == "" || m.MappingID == "" {
			continue
		}
		term := parse.CleanTitle(m.Title)
		if m.FilterRegex != "" {
			if re, err := regexp2.Compile(m.FilterRegex, regexp2.None); err == nil {
				re.MatchTimeout = 100 * time.Millisecond
				s.filters[m] = re
			}
		}
		s.byTerm[term] = append(s.byTerm[term], m)
		s.byTvdb[m.TvdbID] = append(s.byTvdb[m.TvdbID], m)
	}
	return s
}

// ByTvdb returns a series' mappings.
func (s *Scenes) ByTvdb(id int) []*metadata.SceneMapping {
	if s == nil {
		return nil
	}
	return s.byTvdb[id]
}

// FindSceneMapping returns the mapping for a parsed series title, or nil.
func (s *Scenes) FindSceneMapping(seriesTitle, releaseTitle string, sceneSeason int) (*metadata.SceneMapping, error) {
	if strings.TrimSpace(seriesTitle) == "" {
		return nil, nil
	}
	ms := s.findMappings(seriesTitle, releaseTitle)
	if ms == nil {
		return nil, nil
	}
	ms = filterBySeason(ms, sceneSeason)
	var distinct []*metadata.SceneMapping
	for _, m := range ms {
		if !slices.ContainsFunc(distinct, func(d *metadata.SceneMapping) bool { return d.TvdbID == m.TvdbID }) {
			distinct = append(distinct, m)
		}
	}
	switch len(distinct) {
	case 0:
		return nil, nil
	case 1:
		return distinct[0], nil
	}
	return nil, fmt.Errorf("%w: %q", ErrAmbiguousMapping, releaseTitle)
}

// FindTvdbID is FindSceneMapping's TVDB id, 0 when none.
func (s *Scenes) FindTvdbID(seriesTitle, releaseTitle string, sceneSeason int) (int, error) {
	m, err := s.FindSceneMapping(seriesTitle, releaseTitle, sceneSeason)
	if m == nil {
		return 0, err
	}
	return m.TvdbID, err
}

// FindSceneMappings maps each scene season to the series' mapping for it.
func (s *Scenes) FindSceneMappings(seriesTitle, releaseTitle string, tvdbID int, sceneSeasons []int) map[int]*metadata.SceneMapping {
	out := map[int]*metadata.SceneMapping{}
	if strings.TrimSpace(seriesTitle) == "" {
		return out
	}
	var ms []*metadata.SceneMapping
	for _, m := range s.findMappings(seriesTitle, releaseTitle) {
		if m.TvdbID == tvdbID {
			ms = append(ms, m)
		}
	}
	if len(ms) == 0 {
		return out
	}
	for _, n := range sceneSeasons {
		if f := filterBySeason(ms, n); len(f) > 0 {
			out[n] = f[0]
		}
	}
	return out
}

// SceneSeasonNumber is GetSceneSeasonNumber: the scene season the title implies.
func (s *Scenes) SceneSeasonNumber(seriesTitle, releaseTitle string) (int, bool) {
	m, _ := s.FindSceneMapping(seriesTitle, releaseTitle, -1)
	if m == nil || m.SceneSeason == nil {
		return 0, false
	}
	return *m.SceneSeason, true
}

func (s *Scenes) findMappings(seriesTitle, releaseTitle string) []*metadata.SceneMapping {
	if s == nil {
		return nil
	}
	cands, ok := s.byTerm[parse.CleanTitle(seriesTitle)]
	if !ok {
		return nil
	}
	cands = s.filterByRegex(cands, releaseTitle)
	if len(cands) <= 1 {
		return cands
	}
	var exact []*metadata.SceneMapping
	for _, m := range cands {
		if m.Title == seriesTitle {
			exact = append(exact, m)
		}
	}
	if len(exact) > 0 {
		slices.SortStableFunc(exact, func(a, b *metadata.SceneMapping) int { return cmpNullDesc(a.Season, b.Season) })
		return exact
	}
	closest := slices.Clone(cands)
	slices.SortStableFunc(closest, func(a, b *metadata.SceneMapping) int {
		if d := levenshtein(seriesTitle, a.Title, 10, 1, 10) - levenshtein(seriesTitle, b.Title, 10, 1, 10); d != 0 {
			return d
		}
		return cmpNullDesc(a.Season, b.Season)
	})
	var out []*metadata.SceneMapping
	for _, m := range cands {
		if m.Title == closest[0].Title {
			out = append(out, m)
		}
	}
	return out
}

// cmpNullDesc orders nullable ints descending, nulls last (LINQ
// OrderByDescending on int?).
func cmpNullDesc(a, b *int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return *b - *a
}

func (s *Scenes) filterByRegex(cands []*metadata.SceneMapping, releaseTitle string) []*metadata.SceneMapping {
	var filtered, normal []*metadata.SceneMapping
	for _, m := range cands {
		if strings.TrimSpace(m.FilterRegex) != "" {
			filtered = append(filtered, m)
		} else {
			normal = append(normal, m)
		}
	}
	if strings.TrimSpace(releaseTitle) == "" {
		return normal
	}
	simple := parse.SimplifyTitle(releaseTitle)
	var hit []*metadata.SceneMapping
	for _, m := range filtered {
		if re := s.filters[m]; re != nil {
			if ok, err := re.MatchString(simple); err == nil && ok {
				hit = append(hit, m)
			}
		}
	}
	if len(hit) > 0 {
		return hit
	}
	return normal
}

func filterBySeason(cands []*metadata.SceneMapping, sceneSeason int) []*metadata.SceneMapping {
	var filtered, normal []*metadata.SceneMapping
	for _, m := range cands {
		if orNeg(m.SceneSeason) != -1 && orNeg(m.Season) != -1 {
			filtered = append(filtered, m)
		} else {
			normal = append(normal, m)
		}
	}
	if sceneSeason == -1 || len(filtered) == 0 {
		return normal
	}
	// per title, the mapping with the highest scene season <= sceneSeason
	var out []*metadata.SceneMapping
	best := map[string]int{}
	for _, m := range filtered {
		if *m.SceneSeason > sceneSeason {
			continue
		}
		i, seen := best[m.Title]
		if !seen {
			best[m.Title] = len(out)
			out = append(out, m)
			continue
		}
		cur := out[i]
		if *m.SceneSeason > *cur.SceneSeason || (*m.SceneSeason == *cur.SceneSeason && *m.Season > *cur.Season) {
			out[i] = m
		}
	}
	return out
}

// levenshtein is Sonarr's weighted LevenshteinDistance(text, other, insert, delete, substitute).
func levenshtein(text, other string, costInsert, costDelete, costSubstitute int) int {
	if text == other {
		return 0
	}
	t, o := []rune(text), []rune(other)
	if len(t) == 0 {
		return len(o) * costInsert
	}
	if len(o) == 0 {
		return len(t) * costDelete
	}
	m := make([]int, len(o)+1)
	for i := 1; i < len(m); i++ {
		m[i] = i * costInsert
	}
	for i := range t {
		topLeft := m[0]
		m[0] += costDelete
		for j := range o {
			top, left := m[j], m[j+1]
			sub := topLeft
			if t[i] != o[j] {
				sub += costSubstitute
			}
			topLeft = m[j+1]
			m[j+1] = min(top+costInsert, left+costDelete, sub)
		}
	}
	return m[len(o)]
}
