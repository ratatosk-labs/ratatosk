package cf

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Library is the TRaSH data for one app ("series" = Sonarr, "movie" = Radarr).
type Library struct {
	Kind     string
	CFs      map[string]*CF             // by trash_id
	Profiles map[string]*TrashProfile   // by trash_id
	Sizes    map[string]map[string]Size // quality-size "type" (series, anime, movie) -> quality -> limits
	Groups   []*Group
}

// TrashProfile is a TRaSH quality-profile JSON.
type TrashProfile struct {
	ID                    string            `json:"trash_id"`
	Name                  string            `json:"name"`
	ScoreSet              string            `json:"trash_score_set"`
	UpgradeAllowed        bool              `json:"upgradeAllowed"`
	Cutoff                string            `json:"cutoff"`
	MinFormatScore        int               `json:"minFormatScore"`
	CutoffFormatScore     int               `json:"cutoffFormatScore"`
	MinUpgradeFormatScore int               `json:"minUpgradeFormatScore"`
	Language              string            `json:"language"`          // Radarr profiles
	Description           string            `json:"trash_description"` // HTML with <br>
	URL                   string            `json:"trash_url"`         // its TRaSH guide page
	Group                 int               `json:"group"`             // TRaSH's ordering; 10+ are regional and special
	Items                 []ProfileItem     `json:"items"`             // highest first
	FormatItems           map[string]string `json:"formatItems"`       // CF name -> trash_id
}

// ProfileItem is a quality, or a group of qualities ranked equally.
type ProfileItem struct {
	Name    string   `json:"name"`
	Allowed bool     `json:"allowed"`
	Items   []string `json:"items"` // group members; empty for a single quality
}

var apps = map[string]string{"series": "sonarr", "movie": "radarr"}

// Dir returns where ref is cached under cacheDir.
func Dir(cacheDir, ref string) string { return filepath.Join(cacheDir, "trash", ref) }

// Fetch makes sure the TRaSH JSON for ref is in cacheDir, downloading the
// repository archive once. Only docs/json/{sonarr,radarr}/{cf,cf-groups,quality-profiles,quality-size}
// is kept. It returns the directory holding sonarr/ and radarr/.
func Fetch(ctx context.Context, client *http.Client, cacheDir, repo, ref string) (string, error) {
	dir := Dir(cacheDir, ref)
	if _, err := os.Stat(filepath.Join(dir, ".complete-v3")); err == nil {
		return dir, nil
	}
	url := strings.TrimSuffix(repo, "/") + "/archive/" + ref + ".tar.gz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ratatosk")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("trash: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("trash: GET %s: %s", url, resp.Status)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ref+".tmp-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := extract(resp.Body, tmp); err != nil {
		return "", fmt.Errorf("trash: %s: %w", url, err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".complete-v3"), nil, 0o640); err != nil {
		return "", err
	}
	os.RemoveAll(dir)
	return dir, os.Rename(tmp, dir)
}

func extract(r io.Reader, dst string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		// <repo>-<sha>/docs/json/<app>/<cf|cf-groups|quality-profiles|quality-size>/<name>.json
		parts := strings.Split(h.Name, "/")
		if h.Typeflag != tar.TypeReg || len(parts) != 6 || parts[1] != "docs" || parts[2] != "json" ||
			(parts[3] != "sonarr" && parts[3] != "radarr") ||
			(parts[4] != "cf" && parts[4] != "cf-groups" && parts[4] != "quality-profiles" && parts[4] != "quality-size") || path.Ext(parts[5]) != ".json" {
			continue
		}
		out := filepath.Join(dst, parts[3], parts[4], filepath.Base(parts[5]))
		if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(tr, 4<<20))
		if err != nil {
			return err
		}
		if err := os.WriteFile(out, data, 0o640); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return errors.New("archive has no docs/json custom formats")
	}
	return nil
}

// Load reads the cached TRaSH JSON of kind from dir (as returned by Fetch).
func Load(dir, kind string) (*Library, error) {
	app, ok := apps[kind]
	if !ok {
		return nil, fmt.Errorf("unknown kind %q", kind)
	}
	lib := &Library{Kind: kind, CFs: map[string]*CF{}, Profiles: map[string]*TrashProfile{}, Sizes: map[string]map[string]Size{}}
	err := readAll(filepath.Join(dir, app, "cf"), func(name string, data []byte) error {
		var c CF
		if err := json.Unmarshal(data, &c); err != nil {
			return err
		}
		var raw struct {
			Specs json.RawMessage `json:"specifications"`
		}
		json.Unmarshal(data, &raw)
		c.specs = raw.Specs
		for _, s := range c.Specs {
			if err := s.compile(kind); err != nil && c.err == nil {
				c.err = fmt.Errorf("custom format %q (%s): %w", c.Name, c.ID, err)
			}
		}
		lib.CFs[c.ID] = &c
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = readAll(filepath.Join(dir, app, "quality-profiles"), func(name string, data []byte) error {
		var p TrashProfile
		if err := json.Unmarshal(data, &p); err != nil {
			return err
		}
		lib.Profiles[p.ID] = &p
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = readAll(filepath.Join(dir, app, "cf-groups"), func(name string, data []byte) error {
		var g Group
		if err := json.Unmarshal(data, &g); err != nil {
			return err
		}
		lib.Groups = append(lib.Groups, &g)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // older refs have no cf-groups
		return nil, err
	}
	err = readAll(filepath.Join(dir, app, "quality-size"), func(name string, data []byte) error {
		var qs struct {
			Type      string `json:"type"`
			Qualities []struct {
				Quality string `json:"quality"`
				Size
			} `json:"qualities"`
		}
		if err := json.Unmarshal(data, &qs); err != nil {
			return err
		}
		m := map[string]Size{}
		for _, q := range qs.Qualities {
			m[q.Quality] = q.Size
		}
		lib.Sizes[qs.Type] = m
		return nil
	})
	return lib, err
}

func readAll(dir string, fn func(name string, data []byte) error) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		if err := fn(e.Name(), data); err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(dir, e.Name()), err)
		}
	}
	return nil
}

// Size is a quality's size limits in MB per minute of runtime (TRaSH
// quality-size; upstream QualityDefinition). Zero Max means unlimited.
type Size struct {
	Min       float64 `json:"min"`
	Preferred float64 `json:"preferred"`
	Max       float64 `json:"max"`
}

// Group is a TRaSH custom-format group (docs/json/<app>/cf-groups).
type Group struct {
	ID            string `json:"trash_id"`
	Name          string `json:"name"`
	Default       flag   `json:"default"`
	CustomFormats []struct {
		ID       string `json:"trash_id"`
		Required bool   `json:"required"`
		Default  flag   `json:"default"`
	} `json:"custom_formats"`
	QualityProfiles struct {
		Include map[string]string `json:"include"` // profile name -> profile trash_id
	} `json:"quality_profiles"`
}

// flag is a TRaSH boolean, written as true or "true".
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	*f = flag(s == "true")
	return nil
}

// profileFormats are the custom formats a TRaSH profile brings: its
// formatItems plus, from each default group that includes the profile, the
// required or default formats (as configarr and recyclarr apply them).
func (lib *Library) profileFormats(tp *TrashProfile) []string {
	ids := sortedValues(tp.FormatItems)
	for _, g := range lib.Groups {
		if !g.Default {
			continue
		}
		if _, ok := g.QualityProfiles.Include[tp.Name]; !ok {
			continue
		}
		for _, c := range g.CustomFormats {
			if (c.Required || bool(c.Default)) && !slices.Contains(ids, c.ID) {
				ids = append(ids, c.ID)
			}
		}
	}
	return ids
}

// Prune removes cached commits under cacheDir other than keep (downloads
// in progress, named <ref>.tmp-*, are left alone).
func Prune(cacheDir string, keep []string) {
	entries, err := os.ReadDir(filepath.Join(cacheDir, "trash"))
	if err != nil {
		return
	}
	for _, e := range entries {
		if ref := e.Name(); e.IsDir() && len(ref) == 40 && !slices.Contains(keep, ref) {
			os.RemoveAll(filepath.Join(cacheDir, "trash", e.Name()))
		}
	}
}
