package library

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/store/db"
)

// A TMDB series has TheTVDB's numbers when every regular episode XEM lists
// exists with the same season, episode and absolute number (SPEC M11).
func TestTvdbNumbering(t *testing.T) {
	ep := func(season, number, abs int) db.Episode {
		return db.Episode{Season: int64(season), Number: int64(number), Absolute: sql.NullInt64{Int64: int64(abs), Valid: abs > 0}}
	}
	tmdb := []db.Episode{ep(0, 1, 0), ep(1, 1, 1), ep(1, 2, 2), ep(2, 1, 3), ep(2, 2, 4), ep(2, 3, 5)}
	x := func(season, episode, abs int) metadata.XemNumber {
		return metadata.XemNumber{Season: season, Episode: episode, Absolute: abs}
	}
	for _, tt := range []struct {
		name string
		xem  []metadata.XemNumber
		want bool
	}{
		{"same", []metadata.XemNumber{x(1, 1, 1), x(1, 2, 2), x(2, 1, 3), x(2, 2, 4)}, true}, // XEM may lag behind
		{"specials left out", []metadata.XemNumber{x(0, 5, 0), x(1, 1, 1), x(1, 2, 2)}, true},
		{"TVDB has a season TMDB folds in", []metadata.XemNumber{x(1, 1, 1), x(1, 2, 2), x(2, 1, 3), x(3, 1, 4)}, false},
		{"absolute numbers differ", []metadata.XemNumber{x(1, 1, 1), x(1, 2, 2), x(2, 1, 4)}, false},
		{"nothing to compare", []metadata.XemNumber{x(0, 1, 0)}, false},
	} {
		if got := TvdbNumbering(tmdb, tt.xem); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}

// An episode group lacks the aired episodes of TMDB's own order it does not
// list, matched by TMDB episode id; specials it lists count, unaired ones do not.
func TestGroupMissing(t *testing.T) {
	e := func(id, season, number int, aired string) metadata.Episode {
		return metadata.Episode{TmdbID: id, Season: season, Number: number, AirDate: aired}
	}
	own := []metadata.Episode{e(1, 1, 1, "2026-01-01"), e(2, 1, 2, "2026-01-08"), e(3, 1, 3, "2026-01-15"),
		e(4, 1, 4, "2026-12-30"), e(9, 0, 1, "2026-02-01")}
	group := []metadata.Episode{e(1, 1, 1, ""), e(2, 0, 1, "")} // id 2 as a special
	got := GroupMissing(own, group, "2026-12-21")
	if len(got) != 1 || got[0] != (MissingEpisode{1, 3, "", "2026-01-15"}) {
		t.Errorf("missing %+v", got)
	}
}

// The suggested order: TMDB's own when it passes, else the passing group
// closest to XEM's episode count, then one named after TheTVDB.
func TestPickOrder(t *testing.T) {
	own := OrderCandidate{Name: "TMDB's own", Regular: 87}
	for _, tt := range []struct {
		name  string
		cands []OrderCandidate
		want  string
		ok    bool
	}{
		{"none", []OrderCandidate{own, {Group: "a", Name: "Arcs", Regular: 89}}, "", false},
		{"own first", []OrderCandidate{{Name: "TMDB's own", Regular: 69, Pass: true}, {Group: "a", Name: "Disney+", Regular: 71, Pass: true}}, "", true},
		{"closest count", []OrderCandidate{own, {Group: "a", Name: "Seasons + OVAs", Regular: 97, Pass: true}, {Group: "b", Name: "Seasons", Regular: 89, Pass: true}}, "b", true},
		{"tvdb name", []OrderCandidate{own, {Group: "a", Name: "Seasons", Regular: 89, Pass: true}, {Group: "b", Name: "TVDB Order", Regular: 89, Pass: true}}, "b", true},
		{"listing order", []OrderCandidate{own, {Group: "a", Name: "Seasons", Regular: 89, Pass: true}, {Group: "b", Name: "Production", Regular: 89, Pass: true}}, "a", true},
	} {
		got, ok := PickOrder(tt.cands, 89)
		if ok != tt.ok || got.Group != tt.want {
			t.Errorf("%s: %+v %v", tt.name, got, ok)
		}
	}
}

// groupTMDB serves one series in TMDB's own order and in episode groups.
type groupTMDB struct {
	own    []metadata.Episode
	groups []metadata.EpisodeGroup
	eps    map[string][]metadata.Episode
}

func (f groupTMDB) Series(_ context.Context, id int, group string) (*metadata.Series, error) {
	eps := f.own
	if group != "" {
		var ok bool
		if eps, ok = f.eps[group]; !ok {
			return nil, metadata.ErrNotFound
		}
	}
	s := &metadata.Series{TmdbID: id, TvdbID: 50, Title: "Split", SortTitle: "split"}
	abs := 0
	for _, e := range eps {
		if e.Season > 0 {
			abs++
			e.Absolute = abs
		}
		s.Episodes = append(s.Episodes, e)
		if !slices.Contains(s.Seasons, e.Season) {
			s.Seasons = append(s.Seasons, e.Season)
		}
	}
	return s, nil
}
func (f groupTMDB) SearchSeries(context.Context, string) ([]metadata.Series, error) { return nil, nil }
func (f groupTMDB) EpisodeGroups(context.Context, int) ([]metadata.EpisodeGroup, error) {
	return f.groups, nil
}
func (f groupTMDB) FindByTvdb(context.Context, int) (int, error) { return 500, nil }

type fakeXem []metadata.XemNumber

func (x fakeXem) XemShows(context.Context) (map[int]bool, error) { return map[int]bool{50: true}, nil }
func (x fakeXem) XemMappings(context.Context, int) ([]metadata.XemMapping, error) {
	return nil, nil
}
func (x fakeXem) XemTvdbNumbers(context.Context, int) ([]metadata.XemNumber, error) { return x, nil }

// A series on TMDB's own order that XEM numbers otherwise is offered the group
// XEM confirms, never one that lacks aired episodes; a group that lacks them
// is flagged.
func TestOrderCheck(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newService(t)
	s.Now = func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	e := func(id, season, number int, aired string) metadata.Episode {
		return metadata.Episode{TmdbID: id, Season: season, Number: number, AirDate: aired, Title: fmt.Sprint("Episode ", id)}
	}
	s.TMDB = groupTMDB{
		// TMDB folds the second cour into season 1; episode 5 has not aired
		own:    []metadata.Episode{e(1, 1, 1, "2026-01-01"), e(2, 1, 2, "2026-01-08"), e(3, 1, 3, "2026-07-01"), e(4, 1, 4, "2026-07-08"), e(5, 1, 5, "2027-01-01")},
		groups: []metadata.EpisodeGroup{{ID: "old", Name: "TVDB Order"}, {ID: "seasons", Name: "Seasons"}},
		eps: map[string][]metadata.Episode{
			"old":     {e(1, 1, 1, ""), e(2, 1, 2, ""), e(3, 2, 1, "")}, // nobody added episode 4
			"seasons": {e(1, 1, 1, ""), e(2, 1, 2, ""), e(3, 2, 1, ""), e(4, 2, 2, "")},
		},
	}
	x := func(season, episode, abs int) metadata.XemNumber {
		return metadata.XemNumber{Season: season, Episode: episode, Absolute: abs}
	}
	s.Xem = fakeXem{x(1, 1, 1), x(1, 2, 2), x(2, 1, 3)} // XEM lags too

	id, err := s.AddSeries(ctx, admin, SeriesRef{Provider: TMDB, ID: 500}, SeriesOptions{Type: "anime", Profile: "hd", Path: "/anime/Split", Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		it, _ := s.Store.Q.GetItem(ctx, id)
		if it.OrderCheck != want {
			t.Errorf("order check %s, want %s", it.OrderCheck, want)
		}
	}
	check(`{"suggest":{"group":"seasons","name":"Seasons"}}`)

	if _, err := s.ChangeSource(ctx, admin, id, SeriesRef{Provider: TMDB, ID: 500, Group: "old"}, false); err != nil {
		t.Fatal(err)
	}
	check(`{"group":"TVDB Order","missing":[{"season":1,"number":4,"title":"Episode 4","airDate":"2026-07-08"}]}`)

	if _, err := s.ChangeSource(ctx, admin, id, SeriesRef{Provider: TMDB, ID: 500, Group: "seasons"}, false); err != nil {
		t.Fatal(err)
	}
	check(``)
}

// An order is worth suggesting only when it renumbers a regular episode, not
// when it only makes regular episodes of specials.
func TestRenumbers(t *testing.T) {
	e := func(id, season, number int) metadata.Episode {
		return metadata.Episode{TmdbID: id, Season: season, Number: number}
	}
	// Attack on Titan: TMDB keeps the Final Chapters Specials as specials, TheTVDB as S04E29-30
	own := []metadata.Episode{e(1, 4, 27), e(2, 4, 28), e(3, 0, 36), e(4, 0, 37)}
	tvdb := []metadata.Episode{e(1, 4, 27), e(2, 4, 28), e(3, 4, 29), e(4, 4, 30)}
	if Renumbers(own, tvdb) {
		t.Error("specials made regular: not a renumbering")
	}
	// split cour: TMDB's one season is two on TheTVDB
	own = []metadata.Episode{e(1, 1, 1), e(2, 1, 2), e(3, 1, 3)}
	seasons := []metadata.Episode{e(1, 1, 1), e(2, 1, 2), e(3, 2, 1)}
	if !Renumbers(own, seasons) {
		t.Error("split cour: a renumbering")
	}
}
