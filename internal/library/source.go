package library

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"github.com/ratatosk-labs/yggdrasil/metadata"

	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// SourcePlan is what changing a series' metadata source does to its files:
// each file with the episodes it has now and will have (none: left over, to
// be mapped by hand).
type SourcePlan struct {
	To       SeriesRef  `json:"to"`
	Title    string     `json:"title"`
	Episodes int        `json:"episodes"`
	Files    []FilePlan `json:"files"`
	Kept     int        `json:"kept"`
	Moved    int        `json:"moved"`
	Left     int        `json:"left"`
}

type FilePlan struct {
	FileID int64    `json:"fileId"`
	Path   string   `json:"path"`
	From   []string `json:"from"` // S01E02
	To     []string `json:"to"`
}

// ChangeSource moves a series to another provider or episode order:
// the new episode list replaces the old, and each file follows its
// episodes by air date and title, never by number alone. Monitoring follows
// the episodes too. With dryRun nothing changes.
func (s *Service) ChangeSource(ctx context.Context, a Actor, id int64, to SeriesRef, dryRun bool) (*SourcePlan, error) {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	if it.Kind != "series" {
		return nil, fmt.Errorf("item %d is not a series", id)
	}
	if other, err := s.existing(ctx, to); err == nil && other.ID != id {
		return nil, fmt.Errorf("series %s %d: %w", to.Provider, to.ID, ErrExists)
	}
	active, err := s.Store.Q.ListActiveDownloads(ctx)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(active, func(d db.Download) bool { return d.ItemID.Int64 == id }) {
		return nil, fmt.Errorf("%s has downloads in the queue: change its metadata once they are imported or removed", it.Title)
	}
	m, err := s.Lookup(ctx, to)
	if err != nil {
		return nil, err
	}
	old, err := s.Store.Q.ListEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	files, err := s.Store.Q.ListFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	match := rematch(old, m.Episodes)
	plan := &SourcePlan{To: to, Title: m.Title, Episodes: len(m.Episodes), Files: []FilePlan{}}
	for _, f := range files {
		p := FilePlan{FileID: f.ID, Path: f.RelPath, From: []string{}, To: []string{}}
		left := false
		for _, e := range old {
			if e.FileID.Int64 != f.ID {
				continue
			}
			p.From = append(p.From, epName(int(e.Season), int(e.Number)))
			if k, ok := match[e.ID]; ok {
				p.To = append(p.To, epName(k.season, k.number))
			} else {
				left = true
			}
		}
		if left || len(p.From) == 0 {
			p.To = []string{} // a file keeps all its episodes or none
		}
		switch {
		case len(p.From) == 0 || len(p.To) == 0:
			plan.Left++
		case slices.Equal(p.From, p.To):
			plan.Kept++
		default:
			plan.Moved++
		}
		plan.Files = append(plan.Files, p)
	}
	if dryRun {
		return plan, nil
	}
	from := ItemRef(it)
	err = s.tx(ctx, func(q *db.Queries) error {
		if err := q.SetSeriesSource(ctx, db.SetSeriesSourceParams{ID: id, Provider: to.Provider,
			TvdbID: store.NullInt(m.TvdbID), TmdbID: store.NullInt(m.TmdbID), EpisodeGroup: to.Group}); err != nil {
			return err
		}
		if err := s.updateMeta(ctx, q, id, m); err != nil {
			return err
		}
		if err := q.DeleteSeriesEpisodes(ctx, id); err != nil {
			return err
		}
		if _, _, err := syncEpisodes(ctx, q, id, m); err != nil {
			return err
		}
		if err := q.DeleteEmptySeasons(ctx, id); err != nil {
			return err
		}
		fresh, err := q.ListEpisodes(ctx, id)
		if err != nil {
			return err
		}
		byKey := map[epKey]db.Episode{}
		for _, e := range fresh {
			byKey[epKey{int(e.Season), int(e.Number)}] = e
		}
		keep := map[int64]bool{} // files that keep their episodes
		for _, p := range plan.Files {
			keep[p.FileID] = len(p.To) > 0
		}
		for _, e := range old {
			k, ok := match[e.ID]
			n, found := byKey[k]
			if !ok || !found {
				continue
			}
			if e.FileID.Valid && keep[e.FileID.Int64] {
				if err := q.SetEpisodeFile(ctx, db.SetEpisodeFileParams{FileID: e.FileID, ID: n.ID}); err != nil {
					return err
				}
			}
			if err := q.SetEpisodeMonitored(ctx, db.SetEpisodeMonitoredParams{Monitored: e.Monitored, ID: n.ID}); err != nil {
				return err
			}
		}
		// season switches are kept by number, episodes' monitoring follows air dates:
		// a season is monitored when one of its episodes now is
		if err := q.MonitorSeasonsWithMonitored(ctx, id); err != nil {
			return err
		}
		return s.history(ctx, q, a, "series.source", id, 0, 0, map[string]any{"from": from, "to": to,
			"kept": plan.Kept, "moved": plan.Moved, "left": plan.Left})
	})
	if err != nil {
		return nil, err
	}
	s.sceneNumbering(ctx, nil, id, to.Provider, m.TvdbID)
	return plan, nil
}

type epKey struct{ season, number int }

func epName(season, number int) string { return fmt.Sprintf("S%02dE%02d", season, number) }

// EpisodeInfo is what matching episodes across two orders looks at.
type EpisodeInfo struct {
	ID             int64
	Season, Number int
	AirDate, Title string
}

// MatchEpisodes maps episodes (by ID) to episodes of another order: the one
// on the same air date (several: the one with the same title), else the one
// with the same title. Numbers alone never match. Two episodes never share a
// match; neither is mapped then.
func MatchEpisodes(from, to []EpisodeInfo) map[int64]EpisodeInfo {
	byDate := map[string][]EpisodeInfo{}
	byTitle := map[string][]EpisodeInfo{}
	for _, e := range to {
		if e.AirDate != "" {
			byDate[e.AirDate] = append(byDate[e.AirDate], e)
		}
		if t := normTitle(e.Title); t != "" {
			byTitle[t] = append(byTitle[t], e)
		}
	}
	out := map[int64]EpisodeInfo{}
	users := map[epKey][]int64{}
	for _, o := range from {
		t := normTitle(o.Title)
		var pick []EpisodeInfo
		if c := byDate[o.AirDate]; o.AirDate != "" && len(c) > 0 {
			pick = c
			if len(c) > 1 {
				pick = slices.DeleteFunc(slices.Clone(c), func(e EpisodeInfo) bool { return t == "" || normTitle(e.Title) != t })
			}
		} else if t != "" {
			pick = byTitle[t]
		}
		if len(pick) != 1 {
			continue
		}
		k := epKey{pick[0].Season, pick[0].Number}
		out[o.ID] = pick[0]
		users[k] = append(users[k], o.ID)
	}
	for _, ids := range users {
		if len(ids) > 1 {
			for _, id := range ids {
				delete(out, id)
			}
		}
	}
	return out
}

// rematch maps the old episodes to the new metadata's.
func rematch(old []db.Episode, eps []metadata.Episode) map[int64]epKey {
	from := make([]EpisodeInfo, 0, len(old))
	for _, e := range old {
		from = append(from, EpisodeInfo{ID: e.ID, Season: int(e.Season), Number: int(e.Number), AirDate: e.AirDate.String, Title: e.Title})
	}
	to := make([]EpisodeInfo, 0, len(eps))
	for _, e := range eps {
		to = append(to, EpisodeInfo{Season: e.Season, Number: e.Number, AirDate: e.AirDate, Title: e.Title})
	}
	out := map[int64]epKey{}
	for id, e := range MatchEpisodes(from, to) {
		out[id] = epKey{e.Season, e.Number}
	}
	return out
}

func normTitle(t string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, t)
}

// MoveReport is the bulk move of TVDB series to TMDB.
type MoveReport struct {
	Moved  []string `json:"moved"`
	Failed []string `json:"failed"` // "title: reason"
	Left   int      `json:"left"`   // files left to map by hand
	IDs    []int64  `json:"-"`      // the moved series
}

// MoveAllToTMDB moves every series on TheTVDB to TMDB, found by TVDB id, in
// TMDB's own order.
func (s *Service) MoveAllToTMDB(ctx context.Context, a Actor) (MoveReport, error) {
	rep := MoveReport{Moved: []string{}, Failed: []string{}}
	items, err := s.Store.Q.ListSeriesByProvider(ctx, TVDB)
	if err != nil {
		return rep, err
	}
	for _, it := range items {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		tmdb, err := s.TMDB.FindByTvdb(ctx, int(it.TvdbID.Int64))
		if err == nil {
			var p *SourcePlan
			if p, err = s.ChangeSource(ctx, a, it.ID, SeriesRef{Provider: TMDB, ID: tmdb}, false); err == nil {
				rep.Moved = append(rep.Moved, it.Title)
				rep.IDs = append(rep.IDs, it.ID)
				rep.Left += p.Left
				continue
			}
		}
		slog.Warn("series not moved to tmdb", "item", it.ID, "title", it.Title, "err", err)
		rep.Failed = append(rep.Failed, it.Title+": "+err.Error())
	}
	slices.SortFunc(rep.Failed, func(a, b string) int { return cmp.Compare(a, b) })
	return rep, nil
}
