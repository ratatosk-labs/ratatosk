// Package library owns series, movies, their seasons, episodes and files.
// Every change is written to history with the acting user.
package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"

	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// Actor is who performs an action: an OIDC subject, "local:admin", "anonymous" or "system".
type Actor struct{ ID, Name string }

var System = Actor{ID: "system"}

type Service struct {
	Store *store.Store
	TMDB  metadata.TMDBSeries
	// TVDB serves series on TheTVDB while TVDBOn says its key is set (nil: on
	// when TVDB is set). While off, those series keep their last metadata.
	TVDB   metadata.SeriesProvider
	TVDBOn func() bool
	Movies metadata.MovieProvider
	Xem    metadata.Xem // optional
	// Roots are the library root folders; an item folder is deleted only inside one.
	Roots func() []string
	Now   func() time.Time
}

func (s *Service) now() string {
	if s.Now == nil {
		return time.Now().UTC().Format(time.RFC3339)
	}
	return s.Now().UTC().Format(time.RFC3339)
}

// tx runs fn in a transaction.
func (s *Service) tx(ctx context.Context, fn func(q *db.Queries) error) error {
	t, err := s.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err := fn(s.Store.Q.WithTx(t)); err != nil {
		return err
	}
	return s.Store.Commit(t)
}

func (s *Service) history(ctx context.Context, q *db.Queries, a Actor, action string, itemID, episodeID, fileID int64, data any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return q.InsertHistory(ctx, db.InsertHistoryParams{
		At: s.now(), Actor: a.ID, ActorName: a.Name, Action: action,
		ItemID: store.NullID(itemID), EpisodeID: store.NullID(episodeID), FileID: store.NullID(fileID), DataJson: string(body),
	})
}

// ErrExists is returned when adding an item that is already in the library.
var ErrExists = errors.New("already in library")

// SeriesOptions are the admin's choices when adding a series.
type SeriesOptions struct {
	Type      string // standard, daily or anime
	Profile   string
	Path      string // absolute folder
	Monitored bool
}

// Metadata providers of series.
const (
	TMDB = "tmdb"
	TVDB = "tvdb"
)

// SeriesRef names a series at its metadata provider.
type SeriesRef struct {
	Provider string `json:"provider"` // tmdb or tvdb
	ID       int    `json:"id"`
	Group    string `json:"group,omitempty"` // TMDB episode group, "" for TMDB's own order
}

// ErrTVDBOff is returned for TheTVDB lookups while its key is not set.
var ErrTVDBOff = errors.New("TheTVDB is off: set RATATOSK_TVDB_API_KEY to use it")

// TVDBEnabled reports whether series can use TheTVDB.
func (s *Service) TVDBEnabled() bool {
	return s.TVDB != nil && (s.TVDBOn == nil || s.TVDBOn())
}

// Lookup fetches a series' metadata from its provider.
func (s *Service) Lookup(ctx context.Context, r SeriesRef) (*metadata.Series, error) {
	switch r.Provider {
	case TMDB:
		m, err := s.TMDB.Series(ctx, r.ID, r.Group)
		if err == nil {
			m.TmdbID = r.ID
		}
		return m, err
	case TVDB:
		if !s.TVDBEnabled() {
			return nil, ErrTVDBOff
		}
		if r.Group != "" {
			return nil, errors.New("episode groups are TMDB's")
		}
		m, err := s.TVDB.Series(ctx, r.ID)
		if err == nil {
			m.TvdbID = r.ID
		}
		return m, err
	}
	return nil, fmt.Errorf("unknown metadata provider %q", r.Provider)
}

// ItemRef is where a series' metadata comes from.
func ItemRef(it db.Item) SeriesRef {
	if it.Provider == TMDB {
		return SeriesRef{TMDB, int(it.TmdbID.Int64), it.EpisodeGroup}
	}
	return SeriesRef{TVDB, int(it.TvdbID.Int64), ""}
}

// existing finds the series already added from r.
func (s *Service) existing(ctx context.Context, r SeriesRef) (db.Item, error) {
	if r.Provider == TMDB {
		return s.Store.Q.GetSeriesByTmdb(ctx, store.NullInt(r.ID))
	}
	it, err := s.Store.Q.GetSeriesByTvdb(ctx, store.NullInt(r.ID))
	if err == nil && it.Provider != TVDB {
		return db.Item{}, sql.ErrNoRows
	}
	return it, err
}

// AddSeries fetches metadata for r and adds the series with its episodes.
func (s *Service) AddSeries(ctx context.Context, a Actor, r SeriesRef, o SeriesOptions) (int64, error) {
	if _, err := s.existing(ctx, r); err == nil {
		return 0, fmt.Errorf("series %s %d: %w", r.Provider, r.ID, ErrExists)
	}
	m, err := s.Lookup(ctx, r)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.tx(ctx, func(q *db.Queries) error {
		meta, _ := json.Marshal(seriesMeta(m))
		id, err = q.InsertItem(ctx, db.InsertItemParams{
			Kind: "series", SeriesType: store.NullStr(o.Type), TvdbID: store.NullInt(m.TvdbID), TmdbID: store.NullInt(m.TmdbID),
			ImdbID: store.NullStr(m.ImdbID), AnidbID: store.NullInt(m.AnidbID), Title: m.Title, SortTitle: m.SortTitle,
			Year: store.NullInt(m.Year), Status: m.Status, Monitored: o.Monitored, Profile: o.Profile, Path: o.Path,
			AddedAt: s.now(), AddedBy: a.ID, LastRefreshedAt: store.NullStr(s.now()), MetadataJson: string(meta),
			Provider: r.Provider, EpisodeGroup: r.Group,
		})
		if err != nil {
			return err
		}
		added, removed, err := syncEpisodes(ctx, q, id, m)
		if err != nil {
			return err
		}
		if !o.Monitored { // as Sonarr's "None": nothing in it is wanted either
			if err := q.SetSeriesSeasonsMonitored(ctx, db.SetSeriesSeasonsMonitoredParams{ItemID: id}); err != nil {
				return err
			}
			if err := q.SetSeriesEpisodesMonitored(ctx, db.SetSeriesEpisodesMonitoredParams{ItemID: id}); err != nil {
				return err
			}
		}
		return s.history(ctx, q, a, "series.added", id, 0, 0, map[string]any{
			r.Provider + "Id": r.ID, "title": m.Title, "episodes": added, "removed": removed, "monitored": o.Monitored})
	})
	s.sceneNumbering(ctx, err, id, r.Provider, m.TvdbID)
	return id, err
}

// RefreshSeries updates metadata and syncs seasons and episodes.
func (s *Service) RefreshSeries(ctx context.Context, a Actor, id int64) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	ref := ItemRef(it)
	m, err := s.Lookup(ctx, ref)
	if err != nil {
		return err
	}
	err = s.tx(ctx, func(q *db.Queries) error {
		if err := s.updateMeta(ctx, q, id, m); err != nil {
			return err
		}
		added, removed, err := syncEpisodes(ctx, q, id, m)
		if err != nil {
			return err
		}
		if a == System && added == 0 && removed == 0 && it.Title == m.Title {
			return nil // the 12-hourly refresh changed nothing worth a row
		}
		return s.history(ctx, q, a, "series.refreshed", id, 0, 0, map[string]any{"added": added, "removed": removed})
	})
	s.sceneNumbering(ctx, err, id, ref.Provider, m.TvdbID)
	return err
}

func (s *Service) updateMeta(ctx context.Context, q *db.Queries, id int64, m *metadata.Series) error {
	meta, _ := json.Marshal(seriesMeta(m))
	return q.UpdateItemMetadata(ctx, db.UpdateItemMetadataParams{
		ID: id, Title: m.Title, SortTitle: m.SortTitle, Year: store.NullInt(m.Year), Status: m.Status,
		TvdbID: store.NullInt(m.TvdbID), TmdbID: store.NullInt(m.TmdbID), ImdbID: store.NullStr(m.ImdbID), AnidbID: store.NullInt(m.AnidbID),
		MetadataJson: string(meta), LastRefreshedAt: store.NullStr(s.now()),
	})
}

// seriesMeta is what items.metadata_json keeps for a series.
func seriesMeta(m *metadata.Series) map[string]any {
	return map[string]any{"originalTitle": m.OriginalTitle, "originalLanguage": m.OriginalLanguage,
		"network": m.Network, "runtime": m.Runtime, "alternativeTitles": m.AlternativeTitles,
		"overview": m.Overview, "poster": m.Poster}
}

// syncEpisodes makes the episode list match metadata (Sonarr
// RefreshEpisodeService): new seasons are monitored except specials, new
// episodes take their season's monitoring, and episodes that are gone are
// deleted (their files stay, unlinked).
func syncEpisodes(ctx context.Context, q *db.Queries, itemID int64, m *metadata.Series) (added, removed int, err error) {
	seasons := map[int]bool{}
	for _, n := range m.Seasons {
		seasons[n] = true
	}
	for _, e := range m.Episodes {
		seasons[e.Season] = true
	}
	for n := range seasons {
		if err := q.UpsertSeason(ctx, db.UpsertSeasonParams{ItemID: itemID, Number: int64(n), Monitored: n > 0}); err != nil {
			return 0, 0, err
		}
	}
	monitored := map[int64]bool{}
	rows, err := q.ListSeasons(ctx, itemID)
	if err != nil {
		return 0, 0, err
	}
	for _, r := range rows {
		monitored[r.Number] = r.Monitored
	}
	existing, err := q.ListEpisodes(ctx, itemID)
	if err != nil {
		return 0, 0, err
	}
	type key struct{ s, n int64 }
	have := map[key]db.Episode{}
	for _, e := range existing {
		have[key{e.Season, e.Number}] = e
	}
	keep := map[key]bool{}
	for _, e := range m.Episodes {
		k := key{int64(e.Season), int64(e.Number)}
		if keep[k] {
			continue // duplicate numbering in metadata: first wins
		}
		keep[k] = true
		if _, ok := have[k]; !ok {
			added++
		}
		if err := q.UpsertEpisode(ctx, db.UpsertEpisodeParams{
			ItemID: itemID, Season: k.s, Number: k.n, Absolute: store.NullInt(e.Absolute),
			AirDate: store.NullStr(e.AirDate), AirDateUtc: store.NullStr(e.AirDateUTC), Runtime: int64(e.Runtime),
			Title: e.Title, Monitored: monitored[k.s],
		}); err != nil {
			return 0, 0, err
		}
	}
	for k, e := range have {
		if !keep[k] {
			if err := q.DeleteEpisode(ctx, e.ID); err != nil {
				return 0, 0, err
			}
			removed++
		}
	}
	return added, removed, nil
}

// MovieOptions are the admin's choices when adding a movie.
type MovieOptions struct {
	Profile   string
	Path      string
	Monitored bool
}

// AddMovie fetches metadata for tmdbID and adds the movie.
func (s *Service) AddMovie(ctx context.Context, a Actor, tmdbID int, o MovieOptions) (int64, error) {
	if _, err := s.Store.Q.GetMovieByTmdb(ctx, store.NullInt(tmdbID)); err == nil {
		return 0, fmt.Errorf("movie tmdb %d: %w", tmdbID, ErrExists)
	}
	m, err := s.Movies.Movie(ctx, tmdbID)
	if err != nil {
		return 0, err
	}
	return s.AddMovieFrom(ctx, a, m, o)
}

// AddMovieFrom adds a movie from given metadata, for movies the metadata
// service no longer knows (removed from TMDB).
func (s *Service) AddMovieFrom(ctx context.Context, a Actor, m *metadata.Movie, o MovieOptions) (int64, error) {
	var id int64
	var err error
	err = s.tx(ctx, func(q *db.Queries) error {
		meta, _ := json.Marshal(movieMeta(m))
		id, err = q.InsertItem(ctx, db.InsertItemParams{
			Kind: "movie", TmdbID: store.NullInt(m.TmdbID), ImdbID: store.NullStr(m.ImdbID), Title: m.Title,
			SortTitle: m.SortTitle, Year: store.NullInt(m.Year), Status: m.Status, Monitored: o.Monitored,
			Profile: o.Profile, Path: o.Path, AddedAt: s.now(), AddedBy: a.ID,
			LastRefreshedAt: store.NullStr(s.now()), MetadataJson: string(meta),
		})
		if err != nil {
			return err
		}
		if err := upsertMovieMeta(ctx, q, id, m); err != nil {
			return err
		}
		return s.history(ctx, q, a, "movie.added", id, 0, 0, map[string]any{"tmdbId": m.TmdbID, "title": m.Title, "monitored": o.Monitored})
	})
	return id, err
}

// RefreshMovie updates a movie's metadata and release dates.
func (s *Service) RefreshMovie(ctx context.Context, a Actor, id int64) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	m, err := s.Movies.Movie(ctx, int(it.TmdbID.Int64))
	if err != nil {
		return err
	}
	return s.tx(ctx, func(q *db.Queries) error {
		meta, _ := json.Marshal(movieMeta(m))
		if err := q.UpdateItemMetadata(ctx, db.UpdateItemMetadataParams{
			ID: id, Title: m.Title, SortTitle: m.SortTitle, Year: store.NullInt(m.Year), Status: m.Status,
			TmdbID: store.NullInt(m.TmdbID), ImdbID: store.NullStr(m.ImdbID), MetadataJson: string(meta),
			LastRefreshedAt: store.NullStr(s.now()),
		}); err != nil {
			return err
		}
		if err := upsertMovieMeta(ctx, q, id, m); err != nil {
			return err
		}
		if a == System && it.Title == m.Title && it.Year.Int64 == int64(m.Year) {
			return nil // the 12-hourly refresh changed nothing worth a row
		}
		return s.history(ctx, q, a, "movie.refreshed", id, 0, 0, nil)
	})
}

func movieMeta(m *metadata.Movie) map[string]any {
	return map[string]any{"originalTitle": m.OriginalTitle, "originalLanguage": m.OriginalLanguage,
		"runtime": m.Runtime, "alternativeTitles": m.AlternativeTitles, "overview": m.Overview, "poster": m.Poster}
}

func upsertMovieMeta(ctx context.Context, q *db.Queries, id int64, m *metadata.Movie) error {
	return q.UpsertMovieMeta(ctx, db.UpsertMovieMetaParams{
		ItemID: id, DigitalRelease: store.NullStr(m.DigitalRelease),
		PhysicalRelease: store.NullStr(m.PhysicalRelease), CinemaRelease: store.NullStr(m.CinemaRelease),
	})
}

// Settings changes monitoring, profile, folder and series type of an item.
func (s *Service) Settings(ctx context.Context, a Actor, id int64, monitored bool, profile, path, seriesType string) error {
	return s.tx(ctx, func(q *db.Queries) error {
		it, err := q.GetItem(ctx, id)
		if err != nil {
			return err
		}
		if it.Monitored == monitored && it.Profile == profile && it.Path == path && it.SeriesType.String == seriesType {
			return nil
		}
		if err := q.UpdateItemSettings(ctx, db.UpdateItemSettingsParams{
			ID: id, Monitored: monitored, Profile: profile, Path: path, SeriesType: store.NullStr(seriesType),
		}); err != nil {
			return err
		}
		// The series switch is a master switch, as in Sonarr: its seasons and
		// episodes keep their own state (a season switch does set its episodes).
		return s.history(ctx, q, a, "item.settings", id, 0, 0, map[string]any{
			"monitored": monitored, "profile": profile, "path": path, "seriesType": seriesType})
	})
}
