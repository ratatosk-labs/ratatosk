// Package importer imports completed downloads into the library (Sonarr's
// DownloadedEpisodesImportService and ImportApprovedEpisodes, Radarr's
// movie equivalents), placing files with hardlinks or copies.
package importer

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"ratatosk/internal/scene"

	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

type Importer struct {
	Store  *store.Store
	Lib    *library.Service
	Config func() *config.Config
	Rules  func() *cf.RuleSet
	Scenes func(context.Context) *scene.Scenes // nil: no scene mappings
	Now    func() time.Time
}

// Outcome reports one import attempt.
type Outcome struct {
	Imported  []string // destination paths
	Rejected  []string // "<file>: <reason>"
	Temporary bool     // some rejection may clear by itself (unpacking, title TBA)
	Complete  bool     // every grabbed episode (or the movie) got a file
	Fail      string   // the download must fail: no video, but an executable or dangerous file
}

// Grab details stored with a download (decide.grabInfo plus the score).
type grabInfo struct {
	Quality      parse.Quality `json:"quality"`
	Languages    []string      `json:"languages"`
	Group        string        `json:"group"`
	ReleaseTitle string        `json:"releaseTitle"`
	Score        int           `json:"score"`
}

var link = os.Link

// LocalPath maps a client path to ratatosk's view through paths.remap.
func LocalPath(cfg *config.Config, p string) string {
	for _, r := range cfg.Paths.Remap {
		if rel, ok := config.Within(r.Client, p); ok {
			return filepath.Join(r.Local, rel)
		}
	}
	return filepath.Clean(p)
}

type candidate struct {
	path, rel string
	size      int64
	episodes  []*decide.Episode
}

// file is the candidate as the file it becomes, for its name.
func (c *candidate) file(info grabInfo, releaseTitle string) *decide.File {
	return &decide.File{Quality: info.Quality, Group: info.Group, ReleaseTitle: releaseTitle, RelPath: filepath.Base(c.path),
		Languages: info.Languages, Size: c.size}
}

// Import imports the video files under dir (a local path) for a download.
func (im *Importer) Import(ctx context.Context, dl db.Download, dir string) (Outcome, error) {
	var out Outcome
	cfg := im.Config()
	if _, ok := config.Within(cfg.Paths.Downloads, dir); !ok {
		return out, fmt.Errorf("output path %s is outside paths.downloads (%s); check paths.remap", dir, cfg.Paths.Downloads)
	}
	var scenes *scene.Scenes
	if im.Scenes != nil {
		scenes = im.Scenes(ctx)
	}
	if scenes == nil {
		scenes = scene.New(nil)
	}
	lib, err := decide.Load(ctx, im.Store.Q, scenes, im.now().Add(-time.Hour))
	if err != nil {
		return out, err
	}
	var rel struct {
		Title string `json:"title"`
	}
	var info grabInfo
	var target decide.Target
	json.Unmarshal([]byte(dl.ReleaseJson), &rel)
	json.Unmarshal([]byte(dl.DecisionJson), &info)
	json.Unmarshal([]byte(dl.TargetJson), &target)

	var series *decide.Series
	var movie *decide.Movie
	profileName := ""
	for _, s := range lib.Series {
		if s.ID == dl.ItemID.Int64 {
			series, profileName = s, s.Profile
		}
	}
	for _, m := range lib.Movies {
		if m.ID == dl.ItemID.Int64 {
			movie, profileName = m, m.Profile
		}
	}
	if series == nil && movie == nil {
		return out, fmt.Errorf("download %d: item %d is not in the library", dl.ID, dl.ItemID.Int64)
	}
	profile := im.Rules().Profiles[profileName]
	if profile == nil {
		return out, fmt.Errorf("profile %q is not configured", profileName)
	}
	kind, path := "series", ""
	if movie != nil {
		kind, path = "movie", movie.Path
	} else {
		path = series.Path
	}
	if im.Lib.Outside(path) { // clears when the config or Library import puts it back
		out.Rejected, out.Temporary = append(out.Rejected, path+" is outside the library roots"), true
		return out, nil
	}

	cands, err := videoFiles(kind, dir)
	if err != nil {
		return out, err
	}
	for _, c := range cands {
		if strings.Contains(c.rel, "_UNPACK_") || strings.Contains(c.rel, "_FAILED_") {
			out.Rejected, out.Temporary = append(out.Rejected, c.rel+": still unpacking"), true
			return out, nil
		}
	}
	if len(cands) == 0 {
		issue, fail := emptyIssue(dir)
		if fail {
			out.Fail = issue
		}
		out.Rejected = append(out.Rejected, cmp.Or(issue, "no video files found in "+dir))
		return out, nil
	}
	reject := func(c *candidate, temporary bool, format string, args ...any) {
		out.Rejected = append(out.Rejected, c.rel+": "+fmt.Sprintf(format, args...))
		out.Temporary = out.Temporary || temporary
	}

	if series != nil {
		var ok []*candidate
		for _, c := range cands {
			c.episodes, err = im.fileEpisodes(lib, series, c, grab{itemID: series.ID, release: rel.Title, episodes: target.EpisodeIDs, lone: len(cands) == 1})
			switch {
			case err != nil:
				reject(c, false, "%v", err)
			case len(c.episodes) == 0:
				reject(c, false, "unable to map the file to episodes of %s", series.Title)
			case len(target.EpisodeIDs) > 0 && slices.ContainsFunc(c.episodes, func(e *decide.Episode) bool {
				return !slices.Contains(target.EpisodeIDs, e.ID)
			}):
				reject(c, false, "file has episodes that were not grabbed (%s)", episodeList(c.episodes))
			default:
				ok = append(ok, c)
			}
		}
		cands = ok
	}
	// ImportApprovedEpisodes: most episodes first, then largest.
	slices.SortStableFunc(cands, func(a, b *candidate) int {
		return cmp.Or(cmp.Compare(len(b.episodes), len(a.episodes)), cmp.Compare(b.size, a.size))
	})
	done := map[int64]bool{}
	movieDone := false
	for _, c := range cands {
		if movie != nil {
			if movieDone {
				reject(c, false, "movie file already imported from this download")
				continue
			}
			var existing []*decide.File
			if movie.File != nil {
				existing = append(existing, movie.File)
			}
			if r := decide.ImportUpgrade(profile, kind, existing, movie.OriginalLanguage, info.Quality, info.Score); r != "" {
				reject(c, false, "%s", r)
				continue
			}
			nd := withFile(NameData{Title: movie.Title, Year: movie.Year, TmdbID: movie.TmdbID, ImdbID: movie.ImdbID},
				profile, kind, movie.OriginalLanguage, c.file(info, rel.Title), probe(c.path))
			name := MoviePath(cfg.Naming, nd, filepath.Ext(c.path))
			if err := im.place(ctx, cfg, library.System, dl.ID, movie.ID, movie.Path, name, c, nil, info, rel.Title, false); err != nil {
				return out, err
			}
			movieDone = true
			out.Imported = append(out.Imported, filepath.Join(movie.Path, name))
			continue
		}
		if slices.ContainsFunc(c.episodes, func(e *decide.Episode) bool { return done[e.ID] }) {
			reject(c, false, "episode file already imported from this download")
			continue
		}
		if r, temp := titleMissing(cfg.Naming, series.Type, c.episodes, im.now()); r != "" {
			reject(c, temp, "%s", r)
			continue
		}
		var existing []*decide.File
		for _, e := range c.episodes {
			if e.File != nil && !slices.Contains(existing, e.File) {
				existing = append(existing, e.File)
			}
		}
		if r := decide.ImportUpgrade(profile, kind, existing, series.OriginalLanguage, info.Quality, info.Score); r != "" {
			reject(c, false, "%s", r)
			continue
		}
		nd := withFile(NameData{Title: series.Title, Year: series.Year, TvdbID: series.TvdbID, TmdbID: series.TmdbID, ImdbID: series.ImdbID, Provider: series.Provider()},
			profile, kind, series.OriginalLanguage, c.file(info, rel.Title), probe(c.path))
		for _, e := range c.episodes {
			nd.Episodes = append(nd.Episodes, NameEpisode{Season: e.Season, Number: e.Number, Absolute: e.Absolute,
				AirDate: e.AirDate, Title: e.Title})
		}
		name := EpisodePath(cfg.Naming, series.Type, nd, filepath.Ext(c.path))
		if err := im.place(ctx, cfg, library.System, dl.ID, series.ID, series.Path, name, c, existing, info, rel.Title, false); err != nil {
			return out, err
		}
		for _, e := range c.episodes {
			done[e.ID] = true
		}
		out.Imported = append(out.Imported, filepath.Join(series.Path, name))
	}
	if movie != nil {
		out.Complete = movieDone
	} else {
		out.Complete = len(done) > 0 && !slices.ContainsFunc(target.EpisodeIDs, func(id int64) bool { return !done[id] })
	}
	return out, nil
}

func (im *Importer) now() time.Time {
	if im.Now != nil {
		return im.Now().UTC()
	}
	return time.Now().UTC()
}

func videoFiles(kind, dir string) ([]*candidate, error) {
	var cands []*candidate
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			rel = d.Name()
		}
		// regular files only: a symlink in a download could point anywhere
		if !d.Type().IsRegular() || !parse.IsVideo(kind, d.Name()) || library.IsSample(rel) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		cands = append(cands, &candidate{path: p, rel: rel, size: fi.Size()})
		return nil
	})
	return cands, err
}

var parseCache = parse.NewCache(2000)

// titleMissing is EpisodeTitleSpecification ("always"): a recently aired
// episode without a real title waits when the name needs one.
func titleMissing(n config.Naming, seriesType string, eps []*decide.Episode, now time.Time) (string, bool) {
	tpl := n.Episode
	switch seriesType {
	case "daily":
		tpl = n.Daily
	case "anime":
		if !slices.ContainsFunc(eps, func(e *decide.Episode) bool { return e.Absolute == 0 }) {
			tpl = n.Anime
		}
	}
	if !strings.Contains(tpl, "{Episode Title}") {
		return "", false
	}
	for _, e := range eps {
		if !e.AirDateUTC.IsZero() && e.AirDateUTC.Before(now.Add(-48*time.Hour)) {
			continue
		}
		if strings.TrimSpace(e.Title) == "" {
			return "Episode does not have a title and recently aired", true
		}
		if e.Title == "TBA" {
			return "Episode has a TBA title and recently aired", true
		}
	}
	return "", false
}

func episodeList(eps []*decide.Episode) string {
	var s []string
	for _, e := range eps {
		s = append(s, fmt.Sprintf("%dx%02d", e.Season, e.Number))
	}
	return strings.Join(s, ", ")
}

// place puts the file at itemPath/name, records it, and deletes the files
// it replaces (UpgradeMediaFileService). Old files go only after the new
// one is in place.
func (im *Importer) place(ctx context.Context, cfg *config.Config, a library.Actor, dlID, itemID int64, itemPath, name string,
	c *candidate, replaced []*decide.File, info grabInfo, releaseTitle string, move bool) error {
	dst := filepath.Join(itemPath, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o775); err != nil {
		return err
	}
	tmp := dst + ".ratatosk-tmp"
	os.Remove(tmp)
	if move {
		if err := os.Rename(c.path, tmp); err != nil {
			return fmt.Errorf("move %s: %w", c.path, err)
		}
	} else if cfg.Import.Mode == "copy" {
		if err := copyFile(c.path, tmp); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("copy %s: %w", c.path, err)
		}
	} else if err := link(c.path, tmp); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return fmt.Errorf("hardlink %s -> %s: different filesystems; paths.downloads and the roots must be on one filesystem for import.mode hardlink", c.path, dst)
		}
		return fmt.Errorf("hardlink: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	var subs []string
	if !move {
		subs = importSubtitles(cfg.Import.Mode, cfg.Paths.Downloads, c.path, dst)
	}
	if movie := len(c.episodes) == 0; movie {
		fs, err := im.Store.Q.ListFiles(ctx, itemID)
		if err != nil {
			return err
		}
		for _, f := range fs {
			replaced = append(replaced, &decide.File{ID: f.ID, RelPath: f.RelPath})
		}
	}
	var ids []int64
	for _, e := range c.episodes {
		ids = append(ids, e.ID)
	}
	fileID, err := im.Lib.SetFile(ctx, a, itemID, library.FileInfo{RelPath: name, Size: c.size,
		Quality: info.Quality.Name, Version: info.Quality.Version, Real: info.Quality.Real, Repack: info.Quality.Repack, Group: info.Group,
		ReleaseTitle: releaseTitle, Languages: info.Languages}, ids)
	if err != nil {
		return err
	}
	im.Lib.ReadFileTracks(ctx, fileID, dst) // else the tracks job reads it
	if len(subs) > 0 {
		im.Lib.ReadSubFiles(ctx, itemID)
	}
	var gone []string // replaced files, for webhooks' upgrade events
	for _, f := range replaced {
		if f.ID == fileID {
			continue
		}
		gone = append(gone, f.RelPath)
		if err := im.Lib.RemoveFile(ctx, a, itemID, f.ID, "upgrade"); err != nil {
			return err
		}
		if old := filepath.Join(itemPath, f.RelPath); old != dst {
			if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("delete replaced file: %w", err)
			}
			if err := library.RemoveSidecars(old); err != nil {
				slog.Warn("sidecars of the replaced file not deleted", "file", old, "err", err)
			}
		}
	}
	action, data := "file.imported", map[string]any{"release": releaseTitle, "source": c.path, "path": name, "quality": info.Quality.Name}
	if len(subs) > 0 {
		data["subtitles"] = subs
	}
	if len(gone) > 0 {
		data["replaced"] = gone
	}
	if dlID != 0 {
		action, data["download"] = "download.imported", dlID
	}
	body, _ := json.Marshal(data)
	return im.Store.InsertHistory(ctx, db.InsertHistoryParams{At: im.now().Format(time.RFC3339), Actor: a.ID, ActorName: a.Name,
		Action: action, ItemID: sql.NullInt64{Int64: itemID, Valid: true}, FileID: sql.NullInt64{Int64: fileID, Valid: true},
		DataJson: string(body)})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o664)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Extensions of RejectedFileExtensionService and FileExtensions.
var (
	dangerousExt  = []string{".arj", ".lnk", ".lzh", ".ps1", ".scr", ".vbs", ".zipx"}
	executableExt = []string{".bat", ".cmd", ".exe", ".sh"}
	archiveExt    = []string{".7z", ".bz2", ".gz", ".r00", ".rar", ".tar", ".tb2", ".tbz2", ".tgz", ".zip"}
)

// emptyIssue is CheckEmptyResultForIssue for a download without video files.
// Executable and potentially dangerous files fail the download (Sonarr's
// indexer setting FailDownloads, always on in ratatosk).
func emptyIssue(dir string) (msg string, fail bool) {
	var dangerous, executable []string
	archive := false
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		switch {
		case slices.Contains(dangerousExt, ext) && !slices.Contains(dangerous, ext):
			dangerous = append(dangerous, ext)
		case slices.Contains(executableExt, ext) && !slices.Contains(executable, ext):
			executable = append(executable, ext)
		case slices.Contains(archiveExt, ext):
			archive = true
		}
		return nil
	})
	switch {
	case len(dangerous) > 0:
		return "Caution: Found potentially dangerous file with extension: " + strings.Join(dangerous, ", "), true
	case len(executable) > 0:
		return "Caution: Found executable file with extension: '" + strings.Join(executable, ", ") + "'", true
	case archive:
		return "Found archive file, might need to be extracted", false
	}
	return "", false
}
