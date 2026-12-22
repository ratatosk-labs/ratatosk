package decide

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/indexer"
	"ratatosk/internal/parse"
)

// Port of Sonarr ParsingService (RSS path: no search criteria).

// SeriesMatch is Sonarr's RemoteEpisode mapping result.
type SeriesMatch struct {
	Series       *Series
	Episodes     []*Episode
	SceneMapping *metadata.SceneMapping
	Ambiguous    []*Series
}

func (l *Library) findAllByTitle(title string) []*Series {
	return preferClean(l.filterSeries(parse.CleanTitle(title), 0), parse.CleanTitle(title))
}

func (l *Library) findAllByTitleYear(title string, year int) []*Series {
	return preferClean(l.filterSeries(parse.CleanTitle(title), year), parse.CleanTitle(title))
}

func (l *Library) filterSeries(clean string, year int) []*Series {
	clean = strings.ToLower(clean)
	var out []*Series
	for _, s := range l.Series {
		if (s.CleanTitle == clean || (s.CleanOriginal != "" && s.CleanOriginal == clean)) && (year == 0 || s.Year == year) {
			out = append(out, s)
		}
	}
	return out
}

func preferClean(ss []*Series, clean string) []*Series {
	if len(ss) <= 1 {
		return ss
	}
	var exact []*Series
	for _, s := range ss {
		if s.CleanTitle == clean {
			exact = append(exact, s)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return ss
}

func (l *Library) seriesByTvdb(id int) *Series {
	for _, s := range l.Series {
		if s.TvdbID == id {
			return s
		}
	}
	return nil
}

func (l *Library) seriesWhere(f func(*Series) bool) []*Series {
	var out []*Series
	for _, s := range l.Series {
		if f(s) {
			out = append(out, s)
		}
	}
	return out
}

// findByTitleInexact finds the series whose clean title appears earliest
// (then longest) in title (SeriesService.FindByTitleInexact).
func (l *Library) findByTitleInexact(title string) *Series {
	clean := parse.CleanTitle(title)
	type cand struct {
		pos, length int
		s           *Series
	}
	var cands []cand
	for _, s := range l.Series {
		for _, t := range []string{s.CleanTitle, s.CleanOriginal} {
			if t == "" {
				continue
			}
			if p := strings.Index(clean, t); p >= 0 {
				cands = append(cands, cand{p, len(t), s})
			}
		}
	}
	if len(cands) == 0 {
		return nil
	}
	distinct := map[int64]bool{}
	for _, c := range cands {
		distinct[c.s.ID] = true
	}
	if len(distinct) == 1 {
		return cands[0].s
	}
	slices.SortStableFunc(cands, func(a, b cand) int {
		if a.pos != b.pos {
			return a.pos - b.pos
		}
		return b.length - a.length
	})
	for _, c := range cands[1:] {
		if c.pos == cands[0].pos && c.length == cands[0].length && c.s != cands[0].s {
			return nil // several series match equally
		}
	}
	return cands[0].s
}

type ambiguous struct{ list []*Series }

func (a *ambiguous) add(ss []*Series) {
	for _, s := range ss {
		if !slices.Contains(a.list, s) {
			a.list = append(a.list, s)
		}
	}
}

func (a *ambiguous) selectTitle(ss []*Series) *Series {
	if len(ss) == 1 {
		return ss[0]
	}
	a.add(ss)
	return nil
}

func (a *ambiguous) selectByID(ss []*Series, seriesTitle string) *Series {
	if len(ss) <= 1 {
		if len(ss) == 1 {
			return ss[0]
		}
		return nil
	}
	if clean := parse.CleanTitle(seriesTitle); strings.TrimSpace(clean) != "" {
		var hit []*Series
		for _, s := range ss {
			if s.CleanTitle == clean || s.CleanOriginal == clean {
				hit = append(hit, s)
			}
		}
		if len(hit) == 1 {
			return hit[0]
		}
	}
	a.add(ss)
	return nil
}

func firstSeason(r *parse.Result) int {
	if len(r.Seasons) == 0 {
		return -1
	}
	return r.Seasons[0]
}

// MapSeries maps a parsed release to a series and episodes (ParsingService.Map).
func (l *Library) MapSeries(r *parse.Result, rel *indexer.Release) (*SeriesMatch, error) {
	return l.mapSeries(r, rel, nil)
}

// mapSeries maps to want when a search found it (see searchSeries).
func (l *Library) mapSeries(r *parse.Result, rel *indexer.Release, want *Series) (*SeriesMatch, error) {
	mapping, err := l.Scenes.FindSceneMapping(r.Title, r.ReleaseTitle, firstSeason(r))
	if err != nil {
		return nil, err
	}
	m := &SeriesMatch{SceneMapping: mapping}
	amb := &ambiguous{}
	m.Series = want
	if m.Series == nil {
		m.Series = l.findSeries(r, rel, mapping, amb)
	}
	if m.Series == nil {
		m.Ambiguous = amb.list
		return m, nil
	}
	if m.Series.ownNumbering() {
		mapping, m.SceneMapping = nil, nil
	}
	m.Episodes, err = l.episodes(r, m.Series, mapping)
	return m, err
}

// MapEpisodes maps a parse result to episodes of a known series, as Sonarr
// does for the files of a tracked download.
func (l *Library) MapEpisodes(r *parse.Result, s *Series) ([]*Episode, error) {
	mapping, err := l.Scenes.FindSceneMapping(r.Title, r.ReleaseTitle, firstSeason(r))
	if err != nil || (mapping != nil && mapping.TvdbID != s.SceneTvdb()) {
		mapping = nil
	}
	return l.episodes(r, s, mapping)
}

func (l *Library) episodes(r *parse.Result, s *Series, mapping *metadata.SceneMapping) ([]*Episode, error) {
	hasSeason := len(r.Seasons) > 0
	season := firstSeason(r)
	mapped, hasMapped := season, hasSeason
	sceneSource := !s.ownNumbering() // own numbering: numbers as the release states
	if mapping != nil {
		mapped, hasMapped = mapSeasonNumber(mapping, season, hasSeason, r.IsSeasonTitle)
		if mapping.SceneOrigin == "tvdb" {
			sceneSource = false
		}
	}
	if hasMapped && !(r.AirDate != "" && s.Type == "standard") {
		return l.getEpisodes(r, s, mapped, sceneSource)
	}
	return nil, nil
}

func mapSeasonNumber(m *metadata.SceneMapping, season int, has, isSeasonTitle bool) (int, bool) {
	mapped := season
	if m.Season != nil && *m.Season >= 0 && m.SceneSeason != nil && has && *m.SceneSeason <= season {
		mapped += *m.Season - *m.SceneSeason
	}
	if isSeasonTitle {
		if n := m.SceneSeasonOr(m.SeasonOr(-1)); n >= 0 {
			mapped, has = n, true
		}
	}
	if m.SceneOrigin != "tvdb" && m.Type == "XemService" && m.SceneSeasonOr(-1) >= 0 && has && season == 1 && *m.SceneSeason != season {
		mapped = *m.SceneSeason
	}
	return mapped, has
}

func (l *Library) findSeries(r *parse.Result, rel *indexer.Release, mapping *metadata.SceneMapping, amb *ambiguous) *Series {
	if mapping != nil && l.sceneFits(mapping) {
		return l.seriesByTvdb(mapping.TvdbID)
	}
	s := amb.selectTitle(l.findAllByTitle(r.Title))
	if s == nil && r.Titles != nil {
		s = l.byAllTitles(r, amb)
	}
	if s == nil && r.Year > 0 {
		s = amb.selectTitle(l.findAllByTitleYear(r.TitleWithoutYear, r.Year))
		if s == nil {
			s = l.aliasTitleAndYear(r)
		}
	}
	if rel == nil {
		rel = &indexer.Release{}
	}
	if s == nil && rel.TvdbID > 0 {
		s = l.seriesByTvdb(rel.TvdbID)
	}
	if s == nil && rel.ImdbID != "" && rel.TvdbID <= 0 {
		s = amb.selectByID(l.seriesWhere(func(x *Series) bool { return x.ImdbID == rel.ImdbID }), r.Title)
	}
	if s == nil && rel.TmdbID > 0 && rel.TvdbID <= 0 {
		s = amb.selectByID(l.seriesWhere(func(x *Series) bool { return x.TmdbID == rel.TmdbID }), r.Title)
	}
	return s
}

// byAllTitles matches each of the release's titles; all must agree (GetSeriesByAllTitles).
func (l *Library) byAllTitles(r *parse.Result, amb *ambiguous) *Series {
	var found *Series
	foundTvdb := 0
	for _, t := range r.Titles {
		var s *Series
		if r.Year > 0 {
			s = amb.selectTitle(l.findAllByTitleYear(t, r.Year))
			if s == nil {
				s = amb.selectTitle(l.findAllByTitle(fmt.Sprintf("%s %d", t, r.Year)))
			}
		} else {
			s = amb.selectTitle(l.findAllByTitle(t))
		}
		tvdb := 0
		if s != nil {
			tvdb = s.TvdbID
		} else {
			tvdb = l.sceneTvdb(t, r.ReleaseTitle, firstSeason(r))
		}
		if tvdb == 0 {
			continue
		}
		if foundTvdb != 0 && tvdb != foundTvdb {
			return nil
		}
		if found == nil {
			found = s
		}
		foundTvdb = tvdb
	}
	if found == nil && foundTvdb != 0 {
		found = l.seriesByTvdb(foundTvdb)
	}
	return found
}

func (l *Library) aliasTitleAndYear(r *parse.Result) *Series {
	tvdb := l.sceneTvdb(r.TitleWithoutYear, r.ReleaseTitle, firstSeason(r))
	if tvdb == 0 {
		return nil
	}
	if s := l.seriesByTvdb(tvdb); s != nil && s.Year == r.Year {
		return s
	}
	return nil
}

func (l *Library) getEpisodes(r *parse.Result, s *Series, mapped int, sceneSource bool) ([]*Episode, error) {
	switch {
	case r.FullSeason && r.MultiSeason:
		return l.multiSeasonEpisodes(r, s, sceneSource), nil
	case r.FullSeason:
		return seasonEpisodes(s, mapped, sceneSource), nil
	case r.AirDate != "":
		e, err := dailyEpisode(s, r.AirDate, r.DailyPart)
		if e == nil {
			return nil, err
		}
		return []*Episode{e}, err
	case len(r.Absolute) > 0:
		return l.animeEpisodes(s, r, sceneSource), nil
	case isPossibleSceneSeasonSpecial(r):
		if sp := l.specialEpisodeTitle(r, r.ReleaseTitle, s); sp != nil {
			return standardEpisodes(s, sp, sp.Seasons[0], false), nil
		}
	}
	if r.Special && mapped != 0 {
		return nil, nil
	}
	return standardEpisodes(s, r, mapped, sceneSource), nil
}

func isPossibleSceneSeasonSpecial(r *parse.Result) bool {
	first := 0
	if len(r.Seasons) > 0 {
		first = r.Seasons[0]
	}
	return first != 0 && len(r.Episodes) == 1 && r.Episodes[0] == 0
}

// IsPossibleSpecialEpisode is ParsedEpisodeInfo.IsPossibleSpecialEpisode.
func IsPossibleSpecialEpisode(r *parse.Result) bool {
	if r == nil {
		return false
	}
	first := -1
	if len(r.Seasons) > 0 {
		first = r.Seasons[0]
	}
	title := strings.TrimSpace(r.Title) != ""
	return (r.AirDate == "" && !title && (len(r.Episodes) == 0 || first == 0)) || (title && r.Special) ||
		(len(r.Episodes) == 1 && r.Episodes[0] == 0)
}

func seasonEpisodes(s *Series, season int, sceneSource bool) []*Episode {
	if s.SceneNumbering && sceneSource {
		if eps := episodesWhere(s, func(e *Episode) bool { return e.SceneSeason != nil && *e.SceneSeason == season }); len(eps) > 0 {
			return eps
		}
	}
	return episodesWhere(s, func(e *Episode) bool { return e.Season == season })
}

func episodesWhere(s *Series, f func(*Episode) bool) []*Episode {
	var out []*Episode
	for _, e := range s.Episodes {
		if f(e) {
			out = append(out, e)
		}
	}
	return out
}

func findEpisode(s *Series, season, number int) *Episode {
	for _, e := range s.Episodes {
		if e.Season == season && e.Number == number {
			return e
		}
	}
	return nil
}

func sceneNumbered(s *Series, season, number int) []*Episode {
	return episodesWhere(s, func(e *Episode) bool {
		return e.SceneSeason != nil && *e.SceneSeason == season && e.SceneEpisode != nil && *e.SceneEpisode == number
	})
}

func (l *Library) multiSeasonEpisodes(r *parse.Result, s *Series, sceneSource bool) []*Episode {
	mappings := map[int]*metadata.SceneMapping{}
	if sceneSource {
		mappings = l.Scenes.FindSceneMappings(r.Title, r.ReleaseTitle, s.TvdbID, r.Seasons)
	}
	var out []*Episode
	for _, n := range r.Seasons {
		mapped, src := n, sceneSource
		if m := mappings[n]; m != nil {
			mapped, _ = mapSeasonNumber(m, n, true, false)
			src = m.SceneOrigin != "tvdb"
		}
		var eps []*Episode
		if s.SceneNumbering && src {
			eps = episodesWhere(s, func(e *Episode) bool { return e.SceneSeason != nil && *e.SceneSeason == mapped })
		}
		if len(eps) == 0 {
			eps = episodesWhere(s, func(e *Episode) bool { return e.Season == mapped })
		}
		for _, e := range eps {
			if !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}
	return out
}

// dailyEpisode is EpisodeService.FindEpisode(seriesId, airDate, part).
func dailyEpisode(s *Series, airDate string, part int) (*Episode, error) {
	eps := episodesWhere(s, func(e *Episode) bool { return e.AirDate == airDate })
	switch {
	case len(eps) == 0:
		return nil, nil
	case len(eps) == 1:
		return eps[0], nil
	}
	var regular []*Episode
	for _, e := range eps {
		if e.Season > 0 {
			regular = append(regular, e)
		}
	}
	if len(regular) == 1 && part == 0 {
		return regular[0], nil
	}
	if part > 0 && part <= len(regular) {
		slices.SortStableFunc(regular, func(a, b *Episode) int {
			if a.Season != b.Season {
				return a.Season - b.Season
			}
			return a.Number - b.Number
		})
		return regular[part-1], nil
	}
	return nil, fmt.Errorf("multiple episodes with the same air date %s", airDate)
}

func (l *Library) animeEpisodes(s *Series, r *parse.Result, sceneSource bool) []*Episode {
	sceneSeason, hasSceneSeason := l.Scenes.SceneSeasonNumber(r.Title, r.ReleaseTitle)
	var out []*Episode
	for _, abs := range r.Absolute {
		var eps []*Episode
		switch {
		case r.Special:
			if e := findEpisode(s, 0, abs); e != nil {
				eps = []*Episode{e}
			}
		case sceneSource && hasSceneSeason:
			eps = sceneNumbered(s, sceneSeason, abs)
			if len(eps) == 0 {
				if e := findEpisode(s, sceneSeason, abs); e != nil {
					eps = []*Episode{e}
				}
			}
		case sceneSource && len(r.Seasons) > 0 && r.Seasons[0] > 1 && len(r.Episodes) == 0:
			eps = sceneNumbered(s, r.Seasons[0], abs)
			if len(eps) == 0 {
				if e := findEpisode(s, r.Seasons[0], abs); e != nil {
					eps = []*Episode{e}
				}
			}
		case sceneSource:
			eps = episodesWhere(s, func(e *Episode) bool { return e.SceneAbsolute != nil && *e.SceneAbsolute == abs })
			if len(eps) > 1 {
				eps = nil
			}
		}
		if len(eps) == 0 {
			if hit := episodesWhere(s, func(e *Episode) bool { return e.Absolute == abs }); len(hit) == 1 {
				eps = hit
			}
		}
		out = append(out, eps...)
	}
	return out
}

func standardEpisodes(s *Series, r *parse.Result, mapped int, sceneSource bool) []*Episode {
	var out []*Episode
	for _, n := range r.Episodes {
		if s.SceneNumbering && sceneSource {
			if eps := sceneNumbered(s, mapped, n); len(eps) > 0 {
				out = append(out, eps...)
				continue
			}
		}
		if e := findEpisode(s, mapped, n); e != nil {
			out = append(out, e)
		}
	}
	return out
}

// specialEpisodeTitle finds a season 0 episode named in the release title
// (ParseSpecialEpisodeTitle with a known series).
func (l *Library) specialEpisodeTitle(r *parse.Result, releaseTitle string, s *Series) *parse.Result {
	if r != nil && isPossibleSceneSeasonSpecial(r) && s.SceneNumbering {
		if len(sceneNumbered(s, r.Seasons[0], 0)) > 0 {
			return r
		}
	}
	e := findEpisodeByTitle(s, 0, releaseTitle)
	if e == nil {
		return nil
	}
	info := parse.Info("series", releaseTitle)
	return &parse.Result{Title: s.Title, TitleWithoutYear: s.Title, ReleaseTitle: releaseTitle,
		Seasons: []int{e.Season}, Episodes: []int{e.Number}, Absolute: []int{}, Special: true,
		Quality: info.Quality, Group: info.Group, Languages: info.Languages}
}

// SpecialEpisode resolves releases that may name a special by its title
// (ParseSpecialEpisodeTitle without search criteria).
func (l *Library) SpecialEpisode(r *parse.Result, rel *indexer.Release) *parse.Result {
	s := l.seriesFromTitle(rel.Title)
	if s == nil {
		s = l.findByTitleInexact(rel.Title)
	}
	if s == nil && rel.TvdbID > 0 {
		s = l.seriesByTvdb(rel.TvdbID)
	}
	amb := &ambiguous{}
	title := ""
	if r != nil {
		title = r.Title
	}
	if s == nil && rel.ImdbID != "" {
		s = amb.selectByID(l.seriesWhere(func(x *Series) bool { return x.ImdbID == rel.ImdbID }), title)
	}
	if s == nil && rel.TmdbID > 0 {
		s = amb.selectByID(l.seriesWhere(func(x *Series) bool { return x.TmdbID == rel.TmdbID }), title)
	}
	if s == nil {
		return nil
	}
	return l.specialEpisodeTitle(r, rel.Title, s)
}

// seriesFromTitle is ParsingService.GetSeries(title).
func (l *Library) seriesFromTitle(title string) *Series {
	amb := &ambiguous{}
	r, ok := parse.Series(title)
	if !ok {
		return amb.selectTitle(l.findAllByTitle(title))
	}
	if tvdb := l.sceneTvdb(r.Title, r.ReleaseTitle, firstSeason(r)); tvdb != 0 {
		return l.seriesByTvdb(tvdb)
	}
	s := amb.selectTitle(l.findAllByTitle(r.Title))
	if s == nil && r.Titles != nil {
		s = l.byAllTitles(r, amb)
	}
	if s == nil {
		s = amb.selectTitle(l.findAllByTitleYear(r.TitleWithoutYear, r.Year))
	}
	return s
}

// findEpisodeByTitle is EpisodeService.FindEpisodeByTitle.
func findEpisodeByTitle(s *Series, season int, releaseTitle string) *Episode {
	norm := parse.NormalizeEpisodeTitle(releaseTitle)
	cleanNorm := parse.CleanTitle(norm)
	type hit struct {
		pos, length int
		e           *Episode
	}
	var hits []hit
	for _, e := range s.Episodes {
		if e.Season != season || e.Title == "" {
			continue
		}
		et := parse.NormalizeEpisodeTitle(e.Title)
		n := len([]rune(et))
		if p := runeIndexFold(norm, et); p >= 0 {
			hits = append(hits, hit{p, n, e})
		}
		if p := runeIndexFold(cleanNorm, parse.CleanTitle(et)); p >= 0 {
			hits = append(hits, hit{p, n, e})
		}
	}
	if len(hits) == 0 {
		return nil
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.pos != b.pos {
			return a.pos - b.pos
		}
		return b.length - a.length
	})
	return hits[0].e
}

func runeIndexFold(s, sub string) int {
	i := strings.Index(strings.ToLower(s), strings.ToLower(sub))
	if i < 0 {
		return -1
	}
	return len([]rune(strings.ToLower(s)[:i]))
}
