package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stream opens /api/events as user and returns its events (event name, data) as they come.
func (e *env) stream(user, lastID string) (*http.Response, <-chan [2]string) {
	e.t.Helper()
	srv := httptest.NewServer(e.h)
	e.t.Cleanup(srv.Close)
	req, _ := http.NewRequestWithContext(e.ctx, "GET", srv.URL+"/api/events", nil)
	req.Header.Set("X-Test-User", user)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { res.Body.Close() })
	ch := make(chan [2]string, 100)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(res.Body)
		var name string
		for sc.Scan() {
			switch line := sc.Text(); {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ch <- [2]string{name, strings.TrimPrefix(line, "data: ")}
			}
		}
	}()
	return res, ch
}

func next(t *testing.T, ch <-chan [2]string) [2]string {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("stream ended")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return [2]string{}
}

func TestEvents(t *testing.T) {
	eventsFallback = time.Hour // rows must arrive because they were committed, not by polling
	t.Cleanup(func() { eventsFallback = 30 * time.Second })
	e := newEnv(t)
	if code := e.do("app", "GET", "/api/events", nil, nil); code != 403 {
		t.Errorf("API key: %d", code)
	}

	// a new stream starts from now: earlier rows are not replayed
	e.historyRow("file.imported", 7, nil)
	res, ch := e.stream("viewer", "")
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	e.historyRow("movie.deleted", 8, map[string]any{"path": "/movies/X"})
	var ev event
	got := next(t, ch)
	if json.Unmarshal([]byte(got[1]), &ev); got[0] != "change" || ev.Action != "movie.deleted" || ev.ItemID != 8 {
		t.Fatalf("event %v", got)
	}
	if strings.Contains(got[1], "/movies/X") {
		t.Errorf("row data sent: %s", got[1])
	}

	// a reconnect resumes after the last event it saw
	e.historyRow("file.renamed", 9, nil)
	_, ch2 := e.stream("viewer", fmt.Sprint(ev.ID))
	var ev2 event
	got = next(t, ch2)
	if json.Unmarshal([]byte(got[1]), &ev2); ev2.Action != "file.renamed" || ev2.ID != ev.ID+1 {
		t.Errorf("resumed with %v", got)
	}

	// too far behind: reload everything
	for range eventsBehind + 1 {
		e.historyRow("file.recorded", 9, nil)
	}
	_, ch3 := e.stream("viewer", fmt.Sprint(ev.ID))
	if got := next(t, ch3); got[0] != "reset" {
		t.Errorf("far behind: %v", got)
	}
}
