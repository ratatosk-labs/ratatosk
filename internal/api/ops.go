package api

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/ratatosk-labs/yggdrasil/metadata"

	"ratatosk/internal/auth"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/download"
	"ratatosk/internal/importer"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
	"ratatosk/internal/quality"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

func idTerm(term, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.ToLower(term), prefix+":")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(rest))
	return n, err == nil
}

// lookupSeries searches provider (tmdb or tvdb), or looks up "tmdb:N" or "tvdb:N"
// there; a TVDB id is found on TMDB while TheTVDB is off.
func (s *Server) lookupSeries(ctx context.Context, term, provider string) ([]metadata.Series, error) {
	if provider == library.TVDB && !s.Lib.TVDBEnabled() {
		return nil, bad(library.ErrTVDBOff.Error())
	}
	ref := library.SeriesRef{Provider: provider}
	if id, ok := idTerm(term, "tvdb"); ok {
		ref.ID = id
		if provider == library.TMDB {
			var err error
			if ref.ID, err = s.Lib.TMDB.FindByTvdb(ctx, id); err != nil {
				return nil, err
			}
		}
	} else if id, ok := idTerm(term, "tmdb"); ok && provider == library.TMDB {
		ref.ID = id
	}
	if ref.ID > 0 {
		m, err := s.Lib.Lookup(ctx, ref)
		if err != nil {
			return nil, err
		}
		return []metadata.Series{*m}, nil
	}
	switch provider {
	case library.TMDB:
		return s.Lib.TMDB.SearchSeries(ctx, term)
	case library.TVDB:
		return s.Lib.TVDB.SearchSeries(ctx, term)
	}
	return nil, bad("provider must be tmdb or tvdb")
}

// seriesInLibrary finds the library's series for a lookup result.
func (s *Server) seriesInLibrary(ctx context.Context, m metadata.Series) (db.Item, bool) {
	if m.TmdbID > 0 {
		if it, err := s.Store.Q.GetSeriesWithTmdb(ctx, store.NullInt(m.TmdbID)); err == nil {
			return it, true
		}
	}
	if m.TvdbID > 0 {
		if it, err := s.Store.Q.GetSeriesByTvdb(ctx, store.NullInt(m.TvdbID)); err == nil {
			return it, true
		}
	}
	return db.Item{}, false
}

func (s *Server) lookupMovies(ctx context.Context, term string) ([]metadata.Movie, error) {
	if id, ok := idTerm(term, "tmdb"); ok {
		m, err := s.Lib.Movies.Movie(ctx, id)
		if err != nil {
			return nil, err
		}
		return []metadata.Movie{*m}, nil
	}
	return s.Lib.Movies.SearchMovies(ctx, term)
}

type queueEntry struct {
	ID         int64   `json:"id"`
	Client     string  `json:"client"`
	ClientURL  string  `json:"clientUrl,omitempty"`
	Title      string  `json:"title"`
	Indexer    string  `json:"indexer,omitempty"`
	State      string  `json:"state"`
	Error      string  `json:"error,omitempty"`
	ItemID     int64   `json:"itemId,omitempty"`
	EpisodeIDs []int64 `json:"episodeIds,omitempty"`
	Quality    string  `json:"quality,omitempty"`
	Size       int64   `json:"size"`
	Remaining  int64   `json:"remaining"`
	ETA        int64   `json:"eta,omitempty"`   // seconds left to download, when the client says
	Speed      int64   `json:"speed,omitempty"` // the client's download rate, bytes/s
	GrabbedAt  string  `json:"grabbedAt"`
	GrabbedBy  string  `json:"grabbedBy"`
}

func active(state string) bool {
	return state == "queued" || state == "downloading" || state == "completed" || state == "importing"
}

// queue lists active downloads with live progress; finished ones are in history.
func (s *Server) queue(r *http.Request, _ auth.User) (any, error) {
	return s.queueEntries(r.Context())
}

func (s *Server) queueEntries(ctx context.Context) ([]queueEntry, error) {
	rows, err := s.Store.Q.ListActiveDownloads(ctx)
	if err != nil {
		return nil, err
	}
	slices.Reverse(rows) // newest first
	cfg := s.Config()
	live := map[string]map[string]download.Item{}
	public := map[string]string{}
	answers := s.clientItems(ctx, cfg)
	for i, c := range cfg.Clients {
		public[c.Name] = c.PublicURL
		live[c.Name] = map[string]download.Item{}
		for _, it := range answers[i].items {
			live[c.Name][it.ID] = it
		}
	}
	out := []queueEntry{}
	for _, d := range rows {
		var rel indexer.Release
		var info struct {
			Quality struct{ Name string } `json:"quality"`
		}
		var t decide.Target
		json.Unmarshal([]byte(d.ReleaseJson), &rel)
		json.Unmarshal([]byte(d.DecisionJson), &info)
		json.Unmarshal([]byte(d.TargetJson), &t)
		e := queueEntry{ID: d.ID, Client: d.Client, ClientURL: public[d.Client], Title: rel.Title, Indexer: rel.Indexer, State: d.State, Error: d.Error,
			ItemID: d.ItemID.Int64, EpisodeIDs: t.EpisodeIDs, Quality: info.Quality.Name, Size: rel.Size,
			GrabbedAt: d.GrabbedAt, GrabbedBy: d.GrabbedBy}
		if it, ok := live[d.Client][d.ClientID]; ok && active(d.State) {
			e.Size, e.Remaining = max(it.Size, e.Size), it.Remaining
			if d.State != "completed" {
				e.ETA, e.Speed = int64(it.ETA.Seconds()), it.Speed
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// clientAnswer is a download client's queue, or why it could not be read.
type clientAnswer struct {
	items []download.Item
	err   error
}

// clientItems asks every download client for its queue at once, each for at
// most clientTimeout: a client that is down does not hold up the page.
func (s *Server) clientItems(ctx context.Context, cfg *config.Config) []clientAnswer {
	out := make([]clientAnswer, len(cfg.Clients))
	var wg sync.WaitGroup
	for i, c := range cfg.Clients {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, clientTimeout)
			defer cancel()
			out[i].items, out[i].err = download.New(c, cfg.Secrets.Clients[c.Name], s.HTTP).Items(ctx)
		})
	}
	wg.Wait()
	return out
}

const clientTimeout = 5 * time.Second

func (s *Server) download(ctx context.Context, id int64) (db.Download, config.Client, error) {
	d, err := s.Store.Q.GetDownload(ctx, id)
	if err != nil {
		return d, config.Client{}, err
	}
	for _, c := range s.Config().Clients {
		if c.Name == d.Client {
			return d, c, nil
		}
	}
	return d, config.Client{}, &Error{http.StatusConflict, fmt.Sprintf("client %q is no longer configured", d.Client)}
}

// removeDownload removes a download from its client; optionally blocklists
// the release and searches again (Sonarr's queue remove dialog).
func (s *Server) removeDownload(r *http.Request, u auth.User) (any, error) {
	ctx := r.Context()
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	d, c, err := s.download(ctx, id)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	cfg := s.Config()
	if err := download.New(c, cfg.Secrets.Clients[c.Name], s.HTTP).Remove(ctx, d.ClientID, true); err != nil {
		return nil, fmt.Errorf("remove from %s: %w", c.Name, err)
	}
	var rel indexer.Release
	json.Unmarshal([]byte(d.ReleaseJson), &rel)
	if err := s.Lib.DownloadRemoved(ctx, actor(u), d, library.Blocked{Title: rel.Title, Indexer: rel.Indexer, GUID: rel.GUID},
		q.Get("blocklist") == "true"); err != nil {
		return nil, err
	}
	if q.Get("search") == "true" && d.ItemID.Valid {
		var t decide.Target
		json.Unmarshal([]byte(d.TargetJson), &t)
		itemID := d.ItemID.Int64
		s.start(u, "Search again for "+rel.Title, nil, func(ctx context.Context) (string, error) {
			return "done", s.Search.Redownload(ctx, itemID, t.EpisodeIDs)
		})
	}
	return nil, nil
}

// retryImport lets the queue poll import a completed download again.
func (s *Server) retryImport(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return nil, s.Lib.RetryImport(r.Context(), actor(u), id)
}

// manualCandidates lists files for manual import from ?path= or from a
// download's output folder (?downloadId=).
func (s *Server) manualCandidates(r *http.Request, _ auth.User) (any, error) {
	ctx := r.Context()
	path := r.URL.Query().Get("path")
	var dl *db.Download // the download the files came from: its grab helps map them
	grabbed := map[string]any{}
	if v := r.URL.Query().Get("downloadId"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, bad("invalid downloadId")
		}
		d, c, err := s.download(ctx, id)
		if err != nil {
			return nil, err
		}
		dl = &d
		var target decide.Target
		json.Unmarshal([]byte(d.TargetJson), &target)
		grabbed = map[string]any{"itemId": d.ItemID.Int64, "episodeIds": target.EpisodeIDs}
		cfg := s.Config()
		items, err := download.New(c, cfg.Secrets.Clients[c.Name], s.HTTP).Items(ctx)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if it.ID == d.ClientID {
				path = importer.LocalPath(cfg, it.OutputPath)
			}
		}
		if path == "" {
			return nil, &Error{http.StatusConflict, "the download has no output folder in " + c.Name}
		}
	}
	if path == "" {
		return nil, bad("path or downloadId is required")
	}
	files, err := s.Importer.ManualCandidates(ctx, path, dl)
	if err != nil {
		return nil, bad(err.Error())
	}
	if files == nil {
		files = []importer.ManualFile{}
	}
	return map[string]any{"path": path, "files": files, "grabbed": grabbed}, nil
}

func (s *Server) manualImport(r *http.Request, u auth.User) (any, error) {
	var req []importer.ManualRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	// Files are imported in order until one fails; paths are the sources that made it.
	out, err := s.Importer.ManualImport(r.Context(), actor(u), req)
	if err != nil && len(out) == 0 {
		return nil, bad(err.Error())
	}
	res := struct {
		Imported []string `json:"imported"`
		Paths    []string `json:"paths"`
		Error    string   `json:"error,omitempty"`
	}{Imported: out, Paths: []string{}}
	for _, q := range req[:len(out)] {
		res.Paths = append(res.Paths, q.Path)
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res, nil
}

type history struct {
	ID        int64           `json:"id"`
	At        string          `json:"at"`
	Actor     string          `json:"actor"`
	ActorName string          `json:"actorName,omitempty"`
	Action    string          `json:"action"`
	ItemID    int64           `json:"itemId,omitempty"`
	EpisodeID int64           `json:"episodeId,omitempty"`
	FileID    int64           `json:"fileId,omitempty"`
	Data      json.RawMessage `json:"data"`
}

// history pages newest first: ?item=&actor=&action=&before=<id>&limit=.
func (s *Server) history(r *http.Request, _ auth.User) (any, error) {
	q := r.URL.Query()
	p := db.ListHistoryParams{Lim: 100}
	if v := q.Get("item"); v != "" {
		n, _ := strconv.ParseInt(v, 10, 64)
		p.ItemID = n
	}
	if v := q.Get("actor"); v != "" {
		p.Actor = v
	}
	if v := q.Get("action"); v != "" {
		p.Action = v
	}
	if v := q.Get("before"); v != "" {
		n, _ := strconv.ParseInt(v, 10, 64)
		p.Before = n
	}
	if n, err := strconv.ParseInt(q.Get("limit"), 10, 64); err == nil && n > 0 && n <= 1000 {
		p.Lim = n
	}
	rows, err := s.Store.Q.ListHistory(r.Context(), p)
	if err != nil {
		return nil, err
	}
	out := make([]history, 0, len(rows))
	for _, h := range rows {
		out = append(out, history{ID: h.ID, At: h.At, Actor: h.Actor, ActorName: h.ActorName, Action: h.Action,
			ItemID: h.ItemID.Int64, EpisodeID: h.EpisodeID.Int64, FileID: h.FileID.Int64, Data: json.RawMessage(h.DataJson)})
	}
	return out, nil
}

func (s *Server) blocklist(r *http.Request, _ auth.User) (any, error) {
	rows, err := s.Store.Q.ListBlocklist(r.Context())
	if err != nil {
		return nil, err
	}
	type entry struct {
		ID      int64  `json:"id"`
		ItemID  int64  `json:"itemId"`
		Title   string `json:"title"`
		Indexer string `json:"indexer,omitempty"`
		Reason  string `json:"reason,omitempty"`
		At      string `json:"at"`
		Actor   string `json:"actor"`
	}
	out := make([]entry, 0, len(rows))
	for _, b := range rows {
		out = append(out, entry{b.ID, b.ItemID, b.ReleaseTitle, b.Indexer, b.Reason, b.At, b.Actor})
	}
	return out, nil
}

func (s *Server) unblock(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return nil, s.Lib.Unblock(r.Context(), actor(u), id)
}

type decisionView struct {
	Key          string             `json:"key"`
	Release      indexer.Release    `json:"release"`
	Quality      string             `json:"quality,omitempty"`
	Group        string             `json:"group,omitempty"`
	Languages    []string           `json:"languages,omitempty"`
	Formats      []string           `json:"formats,omitempty"`
	FormatScores []int              `json:"formatScores,omitempty"`
	Score        int                `json:"score"`
	Rejections   []decide.Rejection `json:"rejections,omitempty"`
	ItemID       int64              `json:"itemId,omitempty"`
	Rank         int                `json:"rank"` // position in ratatosk's order (0 is best)
	Episodes     []string           `json:"episodes,omitempty"`
	Pack         bool               `json:"pack,omitempty"`     // a season pack
	Indexers     []string           `json:"indexers,omitempty"` // every indexer with this release, when several
	Grabbed      string             `json:"grabbed,omitempty"`  // when it was last grabbed for the item
}

func isPack(d *decide.Decision) bool { return d.Parsed != nil && d.Parsed.FullSeason }

func (s *Server) target(r *http.Request) (scheduler.Target, error) {
	var t scheduler.Target
	if err := decode(r, &t); err != nil {
		return t, err
	}
	if t.ItemID == 0 {
		return t, bad("itemId is required")
	}
	return t, s.searchable(r.Context(), t.ItemID)
}

// searchable refuses a search for an item outside the library roots.
func (s *Server) searchable(ctx context.Context, id int64) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	if s.Lib.Outside(it.Path) {
		return &Error{http.StatusConflict, it.Title + " is outside the library roots: nothing is searched for it"}
	}
	return nil
}

func (s *Server) searchAuto(r *http.Request, u auth.User) (any, error) {
	if err := s.downloadsOn(); err != nil {
		return nil, err
	}
	t, err := s.target(r)
	if err != nil {
		return nil, err
	}
	return TaskStarted{s.background(u, t)}, nil
}

// targetLabel names a search target: "The Show 2x10", "The Show season 2".
func (s *Server) targetLabel(t scheduler.Target) string {
	var label string
	if it, err := s.Store.Q.GetItem(context.Background(), t.ItemID); err == nil {
		label = it.Title
	}
	switch {
	case len(t.EpisodeIDs) == 1:
		t.EpisodeID, t.EpisodeIDs = t.EpisodeIDs[0], nil
		return s.targetLabel(t)
	case len(t.EpisodeIDs) > 1:
		label += fmt.Sprintf(", %d episodes", len(t.EpisodeIDs))
	case t.EpisodeID != 0:
		if e, err := s.Store.Q.GetEpisode(context.Background(), t.EpisodeID); err == nil {
			label += fmt.Sprintf(" %dx%02d", e.Season, e.Number)
		}
	case t.Season != nil:
		label += fmt.Sprintf(" season %d", *t.Season)
		if t.Packs {
			label += " packs"
		}
	}
	return label
}

// sessionView is an interactive search; results only when one is asked for.
type sessionView struct {
	ID       int64            `json:"id"`
	Target   scheduler.Target `json:"target"`
	Label    string           `json:"label"`
	Started  time.Time        `json:"started"`
	Running  bool             `json:"running"`
	Phase    string           `json:"phase,omitempty"`
	Failed   bool             `json:"failed"`
	Pending  []string         `json:"pending"`
	Errors   []string         `json:"errors,omitempty"`
	Skipped  []string         `json:"skipped,omitempty"` // indexers left out: limited, paused or not set up
	Error    string           `json:"error,omitempty"`
	CachedAt *time.Time       `json:"cachedAt,omitempty"`
	OnDemand []onDemandView   `json:"onDemand,omitempty"` // indexers asked only when the admin asks
	Count    int              `json:"count"`              // results, the same release from several indexers once (those the filters keep, when asked for)
	Packs    int              `json:"packs"`              // season packs among them
	Results  []decisionView   `json:"results,omitempty"`
}

func newSessionView(ss *scheduler.Session, p *page) sessionView {
	st := ss.State()
	ds, from := merged(st.Results)
	v := sessionView{ID: st.ID, Target: st.Target, Label: st.Label, Started: st.Started, Running: st.Running, Phase: st.Phase, Failed: st.Failed,
		Pending: append([]string{}, st.Pending...), Errors: st.Errors, Skipped: st.Skipped, Error: st.Error, CachedAt: st.CachedAt, Count: len(ds)}
	for _, o := range st.OnDemand {
		v.OnDemand = append(v.OnDemand, onDemandView{o.Name, o.Title, o.Min, o.Max, o.Left, o.Asked})
	}
	for _, d := range ds {
		if isPack(d) {
			v.Packs++
		}
	}
	if p != nil {
		v.Results, v.Count = p.of(ds, from)
	}
	return v
}

// merged shows a release found on several indexers once: the first in
// ratatosk's order (indexer priority), an accepted one before a rejected one.
// from names the indexers of each release found more than once.
func merged(ds []*decide.Decision) (out []*decide.Decision, from map[*decide.Decision][]string) {
	at := map[string]int{}
	from = map[*decide.Decision][]string{}
	for _, d := range ds {
		k := strings.ToLower(d.Release.Title)
		i, ok := at[k]
		if !ok {
			at[k] = len(out)
			out = append(out, d)
			continue
		}
		kept := out[i]
		names := from[kept]
		if names == nil {
			names = []string{kept.Release.Indexer}
		}
		delete(from, kept)
		if len(kept.Rejections) > 0 && len(d.Rejections) == 0 {
			out[i], kept = d, d
			names = slices.Insert(slices.DeleteFunc(names, func(n string) bool { return n == d.Release.Indexer }), 0, d.Release.Indexer)
		} else if !slices.Contains(names, d.Release.Indexer) {
			names = append(names, d.Release.Indexer)
		}
		from[kept] = names
	}
	return out, from
}

// page is the first limit results of an interactive search, sorted like the
// UI table: rejected last, then by the key, then by rank (ratatosk's order).
type page struct {
	sort  string
	desc  bool
	limit int
	packs bool     // season packs only
	hide  bool     // rejected releases hidden
	terms []string // each in the release title, indexers or quality (lower case)
	// grabbed: when each release (lower-case title) was last grabbed for the
	// item; those come first, so a search's results show what it took.
	grabbed map[string]string
}

// keep reports whether the filters let a release through.
func (p page) keep(d *decide.Decision, indexers []string) bool {
	if p.packs && !isPack(d) || p.hide && !d.Accepted() {
		return false
	}
	text := strings.ToLower(d.Release.Title + " " + d.Release.Indexer + " " + strings.Join(indexers, " "))
	if d.Parsed != nil {
		text += " " + strings.ToLower(d.Parsed.Quality.Name)
	}
	for _, t := range p.terms {
		if !strings.Contains(text, t) {
			return false
		}
	}
	return true
}

type ranked struct {
	d    *decide.Decision
	rank int
}

// sorts compare ascending; rank and quality are ratatosk's order (best is "greatest").
var sorts = map[string]func(a, b ranked) int{
	"rank":    func(a, b ranked) int { return cmp.Compare(b.rank, a.rank) },
	"quality": func(a, b ranked) int { return cmp.Compare(b.rank, a.rank) },
	"score":   func(a, b ranked) int { return cmp.Compare(a.d.Score, b.d.Score) },
	"size":    func(a, b ranked) int { return cmp.Compare(a.d.Release.Size, b.d.Release.Size) },
	"age":     func(a, b ranked) int { return b.d.Release.PublishDate.Compare(a.d.Release.PublishDate) },
}

// of filters and sorts the results, and returns the page and how many the filters kept.
func (p page) of(ds []*decide.Decision, from map[*decide.Decision][]string) ([]decisionView, int) {
	rs := make([]ranked, 0, len(ds))
	for i, d := range ds {
		if p.keep(d, from[d]) {
			rs = append(rs, ranked{d, i})
		}
	}
	rejected := func(r ranked) int { return min(len(r.d.Rejections), 1) }
	notGrabbed := func(r ranked) int {
		if p.grabbed[strings.ToLower(r.d.Release.Title)] != "" {
			return 0
		}
		return 1
	}
	dir := 1
	if p.desc {
		dir = -1
	}
	slices.SortFunc(rs, func(a, b ranked) int {
		return cmp.Or(notGrabbed(a)-notGrabbed(b), rejected(a)-rejected(b), dir*sorts[p.sort](a, b), a.rank-b.rank)
	})
	kept := len(rs)
	rs = rs[:min(len(rs), p.limit)]
	window := make([]*decide.Decision, len(rs))
	for i, r := range rs {
		window[i] = r.d
	}
	out := decisionViews(window)
	for i := range out {
		out[i].Rank = rs[i].rank
		out[i].Grabbed = p.grabbed[strings.ToLower(rs[i].d.Release.Title)]
		if names := from[rs[i].d]; len(names) > 1 {
			out[i].Indexers = names
		}
	}
	return out, kept
}

const pageSize = 250

// searchInteractive starts an interactive search in the background (or
// returns the one still running for the same target).
func (s *Server) searchInteractive(r *http.Request, u auth.User) (any, error) {
	if err := s.downloadsOn(); err != nil {
		return nil, err
	}
	var req struct {
		scheduler.Target
		Force bool `json:"force"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.ItemID == 0 {
		return nil, bad("itemId is required")
	}
	if err := s.searchable(r.Context(), req.ItemID); err != nil {
		return nil, err
	}
	ss := s.Search.StartInteractive(req.Target, u.Sub, s.targetLabel(req.Target), req.Force)
	grabbed, err := s.grabbedReleases(r.Context(), req.ItemID)
	if err != nil {
		return nil, err
	}
	return newSessionView(ss, &page{sort: "score", desc: true, limit: pageSize, grabbed: grabbed}), nil
}

// grabbedReleases says when each release (lower-case title) was last grabbed for an item.
func (s *Server) grabbedReleases(ctx context.Context, itemID int64) (map[string]string, error) {
	rows, err := s.Store.DB.QueryContext(ctx,
		`SELECT lower(json_extract(release_json, '$.title')), max(grabbed_at) FROM downloads WHERE item_id = ? GROUP BY 1`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var title, at sql.NullString
		if err := rows.Scan(&title, &at); err != nil {
			return nil, err
		}
		if title.String != "" {
			out[title.String] = at.String
		}
	}
	return out, rows.Err()
}

func (s *Server) interactiveList(_ *http.Request, u auth.User) (any, error) {
	out := []sessionView{}
	for _, ss := range s.Search.Sessions(u.Sub) {
		out = append(out, newSessionView(ss, nil))
	}
	return out, nil
}

func (s *Server) interactiveGet(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ss := s.Search.Session(id, u.Sub)
	if ss == nil {
		return nil, &Error{http.StatusNotFound, "search not found"}
	}
	q := r.URL.Query()
	p := page{sort: cmp.Or(q.Get("sort"), "score"), desc: q.Get("desc") != "false", limit: pageSize, packs: q.Get("packs") == "true",
		hide: q.Get("rejected") == "false", terms: strings.Fields(strings.ToLower(q.Get("q")))}
	if sorts[p.sort] == nil {
		return nil, bad("unknown sort " + p.sort)
	}
	if p.grabbed, err = s.grabbedReleases(r.Context(), ss.Target.ItemID); err != nil {
		return nil, err
	}
	if l := q.Get("limit"); l != "" {
		if p.limit, err = strconv.Atoi(l); err != nil || p.limit < 1 {
			return nil, bad("invalid limit")
		}
	}
	return newSessionView(ss, &p), nil
}

func (s *Server) interactiveStop(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if !s.Search.Stop(id, u.Sub) {
		return nil, &Error{http.StatusNotFound, "search not found"}
	}
	return nil, nil
}

func decisionViews(ds []*decide.Decision) []decisionView {
	out := make([]decisionView, 0, len(ds))
	for _, d := range ds {
		v := decisionView{Key: scheduler.ReleaseKey(d), Release: d.Release, Languages: d.Languages, Formats: d.Formats,
			FormatScores: d.FormatScores, Score: d.Score, Rejections: d.Rejections, ItemID: d.ItemID(), Pack: isPack(d)}
		if d.Parsed != nil {
			v.Quality, v.Group = d.Parsed.Quality.Name, d.Parsed.Group
		}
		for _, e := range d.Episodes {
			v.Episodes = append(v.Episodes, fmt.Sprintf("%dx%02d", e.Season, e.Number))
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) grab(r *http.Request, u auth.User) (any, error) {
	if err := s.downloadsOn(); err != nil {
		return nil, err
	}
	var req struct {
		Key string `json:"key"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	d, err := s.Search.GrabResult(r.Context(), req.Key, actor(u))
	if err != nil {
		return nil, bad(err.Error())
	}
	return map[string]string{"grabbed": d.Release.Title}, nil
}

// config renders the effective config (secrets are never part of it) and
// which secrets are set.
func (s *Server) config(_ *http.Request, _ auth.User) (any, error) {
	cfg := s.Config()
	view := *cfg // profiles as the file groups them, also those from the Profiles page
	if cfg.ProfileFile == nil && len(cfg.Profiles) > 0 {
		view.ProfileFile = config.GroupProfiles(cfg.Profiles)
	}
	body, err := yaml.Marshal(&view)
	if err != nil {
		return nil, err
	}
	secrets := []map[string]any{
		{"name": config.EnvOIDCClientSecret, "set": cfg.Secrets.OIDCClientSecret != ""},
		{"name": config.EnvSessionKey, "set": len(cfg.Secrets.SessionKey) > 0},
	}
	for _, ss := range cfg.ServiceSecrets() {
		secrets = append(secrets, map[string]any{"name": ss.Name, "set": cfg.Secret(ss, nil) != ""})
	}
	profiles := map[string]string{}
	for name, p := range cfg.Profiles {
		profiles[name] = p.Kind
	}
	qualities := map[string][]string{}
	for _, k := range []string{"series", "movie"} {
		for _, d := range quality.For(k) {
			qualities[k] = append(qualities[k], d.Name)
		}
	}
	return map[string]any{"yaml": string(body), "trashRef": cfg.Trash.Ref, "secrets": secrets, "profiles": profiles,
		"defaults": cfg.Defaults, "qualities": qualities}, nil
}

const maxBackground = 10 << 20

func (s *Server) backgroundPath() string { return filepath.Join(s.DataDir, "ui", "background") }

// ServeBackground serves the uploaded background image (unauthenticated:
// the login page shows it).
func (s *Server) ServeBackground(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	f, err := os.Open(s.backgroundPath())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := f.Read(head)
	w.Header().Set("Content-Type", http.DetectContentType(head[:n]))
	fi, _ := f.Stat()
	if fi != nil && r.URL.Query().Get("v") == fi.ModTime().UTC().Format(http.TimeFormat) {
		// the UI's URL names this upload, and a new one gets a new URL: cache it for good
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// setBackground stores an uploaded image (the request body; JPEG, PNG or WebP).
func (s *Server) setBackground(r *http.Request, u auth.User) (any, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBackground+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBackground {
		return nil, &Error{http.StatusRequestEntityTooLarge, "image is larger than 10 MB"}
	}
	switch http.DetectContentType(body) {
	case "image/jpeg", "image/png", "image/webp":
	default:
		return nil, bad("upload a JPEG, PNG or WebP image")
	}
	p := s.backgroundPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p+".tmp", body, 0o640); err != nil {
		return nil, err
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		return nil, err
	}
	return nil, s.uiHistory(r.Context(), u, "ui.background.set", map[string]any{"size": len(body)})
}

func (s *Server) removeBackground(r *http.Request, u auth.User) (any, error) {
	if err := os.Remove(s.backgroundPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return nil, s.uiHistory(r.Context(), u, "ui.background.removed", map[string]any{})
}

func (s *Server) uiHistory(ctx context.Context, u auth.User, action string, data any) error {
	return s.Lib.Record(ctx, actor(u), action, data)
}

type onDemandView struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Min   int    `json:"min"`  // queries asking takes when the first requests find releases
	Max   int    `json:"max"`  // and when every tier runs
	Left  int    `json:"left"` // queries left in its window; -1: no limit
	Asked bool   `json:"asked"`
}

// interactiveAsk searches one of an interactive search's on-demand indexers.
func (s *Server) interactiveAsk(r *http.Request, u auth.User) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var req struct {
		Indexer string `json:"indexer"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	switch err := s.Search.Ask(id, u.Sub, req.Indexer); {
	case errors.Is(err, scheduler.ErrNoSession):
		return nil, &Error{http.StatusNotFound, "search not found"}
	case err != nil:
		return nil, bad(err.Error())
	}
	return newSessionView(s.Search.Session(id, u.Sub), nil), nil
}
