package cf

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"ratatosk/internal/config"
	"ratatosk/internal/quality"
)

// Profile is a config profile resolved against its TRaSH profile.
type Profile struct {
	Name            string
	Kind            string
	Tiers           []Tier // every ranked quality, lowest first; see Tier.Allowed
	Cutoff          int    // index into Tiers
	UpgradeAllowed  bool
	MinScore        int
	CutoffScore     int
	MinUpgradeScore int
	Scores          map[string]int // trash_id -> score
	Formats         []*CF          // every format with a score, for matching
	Language        string         // Radarr profile language: "Any", "Original" or a language name
}

// Tier is one rank of the profile: a quality, or a group ranked equally.
type Tier struct {
	Name      string
	Qualities []string
	Allowed   bool
}

// Score sums the profile scores of matched formats.
func (p *Profile) Score(matched []*CF) int {
	total := 0
	for _, c := range matched {
		total += p.Scores[c.ID]
	}
	return total
}

// Rank returns the tier index of a quality (upstream QualityProfile.GetIndex),
// or -1 when the profile does not rank it.
func (p *Profile) Rank(q string) int {
	return slices.IndexFunc(p.Tiers, func(t Tier) bool { return slices.Contains(t.Qualities, q) })
}

// Allowed reports whether the profile accepts quality q.
func (p *Profile) Allowed(q string) bool {
	i := p.Rank(q)
	return i >= 0 && p.Tiers[i].Allowed
}

// ResolveAll resolves every config profile; libs is keyed by TRaSH commit,
// then kind. A profile uses its own commit (UI-managed) or trash.ref.
func ResolveAll(cfg *config.Config, libs map[string]map[string]*Library) (map[string]*Profile, error) {
	out := map[string]*Profile{}
	var errs []error
	seen := map[string]bool{} // a group's formats fail once, not for each of its profiles
	for name, p := range cfg.Profiles {
		r, err := Resolve(name, p, libs[refOf(cfg, p)][p.App()])
		if err != nil {
			for _, e := range unjoin(err) {
				if !seen[e.Error()] {
					seen[e.Error()] = true
					errs = append(errs, e)
				}
			}
			continue
		}
		out[name] = r
	}
	return out, errors.Join(errs...)
}

// unjoin splits an errors.Join error into its errors.
func unjoin(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// Resolve applies a config profile on top of its TRaSH profile (if any).
// Config qualities are ordered lowest first; TRaSH items highest first.
func Resolve(name string, p config.Profile, lib *Library) (*Profile, error) {
	path := config.ProfilePath(name, p)
	var errs []error
	failAt := func(at, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", at, fmt.Sprintf(format, args...)))
	}
	fail := func(sub, format string, args ...any) { failAt(path+sub, format, args...) }
	if lib == nil {
		if UsesTrash(p) {
			return nil, fmt.Errorf("%s: no TRaSH data for kind %q", path, p.App())
		}
		lib = &Library{Kind: p.App()}
	}
	r := &Profile{Name: name, Kind: p.Kind, UpgradeAllowed: true, MinUpgradeScore: 1, Language: "Any", Scores: map[string]int{}}

	var tp *TrashProfile
	if p.TrashProfile != "" {
		if tp = lib.Profiles[p.TrashProfile]; tp == nil {
			fail(".trashProfile", "no %s TRaSH quality profile %q at this ref", p.App(), p.TrashProfile)
		} else {
			r.UpgradeAllowed = tp.UpgradeAllowed
			if tp.Language != "" {
				r.Language = tp.Language
			}
			r.MinScore, r.CutoffScore, r.MinUpgradeScore = tp.MinFormatScore, tp.CutoffFormatScore, tp.MinUpgradeFormatScore
		}
	}

	cutoff := p.Cutoff
	if len(p.Qualities) > 0 {
		for _, q := range p.Qualities {
			r.Tiers = append(r.Tiers, Tier{q, []string{q}, true})
		}
	} else if tp != nil {
		for _, it := range slices.Backward(tp.Items) {
			t := Tier{it.Name, it.Items, it.Allowed}
			if len(t.Qualities) == 0 {
				t.Qualities = []string{it.Name}
			}
			for _, q := range t.Qualities {
				if !quality.Valid(p.App(), q) {
					fail(".trashProfile", "TRaSH profile uses unknown %s quality %q", p.App(), q)
				}
			}
			r.Tiers = append(r.Tiers, t)
		}
		if cutoff == "" {
			cutoff = tp.Cutoff
		}
	}
	if tp != nil || len(p.Qualities) > 0 {
		r.Cutoff = slices.IndexFunc(r.Tiers, func(t Tier) bool { return t.Allowed && (t.Name == cutoff || slices.Contains(t.Qualities, cutoff)) })
		if r.Cutoff < 0 {
			fail(".cutoff", "%q is not an allowed quality or group of this profile", cutoff)
		}
	}

	set := "default"
	if tp != nil && tp.ScoreSet != "" {
		set = tp.ScoreSet
	}
	addFormat := func(at, id string, score *int) { // at: where the format is set, for messages
		c := lib.CFs[id]
		switch {
		case c == nil:
			failAt(at, "no %s TRaSH custom format %q at this ref", p.App(), id)
			return
		case c.err != nil:
			failAt(at, "%v", c.err)
			return
		}
		if score != nil {
			r.Scores[id] = *score
		} else if s, ok := c.Scores[set]; ok {
			r.Scores[id] = s
		} else {
			r.Scores[id] = c.Scores["default"]
		}
	}
	if tp != nil {
		for _, id := range lib.profileFormats(tp) {
			addFormat(path+".trashProfile", id, nil)
		}
	}
	// the group's formats, then the profile's own: those win
	for i, f := range p.GroupFormats {
		addFormat(fmt.Sprintf("profiles.%s.formats[%d]", config.GroupKey(p.Kind), i), f.Trash, f.Score)
	}
	for i, f := range p.Formats {
		addFormat(fmt.Sprintf("%s.formats[%d]", path, i), f.Trash, f.Score)
	}
	for id := range r.Scores {
		r.Formats = append(r.Formats, lib.CFs[id])
	}
	slices.SortFunc(r.Formats, func(a, b *CF) int { return strings.Compare(a.Name, b.Name) })

	if p.MinScore != nil {
		r.MinScore = *p.MinScore
	}
	if p.CutoffScore != nil {
		r.CutoffScore = *p.CutoffScore
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return r, nil
}

func sortedValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// UsesTrash reports whether a profile needs TRaSH data.
func UsesTrash(p config.Profile) bool {
	return p.TrashProfile != "" || len(p.Formats) > 0 || len(p.GroupFormats) > 0
}

// Check fetches (or reuses from cacheDir) the TRaSH data at cfg's pinned ref
// when any profile needs it, and resolves every profile. trashDir, when set,
// is used instead of fetching (a directory holding sonarr/ and radarr/).
func Check(ctx context.Context, client *http.Client, cfg *config.Config, cacheDir, trashDir string) (map[string]*Profile, error) {
	need := false
	for _, p := range cfg.Profiles {
		need = need || UsesTrash(p)
	}
	libs, err := libraries(ctx, client, cfg, cacheDir, trashDir, need)
	if err != nil {
		return nil, err
	}
	return ResolveAll(cfg, libs)
}

// RuleSet is what decisions need from the config and TRaSH.
type RuleSet struct {
	Profiles map[string]*Profile
	Sizes    map[string]map[string]Size // "series", "anime", "movie" -> quality -> limits
}

// Rules is Check plus the TRaSH quality sizes; it always loads TRaSH data.
func Rules(ctx context.Context, client *http.Client, cfg *config.Config, cacheDir, trashDir string) (*RuleSet, error) {
	libs, err := libraries(ctx, client, cfg, cacheDir, trashDir, true)
	if err != nil {
		return nil, err
	}
	p, err := ResolveAll(cfg, libs)
	if err != nil {
		return nil, err
	}
	l := libs[cfg.Trash.Ref]
	return &RuleSet{Profiles: p, Sizes: map[string]map[string]Size{
		"series": l["series"].Sizes["series"], "anime": l["series"].Sizes["anime"], "movie": l["movie"].Sizes["movie"]}}, nil
}

func refOf(cfg *config.Config, p config.Profile) string { return cmp.Or(p.TrashRef, cfg.Trash.Ref) }

// libraries loads the TRaSH data of trash.ref and of every profile's own
// commit, by commit and kind. trashDir replaces every commit (tests, CI).
func libraries(ctx context.Context, client *http.Client, cfg *config.Config, cacheDir, trashDir string, need bool) (map[string]map[string]*Library, error) {
	libs := map[string]map[string]*Library{}
	if !need {
		return libs, nil
	}
	refs := []string{cfg.Trash.Ref}
	for _, p := range cfg.Profiles {
		if r := refOf(cfg, p); !slices.Contains(refs, r) {
			refs = append(refs, r)
		}
	}
	for _, ref := range refs {
		dir := trashDir
		if dir == "" {
			var err error
			if dir, err = Fetch(ctx, client, cacheDir, cfg.Trash.Repo, ref); err != nil {
				return nil, err
			}
		}
		byKind, err := LoadBoth(dir)
		if err != nil {
			return nil, err
		}
		libs[ref] = byKind
	}
	return libs, nil
}

// loaded keeps the last few commits' parsed TRaSH data: a reload or a
// Profiles page change resolves against them without parsing every file again.
var loaded struct {
	sync.Mutex
	dirs []string
	libs map[string]map[string]*Library
}

// LoadBoth loads a cached commit's Sonarr ("series") and Radarr ("movie")
// data, reusing a recent load of the same directory. Callers must not change it.
func LoadBoth(dir string) (map[string]*Library, error) {
	loaded.Lock()
	defer loaded.Unlock()
	if l, ok := loaded.libs[dir]; ok {
		return l, nil
	}
	out := map[string]*Library{}
	for _, kind := range []string{"series", "movie"} {
		lib, err := Load(dir, kind)
		if err != nil {
			return nil, fmt.Errorf("trash: %w", err)
		}
		out[kind] = lib
	}
	if loaded.libs == nil {
		loaded.libs = map[string]map[string]*Library{}
	}
	if len(loaded.dirs) == 4 {
		delete(loaded.libs, loaded.dirs[0])
		loaded.dirs = loaded.dirs[1:]
	}
	loaded.dirs = append(loaded.dirs, dir)
	loaded.libs[dir] = out
	return out, nil
}
