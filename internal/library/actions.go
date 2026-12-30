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
	"strings"

	"ratatosk/internal/parse"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// ErrConflict is an action the item or download's state does not allow.
var ErrConflict = errors.New("not allowed in this state")

// ErrNoRelease: a file without a release name cannot be blocklisted.
var ErrNoRelease = errors.New("the file has no release name to blocklist; delete it instead")

// FailFile blocklists a file's release and deletes the file (Sonarr's "mark as
// failed"). The file leaves the disk first; blocklist, record and history then
// change together. It returns the release and the episodes the file had, to
// search again.
func (s *Service) FailFile(ctx context.Context, a Actor, fileID int64) (release string, itemID int64, episodes []int64, err error) {
	f, err := s.Store.Q.GetFile(ctx, fileID)
	if err != nil {
		return "", 0, nil, err
	}
	return s.failFile(ctx, a, f, true)
}

// FailFiles marks several files of an item as failed, blocklisting each
// release once (a season pack's files share one). Files without a release
// name are skipped and returned by path. It returns the episodes the failed
// files had, to search again in one go.
func (s *Service) FailFiles(ctx context.Context, a Actor, itemID int64, fileIDs []int64) (failed int, skipped []string, episodes []int64, err error) {
	blocked := map[string]bool{}
	for _, id := range fileIDs {
		f, err := s.Store.Q.GetFile(ctx, id)
		if err != nil {
			return failed, skipped, episodes, err
		}
		if f.ItemID != itemID {
			return failed, skipped, episodes, fmt.Errorf("file %d is not this item's: %w", id, ErrConflict)
		}
		title, _, eps, err := s.failFile(ctx, a, f, !blocked[releaseName(f.ReleaseTitle)])
		switch {
		case errors.Is(err, ErrNoRelease):
			skipped = append(skipped, f.RelPath)
			continue
		case err != nil:
			return failed, skipped, episodes, err
		}
		blocked[title] = true
		failed++
		episodes = append(episodes, eps...)
	}
	return failed, skipped, episodes, nil
}

// releaseName is a file's release title without a video extension.
func releaseName(title string) string {
	if ext := filepath.Ext(title); parse.IsVideo("series", title) || parse.IsVideo("movie", title) {
		return strings.TrimSuffix(title, ext)
	}
	return title
}

// failFile deletes f and, with block, blocklists its release.
func (s *Service) failFile(ctx context.Context, a Actor, f db.File, block bool) (release string, itemID int64, episodes []int64, err error) {
	title := releaseName(f.ReleaseTitle)
	if title == "" {
		return "", 0, nil, ErrNoRelease
	}
	eps, err := s.Store.Q.ListEpisodes(ctx, f.ItemID)
	if err != nil {
		return "", 0, nil, err
	}
	for _, e := range eps {
		if e.FileID.Int64 == f.ID {
			episodes = append(episodes, e.ID)
		}
	}
	it, err := s.Store.Q.GetItem(ctx, f.ItemID)
	if err != nil {
		return "", 0, nil, err
	}
	if err := s.inside(it); err != nil {
		return "", 0, nil, err
	}
	if err := removeVideo(filepath.Join(it.Path, f.RelPath)); err != nil {
		return "", 0, nil, err
	}
	by := cmp.Or(a.Name, a.ID)
	err = s.tx(ctx, func(q *db.Queries) error {
		if block {
			if err := q.InsertBlocklist(ctx, db.InsertBlocklistParams{ItemID: f.ItemID, ReleaseTitle: title,
				Reason: "marked as failed by " + by, At: s.now(), Actor: a.ID}); err != nil {
				return err
			}
		}
		if err := removeFileRecord(ctx, q, f.ID); err != nil {
			return err
		}
		if err := s.history(ctx, q, a, "file.removed", f.ItemID, 0, f.ID, map[string]any{"reason": "deleted by " + by, "path": f.RelPath}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "release.failed", f.ItemID, 0, 0, map[string]any{"release": title, "file": f.RelPath})
	})
	return title, f.ItemID, episodes, err
}

// removeVideo deletes a video and its sidecars from disk.
func removeVideo(video string) error {
	if err := os.Remove(video); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := RemoveSidecars(video); err != nil {
		slog.Warn("sidecars not deleted", "file", video, "err", err)
	}
	return nil
}

func removeFileRecord(ctx context.Context, q *db.Queries, fileID int64) error {
	if err := q.ClearFileFromEpisodes(ctx, store.NullID(fileID)); err != nil {
		return err
	}
	return q.DeleteFile(ctx, fileID)
}

// Blocked is a release to blocklist.
type Blocked struct{ Title, Indexer, GUID string }

// DownloadRemoved records a download an admin removed from its client: it
// fails, its release is blocklisted when asked (and the download has an item).
func (s *Service) DownloadRemoved(ctx context.Context, a Actor, d db.Download, rel Blocked, blocklist bool) error {
	by := "removed by " + cmp.Or(a.Name, a.ID)
	return s.tx(ctx, func(q *db.Queries) error {
		if blocklist && d.ItemID.Valid {
			if err := q.InsertBlocklist(ctx, db.InsertBlocklistParams{ItemID: d.ItemID.Int64, ReleaseTitle: rel.Title,
				Indexer: rel.Indexer, Guid: rel.GUID, Reason: by, At: s.now(), Actor: a.ID}); err != nil {
				return err
			}
		}
		if err := q.SetDownloadState(ctx, db.SetDownloadStateParams{ID: d.ID, State: "failed", Error: by}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "download.removed", d.ItemID.Int64, 0, 0,
			map[string]any{"download": d.ID, "release": rel.Title, "blocklist": blocklist})
	})
}

// RetryImport lets the queue poll import a completed download again.
func (s *Service) RetryImport(ctx context.Context, a Actor, downloadID int64) error {
	d, err := s.Store.Q.GetDownload(ctx, downloadID)
	if err != nil {
		return err
	}
	if d.State != "completed" {
		return fmt.Errorf("%w: only completed downloads can be retried, this one is %s", ErrConflict, d.State)
	}
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.SetDownloadState(ctx, db.SetDownloadStateParams{ID: d.ID, State: "completed", Error: "waiting: retry requested"}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "download.retried", d.ItemID.Int64, 0, 0, map[string]any{"download": d.ID})
	})
}

// Unblock removes a release from the blocklist.
func (s *Service) Unblock(ctx context.Context, a Actor, id int64) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.DeleteBlocklist(ctx, id); err != nil {
			return err
		}
		return s.history(ctx, q, a, "blocklist.removed", 0, 0, 0, map[string]any{"blocklist": id})
	})
}

// Record writes a history entry for a change outside the library (the UI
// background).
func (s *Service) Record(ctx context.Context, a Actor, action string, data any) error {
	if err := s.history(ctx, s.Store.Q, a, action, 0, 0, 0, data); err != nil {
		return err
	}
	s.Store.Notify()
	return nil
}
