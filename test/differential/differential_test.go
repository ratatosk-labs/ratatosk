//go:build differential

// Package differential compares ratatosk with real Sonarr and Radarr: both are
// started in containers (docker CLI), loaded with every TRaSH custom format,
// and asked to parse the corpus via GET /api/v3/parse. Parsed fields and
// matched custom formats must agree unless the difference is listed in
// testdata/differential/accepted_diffs.yaml.
//
// Run with `just differential` (images are pinned in the justfile).
package differential

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"ratatosk/internal/cf"
	"ratatosk/internal/parse"
)

// trashRef must match a ref used by the test configs.
const trashRef = "f5fd613347f6666fa55912f5863b6205161dd442"

var (
	cfSeenMu sync.Mutex
	cfSeen   = map[string]bool{}
)

const acceptedPath = "../../testdata/differential/accepted_diffs.yaml"

type app struct {
	name, kind, image, port string
	base, key               string
	c                       *http.Client
	cfHits                  atomic.Int64
}

func TestDifferential(t *testing.T) {
	ctx := context.Background()
	cache, _ := os.UserCacheDir()
	dir, err := cf.Fetch(ctx, http.DefaultClient, filepath.Join(cache, "ratatosk"), "https://github.com/TRaSH-Guides/Guides", trashRef)
	if err != nil {
		t.Fatal(err)
	}
	accepted := map[string]string{}
	if data, err := os.ReadFile(acceptedPath); err == nil {
		if err := yaml.Unmarshal(data, &accepted); err != nil {
			t.Fatal(err)
		}
	}

	apps := []*app{
		{name: "sonarr", kind: "series", image: env("RATATOSK_SONARR_IMAGE"), port: "8989"},
		{name: "radarr", kind: "movie", image: env("RATATOSK_RADARR_IMAGE"), port: "7878"},
	}
	var mu sync.Mutex
	diffs := map[string]string{}
	var wg sync.WaitGroup
	for _, a := range apps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := a.run(t, dir)
			mu.Lock()
			defer mu.Unlock()
			for k, v := range d {
				diffs[k] = v
			}
		}()
	}
	wg.Wait()

	keys := slices.Sorted(mapsKeys(diffs))
	unexpected := 0
	for _, k := range keys {
		if _, ok := accepted[k]; !ok {
			unexpected++
			t.Errorf("%s\n    %s", k, diffs[k])
		}
	}
	for k := range accepted {
		if _, ok := diffs[k]; !ok {
			t.Logf("accepted diff no longer occurs, remove it: %s", k)
		}
	}
	t.Logf("%d differences, %d unexpected", len(diffs), unexpected)
	if os.Getenv("RATATOSK_WRITE_DIFFS") != "" {
		writeDiffs(t, os.Getenv("RATATOSK_WRITE_DIFFS"), keys, diffs)
	}
}

func env(k string) string {
	v := os.Getenv(k)
	if v == "" {
		panic(k + " is required (see `just differential`)")
	}
	return v
}

func mapsKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// run starts the app, loads TRaSH custom formats and compares the corpus.
func (a *app) run(t *testing.T, trashDir string) map[string]string {
	a.start(t)
	lib, err := cf.Load(trashDir, a.kind)
	if err != nil {
		t.Fatal(err)
	}
	var all []*cf.CF
	for _, c := range lib.CFs {
		all = append(all, c)
	}
	a.loadFormats(t, filepath.Join(trashDir, a.name, "cf"))

	var formats []struct{ Name string }
	if err := a.get("/api/v3/customformat", &formats); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d custom formats loaded (ratatosk: %d)", a.name, len(formats), len(all))
	titles := append(corpus(t, a.name), groupTitles(t, a.kind, filepath.Join(trashDir, a.name, "cf"))...)
	t.Logf("%s: comparing %d titles", a.name, len(titles))
	diffs := map[string]string{}
	var mu sync.Mutex
	work := make(chan string)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for title := range work {
				if d := a.compare(t, title, all); d != "" {
					mu.Lock()
					diffs[a.name+" "+title] = d
					mu.Unlock()
				}
			}
		}()
	}
	for _, title := range titles {
		work <- title
	}
	close(work)
	wg.Wait()
	cfSeenMu.Lock()
	distinct := 0
	for k := range cfSeen {
		if strings.HasPrefix(k, a.name+"/") {
			distinct++
		}
	}
	cfSeenMu.Unlock()
	t.Logf("%s: %d titles matched a custom format upstream; %d of %d formats exercised", a.name, a.cfHits.Load(), distinct, len(all))
	return diffs
}

func (a *app) start(t *testing.T) {
	out, err := exec.Command("docker", "run", "-d", "--rm", "-e", "PUID=1000", "-e", "PGID=1000",
		"-e", "TZ=Etc/UTC", "-p", "127.0.0.1::"+a.port, a.image).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: docker run: %v\n%s", a.name, err, out)
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", id).Run() })
	out, err = exec.Command("docker", "port", id, a.port).Output()
	if err != nil {
		t.Fatalf("%s: docker port: %v", a.name, err)
	}
	a.base = "http://" + strings.TrimSpace(strings.Split(string(out), "\n")[0])
	a.c = &http.Client{Timeout: 30 * time.Second}

	keyRe := regexp.MustCompile(`<ApiKey>(\w+)</ApiKey>`)
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		if a.key == "" {
			if cfg, err := exec.Command("docker", "exec", id, "cat", "/config/config.xml").Output(); err == nil {
				if m := keyRe.FindSubmatch(cfg); m != nil {
					a.key = string(m[1])
				}
			}
		}
		if a.key != "" {
			var status struct{ Version string }
			if a.get("/api/v3/system/status", &status) == nil && status.Version != "" {
				t.Logf("%s %s at %s", a.name, status.Version, a.base)
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
	logs, _ := exec.Command("docker", "logs", "--tail", "50", id).CombinedOutput()
	t.Fatalf("%s did not become ready\n%s", a.name, logs)
}

func (a *app) get(path string, v any) error {
	req, _ := http.NewRequest(http.MethodGet, a.base+path, nil)
	req.Header.Set("X-Api-Key", a.key)
	resp, err := a.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("GET %s: %s %s", path, resp.Status, b)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// loadFormats posts every TRaSH custom format, converting TRaSH's fields
// object into the API's [{name, value}] list.
func (a *app) loadFormats(t *testing.T, dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var src struct {
			Name  string `json:"name"`
			Specs []struct {
				Name           string         `json:"name"`
				Implementation string         `json:"implementation"`
				Negate         bool           `json:"negate"`
				Required       bool           `json:"required"`
				Fields         map[string]any `json:"fields"`
			} `json:"specifications"`
		}
		if err := json.Unmarshal(data, &src); err != nil {
			t.Fatal(err)
		}
		type field struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		}
		var specs []map[string]any
		for _, s := range src.Specs {
			var fields []field
			for k, v := range s.Fields {
				fields = append(fields, field{k, v})
			}
			specs = append(specs, map[string]any{"name": s.Name, "implementation": s.Implementation,
				"negate": s.Negate, "required": s.Required, "fields": fields})
		}
		body, _ := json.Marshal(map[string]any{"name": src.Name, "includeCustomFormatWhenRenaming": false, "specifications": specs})
		req, _ := http.NewRequest(http.MethodPost, a.base+"/api/v3/customformat", strings.NewReader(string(body)))
		req.Header.Set("X-Api-Key", a.key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			t.Errorf("%s: custom format %q rejected: %s %s", a.name, src.Name, resp.Status, b)
		}
	}
}

// corpus is every release title from the ported parser fixtures plus
// testdata/differential/<app>.txt.
func corpus(t *testing.T, app string) []string {
	seen := map[string]bool{}
	files, _ := filepath.Glob("../../testdata/parse/" + app + "/*.yaml")
	files = append(files, "../../testdata/differential/"+app+".txt")
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasSuffix(f, ".txt") {
				if line != "" && !strings.HasPrefix(line, "#") {
					seen[line] = true
				}
				continue
			}
			var c struct{ Title string }
			if l, ok := strings.CutPrefix(line, "- "); ok && json.Unmarshal([]byte(l), &c) == nil && strings.TrimSpace(c.Title) != "" {
				seen[c.Title] = true
			}
		}
		fh.Close()
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

type apiQuality struct {
	Quality  struct{ Name string } `json:"quality"`
	Revision struct {
		Version  int  `json:"version"`
		IsRepack bool `json:"isRepack"`
	} `json:"revision"`
}

type apiParse struct {
	Episode *struct {
		SeriesTitle    string     `json:"seriesTitle"`
		SeasonNumbers  []int      `json:"seasonNumbers"`
		EpisodeNumbers []int      `json:"episodeNumbers"`
		Absolute       []int      `json:"absoluteEpisodeNumbers"`
		AirDate        string     `json:"airDate"`
		FullSeason     bool       `json:"fullSeason"`
		Quality        apiQuality `json:"quality"`
		ReleaseGroup   string     `json:"releaseGroup"`
	} `json:"parsedEpisodeInfo"`
	Movie *struct {
		Title        string     `json:"primaryMovieTitle"`
		Year         int        `json:"year"`
		Edition      string     `json:"edition"`
		Quality      apiQuality `json:"quality"`
		ReleaseGroup string     `json:"releaseGroup"`
	} `json:"parsedMovieInfo"`
	Languages     []struct{ ID int } `json:"languages"`
	CustomFormats []struct{ Name string }
}

func (a *app) compare(t *testing.T, title string, all []*cf.CF) string {
	var got apiParse
	if err := a.get("/api/v3/parse?title="+url.QueryEscape(title), &got); err != nil {
		return "api error: " + err.Error()
	}
	var r *parse.Result
	var ok bool
	if a.kind == "movie" {
		r, ok = parse.Movie(title)
	} else if r, ok = parse.Series(title); !ok {
		r, ok = parse.SeasonTitle(title)
	}
	theirs := got.Episode != nil || got.Movie != nil
	if ok != theirs {
		return fmt.Sprintf("parsable: ratatosk %v, %s %v", ok, a.name, theirs)
	}
	if !ok {
		return ""
	}

	var d []string
	cmp := func(field string, mine, theirs any) {
		if m, o := fmt.Sprint(mine), fmt.Sprint(theirs); m != o {
			d = append(d, fmt.Sprintf("%s: ratatosk %s, %s %s", field, m, a.name, o))
		}
	}
	var q apiQuality
	if e := got.Episode; e != nil {
		q = e.Quality
		cmp("title", r.Title, e.SeriesTitle)
		cmp("seasons", nz(r.Seasons), nz(e.SeasonNumbers))
		cmp("episodes", nz(r.Episodes), nz(e.EpisodeNumbers))
		cmp("absolute", nz(r.Absolute), nz(e.Absolute))
		cmp("air_date", r.AirDate, e.AirDate)
		cmp("full_season", r.FullSeason, e.FullSeason)
		cmp("group", r.Group, e.ReleaseGroup)
	} else {
		m := got.Movie
		q = m.Quality
		cmp("title", r.Title, m.Title)
		cmp("year", r.Year, m.Year)
		cmp("edition", r.Edition, m.Edition)
		cmp("group", r.Group, m.ReleaseGroup)
	}
	cmp("quality", r.Quality.Name, q.Quality.Name)
	cmp("version", r.Quality.Version, q.Revision.Version)
	cmp("repack", r.Quality.Repack, q.Revision.IsRepack)

	var mine, theirLangs []int
	for _, l := range r.Languages {
		id, _ := parse.LanguageID(a.kind, l)
		mine = append(mine, id)
	}
	for _, l := range got.Languages {
		theirLangs = append(theirLangs, l.ID)
	}
	sort.Ints(mine)
	sort.Ints(theirLangs)
	cmp("languages", mine, theirLangs)

	var myCFs, theirCFs []string
	if len(got.CustomFormats) > 0 {
		a.cfHits.Add(1)
	}
	cfSeenMu.Lock()
	for _, c := range got.CustomFormats {
		cfSeen[a.name+"/"+c.Name] = true
	}
	cfSeenMu.Unlock()
	for _, c := range cf.Match(all, cf.Input{Release: r, Languages: r.Languages}) {
		myCFs = append(myCFs, c.Name)
	}
	for _, c := range got.CustomFormats {
		theirCFs = append(theirCFs, c.Name)
	}
	sort.Strings(myCFs)
	sort.Strings(theirCFs)
	cmp("custom_formats", myCFs, theirCFs)
	return strings.Join(d, "; ")
}

func nz(v []int) []int {
	if v == nil {
		return []int{}
	}
	return v
}

func writeDiffs(t *testing.T, path string, keys []string, diffs map[string]string) {
	var b strings.Builder
	for _, k := range keys {
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(diffs[k])
		fmt.Fprintf(&b, "%s: %s\n", kb, vb)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

var simpleGroups = regexp.MustCompile(`^\^\(([A-Za-z0-9._ -]+(?:\|[A-Za-z0-9._ -]+)*)\)\$$`)

// groupTitles synthesises releases for every group named by a TRaSH
// release-group condition of the form ^(A|B|C)$, so group tiers are exercised.
func groupTitles(t *testing.T, kind, dir string) []string {
	templates := []string{"Series.Title.S01E01.1080p.WEB-DL.DDP5.1.H.264-%s", "Series.Title.S01E01.1080p.BluRay.x264-%s"}
	if kind == "movie" {
		templates = []string{"Movie.Title.2020.1080p.WEB-DL.DDP5.1.H.264-%s", "Movie.Title.2020.1080p.BluRay.x264-%s"}
	}
	entries, _ := os.ReadDir(dir)
	seen := map[string]bool{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var c struct {
			Specs []struct {
				Implementation string `json:"implementation"`
				Fields         struct {
					Value any `json:"value"`
				} `json:"fields"`
			} `json:"specifications"`
		}
		json.Unmarshal(data, &c)
		for _, s := range c.Specs {
			v, _ := s.Fields.Value.(string)
			if m := simpleGroups.FindStringSubmatch(v); s.Implementation == "ReleaseGroupSpecification" && m != nil {
				for _, g := range strings.Split(m[1], "|") {
					for _, tpl := range templates {
						seen[fmt.Sprintf(tpl, g)] = true
					}
				}
			}
		}
	}
	return slices.Sorted(func(yield func(string) bool) {
		for s := range seen {
			if !yield(s) {
				return
			}
		}
	})
}
