package api

import (
	"fmt"
	"strings"
	"testing"

	"ratatosk/internal/decide"
	"ratatosk/internal/indexer"
)

func TestMergedReleases(t *testing.T) {
	d := func(title, ix string, rejected bool) *decide.Decision {
		x := &decide.Decision{Release: indexer.Release{Title: title, Indexer: ix}}
		if rejected {
			x.Rejections = []decide.Rejection{{Reason: "Blocklisted"}}
		}
		return x
	}
	ds := []*decide.Decision{
		d("Show.S01E01-FLUX", "main", true), // rejected on the first indexer, accepted on the next: the accepted one is shown
		d("Show.S01E01-NTb", "main", false),
		d("show.s01e01-flux", "spare", false),
		d("Show.S01E01-FLUX", "extra", false),
		d("Show.S01E01-NTb", "main", false), // the same indexer twice: one name, so the UI lists none
	}
	out, from := merged(ds)
	var got []string
	for _, x := range out {
		got = append(got, fmt.Sprintf("%s@%s %v", x.Release.Title, x.Release.Indexer, from[x]))
	}
	if want := "show.s01e01-flux@spare [spare main extra]; Show.S01E01-NTb@main [main]"; strings.Join(got, "; ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "; "), want)
	}
}
