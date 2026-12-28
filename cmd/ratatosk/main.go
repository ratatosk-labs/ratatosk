// Command ratatosk tracks movies and series and fetches them from Usenet.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/api"
	"ratatosk/internal/auth"
	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/library"
	"ratatosk/internal/metrics"
	"ratatosk/internal/profiles"
	"ratatosk/internal/secrets"
	"ratatosk/internal/store"
	"ratatosk/internal/webhooks"
	"ratatosk/web"
)

var version = "dev"

const usage = `usage:
  ratatosk serve [--config FILE] [--data-dir DIR]
  ratatosk validate [--cache DIR] [--trash-dir DIR] FILE
  ratatosk reset-admin [--config FILE] [--data-dir DIR]
  ratatosk version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, buildVersion())
		return 0
	case "validate":
		fs := flag.NewFlagSet("validate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cache := fs.String("cache", userCache(), "where TRaSH data is downloaded")
		trashDir := fs.String("trash-dir", "", "use this TRaSH docs/json directory instead of downloading")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		file := fs.Arg(0)
		cfg, err := config.Load(file, getenv)
		if err == nil {
			_, err = cf.Check(context.Background(), trashClient, cfg, *cache, *trashDir)
		}
		if err != nil {
			fmt.Fprintf(stderr, "%s: invalid\n%v\n", file, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s: ok\n", file)
		return 0
	case "reset-admin":
		return resetAdmin(args[1:], stdout, stderr)
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "/config/ratatosk.yaml", "config file")
		dataDir := fs.String("data-dir", "", "database and caches (default: the config file's directory)")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *dataDir == "" {
			*dataDir = filepath.Dir(*cfgPath)
		}
		slog.SetDefault(slog.New(slog.NewJSONHandler(stderr, nil)))
		if err := serve(*cfgPath, *dataDir, getenv); err != nil {
			slog.Error("fatal", "err", err)
			return 1
		}
		return 0
	}
	fmt.Fprint(stderr, usage)
	return 2
}

// resetAdmin deletes the local admin account; the next start
// logs a setup code.
func resetAdmin(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reset-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/config/ratatosk.yaml", "config file")
	dataDir := fs.String("data-dir", "", "database directory (default: the config file's directory)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if *dataDir == "" {
		*dataDir = filepath.Dir(*cfgPath)
	}
	ctx := context.Background()
	db := filepath.Join(*dataDir, "ratatosk.db")
	if _, err := os.Stat(db); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	st, err := store.Open(ctx, db)
	if err == nil {
		defer st.Close()
		err = st.SetSecret(ctx, auth.AdminSecret, "")
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "admin account deleted: restart ratatosk and create it again with the setup code it logs")
	return 0
}

func buildVersion() string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" {
				return "dev-" + s.Value[:min(12, len(s.Value))]
			}
		}
	}
	return version
}

func serve(cfgPath, dataDir string, getenv func(string) string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return err
	}
	st, err := store.Open(ctx, filepath.Join(dataDir, "ratatosk.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	// what the file leaves to the UI: profiles from the Profiles
	// page (the first start picks TRaSH's recommended ones before the config
	// is checked) and service secrets from the Status page
	pre, preErr := config.Load(cfgPath, getenv)
	var key []byte // encrypts session cookies and UI-set secrets
	if preErr == nil {
		key = pre.Secrets.SessionKey
	}
	if key == nil {
		if key, err = st.SessionKey(ctx); err != nil {
			return err
		}
	}
	sm, err := secrets.New(ctx, st, key)
	if err != nil {
		return err
	}
	pm := &profiles.Manager{Store: st, HTTP: trashClient, CacheDir: dataDir}
	if preErr == nil && pre.ProfilesManaged {
		if err := pm.Init(ctx, pre); err != nil {
			return err
		}
	}
	// the rules a config resolves to are used once that config is applied
	var pending struct {
		sync.Mutex
		cfg   *config.Config
		rules *cf.RuleSet
	}
	cur, err := config.NewCurrent(cfgPath, getenv, func(c *config.Config) error {
		r, err := cf.Rules(ctx, trashClient, c, dataDir, "")
		if err == nil {
			pending.Lock()
			pending.cfg, pending.rules = c, r
			pending.Unlock()
		}
		return err
	}, func(c *config.Config) error {
		if err := pm.Overlay(c); err != nil {
			return err
		}
		return sm.Overlay(c)
	})
	if err != nil {
		return fmt.Errorf("config %s: %w", cfgPath, err)
	}
	useRules := func(c *config.Config) {
		pending.Lock()
		defer pending.Unlock()
		if pending.cfg == c {
			rules.Store(pending.rules)
		}
	}
	useRules(cur.Get())
	cur.OnChange(useRules)
	pm.Cur, sm.Cur = cur, cur
	go cur.Watch(ctx, 5*time.Second)
	apiSrv := startJobs(ctx, cur, st, pm, sm, dataDir)
	authn, err := auth.New(ctx, cur.Get(), key, st)
	if err != nil {
		return err
	}
	authn.UseConfig(cur.Get)
	apiSrv.APIKeys = authn
	wh, err := webhooks.New(st, key, &http.Client{Timeout: 30 * time.Second}, buildVersion())
	if err != nil {
		return err
	}
	apiSrv.Webhooks = wh
	go wh.Run(ctx)
	srv := &http.Server{
		Addr:              cur.Get().Server.Listen,
		Handler:           routes(st, authn, apiSrv),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", srv.Addr, "version", buildVersion(), "config", cfgPath, "data", dataDir)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		slog.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
	return nil
}

// routes serves the operational endpoints (unauthenticated), login, the API
// and the web UI. The config is always loaded once serve gets this far, so
// readiness only checks the DB.
func routes(st *store.Store, a *auth.Auth, api *api.Server) http.Handler {
	mux := http.NewServeMux()
	app := http.NewServeMux()
	a.Routes(app)
	api.Routes(app)
	app.Handle("/", web.Handler())
	mux.Handle("/", a.Middleware(app))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := st.Ping(ctx); err != nil {
			http.Error(w, "db: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	})
	mux.Handle("GET /metrics", metrics.Handler())
	return web.Secure(mux)
}

// rules holds the resolved profiles and sizes of the active config.
var rules atomic.Pointer[cf.RuleSet]

func userCache() string {
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "ratatosk")
	}
	return filepath.Join(os.TempDir(), "ratatosk")
}

// trashClient fetches the TRaSH tarball: a hung download must not hold up a
// config reload for good.
var trashClient = &http.Client{Timeout: 5 * time.Minute}

// providers are where metadata comes from: TMDB (movies and series), TheTVDB
// (on while it has a key) and XEM.
type providers struct {
	tmdb                 metadata.TMDBSeries
	movies               metadata.MovieProvider
	tvdb                 metadata.SeriesProvider
	scenes               metadata.SceneProvider
	tvdbOn               func() bool
	tmdbCheck, tvdbCheck func(context.Context) error
	yggdrasil            func(context.Context) (*metadata.Status, error) // with a yggdrasil server
}

// newMetadata asks the yggdrasil server at url, else the services directly
// with the user's keys. The original languages come
// named (library.NamedTMDB).
func newMetadata(client *http.Client, cache metadata.Cache, url string, secrets func() config.Secrets) providers {
	ua := "ratatosk/" + buildVersion()
	if url != "" {
		r := metadata.NewRemote(client, cache, ua, url)
		tm, tv := r.TMDB(), r.TVDB()
		return providers{tmdb: library.NamedTMDB(tm), movies: library.NamedMovies(tm), tvdb: library.NamedTVDB(tv),
			scenes: r.Scenes(), tvdbOn: tv.On, yggdrasil: r.Status}
	}
	tm := metadata.NewTMDB(client, cache, ua, func() string { return secrets().TMDBAPIKey }, "")
	tv := metadata.NewTVDB(client, cache, ua, func() (string, string) { s := secrets(); return s.TVDBAPIKey, s.TVDBPIN }, "")
	return providers{tmdb: library.NamedTMDB(tm), movies: library.NamedMovies(tm), tvdb: library.NamedTVDB(tv),
		scenes: metadata.NewSceneSource(client, cache, ua, ""), tvdbOn: tv.On, tmdbCheck: tm.Check, tvdbCheck: tv.Check}
}
