// Package api is the native JSON API used by the web UI. Every route needs a
// signed-in user; changes need the admin role and are written to history
// with the user as actor (by the services they call).
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/auth"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/importer"
	"ratatosk/internal/library"
	"ratatosk/internal/profiles"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/secrets"
	"ratatosk/internal/store"
	"ratatosk/internal/webhooks"
)

type Server struct {
	Store         *store.Store
	Lib           *library.Service
	Importer      *importer.Importer
	Search        *scheduler.Searcher
	Config        func() *config.Config
	ConfigProblem func() string     // why the config file is not (fully) in effect; nil: never
	Profiles      *profiles.Manager // the Profiles page; nil: no page (tests)
	Secrets       *secrets.Manager  // service secrets set on the Status page; nil: none (tests)
	APIKeys       APIKeys           // the declared API keys; nil: none (tests)
	Webhooks      *webhooks.Manager // nil: none (tests)
	Rules         func() *cf.RuleSet
	HTTP          *http.Client
	Version       string
	DataDir       string // uploaded background image
	// TMDBCheck and TVDBCheck ask the metadata services whether their keys work (nil: not checked).
	TMDBCheck, TVDBCheck func(context.Context) error
	// Yggdrasil asks the yggdrasil server (metadata.url) about its keys, for both services in one call.
	Yggdrasil func(context.Context) (*metadata.Status, error)
	// Ctx ends when ratatosk shuts down; tasks started from the UI stop with it.
	Ctx context.Context

	tasks tasks
	// requestMu runs the request app's requests one at a time, so a retry cannot add a title twice
	requestMu sync.Mutex
	conns     conns
	// unknown counts what the Manual import page lists as unknown in the roots,
	// for the sidebar: walking the roots on every poll would be too slow.
	unknownCount struct {
		n           atomic.Int64
		dirty, busy atomic.Bool
	}
}

// Error is an error with an HTTP status.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func bad(msg string) error { return &Error{http.StatusBadRequest, msg} }

// downloadsOn refuses what needs indexers and a client when the config has none.
func (s *Server) downloadsOn() error {
	if !s.Config().Downloads() {
		return &Error{http.StatusConflict, "searching is off: the config has no indexers or download clients"}
	}
	return nil
}

type handler func(r *http.Request, u auth.User) (any, error)

// Routes registers the API under /api/.
func (s *Server) Routes(mux *http.ServeMux) {
	view := func(pattern string, h handler) { mux.Handle(pattern, s.handle(auth.Viewer, h)) }
	admin := func(pattern string, h handler) { mux.Handle(pattern, s.handle(auth.Admin, h)) }
	key := func(scope, pattern string, h handler) { mux.Handle(pattern, s.handle(auth.Machine, scoped(scope, h))) }

	key(config.ScopeRead, "GET /api/requests/options", s.requestOptions)
	key(config.ScopeRequests, "POST /api/requests", s.request)
	key(config.ScopeRead, "POST /api/requests/status", s.requestStatus)
	key(config.ScopeRead, "GET /api/changes", s.changes)
	key(config.ScopeRead, "GET /api/v3/system/status", s.arrStatus)
	key(config.ScopeRead, "GET /api/v3/rootfolder", s.arrRootFolders)
	if s.APIKeys != nil {
		admin("GET /api/apikeys", s.listAPIKeys)
		admin("POST /api/apikeys/{name}", s.createAPIKey)
		admin("DELETE /api/apikeys/{name}", s.removeAPIKey)
	}
	if s.Webhooks != nil {
		s.webhookRoutes(admin)
	}

	if s.Profiles != nil {
		s.profileRoutes(view, admin)
	}
	if s.Secrets != nil {
		admin("PUT /api/secrets/{name}", s.setSecret)
		admin("DELETE /api/secrets/{name}", s.setSecret)
	}
	admin("POST /api/indexers/{name}/retry", s.retryIndexer)
	view("GET /api/me", func(_ *http.Request, u auth.User) (any, error) {
		return struct {
			auth.User
			Version   string   `json:"version"`
			Libraries []string `json:"libraries"` // those that are on (have a root)
			TVDB      bool     `json:"tvdb"`      // series may use TheTVDB (its key is set)
			Downloads bool     `json:"downloads"` // indexers and clients are set: searching is on
		}{u, s.Version, s.Config().Libraries(), s.Lib.TVDBEnabled(), s.Config().Downloads()}, nil
	})
	view("GET /api/items", s.listItems)
	view("GET /api/items/{id}", s.getItem)
	view("GET /api/queue", s.queue)
	view("GET /api/history", s.history)
	view("GET /api/blocklist", s.blocklist)
	view("GET /api/config", s.config)
	view("GET /api/status", s.status)
	view("GET /api/indexers", s.indexers)
	view("GET /api/activity", s.activity)
	mux.HandleFunc("GET /api/events", s.events)

	admin("GET /api/lookup", s.lookup)
	admin("POST /api/items", s.addItem)
	admin("PATCH /api/items/{id}", s.updateItem)
	admin("POST /api/items/bulk", s.bulk)
	admin("DELETE /api/items/{id}", s.deleteItem)
	admin("POST /api/items/{id}/refresh", s.refresh)
	admin("POST /api/items/{id}/rescan", s.rescan)
	admin("POST /api/items/{id}/reidentify", s.reidentify)
	admin("GET /api/items/{id}/source", s.getSource)
	admin("POST /api/items/{id}/source", s.setSource)
	admin("PUT /api/items/{id}/order-suggestion", s.dismissOrder)
	admin("POST /api/series/to-tmdb", s.moveToTMDB)
	admin("GET /api/episode-groups", s.episodeGroups)
	admin("POST /api/items/{id}/move", s.move)
	admin("PUT /api/items/{id}/seasons/{season}", s.setSeason)
	admin("PUT /api/episodes/{id}", s.setEpisode)
	admin("GET /api/items/{id}/rename", s.renamePreview)
	admin("POST /api/items/{id}/rename", s.rename)
	admin("POST /api/items/{id}/monitor-on-disk", s.monitorOnDiskHandler)
	admin("DELETE /api/files/{id}", s.deleteFile)
	admin("POST /api/items/{id}/files/delete", s.deleteFiles)
	admin("PUT /api/files/{id}", s.reassign)
	admin("POST /api/files/{id}/fail", s.failFile)
	admin("POST /api/items/{id}/fail-files", s.failFiles)
	admin("POST /api/library/rescan", s.rescanAll)
	admin("GET /api/library/unknown", s.unknown)
	admin("POST /api/library/import", s.libraryImport)
	view("GET /api/files/problems", s.fileProblems)
	view("GET /api/series/order-checks", s.orderChecks)

	admin("POST /api/search", s.searchAuto)
	admin("POST /api/search/interactive", s.searchInteractive)
	admin("GET /api/search/interactive", s.interactiveList)
	admin("GET /api/search/interactive/{id}", s.interactiveGet)
	admin("DELETE /api/search/interactive/{id}", s.interactiveStop)
	admin("POST /api/search/interactive/{id}/ask", s.interactiveAsk)
	admin("POST /api/search/grab", s.grab)
	admin("DELETE /api/queue/{id}", s.removeDownload)
	admin("POST /api/queue/{id}/retry", s.retryImport)
	admin("GET /api/manualimport", s.manualCandidates)
	admin("POST /api/manualimport", s.manualImport)
	admin("DELETE /api/blocklist/{id}", s.unblock)
	admin("PUT /api/ui/background", s.setBackground)
	admin("DELETE /api/ui/background", s.removeBackground)
	mux.HandleFunc("GET /ui/background", s.ServeBackground)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { // not the UI's index.html
		writeErr(w, &Error{http.StatusNotFound, "no such API route"})
	})
}

// slowRequest is how long a request may take before it is logged (only the
// handler, not writing the answer).
const slowRequest = 500 * time.Millisecond

// handle checks the session and role, rejects cross-site style requests
// (changes must be JSON or bodiless, which HTML forms cannot send without
// CORS), and writes the result as JSON.
func (s *Server) handle(role auth.Role, h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("api panic", "path", r.URL.Path, "panic", p, "stack", string(debug.Stack()))
				writeErr(w, &Error{http.StatusInternalServerError, fmt.Sprintf("internal error: %v", p)})
			}
		}()
		u, ok := auth.FromContext(r.Context())
		switch {
		case !ok:
			writeErr(w, &Error{http.StatusUnauthorized, "not signed in"})
			return
		case role == auth.Machine && u.Role != auth.Machine:
			writeErr(w, &Error{http.StatusForbidden, "this route needs an API key"})
			return
		case role != auth.Machine && u.Role == auth.Machine:
			writeErr(w, &Error{http.StatusForbidden, "this route is not open to API keys"})
			return
		case role == auth.Admin && u.Role != auth.Admin:
			writeErr(w, &Error{http.StatusForbidden, "admin role required"})
			return
		case r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "ratatosk":
			if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
				writeErr(w, &Error{http.StatusUnsupportedMediaType, "send application/json"})
				return
			}
		}
		start := time.Now()
		v, err := h(r, u)
		if took := time.Since(start); took > slowRequest {
			slog.Warn("slow api request", "method", r.Method, "path", r.URL.Path, "took", took.Round(time.Millisecond))
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		if r.Method != http.MethodGet && changesRoots(r.URL.Path) {
			s.recountUnknown()
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if v == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		json.NewEncoder(w).Encode(v)
	})
}

func writeErr(w http.ResponseWriter, err error) {
	var e *Error
	switch {
	case errors.As(err, &e):
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, metadata.ErrNotFound):
		e = &Error{http.StatusNotFound, "not found"}
	case errors.Is(err, library.ErrExists), errors.Is(err, library.ErrConflict), errors.Is(err, library.ErrOutside):
		e = &Error{http.StatusConflict, err.Error()}
	case errors.Is(err, profiles.ErrFileManaged), errors.Is(err, secrets.ErrDeclared):
		e = &Error{http.StatusConflict, err.Error()}
	case errors.Is(err, library.ErrNoRelease), errors.Is(err, profiles.ErrInvalid), errors.Is(err, secrets.ErrUnknown):
		e = &Error{http.StatusBadRequest, err.Error()}
	default:
		slog.Warn("api", "err", err)
		e = &Error{http.StatusInternalServerError, err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	json.NewEncoder(w).Encode(map[string]string{"error": e.Msg})
}

func actor(u auth.User) library.Actor { return library.Actor{ID: u.Sub, Name: u.Name} }

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, bad("invalid " + name)
	}
	return id, nil
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return bad("invalid body: " + err.Error())
	}
	return nil
}

// changesRoots says a request may change what is unknown in the roots.
func changesRoots(path string) bool {
	for _, p := range []string{"/api/items", "/api/library/", "/api/manualimport", "/api/files/"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// scoped refuses a key whose scope does not cover the route: requests covers read.
func scoped(scope string, h handler) handler {
	return func(r *http.Request, u auth.User) (any, error) {
		if scope == config.ScopeRequests && u.Scope != config.ScopeRequests {
			return nil, &Error{http.StatusForbidden, "the API key " + u.Name + " has scope " + u.Scope + ": this needs scope requests"}
		}
		return h(r, u)
	}
}
