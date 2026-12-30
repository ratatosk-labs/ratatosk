package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"ratatosk/internal/scene"

	"golang.org/x/sync/singleflight"

	"ratatosk/internal/cf"
	"ratatosk/internal/decide"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// Searcher searches the indexers for library items (Sonarr/Radarr
// ReleaseSearchService) for automatic and interactive search and the
// missing/cutoff job.
type Searcher struct {
	Store     *store.Store
	Indexer   *indexer.Client
	Scenes    func(context.Context) *scene.Scenes
	Rules     func() *cf.RuleSet
	Grab      func(ctx context.Context, d *decide.Decision, a library.Actor) error
	Now       func() time.Time
	Outside   func(path string) bool // items outside the library roots are left out
	MaxPerRun int                    // wanted job: searches per run (default 50)
	// Ctx ends when ratatosk shuts down; interactive searches stop with it.
	Ctx context.Context

	mu       sync.Mutex
	cache    map[string]cachedReleases // indexer + query → releases
	inflight singleflight.Group        // the same query from two searches at once is asked once
	sessions map[int64]*Session
	nextID   int64
}

// Target is what to search for: a movie, a series (its monitored seasons),
// one season, or one episode.
type Target struct {
	ItemID    int64 `json:"itemId"`
	Season    *int  `json:"season,omitempty"`
	EpisodeID int64 `json:"episodeId,omitempty"`
	// EpisodeIDs searches each of these episodes (EpisodeSearchCommand with several ids).
	EpisodeIDs []int64 `json:"episodeIds,omitempty"`
	// Packs searches the season for season packs only (with Season).
	Packs bool `json:"packs,omitempty"`
	// Missing searches the series' monitored, aired episodes without a file
	// (Sonarr MissingEpisodeSearch for one series, its search on add).
	Missing bool `json:"missing,omitempty"`
}

type search struct {
	q indexer.Query
	c *decide.Criteria
}

func (s *Searcher) now() time.Time {
	if s.Now == nil {
		return time.Now().UTC()
	}
	return s.Now().UTC()
}

func (s *Searcher) engine(ctx context.Context) (*decide.Engine, error) {
	rules := s.Rules()
	if rules == nil {
		return nil, errors.New("no rules loaded")
	}
	lib, err := decide.Load(ctx, s.Store.Q, s.Scenes(ctx), s.now().Add(-14*24*time.Hour))
	if err != nil {
		return nil, err
	}
	lib.DropOutside(s.Outside)
	return &decide.Engine{Lib: lib, Profiles: rules.Profiles, Sizes: rules.Sizes, Now: s.Now}, nil
}

// grabMu makes searches and the RSS sync grab one at a time, each seeing
// the others' grabs.
var grabMu sync.Mutex

func releaseKey(r indexer.Release) string {
	return r.Indexer + "/" + cmp.Or(r.GUID, r.DownloadURL)
}

// Automatic searches and grabs the best releases (ProcessDownloadDecisions).
func (s *Searcher) Automatic(ctx context.Context, t Target, a library.Actor) ([]*decide.Decision, error) {
	eng, err := s.engine(ctx)
	if err != nil {
		return nil, err
	}
	p := planner{lib: eng.Lib, now: s.now(), user: true}
	searches, err := p.target(t)
	if err != nil {
		return nil, err
	}
	picked, _, err := s.searchAndGrab(ctx, eng, searches, a)
	return picked, err
}

func (s *Searcher) searchAndGrab(ctx context.Context, eng *decide.Engine, searches []search, a library.Actor) (picked, all []*decide.Decision, err error) {
	ds, err := s.dispatch(ctx, eng, searches, a == library.System)
	if errors.Is(err, errNoIndexer) {
		return nil, nil, err
	}
	// The decisions are as old as the search: other searches and RSS may have
	// grabbed for these episodes meanwhile, so the accepted ones are decided
	// again against the current queue.
	grabMu.Lock()
	defer grabMu.Unlock()
	grabs, gerr := decide.LoadGrabs(ctx, s.Store.Q, s.now().Add(-14*24*time.Hour))
	if gerr != nil {
		return nil, ds, gerr
	}
	eng.Lib.Grabs = grabs
	for i, d := range ds {
		if d.Accepted() {
			ds[i] = eng.Redecide(d)
		}
	}
	picked = eng.Select(ds, func(d *decide.Decision) bool {
		if err := s.Grab(ctx, d, a); err != nil {
			slog.Warn("grab failed, trying the next release", "title", d.Release.Title, "err", err)
			return false
		}
		return true
	})
	at := s.now().Format(time.RFC3339)
	for _, sr := range searches {
		if sr.c.Movie != nil {
			s.Store.Q.SetItemSearched(ctx, db.SetItemSearchedParams{LastSearchAt: store.NullStr(at), ID: sr.c.Movie.ID})
		}
		for _, ep := range sr.c.Episodes {
			s.Store.Q.SetEpisodeSearched(ctx, db.SetEpisodeSearchedParams{LastSearchAt: store.NullStr(at), ID: ep.ID})
		}
	}
	return picked, ds, err
}

// errNoIndexer: every indexer was left out (limited, paused or not set up),
// so nothing was searched.
var errNoIndexer = errors.New("no indexer could be searched")

// dispatch runs the searches on every indexer in parallel and decides the
// results, one decision per release. auto: a search nobody started, which
// leaves the queries RSS needs.
func (s *Searcher) dispatch(ctx context.Context, eng *decide.Engine, searches []search, auto bool) ([]*decide.Decision, error) {
	c := newCollector()
	if err := s.collect(ctx, eng, searches, false, auto, indexer.Indexer.Automatic, c); err != nil {
		return nil, err
	}
	if c.searched == 0 && len(c.skipped) > 0 {
		return nil, fmt.Errorf("%w: %s", errNoIndexer, strings.Join(slices.Sorted(maps.Values(c.skipped)), "; "))
	}
	out := c.decisions()
	if len(c.errs) > 0 && len(out) == 0 {
		return nil, errors.Join(c.errs...)
	}
	for _, err := range c.errs {
		slog.Warn("search", "err", err)
	}
	return out, nil
}

// collector gathers the decisions of running searches, one per release
// (DeDupeDecisions: fewest rejections).
type collector struct {
	mu       sync.Mutex
	found    map[string]*decide.Decision
	pending  map[string]int // indexer name → searches running
	scoring  int            // answers being decided
	listed   bool           // the indexers are known (pending is filled)
	errs     []error
	skipped  map[string]string // indexer → why it was left out
	searched int               // answers from indexers, failed ones included
	cachedAt time.Time         // oldest cached answer used

	decideMu sync.Mutex // decisions run one answer at a time, outside mu so state stays readable
}

func newCollector() *collector {
	return &collector{found: map[string]*decide.Decision{}, pending: map[string]int{}, skipped: map[string]string{}}
}

// decisionsLocked lists the decisions in key order; c.mu is held.
func (c *collector) decisionsLocked() []*decide.Decision {
	keys := slices.Sorted(maps.Keys(c.found))
	out := make([]*decide.Decision, 0, len(keys))
	for _, k := range keys {
		out = append(out, c.found[k])
	}
	return out
}

func (c *collector) decisions() []*decide.Decision {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.decisionsLocked()
}

// collect runs the searches on the indexers use picks (by their mode) and
// adds the decisions to c as each answer arrives. Answers younger than
// resultsTTL come from the cache unless force is set.
func (s *Searcher) collect(ctx context.Context, eng *decide.Engine, searches []search, force, auto bool, use func(indexer.Indexer) bool, c *collector) error {
	var ixs []indexer.Indexer
	for _, ix := range s.Indexer.Indexers() {
		if use(ix) {
			ixs = append(ixs, ix)
		}
	}
	c.mu.Lock()
	for _, sr := range searches {
		for _, ix := range ixs {
			if ix.Serves(sr.q.Library()) {
				c.pending[ix.Name]++
			}
		}
	}
	c.listed = true
	c.mu.Unlock()
	var wg sync.WaitGroup
	for _, sr := range searches {
		for _, ix := range ixs {
			if !ix.Serves(sr.q.Library()) {
				continue
			}
			wg.Go(func() {
				rels, at, err := s.fetch(ctx, ix, sr.q, force, auto)
				c.mu.Lock()
				if c.pending[ix.Name]--; c.pending[ix.Name] == 0 {
					delete(c.pending, ix.Name)
				}
				switch {
				case indexer.IsSkipped(err):
					c.skipped[ix.Name] = err.Error()
				case err != nil:
					c.errs = append(c.errs, err)
					c.searched++
				default:
					c.searched++
				}
				if !at.IsZero() && (c.cachedAt.IsZero() || at.Before(c.cachedAt)) {
					c.cachedAt = at
				}
				c.scoring++
				c.mu.Unlock()

				c.decideMu.Lock()
				ds := make([]*decide.Decision, len(rels))
				for i, r := range rels {
					ds[i] = eng.DecideSearch(r, sr.c)
				}
				c.decideMu.Unlock()

				c.mu.Lock()
				defer c.mu.Unlock()
				c.scoring--
				for _, d := range ds {
					k := releaseKey(d.Release)
					if prev, ok := c.found[k]; !ok || len(d.Rejections) < len(prev.Rejections) {
						c.found[k] = d
					}
				}
			})
		}
	}
	wg.Wait()
	return nil
}

// Wanted is the missing/cutoff-unmet job: monitored episodes and movies
// without a file, or below cutoff, that are not in the queue, searched
// oldest-searched first, at most MaxPerRun searches per run
// (EpisodeSearchService.SearchForBulkEpisodes, MoviesSearch).
func (s *Searcher) Wanted(ctx context.Context) error {
	if len(s.Indexer.Indexers()) == 0 {
		return nil
	}
	eng, err := s.engine(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	queued, queuedMovie := queuedIDs(eng.Lib)
	type group struct {
		last time.Time
		do   func() ([]search, error)
	}
	var groups []group
	p := planner{lib: eng.Lib, now: now, monitoredOnly: true}
	for _, sr := range eng.Lib.Series {
		if !sr.Monitored {
			continue
		}
		bySeason := map[int][]*decide.Episode{}
		var seasons []int
		for _, ep := range sr.Episodes {
			if !ep.Monitored || queued[ep.ID] {
				continue
			}
			missing := ep.File == nil && !ep.AirDateUTC.IsZero() && ep.AirDateUTC.Before(now)
			cutoff := ep.File != nil && eng.CutoffUnmet(sr.Profile, "series", ep.File, sr.OriginalLanguage)
			if missing || cutoff {
				if bySeason[ep.Season] == nil {
					seasons = append(seasons, ep.Season)
				}
				bySeason[ep.Season] = append(bySeason[ep.Season], ep)
			}
		}
		for _, n := range seasons {
			eps := bySeason[n]
			last := slices.MinFunc(eps, func(a, b *decide.Episode) int { return a.LastSearch.Compare(b.LastSearch) }).LastSearch
			groups = append(groups, group{last, func() ([]search, error) {
				if len(eps) > 1 {
					return p.season(sr, n, eps), nil
				}
				return p.episode(sr, eps[0])
			}})
		}
	}
	for _, m := range eng.Lib.Movies {
		if !m.Monitored || !m.Available(now) || queuedMovie[m.ID] {
			continue
		}
		if m.File == nil || eng.CutoffUnmet(m.Profile, "movie", m.File, m.OriginalLanguage) {
			groups = append(groups, group{m.LastSearch, func() ([]search, error) { return p.movie(m), nil }})
		}
	}
	slices.SortStableFunc(groups, func(a, b group) int { return a.last.Compare(b.last) })
	max := cmp.Or(s.MaxPerRun, 50)
	grabbed := 0
	var errs []error
	for i, g := range groups {
		if i == max {
			break
		}
		searches, err := g.do()
		if err == nil {
			var picked []*decide.Decision
			picked, _, err = s.searchAndGrab(ctx, eng, searches, library.System)
			grabbed += len(picked)
		}
		if errors.Is(err, errNoIndexer) {
			slog.Info("wanted search stops", "searched", i, "reason", err)
			errs = append(errs, err)
			break
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	slog.Info("wanted search", "wanted", len(groups), "searched", min(len(groups), max), "grabbed", grabbed)
	return errors.Join(errs...)
}

// queuedIDs are the episodes and items of active downloads.
func queuedIDs(lib *decide.Library) (episodes, items map[int64]bool) {
	episodes, items = map[int64]bool{}, map[int64]bool{}
	for _, g := range lib.Grabs {
		if g.State == "queued" || g.State == "downloading" || g.State == "completed" || g.State == "importing" {
			items[g.ItemID] = true
			for _, id := range g.EpisodeIDs {
				episodes[id] = true
			}
		}
	}
	return episodes, items
}

// planner builds search criteria for library items (ReleaseSearchService).
type planner struct {
	lib                              *decide.Library
	now                              time.Time
	monitoredOnly, user, interactive bool
	packs                            bool // season packs only: no episode searches, other releases rejected
}

func (p planner) target(t Target) ([]search, error) {
	for _, m := range p.lib.Movies {
		if m.ID == t.ItemID {
			return p.movie(m), nil
		}
	}
	i := slices.IndexFunc(p.lib.Series, func(s *decide.Series) bool { return s.ID == t.ItemID })
	if i < 0 && p.lib.Outside[t.ItemID] {
		return nil, fmt.Errorf("item %d is outside the library roots; nothing is searched for it", t.ItemID)
	}
	if i < 0 {
		return nil, fmt.Errorf("item %d not found", t.ItemID)
	}
	s := p.lib.Series[i]
	if t.Packs {
		if t.Season == nil || t.EpisodeID != 0 || len(t.EpisodeIDs) > 0 {
			return nil, errors.New("a season pack search is for one season")
		}
		p.packs = true
	}
	if t.Missing {
		return p.missing(s)
	}
	if t.EpisodeID != 0 {
		t.EpisodeIDs = append(t.EpisodeIDs, t.EpisodeID)
	}
	if len(t.EpisodeIDs) > 0 {
		var out []search
		for _, id := range t.EpisodeIDs {
			j := slices.IndexFunc(s.Episodes, func(e *decide.Episode) bool { return e.ID == id })
			if j < 0 {
				return nil, fmt.Errorf("episode %d not found", id)
			}
			ss, err := p.episode(s, s.Episodes[j])
			if err != nil {
				return nil, err
			}
			out = append(out, ss...)
		}
		return out, nil
	}
	// SeasonSearch and SeriesSearch look at monitored episodes only.
	p.monitoredOnly = true
	var out []search
	seasons := map[int][]*decide.Episode{}
	var numbers []int
	for _, e := range s.Episodes {
		if seasons[e.Season] == nil {
			numbers = append(numbers, e.Season)
		}
		seasons[e.Season] = append(seasons[e.Season], e)
	}
	slices.Sort(numbers)
	for _, n := range numbers {
		if t.Season != nil && *t.Season != n {
			continue
		}
		if t.Season == nil && s.UnmonitoredSeasons[n] {
			continue
		}
		out = append(out, p.season(s, n, seasons[n])...)
	}
	if t.Season != nil && len(out) == 0 && len(seasons[*t.Season]) == 0 {
		return nil, fmt.Errorf("season %d not found", *t.Season)
	}
	if p.packs && len(out) == 0 {
		return nil, fmt.Errorf("season %d has no season packs to search for", *t.Season)
	}
	return out, nil
}

// missing is MissingEpisodeSearch for one series: its monitored, aired episodes
// without a file and not queued, per season (SearchForBulkEpisodes).
func (p planner) missing(s *decide.Series) ([]search, error) {
	p.monitoredOnly = true
	queued, _ := queuedIDs(p.lib)
	bySeason := map[int][]*decide.Episode{}
	var seasons []int
	for _, e := range s.Episodes {
		if !e.Monitored || e.File != nil || queued[e.ID] || e.AirDateUTC.IsZero() || !e.AirDateUTC.Before(p.now) {
			continue
		}
		if bySeason[e.Season] == nil {
			seasons = append(seasons, e.Season)
		}
		bySeason[e.Season] = append(bySeason[e.Season], e)
	}
	slices.Sort(seasons)
	var out []search
	for _, n := range seasons {
		eps := bySeason[n]
		if len(eps) > 1 {
			out = append(out, p.season(s, n, eps)...)
			continue
		}
		ss, err := p.episode(s, eps[0])
		if err != nil {
			return nil, err
		}
		out = append(out, ss...)
	}
	return out, nil
}

func (p planner) criteria(s *decide.Series, typ string, eps []*decide.Episode) *decide.Criteria {
	return &decide.Criteria{Series: s, Episodes: eps, Type: typ, MonitoredOnly: p.monitoredOnly, UserInvoked: p.user, PacksOnly: p.packs}
}

func (p planner) query(s *decide.Series, typ string, titles []string) indexer.Query {
	return indexer.Query{Type: typ, Anime: s.Type == "anime", TvdbID: s.TvdbID, ImdbID: s.ImdbID, TmdbID: s.TmdbID, Titles: titles}
}

func (p planner) movie(m *decide.Movie) []search {
	return []search{{indexer.Query{Type: "movie", TmdbID: m.TmdbID, ImdbID: m.ImdbID, Year: m.Year, Titles: []string{m.Title}},
		&decide.Criteria{Movie: m, Type: "movie", MonitoredOnly: p.monitoredOnly, UserInvoked: p.user}}}
}

// episode is EpisodeSearch.
func (p planner) episode(s *decide.Series, e *decide.Episode) ([]search, error) {
	switch {
	case s.Type == "daily":
		if e.AirDate == "" {
			return nil, errors.New("air date is missing")
		}
		return p.daily(s, e), nil
	case s.Type == "anime" && e.Season == 0 && e.SceneAbsolute == nil && e.Absolute == 0:
		return p.special(s, []*decide.Episode{e}), nil
	case s.Type == "anime":
		return []search{p.anime(s, e, false)}, nil
	case e.Season == 0:
		return p.special(s, []*decide.Episode{e}), nil
	}
	return p.single(s, e), nil
}

func (p planner) single(s *decide.Series, e *decide.Episode) []search {
	var out []search
	for _, m := range p.episodeMappings(s, e) {
		q := p.query(s, "episode", m.titles)
		q.Season, q.Episode, q.TitleOnly = m.season, m.episode, m.titleOnly
		c := p.criteria(s, "episode", []*decide.Episode{e})
		c.Season, c.Episode = m.season, m.episode
		out = append(out, search{q, c})
	}
	return out
}

func (p planner) daily(s *decide.Series, e *decide.Episode) []search {
	q := p.query(s, "daily", p.sceneNames(s, []*decide.Episode{e}))
	q.AirDate, _ = time.Parse("2006-01-02", e.AirDate)
	return []search{{q, p.criteria(s, "daily", []*decide.Episode{e})}}
}

func (p planner) anime(s *decide.Series, e *decide.Episode, seasonSearch bool) search {
	q := p.query(s, "anime", p.sceneNames(s, []*decide.Episode{e}))
	q.Season, q.Episode = deref(e.SceneSeason, e.Season), deref(e.SceneEpisode, e.Number)
	q.Absolute = deref(e.SceneAbsolute, e.Absolute)
	c := p.criteria(s, "anime", []*decide.Episode{e})
	c.Season, c.Episode, c.IsSeasonSearch = q.Season, q.Episode, seasonSearch
	return search{q, c}
}

// wanted reports whether an episode is searched (monitoring applies unless
// the search is interactive).
func (p planner) wanted(e *decide.Episode) bool {
	return p.interactive || !p.monitoredOnly || e.Monitored
}

func (p planner) special(s *decide.Series, eps []*decide.Episode) []search {
	titles := p.sceneNames(s, eps)
	q := p.query(s, "special", titles)
	seen := map[string]bool{}
	for _, e := range eps {
		if strings.TrimSpace(e.Title) == "" || !p.wanted(e) {
			continue
		}
		for _, t := range titles {
			qt := indexer.CleanSceneTitle(t) + " " + indexer.CleanSceneTitle(e.Title)
			if !seen[strings.ToLower(qt)] {
				seen[strings.ToLower(qt)] = true
				q.Queries = append(q.Queries, qt)
			}
		}
	}
	out := []search{{q, p.criteria(s, "special", eps)}}
	for _, e := range eps {
		if !p.interactive && p.monitoredOnly && !e.Monitored {
			continue
		}
		out = append(out, p.single(s, e)...)
	}
	return out
}

// season is SeasonSearch over the given episodes of one season.
func (p planner) season(s *decide.Series, number int, eps []*decide.Episode) []search {
	switch s.Type {
	case "anime":
		return p.animeSeason(s, eps)
	case "daily":
		return p.dailySeason(s, eps)
	}
	var out []search
	for _, m := range p.seasonMappings(s, eps) {
		switch {
		case m.season == 0 && p.packs: // specials come as episodes
		case m.season == 0:
			out = append(out, p.special(s, m.episodes)...)
		case len(m.episodes) == 1 && !p.packs:
			q := p.query(s, "episode", m.titles)
			q.Season, q.Episode, q.TitleOnly = m.season, m.episode, m.titleOnly
			c := p.criteria(s, "episode", m.episodes)
			c.Season, c.Episode = m.season, m.episode
			out = append(out, search{q, c})
		default:
			q := p.query(s, "season", m.titles)
			q.Season, q.TitleOnly = m.season, m.titleOnly
			c := p.criteria(s, "season", m.episodes)
			c.Season = m.season
			out = append(out, search{q, c})
		}
	}
	return out
}

func (p planner) animeSeason(s *decide.Series, eps []*decide.Episode) []search {
	var toSearch []*decide.Episode
	for _, e := range eps {
		if p.wanted(e) && !e.AirDateUTC.IsZero() && e.AirDateUTC.Before(p.now) {
			toSearch = append(toSearch, e)
		}
	}
	allAired := true
	for _, e := range s.Episodes {
		if slices.ContainsFunc(eps, func(x *decide.Episode) bool { return x.Season == e.Season }) &&
			(e.AirDateUTC.IsZero() || e.AirDateUTC.After(p.now.Add(24*time.Hour))) {
			allAired = false
		}
	}
	mappings := p.seasonMappings(s, toSearch)
	var out []search
	done := map[int]bool{}
	for _, m := range mappings {
		if done[m.season] {
			continue
		}
		done[m.season] = true
		q := p.query(s, "animeSeason", nil)
		q.Season = m.season
		for _, o := range mappings {
			if o.season == m.season {
				q.Titles = appendFold(q.Titles, o.titles...)
				q.SeasonTitles = appendFold(q.SeasonTitles, o.seasonTitles...)
			}
		}
		c := p.criteria(s, "animeSeason", m.episodes)
		c.Season = m.season
		out = append(out, search{q, c})
	}
	if !allAired && !p.packs {
		for _, e := range toSearch {
			out = append(out, p.anime(s, e, true))
		}
	}
	return out
}

func (p planner) dailySeason(s *decide.Series, eps []*decide.Episode) []search {
	byYear := map[string][]*decide.Episode{}
	var years []string
	for _, e := range eps {
		if !p.wanted(e) || len(e.AirDate) < 4 {
			continue
		}
		y := e.AirDate[:4]
		if byYear[y] == nil {
			years = append(years, y)
		}
		byYear[y] = append(byYear[y], e)
	}
	var out []search
	for _, y := range years {
		if len(byYear[y]) == 1 {
			out = append(out, p.daily(s, byYear[y][0])...)
			continue
		}
		q := p.query(s, "dailySeason", p.sceneNames(s, byYear[y]))
		fmt.Sscan(y, &q.Year)
		out = append(out, search{q, p.criteria(s, "dailySeason", byYear[y])})
	}
	return out
}

// sceneNames is SceneMappingService.GetSceneNames plus the series title.
func (p planner) sceneNames(s *decide.Series, eps []*decide.Episode) []string {
	var seasons, scene []int
	for _, e := range eps {
		seasons = append(seasons, e.Season)
		scene = append(scene, deref(e.SceneSeason, e.Season))
	}
	var out []string
	for _, m := range p.lib.SceneMappings(s) {
		ms, mss := m.SeasonOr(-1), m.SceneSeasonOr(-1)
		if slices.Contains(seasons, ms) || slices.Contains(scene, mss) || (ms == -1 && mss == -1 && m.SceneOrigin != "tvdb") {
			out = appendFold(out, m.SearchTerm)
		}
	}
	return appendFold(out, s.Title)
}

func appendFold(ss []string, add ...string) []string {
	for _, a := range add {
		if !slices.ContainsFunc(ss, func(s string) bool { return strings.EqualFold(s, a) }) {
			ss = append(ss, a)
		}
	}
	return ss
}

func deref(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

// sceneMapping is SceneEpisodeMapping / SceneSeasonMapping.
type sceneMapping struct {
	episodes             []*decide.Episode
	titles, seasonTitles []string
	season, episode      int
	titleOnly            bool
}

// episodeMappings is GetSceneEpisodeMappings: one search per scene title
// mapping that applies to the episode's season, plus the series title.
func (p planner) episodeMappings(s *decide.Series, e *decide.Episode) []sceneMapping {
	var out []sceneMapping
	add := func(m sceneMapping) {
		for i := range out {
			if out[i].season == m.season && out[i].episode == m.episode && out[i].titleOnly == m.titleOnly {
				out[i].titles = appendFold(out[i].titles, m.titles...)
				out[i].seasonTitles = appendFold(out[i].seasonTitles, m.seasonTitles...)
				return
			}
		}
		out = append(out, m)
	}
	global := true
	for _, m := range p.lib.SceneMappings(s) {
		ignoreScene := m.SceneOrigin == "tvdb" || m.SceneOrigin == "unknown:tvdb"
		mapped := deref(e.SceneSeason, e.Season)
		if ignoreScene {
			mapped = e.Season
		}
		release := m.SceneSeasonOr(mapped)
		if m.SceneSeasonOr(-1) >= 0 {
			if m.SeasonOr(m.SceneSeasonOr(mapped)) != mapped {
				continue
			}
		} else if m.SeasonOr(-1) >= 0 && m.SeasonOr(-1) != e.Season {
			continue
		}
		if m.SearchTerm == s.Title && m.FilterRegex == "" {
			global = false
		}
		seasonTitle := m.SceneSeasonOr(-1) >= 0 && s.CleanTitle != parse.CleanTitle(m.SearchTerm)
		sm := sceneMapping{titles: []string{m.SearchTerm}, season: release, titleOnly: seasonTitle,
			episode: deref(e.SceneEpisode, e.Number)}
		if seasonTitle {
			sm.seasonTitles = []string{m.SearchTerm}
		}
		if ignoreScene {
			sm.episode = e.Number
		}
		add(sm)
	}
	if global {
		add(sceneMapping{titles: []string{s.Title}, season: deref(e.SceneSeason, e.Season), episode: deref(e.SceneEpisode, e.Number)})
	}
	for i := range out {
		out[i].episodes = []*decide.Episode{e}
	}
	return out
}

// seasonMappings is GetSceneSeasonMappings: episodes grouped by scene
// season, one entry per searched season number and mode.
func (p planner) seasonMappings(s *decide.Series, eps []*decide.Episode) []sceneMapping {
	var out []sceneMapping
	var keys []int
	groups := map[int][]*decide.Episode{}
	for _, e := range eps {
		k := deref(e.SceneSeason, e.Season)*100000 + e.Season
		if groups[k] == nil {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], e)
	}
	for _, k := range keys {
		for _, m := range p.episodeMappings(s, groups[k][0]) {
			i := slices.IndexFunc(out, func(o sceneMapping) bool { return o.season == m.season && o.titleOnly == m.titleOnly })
			if i < 0 {
				m.episodes = slices.Clone(groups[k])
				out = append(out, m)
				continue
			}
			for _, e := range groups[k] {
				if !slices.Contains(out[i].episodes, e) {
					out[i].episodes = append(out[i].episodes, e)
				}
			}
			out[i].titles = appendFold(out[i].titles, m.titles...)
			out[i].seasonTitles = appendFold(out[i].seasonTitles, m.seasonTitles...)
		}
	}
	return out
}

// Redownload searches again for a failed download's episodes or movie
// (RedownloadFailedDownloadService): one episode, a whole season, or each
// episode on its own.
func (s *Searcher) Redownload(ctx context.Context, itemID int64, episodeIDs []int64) error {
	eng, err := s.engine(ctx)
	if err != nil {
		return err
	}
	p := planner{lib: eng.Lib, now: s.now()}
	var searches []search
	i := slices.IndexFunc(eng.Lib.Series, func(x *decide.Series) bool { return x.ID == itemID })
	switch {
	case i < 0:
		searches, err = p.target(Target{ItemID: itemID})
	case len(episodeIDs) > 0:
		sr := eng.Lib.Series[i]
		var eps []*decide.Episode
		for _, e := range sr.Episodes {
			if slices.Contains(episodeIDs, e.ID) {
				eps = append(eps, e)
			}
		}
		whole := len(eps) > 1
		for _, e := range sr.Episodes {
			if whole && e.Season == eps[0].Season && !slices.Contains(eps, e) || e.Season != eps[0].Season && slices.Contains(eps, e) {
				whole = false
			}
		}
		if whole {
			p.monitoredOnly = true
			searches = p.season(sr, eps[0].Season, eps)
			break
		}
		for _, e := range eps {
			ss, err := p.episode(sr, e)
			if err != nil {
				return err
			}
			searches = append(searches, ss...)
		}
	}
	if err != nil || len(searches) == 0 {
		return err
	}
	_, _, err = s.searchAndGrab(ctx, eng, searches, library.System)
	return err
}
