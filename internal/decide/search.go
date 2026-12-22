package decide

import (
	"slices"

	"ratatosk/internal/indexer"
	"ratatosk/internal/parse"
)

// Criteria is what a search looked for (SearchCriteriaBase). Season and
// Episode are in release (scene) numbering.
type Criteria struct {
	Series          *Series
	Movie           *Movie
	Episodes        []*Episode
	Type            string // as indexer.Query.Type
	Season, Episode int
	IsSeasonSearch  bool // anime episode searched as part of a season
	MonitoredOnly   bool // the missing/cutoff job; user searches ignore monitoring
	UserInvoked     bool
	PacksOnly       bool // a season pack search: other releases are rejected
}

// DecideSearch evaluates a release found by a search (GetSearchDecision).
func (e *Engine) DecideSearch(rel indexer.Release, c *Criteria) *Decision {
	if c.Movie != nil {
		return e.decideMovie(rel, c)
	}
	return e.decideSeries(rel, c)
}

// searchSeries returns the criteria's series when the release names it by
// scene mapping, clean title or indexer ids (ParsingService.GetSeries with
// search criteria), else nil.
func (l *Library) searchSeries(r *parse.Result, rel *indexer.Release, c *Criteria) *Series {
	if c == nil {
		return nil
	}
	s := c.Series
	if tvdb := l.sceneTvdb(r.Title, r.ReleaseTitle, firstSeason(r)); tvdb != 0 {
		if tvdb == s.TvdbID {
			return s
		}
		return nil
	}
	switch {
	case parse.CleanTitle(r.Title) == s.CleanTitle,
		rel.TvdbID > 0 && rel.TvdbID == s.TvdbID,
		rel.ImdbID != "" && rel.ImdbID == s.ImdbID:
		return s
	}
	return nil
}

// seriesSearchSpecs are the DecisionEngine/Specifications/Search checks.
func (d *Decision) seriesSearchSpecs(c *Criteria) {
	r := d.Parsed
	// SeriesSpecification
	if d.Series.ID != c.Series.ID {
		d.reject("WrongSeries", "Wrong series")
	}
	seasonMatches := func() bool {
		if len(r.Seasons) > 0 {
			return slices.Contains(r.Seasons, c.Season)
		}
		return len(d.Episodes) > 0 && d.Episodes[0].Season == c.Season
	}
	switch c.Type {
	case "season": // SeasonMatchSpecification
		if !seasonMatches() {
			d.reject("WrongSeason", "Wrong season")
		}
	case "episode": // SingleEpisodeSearchMatchSpecification
		switch {
		case !seasonMatches():
			d.reject("WrongSeason", "Wrong season")
		case len(r.Episodes) == 0:
			d.reject("FullSeason", "Full season pack")
		case !slices.Contains(r.Episodes, c.Episode):
			d.reject("WrongEpisode", "Wrong episode")
		}
	case "anime":
		if r.FullSeason && !c.IsSeasonSearch {
			d.reject("FullSeason", "Full season pack")
		}
	}
	if c.PacksOnly && !r.FullSeason {
		d.reject("NotSeasonPack", "Not a season pack")
	}
	// EpisodeRequestedSpecification
	if !slices.ContainsFunc(d.Episodes, func(ep *Episode) bool { return slices.Contains(c.Episodes, ep) }) {
		eps := slices.Clone(d.Episodes)
		slices.SortFunc(eps, func(a, b *Episode) int {
			if a.Season != b.Season {
				return a.Season - b.Season
			}
			return a.Number - b.Number
		})
		switch {
		case len(eps) > 1:
			d.reject("WrongEpisode", "Episode wasn't requested: %dx%d-%d", eps[0].Season, eps[0].Number, eps[len(eps)-1].Number)
		case len(eps) == 1:
			d.reject("WrongEpisode", "Episode wasn't requested: %dx%d", eps[0].Season, eps[0].Number)
		default:
			d.reject("WrongEpisode", "Episode wasn't requested")
		}
	}
}

// Rank orders decisions for display (PrioritizeDecisions): per item best
// first, items in first-seen order, unmatched releases last.
func (e *Engine) Rank(ds []*Decision) []*Decision {
	var order []int64
	byItem := map[int64][]*Decision{}
	for _, d := range ds {
		id := d.ItemID()
		if _, ok := byItem[id]; !ok && id != 0 {
			order = append(order, id)
		}
		byItem[id] = append(byItem[id], d)
	}
	var out []*Decision
	for _, id := range append(order, 0) {
		// Releases that matched the item but not its episodes have no profile
		// and cannot be compared: they go last.
		var ranked, rest []*Decision
		for _, d := range byItem[id] {
			if d.profile != nil {
				ranked = append(ranked, d)
			} else {
				rest = append(rest, d)
			}
		}
		slices.SortStableFunc(ranked, func(a, b *Decision) int { return e.compare(b, a) })
		out = append(append(out, ranked...), rest...)
	}
	return out
}

// CutoffUnmet reports whether a file is below its profile's quality or
// score cutoff (EpisodeCutoffService / MovieCutoffService).
func (e *Engine) CutoffUnmet(profile, kind string, f *File, original string) bool {
	p := e.Profiles[profile]
	if p == nil {
		return false
	}
	return cutoffNotMet(p, f.Quality, fileScore(p, kind, f, original), nil)
}
