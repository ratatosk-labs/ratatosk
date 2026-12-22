package config

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"ratatosk/internal/metrics"
)

var reloadFailed = metrics.NewGauge("ratatosk_config_reload_failed",
	"1 if the last config file change was rejected; the previous config stays active.")

// Overlay fills in what the file leaves to the UI (profiles, service
// secrets; SPEC §1.4) from the database. It runs before the check.
type Overlay func(*Config) error

// Current holds the active config. Readers call Get on every use so that a
// reload takes effect without restarting components.
type Current struct {
	path    string
	getenv  func(string) string
	check   func(*Config) error // extra validation (TRaSH); nil to skip
	overlay Overlay             // nil: none
	cfg     atomic.Pointer[Config]
	start   *Config                // as loaded at startup: server and auth stay so until a restart
	issue   atomic.Pointer[string] // why the file's current content is not (fully) applied

	reload sync.Mutex // one reload (file or overlay) at a time; guards last
	last   []byte

	mu       sync.Mutex
	onChange []func(*Config)
}

// NewCurrent loads the config at path; it fails if the initial config is invalid.
// check, when set, runs after parsing and can reject a config; overlay, when
// set, fills in what is set in the UI.
func NewCurrent(path string, getenv func(string) string, check func(*Config) error, overlay Overlay) (*Current, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cur := &Current{path: path, getenv: getenv, check: check, overlay: overlay, last: data}
	c, err := cur.parse(data, overlay)
	if err != nil {
		return nil, err
	}
	cur.cfg.Store(c)
	cur.start = c
	return cur, nil
}

func (c *Current) Get() *Config { return c.cfg.Load() }

// Problem says why the config file's current content is not in effect ("" when
// it is): unreadable, invalid, or server/auth changes waiting for a restart.
// The UI shows it to admins (SPEC §4).
func (c *Current) Problem() string {
	if p := c.issue.Load(); p != nil {
		return *p
	}
	return ""
}

func (c *Current) setProblem(p string) { c.issue.Store(&p) }

// OnChange runs fn after every applied reload (in the watcher's goroutine).
func (c *Current) OnChange(fn func(*Config)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onChange = append(c.onChange, fn)
}

// Watch polls the file and applies valid changes until ctx is done. Polling
// (rather than inotify) copes with Kubernetes ConfigMap symlink swaps.
func (c *Current) Watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.poll()
		}
	}
}

func (c *Current) poll() {
	data, err := os.ReadFile(c.path)
	if err != nil {
		slog.Error("config reload: read failed, keeping last good config", "path", c.path, "err", err)
		reloadFailed.Set(1)
		c.setProblem("The config file cannot be read, so the last good config stays active: " + err.Error())
		return
	}
	c.reload.Lock()
	defer c.reload.Unlock()
	if bytes.Equal(data, c.last) {
		return
	}
	c.last = data
	next, err := c.parse(data, c.overlay)
	if err != nil {
		slog.Error("config reload: invalid, keeping last good config", "path", c.path, "err", err)
		reloadFailed.Set(1)
		c.setProblem("The config file has errors, so the last good config stays active:\n" + err.Error())
		return
	}
	reloadFailed.Set(0)
	slog.Info("config reloaded", "path", c.path)
	c.apply(next)
}

// Reapply rebuilds the config from the file as last read with change applied
// after the overlay, and uses it when it is valid and commit (saving the
// change where the overlay reads it) succeeds. UI changes go this way, with
// the checks of a file reload.
func (c *Current) Reapply(change Overlay, commit func() error) error {
	c.reload.Lock()
	defer c.reload.Unlock()
	next, err := c.parse(c.last, func(cfg *Config) error {
		if c.overlay != nil {
			if err := c.overlay(cfg); err != nil {
				return err
			}
		}
		return change(cfg)
	})
	if err != nil {
		return err
	}
	if err := commit(); err != nil {
		return err
	}
	c.apply(next)
	return nil
}

func (c *Current) apply(next *Config) {
	prev := c.cfg.Swap(next)
	if prev.Server != next.Server || prev.Auth != next.Auth {
		slog.Warn("config reload: server and auth changes take effect after a restart")
	}
	c.setProblem("")
	if c.start.Server != next.Server || c.start.Auth != next.Auth {
		c.setProblem("The server or auth settings changed: restart ratatosk to apply them.")
	}
	c.mu.Lock()
	fns := slices.Clone(c.onChange)
	c.mu.Unlock()
	for _, fn := range fns {
		fn(next)
	}
}

func (c *Current) parse(data []byte, overlay Overlay) (*Config, error) {
	cfg, err := Parse(data, c.getenv)
	if err == nil && overlay != nil {
		err = overlay(cfg)
	}
	if err == nil && c.check != nil {
		err = c.check(cfg)
	}
	if err != nil {
		return nil, err
	}
	return cfg, nil
}
