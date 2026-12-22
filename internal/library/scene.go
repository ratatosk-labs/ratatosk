package library

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/store/db"
)

// updateXem refreshes a series' scene numbering after a metadata sync
// (XemService on SeriesUpdatedEvent). Failures keep the old numbering.
func (s *Service) updateXem(ctx context.Context, itemID int64, tvdbID int) {
	if s.Xem == nil {
		return
	}
	eps, err := s.Store.Q.ListEpisodes(ctx, itemID)
	if err != nil {
		return
	}
	used := false
	for _, e := range eps {
		used = used || e.SceneEpisode.Valid
	}
	shows, err := s.Xem.XemShows(ctx)
	if err != nil || len(shows) == 0 {
		slog.Warn("xem series list unavailable", "err", err)
		return
	}
	if !shows[tvdbID] && !used {
		return
	}
	mappings, err := s.Xem.XemMappings(ctx, tvdbID)
	if err != nil {
		slog.Warn("xem mappings", "tvdb", tvdbID, "err", err)
		return
	}
	scene := make([]metadata.SceneEpisode, len(eps))
	for i, e := range eps {
		scene[i] = metadata.SceneEpisode{ID: e.ID, Season: int(e.Season), Number: int(e.Number)}
	}
	if len(mappings) == 0 && !used {
		return
	}
	metadata.ApplyXem(scene, mappings, used)
	err = s.tx(ctx, func(q *db.Queries) error {
		for _, e := range scene {
			if err := q.SetSceneNumbering(ctx, db.SetSceneNumberingParams{ID: e.ID,
				SceneSeason: nullPtr(e.SceneSeason), SceneEpisode: nullPtr(e.SceneEpisode),
				SceneAbsolute: nullPtr(e.SceneAbsolute), UnverifiedScene: e.Unverified}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("xem update", "tvdb", tvdbID, "err", err)
	}
}

func nullPtr(p *int) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*p), Valid: true}
}
