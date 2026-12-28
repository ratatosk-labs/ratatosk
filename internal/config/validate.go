package config

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"ratatosk/internal/quality"
)

var (
	clientNameRe = regexp.MustCompile(`^[a-z0-9_]+$`)
	shaRe        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	trashIDRe    = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// validate checks everything that can be checked without network or
// filesystem access. TRaSH IDs are checked for existence by the TRaSH loader.
func (c *Config) validate() []error {
	var errs []error
	add := func(path, format string, args ...any) { errs = append(errs, errf(path, format, args...)) }
	required := func(path, v string) bool {
		if v == "" {
			add(path, "is required")
		}
		return v != ""
	}
	httpURL := func(path, v string) {
		if !required(path, v) {
			return
		}
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add(path, "must be an absolute http(s) URL, got %q", v)
		}
	}
	absPath := func(path, v string) {
		if required(path, v) && !filepath.IsAbs(v) {
			add(path, "must be an absolute path, got %q", v)
		}
	}
	positive := func(path string, v fmt.Stringer, ok bool) {
		if !ok {
			add(path, "must be positive, got %s", v)
		}
	}

	required("server.listen", c.Server.Listen)
	httpURL("server.publicURL", c.Server.PublicURL)

	switch c.Auth.Mode {
	case AuthOIDC:
		httpURL("auth.issuer", c.Auth.Issuer)
		required("auth.clientID", c.Auth.ClientID)
		required("auth.adminGroup", c.Auth.AdminGroup)
		if c.Auth.ViewerGroup != "" && c.Auth.ViewerGroup == c.Auth.AdminGroup {
			add("auth.viewerGroup", "must differ from auth.adminGroup")
		}
	case AuthLocal, AuthNone:
		if c.Auth != (Auth{Mode: c.Auth.Mode}) {
			add("auth", "issuer, clientID and groups are only used with mode oidc")
		}
	default:
		add("auth.mode", "must be local, oidc or none, got %q", c.Auth.Mode)
	}

	positive("indexers.rssInterval", c.Indexers.RSSInterval, c.Indexers.RSSInterval > 0)
	// both or neither: without them ratatosk manages the library and downloads nothing
	if len(c.Indexers.List) > 0 && len(c.Clients) == 0 {
		add("clients", "indexers need a download client to send releases to; leave out indexers too to manage the library without downloading")
	}
	if len(c.Clients) > 0 && len(c.Indexers.List) == 0 {
		add("indexers.list", "download clients need an indexer to find releases; leave out clients too to manage the library without downloading")
	}
	seenIx, seenTitle := map[string]bool{}, map[string]bool{}
	for i, ix := range c.Indexers.List {
		p := fmt.Sprintf("indexers.list[%d]", i)
		if !clientNameRe.MatchString(ix.Name) {
			add(p+".name", "must match [a-z0-9_]+, got %q", ix.Name)
		} else if seenIx[ix.Name] {
			add(p+".name", "duplicate indexer name %q", ix.Name)
		}
		seenIx[ix.Name] = true
		if seenTitle[strings.ToLower(ix.Title)] {
			add(p+".title", "duplicate indexer title %q", ix.Title)
		}
		seenTitle[strings.ToLower(ix.Title)] = true
		httpURL(p+".url", ix.URL)
		if u, err := url.Parse(ix.URL); err == nil && (u.RawQuery != "" || u.Fragment != "") {
			add(p+".url", "must not hold a query (the key goes in RATATOSK_INDEXER_%s_API_KEY), got %q", strings.ToUpper(ix.Name), ix.URL)
		}
		if ix.Priority < 1 || ix.Priority > 50 {
			add(p+".priority", "must be 1–50, got %d", ix.Priority)
		}
		if m := ix.Mode; !slices.Contains([]string{IndexerBoth, IndexerAutomatic, IndexerInteractive, IndexerOnDemand}, m) {
			add(p+".mode", "must be both, automatic, interactive or onDemand, got %q", m)
		}
		if ix.Limits.Queries < 0 || ix.Limits.Grabs < 0 {
			add(p+".limits", "queries and grabs must not be negative")
		}
		if w := ix.Limits.Window; w != time.Hour && w != 24*time.Hour {
			add(p+".limits.window", "must be 24h or 1h, got %s", w)
		}
		if ix.Limits.Spacing < 0 || ix.Limits.Spacing > time.Minute {
			add(p+".limits.spacing", "must be 0–1m, got %s", ix.Limits.Spacing)
		}
		seenLib := map[string]bool{}
		for j, lib := range ix.Libraries {
			lp := fmt.Sprintf("%s.libraries[%d]", p, j)
			switch {
			case !slices.Contains(AllLibraries, lib):
				add(lp, "must be series, anime or movie, got %q", lib)
			case seenLib[lib]:
				add(lp, "%s is listed twice", lib)
			case c.Paths.Roots.For(lib) == "":
				add(lp, "the %s library is off (no paths.roots.%s)", lib, lib)
			}
			seenLib[lib] = true
		}
	}

	keys := map[string]bool{}
	for i, k := range c.APIKeys {
		p := fmt.Sprintf("apiKeys[%d]", i)
		if !clientNameRe.MatchString(k.Name) {
			add(p+".name", "must match [a-z0-9_]+, got %q", k.Name)
		} else if keys[k.Name] {
			add(p+".name", "duplicate key name %q", k.Name)
		}
		keys[k.Name] = true
		if k.Scope != ScopeRead && k.Scope != ScopeRequests {
			add(p+".scope", "must be read or requests, got %q", k.Scope)
		}
	}

	seen := map[string]bool{}
	for i, cl := range c.Clients {
		p := fmt.Sprintf("clients[%d]", i)
		if !clientNameRe.MatchString(cl.Name) {
			add(p+".name", "must match [a-z0-9_]+, got %q", cl.Name)
		} else if seen[cl.Name] {
			add(p+".name", "duplicate client name %q", cl.Name)
		}
		seen[cl.Name] = true
		if cl.Type != "sabnzbd" && cl.Type != "nzbget" {
			add(p+".type", "must be sabnzbd or nzbget, got %q", cl.Type)
		}
		httpURL(p+".url", cl.URL)
		if cl.PublicURL != "" {
			httpURL(p+".publicURL", cl.PublicURL)
		}
		for _, lib := range AllLibraries { // a category for each library that is on, none for the others
			if c.Paths.Roots.For(lib) != "" {
				required(p+".category."+lib, cl.Category.For(lib))
			} else if cl.Category.For(lib) != "" {
				add(p+".category."+lib, "the %s library is off (no paths.roots.%s)", lib, lib)
			}
		}
	}

	if len(c.Clients) > 0 || c.Paths.Downloads != "" {
		absPath("paths.downloads", c.Paths.Downloads)
	}
	// a library is on when its root is set; roots never overlap, so a show is in exactly one library
	if len(c.Libraries()) == 0 {
		add("paths.roots", "at least one of series, anime and movie is required")
	}
	for i, a := range AllLibraries {
		ra := c.Paths.Roots.For(a)
		if ra == "" {
			continue
		}
		absPath("paths.roots."+a, ra)
		for _, b := range AllLibraries[i+1:] {
			if rb := c.Paths.Roots.For(b); rb != "" && overlap(ra, rb) {
				add("paths.roots."+b, "must not be or contain paths.roots.%s, or lie inside it (%s, %s)", a, ra, rb)
			}
		}
	}
	for i, r := range c.Paths.Remap {
		absPath(fmt.Sprintf("paths.remap[%d].client", i), r.Client)
		absPath(fmt.Sprintf("paths.remap[%d].local", i), r.Local)
	}

	httpURL("trash.repo", c.Trash.Repo)
	if c.ProfilesManaged {
		// profiles come from the Profiles page; it also picks their TRaSH commits
		if c.Trash.Ref != "" {
			add("trash.ref", "is only used with profiles in this file (without them, the Profiles page picks TRaSH commits)")
		}
		if c.Defaults != (Defaults{}) {
			add("defaults", "is only used with profiles in this file (without them, the Profiles page sets defaults)")
		}
	} else {
		if !shaRe.MatchString(c.Trash.Ref) {
			add("trash.ref", "must be a full 40-character commit SHA, got %q", c.Trash.Ref)
		}

		if len(c.Profiles) == 0 {
			add("profiles", "at least one profile is required")
		}
		for _, name := range sortedKeys(c.Profiles) {
			errs = append(errs, c.Profiles[name].validate(ProfilePath(name, c.Profiles[name]))...)
		}
		if g := c.ProfileFile; g != nil {
			for _, kind := range []string{"series", "anime", "movie"} {
				errs = append(errs, validateFormats("profiles."+GroupKey(kind), g.of(kind).Formats)...)
			}
		}
		checkDefault := func(path, name, kind string) {
			if c.Paths.Roots.For(kind) == "" { // library off
				if name != "" {
					add(path, "the %s library is off (no paths.roots.%s)", kind, kind)
				}
				return
			}
			if !required(path, name) {
				return
			}
			p, ok := c.Profiles[name]
			if !ok {
				add(path, "unknown profile %q", name)
			} else if p.Kind != kind {
				add(path, "profile %q has kind %q, want %q", name, p.Kind, kind)
			}
		}
		checkDefault("defaults.seriesProfile", c.Defaults.SeriesProfile, "series")
		checkDefault("defaults.animeProfile", c.Defaults.AnimeProfile, "anime")
		checkDefault("defaults.movieProfile", c.Defaults.MovieProfile, "movie")
	}

	errs = append(errs, c.Naming.validate()...)

	if c.Import.Mode != "hardlink" && c.Import.Mode != "copy" {
		add("import.mode", "must be hardlink or copy, got %q", c.Import.Mode)
	}
	return errs
}

// overlap reports whether two folders are the same or one holds the other.
func overlap(a, b string) bool {
	_, aInB := Within(b, a)
	_, bInA := Within(a, b)
	return aInB || bInA
}

func (p Profile) validate(path string) []error {
	var errs []error
	add := func(sub, format string, args ...any) { errs = append(errs, errf(path+sub, format, args...)) }

	if p.Kind != "series" && p.Kind != "anime" && p.Kind != "movie" {
		add(".kind", "must be series, anime or movie, got %q", p.Kind)
	}
	if p.TrashProfile != "" && !trashIDRe.MatchString(p.TrashProfile) {
		add(".trashProfile", "not a TRaSH id (32 hex chars): %q", p.TrashProfile)
	}
	if p.TrashProfile == "" && len(p.Qualities) == 0 {
		add("", "needs qualities or trashProfile")
	}
	if p.TrashProfile == "" && p.Cutoff == "" {
		add(".cutoff", "is required without trashProfile")
	}
	for i, q := range p.Qualities {
		if !quality.Valid(p.App(), q) {
			add(fmt.Sprintf(".qualities[%d]", i), "unknown %s quality %q", p.App(), q)
		} else if slices.Index(p.Qualities, q) != i {
			add(fmt.Sprintf(".qualities[%d]", i), "duplicate quality %q", q)
		}
	}
	// With qualities from a TRaSH profile the cutoff may name a quality group;
	// that case is checked once the profile is loaded.
	if len(p.Qualities) > 0 && p.Cutoff != "" && !slices.Contains(p.Qualities, p.Cutoff) {
		add(".cutoff", "%q is not in qualities", p.Cutoff)
	}
	if p.MinScore != nil && p.CutoffScore != nil && *p.CutoffScore < *p.MinScore {
		add(".cutoffScore", "must be >= minScore")
	}
	return append(errs, validateFormats(path, p.Formats)...)
}

// validateFormats checks the formats list at path (a profile or a group).
func validateFormats(path string, formats []Format) []error {
	var errs []error
	seen := map[string]bool{}
	for i, f := range formats {
		fp := fmt.Sprintf("%s.formats[%d].trash", path, i)
		if !trashIDRe.MatchString(f.Trash) {
			errs = append(errs, errf(fp, "not a TRaSH id (32 hex chars): %q", f.Trash))
		} else if seen[f.Trash] {
			errs = append(errs, errf(fp, "duplicate format %q", f.Trash))
		}
		seen[f.Trash] = true
	}
	return errs
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
