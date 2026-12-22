package library

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"ratatosk/internal/parse"
)

// Sidecars are the files beside a video named after it: "<name>.<rest>"
// (subtitles, .nfo, Jellyfin's .trickplay folder) and "<name>-thumb.<ext>".
// They follow the video like the apps' extra files: renamed and moved with
// it, deleted with it. Other videos are never sidecars, and a file whose
// name starts with two videos' names belongs to the longer one.

func stem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

func isVideo(name string) bool { return parse.IsVideo("series", name) || parse.IsVideo("movie", name) }

// sidecars lists the names of a video's sidecars in its folder.
func sidecars(video string) []string {
	entries, err := os.ReadDir(filepath.Dir(video))
	if err != nil {
		return nil
	}
	own := stem(filepath.Base(video))
	var stems []string // of the folder's videos
	for _, e := range entries {
		if !e.IsDir() && isVideo(e.Name()) {
			stems = append(stems, stem(e.Name()))
		}
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if (!e.IsDir() && isVideo(n)) || !belongs(n, own) {
			continue
		}
		longer := false
		for _, s := range stems {
			if len(s) > len(own) && belongs(n, s) {
				longer = true
			}
		}
		if !longer {
			out = append(out, n)
		}
	}
	return out
}

func belongs(name, stem string) bool {
	return strings.HasPrefix(name, stem+".") || strings.HasPrefix(name, stem+"-thumb.")
}

// MoveSidecars moves a video's sidecars along with the video, now at dst
// (call it after moving the video). One is never put over an existing file.
func MoveSidecars(src, dst string) {
	from, to := stem(filepath.Base(src)), stem(filepath.Base(dst))
	for _, n := range sidecars(src) {
		target := filepath.Join(filepath.Dir(dst), to+n[len(from):])
		if _, err := os.Lstat(target); err == nil {
			slog.Warn("sidecar not moved: the target exists", "from", n, "to", target)
			continue
		}
		if err := os.Rename(filepath.Join(filepath.Dir(src), n), target); err != nil {
			slog.Warn("sidecar not moved", "from", n, "to", target, "err", err)
		}
	}
}

// RemoveSidecars deletes a video's sidecars.
func RemoveSidecars(video string) error {
	var errs []error
	for _, n := range sidecars(video) {
		if err := os.RemoveAll(filepath.Join(filepath.Dir(video), n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
