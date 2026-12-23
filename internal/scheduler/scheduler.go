// Package scheduler runs periodic jobs: one goroutine per job, so a job never
// overlaps itself, and each job's last success is exported as a metric.
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"sync"
	"time"

	"ratatosk/internal/metrics"
	"ratatosk/internal/store"
)

type Job struct {
	Name  string
	Every func() time.Duration // read before each wait, so config reloads apply
	Delay time.Duration        // before the first run
	Run   func(ctx context.Context) error
	Keep  *store.Store // set: the last run is stored, so a restart waits out the rest of Every
}

// Start runs jobs until ctx ends.
func Start(ctx context.Context, jobs ...Job) {
	for _, j := range jobs {
		go loop(ctx, j)
	}
}

// JobStatus is a job's last run, for the status page.
type JobStatus struct {
	Name        string    `json:"name"`
	Running     bool      `json:"running"`
	LastRun     time.Time `json:"lastRun"`
	LastSuccess time.Time `json:"lastSuccess"`
	LastError   string    `json:"lastError,omitempty"`
}

var (
	statusMu sync.Mutex
	statuses = map[string]*JobStatus{}
)

// Statuses returns the jobs' last runs, by name.
func Statuses() []JobStatus {
	statusMu.Lock()
	defer statusMu.Unlock()
	out := make([]JobStatus, 0, len(statuses))
	for _, s := range statuses {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func setStatus(name string, f func(*JobStatus)) {
	statusMu.Lock()
	defer statusMu.Unlock()
	if statuses[name] == nil {
		statuses[name] = &JobStatus{Name: name}
	}
	f(statuses[name])
}

func loop(ctx context.Context, j Job) {
	setStatus(j.Name, func(*JobStatus) {})
	last := metrics.NewGauge("ratatosk_job_"+j.Name+"_last_success_timestamp_seconds", "Unix time of the job's last successful run")
	wait, key := j.Delay, "job/"+j.Name+"/last"
	if j.Keep != nil {
		if v, err := j.Keep.State(ctx, key); err == nil && v != "" {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				wait = firstWait(t, time.Now(), j.Every(), j.Delay)
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		start := time.Now()
		if j.Keep != nil {
			if err := j.Keep.SetState(ctx, key, start.UTC().Format(time.RFC3339)); err != nil {
				slog.Warn("job run not stored", "job", j.Name, "err", err)
			}
		}
		setStatus(j.Name, func(s *JobStatus) { s.Running = true })
		err := Safely(func() error { return j.Run(ctx) })
		setStatus(j.Name, func(s *JobStatus) {
			s.Running, s.LastRun, s.LastError = false, start.UTC(), ""
			if err != nil {
				s.LastError = err.Error()
			} else {
				s.LastSuccess = time.Now().UTC()
			}
		})
		if err != nil {
			slog.Error("job failed", "job", j.Name, "err", err, "took", time.Since(start).Round(time.Millisecond))
		} else {
			last.Set(float64(time.Now().Unix()))
			slog.Debug("job done", "job", j.Name, "took", time.Since(start).Round(time.Millisecond))
		}
		wait = j.Every()
	}
}

// firstWait is the wait before a job's first run after a start: the rest of
// its interval since the stored last run, but at least delay.
func firstWait(last, now time.Time, every, delay time.Duration) time.Duration {
	if last.IsZero() || last.After(now) {
		return delay
	}
	return max(last.Add(every).Sub(now), delay)
}

// Safely runs f and turns a panic into an error, with the stack logged:
// background work must not take ratatosk down.
func Safely(f func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("panic", "panic", p, "stack", string(debug.Stack()))
			err = fmt.Errorf("internal error: %v", p)
		}
	}()
	return f()
}
