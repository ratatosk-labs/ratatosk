// Package webhooks sends file changes to other services as Sonarr and Radarr
// webhooks (their JSON, the fields media servers read), so a media server's
// Sonarr/Radarr webhook endpoint takes them as they are.
// Deliveries follow the history: each webhook keeps the last row it handled.
package webhooks

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"ratatosk/internal/auth"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// Triggers, as Sonarr and Radarr name them.
const (
	OnImport     = "import"     // a download or manual import added a file (Sonarr's On Import)
	OnUpgrade    = "upgrade"    // an import replaced files (On Upgrade)
	OnRename     = "rename"     // files or a folder renamed or moved (On Rename)
	OnFileDelete = "fileDelete" // a file removed (On Episode File Delete / On Movie File Delete)
	OnDelete     = "delete"     // a series or movie deleted (On Series Delete / On Movie Delete)
)

// Triggers lists every trigger, in the order the UI shows them.
var Triggers = []string{OnImport, OnUpgrade, OnRename, OnFileDelete, OnDelete}

// maxAge: rows older than this are skipped, not sent late (after a long
// outage the receiver's own scan has found them).
const maxAge = 24 * time.Hour

// backoff after failed deliveries, as the indexers' (cut short).
var backoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}

var (
	ErrNotFound = errors.New("no such webhook")
	ErrName     = errors.New("a webhook with that name exists")
)

// Invalid is a refused input or a failed delivery: the admin's to fix (400).
type Invalid string

func (e Invalid) Error() string { return string(e) }

func invalid(format string, a ...any) error { return Invalid(fmt.Sprintf(format, a...)) }

// Hook is a webhook as the Integrations page shows it: never the URL itself,
// which often carries a token.
type Hook struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Site      string   `json:"site"` // scheme and host
	Events    []string `json:"events"`
	LastAt    string   `json:"lastAt,omitempty"` // last delivery
	LastError string   `json:"lastError,omitempty"`
	RetryAt   string   `json:"retryAt,omitempty"`
}

// Input creates or changes a webhook; URL "" keeps the stored one.
type Input struct {
	Name   string   `json:"name"`
	URL    string   `json:"url"`
	Events []string `json:"events"`
}

type Manager struct {
	Store   *store.Store
	HTTP    *http.Client
	Version string

	aead cipher.AEAD
	mu   sync.Mutex // one delivery pass at a time; guards fails and retry
	// failures in a row and the next try, per webhook
	fails map[int64]int
	retry map[int64]time.Time
	now   func() time.Time
}

// New makes a manager; URLs are sealed with a key derived from the session key.
func New(st *store.Store, sessionKey []byte, hc *http.Client, version string) (*Manager, error) {
	aead, err := auth.NewAEAD(sessionKey, "ratatosk webhooks")
	if err != nil {
		return nil, err
	}
	return &Manager{Store: st, HTTP: hc, Version: version, aead: aead,
		fails: map[int64]int{}, retry: map[int64]time.Time{}, now: time.Now}, nil
}

func (m *Manager) seal(name, v string) string {
	nonce := make([]byte, m.aead.NonceSize())
	rand.Read(nonce)
	return base64.StdEncoding.EncodeToString(m.aead.Seal(nonce, nonce, []byte(v), []byte(name)))
}

func (m *Manager) open(id int64, sealed string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(sealed)
	n := m.aead.NonceSize()
	if err != nil || len(b) < n {
		return "", errors.New("malformed")
	}
	v, err := m.aead.Open(nil, b[:n], b[n:], []byte(fmt.Sprint(id)))
	return string(v), err
}

type row struct {
	id                         int64
	name, url, lastAt, lastErr string
	events                     []string
	after                      int64
}

func (m *Manager) rows(ctx context.Context, where string, args ...any) ([]row, error) {
	rs, err := m.Store.DB.QueryContext(ctx, `SELECT id, name, url, events, after, last_at, last_error FROM webhooks `+where+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		var events string
		if err := rs.Scan(&r.id, &r.name, &r.url, &events, &r.after, &r.lastAt, &r.lastErr); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(events), &r.events)
		out = append(out, r)
	}
	return out, rs.Err()
}

// List lists the webhooks.
func (m *Manager) List(ctx context.Context) ([]Hook, error) {
	rs, err := m.rows(ctx, "")
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Hook{}
	for _, r := range rs {
		h := Hook{ID: r.id, Name: r.name, Events: r.events, LastAt: r.lastAt, LastError: r.lastErr}
		if u, err := m.open(r.id, r.url); err == nil {
			h.Site = site(u)
		} else {
			h.LastError = "its URL cannot be read (the session key changed?): set it again"
		}
		if t := m.retry[r.id]; t.After(m.now()) {
			h.RetryAt = t.UTC().Format(time.RFC3339)
		}
		out = append(out, h)
	}
	return out, nil
}

// site is a URL's scheme and host, shown in place of the URL.
func site(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return invalid("the URL must be an http or https address")
	}
	return nil
}

func (in *Input) check(create bool) error {
	in.Name, in.URL = strings.TrimSpace(in.Name), strings.TrimSpace(in.URL)
	switch {
	case in.Name == "" || len(in.Name) > 64:
		return invalid("a webhook needs a name (at most 64 characters)")
	case create && in.URL == "":
		return invalid("a webhook needs a URL")
	case len(in.Events) == 0:
		return invalid("pick at least one trigger")
	}
	if in.URL != "" {
		if err := checkURL(in.URL); err != nil {
			return err
		}
	}
	for _, e := range in.Events {
		if !slices.Contains(Triggers, e) {
			return invalid("unknown trigger %q", e)
		}
	}
	slices.Sort(in.Events)
	in.Events = slices.Compact(in.Events)
	return nil
}

func unique(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrName
	}
	return err
}

// Create adds a webhook. It starts from now: nothing that happened before is sent.
func (m *Manager) Create(ctx context.Context, a library.Actor, in Input) (int64, error) {
	if err := in.check(true); err != nil {
		return 0, err
	}
	last, err := m.Store.Q.LastHistoryID(ctx)
	if err != nil {
		return 0, err
	}
	events, _ := json.Marshal(in.Events)
	var id int64
	err = m.tx(ctx, a, "webhook.created", in.Name, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO webhooks (name, url, events, after, created_at) VALUES (?, '', ?, ?, ?)`,
			in.Name, string(events), last, m.now().UTC().Format(time.RFC3339))
		if err != nil {
			return unique(err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE webhooks SET url = ? WHERE id = ?`, m.seal(fmt.Sprint(id), in.URL), id)
		return err
	})
	return id, err
}

// Update changes a webhook's name, triggers and, when given, its URL.
func (m *Manager) Update(ctx context.Context, a library.Actor, id int64, in Input) error {
	if err := in.check(false); err != nil {
		return err
	}
	events, _ := json.Marshal(in.Events)
	err := m.tx(ctx, a, "webhook.changed", in.Name, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE webhooks SET name = ?, events = ? WHERE id = ?`, in.Name, string(events), id)
		if err != nil {
			return unique(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if in.URL != "" {
			_, err = tx.ExecContext(ctx, `UPDATE webhooks SET url = ? WHERE id = ?`, m.seal(fmt.Sprint(id), in.URL), id)
		}
		return err
	})
	if err == nil && in.URL != "" { // a new address is tried at once
		m.mu.Lock()
		delete(m.retry, id)
		delete(m.fails, id)
		m.mu.Unlock()
	}
	return err
}

// Delete removes a webhook.
func (m *Manager) Delete(ctx context.Context, a library.Actor, id int64) error {
	rs, err := m.rows(ctx, "WHERE id = ?", id)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		return ErrNotFound
	}
	return m.tx(ctx, a, "webhook.removed", rs[0].name, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id)
		return err
	})
}

// tx runs f and writes its history row (the name, never the URL).
func (m *Manager) tx(ctx context.Context, a library.Actor, action, name string, f func(*sql.Tx) error) error {
	tx, err := m.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"name": name})
	if err := m.Store.Q.WithTx(tx).InsertHistory(ctx, db.InsertHistoryParams{At: m.now().UTC().Format(time.RFC3339),
		Actor: a.ID, ActorName: a.Name, Action: action, DataJson: string(body)}); err != nil {
		return err
	}
	return m.Store.Commit(tx)
}

// Test sends a Test event to a URL, or to a stored webhook's when raw is "".
func (m *Manager) Test(ctx context.Context, id int64, raw string) error {
	if raw = strings.TrimSpace(raw); raw == "" {
		rs, err := m.rows(ctx, "WHERE id = ?", id)
		if err != nil {
			return err
		}
		if len(rs) == 0 {
			return ErrNotFound
		}
		if raw, err = m.open(id, rs[0].url); err != nil {
			return invalid("its URL cannot be read: set it again")
		}
	} else if err := checkURL(raw); err != nil {
		return err
	}
	return m.post(ctx, raw, map[string]any{"eventType": "Test", "instanceName": "ratatosk"})
}

// post sends one event. Errors never name the URL.
func (m *Manager) post(ctx context.Context, raw string, body any) error {
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, raw, bytes.NewReader(b))
	if err != nil {
		return invalid("the URL is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ratatosk/"+m.Version)
	resp, err := m.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return invalid("not delivered: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return invalid("not delivered: the receiver answered %s", resp.Status)
	}
	return nil
}

// Run delivers new history rows to the webhooks as they are committed until ctx ends. The
// ticker retries deliveries whose backoff has ended.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	wake := m.Store.Changed()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-wake:
		}
		wake = m.Store.Changed() // before delivering: a row committed meanwhile runs it again
		if err := m.Deliver(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("webhooks", "err", err)
		}
	}
}

// Deliver sends each webhook what happened since its last row, in order. A
// failed delivery stops that webhook until its backoff ends; it is sent again then.
func (m *Manager) Deliver(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	last, err := m.Store.Q.LastHistoryID(ctx)
	if err != nil {
		return err
	}
	rs, err := m.rows(ctx, "WHERE after < ?", last)
	if err != nil {
		return err
	}
	items := map[int64]*db.Item{}
	for _, r := range rs {
		if m.retry[r.id].After(m.now()) {
			continue
		}
		raw, err := m.open(r.id, r.url)
		if err != nil {
			continue // shown on the page; it waits to be set again
		}
		if err := m.deliver(ctx, r, raw, items); err != nil {
			n := min(m.fails[r.id], len(backoff)-1)
			m.fails[r.id]++
			m.retry[r.id] = m.now().Add(backoff[n])
			slog.Warn("webhook not delivered", "webhook", r.name, "err", err, "retry", backoff[n])
			m.Store.DB.ExecContext(ctx, `UPDATE webhooks SET last_at = ?, last_error = ? WHERE id = ?`,
				m.now().UTC().Format(time.RFC3339), err.Error(), r.id)
			continue
		}
		delete(m.fails, r.id)
		delete(m.retry, r.id)
	}
	return nil
}

func (m *Manager) deliver(ctx context.Context, r row, raw string, items map[int64]*db.Item) error {
	for {
		hs, err := m.Store.Q.ListHistoryAfter(ctx, db.ListHistoryAfterParams{ID: r.after, Limit: 100})
		if err != nil || len(hs) == 0 {
			return err
		}
		for _, h := range hs {
			if at, err := time.Parse(time.RFC3339, h.At); err != nil || m.now().Sub(at) <= maxAge {
				for _, e := range m.events(ctx, h, items) {
					if !slices.Contains(r.events, e.trigger) {
						continue
					}
					if err := m.post(ctx, raw, e.body); err != nil {
						return err
					}
					if _, err := m.Store.DB.ExecContext(ctx, `UPDATE webhooks SET after = ?, last_at = ?, last_error = '' WHERE id = ?`,
						h.ID-1, m.now().UTC().Format(time.RFC3339), r.id); err != nil { // a row's later events go again on a crash: at least once
						return err
					}
				}
			}
			r.after = h.ID
		}
		if _, err := m.Store.DB.ExecContext(ctx, `UPDATE webhooks SET after = ? WHERE id = ?`, r.after, r.id); err != nil {
			return err
		}
	}
}

type event struct {
	trigger string
	body    map[string]any
}

// events are the webhook events of one history row.
func (m *Manager) events(ctx context.Context, h db.History, items map[int64]*db.Item) []event {
	var d struct {
		Path, From, To, Title, Reason, FromPath string
		FromItem                                int64
		DeleteFiles                             bool
		Replaced                                []string
	}
	json.Unmarshal([]byte(h.DataJson), &d)
	item := func(id int64) *db.Item {
		if it, ok := items[id]; ok {
			return it
		}
		it, err := m.Store.Q.GetItem(ctx, id)
		if err != nil { // deleted since: its delete row tells
			items[id] = nil
			return nil
		}
		items[id] = &it
		return &it
	}
	var it *db.Item
	if h.ItemID.Valid {
		it = item(h.ItemID.Int64)
	}
	kind, _, _ := strings.Cut(h.Action, ".")
	switch h.Action {
	case "series.deleted", "movie.deleted": // the item is gone: the row has its title and folder
		b := map[string]any{"eventType": "SeriesDelete", "instanceName": "ratatosk", "deletedFiles": d.DeleteFiles}
		if kind == "movie" {
			b["eventType"] = "MovieDelete"
			b["movie"] = map[string]any{"id": h.ItemID.Int64, "title": d.Title, "folderPath": d.Path, "path": d.Path}
		} else {
			b["series"] = map[string]any{"id": h.ItemID.Int64, "title": d.Title, "path": d.Path}
		}
		return []event{{OnDelete, b}}
	}
	if it == nil {
		return nil
	}
	base := func(eventType string) map[string]any {
		b := map[string]any{"eventType": eventType, "instanceName": "ratatosk"}
		ids := func(m map[string]any) map[string]any {
			if it.TvdbID.Valid {
				m["tvdbId"] = it.TvdbID.Int64
			}
			if it.TmdbID.Valid {
				m["tmdbId"] = it.TmdbID.Int64
			}
			if it.ImdbID.Valid {
				m["imdbId"] = it.ImdbID.String
			}
			return m
		}
		if it.Kind == "movie" {
			b["movie"] = ids(map[string]any{"id": it.ID, "title": it.Title, "year": it.Year.Int64, "folderPath": it.Path, "path": it.Path})
		} else {
			b["series"] = ids(map[string]any{"id": it.ID, "title": it.Title, "year": it.Year.Int64, "path": it.Path, "type": cmpStr(it.SeriesType.String, "standard")})
		}
		return b
	}
	file := func(rel string) map[string]any {
		f := map[string]any{"relativePath": rel, "path": filepath.Join(it.Path, rel)}
		if h.FileID.Valid {
			f["id"] = h.FileID.Int64
		}
		return f
	}
	fileKey, renamedKey := "episodeFile", "renamedEpisodeFiles"
	if it.Kind == "movie" {
		fileKey, renamedKey = "movieFile", "renamedMovieFiles"
	}
	switch h.Action {
	case "file.imported", "download.imported":
		if d.Path == "" {
			return nil
		}
		b := base("Download")
		b[fileKey] = file(d.Path)
		b["isUpgrade"] = len(d.Replaced) > 0
		gone := []map[string]any{}
		for _, rel := range d.Replaced {
			gone = append(gone, map[string]any{"relativePath": rel, "path": filepath.Join(it.Path, rel)})
		}
		b["deletedFiles"] = gone
		if len(d.Replaced) > 0 {
			return []event{{OnUpgrade, b}}
		}
		return []event{{OnImport, b}}
	case "file.removed":
		if d.Path == "" || d.Reason == "upgrade" { // an upgrade's import names the files it replaced
			return nil
		}
		b := base("EpisodeFileDelete")
		if it.Kind == "movie" {
			b["eventType"] = "MovieFileDelete"
		}
		b[fileKey] = file(d.Path)
		b["deleteReason"] = "manual"
		if d.Reason == "missing on disk" {
			b["deleteReason"] = "missingFromDisk"
		}
		return []event{{OnFileDelete, b}}
	case "file.renamed":
		b := base("Rename")
		f := file(d.To)
		f["previousRelativePath"], f["previousPath"] = d.From, filepath.Join(it.Path, d.From)
		b[renamedKey] = []map[string]any{f}
		return []event{{OnRename, b}}
	case "file.reassigned":
		from := item(d.FromItem)
		if d.FromItem == it.ID || from == nil || d.FromPath == "" {
			return nil
		}
		b := base("Rename")
		f := file(d.Path)
		f["previousPath"] = filepath.Join(from.Path, d.FromPath)
		b[renamedKey] = []map[string]any{f}
		return []event{{OnRename, b}}
	case "series.moved", "movie.moved":
		if d.From == "" || d.From == d.To || d.To != it.Path {
			return nil // not a folder change, or moved again since (that row tells)
		}
		files, err := m.Store.Q.ListFiles(ctx, it.ID)
		if err != nil {
			return nil
		}
		b := base("Rename")
		var renamed []map[string]any
		for _, f := range files {
			renamed = append(renamed, map[string]any{"id": f.ID, "relativePath": f.RelPath, "path": filepath.Join(d.To, f.RelPath),
				"previousRelativePath": f.RelPath, "previousPath": filepath.Join(d.From, f.RelPath)})
		}
		b[renamedKey] = renamed
		return []event{{OnRename, b}}
	}
	return nil
}

func cmpStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
