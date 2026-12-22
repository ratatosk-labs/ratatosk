package indexer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const caps = `<?xml version="1.0" encoding="UTF-8"?>
<caps><searching><search available="yes" supportedParams="q"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/>
<movie-search available="yes" supportedParams="q,imdbid"/></searching>
<categories><category id="2000" name="Movies"><subcat id="2040" name="Movies/HD"/></category>
<category id="5000" name="TV"><subcat id="5040" name="TV/HD"/><subcat id="5070" name="TV/Anime"/></category>
<category id="100042" name="Custom"/></categories></caps>`

func item(n int, at time.Time) string {
	return fmt.Sprintf(`<item><title>Show.S01E%02d.1080p.WEB-DL-GRP</title><guid>g%d</guid>
<link>http://x/%d</link><comments>http://x/details/%d#comments</comments><pubDate>%s</pubDate>
<enclosure url="http://prowlarr/1/download?id=%d" length="999" type="application/x-nzb"/>
<newznab:attr name="size" value="%d"/><newznab:attr name="tvdbid" value="81189"/><newznab:attr name="imdb" value="903747"/>
<newznab:attr name="haspretime" value="1"/><newznab:attr name="category" value="5040"/></item>`, n, n, n, n, at.Format(time.RFC1123Z), n, 1000+n)
}

func feed(items ...string) string {
	return `<?xml version="1.0"?><rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>` +
		strings.Join(items, "") + `</channel></rss>`
}

func TestParseFeed(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	rs, err := ParseFeed([]byte(feed(item(1, at), `<item><title></title><link>x</link></item>`)))
	if err != nil {
		t.Fatal(err)
	}
	r := rs[0]
	if len(rs) != 1 || r.Title != "Show.S01E01.1080p.WEB-DL-GRP" || r.Size != 1001 || !r.PublishDate.Equal(at) ||
		r.DownloadURL != "http://prowlarr/1/download?id=1" || r.InfoURL != "http://x/details/1" || r.TvdbID != 81189 ||
		r.ImdbID != "tt0903747" || r.IndexerFlags != FlagScene || r.GUID != "g1" {
		t.Errorf("%+v", rs)
	}
	if _, err := ParseFeed([]byte(`<error code="100" description="Incorrect user credentials"/>`)); err == nil ||
		!strings.Contains(err.Error(), "Incorrect user credentials") {
		t.Errorf("error doc: %v", err)
	}
}

func TestRecentPaging(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	var requests []string
	newest := 250 // items numbered newest first: n is now - n minutes
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path != "/api" || q.Get("apikey") != "k":
			http.NotFound(w, r)
		case q.Get("t") == "caps":
			fmt.Fprint(w, caps)
		default:
			requests = append(requests, q.Get("t")+" "+q.Get("cat")+" "+q.Get("offset"))
			var offset int
			fmt.Sscan(q.Get("offset"), &offset)
			var items []string
			for n := offset; n < offset+100 && n < newest; n++ {
				items = append(items, item(newest-n, now.Add(time.Duration(newest-n-1000)*time.Minute)))
			}
			fmt.Fprint(w, feed(items...))
		}
	}))
	defer srv.Close()
	key := func(string) string { return "k" }
	c := &Client{HTTP: srv.Client(), Key: key, UserAgent: "ratatosk/test", State: memState{}}
	ix := Indexer{Name: "main", Title: "Main", URL: srv.URL + "/api", Priority: 10}
	ctx := context.Background()
	rs, gap, err := c.Recent(ctx, ix)
	if err != nil || len(rs) != 100 || gap || rs[0].Indexer != "Main" || rs[0].Priority != 10 || KindOf(rs[0]) != "series" {
		t.Fatalf("first sync: %d %v %v", len(rs), gap, err)
	}
	// one request for every kind (SPEC M9)
	if want := "search 5000,5040,5070,2000,2040 0"; requests[0] != want {
		t.Errorf("request %q, want %q", requests[0], want)
	}
	// 150 new releases since: pages until the previous newest is seen.
	newest = 400
	requests = nil
	rs, gap, err = c.Recent(ctx, ix)
	if err != nil || len(requests) != 2 || gap || len(rs) != 200 {
		t.Errorf("second sync: %d releases, requests %v, gap %v, %v", len(rs), requests, gap, err)
	}
	// After a restart (a new client on the same state) it still pages back to
	// the previous newest, as Sonarr's stored LastRssSyncReleaseInfo does.
	c2 := &Client{HTTP: srv.Client(), Key: key, State: c.State}
	newest = 550
	requests = nil
	rs, gap, err = c2.Recent(ctx, ix)
	if err != nil || len(requests) != 2 || gap || len(rs) != 200 {
		t.Errorf("after restart: %d releases, requests %v, gap %v, %v", len(rs), requests, gap, err)
	}
	if st := c2.Statuses(ctx); len(st) != 0 {
		t.Errorf("statuses without a list: %+v", st)
	}
}

type memState map[string]string

func (m memState) State(_ context.Context, key string) (string, error) { return m[key], nil }
func (m memState) SetState(_ context.Context, key, value string) error {
	m[key] = value
	return nil
}

func TestDownloadKey(t *testing.T) {
	for in, want := range map[string]string{
		"https://indexer.example.com/api?t=get&id=1&apikey=K3y": "https://indexer.example.com/api?t=get&id=1&apikey={apikey}",
		"https://backup/getnzb/abc.nzb&i=7&r=K3y":               "https://backup/getnzb/abc.nzb&i=7&r={apikey}",
		"https://x/dl/K3y/abc":                                  "https://x/dl/{apikey}/abc",
		"https://feed/nzb/1":                                    "https://feed/nzb/1",
	} {
		if got := HideKey(in, "K3y"); got != want {
			t.Errorf("HideKey(%q) = %q, want %q", in, got, want)
		} else if back := WithKey(got, "K3y"); back != in {
			t.Errorf("WithKey(%q) = %q", got, back)
		}
	}
	if got := HideKey("https://x/kk/?apikey=k&kind=k1", "k"); got != "https://x/kk/?apikey={apikey}&kind=k1" {
		t.Errorf("key in other words: %q", got)
	}
	if got := HideKey("https://x/?apikey=a%2Fb", "a/b"); got != "https://x/?apikey={apikey}" {
		t.Errorf("escaped key: %q", got)
	}
}
