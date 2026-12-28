// Package config loads and validates the single YAML settings file and the
// secrets that come from the environment.
package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	Server      Server             `yaml:"server"`
	Auth        Auth               `yaml:"auth"`
	Indexers    Indexers           `yaml:"indexers"`
	Clients     []Client           `yaml:"clients"`
	Paths       Paths              `yaml:"paths"`
	Trash       Trash              `yaml:"trash"`
	Profiles    map[string]Profile `yaml:"-"`        // by name; filled from ProfileFile or the Profiles page
	ProfileFile *ProfileGroups     `yaml:"profiles"` // the file's profiles, grouped by kind; nil: none (UI-managed)
	Defaults    Defaults           `yaml:"defaults"`
	Naming      Naming             `yaml:"naming"`
	Import      Import             `yaml:"import"`
	Metadata    Metadata           `yaml:"metadata"`
	APIKeys     []APIKey           `yaml:"apiKeys"`

	Secrets Secrets `yaml:"-"`
	// ProfilesManaged: the file has no profiles section, so profiles, defaults
	// and trash.ref come from the Profiles page through an Overlay.
	ProfilesManaged bool `yaml:"-"`
}

type Server struct {
	Listen    string `yaml:"listen"`
	PublicURL string `yaml:"publicURL"`
}

// Auth modes.
const (
	AuthLocal = "local"
	AuthOIDC  = "oidc"
	AuthNone  = "none"
)

type Auth struct {
	Mode        string `yaml:"mode"` // set by Parse: oidc when other auth fields are set, else local
	Issuer      string `yaml:"issuer"`
	ClientID    string `yaml:"clientID"`
	AdminGroup  string `yaml:"adminGroup"`
	ViewerGroup string `yaml:"viewerGroup"`
}

// Metadata: a yggdrasil server to ask for TMDB, TheTVDB and XEM, with its
// keys and shared cache (default: the public one); url: "" asks the services
// directly with the user's own keys.
type Metadata struct {
	URL string `yaml:"url"`
}

// API key scopes: read lists libraries and profiles, request status and file
// changes; requests may also add titles and start their searches.
const (
	ScopeRead     = "read"
	ScopeRequests = "requests"
)

// APIKey is a declared key for another service (a request app or a media server): its secret
// comes from RATATOSK_API_KEY_<NAME>, else it is made on the Integrations page.
type APIKey struct {
	Name  string `yaml:"name"`  // [a-z0-9_]+: the actor api:<name> in history
	Scope string `yaml:"scope"` // read | requests (default read)
}

// Key finds a declared key by name.
func (c *Config) Key(name string) (APIKey, bool) {
	for _, k := range c.APIKeys {
		if k.Name == name {
			return k, true
		}
	}
	return APIKey{}, false
}

// DefaultMetadataURL is the public yggdrasil server.
const DefaultMetadataURL = "https://ygg.ratatosk.tv"

// Indexers are the Newznab indexers ratatosk reads directly.
type Indexers struct {
	RSSInterval time.Duration `yaml:"rssInterval"`
	List        []Indexer     `yaml:"list"`
}

type Indexer struct {
	Name     string `yaml:"name"`     // [a-z0-9_]+, used in env var names and as the key of its counts
	URL      string `yaml:"url"`      // the Newznab endpoint, up to and including the api path
	Priority int    `yaml:"priority"` // 1–50, lower preferred (default 25)
	Title    string `yaml:"title"`    // shown, and kept in history and blocklist (default name)
	NoKey    bool   `yaml:"noKey"`
	Limits   Limits `yaml:"limits"`
	// the libraries it is used for (series, anime, movie); none: all of them
	Libraries []string `yaml:"libraries,omitempty"`
	// the searches it is used for: both (default), automatic (RSS and
	// automatic searches), interactive (interactive searches only) or onDemand
	// (in interactive searches only when the admin asks for it)
	Mode string `yaml:"mode"`
}

// Indexer modes: the searches an indexer is used for.
const (
	IndexerBoth        = "both"
	IndexerAutomatic   = "automatic"
	IndexerInteractive = "interactive"
	IndexerOnDemand    = "onDemand"
)

// Limits on one indexer, counted over a rolling window.
type Limits struct {
	Queries int           `yaml:"queries"` // RSS and search requests per window; 0: none
	Grabs   int           `yaml:"grabs"`   // NZB fetches per window; 0: none
	Window  time.Duration `yaml:"window"`  // 24h (default) or 1h
	Spacing time.Duration `yaml:"spacing"` // least time between two requests (default 2s)
}

type Client struct {
	Name      string `yaml:"name"`
	Type      string `yaml:"type"`
	URL       string `yaml:"url"`
	PublicURL string `yaml:"publicURL"` // optional: the web UI, linked from the queue
	Category  ByKind `yaml:"category"`
}

// ByKind holds one value per library kind.
type ByKind struct {
	Series string `yaml:"series"`
	Anime  string `yaml:"anime"`
	Movie  string `yaml:"movie"`
}

// For is the value of a library ("series", "anime", "movie").
func (b ByKind) For(lib string) string {
	switch lib {
	case "anime":
		return b.Anime
	case "movie":
		return b.Movie
	}
	return b.Series
}

// AllLibraries in display order.
var AllLibraries = []string{"series", "anime", "movie"}

// Libraries are the libraries that are on: those with a root folder.
// Downloads: indexers and clients are configured, so ratatosk searches and
// downloads; without them it manages the library only.
func (c *Config) Downloads() bool { return len(c.Indexers.List) > 0 }

func (c *Config) Libraries() []string {
	var out []string
	for _, l := range AllLibraries {
		if c.Paths.Roots.For(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// InRoot reports a path strictly inside one of the library roots: the only
// folders ratatosk keeps items in.
func (c *Config) InRoot(path string) bool {
	r := c.Paths.Roots
	return Inside(path, r.Series, r.Anime, r.Movie)
}

// Within reports whether p is root or lies inside it, and p relative to root.
func Within(root, p string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// Inside reports an absolute path strictly inside one of the roots.
func Inside(path string, roots ...string) bool {
	for _, root := range roots {
		if rel, ok := Within(root, path); ok && rel != "." && filepath.IsAbs(path) {
			return true
		}
	}
	return false
}

// LibraryOff says why an item of a kind cannot be added ("" when it can).
func (c *Config) LibraryOff(itemKind, seriesType string) string {
	if lib := ProfileKind(itemKind, seriesType); c.Paths.Roots.For(lib) == "" {
		return "the " + lib + " library is off: set paths.roots." + lib + " to use it"
	}
	return ""
}

type Paths struct {
	Downloads string  `yaml:"downloads"`
	Roots     ByKind  `yaml:"roots"`
	Remap     []Remap `yaml:"remap"`
}

type Remap struct {
	Client string `yaml:"client"`
	Local  string `yaml:"local"`
}

type Trash struct {
	Repo string `yaml:"repo"`
	Ref  string `yaml:"ref"`
}

// ProfileGroups is the file's profiles section: each profile sits under its
// kind's group (series, anime, movies), named after its quality. Names are
// unique across the groups.
type ProfileGroups struct {
	Series ProfileGroup `yaml:"series,omitempty"`
	Anime  ProfileGroup `yaml:"anime,omitempty"`
	Movies ProfileGroup `yaml:"movies,omitempty"`
}

// ProfileGroup holds one kind's profiles and what they share. "formats" is
// therefore not a profile name.
type ProfileGroup struct {
	// Formats apply to every profile of the group, after its TRaSH profile's;
	// a profile's own formats override them.
	Formats  []Format           `yaml:"formats,omitempty"`
	Profiles map[string]Profile `yaml:",inline"`
}

// GroupProfiles groups profiles by kind (as the file has them).
func GroupProfiles(ps map[string]Profile) *ProfileGroups {
	g := &ProfileGroups{}
	for name, p := range ps {
		pg := g.of(p.Kind)
		if pg == nil {
			continue
		}
		if pg.Profiles == nil {
			pg.Profiles = map[string]Profile{}
		}
		p.GroupFormats = nil
		pg.Profiles[name] = p
	}
	return g
}

func (g *ProfileGroups) of(kind string) *ProfileGroup {
	switch kind {
	case "series":
		return &g.Series
	case "anime":
		return &g.Anime
	case "movie":
		return &g.Movies
	}
	return nil
}

// GroupKey is the key of a kind's group under profiles (movie: movies).
func GroupKey(kind string) string {
	if kind == "movie" {
		return "movies"
	}
	return kind
}

// ProfilePath is where a profile sits in the file, for messages.
func ProfilePath(name string, p Profile) string { return "profiles." + GroupKey(p.Kind) + "." + name }

type Profile struct {
	Kind         string   `yaml:"-"` // the group it sits in
	TrashProfile string   `yaml:"trashProfile"`
	Qualities    []string `yaml:"qualities"`
	Cutoff       string   `yaml:"cutoff"`
	MinScore     *int     `yaml:"minScore"`
	CutoffScore  *int     `yaml:"cutoffScore"`
	Formats      []Format `yaml:"formats"`
	GroupFormats []Format `yaml:"-"` // its group's formats (file profiles), applied before Formats
	TrashRef     string   `yaml:"-"` // UI-managed: the TRaSH commit this profile was adopted at (else trash.ref)
}

type Format struct {
	Trash string `yaml:"trash"`
	Score *int   `yaml:"score"`
}

type Defaults struct {
	SeriesProfile string `yaml:"seriesProfile"`
	AnimeProfile  string `yaml:"animeProfile"`
	MovieProfile  string `yaml:"movieProfile"`
}

type Naming struct {
	Series      string `yaml:"series"`
	Season      string `yaml:"season"`
	Episode     string `yaml:"episode"`
	Daily       string `yaml:"daily"`
	Anime       string `yaml:"anime"`
	MovieFolder string `yaml:"movieFolder"`
	Movie       string `yaml:"movie"`
}

type Import struct {
	Mode string `yaml:"mode"`
}

func defaults() *Config {
	return &Config{
		Server:   Server{Listen: ":8080"},
		Indexers: Indexers{RSSInterval: 15 * time.Minute},
		Metadata: Metadata{URL: DefaultMetadataURL},
		Trash:    Trash{Repo: "https://github.com/TRaSH-Guides/Guides"},
		Naming: Naming{ // TRaSH (docs/json/{sonarr,radarr}/naming), jellyfin ID variants
			Series: "{Series CleanTitleWithoutYear} {(Series Year)} [{Series ProviderId}]",
			Season: "Season {season:00}",
			Episode: "{Series CleanTitleWithoutYear} {(Series Year)} - S{season:00}E{episode:00} - {Episode CleanTitle:90} " +
				trashFileInfo,
			Daily: "{Series CleanTitleWithoutYear} {(Series Year)} - {Air-Date} - {Episode CleanTitle:90} " + trashFileInfo,
			Anime: "{Series CleanTitleWithoutYear} {(Series Year)} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle:90} " +
				"{[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{MediaInfo AudioLanguages}" +
				"{[MediaInfo VideoDynamicRangeType]}[{Mediainfo VideoCodec }{MediaInfo VideoBitDepth}bit]{-Release Group}",
			MovieFolder: "{Movie CleanTitle} ({Release Year}) [tmdbid-{TmdbId}]",
			Movie:       "{Movie CleanTitle} {(Release Year)} [tmdbid-{TmdbId}] - {{Edition Tags}} {[MediaInfo 3D]}" + trashFileInfo,
		},
		Import: Import{Mode: "hardlink"},
	}
}

// Load reads and fully validates the config file. getenv supplies secrets.
func Load(path string, getenv func(string) string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, getenv)
}

// Parse decodes strictly (unknown keys are errors), applies defaults,
// validates, and reads secrets. All problems are reported together.
func Parse(data []byte, getenv func(string) string) (*Config, error) {
	c := defaults()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("config is empty")
		}
		return nil, err
	}
	var extra yaml.Node
	if dec.Decode(&extra) != io.EOF {
		return nil, errors.New("config must be a single YAML document")
	}
	if c.Auth.Mode == "" {
		oidc := c.Auth != (Auth{})
		c.Auth.Mode = AuthLocal
		if oidc {
			c.Auth.Mode = AuthOIDC
		}
	}
	c.ProfilesManaged = c.ProfileFile == nil
	var errs []error
	if g := c.ProfileFile; g != nil {
		c.Profiles = map[string]Profile{}
		for _, kind := range []string{"series", "anime", "movie"} {
			pg := g.of(kind)
			for _, name := range sortedKeys(pg.Profiles) {
				p := pg.Profiles[name]
				p.Kind, p.GroupFormats = kind, pg.Formats
				if prev, ok := c.Profiles[name]; ok {
					errs = append(errs, errf(ProfilePath(name, p), "name already used by %s", ProfilePath(name, prev)))
					continue
				}
				c.Profiles[name] = p
			}
		}
	}
	for i := range c.APIKeys {
		c.APIKeys[i].Scope = cmp.Or(c.APIKeys[i].Scope, ScopeRead)
	}
	for i := range c.Indexers.List {
		ix := &c.Indexers.List[i]
		ix.Priority = cmp.Or(ix.Priority, 25)
		ix.Title = cmp.Or(ix.Title, ix.Name)
		ix.Mode = cmp.Or(ix.Mode, IndexerBoth)
		ix.Limits.Window = cmp.Or(ix.Limits.Window, 24*time.Hour)
		ix.Limits.Spacing = cmp.Or(ix.Limits.Spacing, 2*time.Second)
	}
	errs = append(errs, c.validate()...)
	c.Secrets, errs = readSecrets(c, getenv, errs)
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

func errf(path, format string, args ...any) error {
	return fmt.Errorf("%s: %s", path, fmt.Sprintf(format, args...))
}

// App is the app whose qualities and TRaSH data a profile uses: anime
// profiles are Sonarr profiles.
func (p Profile) App() string {
	if p.Kind == "movie" {
		return "movie"
	}
	return "series"
}

// ProfileKind is the profile kind an item needs: movie, anime (a series of
// type anime) or series.
func ProfileKind(itemKind, seriesType string) string {
	switch {
	case itemKind == "movie":
		return "movie"
	case seriesType == "anime":
		return "anime"
	}
	return "series"
}

// DefaultProfile is the default profile for an item.
func (c *Config) DefaultProfile(itemKind, seriesType string) string {
	switch ProfileKind(itemKind, seriesType) {
	case "movie":
		return c.Defaults.MovieProfile
	case "anime":
		return c.Defaults.AnimeProfile
	}
	return c.Defaults.SeriesProfile
}

// trashFileInfo ends TRaSH's standard, daily and movie file formats.
const trashFileInfo = "{[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}" +
	"{[MediaInfo VideoDynamicRangeType]}{[Mediainfo VideoCodec]}{-Release Group}"

// DefaultNaming is the default naming (TRaSH's formats).
func DefaultNaming() Naming { return defaults().Naming }
