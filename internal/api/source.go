package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/auth"
	"ratatosk/internal/importer"
	"ratatosk/internal/library"
	"ratatosk/internal/store/db"
)

// sourceInfo is what the series page offers for its metadata (SPEC M11).
type sourceInfo struct {
	Provider string                  `json:"provider"`
	Group    string                  `json:"episodeGroup"`
	TVDBOn   bool                    `json:"tvdbOn"`
	TmdbID   int                     `json:"tmdbId,omitempty"` // 0: TMDB does not know the series
	TvdbID   int                     `json:"tvdbId,omitempty"`
	Groups   []metadata.EpisodeGroup `json:"groups"` // TMDB's episode groups of the series
}

func (s *Server) seriesItem(r *http.Request) (db.Item, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return db.Item{}, err
	}
	it, err := s.Store.Q.GetItem(r.Context(), id)
	if err != nil {
		return db.Item{}, err
	}
	if it.Kind != "series" {
		return db.Item{}, bad("not a series")
	}
	return it, nil
}

// tmdbID is the series' TMDB id: its own, else found by its TVDB id.
func (s *Server) tmdbID(ctx context.Context, it db.Item) (int, error) {
	if it.TmdbID.Int64 > 0 {
		return int(it.TmdbID.Int64), nil
	}
	return s.Lib.TMDB.FindByTvdb(ctx, int(it.TvdbID.Int64))
}

func (s *Server) getSource(r *http.Request, _ auth.User) (any, error) {
	it, err := s.seriesItem(r)
	if err != nil {
		return nil, err
	}
	v := sourceInfo{Provider: it.Provider, Group: it.EpisodeGroup, TVDBOn: s.Lib.TVDBEnabled(),
		TvdbID: int(it.TvdbID.Int64), Groups: []metadata.EpisodeGroup{}}
	if v.TmdbID, err = s.tmdbID(r.Context(), it); err != nil && !errors.Is(err, metadata.ErrNotFound) {
		return nil, err
	}
	if v.TmdbID > 0 {
		if v.Groups, err = s.Lib.TMDB.EpisodeGroups(r.Context(), v.TmdbID); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// setSource moves a series to another provider or episode order; with
// dryRun it only says what would happen to the files.
func (s *Server) setSource(r *http.Request, u auth.User) (any, error) {
	it, err := s.seriesItem(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		Provider string `json:"provider"`
		Group    string `json:"episodeGroup"`
		DryRun   bool   `json:"dryRun"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	to := library.SeriesRef{Provider: req.Provider, Group: req.Group}
	switch req.Provider {
	case library.TMDB:
		if to.ID, err = s.tmdbID(r.Context(), it); err != nil {
			return nil, err
		}
	case library.TVDB:
		if !s.Lib.TVDBEnabled() {
			return nil, bad(library.ErrTVDBOff.Error())
		}
		if to.ID = int(it.TvdbID.Int64); to.ID == 0 {
			return nil, bad("TMDB knows no TVDB id for this series")
		}
		if req.Group != "" {
			return nil, bad("episode groups are TMDB's")
		}
	default:
		return nil, bad("provider must be tmdb or tvdb")
	}
	plan, err := s.Lib.ChangeSource(r.Context(), actor(u), it.ID, to, req.DryRun)
	if err != nil || req.DryRun {
		return plan, err
	}
	if err := s.renameAfterSource(r.Context(), u, it.ID); err != nil {
		return nil, fmt.Errorf("source changed, but renaming failed: %w", err)
	}
	return plan, nil
}

// renameAfterSource renames a series' folder and files after its source
// changed, so they carry the new provider's id and numbering (owner decision
// 2026-12-23): a stale [tmdbid-N] folder would otherwise mislead a later
// Library import, and files would keep the old numbers.
func (s *Server) renameAfterSource(ctx context.Context, u auth.User, id int64) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	folder := filepath.Join(filepath.Dir(it.Path), importer.SeriesFolder(s.Config().Naming, importer.NameData{Title: it.Title,
		Year: int(it.Year.Int64), TvdbID: int(it.TvdbID.Int64), TmdbID: int(it.TmdbID.Int64), ImdbID: it.ImdbID.String, Provider: it.Provider}))
	if folder != it.Path {
		if err := s.Lib.Move(ctx, actor(u), id, folder, it.SeriesType.String, it.Profile); err != nil {
			return err
		}
	}
	_, err = s.renameFiles(ctx, u, id, nil)
	return err
}

// moveToTMDB moves every series on TheTVDB to TMDB, in one task.
func (s *Server) moveToTMDB(_ *http.Request, u auth.User) (any, error) {
	return TaskStarted{s.start(u, "Move series from TheTVDB to TMDB", nil, func(ctx context.Context) (string, error) {
		rep, err := s.Lib.MoveAllToTMDB(ctx, actor(u))
		for _, id := range rep.IDs {
			if rerr := s.renameAfterSource(ctx, u, id); rerr != nil {
				rep.Failed = append(rep.Failed, fmt.Sprintf("renaming item %d: %v", id, rerr))
			}
		}
		res := fmt.Sprintf("%d moved, %d failed, %d files to map by hand", len(rep.Moved), len(rep.Failed), rep.Left)
		if len(rep.Failed) > 0 {
			res += ": " + strings.Join(rep.Failed, "; ")
		}
		return res, err
	})}, nil
}

// tvdbLeft counts series on TheTVDB while it is off: they keep their last
// metadata until moved to TMDB.
func (s *Server) tvdbLeft(ctx context.Context) (int, error) {
	if s.Lib.TVDBEnabled() {
		return 0, nil
	}
	items, err := s.Store.Q.ListSeriesByProvider(ctx, library.TVDB)
	return len(items), err
}

// episodeGroups lists a TMDB series' episode groups, for the add dialog.
func (s *Server) episodeGroups(r *http.Request, _ auth.User) (any, error) {
	id, _ := strconv.Atoi(r.URL.Query().Get("tmdbId"))
	if id <= 0 {
		return nil, bad("tmdbId is required")
	}
	return s.Lib.TMDB.EpisodeGroups(r.Context(), id)
}

type orderCheck struct {
	ItemID int64  `json:"itemId"`
	Title  string `json:"title"`
	library.OrderCheck
}

// orderChecks lists the TMDB series whose episode group lacks aired episodes
// or that XEM suggests another order for, for the Status page.
func (s *Server) orderChecks(r *http.Request, _ auth.User) (any, error) {
	rows, err := s.Store.Q.ListOrderChecks(r.Context())
	if err != nil {
		return nil, err
	}
	out := []orderCheck{}
	for _, row := range rows {
		c := library.ParseOrderCheck(row.OrderCheck, row.OrderDismissed)
		if c != nil && c.Suggest != nil && c.Suggest.Dismissed {
			c.Suggest = nil // an admin does not want it
		}
		if c != nil && (len(c.Missing) > 0 || c.Suggest != nil) {
			out = append(out, orderCheck{row.ID, row.Title, *c})
		}
	}
	return out, nil
}

// dismissOrder hides a series' XEM order suggestion ({"dismissed": true}) or
// shows it again ({"dismissed": false}).
func (s *Server) dismissOrder(r *http.Request, u auth.User) (any, error) {
	it, err := s.seriesItem(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		Dismissed bool `json:"dismissed"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if err := s.Lib.DismissOrder(r.Context(), actor(u), it.ID, req.Dismissed); errors.Is(err, library.ErrNoSuggestion) {
		return nil, bad(err.Error())
	} else if err != nil {
		return nil, err
	}
	return nil, nil
}

// groupsBehind counts the series whose episode group lacks aired episodes:
// the Status entry's dot.
func (s *Server) groupsBehind(ctx context.Context) (int, error) {
	rows, err := s.Store.Q.ListOrderChecks(ctx)
	n := 0
	for _, row := range rows {
		if c := library.ParseOrderCheck(row.OrderCheck, row.OrderDismissed); c != nil && len(c.Missing) > 0 {
			n++
		}
	}
	return n, err
}
