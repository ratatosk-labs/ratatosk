package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/store/db"
)

// Task is work started from the UI that outlives its request (searches).
type Task struct {
	ID       int64             `json:"id"`
	Label    string            `json:"label"`
	By       string            `json:"by"`
	Started  time.Time         `json:"started"`
	Target   *scheduler.Target `json:"target,omitempty"` // a search: its results can be shown (release cache)
	Finished *time.Time        `json:"finished,omitempty"`
	Result   string            `json:"result,omitempty"`
	Error    string            `json:"error,omitempty"`
	// Done of Total: a task over several items reports how far it is (0 of 0: not counted)
	Done  int `json:"done,omitempty"`
	Total int `json:"total,omitempty"`
}

type progressKey struct{}

// progress reports a task's count of items done; outside a task it does nothing.
func progress(ctx context.Context, done, total int) {
	if f, ok := ctx.Value(progressKey{}).(func(int, int)); ok {
		f(done, total)
	}
}

type tasks struct {
	mu   sync.Mutex
	next int64
	list []*Task // newest last, at most 50
}

// start runs fn in the background as a task and returns it.
func (s *Server) start(u auth.User, label string, target *scheduler.Target, fn func(ctx context.Context) (string, error)) Task {
	return s.startFor(u, label, target, 15*time.Minute, fn)
}

// startFor is start with its own time limit, for long tasks.
func (s *Server) startFor(u auth.User, label string, target *scheduler.Target, limit time.Duration, fn func(ctx context.Context) (string, error)) Task {
	s.tasks.mu.Lock()
	s.tasks.next++
	t := &Task{ID: s.tasks.next, Label: label, By: u.Name, Started: time.Now().UTC(), Target: target}
	s.tasks.list = append(s.tasks.list, t)
	if len(s.tasks.list) > 50 {
		s.tasks.list = s.tasks.list[len(s.tasks.list)-50:]
	}
	snapshot := *t
	s.tasks.mu.Unlock()
	base := s.Ctx
	if base == nil {
		base = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(base, limit)
		defer cancel()
		ctx = context.WithValue(ctx, progressKey{}, func(done, total int) {
			s.tasks.mu.Lock()
			t.Done, t.Total = done, total
			s.tasks.mu.Unlock()
		})
		var res string
		err := scheduler.Safely(func() (err error) { res, err = fn(ctx); return err })
		s.recountUnknown() // a task may have added, moved or found files
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		now := time.Now().UTC()
		t.Finished, t.Result = &now, res
		switch {
		case err != nil && base.Err() != nil:
			t.Error = "stopped: ratatosk shut down"
			slog.Warn("task stopped by shutdown", "task", t.Label)
		case err != nil:
			t.Error = err.Error()
			slog.Warn("task failed", "task", t.Label, "err", err)
		}
	}()
	return snapshot
}

// activity lists tasks of the last hour and the scheduled jobs running now.
func (s *Server) activity(r *http.Request, u auth.User) (any, error) {
	s.tasks.mu.Lock()
	out := []Task{}
	for i := len(s.tasks.list) - 1; i >= 0; i-- {
		t := s.tasks.list[i]
		if t.Finished == nil || time.Since(*t.Finished) < time.Hour {
			out = append(out, *t)
		}
	}
	s.tasks.mu.Unlock()
	jobs := []string{}
	for _, j := range scheduler.Statuses() {
		if j.Running {
			jobs = append(jobs, j.Name)
		}
	}
	ds, err := s.Store.Q.ListActiveDownloads(r.Context())
	if err != nil {
		return nil, err
	}
	res := map[string]any{"tasks": out, "jobs": jobs, "queue": summarize(ds)}
	if u.Role == auth.Admin {
		res["connections"] = s.connLevel()       // the Status entry's dot
		res["unknown"] = s.unknownCount.n.Load() // the Manual import entry's dot
		res["config"] = ""
		if s.ConfigProblem != nil {
			res["config"] = s.ConfigProblem()
		}
		var err error
		if res["tvdbLeft"], err = s.tvdbLeft(r.Context()); err != nil {
			return nil, err
		}
		if res["groupsBehind"], err = s.groupsBehind(r.Context()); err != nil {
			return nil, err
		}
		if res["outside"], err = s.outsideCount(r.Context()); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// queueSummary counts the queue for the sidebar: Attention needs an admin
// (a finished download that cannot import), Warnings may sort themselves
// out (a stalled download, an import waiting on the client).
type queueSummary struct {
	Count     int `json:"count"`
	Attention int `json:"attention"`
	Warnings  int `json:"warnings"`
}

func summarize(ds []db.Download) queueSummary {
	q := queueSummary{Count: len(ds)}
	for _, d := range ds {
		switch {
		case d.Error == "" || d.State == "queued" || strings.HasPrefix(d.Error, "post-processing: "):
		case d.State == "completed" && !strings.HasPrefix(d.Error, "waiting: "):
			q.Attention++
		default:
			q.Warnings++
		}
	}
	return q
}

// TaskStarted is the answer of an action that runs as a task.
type TaskStarted struct {
	Task Task `json:"task"`
}
