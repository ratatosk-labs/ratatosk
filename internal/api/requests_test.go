package api

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/store/db"
)

func TestRequestAccess(t *testing.T) {
	e := newEnv(t)
	if code := e.do("admin", "GET", "/api/requests/options", nil, nil); code != 403 {
		t.Errorf("admin on a machine route: %d", code)
	}
	for _, r := range [][2]string{{"GET", "/api/items"}, {"GET", "/api/me"}, {"POST", "/api/items"}} {
		if code := e.do("silo", r[0], r[1], map[string]any{}, nil); code != 403 {
			t.Errorf("silo %s %s: %d", r[0], r[1], code)
		}
	}
	var opts struct {
		Downloads bool
		Libraries []requestLibrary
	}
	if code := e.do("silo", "GET", "/api/requests/options", nil, &opts); code != 200 {
		t.Fatalf("options: %d", code)
	}
	if len(opts.Libraries) != 3 || opts.Libraries[0].Library != "series" || opts.Libraries[0].DefaultProfile != "hd" ||
		!slices.Equal(opts.Libraries[0].Profiles, []string{"hd", "hd2"}) || opts.Libraries[1].DefaultProfile != "anime" {
		t.Errorf("options %+v", opts)
	}
}

func (e *env) request(body map[string]any) (requestResult, int) {
	e.t.Helper()
	var res requestResult
	code := e.do("silo", "POST", "/api/requests", body, &res)
	return res, code
}

func (e *env) requestState(id int64, seasons any) requestState {
	e.t.Helper()
	var st requestState
	if code := e.do("silo", "POST", "/api/requests/status", map[string]any{"itemId": id, "seasons": seasons}, &st); code != 200 {
		e.t.Fatalf("status: %d", code)
	}
	return st
}

func TestRequestMovie(t *testing.T) {
	e := newEnv(t)
	res, code := e.request(map[string]any{"kind": "movie", "tmdbId": 603})
	if code != 200 || !res.Added || res.Library != "movie" || res.Searching {
		t.Fatalf("request %d %+v", code, res)
	}
	again, _ := e.request(map[string]any{"kind": "movie", "tmdbId": 603, "library": "auto"})
	if again.Added || again.ItemID != res.ItemID {
		t.Errorf("asking again: %+v", again)
	}
	it, _ := e.st.Q.GetItem(e.ctx, res.ItemID)
	if !it.Monitored || it.Profile != "movies" {
		t.Errorf("item %+v", it)
	}
	if hs := e.history("movie.added"); len(hs) != 1 || hs[0].Actor != "api:silo" {
		t.Errorf("history %+v", hs)
	}
	if st := e.requestState(res.ItemID, nil); st.Status != "queued" || st.NotOut != "" {
		t.Errorf("status %+v", st)
	}
	if st := e.requestState(9999, nil); st.Status != "failed" {
		t.Errorf("removed item: %+v", st)
	}
	for name, body := range map[string]map[string]any{
		"wrong library": {"kind": "movie", "tmdbId": 604, "library": "anime"},
		"wrong profile": {"kind": "movie", "tmdbId": 604, "profile": "hd"},
		"seasons":       {"kind": "movie", "tmdbId": 604, "seasons": []map[string]any{{"number": 1}}},
		"no id":         {"kind": "movie"},
	} {
		if _, code := e.request(body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
}

func TestRequestSeriesLibrary(t *testing.T) {
	e := newEnv(t)
	res, code := e.request(map[string]any{"kind": "series", "tvdbId": 77, "anime": true, "search": false})
	if code != 200 || res.Library != "anime" {
		t.Fatalf("auto anime: %d %+v", code, res)
	}
	it, _ := e.st.Q.GetItem(e.ctx, res.ItemID)
	if it.SeriesType.String != "anime" || it.Profile != "anime" {
		t.Errorf("item %+v", it)
	}
	// already there: it stays in its library, whatever the request says
	again, _ := e.request(map[string]any{"kind": "series", "tvdbId": 77, "library": "series", "profile": "hd2"})
	if again.Added || again.Library != "anime" {
		t.Errorf("again %+v", again)
	}
	if it, _ = e.st.Q.GetItem(e.ctx, res.ItemID); it.Profile != "anime" {
		t.Errorf("profile changed to %s", it.Profile)
	}

	for e.srv.unknownCount.busy.Load() {
		time.Sleep(time.Millisecond)
	}
	e.cfg.Paths.Roots.Anime = ""
	if _, code := e.request(map[string]any{"kind": "series", "tvdbId": 78, "library": "anime"}); code != 400 {
		t.Errorf("library off: %d", code)
	}
	if _, code := e.request(map[string]any{"kind": "series", "tvdbId": 78, "library": "movie"}); code != 400 {
		t.Errorf("series to movies: %d", code)
	}
}

func TestRequestSeasons(t *testing.T) {
	e := newEnv(t)
	// TheTVDB numbering (the default provider here): found by the premiere's air date
	season1 := []map[string]any{{"number": 1, "firstAirDate": "2026-11-01", "episodeCount": 3}}
	res, code := e.request(map[string]any{"kind": "series", "tvdbId": 77, "profile": "hd2", "seasons": season1})
	if code != 200 || len(res.EpisodeIDs) != 3 {
		t.Fatalf("request %d %+v", code, res)
	}
	it, _ := e.st.Q.GetItem(e.ctx, res.ItemID)
	if !it.Monitored || it.Profile != "hd2" {
		t.Errorf("item %+v", it)
	}
	seasons, _ := e.st.Q.ListSeasons(e.ctx, it.ID)
	eps, _ := e.st.Q.ListEpisodes(e.ctx, it.ID)
	for _, sn := range seasons {
		if sn.Monitored != (sn.Number == 1) {
			t.Errorf("season %d monitored %v", sn.Number, sn.Monitored)
		}
	}
	for _, ep := range eps {
		if ep.Monitored != (ep.Season == 1) {
			t.Errorf("S%dE%d monitored %v", ep.Season, ep.Number, ep.Monitored)
		}
	}
	n := len(e.history(""))
	if again, _ := e.request(map[string]any{"kind": "series", "tvdbId": 77, "seasons": season1}); again.Added || len(e.history("")) != n {
		t.Errorf("asking again changed something: %+v", again)
	}
	// season 2 has no air date: not placed, never guessed
	if _, code := e.request(map[string]any{"kind": "series", "tvdbId": 77, "seasons": []map[string]any{{"number": 2}}}); code != 400 {
		t.Errorf("season without a date: %d", code)
	}
	if st := e.requestState(it.ID, season1); st.Status != "queued" {
		t.Errorf("status %+v", st)
	}
	// every requested aired episode has a file: completed
	f, err := e.st.Q.UpsertFile(e.ctx, db.UpsertFileParams{ItemID: it.ID, RelPath: "a.mkv", Quality: "WEBDL-1080p", ParseJson: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range res.EpisodeIDs {
		e.st.Q.SetEpisodeFile(e.ctx, db.SetEpisodeFileParams{ID: id, FileID: sql.NullInt64{Int64: f, Valid: true}})
	}
	if st := e.requestState(it.ID, season1); st.Status != "completed" {
		t.Errorf("status with files %+v", st)
	}
}

// ep makes an episode airing on day (YYYY-MM-DD) for mapSeasons.
func ep(id, season, number int64, day string) db.Episode {
	return db.Episode{ID: id, Season: season, Number: number, AirDate: sql.NullString{String: day, Valid: day != ""}}
}

// TheTVDB splits what TMDB keeps as one 24-episode season in two cours.
func TestMapSeasons(t *testing.T) {
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	var eps []db.Episode
	for i := range 24 {
		season, number := int64(1), int64(i+1)
		if i >= 12 {
			season, number = 2, int64(i-11)
		}
		eps = append(eps, ep(int64(i+1), season, number, start.AddDate(0, 0, 7*i).Format("2006-01-02")))
	}
	eps = append(eps, ep(100, 0, 1, "2026-03-01"))
	ids := func(from, to int64) []int64 {
		var out []int64
		for i := from; i <= to; i++ {
			out = append(out, i)
		}
		return out
	}
	for _, c := range []struct {
		name  string
		own   bool
		want  []requestSeason
		ids   []int64
		whole []int
	}{
		{"TMDB season 1 is both cours", false, []requestSeason{{1, "2026-01-05", 24}}, ids(1, 24), []int{1, 2}},
		{"half a season", false, []requestSeason{{1, "2026-01-05", 6}}, ids(1, 6), nil},
		{"premiere a day later", false, []requestSeason{{2, "2026-03-29", 12}}, ids(13, 24), []int{2}},
		{"premiere a day earlier, opening a season", false, []requestSeason{{2, "2026-03-31", 12}}, ids(13, 24), []int{2}},
		{"specials by number", false, []requestSeason{{0, "", 0}}, []int64{100}, []int{0}},
		{"own order by number", true, []requestSeason{{2, "", 0}}, ids(13, 24), []int{2}},
		{"whole series", false, nil, ids(1, 24), []int{1, 2}},
	} {
		got, whole, err := mapSeasons(eps, c.own, c.want)
		if err != nil || !slices.Equal(got, c.ids) || !slices.Equal(whole, c.whole) {
			t.Errorf("%s: %v %v %v", c.name, got, whole, err)
		}
	}
	for name, want := range map[string][]requestSeason{
		"no date":                         {{2, "", 12}},
		"no episode on that date":         {{2, "2026-08-01", 12}},
		"a day earlier but mid-season":    {{1, "2026-01-13", 3}},
		"own order without such a season": {{5, "", 0}},
	} {
		if _, _, err := mapSeasons(eps, name == "own order without such a season", want); err == nil {
			t.Errorf("%s: matched", name)
		}
	}
}

type fakeKeys struct{ source string }

func (f *fakeKeys) APIKeys(context.Context) ([]auth.KeyInfo, error) {
	return []auth.KeyInfo{{Name: "silo", Scope: "requests", Source: f.source}}, nil
}
func (f *fakeKeys) CreateAPIKey(_ context.Context, name string) (string, error) {
	switch {
	case name != "silo":
		return "", auth.ErrKeyUnknown
	case f.source == "env":
		return "", auth.ErrKeyEnv
	}
	f.source = "ui"
	return "rtk_new", nil
}
func (f *fakeKeys) RemoveAPIKey(_ context.Context, name string) error {
	if f.source == "env" {
		return auth.ErrKeyEnv
	}
	f.source = ""
	return nil
}

func TestAPIKeyRoutes(t *testing.T) {
	e := newEnv(t)
	keys := &fakeKeys{}
	e.srv.APIKeys = keys
	mux := http.NewServeMux()
	e.srv.Routes(mux)
	e.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := map[string]auth.Role{"admin": auth.Admin, "viewer": auth.Viewer}[r.Header.Get("X-Test-User")]
		mux.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{Sub: "ada", Name: "Ada", Role: role})))
	})
	if code := e.do("viewer", "POST", "/api/apikeys/silo", nil, nil); code != 403 {
		t.Errorf("viewer creates: %d", code)
	}
	var got map[string]string
	e.ok("POST", "/api/apikeys/silo", nil, &got)
	if got["key"] != "rtk_new" || len(e.history("apikey.created")) != 1 || !strings.Contains(string(e.history("apikey.created")[0].Data), `"silo"`) {
		t.Errorf("create %v", got)
	}
	var list []auth.KeyInfo
	e.ok("GET", "/api/apikeys", nil, &list)
	if len(list) != 1 || list[0].Source != "ui" {
		t.Errorf("list %v", list)
	}
	if code := e.do("admin", "POST", "/api/apikeys/other", nil, nil); code != 404 {
		t.Errorf("an undeclared key: %d", code)
	}
	e.ok("DELETE", "/api/apikeys/silo", nil, nil)
	if keys.source != "" || len(e.history("apikey.removed")) != 1 {
		t.Error("remove")
	}
	keys.source = "env"
	if code := e.do("admin", "POST", "/api/apikeys/silo", nil, nil); code != 409 {
		t.Errorf("create with the env key: %d", code)
	}
}

// A read key reads; only a requests key adds titles. Keys reach nothing else.
func TestAPIKeyScopes(t *testing.T) {
	e := newEnv(t)
	if code := e.do("reader", "GET", "/api/requests/options", nil, nil); code != 200 {
		t.Errorf("read key, options: %d", code)
	}
	if code := e.do("reader", "GET", "/api/changes", nil, nil); code != 200 {
		t.Errorf("read key, changes: %d", code)
	}
	if code := e.do("reader", "POST", "/api/requests", map[string]any{"kind": "movie", "tmdbId": 603}, nil); code != 403 {
		t.Errorf("read key adds a request: %d", code)
	}
	if code := e.do("silo", "GET", "/api/changes", nil, nil); code != 200 {
		t.Errorf("requests key, changes: %d", code)
	}
	if code := e.do("reader", "GET", "/api/items", nil, nil); code != 403 {
		t.Errorf("read key, items: %d", code)
	}
}
