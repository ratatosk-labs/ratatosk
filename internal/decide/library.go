package decide

import (
	"context"
	"encoding/json"
	"ratatosk/internal/scene"
	"slices"
	"strings"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/parse"
	"ratatosk/internal/store/db"
)

// Library is an in-memory snapshot of what release matching needs. It is
// rebuilt for each sync; the library is small (hundreds of items).
type Library struct {
	Series []*Series
	Movies []*Movie
	Scenes *scene.Scenes
	Grabs  []Grab // recent grabs (downloads), newest last
	Blocks []Block
	// Outside holds the items DropOutside left out.
	Outside map[int64]bool
}

type Series struct {
	ID                        int64
	Path                      string
	TvdbID, TmdbID            int
	OnTMDB                    bool // metadata from TMDB
	TvdbNumbering             bool // on TMDB, with TheTVDB's episode numbers (XEM confirms them): scene data applies as on TVDB
	ImdbID                    string
	Title                     string
	CleanTitle, CleanOriginal string
	Year                      int
	Type                      string // standard, daily, anime
	Monitored                 bool
	Profile                   string
	Runtime                   int
	OriginalLanguage          string
	Episodes                  []*Episode
	SceneNumbering            bool // XEM numbering present (UseSceneNumbering)
	UnmonitoredSeasons        map[int]bool
}

type Episode struct {
	ID                                       int64
	Season, Number, Absolute                 int
	AirDate                                  string    // YYYY-MM-DD or ""
	AirDateUTC                               time.Time // zero when unknown
	Runtime                                  int
	Title                                    string
	Monitored                                bool
	SceneSeason, SceneEpisode, SceneAbsolute *int
	File                                     *File
	LastSearch                               time.Time
}

type File struct {
	ID           int64
	Quality      parse.Quality
	Group        string
	ReleaseTitle string // original release name ("" when unknown)
	RelPath      string
	Languages    []string
	Edition      string
	Size         int64
	Imported     time.Time
	Episodes     []int64 // episode ids sharing the file
}

type Movie struct {
	ID                        int64
	Path                      string
	TmdbID                    int
	ImdbID                    string
	Title                     string
	CleanTitle, CleanOriginal string
	AltTitles                 []string // cleaned
	Year                      int
	Monitored                 bool
	Profile                   string
	Runtime                   int
	OriginalLanguage          string
	Digital, Physical, Cinema time.Time
	File                      *File
	LastSearch                time.Time
}

// Grab is a recorded grab (a downloads row).
type Grab struct {
	ItemID       int64
	EpisodeIDs   []int64
	Title        string
	Quality      parse.Quality
	Languages    []string
	Size         int64
	Group        string
	Indexer      string
	At           time.Time
	State        string
	DownloadURL  string
	ReleaseTitle string // parse.Result.ReleaseTitle, for CF title matching
}

// Block is a blocklisted release.
type Block struct {
	ItemID         int64
	Title, Indexer string
	GUID           string
	At             time.Time
}

// Grab target and decision details stored with a download.
type Target struct {
	EpisodeIDs []int64 `json:"episodes,omitempty"`
}

type grabInfo struct {
	Quality      parse.Quality `json:"quality"`
	Languages    []string      `json:"languages"`
	Group        string        `json:"group"`
	ReleaseTitle string        `json:"releaseTitle"`
}

// DropOutside leaves out the items whose folder outside says is outside the
// library roots: nothing is decided, searched or grabbed for them.
func (l *Library) DropOutside(outside func(path string) bool) {
	if outside == nil {
		return
	}
	l.Outside = map[int64]bool{}
	drop := func(id int64, path string) bool {
		l.Outside[id] = outside(path)
		return l.Outside[id]
	}
	l.Series = slices.DeleteFunc(l.Series, func(s *Series) bool { return drop(s.ID, s.Path) })
	l.Movies = slices.DeleteFunc(l.Movies, func(m *Movie) bool { return drop(m.ID, m.Path) })
}

func ts(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// Load builds the snapshot from the store. grabsSince bounds the downloads read.
func Load(ctx context.Context, q *db.Queries, scenes *scene.Scenes, grabsSince time.Time) (*Library, error) {
	lib := &Library{Scenes: scenes}
	files := map[int64]*File{}
	fileRows, err := q.ListAllFiles(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range fileRows {
		var extra struct {
			Languages []string `json:"languages"`
			Edition   string   `json:"edition"`
		}
		json.Unmarshal([]byte(f.ParseJson), &extra)
		files[f.ID] = &File{ID: f.ID, Quality: parse.Quality{Name: f.Quality, Version: int(f.Version), Real: int(f.Real)},
			Group: f.ReleaseGroup, ReleaseTitle: f.ReleaseTitle, RelPath: f.RelPath, Languages: extra.Languages,
			Edition: extra.Edition, Size: f.Size, Imported: ts(f.ImportedAt)}
	}
	fileOfItem := map[int64]*File{}
	for _, f := range fileRows {
		fileOfItem[f.ItemID] = files[f.ID]
	}

	eps, err := q.ListAllEpisodes(ctx)
	if err != nil {
		return nil, err
	}
	byItem := map[int64][]*Episode{}
	for _, e := range eps {
		ep := &Episode{ID: e.ID, Season: int(e.Season), Number: int(e.Number), Absolute: int(e.Absolute.Int64),
			AirDate: e.AirDate.String, AirDateUTC: ts(e.AirDateUtc.String), Runtime: int(e.Runtime), Title: e.Title,
			Monitored: e.Monitored, SceneSeason: intPtr(e.SceneSeason.Valid, e.SceneSeason.Int64),
			SceneEpisode: intPtr(e.SceneEpisode.Valid, e.SceneEpisode.Int64), SceneAbsolute: intPtr(e.SceneAbsolute.Valid, e.SceneAbsolute.Int64),
			LastSearch: ts(e.LastSearchAt.String)}
		if e.FileID.Valid {
			if f := files[e.FileID.Int64]; f != nil {
				ep.File = f
				f.Episodes = append(f.Episodes, ep.ID)
			}
		}
		byItem[e.ItemID] = append(byItem[e.ItemID], ep)
	}

	var meta struct {
		OriginalTitle     string   `json:"originalTitle"`
		OriginalLanguage  string   `json:"originalLanguage"`
		Runtime           int      `json:"runtime"`
		AlternativeTitles []string `json:"alternativeTitles"`
	}
	seasonRows, err := q.ListAllSeasons(ctx)
	if err != nil {
		return nil, err
	}
	off := map[int64]map[int]bool{}
	for _, r := range seasonRows {
		if !r.Monitored {
			if off[r.ItemID] == nil {
				off[r.ItemID] = map[int]bool{}
			}
			off[r.ItemID][int(r.Number)] = true
		}
	}
	series, err := q.ListItems(ctx, "series")
	if err != nil {
		return nil, err
	}
	for _, it := range series {
		meta.OriginalTitle, meta.OriginalLanguage, meta.Runtime = "", "", 0
		json.Unmarshal([]byte(it.MetadataJson), &meta)
		s := &Series{ID: it.ID, Path: it.Path, TvdbID: int(it.TvdbID.Int64), TmdbID: int(it.TmdbID.Int64), ImdbID: it.ImdbID.String, Title: it.Title,
			CleanTitle: parse.CleanTitle(it.Title), Year: int(it.Year.Int64), Type: it.SeriesType.String,
			Monitored: it.Monitored, Profile: it.Profile, Runtime: meta.Runtime, OriginalLanguage: meta.OriginalLanguage,
			Episodes: byItem[it.ID], UnmonitoredSeasons: off[it.ID]}
		if meta.OriginalTitle != "" {
			s.CleanOriginal = parse.CleanTitle(meta.OriginalTitle)
		}
		s.OnTMDB, s.TvdbNumbering = it.Provider == "tmdb", it.TvdbNumbering
		for _, e := range s.Episodes {
			s.SceneNumbering = s.SceneNumbering || e.SceneEpisode != nil
		}
		lib.Series = append(lib.Series, s)
	}

	mm, err := q.ListAllMovieMeta(ctx)
	if err != nil {
		return nil, err
	}
	dates := map[int64]db.MovieMetum{}
	for _, m := range mm {
		dates[m.ItemID] = m
	}
	movies, err := q.ListItems(ctx, "movie")
	if err != nil {
		return nil, err
	}
	for _, it := range movies {
		meta.OriginalTitle, meta.OriginalLanguage, meta.Runtime, meta.AlternativeTitles = "", "", 0, nil
		json.Unmarshal([]byte(it.MetadataJson), &meta)
		d := dates[it.ID]
		m := &Movie{ID: it.ID, Path: it.Path, TmdbID: int(it.TmdbID.Int64), ImdbID: it.ImdbID.String, Title: it.Title,
			CleanTitle: parse.CleanMovieTitle(it.Title), Year: int(it.Year.Int64), Monitored: it.Monitored,
			Profile: it.Profile, Runtime: meta.Runtime, OriginalLanguage: meta.OriginalLanguage,
			Digital: day(d.DigitalRelease.String), Physical: day(d.PhysicalRelease.String), Cinema: day(d.CinemaRelease.String),
			File: fileOfItem[it.ID], LastSearch: ts(it.LastSearchAt.String)}
		if meta.OriginalTitle != "" {
			m.CleanOriginal = parse.CleanMovieTitle(meta.OriginalTitle)
		}
		for _, t := range meta.AlternativeTitles {
			m.AltTitles = append(m.AltTitles, parse.CleanMovieTitle(t))
		}
		lib.Movies = append(lib.Movies, m)
	}

	if lib.Grabs, err = LoadGrabs(ctx, q, grabsSince); err != nil {
		return nil, err
	}

	blocks, err := q.ListBlocklist(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range blocks {
		lib.Blocks = append(lib.Blocks, Block{ItemID: b.ItemID, Title: b.ReleaseTitle, Indexer: b.Indexer, GUID: b.Guid, At: ts(b.At)})
	}
	return lib, nil
}

// LoadGrabs lists the downloads grabbed since a time, oldest first.
func LoadGrabs(ctx context.Context, q *db.Queries, since time.Time) ([]Grab, error) {
	downloads, err := q.ListDownloadsSince(ctx, since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	var grabs []Grab
	for _, d := range downloads {
		var rel struct {
			Title       string `json:"title"`
			Size        int64  `json:"size"`
			Indexer     string `json:"indexer"`
			DownloadURL string `json:"downloadUrl"`
		}
		var info grabInfo
		var target Target
		json.Unmarshal([]byte(d.ReleaseJson), &rel)
		json.Unmarshal([]byte(d.DecisionJson), &info)
		json.Unmarshal([]byte(d.TargetJson), &target)
		grabs = append(grabs, Grab{ItemID: d.ItemID.Int64, EpisodeIDs: target.EpisodeIDs, Title: rel.Title,
			Quality: info.Quality, Languages: info.Languages, Size: rel.Size, Group: info.Group, Indexer: rel.Indexer,
			At: ts(d.GrabbedAt), State: d.State, DownloadURL: rel.DownloadURL, ReleaseTitle: info.ReleaseTitle})
	}
	return grabs, nil
}

func intPtr(valid bool, n int64) *int {
	if !valid {
		return nil
	}
	v := int(n)
	return &v
}

func day(s string) time.Time {
	t, _ := time.Parse("2006-01-02", strings.TrimSpace(s))
	return t
}

// ownNumbering reports whether the series numbers its episodes its own way:
// on TMDB without TheTVDB's numbers. XEM and scene mappings, keyed by TVDB
// numbering, then give it no scene numbering and only whole-series names.
func (s *Series) ownNumbering() bool { return s.OnTMDB && !s.TvdbNumbering }

// SceneTvdb is the TVDB id scene mappings and XEM know the series by; 0 for a
// series with its own numbering (ownNumbering).
func (s *Series) SceneTvdb() int {
	if s.ownNumbering() {
		return 0
	}
	return s.TvdbID
}

// Provider is where the series' metadata comes from: tmdb or tvdb.
func (s *Series) Provider() string {
	if s.OnTMDB {
		return "tmdb"
	}
	return "tvdb"
}

// allSeasons reports whether a scene mapping names the whole series, not one
// TVDB season.
func allSeasons(m *metadata.SceneMapping) bool { return m.SeasonOr(-1) < 0 && m.SceneSeasonOr(-1) < 0 }

// sceneFits reports whether a scene mapping may name its series. A series with
// its own numbering (ownNumbering) takes XEM's names through its TVDB id, but
// only those for all seasons: season-bound names use TVDB numbering.
func (l *Library) sceneFits(m *metadata.SceneMapping) bool {
	s := l.seriesByTvdb(m.TvdbID)
	return s == nil || !s.ownNumbering() || allSeasons(m)
}

// sceneTvdb is FindTvdbID, skipping mappings that do not fit (see sceneFits).
func (l *Library) sceneTvdb(title, release string, season int) int {
	m, _ := l.Scenes.FindSceneMapping(title, release, season)
	if m == nil || !l.sceneFits(m) {
		return 0
	}
	return m.TvdbID
}

// SceneMappings are the scene names to search the series by: all of them, or
// the whole-series ones for a series with its own numbering (see sceneFits).
func (l *Library) SceneMappings(s *Series) []*metadata.SceneMapping {
	if !s.ownNumbering() {
		return l.Scenes.ByTvdb(s.TvdbID)
	}
	var out []*metadata.SceneMapping
	if s.TvdbID > 0 {
		for _, m := range l.Scenes.ByTvdb(s.TvdbID) {
			if allSeasons(m) {
				out = append(out, m)
			}
		}
	}
	return out
}
