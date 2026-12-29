// Package profiles keeps the quality profiles picked on the Profiles page:
// TRaSH profiles per library, each at the TRaSH commit it was
// adopted at, with format score overrides. They are used when the config
// file has no profiles section, by filling the parsed config (an Overlay), so
// everything downstream sees ordinary config profiles.
package profiles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/library"
	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// Selection is a TRaSH profile in use by a library.
type Selection struct {
	Library   string         `json:"library"`
	TrashID   string         `json:"trashId"`
	Name      string         `json:"name"` // what items refer to; TRaSH's name when picked
	Ref       string         `json:"ref"`  // TRaSH commit
	Adopted   time.Time      `json:"adopted"`
	Default   bool           `json:"default"`
	Stopped   bool           `json:"stopped,omitempty"`   // not in use; kept for its overrides
	Overrides map[string]int `json:"overrides,omitempty"` // format trash_id -> score
}

// recommended are TRaSH's suggested starting profiles (by trash_id, which
// TRaSH keeps stable): picked on the first start.
var recommended = []struct{ library, app, id string }{
	{"series", "series", "72dae194fc92bf828f32cde7744e51a1"}, // WEB-1080p
	{"anime", "series", "20e0fc959f1f1704bed501f23bdae76f"},  // [Anime] Remux-1080p
	{"movie", "movie", "d1d67249d3890e49bc12e275d989a7e9"},   // HD Bluray + WEB
}

// ErrInvalid marks a change the admin has to correct (400).
var ErrInvalid = errors.New("invalid")

// ErrFileManaged: the config file has profiles, the page is read-only (409).
var ErrFileManaged = errors.New("the profiles are set in the config file")

type invalidError string

func (e invalidError) Error() string      { return string(e) }
func (invalidError) Is(target error) bool { return target == ErrInvalid }

func invalid(format string, args ...any) error { return invalidError(fmt.Sprintf(format, args...)) }

// Manager reads and changes the selections.
type Manager struct {
	Store    *store.Store
	HTTP     *http.Client
	CacheDir string          // TRaSH commits are cached under it (cf.Fetch)
	Cur      *config.Current // set once the config is loaded
	Now      func() time.Time

	sel atomic.Pointer[[]Selection] // read by Overlay without locks (it runs inside a reload)
	mu  sync.Mutex                  // changes one at a time

	headMu sync.Mutex
	head   Head
}

// Head is the newest TRaSH commit seen by the daily check.
type Head struct {
	Ref     string    `json:"ref,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
	Error   string    `json:"error,omitempty"`
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

func app(lib string) string {
	if lib == "movie" {
		return "movie"
	}
	return "series"
}

// Init loads the selections. A library that is on (has a root) without a
// profile in use gets TRaSH's recommended one at the repository's current
// commit: all three on the first start, a library turned on later at the
// next start. Otherwise it reads TRaSH's newest commit now, so the page offers
// updates from the start; without TRaSH it starts anyway and the daily check
// tries again.
func (m *Manager) Init(ctx context.Context, cfg *config.Config) error {
	sels, err := m.load(ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, lib := range cfg.Libraries() {
		if !slices.ContainsFunc(sels, func(s Selection) bool { return s.Library == lib && !s.Stopped }) {
			missing = append(missing, lib)
		}
	}
	if len(missing) > 0 {
		if sels, err = m.recommend(ctx, cfg.Trash.Repo, sels, missing); err != nil {
			return fmt.Errorf("picking TRaSH's recommended profiles: %w", err)
		}
		m.sel.Store(&sels)
		return nil
	}
	m.sel.Store(&sels)
	if err := m.check(ctx, cfg.Trash.Repo); err != nil {
		slog.Warn("profiles: TRaSH's newest commit unknown until the next check", "err", err)
	}
	return nil
}

// recommend adds TRaSH's recommended profile, as the default, to each library in libs.
func (m *Manager) recommend(ctx context.Context, repo string, sels []Selection, libs []string) ([]Selection, error) {
	ref, err := ResolveHead(ctx, m.HTTP, repo)
	if err != nil {
		return nil, err
	}
	dir, err := cf.Fetch(ctx, m.HTTP, m.CacheDir, repo, ref)
	if err != nil {
		return nil, err
	}
	trash, err := cf.LoadBoth(dir)
	if err != nil {
		return nil, err
	}
	for _, r := range recommended {
		if !slices.Contains(libs, r.library) {
			continue
		}
		tp := trash[r.app].Profiles[r.id]
		if tp == nil {
			return nil, fmt.Errorf("TRaSH has no profile %s for %s any more", r.id, r.library)
		}
		for k := range sels { // a profile kept for its overrides gives up the default
			if sels[k].Library == r.library {
				sels[k].Default = false
			}
		}
		if k := find(sels, r.library, r.id); k >= 0 { // used before: back in use
			sels[k].Stopped, sels[k].Default, sels[k].Ref, sels[k].Adopted = false, true, ref, m.now()
			continue
		}
		sels = append(sels, Selection{Library: r.library, TrashID: r.id, Ref: ref, Adopted: m.now(), Default: true,
			Name: uniqueName(sels, tp.Name, r.library)})
	}
	if err := m.save(ctx, sels, library.System, "profile.recommended", map[string]any{"ref": ref, "libraries": libs}); err != nil {
		return nil, err
	}
	m.setHead(Head{Ref: ref, Checked: m.now()})
	slog.Info("profiles: picked TRaSH's recommended profiles", "ref", ref, "libraries", libs)
	return sels, nil
}

// Overlay fills a config without profiles from the selections.
func (m *Manager) Overlay(c *config.Config) error {
	if !c.ProfilesManaged {
		return nil
	}
	p := m.sel.Load()
	if p == nil || len(*p) == 0 {
		return errors.New("profiles: none picked yet; restart ratatosk to pick TRaSH's recommended ones")
	}
	return fill(c, *p)
}

func fill(c *config.Config, sels []Selection) error {
	c.Profiles, c.Defaults, c.Trash.Ref = map[string]config.Profile{}, config.Defaults{}, ""
	var newest time.Time
	for _, s := range sels {
		if s.Stopped || c.Paths.Roots.For(s.Library) == "" { // out of use, or its library is off
			continue
		}
		c.Profiles[s.Name] = profileOf(s)
		if s.Adopted.After(newest) || c.Trash.Ref == "" {
			newest, c.Trash.Ref = s.Adopted, s.Ref // size limits follow the newest commit in use
		}
		if s.Default {
			switch s.Library {
			case "series":
				c.Defaults.SeriesProfile = s.Name
			case "anime":
				c.Defaults.AnimeProfile = s.Name
			case "movie":
				c.Defaults.MovieProfile = s.Name
			}
		}
	}
	return nil
}

// Selections returns a copy of the current selections.
func (m *Manager) Selections() []Selection {
	if p := m.sel.Load(); p != nil {
		return clone(*p)
	}
	return nil
}

func clone(sels []Selection) []Selection {
	out := slices.Clone(sels)
	for i := range out {
		out[i].Overrides = maps.Clone(out[i].Overrides)
	}
	return out
}

// change applies fn to a copy of the selections like a config reload:
// resolved against TRaSH first, then saved with a history entry, then used.
func (m *Manager) change(ctx context.Context, a library.Actor, action string, data map[string]any, fn func([]Selection) ([]Selection, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Cur == nil || !m.Cur.Get().ProfilesManaged {
		return ErrFileManaged
	}
	next, err := fn(m.Selections())
	if err != nil {
		return err
	}
	err = m.Cur.Reapply(func(c *config.Config) error { return fill(c, next) }, func() error {
		if err := m.save(ctx, next, a, action, data); err != nil {
			return err
		}
		m.sel.Store(&next)
		return nil
	})
	if err != nil && !errors.Is(err, ErrInvalid) {
		return invalidError(err.Error()) // TRaSH does not resolve it: the admin picks otherwise
	}
	return err
}

func find(sels []Selection, lib, id string) int {
	return slices.IndexFunc(sels, func(s Selection) bool { return s.Library == lib && s.TrashID == id })
}

// uniqueName is name, or with the library added when another library uses it.
func uniqueName(sels []Selection, name, lib string) string {
	if slices.ContainsFunc(sels, func(s Selection) bool { return s.Name == name }) {
		return name + " (" + lib + ")"
	}
	return name
}

// Use adds a TRaSH profile to a library at the newest known commit (the
// first of a library becomes its default). A profile used before gets its
// kept overrides back.
func (m *Manager) Use(ctx context.Context, a library.Actor, lib, id string) error {
	return m.use(ctx, a, "profile.used", lib, id, false)
}

// SetDefault makes a profile its library's default (for new items, and for
// items whose profile goes), using it first when it is not in use.
func (m *Manager) SetDefault(ctx context.Context, a library.Actor, lib, id string) error {
	return m.use(ctx, a, "profile.default", lib, id, true)
}

func (m *Manager) use(ctx context.Context, a library.Actor, action, lib, id string, makeDefault bool) error {
	ref := m.catalogRef()
	libs, err := m.libs(ctx, ref)
	if err != nil {
		return err
	}
	return m.change(ctx, a, action, map[string]any{"library": lib, "trashId": id, "ref": ref}, func(sels []Selection) ([]Selection, error) {
		if !slices.Contains(m.Cur.Get().Libraries(), lib) {
			return nil, invalid("the %s library is off", lib)
		}
		i := find(sels, lib, id)
		switch {
		case i >= 0 && !sels[i].Stopped && !makeDefault:
			return nil, invalid("%s already uses %s", lib, sels[i].Name)
		case i >= 0 && sels[i].Stopped: // back in use: newest commit, kept name and overrides
			sels[i].Stopped, sels[i].Ref, sels[i].Adopted = false, ref, m.now()
		case i < 0:
			tp := libs[app(lib)].Profiles[id]
			if tp == nil {
				return nil, invalid("TRaSH has no such profile for %s", lib)
			}
			name := uniqueName(sels, tp.Name, lib)
			if slices.ContainsFunc(sels, func(s Selection) bool { return s.Name == name }) {
				return nil, invalid("the name %q is taken", name)
			}
			sels = append(sels, Selection{Library: lib, TrashID: id, Name: name, Ref: ref, Adopted: m.now()})
			i = len(sels) - 1
		}
		hasDefault := slices.ContainsFunc(sels, func(s Selection) bool { return s.Library == lib && s.Default })
		if makeDefault || !hasDefault {
			for j := range sels {
				if sels[j].Library == lib {
					sels[j].Default = j == i
				}
			}
		}
		return sels, nil
	})
}

// Stop takes a profile out of use; its items move to moveTo, another
// profile in use by the library ("": the default). Its overrides are kept for
// when it is used again.
func (m *Manager) Stop(ctx context.Context, a library.Actor, lib, id, moveTo string) error {
	data := map[string]any{"library": lib, "trashId": id, "moveTo": moveTo}
	return m.change(ctx, a, "profile.stopped", data, func(sels []Selection) ([]Selection, error) {
		i := find(sels, lib, id)
		switch {
		case i < 0 || sels[i].Stopped:
			return nil, invalid("%s does not use this profile", lib)
		case sels[i].Default:
			return nil, invalid("%s is the default of %s: make another profile the default first", sels[i].Name, lib)
		}
		if moveTo != "" {
			if !slices.ContainsFunc(sels, func(s Selection) bool { return s.Library == lib && !s.Stopped && s.Name == moveTo && s.TrashID != id }) {
				return nil, invalid("%q is not another profile %s uses", moveTo, lib)
			}
			// moved before the profile goes: should the change fail, they are on a profile in use anyway
			if err := m.moveItems(ctx, a, sels[i].Name, moveTo); err != nil {
				return nil, err
			}
		}
		if len(sels[i].Overrides) == 0 {
			return slices.Delete(sels, i, i+1), nil // nothing to keep
		}
		sels[i].Stopped = true
		return sels, nil
	})
}

// Update moves a profile to the newest TRaSH commit the daily check found.
func (m *Manager) Update(ctx context.Context, a library.Actor, lib, id string) error {
	ref := m.Head().Ref
	return m.change(ctx, a, "profile.updated", map[string]any{"library": lib, "trashId": id, "ref": ref}, func(sels []Selection) ([]Selection, error) {
		i := find(sels, lib, id)
		switch {
		case i < 0 || sels[i].Stopped:
			return nil, invalid("%s does not use this profile", lib)
		case ref == "" || ref == sels[i].Ref:
			return nil, invalid("no newer TRaSH commit for %s", sels[i].Name)
		}
		sels[i].Ref, sels[i].Adopted = ref, m.now()
		return sels, nil
	})
}

// SetOverride sets a format's score in a profile; nil removes the override.
func (m *Manager) SetOverride(ctx context.Context, a library.Actor, lib, id, format string, score *int) error {
	data := map[string]any{"library": lib, "trashId": id, "format": format, "score": score}
	return m.change(ctx, a, "profile.override", data, func(sels []Selection) ([]Selection, error) {
		i := find(sels, lib, id)
		if i < 0 {
			return nil, invalid("%s does not use this profile", lib)
		}
		if score == nil {
			delete(sels[i].Overrides, format)
			return sels, nil
		}
		libs, err := m.libs(ctx, sels[i].Ref)
		if err != nil {
			return nil, err
		}
		if libs[app(lib)].CFs[format] == nil {
			return nil, invalid("TRaSH has no such custom format")
		}
		if sels[i].Overrides == nil {
			sels[i].Overrides = map[string]int{}
		}
		sels[i].Overrides[format] = *score
		return sels, nil
	})
}

// ResetOverrides drops all of a profile's overrides: TRaSH's scores again.
func (m *Manager) ResetOverrides(ctx context.Context, a library.Actor, lib, id string) error {
	return m.change(ctx, a, "profile.reset", map[string]any{"library": lib, "trashId": id}, func(sels []Selection) ([]Selection, error) {
		i := find(sels, lib, id)
		if i < 0 {
			return nil, invalid("%s does not use this profile", lib)
		}
		sels[i].Overrides = nil
		if sels[i].Stopped {
			return slices.Delete(sels, i, i+1), nil // nothing left to keep
		}
		return sels, nil
	})
}

// moveItems puts every item on profile from onto profile to, with history.
func (m *Manager) moveItems(ctx context.Context, a library.Actor, from, to string) error {
	body, _ := json.Marshal(map[string]any{"profile": to, "from": from, "reason": "profile no longer used"})
	tx, err := m.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO history (at, actor, actor_name, action, item_id, data_json)
		SELECT ?, ?, ?, 'item.settings', id, ? FROM items WHERE profile = ?`, m.now().Format(time.RFC3339), a.ID, a.Name, string(body), from); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE items SET profile = ? WHERE profile = ?`, to, from); err != nil {
		return err
	}
	return m.Store.Commit(tx)
}

// ItemCounts counts the items on each profile.
func (m *Manager) ItemCounts(ctx context.Context) (map[string]int, error) {
	rows, err := m.Store.DB.QueryContext(ctx, `SELECT profile, count(*) FROM items GROUP BY profile`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, rows.Err()
}

// libs loads a TRaSH commit (downloading it once).
func (m *Manager) libs(ctx context.Context, ref string) (map[string]*cf.Library, error) {
	if ref == "" {
		return nil, errors.New("no TRaSH commit known yet")
	}
	dir, err := cf.Fetch(ctx, m.HTTP, m.CacheDir, m.Cur.Get().Trash.Repo, ref)
	if err != nil {
		return nil, err
	}
	return cf.LoadBoth(dir)
}

// catalogRef is the commit the page lists profiles from: the newest seen,
// else the newest in use.
func (m *Manager) catalogRef() string {
	if h := m.Head(); h.Ref != "" {
		return h.Ref
	}
	return m.Cur.Get().Trash.Ref
}

func (m *Manager) load(ctx context.Context) ([]Selection, error) {
	rows, err := m.Store.DB.QueryContext(ctx, `SELECT s.library, s.trash_id, name, ref, adopted_at, is_default, stopped, o.format, o.score
		FROM profile_selections s LEFT JOIN profile_overrides o USING (library, trash_id) ORDER BY s.library, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sels []Selection
	for rows.Next() {
		var s Selection
		var adopted string
		var format sql.NullString
		var score sql.NullInt64
		if err := rows.Scan(&s.Library, &s.TrashID, &s.Name, &s.Ref, &adopted, &s.Default, &s.Stopped, &format, &score); err != nil {
			return nil, err
		}
		if n := len(sels); n == 0 || sels[n-1].Library != s.Library || sels[n-1].TrashID != s.TrashID { // one row per override
			s.Adopted, _ = time.Parse(time.RFC3339, adopted)
			sels = append(sels, s)
		}
		if format.Valid {
			last := &sels[len(sels)-1]
			if last.Overrides == nil {
				last.Overrides = map[string]int{}
			}
			last.Overrides[format.String] = int(score.Int64)
		}
	}
	return sels, rows.Err()
}

// save replaces the stored selections and writes one history entry.
func (m *Manager) save(ctx context.Context, sels []Selection, a library.Actor, action string, data map[string]any) error {
	tx, err := m.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_selections`); err != nil {
		return err
	}
	for _, s := range sels {
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_selections (library, trash_id, name, ref, adopted_at, is_default, stopped) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			s.Library, s.TrashID, s.Name, s.Ref, s.Adopted.UTC().Format(time.RFC3339), s.Default, s.Stopped); err != nil {
			return err
		}
		for f, score := range s.Overrides {
			if _, err := tx.ExecContext(ctx, `INSERT INTO profile_overrides (library, trash_id, format, score) VALUES (?, ?, ?, ?)`,
				s.Library, s.TrashID, f, score); err != nil {
				return err
			}
		}
	}
	body, _ := json.Marshal(data)
	if err := m.Store.Q.WithTx(tx).InsertHistory(ctx, db.InsertHistoryParams{
		At: m.now().Format(time.RFC3339), Actor: a.ID, ActorName: a.Name, Action: action, DataJson: string(body),
	}); err != nil {
		return err
	}
	return m.Store.Commit(tx)
}

// Check is the daily job: it reads the repository's current commit and
// downloads it, so the page can offer updates, and drops cached commits
// nothing uses any more.
func (m *Manager) Check(ctx context.Context) error {
	cfg := m.Cur.Get()
	if !cfg.ProfilesManaged {
		return nil
	}
	return m.check(ctx, cfg.Trash.Repo)
}

func (m *Manager) check(ctx context.Context, repo string) error {
	ref, err := ResolveHead(ctx, m.HTTP, repo)
	if err == nil {
		_, err = cf.Fetch(ctx, m.HTTP, m.CacheDir, repo, ref)
	}
	if err != nil {
		prev := m.Head()
		m.setHead(Head{Ref: prev.Ref, Checked: m.now(), Error: err.Error()})
		return err
	}
	m.setHead(Head{Ref: ref, Checked: m.now()})
	keep := []string{ref}
	for _, s := range m.Selections() {
		keep = append(keep, s.Ref)
	}
	cf.Prune(m.CacheDir, keep)
	return nil
}

func (m *Manager) Head() Head {
	m.headMu.Lock()
	defer m.headMu.Unlock()
	return m.head
}

func (m *Manager) setHead(h Head) {
	m.headMu.Lock()
	defer m.headMu.Unlock()
	m.head = h
}

// OfficialRepo is TRaSH's own repository; another one may differ from the
// TRaSH site's documentation.
const OfficialRepo = "https://github.com/TRaSH-Guides/Guides"

func official(repo string) bool {
	return strings.EqualFold(strings.TrimSuffix(strings.TrimSuffix(repo, "/"), ".git"), OfficialRepo)
}
