package library

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"ratatosk/internal/store/db"
	"ratatosk/internal/tracks"
)

// ProblemMissing is a file record whose file is not on disk.
const ProblemMissing = "missing on disk"

// ReadTracks reads the audio and subtitle languages of the files not read
// yet, and again of those found cut off or unreadable. Files that cannot be
// opened stay unread and are tried again.
func (s *Service) ReadTracks(ctx context.Context) (int, error) {
	rows, err := s.Store.Q.ListUnreadFiles(ctx, -1)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if s.Outside(r.Path) {
			continue
		}
		if s.readFileTracks(ctx, r.ID, filepath.Join(r.Path, r.RelPath), r.Problem) == nil && r.TracksJson == "" {
			n++
		}
	}
	if n > 0 {
		slog.Info("read file tracks", "files", n, "unread", len(rows)-n)
	}
	return n, nil
}

// ReadFileTracks reads one file's track languages and stores them ('{}' for
// a container that cannot be read), with the file's problem: cut off (the
// tracks are still stored), cannot be read, or, when it cannot be opened,
// missing on disk (left unread, so it is tried again).
func (s *Service) ReadFileTracks(ctx context.Context, fileID int64, path string) error {
	return s.readFileTracks(ctx, fileID, path, "")
}

// readFileTracks is ReadFileTracks for a file whose problem was was: a
// problem is logged when it is new.
func (s *Service) readFileTracks(ctx context.Context, fileID int64, path, was string) error {
	t, err := tracks.Probe(path)
	problem := ""
	var pe *fs.PathError
	switch {
	case errors.Is(err, tracks.ErrTruncated):
		problem = err.Error()
	case errors.As(err, &pe):
		problem = "cannot open: " + err.Error()
		if errors.Is(err, fs.ErrNotExist) {
			problem = ProblemMissing
		}
		if serr := s.Store.Q.SetFileProblem(ctx, db.SetFileProblemParams{Problem: problem, ID: fileID}); serr != nil {
			return serr
		}
		return err
	case errors.Is(err, tracks.ErrUnsupported):
	case err != nil:
		problem = "cannot be read: " + err.Error()
	}
	switch {
	case problem != "" && problem != was:
		slog.Warn("file problem", "path", path, "problem", problem)
	case problem == "" && was != "":
		slog.Info("file problem gone", "path", path, "was", was)
	}
	b, _ := json.Marshal(t)
	return s.Store.Q.SetFileTracks(ctx, db.SetFileTracksParams{TracksJson: string(b), Problem: problem, ID: fileID})
}

// ReadSubFiles stores the languages of the subtitle files next to the files of
// an item (0: every item), reading each folder once. The item page shows the
// stored lists, so it never waits on the share (slow while a download client
// unpacks onto the same disks). Renames keep them: sidecars move with the
// video and the file keeps its id. The same listings mark files that are gone
// from disk as missing (and clear the mark when they are back), unless the
// item's root folder is missing or empty, as with an unmounted share.
func (s *Service) ReadSubFiles(ctx context.Context, itemID int64) error {
	rows, err := s.Store.Q.ListFileFolders(ctx, itemID)
	if err != nil {
		return err
	}
	roots := map[string]bool{} // root folder -> listed with entries
	for len(rows) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := 1 // the files of one item are next to each other
		for n < len(rows) && rows[n].Path == rows[0].Path {
			n++
		}
		if s.Outside(rows[0].Path) {
			rows = rows[n:]
			continue
		}
		var rels []string
		for _, r := range rows[:n] {
			rels = append(rels, r.RelPath)
		}
		subs, missing := Sidecars(rows[0].Path, rels)
		root := filepath.Dir(rows[0].Path)
		mounted, ok := roots[root]
		if !ok {
			entries, err := os.ReadDir(root)
			mounted = err == nil && len(entries) > 0
			roots[root] = mounted
		}
		for _, r := range rows[:n] {
			langs := subs[r.RelPath]
			if langs == nil {
				langs = []string{} // read: none
			}
			b, _ := json.Marshal(langs)
			if string(b) != r.SubFilesJson {
				if err := s.Store.Q.SetFileSubFiles(ctx, db.SetFileSubFilesParams{SubFilesJson: string(b), ID: r.ID}); err != nil {
					return err
				}
			}
			problem := r.Problem
			switch {
			case missing[r.RelPath] && mounted:
				problem = ProblemMissing
			case !missing[r.RelPath] && r.Problem == ProblemMissing:
				problem = ""
			}
			if problem != r.Problem {
				if err := s.Store.Q.SetFileProblem(ctx, db.SetFileProblemParams{Problem: problem, ID: r.ID}); err != nil {
					return err
				}
			}
		}
		rows = rows[n:]
	}
	return nil
}

// Sidecars returns the languages of the subtitle files next to each of the
// files (paths relative to dir), reading each folder once, and the files that
// are not in their folder (or whose folder does not exist).
func Sidecars(dir string, rels []string) (map[string][]string, map[string]bool) {
	type listing struct {
		names []string
		ok    bool // listed, or known not to exist
	}
	listings := map[string]listing{}
	out := map[string][]string{}
	missing := map[string]bool{}
	for _, rel := range rels {
		sub := filepath.Dir(rel)
		l, done := listings[sub]
		if !done {
			entries, err := os.ReadDir(filepath.Join(dir, sub))
			l.ok = err == nil || errors.Is(err, fs.ErrNotExist)
			for _, e := range entries {
				l.names = append(l.names, e.Name())
			}
			listings[sub] = l
		}
		if l.ok && !slices.Contains(l.names, filepath.Base(rel)) {
			missing[rel] = true
		}
		if langs := tracks.Sidecars(filepath.Base(rel), l.names); langs != nil {
			out[rel] = langs
		}
	}
	return out, missing
}
