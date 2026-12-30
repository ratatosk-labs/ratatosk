package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ratatosk/internal/config"
	"ratatosk/internal/store/db"
)

// ErrOutside refuses work on an item whose folder is outside the library roots.
var ErrOutside = errors.New("outside the library roots")

// Outside reports a folder that is not strictly inside a library root. Without
// known roots nothing is outside.
func (s *Service) Outside(path string) bool {
	return s.Roots != nil && !config.Inside(path, s.Roots()...)
}

// inside refuses an item outside the roots: ratatosk never reads or writes there.
func (s *Service) inside(it db.Item) error {
	if s.Outside(it.Path) {
		return fmt.Errorf("%s: %s is %w; put its root back in the config or import its folder again", it.Title, it.Path, ErrOutside)
	}
	return nil
}

// LibraryRoot is the root of the library an item belongs to.
func LibraryRoot(cfg *config.Config, it db.Item) string {
	switch {
	case it.Kind == "movie":
		return cfg.Paths.Roots.Movie
	case it.SeriesType.String == "anime":
		return cfg.Paths.Roots.Anime
	}
	return cfg.Paths.Roots.Series
}

// Relocate points each item outside the roots at the folder of the same name
// in its library's root, when there is one and it is no other item's (a root
// moved with its folders). Items stay where they are otherwise: nothing is
// removed. It runs at startup and after each config reload.
func (s *Service) Relocate(ctx context.Context, cfg *config.Config) (moved []string, outside int, err error) {
	items, err := s.Store.Q.ListAllItems(ctx)
	if err != nil {
		return nil, 0, err
	}
	taken := map[string]bool{}
	for _, it := range items {
		taken[filepath.Clean(it.Path)] = true
	}
	for _, it := range items {
		if cfg.InRoot(it.Path) {
			continue
		}
		root := LibraryRoot(cfg, it)
		p := filepath.Join(root, filepath.Base(it.Path))
		if fi, err := os.Stat(p); root == "" || err != nil || !fi.IsDir() || taken[p] || !config.Inside(p, root) {
			outside++
			continue
		}
		if err := s.adopt(ctx, System, it, p, "found in its library root"); err != nil {
			return moved, outside, err
		}
		taken[p] = true
		moved = append(moved, it.Path+" -> "+p)
	}
	return moved, outside, nil
}

// Adopt points an item outside the roots at a folder in its library's root,
// as Library import does for a folder whose id is that item's.
func (s *Service) Adopt(ctx context.Context, a Actor, cfg *config.Config, id int64, path string) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	if cfg.InRoot(it.Path) {
		return fmt.Errorf("%s: %w", it.Title, ErrExists)
	}
	path = filepath.Clean(path)
	if root := LibraryRoot(cfg, it); root == "" || filepath.Dir(path) != filepath.Clean(root) {
		return fmt.Errorf("%s is not a folder in the root of %s's library", path, it.Title)
	}
	return s.adopt(ctx, a, it, path, "imported its folder again")
}

func (s *Service) adopt(ctx context.Context, a Actor, it db.Item, path, reason string) error {
	if err := s.tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateItemSettings(ctx, db.UpdateItemSettingsParams{ID: it.ID, Monitored: it.Monitored, Profile: it.Profile,
			Path: path, SeriesType: it.SeriesType}); err != nil {
			return err
		}
		return s.history(ctx, q, a, it.Kind+".moved", it.ID, 0, 0, map[string]any{"from": it.Path, "to": path, "reason": reason})
	}); err != nil {
		return err
	}
	// a record stays only for the same file: same name and size in the new
	// folder. Another file there is recorded from its own name by the scan.
	files, err := s.Store.Q.ListFiles(ctx, it.ID)
	if err != nil {
		return err
	}
	for _, f := range files {
		if fi, err := os.Stat(filepath.Join(path, f.RelPath)); err == nil && fi.Size() != f.Size {
			if err := s.RemoveFile(ctx, a, it.ID, f.ID, "another file in the new folder"); err != nil {
				return err
			}
		}
	}
	_, err = s.Scan(ctx, a, it.ID)
	return err
}
