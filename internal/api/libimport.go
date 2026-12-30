package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// importFolder is a folder in a root to add as an item: identified by the ids
// in its name, or by the admin.
type importFolder struct {
	Path     string `json:"path"`
	Provider string `json:"provider,omitempty"` // series: tvdb or tmdb; default from the ids
	TvdbID   int    `json:"tvdbId,omitempty"`
	TmdbID   int    `json:"tmdbId,omitempty"`
}

// libraryImport adds identified folders as items in one background task.
// Each gets its library's default profile and only
// what is on disk is monitored: a series' episodes with files, a movie. No
// search is started; RSS, the wanted job and admins search later.
func (s *Server) libraryImport(r *http.Request, u auth.User) (any, error) {
	var folders []importFolder
	if err := decode(r, &folders); err != nil {
		return nil, err
	}
	if len(folders) == 0 {
		return nil, bad("no folders to import")
	}
	cfg := s.Config()
	adds := make([]addRequest, 0, len(folders))
	for _, f := range folders {
		a, err := importRequest(cfg, f)
		if err != nil {
			return nil, err
		}
		adds = append(adds, a)
	}
	label := fmt.Sprintf("Import %d folders", len(adds))
	if len(adds) == 1 {
		label = "Import " + filepath.Base(adds[0].Path)
	}
	// metadata for a big library takes a while: an hour per few hundred folders
	return s.startFor(u, label, nil, 12*time.Hour, func(ctx context.Context) (string, error) {
		done, failed := 0, []string{}
		for i, a := range adds {
			progress(ctx, i, len(adds))
			if err := ctx.Err(); err != nil {
				return fmt.Sprintf("imported %d of %d", done, len(adds)), err
			}
			var err error
			if it, ok := s.outsideItem(ctx, a); ok {
				err = s.Lib.Adopt(ctx, actor(u), cfg, it.ID, a.Path) // its records stay; monitoring as it was
			} else {
				var id int64
				if id, err = s.add(ctx, u, a); err == nil {
					err = s.monitorOnDisk(ctx, id, a.Kind)
				}
			}
			if err != nil {
				slog.Warn("library import", "folder", a.Path, "err", err)
				failed = append(failed, filepath.Base(a.Path)+": "+err.Error())
				continue
			}
			done++
		}
		res := fmt.Sprintf("imported %d", done)
		if len(failed) > 0 {
			return res, fmt.Errorf("%s, %d failed: %s", res, len(failed), strings.Join(failed, "; "))
		}
		return res, nil
	}), nil
}

// outsideItem is the item outside the roots that a folder's ids name.
func (s *Server) outsideItem(ctx context.Context, a addRequest) (db.Item, bool) {
	var it db.Item
	var err error
	switch {
	case a.Kind == "movie":
		it, err = s.Store.Q.GetMovieByTmdb(ctx, store.NullInt(a.TmdbID))
	case a.TvdbID > 0:
		it, err = s.Store.Q.GetSeriesByTvdb(ctx, store.NullInt(a.TvdbID))
	default:
		it, err = s.Store.Q.GetSeriesWithTmdb(ctx, store.NullInt(a.TmdbID))
	}
	return it, err == nil && s.Lib.Outside(it.Path)
}

// importRequest makes the add request of a folder: its library from its root.
func importRequest(cfg *config.Config, f importFolder) (addRequest, error) {
	a := addRequest{Path: filepath.Clean(f.Path), TvdbID: f.TvdbID, TmdbID: f.TmdbID, Provider: f.Provider, Monitored: true}
	dir, rs := filepath.Dir(a.Path), cfg.Paths.Roots
	in := func(root string) bool { return root != "" && dir == filepath.Clean(root) }
	switch {
	case in(rs.Series):
		a.Kind, a.SeriesType = "series", "standard"
	case in(rs.Anime):
		a.Kind, a.SeriesType = "series", "anime"
	case in(rs.Movie):
		a.Kind, a.Provider, a.TvdbID = "movie", "", 0
	default:
		return a, bad(f.Path + " is not a folder in a root")
	}
	if a.TmdbID <= 0 && (a.Kind == "movie" || a.TvdbID <= 0) {
		return a, bad(f.Path + " is not identified")
	}
	if a.Kind == "series" && a.Provider == "" && a.TvdbID <= 0 {
		a.Provider = library.TMDB // named by its TMDB id: a TMDB series
	}
	return a, nil
}

// monitorOnDisk leaves a new series monitored only where it has files: those
// episodes, and their seasons, so episodes they gain later are monitored too.
// monitorOnDiskHandler monitors a series as Library import does: only the
// episodes with files, and the seasons that hold them.
func (s *Server) monitorOnDiskHandler(r *http.Request, _ auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	it, err := s.Store.Q.GetItem(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if it.Kind != "series" {
		return nil, bad("only a series has episodes to monitor")
	}
	return nil, s.monitorOnDisk(r.Context(), id, it.Kind)
}

func (s *Server) monitorOnDisk(ctx context.Context, id int64, kind string) error {
	if kind != "series" {
		return nil
	}
	if err := s.Store.Q.MonitorEpisodesWithFiles(ctx, id); err != nil {
		return err
	}
	return s.Store.Q.MonitorSeasonsWithFiles(ctx, id)
}
