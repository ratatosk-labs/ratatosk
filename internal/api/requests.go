package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"

	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/library"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// The request plugin's API, reached with an API key only.

// APIKeys are the declared API keys (auth.Auth).
type APIKeys interface {
	APIKeys(ctx context.Context) ([]auth.KeyInfo, error)
	CreateAPIKey(ctx context.Context, name string) (string, error)
	RemoveAPIKey(ctx context.Context, name string) error
}

type requestLibrary struct {
	Library        string   `json:"library"` // series, anime or movie
	DefaultProfile string   `json:"defaultProfile"`
	Profiles       []string `json:"profiles"`
}

// requestOptions lists the libraries that are on, with their profiles.
func (s *Server) requestOptions(_ *http.Request, _ auth.User) (any, error) {
	cfg := s.Config()
	libs := []requestLibrary{}
	for _, l := range cfg.Libraries() {
		v := requestLibrary{Library: l, Profiles: []string{}}
		v.DefaultProfile = cfg.DefaultProfile(libraryKind(l))
		for name, p := range cfg.Profiles {
			if p.Kind == l {
				v.Profiles = append(v.Profiles, name)
			}
		}
		slices.Sort(v.Profiles)
		libs = append(libs, v)
	}
	return map[string]any{"version": s.Version, "downloads": cfg.Downloads(), "libraries": libs}, nil
}

type requestSeason struct {
	Number       int    `json:"number"`
	FirstAirDate string `json:"firstAirDate,omitempty"` // YYYY-MM-DD, in TMDB's numbering, as the request app sends it
	EpisodeCount int    `json:"episodeCount,omitempty"`
}

type requestBody struct {
	Kind    string          `json:"kind"` // movie or series
	TmdbID  int             `json:"tmdbId,omitempty"`
	TvdbID  int             `json:"tvdbId,omitempty"`
	Library string          `json:"library,omitempty"` // auto (or empty), series, anime or movie
	Profile string          `json:"profile,omitempty"` // empty: the library's default
	Anime   bool            `json:"anime,omitempty"`   // the request app says it is anime (for auto)
	Seasons []requestSeason `json:"seasons,omitempty"` // empty: the whole series
	Search  bool            `json:"search"`
}

type requestResult struct {
	ItemID     int64   `json:"itemId"`
	Library    string  `json:"library"`
	Added      bool    `json:"added"`
	EpisodeIDs []int64 `json:"episodeIds,omitempty"`
	Searching  bool    `json:"searching"`
}

// requestLib is the library a request goes to: its own, else auto (movies to
// movie, series to anime when the request app says anime, else series).
func requestLib(req requestBody) (string, error) {
	lib := req.Library
	if lib == "" || lib == "auto" {
		switch {
		case req.Kind == "movie":
			lib = "movie"
		case req.Anime:
			lib = "anime"
		default:
			lib = "series"
		}
	}
	switch {
	case req.Kind == "movie" && lib != "movie":
		return "", bad("a movie goes to the movie library, not " + lib)
	case req.Kind == "series" && lib != "series" && lib != "anime":
		return "", bad("a series goes to the series or anime library, not " + lib)
	case req.Kind != "movie" && req.Kind != "series":
		return "", bad("kind must be movie or series")
	}
	return lib, nil
}

// request adds the title (or finds it in any library), monitors what was
// asked for and searches for it. Asking again changes nothing more.
func (s *Server) request(r *http.Request, u auth.User) (any, error) {
	var req requestBody
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	ctx := r.Context()
	cfg := s.Config()
	lib, err := requestLib(req)
	if err != nil {
		return nil, err
	}
	if cfg.Paths.Roots.For(lib) == "" {
		return nil, bad(cfg.LibraryOff(libraryKind(lib)))
	}
	if req.Profile != "" {
		if err := s.checkProfile(lib, req.Profile); err != nil {
			return nil, err
		}
	}
	if req.Kind == "movie" && len(req.Seasons) > 0 {
		return nil, bad("a movie has no seasons")
	}
	s.requestMu.Lock() // request apps retry: two calls must not add the title twice
	defer s.requestMu.Unlock()

	res := requestResult{Library: lib}
	it, found, err := s.requested(ctx, req)
	if err != nil {
		return nil, err
	}
	if !found {
		seriesType := ""
		if lib == "anime" {
			seriesType = "anime"
		}
		id, err := s.add(ctx, u, addRequest{Kind: req.Kind, TmdbID: req.TmdbID, TvdbID: req.TvdbID, SeriesType: seriesType,
			Profile: req.Profile, Monitored: len(req.Seasons) == 0})
		if err != nil {
			return nil, err
		}
		if it, err = s.Store.Q.GetItem(ctx, id); err != nil {
			return nil, err
		}
		res.Added = true
	}
	res.ItemID = it.ID
	res.Library = config.ProfileKind(it.Kind, it.SeriesType.String) // a title already there stays where it is
	if !it.Monitored {
		if err := s.Lib.Settings(ctx, actor(u), it.ID, true, it.Profile, it.Path, it.SeriesType.String); err != nil {
			return nil, err
		}
	}
	if it.Kind == "series" {
		if res.EpisodeIDs, err = s.monitorRequest(ctx, u, it, req.Seasons); err != nil {
			return nil, err
		}
	}
	if req.Search && cfg.Downloads() {
		t := scheduler.Target{ItemID: it.ID, Missing: it.Kind == "series"}
		if it.Kind == "series" || s.movieOut(ctx, it.ID, time.Now()) == "" {
			s.background(u, t)
			res.Searching = true
		}
	}
	return res, nil
}

// requested finds the title in the library, in any library.
func (s *Server) requested(ctx context.Context, req requestBody) (db.Item, bool, error) {
	if req.Kind == "movie" {
		if req.TmdbID <= 0 {
			return db.Item{}, false, bad("tmdbId is required")
		}
		it, err := s.Store.Q.GetMovieByTmdb(ctx, store.NullInt(req.TmdbID))
		return it, err == nil, nil
	}
	if req.TmdbID <= 0 && req.TvdbID <= 0 {
		return db.Item{}, false, bad("tmdbId or tvdbId is required")
	}
	it, ok := s.seriesInLibrary(ctx, metadata.Series{TmdbID: req.TmdbID, TvdbID: req.TvdbID})
	return it, ok, nil
}

// monitorRequest monitors the requested scope of a series on top of what is
// monitored already; it returns the episodes asked for.
func (s *Server) monitorRequest(ctx context.Context, u auth.User, it db.Item, want []requestSeason) ([]int64, error) {
	eps, err := s.Store.Q.ListEpisodes(ctx, it.ID)
	if err != nil {
		return nil, err
	}
	seasons, err := s.Store.Q.ListSeasons(ctx, it.ID)
	if err != nil {
		return nil, err
	}
	ids, whole, err := mapSeasons(eps, ownOrder(it), want)
	if err != nil {
		return nil, err
	}
	on := map[int64]bool{}
	for _, sn := range seasons {
		on[sn.Number] = sn.Monitored
	}
	byID := map[int64]db.Episode{}
	for _, e := range eps {
		byID[e.ID] = e
	}
	inWhole := map[int64]bool{}
	for _, n := range whole {
		all := true
		for _, e := range eps {
			if e.Season == int64(n) {
				inWhole[e.ID] = true
				all = all && e.Monitored
			}
		}
		if !on[int64(n)] || !all {
			if err := s.Lib.SetSeasonMonitored(ctx, actor(u), it.ID, n, true); err != nil {
				return nil, err
			}
		}
	}
	for _, id := range ids {
		if e := byID[id]; !inWhole[id] && !e.Monitored {
			if err := s.Lib.SetEpisodeMonitored(ctx, actor(u), it.ID, id, true); err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}

// ownOrder: the series numbers its seasons as TMDB does, which is how the request app
// numbers them.
func ownOrder(it db.Item) bool { return it.Provider == library.TMDB && it.EpisodeGroup == "" }

// mapSeasons finds the episodes of the requested seasons, given in TMDB's
// numbering, and the seasons they cover whole. None requested: every regular
// season. On TMDB's own order the numbers are the series' own; otherwise each
// season is found by its premiere (the episode airing on its first air date,
// else the day after, else the day before when that episode opens a season)
// and its episode count in air-date order, across seasons if need be. Never a
// guess: a season that cannot be placed is an error.
func mapSeasons(eps []db.Episode, own bool, want []requestSeason) (ids []int64, whole []int, err error) {
	bySeason := map[int64][]db.Episode{}
	var regular []db.Episode
	for _, e := range eps {
		bySeason[e.Season] = append(bySeason[e.Season], e)
		if e.Season > 0 && e.AirDate.Valid && e.AirDate.String != "" {
			regular = append(regular, e)
		}
	}
	slices.SortFunc(regular, func(a, b db.Episode) int {
		return cmp.Or(strings.Compare(a.AirDate.String, b.AirDate.String), cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
	})
	picked := map[int64]bool{}
	if len(want) == 0 {
		for n, list := range bySeason {
			if n > 0 {
				for _, e := range list {
					picked[e.ID] = true
				}
			}
		}
	}
	for _, r := range want {
		if r.Number == 0 || own {
			list := bySeason[int64(r.Number)]
			if len(list) == 0 {
				return nil, nil, bad(fmt.Sprintf("season %d is not in the series' episode list", r.Number))
			}
			for _, e := range list {
				picked[e.ID] = true
			}
			continue
		}
		day, perr := time.Parse("2006-01-02", r.FirstAirDate)
		if perr != nil || r.EpisodeCount <= 0 {
			return nil, nil, bad(fmt.Sprintf("season %d could not be matched: the series numbers its seasons differently and the request has no first air date and episode count", r.Number))
		}
		start := premiere(regular, day)
		if start < 0 {
			return nil, nil, bad(fmt.Sprintf("season %d could not be matched: no episode aired on %s", r.Number, r.FirstAirDate))
		}
		for _, e := range regular[start:min(start+r.EpisodeCount, len(regular))] {
			picked[e.ID] = true
		}
	}
	for n, list := range bySeason {
		all := len(list) > 0
		for _, e := range list {
			all = all && picked[e.ID]
		}
		if all {
			whole = append(whole, int(n))
		}
	}
	for _, e := range eps {
		if picked[e.ID] {
			ids = append(ids, e.ID)
		}
	}
	slices.Sort(ids)
	slices.Sort(whole)
	return ids, whole, nil
}

// premiere is the index in regular (by air date) of the episode a season
// starting on day opens with, or -1.
func premiere(regular []db.Episode, day time.Time) int {
	at := func(d time.Time) int {
		s := d.Format("2006-01-02")
		return slices.IndexFunc(regular, func(e db.Episode) bool { return e.AirDate.String == s })
	}
	if i := at(day); i >= 0 {
		return i
	}
	if i := at(day.AddDate(0, 0, 1)); i >= 0 {
		return i
	}
	if i := at(day.AddDate(0, 0, -1)); i >= 0 && regular[i].Number == 1 {
		return i
	}
	return -1
}

// movieOut is when a movie becomes available, "" when it is.
func (s *Server) movieOut(ctx context.Context, id int64, now time.Time) string {
	m, err := s.Store.Q.GetMovieMeta(ctx, id)
	if err != nil {
		return ""
	}
	day := func(v string) time.Time { t, _ := time.Parse("2006-01-02", v); return t }
	mv := decide.Movie{Digital: day(m.DigitalRelease.String), Physical: day(m.PhysicalRelease.String), Cinema: day(m.CinemaRelease.String)}
	if mv.Available(now) {
		return ""
	}
	var at time.Time
	for _, d := range []time.Time{mv.Digital, mv.Physical} {
		if !d.IsZero() && (at.IsZero() || d.Before(at)) {
			at = d
		}
	}
	if at.IsZero() && !mv.Cinema.IsZero() {
		at = mv.Cinema.AddDate(0, 0, 90)
	}
	if at.IsZero() {
		return "unknown"
	}
	return at.Format("2006-01-02")
}

type requestProgress struct {
	Phase     string `json:"phase"` // import_blocked, downloading, importing or queued
	Size      int64  `json:"size"`  // 0 while a download's size is unknown
	Remaining int64  `json:"remaining"`
	ETA       int64  `json:"eta,omitempty"` // seconds, the latest of the downloads
	Downloads int    `json:"downloads"`
}

type requestState struct {
	Status   string           `json:"status"` // queued, downloading, completed or failed
	Message  string           `json:"message,omitempty"`
	NotOut   string           `json:"notOutUntil,omitempty"` // YYYY-MM-DD, or "unknown": nothing has come out yet
	Progress *requestProgress `json:"progress,omitempty"`
}

// requestStatus reports how far a request is: the request app keeps the item id and
// sends the request's seasons again.
func (s *Server) requestStatus(r *http.Request, _ auth.User) (any, error) {
	var req struct {
		ItemID  int64           `json:"itemId"`
		Seasons []requestSeason `json:"seasons,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	ctx := r.Context()
	it, err := s.Store.Q.GetItem(ctx, req.ItemID)
	if err != nil {
		return requestState{Status: "failed", Message: "removed from ratatosk"}, nil
	}
	now := time.Now().UTC()
	var targets map[int64]bool // episodes; nil for a movie
	st := requestState{Status: "queued"}
	if it.Kind == "movie" {
		files, err := s.Store.Q.ListFiles(ctx, it.ID)
		if err != nil {
			return nil, err
		}
		if len(files) > 0 {
			return requestState{Status: "completed"}, nil
		}
		st.NotOut = s.movieOut(ctx, it.ID, now)
	} else {
		eps, err := s.Store.Q.ListEpisodes(ctx, it.ID)
		if err != nil {
			return nil, err
		}
		ids, _, err := mapSeasons(eps, ownOrder(it), req.Seasons)
		if err != nil {
			return requestState{Status: "failed", Message: err.Error()}, nil
		}
		targets = map[int64]bool{}
		for _, id := range ids {
			targets[id] = true
		}
		aired, missing, next := 0, 0, ""
		stamp := now.Format(time.RFC3339)
		for _, e := range eps {
			if !targets[e.ID] {
				continue
			}
			if !e.AirDateUtc.Valid || e.AirDateUtc.String >= stamp {
				if e.AirDate.Valid && (next == "" || e.AirDate.String < next) {
					next = e.AirDate.String
				}
				continue
			}
			aired++
			if !e.FileID.Valid {
				missing++
			}
		}
		switch {
		case aired > 0 && missing == 0:
			return requestState{Status: "completed"}, nil
		case aired == 0:
			st.NotOut = cmp.Or(next, "unknown")
		}
	}
	queue, err := s.queueEntries(ctx)
	if err != nil {
		return nil, err
	}
	rank := map[string]int{"queued": 0, "importing": 1, "downloading": 2, "import_blocked": 3}
	var p requestProgress
	unknown := false
	for _, q := range queue {
		if q.ItemID != it.ID || (targets != nil && !slices.ContainsFunc(q.EpisodeIDs, func(id int64) bool { return targets[id] })) {
			continue
		}
		phase := map[string]string{"queued": "queued", "downloading": "downloading", "completed": "importing", "importing": "importing"}[q.State]
		if strings.HasPrefix(q.Error, "needs manual import") {
			phase = "import_blocked"
		}
		if p.Downloads == 0 || rank[phase] > rank[p.Phase] {
			p.Phase = phase
		}
		p.Downloads++
		p.Size += q.Size
		p.Remaining += q.Remaining
		p.ETA = max(p.ETA, q.ETA)
		unknown = unknown || q.Size <= 0
	}
	if p.Downloads > 0 {
		if unknown {
			p.Size, p.Remaining = 0, 0
		}
		st.Status, st.Progress = "downloading", &p
		if p.Phase == "import_blocked" {
			st.Message = "a download needs an admin to import it"
		}
	}
	return st, nil
}

// listAPIKeys lists the declared keys, never their values.
func (s *Server) listAPIKeys(r *http.Request, _ auth.User) (any, error) {
	return s.APIKeys.APIKeys(r.Context())
}

// createAPIKey makes (or remakes) a declared key; the answer is the only time
// it can be read.
func (s *Server) createAPIKey(r *http.Request, u auth.User) (any, error) {
	name := r.PathValue("name")
	key, err := s.APIKeys.CreateAPIKey(r.Context(), name)
	if err != nil {
		return nil, apiKeyErr(err)
	}
	if err := s.keyHistory(r.Context(), u, "apikey.created", name); err != nil {
		return nil, err
	}
	return map[string]string{"key": key}, nil
}

func (s *Server) removeAPIKey(r *http.Request, u auth.User) (any, error) {
	name := r.PathValue("name")
	if err := s.APIKeys.RemoveAPIKey(r.Context(), name); err != nil {
		return nil, apiKeyErr(err)
	}
	return nil, s.keyHistory(r.Context(), u, "apikey.removed", name)
}

func apiKeyErr(err error) error {
	switch err {
	case auth.ErrKeyEnv:
		return &Error{http.StatusConflict, err.Error()}
	case auth.ErrKeyUnknown:
		return &Error{http.StatusNotFound, err.Error()}
	}
	return err
}

func (s *Server) keyHistory(ctx context.Context, u auth.User, action, name string) error {
	body, _ := json.Marshal(map[string]string{"name": name})
	return s.Store.Q.InsertHistory(ctx, db.InsertHistoryParams{At: time.Now().UTC().Format(time.RFC3339),
		Actor: u.Sub, ActorName: u.Name, Action: action, DataJson: string(body)})
}

// libraryKind is a library as an item kind and series type (config.ProfileKind's inverse).
func libraryKind(lib string) (kind, seriesType string) {
	switch lib {
	case "movie":
		return "movie", ""
	case "anime":
		return "series", "anime"
	}
	return "series", "standard"
}
