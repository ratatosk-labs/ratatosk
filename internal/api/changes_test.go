package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"ratatosk/internal/store/db"
)

func (e *env) changes(after string) changesPageBody {
	e.t.Helper()
	var out changesPageBody
	path := "/api/changes"
	if after != "" {
		path += "?after=" + after
	}
	if code := e.do("silo", "GET", path, nil, &out); code != 200 {
		e.t.Fatalf("changes: %d", code)
	}
	return out
}

func (e *env) historyRow(action string, item int64, data map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(data)
	if err := e.st.Q.InsertHistory(e.ctx, db.InsertHistoryParams{At: "2026-12-28T00:00:00Z", Actor: "system", Action: action,
		ItemID: sql.NullInt64{Int64: item, Valid: item != 0}, DataJson: string(b)}); err != nil {
		e.t.Fatal(err)
	}
}

func TestChanges(t *testing.T) {
	e := newEnv(t)
	if code := e.do("admin", "GET", "/api/changes", nil, nil); code != 403 {
		t.Errorf("admin: %d", code)
	}
	id := e.addSeries()
	it, _ := e.st.Q.GetItem(e.ctx, id)
	show := it.Path

	start := e.changes("") // no marker: from now on, nothing replayed
	if len(start.Changes) != 0 || start.Next == "" || start.Next == "0" {
		t.Fatalf("start %+v", start)
	}
	e.historyRow("download.imported", id, map[string]any{"path": "Season 01/a.mkv", "release": "x"})
	e.historyRow("file.removed", id, map[string]any{"reason": "upgrade", "path": "Season 01/old.mkv"})
	e.historyRow("file.removed", id, map[string]any{"reason": "before paths were recorded"})
	e.historyRow("file.renamed", id, map[string]any{"from": "Season 01/a.mkv", "to": "Season 01/b.mkv"})
	e.historyRow("release.grabbed", id, map[string]any{"release": "y"}) // nothing on disk
	e.historyRow("series.moved", id, map[string]any{"from": "/old/The Show", "to": show})
	e.historyRow("series.deleted", 999, map[string]any{"path": "/tv/Gone", "deleteFiles": true})
	e.historyRow("movie.deleted", 998, map[string]any{"path": "/movies/Kept", "deleteFiles": false})
	e.historyRow("file.imported", 997, map[string]any{"path": "x.mkv"}) // its item is gone: no folder to report

	got := e.changes(start.Next)
	var lines []string
	for _, c := range got.Changes {
		lines = append(lines, c.Kind+" "+c.Path)
	}
	want := []string{
		"file " + filepath.Join(show, "Season 01/a.mkv"),
		"file " + filepath.Join(show, "Season 01/old.mkv"),
		"folder " + show,
		"file " + filepath.Join(show, "Season 01/b.mkv"),
		"gone /old/The Show",
		"gone /tv/Gone",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("changes\n got %q\nwant %q", lines, want)
	}
	if got.More {
		t.Error("more after the last row")
	}
	if again := e.changes(got.Next); len(again.Changes) != 0 || again.Next != got.Next {
		t.Errorf("after the last row %+v", again)
	}
	// a marker past this database (restored from a backup) starts from now
	n, _ := strconv.ParseInt(got.Next, 10, 64)
	if ahead := e.changes(fmt.Sprint(n + 100)); ahead.Next != got.Next || len(ahead.Changes) != 0 {
		t.Errorf("ahead %+v", ahead)
	}
	var e400 map[string]any
	if code := e.do("silo", "GET", "/api/changes?after=x", nil, &e400); code != 400 {
		t.Errorf("bad marker: %d", code)
	}
}

func TestChangesPages(t *testing.T) {
	e := newEnv(t)
	id := e.addSeries()
	start := e.changes("")
	for i := range changesPage + 3 {
		e.historyRow("file.imported", id, map[string]any{"path": fmt.Sprintf("Season 01/%d.mkv", i)})
	}
	p1 := e.changes(start.Next)
	if !p1.More || len(p1.Changes) != changesPage {
		t.Fatalf("page 1: more %v, %d changes", p1.More, len(p1.Changes))
	}
	if p2 := e.changes(p1.Next); p2.More || len(p2.Changes) != 3 {
		t.Errorf("page 2: more %v, %d changes", p2.More, len(p2.Changes))
	}
}
