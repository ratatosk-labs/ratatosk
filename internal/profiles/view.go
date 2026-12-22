package profiles

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"ratatosk/internal/scene"
	"regexp"
	"slices"
	"strings"
	"time"

	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
)

// View is what the Profiles page shows.
type View struct {
	Managed  bool          `json:"managed"`  // false: the config file has the profiles, read-only
	Official bool          `json:"official"` // trash.repo is TRaSH's own (else its data may differ from the TRaSH site)
	Repo     string        `json:"repo"`
	Head     Head          `json:"head"`
	Ref      string        `json:"ref"` // the commit profiles are listed from
	Libs     []LibraryView `json:"libraries"`
}

type LibraryView struct {
	Library  string        `json:"library"`
	Profiles []ProfileView `json:"profiles"`
}

type ProfileView struct {
	TrashID     string         `json:"trashId,omitempty"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	URL         string         `json:"url,omitempty"`
	More        bool           `json:"more,omitempty"` // regional or special: folded away unless used
	Used        bool           `json:"used"`
	Items       int            `json:"items,omitempty"` // items on it (in use)
	Default     bool           `json:"default,omitempty"`
	Ref         string         `json:"ref,omitempty"`
	Adopted     time.Time      `json:"adopted,omitzero"`
	Overrides   []OverrideView `json:"overrides,omitempty"`
	Update      *UpdateView    `json:"update,omitempty"`
}

type OverrideView struct {
	Format     string `json:"format"`
	Name       string `json:"name"`
	TrashScore *int   `json:"trashScore"` // nil: not in the profile at its commit
	Score      int    `json:"score"`
	Gone       bool   `json:"gone,omitempty"` // TRaSH no longer has the format
}

type UpdateView struct {
	Ref      string   `json:"ref"`
	Summary  []string `json:"summary"`
	Upgrades int      `json:"upgrades"`          // monitored files at the cutoff now and below it with the update
	Compare  string   `json:"compare,omitempty"` // GitHub's compare page of the two commits
	Blocked  string   `json:"blocked,omitempty"` // why it cannot be taken
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// text turns TRaSH's description HTML (<br> lines) into plain text.
func text(html string) string {
	s := strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(html)
	return strings.TrimSpace(tagRe.ReplaceAllString(s, ""))
}

// folded: TRaSH groups 10 and up are regional (German, French…) and special
// (SQP, the base profile); anime (81) is main in the anime library.
func folded(lib string, group int) bool {
	if group == 81 {
		return lib != "anime"
	}
	return group >= 10
}

// View builds the page: every TRaSH profile of each library at the newest
// commit, the ones in use with their overrides and pending updates.
func (m *Manager) View(ctx context.Context) (*View, error) {
	cfg := m.Cur.Get()
	v := &View{Managed: cfg.ProfilesManaged, Repo: cfg.Trash.Repo, Official: official(cfg.Trash.Repo), Head: m.Head()}
	counts, err := m.ItemCounts(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, l := range v.Libs {
			for i := range l.Profiles {
				if l.Profiles[i].Used {
					l.Profiles[i].Items = counts[l.Profiles[i].Name]
				}
			}
		}
	}()
	if !v.Managed {
		return m.fileView(ctx, v, cfg)
	}
	v.Ref = m.catalogRef()
	catalog, err := m.libs(ctx, v.Ref)
	if err != nil {
		return nil, err
	}
	sels := m.Selections()
	var snap *decide.Library // loaded when an update needs the upgrade count
	for _, lib := range cfg.Libraries() {
		lv := LibraryView{Library: lib}
		for _, tp := range catalog[app(lib)].Profiles {
			if tp.Group == 99 && find(sels, lib, tp.ID) < 0 {
				continue // TRaSH's base profile, for their testing
			}
			pv := ProfileView{TrashID: tp.ID, Name: tp.Name, Description: text(tp.Description), URL: tp.URL, More: folded(lib, tp.Group)}
			switch i := find(sels, lib, tp.ID); {
			case i >= 0 && sels[i].Stopped:
				pv.Overrides = overrides(sels[i].Overrides, catalog[app(lib)], nil)
			case i >= 0:
				if err := m.selected(ctx, &pv, sels[i], v, &snap); err != nil {
					return nil, err
				}
			}
			lv.Profiles = append(lv.Profiles, pv)
		}
		// in use but gone from TRaSH's newest commit
		for _, s := range sels {
			if s.Library == lib && !s.Stopped && catalog[app(lib)].Profiles[s.TrashID] == nil {
				pv := ProfileView{TrashID: s.TrashID, Name: s.Name}
				if err := m.selected(ctx, &pv, s, v, &snap); err != nil {
					return nil, err
				}
				lv.Profiles = append(lv.Profiles, pv)
			}
		}
		slices.SortStableFunc(lv.Profiles, func(a, b ProfileView) int {
			return cmp.Or(cmp.Compare(rank(catalog[app(lib)], lib, a), rank(catalog[app(lib)], lib, b)), strings.Compare(a.Name, b.Name))
		})
		v.Libs = append(v.Libs, lv)
	}
	return v, nil
}

// rank orders a library's list: TRaSH's group order, anime first for anime.
func rank(l *cf.Library, lib string, p ProfileView) int {
	tp := l.Profiles[p.TrashID]
	if tp == nil {
		return 1000
	}
	if lib == "anime" && tp.Group == 81 {
		return -1
	}
	return tp.Group
}

// selected fills in a profile in use: its name and commit, its overrides,
// and an update when TRaSH's newest commit resolves it differently.
func (m *Manager) selected(ctx context.Context, pv *ProfileView, s Selection, v *View, snap **decide.Library) error {
	pv.Used, pv.Default, pv.Name, pv.Ref, pv.Adopted = true, s.Default, s.Name, s.Ref, s.Adopted
	at, err := m.libs(ctx, s.Ref)
	if err != nil {
		return err
	}
	cur, err := cf.Resolve(s.Name, profileOf(s), at[app(s.Library)])
	if err != nil {
		return err
	}
	var latest map[string]*cf.Library
	if v.Head.Ref != "" && v.Head.Ref != s.Ref {
		if latest, err = m.libs(ctx, v.Head.Ref); err != nil {
			return err
		}
	}
	gone := at // formats gone from TRaSH's newest commit are marked
	if latest != nil {
		gone = latest
	}
	pv.Overrides = overrides(s.Overrides, gone[app(s.Library)], trashOnly(s.Name, profileOf(s), at[app(s.Library)]))
	if latest == nil {
		return nil
	}
	u := &UpdateView{Ref: v.Head.Ref}
	if strings.Contains(v.Repo, "github.com") {
		u.Compare = strings.TrimSuffix(strings.TrimSuffix(v.Repo, "/"), ".git") + "/compare/" + s.Ref[:12] + "..." + v.Head.Ref[:12]
	}
	switch tp := latest[app(s.Library)].Profiles[s.TrashID]; {
	case tp == nil:
		u.Blocked = "TRaSH no longer has this profile; it stays as it is."
	default:
		next, err := cf.Resolve(s.Name, profileOf(s), latest[app(s.Library)])
		if err != nil {
			u.Blocked = "TRaSH's newest version cannot be used: " + err.Error()
			break
		}
		u.Summary = diff(cur, next, s, at[app(s.Library)], latest[app(s.Library)])
		if len(u.Summary) == 0 {
			return nil // nothing that changes decisions
		}
		if *snap == nil {
			if *snap, err = decide.Load(ctx, m.Store.Q, scene.New(nil), m.now()); err != nil {
				return err
			}
		}
		u.Upgrades = upgrades(*snap, s.Name, cur, next)
	}
	pv.Update = u
	return nil
}

// overrides lists a profile's own scores by format name, with TRaSH's
// (base: the profile without them; nil when not shown).
func overrides(scores map[string]int, l *cf.Library, base *cf.Profile) []OverrideView {
	var out []OverrideView
	for _, f := range slices.Sorted(maps.Keys(scores)) {
		o := OverrideView{Format: f, Score: scores[f], Name: f, Gone: l.CFs[f] == nil}
		if !o.Gone {
			o.Name = l.CFs[f].Name
		}
		if base != nil {
			if sc, ok := base.Scores[f]; ok {
				o.TrashScore = &sc
			}
		}
		out = append(out, o)
	}
	return out
}

// trashOnly resolves a profile without its overrides: TRaSH's own scores (nil if it does not resolve).
func trashOnly(name string, p config.Profile, l *cf.Library) *cf.Profile {
	p.Formats, p.GroupFormats = nil, nil
	r, _ := cf.Resolve(name, p, l)
	return r
}

// profileOf is the config profile a selection stands for, as YAML would give it.
func profileOf(s Selection) config.Profile {
	p := config.Profile{Kind: s.Library, TrashProfile: s.TrashID, TrashRef: s.Ref}
	for _, f := range slices.Sorted(maps.Keys(s.Overrides)) {
		score := s.Overrides[f]
		p.Formats = append(p.Formats, config.Format{Trash: f, Score: &score})
	}
	return p
}

// diff says what a newer TRaSH commit changes for a profile.
func diff(a, b *cf.Profile, s Selection, la, lb *cf.Library) []string {
	var out []string
	tiers := func(p *cf.Profile) string { return fmt.Sprint(p.Tiers) }
	if tiers(a) != tiers(b) {
		out = append(out, "qualities changed")
	}
	if a.Tiers[a.Cutoff].Name != b.Tiers[b.Cutoff].Name {
		out = append(out, "cutoff now "+b.Tiers[b.Cutoff].Name)
	}
	if a.MinScore != b.MinScore || a.CutoffScore != b.CutoffScore || a.MinUpgradeScore != b.MinUpgradeScore || a.UpgradeAllowed != b.UpgradeAllowed {
		out = append(out, "score thresholds changed")
	}
	var added, removed, scores, defs []string
	for id, s := range b.Scores {
		old, ok := a.Scores[id]
		switch {
		case !ok:
			added = append(added, lb.CFs[id].Name)
		case old != s:
			scores = append(scores, lb.CFs[id].Name)
		case !la.CFs[id].SameDefinition(lb.CFs[id]):
			defs = append(defs, lb.CFs[id].Name)
		}
	}
	for id := range a.Scores {
		if _, ok := b.Scores[id]; !ok {
			removed = append(removed, la.CFs[id].Name)
		}
	}
	list := func(what string, names []string) {
		if len(names) > 0 {
			slices.Sort(names)
			out = append(out, fmt.Sprintf("%s: %s", what, strings.Join(names, ", ")))
		}
	}
	list("formats added", added)
	list("formats removed", removed)
	list("scores changed", scores)
	list("format definitions changed", defs)
	// TRaSH's own score of an overridden format moved: the override still applies
	var kept []string
	ta, tb := trashOnly(s.Name, profileOf(s), la), trashOnly(s.Name, profileOf(s), lb)
	for id := range s.Overrides {
		if ta != nil && tb != nil && lb.CFs[id] != nil && fmt.Sprint(ta.Scores[id]) != fmt.Sprint(tb.Scores[id]) {
			kept = append(kept, lb.CFs[id].Name)
		}
	}
	list("TRaSH changed scores you override (yours stay)", kept)
	return out
}

// upgrades counts monitored files at their cutoff with profile a that would
// be below it with b: what the wanted search would start upgrading.
func upgrades(lib *decide.Library, name string, a, b *cf.Profile) int {
	ea := &decide.Engine{Lib: lib, Profiles: map[string]*cf.Profile{name: a}}
	eb := &decide.Engine{Lib: lib, Profiles: map[string]*cf.Profile{name: b}}
	n := 0
	for _, s := range lib.Series {
		if s.Profile != name || !s.Monitored {
			continue
		}
		for _, ep := range s.Episodes {
			if ep.Monitored && ep.File != nil && !ea.CutoffUnmet(name, "series", ep.File, s.OriginalLanguage) &&
				eb.CutoffUnmet(name, "series", ep.File, s.OriginalLanguage) {
				n++
			}
		}
	}
	for _, mv := range lib.Movies {
		if mv.Profile == name && mv.Monitored && mv.File != nil && !ea.CutoffUnmet(name, "movie", mv.File, mv.OriginalLanguage) &&
			eb.CutoffUnmet(name, "movie", mv.File, mv.OriginalLanguage) {
			n++
		}
	}
	return n
}

// fileView lists the config file's profiles, read-only.
func (m *Manager) fileView(ctx context.Context, v *View, cfg *config.Config) (*View, error) {
	v.Ref = cfg.Trash.Ref
	libs, err := m.libs(ctx, cfg.Trash.Ref)
	if err != nil {
		return nil, err
	}
	defaults := map[string]string{"series": cfg.Defaults.SeriesProfile, "anime": cfg.Defaults.AnimeProfile, "movie": cfg.Defaults.MovieProfile}
	for _, lib := range cfg.Libraries() {
		lv := LibraryView{Library: lib}
		for _, name := range slices.Sorted(maps.Keys(cfg.Profiles)) {
			p := cfg.Profiles[name]
			if p.Kind != lib {
				continue
			}
			pv := ProfileView{Name: name, Used: true, Default: defaults[lib] == name, Ref: cfg.Trash.Ref, TrashID: p.TrashProfile}
			l := libs[app(lib)]
			if tp := l.Profiles[p.TrashProfile]; tp != nil {
				pv.Description, pv.URL = text(tp.Description), tp.URL
			}
			base, scores := trashOnly(name, p, l), map[string]int{}
			// its group's formats, then its own (those win); a format without a score adds it at TRaSH's
			for _, f := range slices.Concat(p.GroupFormats, p.Formats) {
				if f.Score != nil {
					scores[f.Trash] = *f.Score
				} else if c := l.CFs[f.Trash]; c != nil {
					scores[f.Trash] = c.Scores["default"]
				}
			}
			pv.Overrides = overrides(scores, l, base)
			lv.Profiles = append(lv.Profiles, pv)
		}
		v.Libs = append(v.Libs, lv)
	}
	return v, nil
}

// Format is a custom format offered for an override.
type Format struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Score *int   `json:"score"` // TRaSH's score in this profile; nil: not part of it
}

// Formats lists the app's TRaSH formats for a profile in use, at its commit.
func (m *Manager) Formats(ctx context.Context, lib, id string) ([]Format, error) {
	sels := m.Selections()
	i := find(sels, lib, id)
	if i < 0 {
		return nil, invalid("%s does not use this profile", lib)
	}
	libs, err := m.libs(ctx, sels[i].Ref)
	if err != nil {
		return nil, err
	}
	l := libs[app(lib)]
	base := trashOnly(sels[i].Name, profileOf(sels[i]), l)
	if base == nil {
		return nil, invalid("%s does not resolve at its TRaSH commit", sels[i].Name)
	}
	var out []Format
	for _, c := range l.CFs {
		f := Format{ID: c.ID, Name: c.Name}
		if sc, ok := base.Scores[c.ID]; ok {
			f.Score = &sc
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Format) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}
