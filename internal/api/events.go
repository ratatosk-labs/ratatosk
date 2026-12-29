package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/store/db"
)

// Stream timings; tests shorten them.
var (
	// rows are sent as soon as they are committed (Store.Notify); this catches a writer that does not notify
	eventsFallback  = 30 * time.Second
	eventsKeepAlive = 25 * time.Second
	// a stream ends after this; the browser reconnects, which checks the session again
	eventsMaxAge = 10 * time.Minute
)

// eventsBehind is how far back a reconnect may resume; past it the UI reloads everything.
const eventsBehind = 500

type event struct {
	ID     int64  `json:"id"`
	Action string `json:"action"`
	ItemID int64  `json:"itemId,omitempty"`
}

// events streams new history rows to the UI as server-sent events, so pages
// follow imports, deletes and grabs without reloading.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.FromContext(r.Context())
	switch {
	case !ok:
		writeErr(w, &Error{http.StatusUnauthorized, "not signed in"})
		return
	case u.Role == auth.Machine:
		writeErr(w, &Error{http.StatusForbidden, "this route is not open to API keys"})
		return
	}
	ctx := r.Context()
	last, err := s.Store.Q.LastHistoryID(ctx)
	if err != nil {
		writeErr(w, err)
		return
	}
	after := last
	reset := false
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n <= last {
			after, reset = n, last-n > eventsBehind
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	send := func(format string, a ...any) bool {
		fmt.Fprintf(w, format, a...)
		return rc.Flush() == nil
	}
	if reset {
		after = last
		if !send("id: %d\nevent: reset\ndata: {}\n\n", after) {
			return
		}
	} else if !send("retry: 3000\n\n") {
		return
	}
	fallback := time.NewTicker(eventsFallback)
	defer fallback.Stop()
	alive := time.NewTicker(eventsKeepAlive)
	defer alive.Stop()
	end := time.NewTimer(eventsMaxAge)
	defer end.Stop()
	var stopping <-chan struct{} // ratatosk shutting down: an open stream must not hold up the server's shutdown
	if s.Ctx != nil {
		stopping = s.Ctx.Done()
	}
	for {
		wake := s.Store.Changed() // before reading: a row committed meanwhile wakes the next round
		for {
			rows, err := s.Store.Q.ListHistoryAfter(ctx, db.ListHistoryAfterParams{ID: after, Limit: 200})
			if err != nil {
				return
			}
			for _, h := range rows {
				b, _ := json.Marshal(event{h.ID, h.Action, h.ItemID.Int64})
				if !send("id: %d\nevent: change\ndata: %s\n\n", h.ID, b) {
					return
				}
				after = h.ID
			}
			if len(rows) < 200 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			return
		case <-stopping:
			return
		case <-alive.C:
			if !send(": keep-alive\n\n") {
				return
			}
		case <-wake:
		case <-fallback.C:
		}
	}
}
