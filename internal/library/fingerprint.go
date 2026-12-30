package library

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/zeebo/blake3"

	"ratatosk/internal/store/db"
)

const sample = 64 << 10

// Fingerprint knows a file by its bytes: its size and a BLAKE3 hash of 64 KiB at
// its start, middle and end (all of it when smaller). Two encodes or muxes
// differ in their first bytes already; damage inside a file is not seen.
func Fingerprint(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	h, size := blake3.New(), fi.Size()
	if size <= 3*sample {
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
	} else {
		buf := make([]byte, sample)
		for _, off := range []int64{0, size/2 - sample/2, size - sample} {
			if _, err := f.ReadAt(buf, off); err != nil {
				return "", err
			}
			h.Write(buf)
		}
	}
	return fmt.Sprintf("%d:%x", size, h.Sum(nil)), nil
}

// known is what a fingerprint's release was, for a file found again.
func (s *Service) known(ctx context.Context, fp string, f *FileInfo) bool {
	r, err := s.Store.Q.GetFingerprint(ctx, fp)
	if err != nil {
		return false
	}
	var extra struct {
		Languages []string `json:"languages"`
		Edition   string   `json:"edition"`
		Repack    bool     `json:"repack"`
	}
	json.Unmarshal([]byte(r.ParseJson), &extra)
	f.Quality, f.Version, f.Real, f.Group, f.ReleaseTitle = r.Quality, int(r.Version), int(r.Real), r.ReleaseGroup, r.ReleaseTitle
	f.Languages, f.Edition, f.Repack = extra.Languages, extra.Edition, extra.Repack
	return true
}

func upsertFingerprint(ctx context.Context, q *db.Queries, fp string, f db.File, at string) error {
	return q.UpsertFingerprint(ctx, db.UpsertFingerprintParams{Fingerprint: fp, Quality: f.Quality, Version: f.Version,
		Real: f.Real, ReleaseGroup: f.ReleaseGroup, ReleaseTitle: f.ReleaseTitle, ParseJson: f.ParseJson, RecordedAt: at})
}

// setFingerprint gives a record its file's fingerprint; one already known
// keeps its release.
func (s *Service) setFingerprint(ctx context.Context, f db.File, fp string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetFingerprint(ctx, fp); err != nil {
			if err := upsertFingerprint(ctx, q, fp, f, s.now()); err != nil {
				return err
			}
		}
		return q.SetFileFingerprint(ctx, db.SetFileFingerprintParams{Fingerprint: fp, ID: f.ID})
	})
}

// Fingerprints takes the fingerprints of the files that have none (records
// from before 0.2.0, files that could not be read). A fingerprint already known
// keeps its release.
func (s *Service) Fingerprints(ctx context.Context) error {
	rows, err := s.Store.Q.ListFilesWithoutFingerprint(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.Outside(r.ItemPath) {
			continue
		}
		fp, err := Fingerprint(filepath.Join(r.ItemPath, r.RelPath))
		if err != nil {
			continue // missing or unreadable: the tracks job says which
		}
		f := db.File{ID: r.ID, Quality: r.Quality, Version: r.Version, Real: r.Real, ReleaseGroup: r.ReleaseGroup,
			ReleaseTitle: r.ReleaseTitle, ParseJson: r.ParseJson}
		if err := s.setFingerprint(ctx, f, fp); err != nil {
			return err
		}
		n++
	}
	if n > 0 {
		slog.Info("file fingerprints taken", "files", n, "left", len(rows)-n)
	}
	return nil
}
