package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
)

// two indexers on the fake server: /1 for every library, /2 for the given ones
func limitedIndexers(s *indexer.Client, url string, libs ...string) {
	s.List = func() []indexer.Indexer {
		return []indexer.Indexer{
			{Name: "all", Title: "all", Priority: 25, URL: url + "/1/api", Limits: indexer.Limits{Window: 24 * time.Hour}},
			{Name: "some", Title: "some", Priority: 25, URL: url + "/2/api", Limits: indexer.Limits{Window: 24 * time.Hour}, Libraries: libs},
		}
	}
}

// A search asks only the indexers for the item's library.
func TestSearchSkipsOtherLibraries(t *testing.T) {
	ctx := context.Background()
	s, _, queries, _ := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	srvURL := strings.TrimSuffix(s.Indexer.Indexers()[0].URL, "/1/api")
	for _, c := range []struct {
		libs []string
		want string
	}{
		{[]string{"movie"}, "/1"},
		{[]string{"anime"}, "/1"},
		{[]string{"series", "movie"}, "/1,/2"},
		{nil, "/1,/2"},
	} {
		limitedIndexers(s.Indexer, srvURL, c.libs...)
		*queries = nil
		if _, err := s.Automatic(ctx, Target{ItemID: 1, EpisodeID: 1}, library.Actor{ID: "admin"}); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		var asked []string
		for _, q := range *queries {
			if p := q[:2]; !seen[p] {
				seen[p] = true
				asked = append(asked, p)
			}
		}
		if got := strings.Join(sortStrings(asked), ","); got != c.want {
			t.Errorf("%v: asked %s, want %s", c.libs, got, c.want)
		}
		s.cache = nil
	}
}

// RSS releases from an indexer that is not for the item's library are not grabbed.
func TestRSSSkipsOtherLibraries(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		libs  []string
		grabs int
	}{
		{[]string{"movie"}, 0},
		{[]string{"anime"}, 0},
		{[]string{"series"}, 1},
	} {
		t.Run(fmt.Sprint(c.libs), func(t *testing.T) {
			job, st := rssSetup(t)
			ix := job.Indexer.Indexers()[0]
			ix.Libraries = c.libs
			job.Indexer.List = func() []indexer.Indexer { return []indexer.Indexer{ix} }
			if err := job.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if grabs, _ := st.Q.ListDownloadsSince(ctx, ""); len(grabs) != c.grabs {
				t.Errorf("%d grabs, want %d", len(grabs), c.grabs)
			}
		})
	}
}

func sortStrings(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

// An indexer's mode decides which searches ask it: automatic searches the
// automatic ones (both, automatic), interactive searches the interactive ones.
func TestSearchIndexerMode(t *testing.T) {
	ctx := context.Background()
	s, _, queries, _ := searchSetup(t, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	srvURL := strings.TrimSuffix(s.Indexer.Indexers()[0].URL, "/1/api")
	asked := func() string {
		seen := map[string]bool{}
		var out []string
		for _, q := range *queries {
			if p := q[:2]; !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
		*queries, s.cache = nil, nil
		return strings.Join(sortStrings(out), ",")
	}
	for _, c := range []struct{ mode, auto, inter string }{
		{"", "/1,/2", "/1,/2"},
		{"both", "/1,/2", "/1,/2"},
		{"automatic", "/1,/2", "/1"},
		{"interactive", "/1", "/1,/2"},
	} {
		limitedIndexers(s.Indexer, srvURL)
		ixs := s.Indexer.Indexers()
		ixs[1].Mode = c.mode
		s.Indexer.List = func() []indexer.Indexer { return ixs }
		interactive(t, s, true)
		if got := asked(); got != c.inter {
			t.Errorf("%q: interactive search asked %s, want %s", c.mode, got, c.inter)
		}
		if _, err := s.Automatic(ctx, Target{ItemID: 1, EpisodeID: 1}, library.Actor{ID: "admin"}); err != nil {
			t.Fatal(err)
		}
		if got := asked(); got != c.auto {
			t.Errorf("%q: automatic search asked %s, want %s", c.mode, got, c.auto)
		}
		if _, err := s.Store.DB.ExecContext(ctx, "DELETE FROM downloads"); err != nil {
			t.Fatal(err)
		}
	}
}

// RSS reads only the indexers for automatic searches.
func TestRSSIndexerMode(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		mode  string
		grabs int
	}{{"both", 1}, {"automatic", 1}, {"interactive", 0}} {
		t.Run(c.mode, func(t *testing.T) {
			job, st := rssSetup(t)
			ix := job.Indexer.Indexers()[0]
			ix.Mode = c.mode
			job.Indexer.List = func() []indexer.Indexer { return []indexer.Indexer{ix} }
			if err := job.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if grabs, _ := st.Q.ListDownloadsSince(ctx, ""); len(grabs) != c.grabs {
				t.Errorf("%d grabs, want %d", len(grabs), c.grabs)
			}
		})
	}
}
