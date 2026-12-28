// Package indexer reads releases from Newznab indexers, as Sonarr and Radarr
// do, with each indexer's limits and backoff.
package indexer

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ratatosk-labs/yggdrasil/redact"

	"ratatosk/internal/config"
	"ratatosk/internal/metrics"
)

// The Newznab categories searched for each kind.
var (
	SeriesCategories = []int{5000, 5010, 5020, 5030, 5040, 5045, 5050, 5090}
	AnimeCategories  = []int{5070}
	MovieCategories  = []int{2000, 2010, 2020, 2030, 2040, 2045, 2050, 2060, 2070, 2080, 2090}
)

const (
	pageSize   = 100
	maxResults = 1000 // HttpIndexerBase.MaxNumResultsPerQuery
	maxPages   = 30   // NewznabRequestGenerator.MaxPages
	capsTTL    = 24 * time.Hour
)

// Indexer is one configured Newznab indexer.
type Indexer struct {
	Name     string // config name: counts, status and RSS position are kept under it
	Title    string // shown, and kept in releases, history and blocklist
	URL      string // Newznab endpoint
	Priority int    // lower is preferred
	NoKey    bool
	KeyEnv   string // the variable of its key, for messages
	Limits   Limits
	// Libraries it is used for (series, anime, movie); none: all of them.
	Libraries []string
	// Mode: the searches it is used for (config.Indexer*); empty: both.
	Mode string
}

// Serves reports whether the indexer is used for the library.
func (ix Indexer) Serves(library string) bool {
	return len(ix.Libraries) == 0 || slices.Contains(ix.Libraries, library)
}

// Automatic reports whether the indexer is used for RSS and automatic searches.
func (ix Indexer) Automatic() bool {
	return ix.Mode == "" || ix.Mode == config.IndexerBoth || ix.Mode == config.IndexerAutomatic
}

// Interactive reports whether interactive searches ask the indexer from the start.
func (ix Indexer) Interactive() bool {
	return ix.Mode == "" || ix.Mode == config.IndexerBoth || ix.Mode == config.IndexerInteractive
}

// OnDemand reports whether interactive searches ask the indexer only when the admin asks.
func (ix Indexer) OnDemand() bool { return ix.Mode == config.IndexerOnDemand }

// rssCategories are the categories of the libraries ix serves, in the order
// series, anime, movie. Anime adds the TV categories: it is often posted there.
func rssCategories(e capsEntry, ix Indexer) []int {
	var cats []int
	if ix.Serves("series") || ix.Serves("anime") {
		cats = append(cats, supported(e, SeriesCategories)...)
	}
	if ix.Serves("anime") {
		cats = append(cats, supported(e, AnimeCategories)...)
	}
	if ix.Serves("movie") {
		cats = append(cats, supported(e, MovieCategories)...)
	}
	return cats
}

// Limits: 0 queries or grabs is no limit.
type Limits struct {
	Queries, Grabs  int
	Window, Spacing time.Duration
}

// Release is one Newznab item (Sonarr ReleaseInfo).
type Release struct {
	GUID         string    `json:"guid"`
	Title        string    `json:"title"`
	DownloadURL  string    `json:"downloadUrl"`
	InfoURL      string    `json:"infoUrl,omitempty"`
	Size         int64     `json:"size"`
	PublishDate  time.Time `json:"publishDate"`
	Indexer      string    `json:"indexer"`
	Priority     int       `json:"indexerPriority"`
	TvdbID       int       `json:"tvdbId,omitempty"`
	TvRageID     int       `json:"tvRageId,omitempty"`
	TmdbID       int       `json:"tmdbId,omitempty"`
	ImdbID       string    `json:"imdbId,omitempty"`
	IndexerFlags int       `json:"indexerFlags,omitempty"`
	Languages    []string  `json:"languages,omitempty"` // as the indexer names them
	Categories   []int     `json:"categories,omitempty"`
}

// Age helpers as upstream ReleaseInfo defines them.
func (r *Release) hideKey(key string) {
	r.DownloadURL, r.InfoURL, r.GUID = HideKey(r.DownloadURL, key), HideKey(r.InfoURL, key), HideKey(r.GUID, key)
}

func (r *Release) AgeDays(now time.Time) int { return int(now.Sub(r.PublishDate).Hours() / 24) }
func (r *Release) AgeHours(now time.Time) float64 {
	return now.Sub(r.PublishDate).Hours()
}

// Indexer flags (Sonarr IndexerFlags).
const (
	FlagFreeleech = 1
	FlagHalfleech = 2
	FlagDoubleUp  = 4
	FlagInternal  = 8
	FlagScene     = 16
	FlagNuked     = 64
	FlagSubtitles = 256
)

type Client struct {
	List        func() []Indexer         // the configured indexers, at each use (the config reloads)
	Key         func(name string) string // an indexer's API key, at each use (set on the Status page)
	RSSInterval func() time.Duration     // for the RSS reserve of automatic searches
	HTTP        *http.Client
	UserAgent   string
	State       State    // keeps RSS positions and indexer status across restarts; nil: in memory only
	Requests    Requests // counts requests against the limits; nil: no limits
	Now         func() time.Time

	mu      sync.Mutex
	caps    map[string]capsEntry
	last    map[string]lastSeen // per indexer: the newest release of the previous RSS sync
	gates   map[string]*gate
	sigs    map[string]string // per indexer: url, noKey and key as last seen (Reloaded)
	started time.Time
}

var (
	requestsTotal = metrics.NewCounter("ratatosk_indexer_requests_total", "Requests to indexers")
	failuresTotal = metrics.NewCounter("ratatosk_indexer_failures_total", "Requests to indexers that failed")
)

type capsEntry struct {
	at                           time.Time
	url                          string // fetched from this url: a changed one fetches again
	categories                   map[int]bool
	tvSearch, movieSearch, basic bool
	params                       map[string]map[string]bool // search type -> supported params
}

type lastSeen struct {
	URL  string    `json:"url"`
	Date time.Time `json:"date"`
}

// State is where the client keeps values across restarts (the store).
type State interface {
	State(ctx context.Context, key string) (string, error)
	SetState(ctx context.Context, key, value string) error
}

func (c *Client) key(ix Indexer) string {
	if ix.NoKey || c.Key == nil {
		return ""
	}
	return c.Key(ix.Name)
}

// do sends one Newznab request to ix after its gate allows it, and records
// it. The body is returned once it is not a Newznab error document.
func (c *Client) do(ctx context.Context, ix Indexer, kind string, auto bool, params url.Values) (body []byte, err error) {
	if err := c.allow(ctx, ix, kind, auto); err != nil {
		return nil, err
	}
	g := c.gate(ctx, ix.Name)
	if err := c.wait(ctx, ix, g); err != nil {
		return nil, err
	}
	start := c.now()
	defer func() {
		g.last = c.now()
		g.mu.Unlock()
		c.record(ctx, ix, kind, start, err)
	}()
	key := c.key(ix)
	if key != "" {
		params.Set("apikey", key)
	}
	u := ix.URL + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, redact.Err(err, key)
	}
	req.Header.Set("User-Agent", c.UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ix.Title, redact.Err(err, key))
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ix.Title, redact.Err(err, key))
	}
	if code, desc, ok := newznabErrorDoc(body); ok {
		return nil, newznabFailure(code, desc).wrap(ix.Title)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusFailure(resp, fmt.Errorf("%s: %s", ix.Title, resp.Status))
	}
	return body, nil
}

// Indexers lists the configured indexers.
func (c *Client) Indexers() []Indexer {
	if c.List == nil {
		return nil
	}
	return c.List()
}

// ByTitle finds a configured indexer by the title its releases carry.
func (c *Client) ByTitle(title string) (Indexer, bool) {
	for _, ix := range c.Indexers() {
		if strings.EqualFold(ix.Title, title) {
			return ix, true
		}
	}
	return Indexer{}, false
}

func (c *Client) capabilities(ctx context.Context, ix Indexer) (capsEntry, error) {
	c.mu.Lock()
	e, ok := c.caps[ix.Name]
	c.mu.Unlock()
	if ok && e.url == ix.URL && time.Since(e.at) < capsTTL {
		return e, nil
	}
	body, err := c.do(ctx, ix, KindCaps, false, url.Values{"t": {"caps"}})
	if err != nil {
		return capsEntry{}, err
	}
	var doc struct {
		Searching struct {
			Search      capsParams `xml:"search"`
			TvSearch    capsParams `xml:"tv-search"`
			MovieSearch capsParams `xml:"movie-search"`
		} `xml:"searching"`
		Categories []struct {
			ID     int `xml:"id,attr"`
			Subcat []struct {
				ID int `xml:"id,attr"`
			} `xml:"subcat"`
		} `xml:"categories>category"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return capsEntry{}, fmt.Errorf("%s caps: %w", ix.Title, err)
	}
	e = capsEntry{at: time.Now(), url: ix.URL, categories: map[int]bool{},
		basic: doc.Searching.Search.on(), tvSearch: doc.Searching.TvSearch.on(), movieSearch: doc.Searching.MovieSearch.on()}
	e.params = map[string]map[string]bool{"search": doc.Searching.Search.supported("q"),
		"tvsearch": doc.Searching.TvSearch.supported("q,rid,season,ep"), "movie": doc.Searching.MovieSearch.supported("q,imdbid")}
	for _, cat := range doc.Categories {
		e.categories[cat.ID] = true
		for _, s := range cat.Subcat {
			e.categories[s.ID] = true
		}
	}
	c.mu.Lock()
	if c.caps == nil {
		c.caps = map[string]capsEntry{}
	}
	c.caps[ix.Name] = e
	c.mu.Unlock()
	return e, nil
}

type capsParams struct {
	Available string  `xml:"available,attr"`
	Params    *string `xml:"supportedParams,attr"`
}

func (p capsParams) on() bool { return p.Available == "yes" }

// supported lists the parameters of a search type (NewznabCapabilitiesProvider:
// upstream defaults when the indexer does not say, nil when unavailable).
func (p capsParams) supported(def string) map[string]bool {
	if !p.on() {
		return nil
	}
	if p.Params != nil {
		def = *p.Params
	}
	out := map[string]bool{}
	for _, s := range strings.Split(def, ",") {
		out[strings.TrimSpace(s)] = true
	}
	return out
}

func supported(e capsEntry, cats []int) []int {
	var out []int
	for _, c := range cats {
		if e.categories[c] {
			out = append(out, c)
		}
	}
	return out
}

// Recent fetches an indexer's newest series, anime and movie releases in
// one feed, paging back until the previous sync's newest release
// (HttpIndexerBase.FetchReleases with isRecent; one request for all kinds
// where the apps make one per kind). Without a previous sync only the
// first page is read. gap reports that the previous release was not reached.
func (c *Client) Recent(ctx context.Context, ix Indexer) (releases []Release, gap bool, err error) {
	if err := c.allow(ctx, ix, KindRSS, false); err != nil {
		return nil, false, err
	}
	start := c.now()
	defer func() {
		if err == nil {
			c.noteRSS(ctx, ix, len(releases), start)
		}
	}()
	e, err := c.capabilities(ctx, ix)
	if err != nil {
		return nil, false, err
	}
	cats := rssCategories(e, ix)
	if len(cats) == 0 || !e.basic {
		return nil, false, nil
	}
	params := url.Values{"t": {"search"}, "extended": {"1"}, "cat": {joinInts(cats)}}
	key := ix.Name
	c.mu.Lock()
	prev, hasPrev := c.last[key]
	c.mu.Unlock()
	if !hasPrev && c.State != nil {
		if v, err := c.State.State(ctx, "rss/"+key); err == nil && v != "" {
			hasPrev = json.Unmarshal([]byte(v), &prev) == nil
		}
	}

	full := false
	for n := 0; n < maxPages; n++ {
		params.Set("offset", strconv.Itoa(n*pageSize))
		params.Set("limit", strconv.Itoa(pageSize))
		body, err := c.do(ctx, ix, KindRSS, false, params)
		if err != nil {
			if n > 0 && IsSkipped(err) { // limited while paging: keep what was read
				break
			}
			return nil, false, err
		}
		page, err := ParseFeed(body)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", ix.Title, err)
		}
		for i := range page {
			page[i].Indexer, page[i].Priority = ix.Title, ix.Priority
			page[i].hideKey(c.key(ix))
		}
		releases = append(releases, page...)
		if len(page) == 0 || !hasPrev {
			full = true
			break
		}
		oldest := slices.MinFunc(page, func(a, b Release) int { return a.PublishDate.Compare(b.PublishDate) })
		if oldest.PublishDate.Before(prev.Date) || slices.ContainsFunc(page, func(r Release) bool { return r.DownloadURL == prev.URL }) {
			full = true
			break
		}
		if len(releases) >= maxResults && oldest.PublishDate.Before(time.Now().Add(-24*time.Hour)) {
			break
		}
		if len(page) < pageSize {
			break
		}
	}
	if len(releases) > 0 {
		newest := slices.MaxFunc(releases, func(a, b Release) int { return a.PublishDate.Compare(b.PublishDate) })
		c.mu.Lock()
		if c.last == nil {
			c.last = map[string]lastSeen{}
		}
		seen := lastSeen{newest.DownloadURL, newest.PublishDate}
		c.last[key] = seen
		c.mu.Unlock()
		if c.State != nil {
			b, _ := json.Marshal(seen)
			if err := c.State.SetState(ctx, "rss/"+key, string(b)); err != nil {
				slog.Warn("rss position not saved", "indexer", ix.Title, "err", err)
			}
		}
	}
	return releases, hasPrev && !full, nil
}

// KindOf is the library kind a release's categories put it in: movie,
// series (anime included), or "" when they say neither.
func KindOf(r Release) string {
	for _, c := range r.Categories {
		switch {
		case c >= 2000 && c < 3000:
			return "movie"
		case c >= 5000 && c < 6000:
			return "series"
		}
	}
	return ""
}

func joinInts(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(slices.Compact(s), ",")
}
