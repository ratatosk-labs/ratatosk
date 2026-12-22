package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/library"
)

// Refresh updates metadata of items not refreshed for 12h, at most batch per
// run, so a library refreshes gradually (staggered) instead of all at once.
func Refresh(lib *library.Service, batch int) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		cutoff := time.Now().UTC().Add(-12 * time.Hour).Format(time.RFC3339)
		var errs []error
		n := 0
		for _, kind := range []string{"series", "movie"} {
			items, err := lib.Store.Q.ListItems(ctx, kind)
			if err != nil {
				return err
			}
			for _, it := range items {
				if n >= batch {
					return errors.Join(errs...)
				}
				if it.LastRefreshedAt.Valid && it.LastRefreshedAt.String > cutoff {
					continue
				}
				if kind == "series" && it.Provider == library.TVDB && !lib.TVDBEnabled() {
					continue // keeps its last metadata (SPEC M11)
				}
				n++
				if kind == "series" {
					err = lib.RefreshSeries(ctx, library.System, it.ID)
				} else {
					err = lib.RefreshMovie(ctx, library.System, it.ID)
				}
				if err != nil && !errors.Is(err, metadata.ErrNotFound) {
					errs = append(errs, err)
				}
			}
		}
		return errors.Join(errs...)
	}
}
