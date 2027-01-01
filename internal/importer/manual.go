package importer

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ratatosk/internal/scene"

	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
	"ratatosk/internal/store/db"
	"ratatosk/internal/tracks"
)

// ManualFile is a video file offered for manual import, with what ratatosk
// would map it to. Rejections are advice; the admin decides.
type ManualFile struct {
	Path       string        `json:"path"`
	Size       int64         `json:"size"`
	ItemID     int64         `json:"itemId,omitempty"`
	EpisodeIDs []int64       `json:"episodeIds,omitempty"`
	Quality    parse.Quality `json:"quality"`
	Group      string        `json:"group,omitempty"`
	Languages  []string      `json:"languages,omitempty"`
	Rejections []string      `json:"rejections,omitempty"`
}

// ManualRequest imports one file as the admin mapped it.
type ManualRequest struct {
	Path       string         `json:"path"`
	ItemID     int64          `json:"itemId"`
	EpisodeIDs []int64        `json:"episodeIds,omitempty"`
	Quality    *parse.Quality `json:"quality,omitempty"` // override
	DownloadID int64          `json:"downloadId,omitempty"`
}

// source checks that p lies under paths.downloads or a root; files under a
// root are moved instead of linked.
func source(cfg *config.Config, p string) (underRoot bool, err error) {
	for _, r := range []string{cfg.Paths.Roots.Series, cfg.Paths.Roots.Anime, cfg.Paths.Roots.Movie} {
		if _, ok := config.Within(r, p); ok && r != "" {
			return true, nil
		}
	}
	if _, ok := config.Within(cfg.Paths.Downloads, p); ok {
		return false, nil
	}
	return false, fmt.Errorf("%s is not under paths.downloads or a root folder", p)
}

func (im *Importer) snapshot(ctx context.Context) (*decide.Library, error) {
	var scenes *scene.Scenes
	if im.Scenes != nil {
		scenes = im.Scenes(ctx)
	}
	if scenes == nil {
		scenes = scene.New(nil)
	}
	return decide.Load(ctx, im.Store.Q, scenes, im.now().Add(-24*time.Hour))
}

// ManualCandidates lists the video files under path with their guessed
// item, episodes and quality (Sonarr ManualImportService). Files the library
// already has are left out: in an item's folder only the unmatched ones show.
func (im *Importer) ManualCandidates(ctx context.Context, path string, dl *db.Download) ([]ManualFile, error) {
	cfg := im.Config()
	p := filepath.Clean(path)
	if _, err := source(cfg, p); err != nil {
		return nil, err
	}
	lib, err := im.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	cands, err := videoFiles("", p)
	if err != nil {
		return nil, err
	}
	var g grab
	if dl != nil {
		var target decide.Target
		json.Unmarshal([]byte(dl.TargetJson), &target)
		g = grab{itemID: dl.ItemID.Int64, release: releaseOf(*dl), episodes: target.EpisodeIDs, lone: len(cands) == 1}
	}
	known, err := im.knownFiles(ctx)
	if err != nil {
		return nil, err
	}
	var out []ManualFile
	for _, c := range cands {
		if !known[filepath.Clean(c.path)] {
			out = append(out, im.guess(lib, c, g))
		}
	}
	return out, nil
}

// knownFiles is every file in the library, by absolute path.
func (im *Importer) knownFiles(ctx context.Context) (map[string]bool, error) {
	items, err := im.Store.Q.ListAllItems(ctx)
	if err != nil {
		return nil, err
	}
	files, err := im.Store.Q.ListAllFiles(ctx)
	if err != nil {
		return nil, err
	}
	dirs := map[int64]string{}
	for _, it := range items {
		dirs[it.ID] = it.Path
	}
	known := map[string]bool{}
	for _, f := range files {
		known[filepath.Join(dirs[f.ItemID], f.RelPath)] = true
	}
	return known, nil
}

// guess maps a file for the manual import page. The series is the grab's
// item, the one whose folder holds the file, or the one its name (or its
// folder's) names; the episodes are what the import would map it to
// (fileEpisodes), so never a whole season for one file: unsure means none.
func (im *Importer) guess(lib *decide.Library, c *candidate, g grab) ManualFile {
	mf := ManualFile{Path: c.path, Size: c.size}
	names := []string{filepath.Base(c.path), filepath.Base(filepath.Dir(c.path))}
	var series *decide.Series
	var movie *decide.Movie
	for _, s := range lib.Series {
		if _, ok := config.Within(s.Path, c.path); ok || s.ID == g.itemID {
			series = s
		}
	}
	for _, m := range lib.Movies {
		if _, ok := config.Within(m.Path, c.path); ok || m.ID == g.itemID {
			movie = m
		}
	}
	var parsed *parse.Result // the first name that parses: quality, group, languages
	for _, name := range names {
		if movie != nil {
			break
		}
		r, ok := parseCache.Series(name)
		if !ok {
			continue
		}
		if parsed == nil {
			parsed = r
			mf.Quality, mf.Group, mf.Languages = r.Quality, r.Group, r.Languages
		}
		if series == nil {
			if m, err := lib.MapSeries(r, nil); err == nil && m.Series != nil {
				series = m.Series
			}
		}
	}
	if series != nil {
		mf.ItemID = series.ID
		eps, err := im.fileEpisodes(lib, series, c, g)
		if err != nil || len(eps) == 0 {
			mf.Rejections = append(mf.Rejections, "Unable to identify episodes of "+series.Title)
			return mf
		}
		for _, e := range eps {
			mf.EpisodeIDs = append(mf.EpisodeIDs, e.ID)
		}
		if parsed != nil {
			if r := im.upgrade(series.Profile, "series", episodeFiles(eps), series.OriginalLanguage, parsed); r != "" {
				mf.Rejections = append(mf.Rejections, r)
			}
		}
		return mf
	}
	for _, name := range names {
		r, ok := parseCache.Movie(name)
		if !ok {
			continue
		}
		mf.Quality, mf.Group, mf.Languages = r.Quality, r.Group, r.Languages
		m := movie
		if m == nil {
			m, _ = lib.MapMovie(r, nil)
		}
		if m != nil {
			mf.ItemID = m.ID
			var existing []*decide.File
			if m.File != nil {
				existing = append(existing, m.File)
			}
			if r := im.upgrade(m.Profile, "movie", existing, m.OriginalLanguage, r); r != "" {
				mf.Rejections = append(mf.Rejections, r)
			}
			return mf
		}
	}
	if movie != nil {
		mf.ItemID = movie.ID
		return mf
	}
	mf.Rejections = append(mf.Rejections, "Unknown series or movie")
	return mf
}

func episodeFiles(eps []*decide.Episode) []*decide.File {
	var out []*decide.File
	for _, e := range eps {
		if e.File != nil && !slices.Contains(out, e.File) {
			out = append(out, e.File)
		}
	}
	return out
}

func (im *Importer) upgrade(profile, kind string, existing []*decide.File, original string, r *parse.Result) string {
	p := im.Rules().Profiles[profile]
	if p == nil {
		return fmt.Sprintf("profile %q is not configured", profile)
	}
	score := decide.FileScore(p, kind, &decide.File{Quality: r.Quality, Group: r.Group, ReleaseTitle: r.ReleaseTitle,
		Languages: withOriginal(r.Languages, original)}, original)
	return decide.ImportUpgrade(p, kind, existing, original, r.Quality, score)
}

// withOriginal is the end of AggregateLanguages, as the grab applies it: no
// language, or only Unknown, is the item's original language; "Original"
// names it.
func withOriginal(langs []string, original string) []string {
	orig := cmp.Or(original, "Unknown")
	if len(langs) == 0 || len(langs) == 1 && langs[0] == "Unknown" {
		return []string{orig}
	}
	langs = slices.Clone(langs)
	if i := slices.Index(langs, "Original"); i >= 0 {
		langs = slices.Delete(langs, i, i+1)
		if !slices.Contains(langs, orig) {
			langs = append(langs, orig)
		} else {
			langs = append(langs, "Unknown")
		}
	}
	return langs
}

// ManualImport imports files as mapped by the admin. Files under paths.downloads
// are placed by import.mode; files already under a root are moved. Replaced
// files are deleted. Each file is recorded with the admin as actor.
func (im *Importer) ManualImport(ctx context.Context, a library.Actor, reqs []ManualRequest) ([]string, error) {
	cfg := im.Config()
	var out []string
	for _, req := range reqs {
		dst, err := im.manualOne(ctx, cfg, a, req)
		if err != nil {
			return out, fmt.Errorf("%s: %w", filepath.Base(req.Path), err)
		}
		out = append(out, dst)
		if req.DownloadID != 0 {
			if err := im.Store.Q.SetDownloadState(ctx, db.SetDownloadStateParams{ID: req.DownloadID, State: "imported"}); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

func (im *Importer) manualOne(ctx context.Context, cfg *config.Config, a library.Actor, req ManualRequest) (string, error) {
	p := filepath.Clean(req.Path)
	underRoot, err := source(cfg, p)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(p))
	}
	lib, err := im.snapshot(ctx)
	if err != nil {
		return "", err
	}
	c := &candidate{path: p, rel: filepath.Base(p), size: fi.Size()}
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	releaseTitle := base
	if req.DownloadID != 0 {
		if dl, err := im.Store.Q.GetDownload(ctx, req.DownloadID); err == nil {
			releaseTitle = releaseOf(dl)
		}
	}
	for _, s := range lib.Series {
		if s.ID != req.ItemID {
			continue
		}
		r, _ := parseCache.Series(filepath.Base(p))
		if r == nil {
			r = &parse.Result{Quality: parse.Quality{Name: "Unknown", Version: 1}}
		}
		for _, e := range s.Episodes {
			if slices.Contains(req.EpisodeIDs, e.ID) {
				c.episodes = append(c.episodes, e)
			}
		}
		if len(c.episodes) == 0 || len(c.episodes) != len(req.EpisodeIDs) {
			return "", fmt.Errorf("episodes %v are not all episodes of %s", req.EpisodeIDs, s.Title)
		}
		info := im.manualInfo(s.Profile, "series", s.OriginalLanguage, r, req.Quality, releaseTitle)
		nd := withFile(NameData{Title: s.Title, Year: s.Year, TvdbID: s.TvdbID, TmdbID: s.TmdbID, ImdbID: s.ImdbID, Provider: s.Provider()},
			im.Rules().Profiles[s.Profile], "series", s.OriginalLanguage, c.file(info, releaseTitle), probe(p))
		for _, e := range c.episodes {
			nd.Episodes = append(nd.Episodes, NameEpisode{Season: e.Season, Number: e.Number, Absolute: e.Absolute, AirDate: e.AirDate, Title: e.Title})
		}
		name := EpisodePath(cfg.Naming, s.Type, nd, filepath.Ext(p))
		return filepath.Join(s.Path, name), im.place(ctx, cfg, a, 0, s.ID, s.Path, name, c, episodeFiles(c.episodes), info, releaseTitle, underRoot)
	}
	for _, m := range lib.Movies {
		if m.ID != req.ItemID {
			continue
		}
		r, _ := parseCache.Movie(filepath.Base(p))
		if r == nil {
			r = &parse.Result{Quality: parse.Quality{Name: "Unknown", Version: 1}}
		}
		info := im.manualInfo(m.Profile, "movie", m.OriginalLanguage, r, req.Quality, releaseTitle)
		nd := withFile(NameData{Title: m.Title, Year: m.Year, TmdbID: m.TmdbID, ImdbID: m.ImdbID},
			im.Rules().Profiles[m.Profile], "movie", m.OriginalLanguage, c.file(info, releaseTitle), probe(p))
		name := MoviePath(cfg.Naming, nd, filepath.Ext(p))
		return filepath.Join(m.Path, name), im.place(ctx, cfg, a, 0, m.ID, m.Path, name, c, nil, info, releaseTitle, underRoot)
	}
	return "", fmt.Errorf("item %d not found", req.ItemID)
}

func (im *Importer) manualInfo(profile, kind, original string, r *parse.Result, override *parse.Quality, releaseTitle string) grabInfo {
	info := grabInfo{Quality: r.Quality, Languages: withOriginal(r.Languages, original), Group: r.Group, ReleaseTitle: releaseTitle}
	if override != nil {
		info.Quality = *override
		info.Quality.Version = max(info.Quality.Version, 1)
	}
	if p := im.Rules().Profiles[profile]; p != nil {
		info.Score = decide.FileScore(p, kind, &decide.File{Quality: info.Quality, Group: info.Group,
			ReleaseTitle: releaseTitle, Languages: info.Languages}, original)
	}
	return info
}

// Rename is a file whose name no longer matches the naming templates.
type Rename struct {
	FileID int64  `json:"fileId"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// fileQuality is a file record's quality. Whether a version 2+ is a repack
// is kept with the file; records from before that are told by their release.
func fileQuality(f db.File) parse.Quality {
	q := parse.Quality{Name: f.Quality, Version: int(f.Version), Real: int(f.Real)}
	var extra struct {
		Repack *bool `json:"repack"`
	}
	json.Unmarshal([]byte(f.ParseJson), &extra)
	switch {
	case extra.Repack != nil:
		q.Repack = *extra.Repack
	case q.Version > 1:
		q.Repack = parse.ParseQuality("series", f.ReleaseTitle).Repack // Radarr's REPACK pattern is the same
	}
	return q
}

// RenamePlan previews renames for an item's files (Sonarr RenameEpisodeFileService).
func (im *Importer) RenamePlan(ctx context.Context, itemID int64) ([]Rename, error) {
	cfg := im.Config()
	lib, err := im.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	files, err := im.Store.Q.ListFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	var out []Rename
	profiles := im.Rules().Profiles
	for _, f := range files {
		df := &decide.File{ID: f.ID, Group: f.ReleaseGroup, ReleaseTitle: f.ReleaseTitle, RelPath: f.RelPath, Size: f.Size}
		media := func(dir string) *tracks.Tracks {
			if f.TracksJson == "" { // not read yet
				return probe(filepath.Join(dir, f.RelPath))
			}
			var t tracks.Tracks
			if json.Unmarshal([]byte(f.TracksJson), &t) != nil || t.Video == nil && len(t.AudioStreams) == 0 {
				return nil
			}
			return &t
		}
		to := ""
		for _, s := range lib.Series {
			if s.ID != itemID {
				continue
			}
			var eps []NameEpisode
			for _, e := range s.Episodes {
				if e.File != nil && e.File.ID == f.ID {
					*df = *e.File
					eps = append(eps, NameEpisode{Season: e.Season, Number: e.Number, Absolute: e.Absolute, AirDate: e.AirDate, Title: e.Title})
				}
			}
			if len(eps) > 0 {
				df.Quality = fileQuality(f)
				nd := withFile(NameData{Title: s.Title, Year: s.Year, TvdbID: s.TvdbID, TmdbID: s.TmdbID, ImdbID: s.ImdbID, Provider: s.Provider(), Episodes: eps},
					profiles[s.Profile], "series", s.OriginalLanguage, df, media(s.Path))
				to = EpisodePath(cfg.Naming, s.Type, nd, filepath.Ext(f.RelPath))
			}
		}
		for _, m := range lib.Movies {
			if m.ID == itemID {
				if m.File != nil && m.File.ID == f.ID {
					*df = *m.File
				}
				df.Quality = fileQuality(f)
				nd := withFile(NameData{Title: m.Title, Year: m.Year, TmdbID: m.TmdbID, ImdbID: m.ImdbID},
					profiles[m.Profile], "movie", m.OriginalLanguage, df, media(m.Path))
				to = MoviePath(cfg.Naming, nd, filepath.Ext(f.RelPath))
			}
		}
		if to != "" && to != filepath.ToSlash(f.RelPath) {
			out = append(out, Rename{FileID: f.ID, From: f.RelPath, To: to})
		}
	}
	return out, nil
}

func releaseOf(dl db.Download) string {
	var rel struct {
		Title string `json:"title"`
	}
	json.Unmarshal([]byte(dl.ReleaseJson), &rel)
	return rel.Title
}
