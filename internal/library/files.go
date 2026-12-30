package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"ratatosk/internal/config"
	"ratatosk/internal/parse"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// FileInfo describes a media file of an item.
type FileInfo struct {
	RelPath      string // relative to the item folder
	Size         int64
	Quality      string
	Version      int
	Real         int
	Repack       bool // a version 2+ that is a REPACK, named "Repack" rather than "Proper"
	Group        string
	ReleaseTitle string // original release name, for custom formats
	Languages    []string
	Edition      string
	Fingerprint  string // taken from the file when empty
}

// SetFile records (or updates) a file and links it to the given episodes,
// replacing whatever file those episodes had.
func (s *Service) SetFile(ctx context.Context, a Actor, itemID int64, f FileInfo, episodeIDs []int64) (int64, error) {
	if f.Fingerprint == "" {
		if it, err := s.Store.Q.GetItem(ctx, itemID); err == nil {
			f.Fingerprint, _ = Fingerprint(filepath.Join(it.Path, f.RelPath)) // unreadable: the backfill tries again
		}
	}
	var id int64
	err := s.tx(ctx, func(q *db.Queries) error {
		extra, _ := json.Marshal(map[string]any{"languages": f.Languages, "edition": f.Edition, "repack": f.Repack})
		row := db.UpsertFileParams{
			ItemID: itemID, RelPath: f.RelPath, Size: f.Size, Quality: f.Quality, Version: int64(max(f.Version, 1)),
			Real: int64(f.Real), ReleaseGroup: f.Group, ReleaseTitle: f.ReleaseTitle, ParseJson: string(extra),
			ImportedAt: s.now(), Fingerprint: f.Fingerprint,
		}
		var err error
		if id, err = q.UpsertFile(ctx, row); err != nil {
			return err
		}
		if f.Fingerprint != "" {
			if err := upsertFingerprint(ctx, q, f.Fingerprint, db.File{Quality: row.Quality, Version: row.Version, Real: row.Real,
				ReleaseGroup: row.ReleaseGroup, ReleaseTitle: row.ReleaseTitle, ParseJson: row.ParseJson}, row.ImportedAt); err != nil {
				return err
			}
		}
		if err := q.ClearFileFromEpisodes(ctx, store.NullID(id)); err != nil {
			return err
		}
		for _, e := range episodeIDs {
			if err := q.SetEpisodeFile(ctx, db.SetEpisodeFileParams{ID: e, FileID: store.NullID(id)}); err != nil {
				return err
			}
		}
		return s.history(ctx, q, a, "file.recorded", itemID, 0, id, map[string]any{
			"path": f.RelPath, "quality": f.Quality, "episodes": len(episodeIDs)})
	})
	return id, err
}

// RemoveFile forgets a file record (the file on disk is not touched).
func (s *Service) RemoveFile(ctx context.Context, a Actor, itemID, fileID int64, reason string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		f, err := q.GetFile(ctx, fileID) // for its path; one already gone has none
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := removeFileRecord(ctx, q, fileID); err != nil {
			return err
		}
		return s.history(ctx, q, a, "file.removed", itemID, 0, fileID, map[string]any{"reason": reason, "path": f.RelPath})
	})
}

func (s *Service) SetEpisodeMonitored(ctx context.Context, a Actor, itemID, episodeID int64, monitored bool) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if err := q.SetEpisodeMonitored(ctx, db.SetEpisodeMonitoredParams{ID: episodeID, Monitored: monitored}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "episode.monitored", itemID, episodeID, 0, map[string]any{"monitored": monitored})
	})
}

// ScanResult reports what a disk scan changed.
type ScanResult struct {
	Added, Removed int
	Unmatched      []string // video files that could not be mapped (never guessed)
	Skipped        string   `json:",omitempty"` // why the scan did not run (its root folder is missing or empty)
}

var sampleRe = regexp.MustCompile(`(?i)(^|[\W_])sample([\W_]|$)`)

// IsSample reports a sample file by its name.
func IsSample(name string) bool { return sampleRe.MatchString(name) }

// Scan reconciles an item's folder with its file records: new video files
// are parsed and linked, records of missing files are removed.
func (s *Service) Scan(ctx context.Context, a Actor, itemID int64) (ScanResult, error) {
	var res ScanResult
	it, err := s.Store.Q.GetItem(ctx, itemID)
	if err != nil {
		return res, err
	}
	if s.Roots == nil || !config.Inside(it.Path, s.Roots()...) {
		res.Skipped = it.Path + " is not inside a library root"
		return res, nil
	}
	// Sonarr's DiskScanService: an item whose folder is gone while its root
	// folder is missing or empty (an unmounted share) is not scanned, or every
	// file record would go.
	if _, err := os.Stat(it.Path); errors.Is(err, fs.ErrNotExist) {
		root := filepath.Dir(it.Path)
		switch entries, err := os.ReadDir(root); {
		case err != nil:
			res.Skipped = "root folder " + root + " is missing"
		case len(entries) == 0:
			res.Skipped = "root folder " + root + " is empty"
		}
		if res.Skipped != "" {
			slog.Warn("scan skipped", "item", it.Title, "reason", res.Skipped)
			return res, nil
		}
	}
	known, err := s.Store.Q.ListFiles(ctx, itemID)
	if err != nil {
		return res, err
	}
	// a record stays only for the same file: one replaced in place is recorded again
	have := map[string]bool{}
	for _, f := range known {
		fp, err := Fingerprint(filepath.Join(it.Path, f.RelPath))
		reason := ""
		switch {
		case errors.Is(err, fs.ErrNotExist):
			reason = "missing on disk"
		case err == nil && f.Fingerprint != "" && fp != f.Fingerprint,
			err == nil && f.Fingerprint == "" && !strings.HasPrefix(fp, fmt.Sprintf("%d:", f.Size)): // recorded before fingerprints
			reason = "another file on disk"
		case err == nil && f.Fingerprint == "":
			if err := s.setFingerprint(ctx, f, fp); err != nil {
				return res, err
			}
		}
		if reason != "" {
			if err := s.RemoveFile(ctx, a, itemID, f.ID, reason); err != nil {
				return res, err
			}
			res.Removed++
			continue
		}
		have[f.RelPath] = true
	}
	episodes, err := s.Store.Q.ListEpisodes(ctx, itemID)
	if err != nil {
		return res, err
	}
	err = filepath.WalkDir(it.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !parse.IsVideo(it.Kind, d.Name()) || sampleRe.MatchString(d.Name()) {
			return err
		}
		rel, _ := filepath.Rel(it.Path, p)
		if have[rel] {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fp, _ := Fingerprint(p)
		f := FileInfo{RelPath: rel, Size: info.Size(), Fingerprint: fp}
		found := fp != "" && s.known(ctx, fp, &f) // its release, whatever its name now
		r, ok := parse.Path(it.Kind, p)
		if !ok && found {
			r, ok = parse.Path(it.Kind, f.ReleaseTitle)
		}
		if !ok {
			res.Unmatched = append(res.Unmatched, rel)
			return nil
		}
		if !found {
			f.Quality, f.Version, f.Real, f.Repack, f.Group = r.Quality.Name, r.Quality.Version, r.Quality.Real, r.Quality.Repack, r.Group
			f.ReleaseTitle, f.Languages, f.Edition = d.Name(), r.Languages, r.Edition
		}
		var targets []int64
		if it.Kind == "series" {
			if targets = matchEpisodes(episodes, r, it.SeriesType.String); len(targets) == 0 {
				res.Unmatched = append(res.Unmatched, rel)
				return nil
			}
		} else if len(have)+res.Added > 0 {
			res.Unmatched = append(res.Unmatched, rel) // a movie has one file
			return nil
		}
		if _, err := s.SetFile(ctx, a, itemID, f, targets); err != nil {
			return err
		}
		res.Added++
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil // no folder yet: nothing on disk
	}
	if err == nil && res.Added > 0 {
		_, err = s.ReadTracks(ctx)
	}
	if err == nil {
		err = s.ReadSubFiles(ctx, itemID)
	}
	return res, err
}

// matchEpisodes maps a parsed file to episode IDs by air date (daily),
// absolute number (anime) or season and episode numbers.
func matchEpisodes(eps []db.Episode, r *parse.Result, seriesType string) []int64 {
	var out []int64
	for _, e := range eps {
		switch {
		case r.AirDate != "":
			if seriesType == "daily" && e.AirDate.String == r.AirDate {
				out = append(out, e.ID)
			}
		case len(r.Absolute) > 0 && seriesType == "anime":
			if e.Absolute.Valid && slices.Contains(r.Absolute, int(e.Absolute.Int64)) {
				out = append(out, e.ID)
			}
		case len(r.Seasons) == 1 && slices.Contains(r.Episodes, int(e.Number)) && int(e.Season) == r.Seasons[0]:
			out = append(out, e.ID)
		}
	}
	return out
}
