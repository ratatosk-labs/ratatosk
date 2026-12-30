package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"ratatosk/internal/scene"
	"sync"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/cf"
	"ratatosk/internal/decide"
	"ratatosk/internal/indexer"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// RSS is the RSS sync (Sonarr/Radarr RssSyncService): read every indexer's
// recent releases, decide, and grab the best per episode or movie.
type RSS struct {
	Store   *store.Store
	Indexer *indexer.Client
	Scenes  metadata.SceneProvider
	Rules   func() *cf.RuleSet
	Grab    func(ctx context.Context, d *decide.Decision) error
	Now     func() time.Time
	Outside func(path string) bool // items outside the library roots are left out

	mu       sync.Mutex
	scenes   *scene.Scenes
	scenesAt time.Time
}

func (j *RSS) now() time.Time {
	if j.Now == nil {
		return time.Now().UTC()
	}
	return j.Now().UTC()
}

const scenesTTL = 6 * time.Hour

// SceneMappings returns the cached scene mappings, refreshed every 6h.
func (j *RSS) SceneMappings(ctx context.Context) *scene.Scenes {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.scenes == nil || time.Since(j.scenesAt) > scenesTTL {
		names, err := j.Scenes.Names(ctx)
		s := scene.New(names)
		if err != nil {
			slog.Warn("scene mappings", "err", err)
		}
		if s != nil && (j.scenes == nil || err == nil) {
			j.scenes, j.scenesAt = s, time.Now()
		}
	}
	return j.scenes
}

// Run reads every indexer's recent releases in one feed each. An
// indexer that is limited, paused or set up wrongly is left out; the run
// fails only when no indexer could be read.
func (j *RSS) Run(ctx context.Context) error {
	var ixs []indexer.Indexer
	for _, ix := range j.Indexer.Indexers() {
		if ix.Automatic() {
			ixs = append(ixs, ix)
		}
	}
	if len(ixs) == 0 { // the library is managed without downloading, or only searched by hand
		return nil
	}
	var releases []indexer.Release
	var errs []error
	read, skipped := 0, 0
	for _, ix := range ixs {
		rs, gap, err := j.Indexer.Recent(ctx, ix)
		switch {
		case indexer.IsSkipped(err):
			skipped++
			slog.Info("rss sync skips an indexer", "reason", err)
			continue
		case err != nil:
			errs = append(errs, err)
			slog.Warn("rss sync could not read an indexer", "indexer", ix.Title, "err", err)
			continue
		}
		read++
		if gap {
			slog.Warn("rss sync did not reach the previous sync's releases; a search may be needed", "indexer", ix.Title)
		}
		releases = append(releases, rs...)
	}
	if read == 0 {
		if len(errs) == 0 {
			errs = append(errs, errors.New("no indexer could be read"))
		}
		return errors.Join(errs...)
	}
	rules := j.Rules()
	if rules == nil {
		return errors.New("no rules loaded")
	}
	lib, err := decide.Load(ctx, j.Store.Q, j.SceneMappings(ctx), j.now().Add(-14*24*time.Hour))
	if err != nil {
		return err
	}
	lib.DropOutside(j.Outside)
	eng := &decide.Engine{Lib: lib, Profiles: rules.Profiles, Sizes: rules.Sizes, Now: j.Now}
	var ds []*decide.Decision
	for _, r := range releases {
		d := decideRSS(eng, r)
		if ix, ok := j.Indexer.ByTitle(r.Indexer); ok && d.ItemID() != 0 && !ix.Serves(d.Library()) {
			continue // the indexer is not used for that item's library
		}
		ds = append(ds, d)
	}
	picked, err := j.grabBest(ctx, eng, ds)
	if err != nil {
		return err
	}
	matched := 0
	for _, d := range ds {
		if d.ItemID() != 0 {
			matched++
		}
	}
	slog.Info("rss sync", "indexers", len(ixs), "read", read, "skipped", skipped, "failed", len(errs),
		"releases", len(releases), "matched", matched, "grabbed", len(picked))
	return nil
}

// decideRSS decides a release of the combined feed as the kind its
// categories give; without one, as a series and, matching none, as a movie.
func decideRSS(eng *decide.Engine, r indexer.Release) *decide.Decision {
	if kind := indexer.KindOf(r); kind != "" {
		return eng.Decide(r, kind)
	}
	if d := eng.Decide(r, "series"); d.ItemID() != 0 {
		return d
	}
	return eng.Decide(r, "movie")
}

// grabBest grabs the best decisions under the grab lock, deciding the
// accepted ones again against grabs made since the library was loaded (a
// search may have grabbed the same episode meanwhile).
func (j *RSS) grabBest(ctx context.Context, eng *decide.Engine, ds []*decide.Decision) ([]*decide.Decision, error) {
	grabMu.Lock()
	defer grabMu.Unlock()
	grabs, err := decide.LoadGrabs(ctx, j.Store.Q, j.now().Add(-14*24*time.Hour))
	if err != nil {
		return nil, err
	}
	eng.Lib.Grabs = grabs
	for i, d := range ds {
		if d.Accepted() {
			ds[i] = eng.Redecide(d)
		}
	}
	return eng.Select(ds, func(d *decide.Decision) bool {
		if err := j.Grab(ctx, d); err != nil {
			slog.Warn("grab failed, trying the next release", "title", d.Release.Title, "err", err)
			return false
		}
		return true
	}), nil
}

// recordDownload inserts the downloads row of a grab.
func recordDownload(ctx context.Context, st *store.Store, at time.Time, client, clientID, state string, d *decide.Decision, by string) (int64, error) {
	rel, _ := json.Marshal(d.Release)
	info, _ := json.Marshal(map[string]any{"quality": d.Parsed.Quality, "languages": d.Languages,
		"group": d.Parsed.Group, "releaseTitle": d.Parsed.ReleaseTitle, "score": d.Score, "formats": d.Formats})
	target, _ := json.Marshal(decide.Target{EpisodeIDs: d.EpisodeIDs()})
	return st.Q.InsertDownload(ctx, db.InsertDownloadParams{Client: client, ClientID: clientID, ReleaseJson: string(rel),
		DecisionJson: string(info), ItemID: store.NullID(d.ItemID()), TargetJson: string(target), State: state,
		GrabbedAt: at.UTC().Format(time.RFC3339), GrabbedBy: by})
}
