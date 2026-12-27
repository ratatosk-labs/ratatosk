package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"ratatosk/internal/decide"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
)

// resultsTTL is how long indexer answers are reused and interactive results
// stay grabbable.
const resultsTTL = 30 * time.Minute

type cachedReleases struct {
	rels []indexer.Release
	at   time.Time
}

// fetch runs a query on one indexer, or answers it from the cache (at is
// then when it was fetched). Only complete answers are cached; decisions
// never are, so profile, file, queue and blocklist changes apply at once.
func (s *Searcher) fetch(ctx context.Context, ix indexer.Indexer, q indexer.Query, force, auto bool) (rels []indexer.Release, at time.Time, err error) {
	b, _ := json.Marshal(q)
	key := ix.Name + " " + ix.URL + " " + string(b)
	now := s.now()
	s.mu.Lock()
	c, ok := s.cache[key]
	s.mu.Unlock()
	if ok && !force && now.Sub(c.at) < resultsTTL {
		return c.rels, c.at, nil
	}
	v, err, _ := s.inflight.Do(fmt.Sprint(auto, " ", key), func() (any, error) { return s.Indexer.Search(ctx, ix, q, auto) })
	rels, _ = v.([]indexer.Release)
	if errors.Is(err, context.Canceled) && ctx.Err() == nil { // the request was another search's, stopped by it
		rels, err = s.Indexer.Search(ctx, ix, q, auto)
	}
	if err != nil {
		return rels, at, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		s.cache = map[string]cachedReleases{}
	}
	maps.DeleteFunc(s.cache, func(_ string, c cachedReleases) bool { return now.Sub(c.at) >= resultsTTL })
	s.cache[key] = cachedReleases{rels, now}
	return rels, at, nil
}

// Session is an interactive search running in the background. Its results
// grow as indexers answer.
type Session struct {
	ID      int64
	Target  Target
	Label   string
	User    string
	Started time.Time

	*collector
	eng      *decide.Engine
	err      error
	finished time.Time
	cancel   context.CancelFunc
	done     chan struct{}
}

// SessionState is a snapshot of a session, results ranked best first.
type SessionState struct {
	ID       int64
	Target   Target
	Label    string
	Started  time.Time
	Running  bool
	Phase    string     // while running: preparing, searching (indexers answering) or scoring
	Failed   bool       // finished without results because of errors
	Pending  []string   // indexers still searching
	Errors   []string   // indexers that failed
	Skipped  []string   // indexers left out: limited, paused or not set up
	CachedAt *time.Time // oldest cached answer shown
	Error    string
	Results  []*decide.Decision
}

func (t Target) key() string {
	return fmt.Sprintf("%d/%d/%d/%v/%v", t.ItemID, deref(t.Season, -1), t.EpisodeID, t.EpisodeIDs, t.Packs)
}

// Done is closed when the search finished.
func (ss *Session) Done() <-chan struct{} { return ss.done }

func (ss *Session) State() SessionState {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	st := SessionState{ID: ss.ID, Target: ss.Target, Label: ss.Label, Started: ss.Started, Running: ss.finished.IsZero(),
		Pending: slices.Sorted(maps.Keys(ss.pending))}
	if !ss.cachedAt.IsZero() {
		at := ss.cachedAt
		st.CachedAt = &at
	}
	for _, err := range ss.errs {
		st.Errors = append(st.Errors, err.Error())
	}
	st.Skipped = slices.Sorted(maps.Values(ss.skipped))
	if ss.err != nil {
		st.Error = ss.err.Error()
	}
	if ss.eng != nil {
		st.Results = ss.eng.Rank(ss.decisionsLocked())
	}
	if st.Running {
		switch {
		case ss.eng == nil || !ss.listed:
			st.Phase = "preparing"
		case ss.scoring > 0 && len(ss.pending) == 0:
			st.Phase = "scoring"
		default:
			st.Phase = "searching"
		}
	}
	st.Failed = !st.Running && len(st.Results) == 0 && (ss.err != nil || len(ss.errs) > 0 || ss.searched == 0 && len(ss.skipped) > 0)
	return st
}

// StartInteractive starts an interactive search for t: every release,
// rejected ones included. A search for the same target still running is
// returned instead (unless force); a finished one is replaced.
func (s *Searcher) StartInteractive(t Target, user, label string, force bool) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	for id, ss := range s.sessions {
		if ss.User != user || ss.Target.key() != t.key() {
			continue
		}
		ss.mu.Lock()
		running := ss.finished.IsZero()
		ss.mu.Unlock()
		if running && !force {
			return ss
		}
		ss.cancel()
		delete(s.sessions, id)
	}
	s.nextID++
	base := s.Ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, 15*time.Minute)
	ss := &Session{ID: s.nextID, Target: t, Label: label, User: user, Started: s.now(), collector: newCollector(),
		cancel: cancel, done: make(chan struct{})}
	if s.sessions == nil {
		s.sessions = map[int64]*Session{}
	}
	s.sessions[ss.ID] = ss
	go func() {
		defer close(ss.done)
		defer cancel()
		err := Safely(func() error { return s.runInteractive(ctx, ss, force) })
		ss.mu.Lock()
		defer ss.mu.Unlock()
		ss.err, ss.finished = err, s.now()
	}()
	return ss
}

func (s *Searcher) runInteractive(ctx context.Context, ss *Session, force bool) error {
	eng, err := s.engine(ctx)
	if err != nil {
		return err
	}
	searches, err := planner{lib: eng.Lib, now: s.now(), user: true, interactive: true}.target(ss.Target)
	if err != nil {
		return err
	}
	ss.mu.Lock()
	ss.eng = eng
	ss.mu.Unlock()
	return s.collect(ctx, eng, searches, force, false, true, ss.collector)
}

// pruneLocked forgets searches that finished more than resultsTTL ago.
func (s *Searcher) pruneLocked() {
	now := s.now()
	maps.DeleteFunc(s.sessions, func(_ int64, ss *Session) bool {
		ss.mu.Lock()
		defer ss.mu.Unlock()
		return !ss.finished.IsZero() && now.Sub(ss.finished) >= resultsTTL
	})
}

// Sessions lists a user's interactive searches, oldest first.
func (s *Searcher) Sessions(user string) []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	var out []*Session
	for _, ss := range s.sessions {
		if ss.User == user {
			out = append(out, ss)
		}
	}
	slices.SortFunc(out, func(a, b *Session) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Session returns one of a user's interactive searches, or nil.
func (s *Searcher) Session(id int64, user string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	if ss := s.sessions[id]; ss != nil && ss.User == user {
		return ss
	}
	return nil
}

// Stop cancels an interactive search and forgets it.
func (s *Searcher) Stop(id int64, user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[id]
	if ss == nil || ss.User != user {
		return false
	}
	ss.cancel()
	delete(s.sessions, id)
	return true
}

// ReleaseKey identifies an interactive result for GrabResult.
func ReleaseKey(d *decide.Decision) string { return releaseKey(d.Release) }

// GrabResult grabs a result of a live interactive search, rejected or not
// (the admin overrides), as long as it maps to an item.
func (s *Searcher) GrabResult(ctx context.Context, key string, a library.Actor) (*decide.Decision, error) {
	var (
		d     *decide.Decision
		newer int64
	)
	s.mu.Lock()
	s.pruneLocked()
	for _, ss := range s.sessions {
		ss.mu.Lock()
		if f := ss.found[key]; f != nil && ss.ID > newer {
			d, newer = f, ss.ID
		}
		ss.mu.Unlock()
	}
	s.mu.Unlock()
	switch {
	case d == nil:
		return nil, errors.New("release not found, search again")
	case d.ItemID() == 0 || (d.Kind == "series" && len(d.Episodes) == 0):
		return nil, errors.New("release does not match an item and episodes; it cannot be grabbed")
	}
	return d, s.Grab(ctx, d, a)
}
