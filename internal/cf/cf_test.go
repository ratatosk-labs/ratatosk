package cf

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ratatosk/internal/config"
	"ratatosk/internal/parse"
)

const snapshot = "../../testdata/trash"

func load(t *testing.T, kind string) *Library {
	t.Helper()
	lib, err := Load(snapshot, kind)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// spec builds a compiled spec from compact arguments.
func spec(t *testing.T, kind, impl string, value any, negate, required bool) *Spec {
	t.Helper()
	raw, _ := json.Marshal(value)
	s := &Spec{Name: impl, Implementation: impl, Negate: negate, Required: required}
	s.Fields.Value = raw
	if err := s.compile(kind); err != nil {
		t.Fatal(err)
	}
	return s
}

func series(t *testing.T, title string) Input {
	t.Helper()
	r, ok := parse.Series(title)
	if !ok {
		t.Fatalf("does not parse: %s", title)
	}
	return Input{Release: r, Languages: r.Languages}
}

// SpecificationMatchesGroup.DidMatch: per implementation, all required and
// at least one spec must match; every implementation group must pass.
func TestGroupSemantics(t *testing.T) {
	in := series(t, "Series.Title.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	title := func(re string, negate, required bool) *Spec {
		return spec(t, "series", "ReleaseTitleSpecification", re, negate, required)
	}
	group := func(re string, negate, required bool) *Spec {
		return spec(t, "series", "ReleaseGroupSpecification", re, negate, required)
	}
	cases := []struct {
		name  string
		specs []*Spec
		want  bool
	}{
		{"no specs", nil, true},
		{"one matching", []*Spec{title(`WEB-DL`, false, false)}, true},
		{"one failing", []*Spec{title(`HDTV`, false, false)}, false},
		{"any of a group", []*Spec{title(`HDTV`, false, false), title(`1080p`, false, false)}, true},
		{"required fails", []*Spec{title(`HDTV`, false, true), title(`1080p`, false, false)}, false},
		{"negated match", []*Spec{title(`HDTV`, true, false)}, true},
		{"negated required", []*Spec{title(`WEB`, true, true), title(`1080p`, false, false)}, false},
		{"all groups must pass", []*Spec{title(`1080p`, false, false), group(`^FLUX$`, false, false)}, false},
		{"groups pass", []*Spec{title(`1080p`, false, false), group(`^NTb$`, false, false)}, true},
		{"case-insensitive", []*Spec{group(`^ntb$`, false, false)}, true},
		{"lookbehind (regexp2)", []*Spec{title(`(?<=\bDDP)5\.1`, false, false)}, true},
	}
	for _, c := range cases {
		if got := (&CF{Specs: c.specs}).Matches(in); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestImplementations(t *testing.T) {
	web := series(t, "Series.Title.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb")
	pack := series(t, "Series.Title.S02.2160p.BluRay.x265-GRP")
	m, _ := parse.Movie("Movie.Title.2010.Directors.Cut.1080p.BluRay.REMUX.AVC-FGT")
	movie := Input{Release: m, Languages: m.Languages}
	nogroup := series(t, "Series Title S01E01")

	cases := []struct {
		name string
		kind string
		s    *Spec
		in   Input
		want bool
	}{
		{"source web", "series", spec(t, "series", "SourceSpecification", 3, false, false), web, true},
		{"source bluray", "series", spec(t, "series", "SourceSpecification", 6, false, false), pack, true},
		{"resolution", "series", spec(t, "series", "ResolutionSpecification", 2160, false, false), pack, true},
		{"release type single", "series", spec(t, "series", "ReleaseTypeSpecification", 1, false, false), web, true},
		{"release type pack", "series", spec(t, "series", "ReleaseTypeSpecification", 3, false, false), pack, true},
		{"modifier remux", "movie", spec(t, "movie", "QualityModifierSpecification", 5, false, false), movie, true},
		{"edition", "movie", spec(t, "movie", "EditionSpecification", `Director`, false, false), movie, true},
		{"radarr source bluray", "movie", spec(t, "movie", "SourceSpecification", 9, false, false), movie, true},
		{"empty group never matches", "series", spec(t, "series", "ReleaseGroupSpecification", `.*`, false, false), nogroup, false},
		{"language unknown", "series", spec(t, "series", "LanguageSpecification", 0, false, false), web, true},
		{"language english", "series", spec(t, "series", "LanguageSpecification", 1, false, false), Input{Languages: []string{"English"}}, true},
		{"language negated", "series", spec(t, "series", "LanguageSpecification", 4, true, false), Input{Languages: []string{"English"}}, true},
		{"indexer flag", "series", spec(t, "series", "IndexerFlagSpecification", 8, false, false), Input{Release: web.Release, IndexerFlags: 8 | 16}, true},
		{"indexer flag missing", "series", spec(t, "series", "IndexerFlagSpecification", 1, false, false), Input{Release: web.Release, IndexerFlags: 8}, false},
	}
	for _, c := range cases {
		if got := c.s.satisfied(c.in); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}

	except := spec(t, "series", "LanguageSpecification", 1, false, false)
	except.Fields.ExceptLanguage = true
	if !except.satisfied(Input{Languages: []string{"English", "German"}}) || except.satisfied(Input{Languages: []string{"English"}}) {
		t.Error("exceptLanguage")
	}
	original := spec(t, "series", "LanguageSpecification", -2, false, false)
	if !original.satisfied(Input{Languages: []string{"Japanese"}, OriginalLanguage: "Japanese"}) || original.satisfied(Input{Languages: []string{"English"}, OriginalLanguage: "Japanese"}) {
		t.Error("Original resolves to the item's original language")
	}

	size := &Spec{Implementation: "SizeSpecification"}
	size.Fields.Min, size.Fields.Max = 1, 2
	if err := size.compile("series"); err != nil {
		t.Fatal(err)
	}
	for bytes, want := range map[int64]bool{1 << 30: false, 1<<30 + 1: true, 2 << 30: true, 2<<30 + 1: false} {
		if got := size.satisfied(Input{Size: bytes}); got != want {
			t.Errorf("size %d: got %v", bytes, got)
		}
	}
}

func TestUnsupportedImplementation(t *testing.T) {
	s := &Spec{Implementation: "YearSpecification"}
	if s.compile("movie") == nil {
		t.Error("YearSpecification accepted")
	}
	if (&Spec{Implementation: "EditionSpecification"}).compile("series") == nil {
		t.Error("EditionSpecification accepted for series")
	}
}

func TestLoadAndResolveSnapshot(t *testing.T) {
	libs := map[string]*Library{"series": load(t, "series"), "movie": load(t, "movie")}

	hd := config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		Formats: []config.Format{{Trash: "b2550eb333d27b75833e25b8c2557b38"}, {Trash: "290078c8b266272a5cc8e251b5e2eb0b", Score: ptr(-10000)}}}
	p, err := Resolve("hd", hd, libs["series"])
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Tiers) == 0 || p.Cutoff < 0 || p.Scores["290078c8b266272a5cc8e251b5e2eb0b"] != -10000 {
		t.Errorf("resolved: %+v", p)
	}
	if got := p.Scores["e6258996055b9fbab7e9cb2f75819294"]; got != libs["series"].CFs["e6258996055b9fbab7e9cb2f75819294"].Scores["default"] {
		t.Errorf("WEB Tier 01 score from TRaSH default: %d", got)
	}
	// TRaSH items are highest first; tiers are lowest first.
	if top := p.Tiers[len(p.Tiers)-1]; !strings.Contains(strings.Join(top.Qualities, ","), "1080p") {
		t.Errorf("top tier %+v", top)
	}

	in := series(t, "Series.Title.S01E01.REPACK.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb")
	var names []string
	for _, c := range Match(p.Formats, in) {
		names = append(names, c.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "Repack/Proper") {
		t.Errorf("matched %v", names)
	}

	for name, bad := range map[string]config.Profile{
		"no trash profile": {Kind: "series", TrashProfile: strings.Repeat("a", 32)},
		"no format":        {Kind: "series", Qualities: []string{"HDTV-720p"}, Cutoff: "HDTV-720p", Formats: []config.Format{{Trash: strings.Repeat("b", 32)}}},
		"cutoff":           {Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1", Cutoff: "Bluray-2160p"},
	} {
		if _, err := Resolve(name, bad, libs["series"]); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func ptr(i int) *int { return &i }

func TestFetch(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name, body string) {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	add("Guides-abc/docs/json/sonarr/cf/x.json", `{"trash_id":"x","name":"X","specifications":[]}`)
	add("Guides-abc/docs/json/radarr/quality-profiles/p.json", `{"trash_id":"p","name":"P"}`)
	add("Guides-abc/docs/other/ignored.json", `{}`)
	tw.Close()
	gz.Close()

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/TRaSH/Guides/archive/abc.tar.gz" {
			http.NotFound(w, r)
			return
		}
		w.Write(buf.Bytes())
	}))
	defer srv.Close()

	cache := t.TempDir()
	for range 2 {
		dir, err := Fetch(context.Background(), srv.Client(), cache, srv.URL+"/TRaSH/Guides", "abc")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "sonarr", "cf", "x.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "other")); err == nil {
			t.Error("extracted unrelated files")
		}
	}
	if hits != 1 {
		t.Errorf("downloaded %d times, want once", hits)
	}
}

// TestFullTrash loads a complete TRaSH checkout (RATATOSK_TRASH_DIR=<repo>/docs/json)
// and resolves every TRaSH profile. Skipped without the variable.
func TestFullTrash(t *testing.T) {
	dir := os.Getenv("RATATOSK_TRASH_DIR")
	if dir == "" {
		t.Skip("RATATOSK_TRASH_DIR not set")
	}
	for _, kind := range []string{"series", "movie"} {
		lib, err := Load(dir, kind)
		if err != nil {
			t.Fatal(err)
		}
		for id, c := range lib.CFs {
			if c.err != nil {
				t.Errorf("%s %s: %v", kind, id, c.err)
			}
		}
		for id, tp := range lib.Profiles {
			if _, err := Resolve(tp.Name, config.Profile{Kind: kind, TrashProfile: id}, lib); err != nil {
				t.Errorf("%s profile %s: %v", kind, tp.Name, err)
			}
		}
		t.Logf("%s: %d custom formats, %d profiles", kind, len(lib.CFs), len(lib.Profiles))
	}
}

func TestProfileIncludesDefaultGroups(t *testing.T) {
	lib := load(t, "series")
	p, err := Resolve("web", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1"}, lib)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range p.Formats {
		names = append(names, c.Name)
	}
	// formatItems alone do not list these; default cf-groups including WEB-1080p do.
	for _, want := range []string{"Language: Not Original", "AMZN", "LQ"} {
		if !slices.Contains(names, want) {
			t.Errorf("profile lacks %q: %v", want, names)
		}
	}
}

func TestGroupFormats(t *testing.T) {
	lib := load(t, "series")
	const repack, bad = "b2550eb333d27b75833e25b8c2557b38", "290078c8b266272a5cc8e251b5e2eb0b"
	p, err := Resolve("hd", config.Profile{Kind: "series", TrashProfile: "72dae194fc92bf828f32cde7744e51a1",
		GroupFormats: []config.Format{{Trash: repack, Score: ptr(5)}, {Trash: bad, Score: ptr(-1)}},
		Formats:      []config.Format{{Trash: bad, Score: ptr(-10000)}}}, lib)
	if err != nil {
		t.Fatal(err)
	}
	if p.Scores[repack] != 5 || p.Scores[bad] != -10000 {
		t.Errorf("group format %d (want 5), overridden by the profile %d (want -10000)", p.Scores[repack], p.Scores[bad])
	}
	_, err = Resolve("hd", config.Profile{Kind: "series", Qualities: []string{"HDTV-720p"}, Cutoff: "HDTV-720p",
		GroupFormats: []config.Format{{Trash: strings.Repeat("b", 32)}}}, lib)
	if err == nil || !strings.Contains(err.Error(), "profiles.series.formats[0]: no series TRaSH custom format") {
		t.Errorf("unknown group format: %v", err)
	}
}
