package indexer

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ratatosk/internal/parse"
)

// Query is one search criteria (Sonarr/Radarr IndexerSearch/Definitions).
type Query struct {
	Type                            string // episode, season, daily, dailySeason, anime, animeSeason, special, movie
	Anime                           bool   // search anime categories
	TvdbID, TmdbID                  int
	ImdbID                          string
	Season, Episode, Absolute, Year int
	AirDate                         time.Time
	Titles                          []string // scene titles, the item's title included
	SeasonTitles                    []string // animeSeason: aliases that name the season
	Queries                         []string // special: "<title> <episode title>"
	TitleOnly                       bool     // SearchMode.SearchTitle (a season title alias)
}

// Library is the library searched: movie, anime or series.
func (q Query) Library() string {
	switch {
	case q.Type == "movie":
		return "movie"
	case q.Anime:
		return "anime"
	}
	return "series"
}

var (
	specialChars = regexp.MustCompile("['.`´‘’]")
	nonWord      = regexp.MustCompile(`[^\p{L}\p{N}_]`)
	beginningThe = regexp.MustCompile(`(?i)^the\s`)
	plusRun      = regexp.MustCompile(`\+{2,}`)
)

// CleanSceneTitle is SearchCriteriaBase.GetCleanSceneTitle.
func CleanSceneTitle(title string) string {
	s := beginningThe.ReplaceAllString(title, "")
	s = strings.ReplaceAll(s, " & ", " ")
	s = specialChars.ReplaceAllString(s, "")
	s = nonWord.ReplaceAllString(s, "+")
	s = plusRun.ReplaceAllString(s, "+")
	s = parse.RemoveAccent(s)
	return strings.Trim(s, "+ ")
}

// newznabify is NewsnabifyTitle: '+' separators become spaces.
func newznabify(s string) string { return strings.ReplaceAll(s, "+", " ") }

func seasonParam(n int) string {
	if n == 0 {
		return "00"
	}
	return strconv.Itoa(n)
}

func cleanTitles(ts []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range ts {
		c := CleanSceneTitle(t)
		if c != "" && !seen[strings.ToLower(c)] {
			seen[strings.ToLower(c)] = true
			out = append(out, c)
		}
	}
	return out
}

// request is one paged search: type, categories and parameters.
type request struct {
	t      string
	cats   []int
	params url.Values
}

func vals(kv ...string) url.Values {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func with(a, b url.Values) url.Values {
	out := url.Values{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// requests ports NewznabRequestGenerator.GetSearchRequests: tiers of
// requests, the next tier only used when the previous found nothing.
func requests(e capsEntry, q Query) [][]request {
	tv, basic, movie := e.params["tvsearch"], e.params["search"], e.params["movie"]
	seriesCats, animeCats := supported(e, SeriesCategories), supported(e, AnimeCategories)
	cats := seriesCats
	if q.Anime {
		cats = animeCats
	}
	tvText := tv["q"] || tv["title"]
	idSearch := tv["tvdbid"] || tv["imdbid"] || tv["rid"] || tv["tvmazeid"] || tv["tmdbid"]
	idReq := func(cats []int, extra url.Values) []request {
		var id url.Values
		switch {
		case tv["tvdbid"] && q.TvdbID > 0:
			id = vals("tvdbid", strconv.Itoa(q.TvdbID))
		case tv["imdbid"] && q.ImdbID != "":
			id = vals("imdbid", q.ImdbID)
		case tv["tmdbid"] && q.TmdbID > 0:
			id = vals("tmdbid", strconv.Itoa(q.TmdbID))
		default:
			return nil
		}
		return []request{{"tvsearch", cats, with(id, extra)}}
	}
	titleReq := func(extra url.Values) []request {
		var out []request
		switch {
		case tv["title"]:
			for _, t := range q.Titles {
				out = append(out, request{"tvsearch", seriesCats, with(vals("title", t), extra)})
			}
		case tv["q"]:
			for _, t := range cleanTitles(q.Titles) {
				out = append(out, request{"tvsearch", seriesCats, with(vals("q", newznabify(t)), extra)})
			}
		}
		return out
	}
	// Standard and daily: ID tier, then titles (SearchMode.Default).
	tiered := func(extra url.Values, needEp bool) [][]request {
		if tv == nil || !tv["season"] || (needEp && !tv["ep"]) || (!tvText && !idSearch) {
			return nil
		}
		if q.TitleOnly {
			return [][]request{titleReq(extra)}
		}
		return [][]request{idReq(cats, extra), titleReq(extra)}
	}
	switch q.Type {
	case "episode":
		return tiered(vals("season", seasonParam(q.Season), "ep", strconv.Itoa(q.Episode)), true)
	case "season":
		return tiered(vals("season", seasonParam(q.Season)), false)
	case "daily":
		return tiered(vals("season", q.AirDate.Format("2006"), "ep", q.AirDate.Format("01/02")), true)
	case "dailySeason":
		return tiered(vals("season", strconv.Itoa(q.Year)), true)
	case "anime":
		if basic == nil || !basic["q"] {
			return nil
		}
		abs := fmt.Sprintf("%02d", q.Absolute)
		// AnimeStandardFormatSearch, always on: also by season and episode.
		std := q.Season > 0 && q.Episode > 0 && tv["season"] && tv["ep"]
		se := vals("season", seasonParam(q.Season), "ep", strconv.Itoa(q.Episode))
		reqs := idReq(animeCats, vals("q", abs))
		if std {
			reqs = append(reqs, idReq(animeCats, se)...)
		}
		for _, t := range cleanTitles(q.Titles) {
			reqs = append(reqs, request{"search", animeCats, vals("q", newznabify(t)+" "+abs)})
			if std {
				reqs = append(reqs, request{"tvsearch", animeCats, with(vals("q", newznabify(t)), se)})
			}
		}
		return [][]request{reqs}
	case "animeSeason":
		if basic == nil || !basic["q"] || q.Season <= 0 {
			return nil
		}
		season := map[string]bool{}
		for _, t := range cleanTitles(q.SeasonTitles) {
			season[strings.ToLower(t)] = true
		}
		sn := vals("season", seasonParam(q.Season))
		reqs := idReq(animeCats, sn) // AnimeStandardFormatSearch, as above
		for _, t := range cleanTitles(q.Titles) {
			if season[strings.ToLower(t)] { // a season alias names the season itself
				reqs = append(reqs, request{"search", animeCats, vals("q", newznabify(t))})
			} else {
				reqs = append(reqs, request{"tvsearch", animeCats, with(vals("q", newznabify(t)), sn)})
			}
		}
		return [][]request{reqs}
	case "special":
		if basic == nil || !basic["q"] {
			return nil
		}
		var reqs []request
		for _, t := range q.Queries {
			reqs = append(reqs, request{"search", cats, vals("q", strings.ReplaceAll(t, "+", " "))})
		}
		return [][]request{reqs}
	case "movie":
		mcats := supported(e, MovieCategories)
		var first []request
		switch {
		case movie["tmdbid"] && q.TmdbID > 0:
			first = []request{{"movie", mcats, vals("tmdbid", strconv.Itoa(q.TmdbID))}}
		case movie["imdbid"] && q.ImdbID != "":
			first = []request{{"movie", mcats, vals("imdbid", strings.TrimPrefix(q.ImdbID, "tt"))}}
		}
		tiers := [][]request{first}
		if basic["q"] && q.Year > 0 {
			var second []request
			for _, t := range cleanTitles(q.Titles) {
				second = append(second, request{"search", mcats, vals("q", newznabify(t)+" "+strconv.Itoa(q.Year))})
			}
			tiers = append(tiers, second)
		}
		return tiers
	}
	return nil
}

// Search runs a query against one indexer (HttpIndexerBase.FetchReleases):
// tier by tier until one finds releases, each request paged while pages are
// full, up to 1000 results per request. auto: an automatic search, which
// leaves the queries RSS needs.
func (c *Client) Search(ctx context.Context, ix Indexer, q Query, auto bool) ([]Release, error) {
	if err := c.allow(ctx, ix, KindSearch, auto); err != nil {
		return nil, err
	}
	e, err := c.capabilities(ctx, ix)
	if err != nil {
		return nil, err
	}
	var out []Release
	for _, tier := range requests(e, q) {
		for _, r := range tier {
			if len(r.cats) == 0 {
				continue
			}
			var got []Release
			for n := 0; n < maxPages; n++ {
				p := with(r.params, vals("t", r.t, "cat", joinInts(r.cats), "extended", "1",
					"offset", strconv.Itoa(n*pageSize), "limit", strconv.Itoa(pageSize)))
				body, err := c.do(ctx, ix, KindSearch, auto, p)
				if err != nil {
					return out, err
				}
				page, err := ParseFeed(body)
				if err != nil {
					return out, fmt.Errorf("%s: %w", ix.Title, err)
				}
				for i := range page {
					page[i].Indexer, page[i].Priority = ix.Title, ix.Priority
					page[i].hideKey(c.key(ix))
				}
				got = append(got, page...)
				if len(got) >= maxResults || len(page) < pageSize {
					break
				}
			}
			out = append(out, got...)
		}
		if len(out) > 0 {
			break
		}
	}
	return out, nil
}

// Cost is how many queries a search of q on ix takes: min when its first
// tier finds releases on one page each, max when every tier runs. Unknown
// caps: 0, 0.
func (c *Client) Cost(ctx context.Context, ix Indexer, q Query) (min, max int) {
	e, err := c.capabilities(ctx, ix)
	if err != nil {
		return 0, 0
	}
	for i, tier := range requests(e, q) {
		n := 0
		for _, r := range tier {
			if len(r.cats) > 0 {
				n++
			}
		}
		if i == 0 || min == 0 {
			min = n
		}
		max += n
	}
	return min, max
}

// QueriesLeft is how many queries ix may still make in its window, or -1
// without a query limit.
func (c *Client) QueriesLeft(ctx context.Context, ix Indexer) int {
	if ix.Limits.Queries == 0 {
		return -1
	}
	n, _ := c.count(ctx, ix, queryKinds)
	return max(ix.Limits.Queries-n, 0)
}
