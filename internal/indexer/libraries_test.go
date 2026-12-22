package indexer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An indexer limited to some libraries asks RSS only for their categories;
// anime adds the TV ones, where anime is often posted too.
func TestRecentLibraries(t *testing.T) {
	var cat string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("t") == "caps" {
			fmt.Fprint(w, caps)
		} else {
			cat = q.Get("cat")
			fmt.Fprint(w, feed())
		}
	}))
	defer srv.Close()
	for _, c := range []struct {
		libs []string
		want string
	}{
		{nil, "5000,5040,5070,2000,2040"},
		{[]string{"movie"}, "2000,2040"},
		{[]string{"series"}, "5000,5040"},
		{[]string{"anime"}, "5000,5040,5070"},
		{[]string{"anime", "movie"}, "5000,5040,5070,2000,2040"},
	} {
		cl := &Client{HTTP: srv.Client(), Key: func(string) string { return "k" }, UserAgent: "ratatosk/test"}
		ix := Indexer{Name: "ix", Title: "ix", URL: srv.URL + "/api", Priority: 25, Libraries: c.libs}
		if _, _, err := cl.Recent(context.Background(), ix); err != nil {
			t.Fatal(err)
		}
		if cat != c.want {
			t.Errorf("%v: cat %q, want %q", c.libs, cat, c.want)
		}
	}
}

func TestServes(t *testing.T) {
	all, films := Indexer{}, Indexer{Libraries: []string{"movie"}}
	for _, lib := range []string{"series", "anime", "movie"} {
		if !all.Serves(lib) {
			t.Errorf("an indexer without libraries does not serve %s", lib)
		}
	}
	if films.Serves("series") || films.Serves("anime") || !films.Serves("movie") {
		t.Error("movie-only indexer")
	}
	for q, want := range map[*Query]string{{Type: "movie"}: "movie", {Type: "episode"}: "series", {Type: "anime", Anime: true}: "anime", {Type: "season", Anime: true}: "anime"} {
		if got := q.Library(); got != want {
			t.Errorf("%+v: library %q, want %q", *q, got, want)
		}
	}
}
