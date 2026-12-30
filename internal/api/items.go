package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"

	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/importer"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
	"ratatosk/internal/tracks"
)

type itemMeta struct {
	Overview string `json:"overview,omitempty"`
	Poster   string `json:"poster,omitempty"`
	Network  string `json:"network,omitempty"`
	Runtime  int    `json:"runtime,omitempty"`
}

type item struct {
	ID            int64               `json:"id"`
	Kind          string              `json:"kind"`
	SeriesType    string              `json:"seriesType,omitempty"`
	Title         string              `json:"title"`
	SortTitle     string              `json:"sortTitle"`
	Year          int64               `json:"year,omitempty"`
	Status        string              `json:"status"`
	Monitored     bool                `json:"monitored"`
	Profile       string              `json:"profile"`
	Path          string              `json:"path"`
	TvdbID        int64               `json:"tvdbId,omitempty"`
	TmdbID        int64               `json:"tmdbId,omitempty"`
	Provider      string              `json:"provider,omitempty"`      // series: tmdb or tvdb
	Group         string              `json:"episodeGroup,omitempty"`  // series on TMDB: the episode group followed
	TvdbNumbering bool                `json:"tvdbNumbering,omitempty"` // series on TMDB: XEM confirms TheTVDB's episode numbers
	OrderCheck    *library.OrderCheck `json:"orderCheck,omitempty"`    // series on TMDB: episodes its group lacks, an order XEM confirms
	ImdbID        string              `json:"imdbId,omitempty"`
	AddedAt       string              `json:"addedAt"`
	Meta          itemMeta            `json:"meta"`
	Episodes      int                 `json:"episodes"` // aired, monitored
	WithFile      int                 `json:"episodesWithFile"`
	Size          int64               `json:"size"`
	HasFile       bool                `json:"hasFile"`
	FileCount     int                 `json:"fileCount"`
	Outside       bool                `json:"outside,omitempty"` // its folder is outside the library roots
}

func (s *Server) toItem(it db.Item) item {
	v := item{ID: it.ID, Kind: it.Kind, SeriesType: it.SeriesType.String, Title: it.Title, SortTitle: it.SortTitle,
		Year: it.Year.Int64, Status: it.Status, Monitored: it.Monitored, Profile: it.Profile, Path: it.Path,
		TvdbID: it.TvdbID.Int64, TmdbID: it.TmdbID.Int64, ImdbID: it.ImdbID.String, AddedAt: it.AddedAt,
		Provider: it.Provider, Group: it.EpisodeGroup, TvdbNumbering: it.TvdbNumbering, OrderCheck: library.ParseOrderCheck(it.OrderCheck, it.OrderDismissed)}
	json.Unmarshal([]byte(it.MetadataJson), &v.Meta)
	v.Outside = s.Lib.Outside(it.Path)
	return v
}

func (s *Server) listItems(r *http.Request, _ auth.User) (any, error) {
	ctx := r.Context()
	items, err := s.Store.Q.ListAllItems(ctx)
	if err != nil {
		return nil, err
	}
	eps, err := s.Store.Q.ListAllEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	files, err := s.Store.Q.ListAllFiles(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	byID := map[int64]*item{}
	out := make([]*item, 0, len(items))
	kind := r.URL.Query().Get("kind")
	for _, it := range items {
		if kind != "" && it.Kind != kind {
			continue
		}
		v := s.toItem(it)
		byID[it.ID] = &v
		out = append(out, &v)
	}
	for _, e := range eps {
		v := byID[e.ItemID]
		if v == nil || e.Season == 0 {
			continue
		}
		if e.FileID.Valid {
			v.WithFile++
			v.Episodes++
		} else if e.Monitored && e.AirDateUtc.Valid && e.AirDateUtc.String < now {
			v.Episodes++
		}
	}
	for _, f := range files {
		if v := byID[f.ItemID]; v != nil {
			v.Size += f.Size
			v.HasFile = true
			v.FileCount++
		}
	}
	return out, nil
}

type episode struct {
	ID         int64  `json:"id"`
	Season     int64  `json:"season"`
	Number     int64  `json:"number"`
	Absolute   int64  `json:"absolute,omitempty"`
	Title      string `json:"title"`
	AirDate    string `json:"airDate,omitempty"`
	AirDateUTC string `json:"airDateUtc,omitempty"`
	Monitored  bool   `json:"monitored"`
	FileID     int64  `json:"fileId,omitempty"`
	Scene      string `json:"scene,omitempty"` // XEM numbering, "3x05"
}

type season struct {
	Number    int64     `json:"number"`
	Monitored bool      `json:"monitored"`
	Episodes  []episode `json:"episodes"`
}

type file struct {
	ID           int64   `json:"id"`
	Path         string  `json:"path"`
	Size         int64   `json:"size"`
	Quality      string  `json:"quality"`
	Version      int64   `json:"version"`
	Group        string  `json:"group,omitempty"`
	ReleaseTitle string  `json:"releaseTitle,omitempty"`
	ImportedAt   string  `json:"importedAt"`
	Problem      string  `json:"problem,omitempty"` // missing on disk, cut off or unreadable
	EpisodeIDs   []int64 `json:"episodeIds,omitempty"`
	// Languages of the file's tracks (absent until read) and of the
	// subtitle files next to it.
	Tracks *tracks.Tracks `json:"tracks,omitempty"`
	// AudioAssumed: untagged audio is shown as the original language (anime series)
	AudioAssumed bool     `json:"audioAssumed,omitempty"`
	SubFiles     []string `json:"subFiles,omitempty"`
	// The tracks formatted as the MediaInfo naming tokens (absent until read).
	Media *media `json:"media,omitempty"`
}

type itemDetail struct {
	item
	Seasons []season          `json:"seasons,omitempty"`
	Files   []file            `json:"files"`
	Dates   map[string]string `json:"releaseDates,omitempty"`
}

func (s *Server) getItem(r *http.Request, _ auth.User) (any, error) {
	ctx := r.Context()
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	d := itemDetail{item: s.toItem(it), Files: []file{}}
	files, err := s.Store.Q.ListFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	assume := untaggedAudio(it)
	idx := map[int64]int{}
	for _, f := range files {
		idx[f.ID] = len(d.Files)
		v := file{ID: f.ID, Path: f.RelPath, Size: f.Size, Quality: f.Quality, Version: f.Version,
			Group: f.ReleaseGroup, ReleaseTitle: f.ReleaseTitle, ImportedAt: f.ImportedAt, Problem: f.Problem}
		// stored by rescans and the hourly tracks job: no folder listing on the share here
		json.Unmarshal([]byte(f.SubFilesJson), &v.SubFiles)
		if f.TracksJson != "" {
			v.Tracks = &tracks.Tracks{}
			json.Unmarshal([]byte(f.TracksJson), v.Tracks)
			v.Media = mediaOf(*v.Tracks, f.ReleaseTitle, f.RelPath)
			if i := slices.Index(v.Tracks.Audio, "?"); i >= 0 && assume != "" {
				v.AudioAssumed = true
				v.Tracks.Audio = slices.Delete(v.Tracks.Audio, i, i+1)
				if !slices.Contains(v.Tracks.Audio, assume) {
					v.Tracks.Audio = slices.Insert(v.Tracks.Audio, i, assume)
				}
			}
		}
		d.Files = append(d.Files, v)
		d.Size += f.Size
		d.HasFile = true
	}
	if it.Kind == "movie" {
		if m, err := s.Store.Q.GetMovieMeta(ctx, id); err == nil {
			d.Dates = map[string]string{"cinema": m.CinemaRelease.String, "digital": m.DigitalRelease.String, "physical": m.PhysicalRelease.String}
		}
		return d, nil
	}
	seasons, err := s.Store.Q.ListSeasons(ctx, id)
	if err != nil {
		return nil, err
	}
	eps, err := s.Store.Q.ListEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	pos := map[int64]int{}
	for _, sn := range seasons {
		pos[sn.Number] = len(d.Seasons)
		d.Seasons = append(d.Seasons, season{Number: sn.Number, Monitored: sn.Monitored, Episodes: []episode{}})
	}
	for _, e := range eps {
		v := episode{ID: e.ID, Season: e.Season, Number: e.Number, Absolute: e.Absolute.Int64, Title: e.Title,
			AirDate: e.AirDate.String, AirDateUTC: e.AirDateUtc.String, Monitored: e.Monitored, FileID: e.FileID.Int64}
		if e.SceneSeason.Valid {
			v.Scene = fmt.Sprintf("%dx%02d", e.SceneSeason.Int64, e.SceneEpisode.Int64)
		}
		if i, ok := idx[e.FileID.Int64]; ok && e.FileID.Valid {
			d.Files[i].EpisodeIDs = append(d.Files[i].EpisodeIDs, e.ID)
		}
		sn := &d.Seasons[pos[e.Season]]
		sn.Episodes = append(sn.Episodes, v)
	}
	return d, nil
}

type lookupResult struct {
	Kind      string `json:"kind"`
	TvdbID    int    `json:"tvdbId,omitempty"`
	TmdbID    int    `json:"tmdbId,omitempty"`
	Title     string `json:"title"`
	Year      int    `json:"year,omitempty"`
	Overview  string `json:"overview,omitempty"`
	Poster    string `json:"poster,omitempty"`
	Status    string `json:"status,omitempty"`
	Network   string `json:"network,omitempty"`
	Anime     bool   `json:"anime,omitempty"`    // TVDB genre "Anime", or Japanese animation on TMDB
	Provider  string `json:"provider,omitempty"` // series: where the result comes from
	LibraryID int64  `json:"libraryId,omitempty"`
	Outside   bool   `json:"outside,omitempty"` // the library item is outside the roots: Library import may take a folder for it
	Queued    int    `json:"queued,omitempty"`  // its downloads in the queue
}

// lookup searches metadata by title, or by id with "tvdb:N" / "tmdb:N"; series
// on TMDB, or on TheTVDB with provider=tvdb while its key is set.
func (s *Server) lookup(r *http.Request, _ auth.User) (any, error) {
	ctx := r.Context()
	q := r.URL.Query()
	kind, term := q.Get("kind"), strings.TrimSpace(q.Get("term"))
	if term == "" {
		return nil, bad("term is required")
	}
	ds, err := s.Store.Q.ListActiveDownloads(ctx)
	if err != nil {
		return nil, err
	}
	queued := map[int64]int{}
	for _, d := range ds {
		queued[d.ItemID.Int64]++
	}
	out := []lookupResult{}
	if kind == "movie" {
		ms, err := s.lookupMovies(ctx, term)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			v := lookupResult{Kind: "movie", TmdbID: m.TmdbID, Title: m.Title, Year: m.Year, Overview: m.Overview, Poster: m.Poster, Status: m.Status}
			if it, err := s.Store.Q.GetMovieByTmdb(ctx, store.NullInt(m.TmdbID)); err == nil {
				v.LibraryID, v.Outside, v.Queued = it.ID, s.Lib.Outside(it.Path), queued[it.ID]
			}
			out = append(out, v)
		}
		return out, nil
	}
	if kind != "series" {
		return nil, bad("kind must be series or movie")
	}
	provider := cmp.Or(q.Get("provider"), s.defaultProvider())
	ss, err := s.lookupSeries(ctx, term, provider)
	if err != nil {
		return nil, err
	}
	for _, m := range ss {
		v := lookupResult{Kind: "series", TvdbID: m.TvdbID, TmdbID: m.TmdbID, Title: m.Title, Year: m.Year, Overview: m.Overview,
			Poster: m.Poster, Status: m.Status, Network: m.Network, Anime: m.Anime(), Provider: provider}
		if it, ok := s.seriesInLibrary(ctx, m); ok {
			v.LibraryID, v.Outside, v.Queued = it.ID, s.Lib.Outside(it.Path), queued[it.ID]
		}
		out = append(out, v)
	}
	return out, nil
}

type addRequest struct {
	Kind       string `json:"kind"`
	TvdbID     int    `json:"tvdbId,omitempty"`
	TmdbID     int    `json:"tmdbId,omitempty"`
	Provider   string `json:"provider,omitempty"`     // series: tmdb (default) or tvdb
	Group      string `json:"episodeGroup,omitempty"` // series on TMDB: an episode group to follow
	SeriesType string `json:"seriesType,omitempty"`
	Profile    string `json:"profile,omitempty"`
	Monitored  bool   `json:"monitored"`
	Search     bool   `json:"search"`
	Path       string `json:"path,omitempty"` // an existing folder directly in the root (library import)
}

func (s *Server) checkProfile(kind, name string) error {
	p, ok := s.Config().Profiles[name]
	if !ok || p.Kind != kind {
		return bad(fmt.Sprintf("%q is not a %s profile", name, kind))
	}
	return nil
}

// defaultProvider is where series are searched and added unless another
// is asked for: TheTVDB while it is on, else TMDB.
func (s *Server) defaultProvider() string {
	if s.Lib.TVDBEnabled() {
		return library.TVDB
	}
	return library.TMDB
}

// addRef is the series to add on the chosen provider. A search result from
// the other provider brings its own id: the provider's one is looked up.
func (s *Server) addRef(ctx context.Context, req addRequest) (library.SeriesRef, error) {
	ref := library.SeriesRef{Provider: cmp.Or(req.Provider, s.defaultProvider()), ID: req.TmdbID, Group: req.Group}
	switch ref.Provider {
	case library.TMDB:
		ref.Provider = library.TMDB
		if ref.ID == 0 && req.TvdbID > 0 {
			id, err := s.Lib.TMDB.FindByTvdb(ctx, req.TvdbID)
			if errors.Is(err, metadata.ErrNotFound) {
				return ref, bad("TMDB knows no series with this TVDB id")
			}
			ref.ID = id
			return ref, err
		}
	case library.TVDB:
		ref.ID = req.TvdbID
		if ref.ID == 0 && req.TmdbID > 0 {
			m, err := s.Lib.Lookup(ctx, library.SeriesRef{Provider: library.TMDB, ID: req.TmdbID})
			if err != nil {
				return ref, err
			}
			if ref.ID = m.TvdbID; ref.ID == 0 {
				return ref, bad("TMDB knows no TVDB id for this series")
			}
		}
	default:
		return ref, bad("provider must be tmdb or tvdb")
	}
	return ref, nil
}

func (s *Server) addItem(r *http.Request, u auth.User) (any, error) {
	var req addRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	id, err := s.add(r.Context(), u, req)
	if err != nil {
		return nil, err
	}
	if req.Search && s.Config().Downloads() {
		s.background(u, scheduler.Target{ItemID: id})
	}
	return map[string]int64{"id": id}, nil
}

// add adds an item, with the files of its folder when it has one.
func (s *Server) add(ctx context.Context, u auth.User, req addRequest) (int64, error) {
	cfg := s.Config()
	if off := cfg.LibraryOff(req.Kind, req.SeriesType); off != "" && (req.Kind == "series" || req.Kind == "movie") {
		return 0, bad(off)
	}
	var id int64
	switch req.Kind {
	case "series":
		if req.SeriesType == "" {
			req.SeriesType = "standard"
		}
		if req.SeriesType != "standard" && req.SeriesType != "daily" && req.SeriesType != "anime" {
			return 0, bad("seriesType must be standard, daily or anime")
		}
		root := cfg.Paths.Roots.Series
		if req.SeriesType == "anime" {
			root = cfg.Paths.Roots.Anime
		}
		if req.Profile == "" {
			req.Profile = cfg.DefaultProfile("series", req.SeriesType)
		}
		if err := s.checkProfile(config.ProfileKind("series", req.SeriesType), req.Profile); err != nil {
			return 0, err
		}
		path, err := existingFolder(req.Path, root, req.SeriesType)
		if err != nil {
			return 0, err
		}
		ref, err := s.addRef(ctx, req)
		if err != nil {
			return 0, err
		}
		if ref.ID <= 0 {
			return 0, bad(ref.Provider + "Id is required")
		}
		if path == "" {
			m, err := s.Lib.Lookup(ctx, ref)
			if err != nil {
				return 0, err
			}
			if path, err = newFolder(root, importer.SeriesFolder(cfg.Naming, importer.NameData{Title: m.Title, Year: m.Year,
				TvdbID: m.TvdbID, TmdbID: m.TmdbID, ImdbID: m.ImdbID, Provider: ref.Provider})); err != nil {
				return 0, err
			}
		}
		id, err = s.Lib.AddSeries(ctx, actor(u), ref, library.SeriesOptions{Type: req.SeriesType, Profile: req.Profile,
			Path: path, Monitored: req.Monitored})
		if err != nil {
			return 0, err
		}
	case "movie":
		if req.Profile == "" {
			req.Profile = cfg.Defaults.MovieProfile
		}
		if err := s.checkProfile("movie", req.Profile); err != nil {
			return 0, err
		}
		m, err := s.Lib.Movies.Movie(ctx, req.TmdbID)
		if err != nil {
			return 0, err
		}
		path, err := existingFolder(req.Path, cfg.Paths.Roots.Movie, "movie")
		if err != nil {
			return 0, err
		}
		if path == "" {
			if path, err = newFolder(cfg.Paths.Roots.Movie, importer.MovieFolder(cfg.Naming, importer.NameData{Title: m.Title, Year: m.Year, TmdbID: m.TmdbID, ImdbID: m.ImdbID})); err != nil {
				return 0, err
			}
		}
		id, err = s.Lib.AddMovieFrom(ctx, actor(u), m, library.MovieOptions{Profile: req.Profile,
			Path: path, Monitored: req.Monitored})
		if err != nil {
			return 0, err
		}
	default:
		return 0, bad("kind must be series or movie")
	}
	if req.Path != "" { // its files are already there
		if _, err := s.Lib.Scan(ctx, actor(u), id); err != nil {
			slog.Warn("scan after add", "item", id, "err", err)
		}
	}
	return id, nil
}

// newFolder is a new item's folder in root, named by the templates. A title
// that names nothing (only dots or spaces) would make it root itself.
func newFolder(root, name string) (string, error) {
	p := filepath.Join(root, name)
	if !config.Inside(p, root) {
		return "", bad("this title names no folder: add it with an existing folder")
	}
	return p, nil
}

// existingFolder checks a folder an item is added with: it must already be
// in the item's root, directly. "" stays "" (a new folder is named).
func existingFolder(path, root, kind string) (string, error) {
	if path == "" {
		return "", nil
	}
	path = filepath.Clean(path)
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() || root == "" || filepath.Dir(path) != filepath.Clean(root) {
		return "", bad(fmt.Sprintf("%s is not a folder in the %s root", path, kind))
	}
	return path, nil
}

// background runs an automatic search as a task, as the arrs queue a
// search command.
func (s *Server) background(u auth.User, t scheduler.Target) Task {
	return s.start(u, "Search "+s.targetLabel(t), &t, func(ctx context.Context) (string, error) {
		picked, err := s.Search.Automatic(ctx, t, actor(u))
		if err != nil {
			return "", err
		}
		switch len(picked) {
		case 0:
			return "nothing grabbed", nil
		case 1:
			return "grabbed " + picked[0].Release.Title, nil
		}
		return fmt.Sprintf("grabbed %d releases", len(picked)), nil
	})
}

type updateRequest struct {
	Monitored  *bool   `json:"monitored,omitempty"`
	Profile    *string `json:"profile,omitempty"`
	SeriesType *string `json:"seriesType,omitempty"`
}

func (s *Server) update(ctx context.Context, u auth.User, id int64, req updateRequest) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	monitored, profile, seriesType := it.Monitored, it.Profile, it.SeriesType.String
	if req.Monitored != nil {
		monitored = *req.Monitored
	}
	if req.SeriesType != nil {
		if it.Kind != "series" || (*req.SeriesType != "standard" && *req.SeriesType != "daily" && *req.SeriesType != "anime") {
			return bad("seriesType must be standard, daily or anime (series only)")
		}
		if (*req.SeriesType == "anime") != (it.SeriesType.String == "anime") {
			return bad("anime is its own library: move the series there instead of changing its type")
		}
		seriesType = *req.SeriesType
	}
	kind := config.ProfileKind(it.Kind, seriesType)
	if req.Profile != nil {
		profile = *req.Profile
	}
	if req.Profile != nil || req.SeriesType != nil {
		if err := s.checkProfile(kind, profile); err != nil {
			return err
		}
	}
	return s.Lib.Settings(ctx, actor(u), id, monitored, profile, it.Path, seriesType)
}

func (s *Server) updateItem(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req updateRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return nil, s.update(r.Context(), u, id, req)
}

func (s *Server) bulk(r *http.Request, u auth.User) (any, error) {
	var req struct {
		IDs []int64 `json:"ids"`
		updateRequest
		Search      bool `json:"search"`
		Rename      bool `json:"rename"` // apply every item's rename plan, in one task
		Delete      bool `json:"delete"`
		DeleteFiles bool `json:"deleteFiles"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Search {
		if err := s.downloadsOn(); err != nil {
			return nil, err
		}
	}
	if req.Delete {
		if req.Search || req.Rename || req.Monitored != nil || req.Profile != nil || req.SeriesType != nil {
			return nil, bad("delete cannot be combined with other changes")
		}
		// a task: removing folders on a network share takes seconds each, longer than a request should wait
		ids, files := req.IDs, req.DeleteFiles
		label := fmt.Sprintf("Delete %d item%s", len(ids), plural(len(ids)))
		if files {
			label += " and their folders"
		}
		return TaskStarted{s.startFor(u, label, nil, time.Hour, func(ctx context.Context) (string, error) {
			n, gone := 0, 0
			var errs []error
			progress(ctx, 0, len(ids))
			for i, id := range ids {
				if ctx.Err() != nil {
					errs = append(errs, ctx.Err())
					break
				}
				switch err := s.Lib.Delete(ctx, actor(u), id, files); {
				case errors.Is(err, sql.ErrNoRows):
					gone++ // deleted already (a stale selection)
				case err != nil:
					errs = append(errs, fmt.Errorf("item %d: %w", id, err))
				default:
					n++
				}
				progress(ctx, i+1, len(ids))
			}
			msg := fmt.Sprintf("deleted %d item%s", n, plural(n))
			if gone > 0 {
				msg += fmt.Sprintf(", %d already gone", gone)
			}
			return msg, errors.Join(errs...)
		})}, nil
	}
	for _, id := range req.IDs {
		if req.Monitored != nil || req.Profile != nil || req.SeriesType != nil {
			if err := s.update(r.Context(), u, id, req.updateRequest); err != nil {
				return nil, fmt.Errorf("item %d: %w", id, err)
			}
		}
		if req.Search {
			s.background(u, scheduler.Target{ItemID: id})
		}
	}
	if !req.Rename {
		return nil, nil
	}
	ids := req.IDs
	return TaskStarted{s.start(u, fmt.Sprintf("Rename files of %d item%s", len(ids), plural(len(ids))), nil, func(ctx context.Context) (string, error) {
		n := 0
		var errs []error
		progress(ctx, 0, len(ids))
		for i, id := range ids {
			k, err := s.renameFiles(ctx, u, id, nil)
			n += k
			if err != nil {
				errs = append(errs, fmt.Errorf("item %d: %w", id, err))
			}
			progress(ctx, i+1, len(ids))
		}
		return fmt.Sprintf("renamed %d file%s", n, plural(n)), errors.Join(errs...)
	})}, nil
}

// folderRename is the item's folder as the naming templates name it, or ""
// when it already is.
func (s *Server) folderRename(it db.Item) string {
	n := s.Config().Naming
	nd := importer.NameData{Title: it.Title, Year: int(it.Year.Int64), TvdbID: int(it.TvdbID.Int64), TmdbID: int(it.TmdbID.Int64),
		ImdbID: it.ImdbID.String, Provider: it.Provider}
	name := importer.SeriesFolder(n, nd)
	if it.Kind == "movie" {
		name = importer.MovieFolder(n, nd)
	}
	if name == "" || name == filepath.Base(it.Path) {
		return ""
	}
	return filepath.Join(filepath.Dir(it.Path), name)
}

// renamePlan is the item's rename plan: its folder first (file id 0, full
// paths), when that is named otherwise, then its files (paths in the folder).
func (s *Server) renamePlan(ctx context.Context, id int64) ([]importer.Rename, error) {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return nil, err
	}
	plan := []importer.Rename{}
	if to := s.folderRename(it); to != "" {
		plan = append(plan, importer.Rename{From: it.Path, To: to})
	}
	files, err := s.Importer.RenamePlan(ctx, id)
	return append(plan, files...), err
}

// renameFiles renames an item's folder and files as its rename plan says
// (only those in fileIDs, when given; 0 is the folder).
func (s *Server) renameFiles(ctx context.Context, u auth.User, id int64, fileIDs []int64) (int, error) {
	plan, err := s.renamePlan(ctx, id)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range plan {
		if fileIDs != nil && !slices.Contains(fileIDs, p.FileID) {
			continue
		}
		if p.FileID == 0 {
			it, err := s.Store.Q.GetItem(ctx, id)
			if err != nil {
				return n, err
			}
			if err := s.Lib.Move(ctx, actor(u), id, p.To, it.SeriesType.String, it.Profile); err != nil {
				return n, err
			}
			n++
			continue
		}
		if err := s.Lib.RenameFile(ctx, actor(u), p.FileID, p.To); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (s *Server) deleteItem(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	deleteFiles := r.URL.Query().Get("deleteFiles") == "true"
	return nil, s.Lib.Delete(r.Context(), actor(u), id, deleteFiles)
}

func (s *Server) refresh(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	it, err := s.Store.Q.GetItem(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if it.Kind == "series" {
		return nil, s.Lib.RefreshSeries(r.Context(), actor(u), id)
	}
	return nil, s.Lib.RefreshMovie(r.Context(), actor(u), id)
}

func (s *Server) rescan(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.Lib.Scan(r.Context(), actor(u), id)
}

// rescanAll rescans every item's folder as a task: a slow share can take
// minutes, longer than a request should wait.
func (s *Server) rescanAll(_ *http.Request, u auth.User) (any, error) {
	return TaskStarted{s.start(u, "Rescan library", nil, func(ctx context.Context) (string, error) {
		res, err := s.scanAll(ctx, u)
		msg := fmt.Sprintf("%d file%s found, %d gone", res.Added, plural(res.Added), res.Removed)
		if n := len(res.Unmatched); n > 0 {
			msg += fmt.Sprintf(", %d not matched", n)
		}
		if res.Skipped != "" {
			msg += "; " + res.Skipped
		}
		return msg, err
	})}, nil
}

func (s *Server) scanAll(ctx context.Context, u auth.User) (library.ScanResult, error) {
	var total library.ScanResult
	items, err := s.Store.Q.ListAllItems(ctx)
	if err != nil {
		return total, err
	}
	skipped := map[string]int{} // reason: items
	for i, it := range items {
		progress(ctx, i, len(items))
		res, err := s.Lib.Scan(ctx, actor(u), it.ID)
		if err != nil {
			return total, fmt.Errorf("%s: %w", it.Title, err)
		}
		if res.Skipped != "" {
			skipped[res.Skipped]++
			continue
		}
		total.Added += res.Added
		total.Removed += res.Removed
		for _, p := range res.Unmatched {
			total.Unmatched = append(total.Unmatched, filepath.Join(it.Path, p))
		}
	}
	var notes []string
	for reason, n := range skipped {
		notes = append(notes, fmt.Sprintf("%d not scanned: %s", n, reason))
	}
	slices.Sort(notes)
	total.Skipped = strings.Join(notes, "; ")
	return total, nil
}

// unknownEntry is something in a root the library does not know. A folder
// directly in a root can be added as an item: Kind is the root's, Term what
// to look it up by (the id its name carries, else its title).
type unknownEntry struct {
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
	Term string `json:"term,omitempty"`
	// the ids the folder's name carries ([tvdbid-N], {tmdb-N}, …): movies by TMDB only
	TvdbID int `json:"tvdbId,omitempty"`
	TmdbID int `json:"tmdbId,omitempty"`
	// a file deeper in a root: the folder directly in the root it is in
	Folder string `json:"folder,omitempty"`
}

var (
	folderID   = regexp.MustCompile(`(?i)\b(tvdb|tmdb)(?:id)?[-=](\d+)`)
	folderTags = regexp.MustCompile(`\s*(\[[^\]]*\]|\{[^}]*\})`)
	folderYear = regexp.MustCompile(`\s*\(\d{4}\)$`)
)

func (s *Server) unknown(r *http.Request, _ auth.User) (any, error) {
	return s.unknownEntries(r.Context())
}

// CountUnknown counts the unknown entries for the sidebar (a job, and after
// library changes).
func (s *Server) CountUnknown(ctx context.Context) error {
	_, err := s.unknownEntries(ctx)
	return err
}

// recountUnknown counts again in the background; requests while a count runs
// are folded into one more count.
func (s *Server) recountUnknown() {
	s.unknownCount.dirty.Store(true)
	if !s.unknownCount.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for s.unknownCount.dirty.Swap(false) {
			if err := scheduler.Safely(func() error { return s.CountUnknown(cmp.Or(s.Ctx, context.Background())) }); err != nil {
				slog.Warn("counting unknown files", "err", err)
			}
		}
		s.unknownCount.busy.Store(false)
		if s.unknownCount.dirty.Load() {
			s.recountUnknown()
		}
	}()
}

func (s *Server) unknownEntries(ctx context.Context) ([]unknownEntry, error) {
	rs := s.Config().Paths.Roots
	paths, err := s.Lib.Unknown(ctx, []string{rs.Series, rs.Anime, rs.Movie})
	if err != nil {
		return nil, err
	}
	kinds := map[string]string{}
	for k, root := range map[string]string{"series": rs.Series, "anime": rs.Anime, "movie": rs.Movie} {
		if root != "" {
			kinds[filepath.Clean(root)] = k
		}
	}
	out := []unknownEntry{}
	for _, p := range paths {
		e := unknownEntry{Path: p, Folder: topFolder(p, rs)}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			e.Kind = kinds[filepath.Dir(p)]
		}
		if e.Kind != "" {
			e.Term = folderTerm(filepath.Base(p), e.Kind)
			e.TvdbID, e.TmdbID = folderIDs(filepath.Base(p), e.Kind)
		}
		out = append(out, e)
	}
	s.unknownCount.n.Store(int64(len(out)))
	return out, nil
}

// topFolder is the folder directly in a root that holds p, when p lies deeper.
func topFolder(p string, rs config.ByKind) string {
	for _, root := range []string{rs.Series, rs.Anime, rs.Movie} {
		if root == "" {
			continue
		}
		rel, ok := config.Within(root, p)
		if !ok || rel == "." {
			continue
		}
		if first, rest, deeper := strings.Cut(rel, string(filepath.Separator)); deeper && rest != "" {
			return filepath.Join(root, first)
		}
	}
	return ""
}

// folderTerm is what a folder's name says to look it up by: "tvdb:N" or
// "tmdb:N" when it carries the id the kind is looked up by, else its title
// (with its year for movies, which the movie search understands).
func folderTerm(name, kind string) string {
	want := "tvdb"
	if kind == "movie" {
		want = "tmdb"
	}
	for _, m := range folderID.FindAllStringSubmatch(name, -1) {
		if strings.EqualFold(m[1], want) {
			return want + ":" + m[2]
		}
	}
	t := strings.TrimSpace(folderTags.ReplaceAllString(name, ""))
	if kind != "movie" {
		t = folderYear.ReplaceAllString(t, "")
	}
	return t
}

// folderIDs reads the TVDB and TMDB ids in a folder's name; a movie folder's
// TVDB id is ignored.
func folderIDs(name, kind string) (tvdb, tmdb int) {
	for _, m := range folderID.FindAllStringSubmatch(name, -1) {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		switch {
		case strings.EqualFold(m[1], "tmdb") && tmdb == 0:
			tmdb = n
		case strings.EqualFold(m[1], "tvdb") && tvdb == 0 && kind != "movie":
			tvdb = n
		}
	}
	return tvdb, tmdb
}

func (s *Server) reidentify(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		ID int `json:"id"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.ID <= 0 {
		return nil, bad("id must be the series' TMDB or TVDB id (as its provider), or a movie's TMDB id")
	}
	return nil, s.Lib.Reidentify(r.Context(), actor(u), id, req.ID)
}

func (s *Server) setSeason(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(r.PathValue("season"))
	if err != nil {
		return nil, bad("invalid season")
	}
	var req struct {
		Monitored bool `json:"monitored"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return nil, s.Lib.SetSeasonMonitored(r.Context(), actor(u), id, n, req.Monitored)
}

func (s *Server) setEpisode(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		Monitored bool `json:"monitored"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	e, err := s.Store.Q.GetEpisode(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return nil, s.Lib.SetEpisodeMonitored(r.Context(), actor(u), e.ItemID, id, req.Monitored)
}

func (s *Server) renamePreview(r *http.Request, _ auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.renamePlan(r.Context(), id)
}

func (s *Server) rename(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		FileIDs []int64 `json:"fileIds"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.FileIDs == nil {
		req.FileIDs = []int64{}
	}
	_, err = s.renameFiles(r.Context(), u, id, req.FileIDs)
	return nil, err
}

func (s *Server) deleteFile(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return nil, s.Lib.DeleteFile(r.Context(), actor(u), id)
}

// deleteFiles deletes some of an item's files (a season, or episodes picked
// in the UI). With unmonitor their episodes are unmonitored too, so the
// wanted search does not fetch them again.
func (s *Server) deleteFiles(r *http.Request, u auth.User) (any, error) {
	ctx := r.Context()
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		FileIDs   []int64 `json:"fileIds"`
		Unmonitor bool    `json:"unmonitor"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	eps, err := s.Store.Q.ListEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, fid := range req.FileIDs {
		f, err := s.Store.Q.GetFile(ctx, fid)
		if err != nil {
			return nil, err
		}
		if f.ItemID != id {
			return nil, bad(fmt.Sprintf("file %d is not this item's", fid))
		}
	}
	deleted := 0
	for _, fid := range req.FileIDs {
		if err := s.Lib.DeleteFile(ctx, actor(u), fid); err != nil {
			if deleted == 0 {
				return nil, err
			}
			return map[string]any{"deleted": deleted, "error": err.Error()}, nil
		}
		deleted++
		if !req.Unmonitor {
			continue
		}
		for _, e := range eps {
			if e.FileID.Int64 == fid && e.Monitored {
				if err := s.Lib.SetEpisodeMonitored(ctx, actor(u), id, e.ID, false); err != nil {
					return nil, err
				}
			}
		}
	}
	return map[string]any{"deleted": deleted}, nil
}

// failFile is "mark as failed" for an imported release (Sonarr's history
// action): the file is deleted, its release blocklisted for the item, and its
// episodes (or the movie) searched again.
func (s *Server) failFile(r *http.Request, u auth.User) (any, error) {
	if err := s.downloadsOn(); err != nil { // marking as failed searches again
		return nil, err
	}
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	title, itemID, episodes, err := s.Lib.FailFile(r.Context(), actor(u), id)
	if err != nil {
		return nil, err
	}
	return TaskStarted{s.start(u, "Search again for "+title, nil, func(ctx context.Context) (string, error) {
		return "done", s.Search.Redownload(ctx, itemID, episodes)
	})}, nil
}

// failFiles marks the picked files of an item as failed and searches again
// for all their episodes in one task.
func (s *Server) failFiles(r *http.Request, u auth.User) (any, error) {
	if err := s.downloadsOn(); err != nil { // marking as failed searches again
		return nil, err
	}
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		FileIDs []int64 `json:"fileIds"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if len(req.FileIDs) == 0 {
		return nil, bad("no files")
	}
	failed, skipped, episodes, err := s.Lib.FailFiles(r.Context(), actor(u), id, req.FileIDs)
	if err != nil && failed == 0 {
		return nil, err
	}
	out := struct {
		Failed  int      `json:"failed"`
		Skipped []string `json:"skipped"`
		Task    *Task    `json:"task,omitempty"`
		Error   string   `json:"error,omitempty"` // a file that failed after others: they stay failed
	}{Failed: failed, Skipped: append([]string{}, skipped...)}
	if err != nil {
		out.Error = err.Error()
	}
	if failed > 0 {
		t := s.start(u, fmt.Sprintf("Search again for %d failed file%s", failed, plural(failed)), nil, func(ctx context.Context) (string, error) {
			return "done", s.Search.Redownload(ctx, id, episodes)
		})
		out.Task = &t
	}
	return out, nil
}

func (s *Server) reassign(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		ItemID     int64   `json:"itemId"`
		EpisodeIDs []int64 `json:"episodeIds,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return nil, s.Lib.Reassign(r.Context(), actor(u), id, req.ItemID, "", req.EpisodeIDs)
}

// move moves a series between the series and anime libraries.
func (s *Server) move(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		SeriesType string `json:"seriesType"`
		Profile    string `json:"profile,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	it, err := s.Store.Q.GetItem(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if it.Kind != "series" {
		return nil, bad("only series move between libraries")
	}
	if req.SeriesType != "standard" && req.SeriesType != "daily" && req.SeriesType != "anime" {
		return nil, bad("seriesType must be standard, daily or anime")
	}
	cfg := s.Config()
	if off := cfg.LibraryOff("series", req.SeriesType); off != "" {
		return nil, bad(off)
	}
	kind := config.ProfileKind("series", req.SeriesType)
	if req.Profile == "" {
		req.Profile = it.Profile
		if kind != config.ProfileKind("series", it.SeriesType.String) {
			req.Profile = cfg.DefaultProfile("series", req.SeriesType)
		}
	}
	if err := s.checkProfile(kind, req.Profile); err != nil {
		return nil, err
	}
	path := it.Path
	if kind != config.ProfileKind("series", it.SeriesType.String) {
		root := cfg.Paths.Roots.Series
		if kind == "anime" {
			root = cfg.Paths.Roots.Anime
		}
		path = filepath.Join(root, filepath.Base(it.Path))
	}
	if err := s.Lib.Move(r.Context(), actor(u), id, path, req.SeriesType, req.Profile); err != nil {
		return nil, bad(err.Error())
	}
	return nil, nil
}

type media struct {
	Video    string `json:"video,omitempty"` // codec, e.g. x265, HEVC, AV1
	BitDepth string `json:"bitDepth,omitempty"`
	HDR      string `json:"hdr,omitempty"`   // dynamic range type, e.g. DV HDR10
	Audio    string `json:"audio,omitempty"` // primary track codec, e.g. EAC3 Atmos
	Channels string `json:"channels,omitempty"`
}

// mediaOf formats a file's tracks as its name would (the release name tells
// x265 from HEVC, Atmos and HDR10+, as in naming).
func mediaOf(t tracks.Tracks, releaseTitle, relPath string) *media {
	scene := releaseTitle
	if strings.TrimSpace(scene) == "" {
		scene = filepath.Base(relPath)
	}
	m := media{Video: t.VideoCodec(scene), HDR: t.DynamicRangeType(scene), Audio: t.AudioCodec(scene), Channels: t.AudioChannels()}
	if m.Video != "" {
		m.BitDepth = t.VideoBitDepth()
	}
	if m == (media{}) {
		return nil
	}
	return &m
}

type fileProblem struct {
	ID      int64  `json:"id"`
	ItemID  int64  `json:"itemId"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Path    string `json:"path"` // relative to the item's folder
	Size    int64  `json:"size"`
	Problem string `json:"problem"`
}

// fileProblems lists the files the tracks job and the hourly folder pass found
// missing on disk, cut off or unreadable.
func (s *Server) fileProblems(r *http.Request, _ auth.User) (any, error) {
	rows, err := s.Store.Q.ListFileProblems(r.Context())
	if err != nil {
		return nil, err
	}
	out := []fileProblem{}
	for _, f := range rows {
		out = append(out, fileProblem{ID: f.ID, ItemID: f.ItemID, Title: f.Title, Kind: f.Kind, Path: f.RelPath, Size: f.Size, Problem: f.Problem})
	}
	return out, nil
}

// untaggedAudio is the language an anime series' untagged audio is taken to
// be: the original one (some encodes tag their Japanese audio "und").
// Shown only; names and stored tracks keep what the file says.
func untaggedAudio(it db.Item) string {
	if it.Kind != "series" || it.SeriesType.String != "anime" {
		return ""
	}
	var meta struct {
		OriginalLanguage string `json:"originalLanguage"`
	}
	json.Unmarshal([]byte(it.MetadataJson), &meta)
	return parse.LanguageCode(meta.OriginalLanguage)
}
