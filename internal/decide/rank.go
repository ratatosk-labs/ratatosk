package decide

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// compare is DownloadDecisionComparer.Compare for two accepted decisions of
// the same item: > 0 when a is preferred.
func (e *Engine) compare(a, b *Decision) int {
	p := a.profile
	now := e.now()
	c := cmp.Compare(p.Rank(a.Parsed.Quality.Name), p.Rank(b.Parsed.Quality.Name))
	if c == 0 {
		c = revisionCompare(a.Parsed.Quality, b.Parsed.Quality)
	}
	if c == 0 {
		c = cmp.Compare(a.Score, b.Score)
	}
	if c == 0 && a.Kind == "series" {
		c = boolCmp(a.Parsed.FullSeason, b.Parsed.FullSeason)
		if c == 0 {
			if a.Series.Type == "anime" && b.Series.Type == "anime" {
				c = cmp.Compare(len(a.Episodes), len(b.Episodes))
			} else {
				c = -cmp.Compare(len(a.Episodes), len(b.Episodes))
			}
		}
		if c == 0 {
			c = -cmp.Compare(minEpisode(a), minEpisode(b))
		}
	}
	if c == 0 {
		c = -cmp.Compare(a.Release.Priority, b.Release.Priority)
	}
	if c == 0 {
		c = cmp.Compare(ageScore(a, now), ageScore(b, now))
	}
	if c == 0 {
		c = cmp.Compare(e.sizeScore(a), e.sizeScore(b))
	}
	return c
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func minEpisode(d *Decision) int {
	if len(d.Episodes) == 0 {
		return 0
	}
	n := d.Episodes[0].Number
	for _, ep := range d.Episodes[1:] {
		n = min(n, ep.Number)
	}
	return n
}

func ageScore(d *Decision, now time.Time) float64 {
	hours := now.Sub(d.Release.PublishDate).Hours()
	days := int(hours / 24)
	switch {
	case hours < 1:
		return 1000
	case hours <= 24:
		return 100
	case days <= 7:
		return 10
	}
	return -math.Round(math.Log10(float64(days)))
}

// round200 is Fluent.Round(200 MB): towards zero to a multiple of 200 MB.
func round200(n int64) int64 {
	const level = 200 * mb
	return n / level * level
}

func (e *Engine) sizeScore(d *Decision) int64 {
	kind, runtime := "movie", 0
	if d.Kind == "movie" {
		runtime = d.Movie.Runtime
	} else {
		kind = "series"
		if d.Series.Type == "anime" {
			kind = "anime"
		}
		for _, ep := range d.Episodes {
			if ep.Runtime > 0 {
				runtime += ep.Runtime
			} else {
				runtime += d.Series.Runtime
			}
		}
		if len(d.Episodes) == 0 {
			runtime = d.Series.Runtime
		}
	}
	if lim, ok := e.sizeLimits(kind, d.Parsed.Quality.Name); ok && lim.Preferred > 0 && runtime > 0 {
		preferred := int64(float64(runtime) * lim.Preferred * mb)
		diff := round200(d.Release.Size - preferred)
		if diff < 0 {
			diff = -diff
		}
		return -diff
	}
	return round200(d.Release.Size)
}

// Select orders accepted decisions per item, best first
// (DownloadDecisionPriorizationService), and picks the ones to grab:
// a release is skipped when an earlier pick covers any of its episodes, or
// its movie (ProcessDownloadDecisions). grab is called for each pick in
// order; a failed grab leaves its episodes to the next candidate. A nil
// grab accepts every pick.
func (e *Engine) Select(ds []*Decision, grab func(*Decision) bool) []*Decision {
	var order []int64
	byItem := map[int64][]*Decision{}
	for _, d := range ds {
		if !d.Accepted() {
			continue
		}
		id := d.ItemID()
		if _, ok := byItem[id]; !ok {
			order = append(order, id)
		}
		byItem[id] = append(byItem[id], d)
	}
	var picked []*Decision
	for _, id := range order {
		group := byItem[id]
		slices.SortStableFunc(group, func(a, b *Decision) int { return e.compare(b, a) })
		taken := map[int64]bool{}
		movieTaken := false
		for _, d := range group {
			if d.Kind == "movie" {
				if movieTaken {
					continue
				}
				if grab != nil && !grab(d) {
					continue
				}
				movieTaken = true
				picked = append(picked, d)
				continue
			}
			if slices.ContainsFunc(d.Episodes, func(ep *Episode) bool { return taken[ep.ID] }) {
				continue
			}
			if grab != nil && !grab(d) {
				continue
			}
			for _, ep := range d.Episodes {
				taken[ep.ID] = true
			}
			picked = append(picked, d)
		}
	}
	return picked
}
