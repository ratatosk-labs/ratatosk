package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func capsWith(search, tv, movie string) capsEntry {
	e := capsEntry{categories: map[int]bool{2000: true, 5000: true, 5040: true, 5070: true}, params: map[string]map[string]bool{}}
	for k, v := range map[string]string{"search": search, "tvsearch": tv, "movie": movie} {
		if v == "-" {
			continue
		}
		p := capsParams{Available: "yes", Params: &v}
		e.params[k] = p.supported("")
	}
	return e
}

func render(tiers [][]request) string {
	var out []string
	for _, tier := range tiers {
		var reqs []string
		for _, r := range tier {
			p := with(r.params, vals("t", r.t, "cat", joinInts(r.cats)))
			reqs = append(reqs, p.Encode())
		}
		out = append(out, strings.Join(reqs, " | "))
	}
	return strings.Join(out, " || ")
}

func TestSearchRequests(t *testing.T) {
	full := capsWith("q", "q,season,ep,tvdbid,imdbid", "q,imdbid,tmdbid")
	for _, c := range []struct {
		name string
		caps capsEntry
		q    Query
		want string
	}{
		{"episode", full, Query{Type: "episode", TvdbID: 81189, Season: 1, Episode: 2, Titles: []string{"The Show: Origins"}},
			"cat=5000%2C5040&ep=2&season=1&t=tvsearch&tvdbid=81189 || cat=5000%2C5040&ep=2&q=Show+Origins&season=1&t=tvsearch"},
		{"specials season 00", full, Query{Type: "season", TvdbID: 1, Season: 0},
			"cat=5000%2C5040&season=00&t=tvsearch&tvdbid=1 || "},
		{"season title alias", full, Query{Type: "season", TvdbID: 1, Season: 2, Titles: []string{"Show S2"}, TitleOnly: true},
			"cat=5000%2C5040&q=Show+S2&season=2&t=tvsearch"},
		{"daily", full, Query{Type: "daily", TvdbID: 1, AirDate: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)},
			"cat=5000%2C5040&ep=03%2F04&season=2026&t=tvsearch&tvdbid=1 || "},
		{"anime", full, Query{Type: "anime", Anime: true, TvdbID: 1, Absolute: 7, Titles: []string{"Kaiju No. 8"}},
			"cat=5070&q=07&t=tvsearch&tvdbid=1 | cat=5070&q=Kaiju+No+8+07&t=search"},
		// Anime standard format search is always on (owner decision; Prowlarr syncs it on).
		{"anime standard format", full, Query{Type: "anime", Anime: true, TvdbID: 1, Season: 1, Episode: 7, Absolute: 7, Titles: []string{"Kaiju No. 8"}},
			"cat=5070&q=07&t=tvsearch&tvdbid=1 | cat=5070&ep=7&season=1&t=tvsearch&tvdbid=1 | cat=5070&q=Kaiju+No+8+07&t=search | cat=5070&ep=7&q=Kaiju+No+8&season=1&t=tvsearch"},
		{"anime standard format needs season and ep", capsWith("q", "q,tvdbid", "-"), Query{Type: "anime", Anime: true, TvdbID: 1, Season: 1, Episode: 7, Absolute: 7, Titles: []string{"Kaiju No. 8"}},
			"cat=5070&q=07&t=tvsearch&tvdbid=1 | cat=5070&q=Kaiju+No+8+07&t=search"},
		{"anime season", full, Query{Type: "animeSeason", Anime: true, TvdbID: 1, Season: 2,
			Titles: []string{"Kaiju", "Kaiju Season 2"}, SeasonTitles: []string{"Kaiju Season 2"}},
			"cat=5070&season=2&t=tvsearch&tvdbid=1 | cat=5070&q=Kaiju&season=2&t=tvsearch | cat=5070&q=Kaiju+Season+2&t=search"},
		{"no tv search", capsWith("q", "-", "-"), Query{Type: "episode", TvdbID: 1, Season: 1, Episode: 1}, ""},
		{"title search param", capsWith("q", "title,season,ep", "-"), Query{Type: "episode", Season: 1, Episode: 1, Titles: []string{"Mr. Show"}},
			" || cat=5000%2C5040&ep=1&season=1&t=tvsearch&title=Mr.+Show"},
		{"movie", full, Query{Type: "movie", TmdbID: 603, ImdbID: "tt0133093", Year: 1999, Titles: []string{"The Matrix"}},
			"cat=2000&t=movie&tmdbid=603 || cat=2000&q=Matrix+1999&t=search"},
		{"movie imdb", capsWith("-", "-", "q,imdbid"), Query{Type: "movie", TmdbID: 603, ImdbID: "tt0133093", Year: 1999},
			"cat=2000&imdbid=0133093&t=movie"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := render(requests(c.caps, c.q)); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestCleanSceneTitle(t *testing.T) {
	for in, want := range map[string]string{
		"The Office (US)":          "Office+US",
		"Marvel's Agents & Shield": "Marvels+Agents+Shield",
		"Pokémon":                  "Pokemon",
		"Mr. Robot":                "Mr+Robot",
	} {
		if got := CleanSceneTitle(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSearchTiers(t *testing.T) {
	var seen []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("t") == "caps" {
			w.Write([]byte(caps))
			return
		}
		seen = append(seen, q)
		if q.Get("q") != "" {
			w.Write([]byte(feed(item(1, time.Now()))))
			return
		}
		w.Write([]byte(feed()))
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), Key: func(string) string { return "k" }}
	rs, err := c.Search(context.Background(), Indexer{Name: "ix", Title: "ix", URL: srv.URL + "/api"}, Query{Type: "episode", TvdbID: 5, Season: 1, Episode: 1, Titles: []string{"Show"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0].Get("tvdbid") != "5" || seen[1].Get("q") != "Show" || len(rs) != 1 || rs[0].Indexer != "ix" {
		t.Errorf("requests %v releases %+v", seen, rs)
	}
}
