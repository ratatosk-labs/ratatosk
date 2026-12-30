package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"ratatosk/internal/api"
	"ratatosk/internal/config"
	"ratatosk/internal/importer"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
	"ratatosk/internal/profiles"
	"ratatosk/internal/scheduler"
	"ratatosk/internal/secrets"
	"ratatosk/internal/store"
)

// startJobs runs the background jobs: RSS sync, metadata refresh and the
// download queue (grab → import).
func startJobs(ctx context.Context, cur *config.Current, st *store.Store, pm *profiles.Manager, sm *secrets.Manager, dataDir string) *api.Server {
	client := &http.Client{Timeout: 2 * time.Minute}
	cache := store.Cache{Q: st.Q}
	meta := newMetadata(client, cache, cur.Get().Metadata.URL, func() config.Secrets { return cur.Get().Secrets })
	lib := &library.Service{Store: st, Xem: meta.scenes, TMDB: meta.tmdb, TVDB: meta.tvdb, TVDBOn: meta.tvdbOn,
		Movies: meta.movies,
		Roots:  func() []string { r := cur.Get().Paths.Roots; return []string{r.Series, r.Anime, r.Movie} }}
	// items whose profile left the config move to their kind's only profile
	fixProfiles := func(c *config.Config) {
		moved, stranded, err := lib.FixProfiles(ctx, c)
		switch {
		case err != nil:
			slog.Error("profiles: moving items off removed profiles", "err", err)
		case moved > 0:
			slog.Info("profiles: items moved off removed profiles", "items", moved)
		}
		if len(stranded) > 0 {
			slog.Warn("profiles: items on removed profiles, pick one in the UI (several left for their kind)", "profiles", stranded)
		}
	}
	// the roots are the library: an item outside them is left alone until its
	// folder is back inside one
	relocate := func(c *config.Config) {
		moved, outside, err := lib.Relocate(ctx, c)
		if err != nil {
			slog.Error("library: relocating items outside the roots", "err", err)
		}
		for _, m := range moved {
			slog.Info("library: item found in its library root", "move", m)
		}
		if outside > 0 {
			slog.Warn("library: items outside the library roots, left alone", "items", outside)
		}
	}
	relocate(cur.Get())
	cur.OnChange(relocate)
	fixProfiles(cur.Get())
	cur.OnChange(fixProfiles)
	ixc := &indexer.Client{
		List:        func() []indexer.Indexer { return indexer.Configured(cur.Get()) },
		Key:         func(name string) string { return cur.Get().Secrets.Indexers[name] },
		RSSInterval: func() time.Duration { return cur.Get().Indexers.RSSInterval },
		HTTP:        client, UserAgent: "ratatosk/" + buildVersion(), State: st, Requests: st,
	}
	// an indexer added or changed in the config, or given a key on the Status page, is checked at once
	go ixc.Reloaded(ctx)
	cur.OnChange(func(*config.Config) { ixc.Reloaded(ctx) })
	rss := &scheduler.RSS{Store: st, Indexer: ixc, Scenes: meta.scenes, Rules: rules.Load, Outside: lib.Outside}
	grabber := &scheduler.Grabber{Store: st, Config: cur.Get, Indexer: ixc, HTTP: client}
	searcher := &scheduler.Searcher{Store: st, Indexer: rss.Indexer, Scenes: rss.SceneMappings, Rules: rules.Load, Grab: grabber.GrabAs, Outside: lib.Outside, Ctx: ctx}
	im := &importer.Importer{Store: st, Lib: lib, Config: cur.Get, Rules: rules.Load, Scenes: rss.SceneMappings}
	srv := &api.Server{Store: st, Lib: lib, Importer: im, Search: searcher, Config: cur.Get, Rules: rules.Load,
		HTTP: &http.Client{Timeout: 30 * time.Second}, Version: buildVersion(), DataDir: dataDir, Ctx: ctx,
		ConfigProblem: cur.Problem, Profiles: pm, Secrets: sm, TMDBCheck: meta.tmdbCheck, TVDBCheck: meta.tvdbCheck, Yggdrasil: meta.yggdrasil}
	jobs := []scheduler.Job{
		// the sidebar's Status dot: a missing secret or a service that does not answer
		{Name: "connections", Delay: 15 * time.Second, Every: func() time.Duration { return 5 * time.Minute }, Run: func(ctx context.Context) error {
			srv.Connections(ctx)
			return nil
		}},
		// the Manual import entry's dot: files and folders appear in the roots from outside too
		{Name: "unknown-files", Delay: time.Minute, Every: func() time.Duration { return 15 * time.Minute }, Run: srv.CountUnknown},
		{Name: "trash", Delay: 5 * time.Second, Every: func() time.Duration { return 24 * time.Hour }, Run: pm.Check},
		{Name: "rss", Delay: 2 * time.Minute, Every: func() time.Duration { return cur.Get().Indexers.RSSInterval }, Run: rss.Run},
		{Name: "refresh", Delay: 10 * time.Minute, Every: func() time.Duration { return time.Hour }, Run: scheduler.Refresh(lib, 50)},
		// TMDB series XEM confirms as TVDB-numbered get its scene numbering
		{Name: "tmdb-xem", Delay: time.Minute, Every: func() time.Duration { return 24 * time.Hour }, Run: lib.CheckTMDBNumbering},
		{Name: "tracks", Delay: time.Minute, Every: func() time.Duration { return time.Hour }, Run: func(ctx context.Context) error {
			if _, err := lib.ReadTracks(ctx); err != nil {
				return err
			}
			if err := lib.Fingerprints(ctx); err != nil {
				return err
			}
			return lib.ReadSubFiles(ctx, 0) // subtitle files added since (e.g. by Bazarr)
		}},
	}
	rss.Grab = grabber.Grab
	queue := &scheduler.Queue{Store: st, Config: cur.Get, HTTP: client, Importer: im, Redownload: searcher.Redownload}
	jobs = append(jobs, scheduler.Job{Name: "queue", Every: func() time.Duration { return time.Minute }, Run: queue.Run},
		scheduler.Job{Name: "wanted", Delay: 30 * time.Minute, Every: func() time.Duration { return 24 * time.Hour }, Run: searcher.Wanted, Keep: st})
	scheduler.Start(ctx, jobs...)
	return srv
}
