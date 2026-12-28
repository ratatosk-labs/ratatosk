package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/download"
	"ratatosk/internal/importer"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
	"ratatosk/internal/metrics"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

var (
	grabsTotal    = metrics.NewCounter("ratatosk_grabs_total", "Releases sent to a download client")
	importsTotal  = metrics.NewCounter("ratatosk_imports_total", "Downloads imported")
	failuresTotal = metrics.NewCounter("ratatosk_download_failures_total", "Downloads that failed in the client")
	queueSize     = metrics.NewGauge("ratatosk_queue_size", "Downloads not yet imported")
)

// Grabber sends a release to the first configured download client
// (Sonarr DownloadService with UsenetClientBase: the NZB is fetched,
// validated and uploaded).
type Grabber struct {
	Store   *store.Store
	Config  func() *config.Config
	Indexer *indexer.Client // fetches the NZB, under the indexer's grab limit
	HTTP    *http.Client
	Now     func() time.Time
}

func (g *Grabber) now() time.Time {
	if g.Now == nil {
		return time.Now().UTC()
	}
	return g.Now().UTC()
}

func category(c config.Client, d *decide.Decision) string {
	switch {
	case d.Kind == "movie":
		return c.Category.Movie
	case d.Series != nil && d.Series.Type == "anime":
		return c.Category.Anime
	}
	return c.Category.Series
}

var errNoClient = errors.New("no download client is configured")

// Grab sends a release for the system (RSS, automatic search).
func (g *Grabber) Grab(ctx context.Context, d *decide.Decision) error {
	return g.GrabAs(ctx, d, library.System)
}

// GrabAs sends a release on behalf of a.
func (g *Grabber) GrabAs(ctx context.Context, d *decide.Decision, a library.Actor) error {
	cfg := g.Config()
	if len(cfg.Clients) == 0 {
		return errNoClient
	}
	c := cfg.Clients[0]
	if a == library.System { // before the fetch, which counts against the indexer's grabs, and after it
		if err := g.stillMonitored(ctx, d); err != nil {
			return err
		}
	}
	nzb, err := g.Indexer.Download(ctx, d.Release, func(ctx context.Context, u string) ([]byte, error) {
		return download.FetchNZB(ctx, g.HTTP, u)
	})
	if err != nil {
		return err
	}
	if a == library.System {
		if err := g.stillMonitored(ctx, d); err != nil {
			return err
		}
	}
	name := strings.NewReplacer(`\`, "+", "/", "+", "<", "", ">", "", "?", "!", "*", "-", "|", "", `"`, "", ":", "-").
		Replace(d.Release.Title) + ".nzb"
	id, err := download.New(c, cfg.Secrets.Clients[c.Name], g.HTTP).Add(ctx, nzb, name, category(c, d))
	if err != nil {
		return err
	}
	at := g.now()
	dlID, err := recordDownload(ctx, g.Store, at, c.Name, id, "queued", d, a.ID)
	if err != nil {
		return err
	}
	grabsTotal.Add(1)
	data, _ := json.Marshal(map[string]any{"download": dlID, "release": d.Release.Title, "indexer": d.Release.Indexer,
		"client": c.Name, "quality": d.Parsed.Quality.Name, "score": d.Score})
	slog.Info("grabbed", "title", d.Release.Title, "client", c.Name, "score", d.Score)
	return g.Store.Q.InsertHistory(ctx, db.InsertHistoryParams{At: at.Format(time.RFC3339), Actor: a.ID, ActorName: a.Name,
		Action: "release.grabbed", ItemID: store.NullID(d.ItemID()), DataJson: string(data)})
}

// Queue polls the download clients and handles finished downloads:
// completed ones are imported and removed from the client, failed ones are
// blocklisted and removed (Sonarr's completed/failed download handling with
// "remove completed/failed downloads" on).
type Queue struct {
	Store    *store.Store
	Config   func() *config.Config
	HTTP     *http.Client
	Importer *importer.Importer
	Now      func() time.Time
	// Redownload searches again for a failed download's targets (nil: no search).
	Redownload func(ctx context.Context, itemID int64, episodeIDs []int64) error
}

// Download errors that are retried on the next poll start with this prefix;
// anything else waits for the admin.
const waitingPrefix = "waiting: "

func (j *Queue) now() time.Time {
	if j.Now == nil {
		return time.Now().UTC()
	}
	return j.Now().UTC()
}

func (j *Queue) Run(ctx context.Context) error {
	rows, err := j.Store.Q.ListActiveDownloads(ctx)
	if err != nil {
		return err
	}
	queueSize.Set(float64(len(rows)))
	if len(rows) == 0 {
		return nil
	}
	cfg := j.Config()
	byClient := map[string][]db.Download{}
	for _, r := range rows {
		byClient[r.Client] = append(byClient[r.Client], r)
	}
	var errs []error
	for _, c := range cfg.Clients {
		if len(byClient[c.Name]) == 0 {
			continue
		}
		client := download.New(c, cfg.Secrets.Clients[c.Name], j.HTTP)
		items, err := client.Items(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("client %s: %w", c.Name, err))
			continue
		}
		byID := map[string]download.Item{}
		for _, it := range items {
			byID[it.ID] = it
		}
		for _, r := range byClient[c.Name] {
			if err := j.handle(ctx, cfg, client, r, byID); err != nil {
				errs = append(errs, fmt.Errorf("download %d: %w", r.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (j *Queue) setState(ctx context.Context, r db.Download, state, msg string) error {
	if state == r.State && msg == r.Error {
		return nil
	}
	if msg != r.Error && msg != "" {
		slog.Warn("download", "id", r.ID, "state", state, "msg", msg)
	}
	return j.Store.Q.SetDownloadState(ctx, db.SetDownloadStateParams{ID: r.ID, State: state, Error: msg})
}

func (j *Queue) handle(ctx context.Context, cfg *config.Config, client download.Client, r db.Download, items map[string]download.Item) error {
	it, ok := items[r.ClientID]
	if !ok {
		return j.setState(ctx, r, "failed", "removed from the download client")
	}
	switch it.Status {
	case download.Queued:
		return j.setState(ctx, r, "queued", "")
	case download.Paused:
		return j.setState(ctx, r, "queued", "paused in the download client")
	case download.Downloading:
		return j.setState(ctx, r, "downloading", it.Message)
	case download.Warning:
		return j.setState(ctx, r, "downloading", "download client warning: "+it.Message)
	case download.Failed:
		return j.fail(ctx, client, r, it)
	}
	if r.State == "completed" && r.Error != "" && !strings.HasPrefix(r.Error, waitingPrefix) {
		return nil // needs manual import
	}
	if err := j.setState(ctx, r, "importing", r.Error); err != nil {
		return err
	}
	r.State = "importing"
	dir := importer.LocalPath(cfg, it.OutputPath)
	out, err := j.Importer.Import(ctx, r, dir)
	switch {
	case err != nil:
		return j.setState(ctx, r, "completed", waitingPrefix+"import failed: "+err.Error())
	case out.Fail != "":
		it.Message = out.Fail
		return j.fail(ctx, client, r, it)
	case out.Complete:
		if err := j.setState(ctx, r, "imported", strings.Join(out.Rejected, "; ")); err != nil {
			return err
		}
		importsTotal.Add(1)
		slog.Info("imported", "id", r.ID, "files", out.Imported)
		if err := client.Remove(ctx, r.ClientID, true); err != nil {
			return fmt.Errorf("remove from client: %w", err)
		}
		// NZBGet keeps the files of removed history items. Only a folder (or
		// file) named after the job is deleted, never a category folder.
		if jobFolder(cfg.Paths.Downloads, dir, it.Title) {
			return os.RemoveAll(dir)
		}
		slog.Warn("download folder left in place", "id", r.ID, "path", dir)
		return nil
	case out.Temporary:
		return j.setState(ctx, r, "completed", waitingPrefix+strings.Join(out.Rejected, "; "))
	default:
		return j.setState(ctx, r, "completed", "needs manual import: "+strings.Join(out.Rejected, "; "))
	}
}

// jobFolder says dir may be deleted as a job's download: inside downloads, not
// downloads itself, and named after the job (an empty name names nothing).
func jobFolder(downloads, dir, title string) bool {
	rel, ok := config.Within(downloads, dir)
	base := filepath.Base(dir)
	if !ok || rel == "." || title == "" || !strings.HasPrefix(base, title) {
		return false
	}
	// the name itself, or with a suffix (".1" for a duplicate, ".mkv" for a lone file), never a longer word ("t" is not "tv")
	rest := base[len(title):]
	return rest == "" || strings.ContainsRune(". ([", rune(rest[0]))
}

// fail blocklists the release and removes it from the client
// (FailedDownloadService), then searches again for its targets.
func (j *Queue) fail(ctx context.Context, client download.Client, r db.Download, it download.Item) error {
	var rel struct {
		Title   string `json:"title"`
		Indexer string `json:"indexer"`
		GUID    string `json:"guid"`
	}
	json.Unmarshal([]byte(r.ReleaseJson), &rel)
	msg := it.Message
	if msg == "" {
		msg = "failed in the download client"
	}
	at := j.now().Format(time.RFC3339)
	if r.ItemID.Valid {
		if err := j.Store.Q.InsertBlocklist(ctx, db.InsertBlocklistParams{ItemID: r.ItemID.Int64, ReleaseTitle: rel.Title,
			Indexer: rel.Indexer, Guid: rel.GUID, Reason: msg, At: at, Actor: library.System.ID}); err != nil {
			return err
		}
	}
	if err := j.setState(ctx, r, "failed", msg); err != nil {
		return err
	}
	failuresTotal.Add(1)
	data, _ := json.Marshal(map[string]any{"download": r.ID, "release": rel.Title, "message": msg})
	if err := j.Store.Q.InsertHistory(ctx, db.InsertHistoryParams{At: at, Actor: library.System.ID, Action: "download.failed",
		ItemID: r.ItemID, DataJson: string(data)}); err != nil {
		return err
	}
	if err := client.Remove(ctx, r.ClientID, true); err != nil {
		return err
	}
	if j.Redownload != nil && r.ItemID.Valid {
		var t decide.Target
		json.Unmarshal([]byte(r.TargetJson), &t)
		if err := j.Redownload(ctx, r.ItemID.Int64, t.EpisodeIDs); err != nil {
			slog.Warn("search after failed download", "id", r.ID, "err", err)
		}
	}
	return nil
}

// stillMonitored reads an automatic grab's item and episodes again: it was
// decided on a copy of the library loaded before the NZB fetches, and an
// admin may have unmonitored them since.
func (g *Grabber) stillMonitored(ctx context.Context, d *decide.Decision) error {
	it, err := g.Store.Q.GetItem(ctx, d.ItemID())
	if err != nil {
		return err
	}
	if !it.Monitored {
		return fmt.Errorf("%s is no longer monitored", it.Title)
	}
	for _, id := range d.EpisodeIDs() {
		ep, err := g.Store.Q.GetEpisode(ctx, id)
		if err != nil {
			return err
		}
		if !ep.Monitored {
			return fmt.Errorf("%s S%02dE%02d is no longer monitored", it.Title, ep.Season, ep.Number)
		}
	}
	return nil
}
