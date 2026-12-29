package library

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"ratatosk/internal/config"
	"ratatosk/internal/parse"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// SetSeasonMonitored sets a season and all its episodes (as Sonarr's season
// toggle does).
func (s *Service) SetSeasonMonitored(ctx context.Context, a Actor, itemID int64, season int, monitored bool) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.SetSeasonMonitored(ctx, db.SetSeasonMonitoredParams{ItemID: itemID, Number: int64(season), Monitored: monitored}); err != nil {
			return err
		}
		if err := q.SetSeasonEpisodesMonitored(ctx, db.SetSeasonEpisodesMonitoredParams{ItemID: itemID, Season: int64(season), Monitored: monitored}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "season.monitored", itemID, 0, 0, map[string]any{"season": season, "monitored": monitored})
	})
}

// Delete removes an item; with deleteFiles its folder goes too, first, so an
// item whose folder cannot be removed is kept and can be deleted again.
func (s *Service) Delete(ctx context.Context, a Actor, id int64, deleteFiles bool) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	if deleteFiles {
		if err := s.removableFolder(ctx, it); err != nil {
			return err
		}
		if err := os.RemoveAll(it.Path); err != nil {
			return err
		}
		// the folder is gone: forget the item even when the caller stopped waiting
		ctx = context.WithoutCancel(ctx)
	}
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.DeleteItem(ctx, id); err != nil {
			return err
		}
		return s.history(ctx, q, a, it.Kind+".deleted", id, 0, 0, map[string]any{"title": it.Title, "path": it.Path, "deleteFiles": deleteFiles})
	})
}

// removableFolder refuses to delete an item's folder unless it is strictly
// inside a library root and holds no other item: a wrong path must never take
// a whole library with it.
func (s *Service) removableFolder(ctx context.Context, it db.Item) error {
	if s.Roots == nil {
		return errors.New("no library roots known; not deleting folders")
	}
	p := filepath.Clean(it.Path)
	if !config.Inside(p, s.Roots()...) {
		return fmt.Errorf("%s is not a folder inside a library root; not deleting it", it.Path)
	}
	others, err := s.Store.Q.ListItemPaths(ctx)
	if err != nil {
		return err
	}
	for _, o := range others {
		if _, in := config.Within(p, o.Path); in && o.ID != it.ID {
			return fmt.Errorf("%s also holds %s; not deleting it", it.Path, o.Path)
		}
	}
	return nil
}

// Reidentify points an item at another id at its provider (a series' TMDB or
// TVDB id, a movie's TMDB id) and refreshes its metadata. Episodes keep their
// files where numbers match; a TMDB series goes back to TMDB's own order.
func (s *Service) Reidentify(ctx context.Context, a Actor, id int64, newID int) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	from := max(it.TvdbID.Int64, it.TmdbID.Int64)
	if it.Kind == "series" {
		ref := ItemRef(it)
		from = int64(ref.ID)
		ref.ID, ref.Group = newID, ""
		if other, err := s.existing(ctx, ref); err == nil && other.ID != id {
			return fmt.Errorf("series %s %d: %w", ref.Provider, newID, ErrExists)
		}
		m, err := s.Lookup(ctx, ref)
		if err != nil {
			return err
		}
		if err := s.tx(ctx, func(q *db.Queries) error {
			if err := q.SetSeriesSource(ctx, db.SetSeriesSourceParams{ID: id, Provider: ref.Provider,
				TvdbID: store.NullInt(m.TvdbID), TmdbID: store.NullInt(m.TmdbID)}); err != nil {
				return err
			}
			return s.history(ctx, q, a, "series.reidentified", id, 0, 0, map[string]any{"provider": ref.Provider, "from": from, "to": newID})
		}); err != nil {
			return err
		}
		return s.RefreshSeries(ctx, a, id)
	}
	if other, err := s.Store.Q.GetMovieByTmdb(ctx, store.NullInt(newID)); err == nil && other.ID != id {
		return fmt.Errorf("movie tmdb %d: %w", newID, ErrExists)
	}
	if _, err := s.Movies.Movie(ctx, newID); err != nil {
		return err
	}
	if err := s.tx(ctx, func(q *db.Queries) error {
		if err := q.SetItemIDs(ctx, db.SetItemIDsParams{ID: id, TvdbID: it.TvdbID, TmdbID: store.NullInt(newID)}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "movie.reidentified", id, 0, 0, map[string]any{"from": from, "to": newID})
	}); err != nil {
		return err
	}
	return s.RefreshMovie(ctx, a, id)
}

// DeleteFile deletes a file from disk and forgets it.
func (s *Service) DeleteFile(ctx context.Context, a Actor, fileID int64) error {
	f, err := s.Store.Q.GetFile(ctx, fileID)
	if err != nil {
		return err
	}
	it, err := s.Store.Q.GetItem(ctx, f.ItemID)
	if err != nil {
		return err
	}
	if err := removeVideo(filepath.Join(it.Path, f.RelPath)); err != nil {
		return err
	}
	return s.RemoveFile(ctx, a, f.ItemID, fileID, "deleted by "+cmp.Or(a.Name, a.ID))
}

// Reassign links a file to other episodes of its series, or moves it to
// another item's folder (at newRel) and links it there.
func (s *Service) Reassign(ctx context.Context, a Actor, fileID, itemID int64, newRel string, episodeIDs []int64) error {
	f, err := s.Store.Q.GetFile(ctx, fileID)
	if err != nil {
		return err
	}
	from, err := s.Store.Q.GetItem(ctx, f.ItemID)
	if err != nil {
		return err
	}
	to, err := s.Store.Q.GetItem(ctx, itemID)
	if err != nil {
		return err
	}
	if to.Kind == "series" {
		eps, err := s.Store.Q.ListEpisodes(ctx, itemID)
		if err != nil {
			return err
		}
		for _, id := range episodeIDs {
			if !slices.ContainsFunc(eps, func(e db.Episode) bool { return e.ID == id }) {
				return fmt.Errorf("episode %d is not an episode of %s", id, to.Title)
			}
		}
		if len(episodeIDs) == 0 {
			return errors.New("no episodes given")
		}
	}
	movieTaken := func(q *db.Queries) error {
		if to.Kind != "movie" {
			return nil
		}
		others, err := q.ListFiles(ctx, itemID)
		if err != nil {
			return err
		}
		if len(others) > 0 && others[0].ID != fileID {
			return fmt.Errorf("%s already has a file; delete it first", to.Title)
		}
		return nil
	}
	if err := movieTaken(s.Store.Q); err != nil { // before the file moves
		return err
	}
	rel := f.RelPath
	undo := func() {}
	if itemID != f.ItemID {
		if newRel == "" {
			newRel = filepath.Base(f.RelPath)
		}
		src, dst := filepath.Join(from.Path, f.RelPath), filepath.Join(to.Path, newRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o775); err != nil {
			return err
		}
		if _, err := os.Stat(dst); err == nil {
			return fmt.Errorf("%s already exists", dst)
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		MoveSidecars(src, dst)
		rel = newRel
		undo = func() {
			if err := os.Rename(dst, src); err != nil {
				slog.Error("reassign: moving the file back", "file", dst, "err", err)
				return
			}
			MoveSidecars(dst, src)
		}
	}
	err = s.tx(ctx, func(q *db.Queries) error {
		if err := movieTaken(q); err != nil {
			return err
		}
		if err := q.MoveFile(ctx, db.MoveFileParams{ID: fileID, ItemID: itemID, RelPath: rel}); err != nil {
			return err
		}
		if err := q.ClearFileFromEpisodes(ctx, store.NullID(fileID)); err != nil {
			return err
		}
		for _, e := range episodeIDs {
			if err := q.SetEpisodeFile(ctx, db.SetEpisodeFileParams{ID: e, FileID: store.NullID(fileID)}); err != nil {
				return err
			}
		}
		return s.history(ctx, q, a, "file.reassigned", itemID, 0, fileID, map[string]any{
			"fromItem": f.ItemID, "fromPath": f.RelPath, "path": rel, "episodes": episodeIDs})
	})
	if err != nil {
		undo()
	}
	return err
}

// RenameFile moves a file within its item folder to rel.
func (s *Service) RenameFile(ctx context.Context, a Actor, fileID int64, rel string) error {
	f, err := s.Store.Q.GetFile(ctx, fileID)
	if err != nil || f.RelPath == rel {
		return err
	}
	it, err := s.Store.Q.GetItem(ctx, f.ItemID)
	if err != nil {
		return err
	}
	src, dst := filepath.Join(it.Path, f.RelPath), filepath.Join(it.Path, rel)
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o775); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	MoveSidecars(src, dst)
	if dir := filepath.Dir(src); dir != it.Path {
		os.Remove(dir) // only when empty
	}
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.MoveFile(ctx, db.MoveFileParams{ID: fileID, ItemID: f.ItemID, RelPath: rel}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "file.renamed", f.ItemID, 0, fileID, map[string]any{"from": f.RelPath, "to": rel})
	})
}

// Unknown lists what the roots hold that the library does not: folders that
// are no item's folder, and video files in item folders without a record.
func (s *Service) Unknown(ctx context.Context, roots []string) ([]string, error) {
	items, err := s.Store.Q.ListAllItems(ctx)
	if err != nil {
		return nil, err
	}
	files, err := s.Store.Q.ListAllFiles(ctx)
	if err != nil {
		return nil, err
	}
	byPath := map[string]db.Item{}
	known := map[string]bool{}
	for _, it := range items {
		byPath[filepath.Clean(it.Path)] = it
	}
	paths := map[int64]string{}
	for _, it := range items {
		paths[it.ID] = it.Path
	}
	for _, f := range files {
		known[filepath.Join(paths[f.ItemID], f.RelPath)] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, root := range roots {
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		entries, err := os.ReadDir(root)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		for _, e := range entries {
			p := filepath.Join(root, e.Name())
			it, ok := byPath[p]
			if !ok {
				if e.IsDir() || parse.IsVideo("series", e.Name()) {
					out = append(out, p)
				}
				continue
			}
			filepath.WalkDir(p, func(fp string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && parse.IsVideo(it.Kind, d.Name()) && !IsSample(d.Name()) &&
					!strings.HasSuffix(d.Name(), ".ratatosk-tmp") && !known[fp] {
					out = append(out, fp)
				}
				return nil
			})
		}
	}
	return out, nil
}

// Move moves a series to another library: its folder goes to newPath (a
// rename, so hardlinks stay intact; it must be on the same filesystem) and
// it takes the new series type and profile.
func (s *Service) Move(ctx context.Context, a Actor, id int64, newPath, seriesType, profile string) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	if newPath != it.Path {
		if _, err := os.Stat(newPath); err == nil {
			return fmt.Errorf("%s already exists", newPath)
		}
		if _, err := os.Stat(it.Path); err == nil {
			if err := os.MkdirAll(filepath.Dir(newPath), 0o775); err != nil {
				return err
			}
			if err := os.Rename(it.Path, newPath); err != nil {
				if errors.Is(err, syscall.EXDEV) {
					return fmt.Errorf("%s and %s are on different filesystems; move the folder by hand and rescan", it.Path, filepath.Dir(newPath))
				}
				return err
			}
		}
	}
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateItemSettings(ctx, db.UpdateItemSettingsParams{ID: id, Monitored: it.Monitored, Profile: profile,
			Path: newPath, SeriesType: store.NullStr(seriesType)}); err != nil {
			return err
		}
		return s.history(ctx, q, a, it.Kind+".moved", id, 0, 0, map[string]any{"from": it.Path, "to": newPath,
			"seriesType": seriesType, "profile": profile})
	})
}

// FixProfiles moves items whose profile is no longer configured (renamed or
// removed) to their kind's profile when the config has exactly one of that
// kind; with several, the items stay for an admin to pick (stranded: old
// profile -> items). With UI-managed profiles they move to their
// library's default. It runs at startup and after each config reload.
func (s *Service) FixProfiles(ctx context.Context, cfg *config.Config) (moved int, stranded map[string]int, err error) {
	byKind := map[string][]string{}
	for name, p := range cfg.Profiles {
		byKind[p.Kind] = append(byKind[p.Kind], name)
	}
	items, err := s.Store.Q.ListAllItems(ctx)
	if err != nil {
		return 0, nil, err
	}
	stranded = map[string]int{}
	for _, it := range items {
		kind := config.ProfileKind(it.Kind, it.SeriesType.String)
		if p, ok := cfg.Profiles[it.Profile]; ok && p.Kind == kind {
			continue
		}
		var to string
		switch {
		case cfg.ProfilesManaged:
			to = cfg.DefaultProfile(it.Kind, it.SeriesType.String)
		case len(byKind[kind]) == 1:
			to = byKind[kind][0]
		default:
			stranded[it.Profile]++
			continue
		}
		err := s.tx(ctx, func(q *db.Queries) error {
			if err := q.UpdateItemSettings(ctx, db.UpdateItemSettingsParams{
				ID: it.ID, Monitored: it.Monitored, Profile: to, Path: it.Path, SeriesType: it.SeriesType,
			}); err != nil {
				return err
			}
			return s.history(ctx, q, System, "item.settings", it.ID, 0, 0, map[string]any{
				"profile": to, "from": it.Profile, "reason": "profile no longer configured"})
		})
		if err != nil {
			return moved, stranded, err
		}
		moved++
	}
	return moved, stranded, nil
}

// PruneRoots removes the items whose folder is not inside a library root of
// the config: a root taken out of the config takes its items with it. Only
// the database changes; nothing outside the roots is touched. It runs at
// startup and after each config reload.
func (s *Service) PruneRoots(ctx context.Context, cfg *config.Config) (removed []string, err error) {
	items, err := s.Store.Q.ListAllItems(ctx)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if cfg.InRoot(it.Path) {
			continue
		}
		err := s.tx(ctx, func(q *db.Queries) error {
			if err := q.DeleteItem(ctx, it.ID); err != nil {
				return err
			}
			return s.history(ctx, q, System, it.Kind+".deleted", it.ID, 0, 0, map[string]any{
				"title": it.Title, "path": it.Path, "reason": "not inside a library root"})
		})
		if err != nil {
			return removed, err
		}
		removed = append(removed, it.Path)
	}
	return removed, nil
}
