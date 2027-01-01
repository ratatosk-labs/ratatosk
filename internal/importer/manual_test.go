package importer

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ratatosk/internal/config"
	"ratatosk/internal/library"
	"ratatosk/internal/parse"
)

func TestFolders(t *testing.T) {
	n := testNaming
	n.Series = "{Series Title} ({Year}) [tvdbid-{TvdbId}]"
	if got := SeriesFolder(n, NameData{Title: "Marvel's Agents: S.H.I.E.L.D.", Year: 2013, TvdbID: 263365}); got != "Marvel's Agents - S.H.I.E.L.D. (2013) [tvdbid-263365]" {
		t.Errorf("series folder %q", got)
	}
	if got := MovieFolder(n, NameData{Title: "Alien³", Year: 1992, TmdbID: 8077}); got != "Alien³ (1992) [tmdbid-8077]" {
		t.Errorf("movie folder %q", got)
	}
}

func TestManualCandidatesAndImport(t *testing.T) {
	e := newEnv(t)
	dir := e.write("Some.Folder", map[string]int{
		"The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv": 1000,
		"abc123.mkv": 900,
		"The.Film.2024.1080p.BluRay.x264-GRP.mkv": 2000,
	})
	cands, err := e.im.ManualCandidates(e.ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ManualFile{}
	for _, c := range cands {
		got[filepath.Base(c.Path)] = c
	}
	if c := got["The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"]; c.ItemID != e.series || len(c.EpisodeIDs) != 1 ||
		c.EpisodeIDs[0] != e.eps["1x2"] || c.Quality.Name != "WEBDL-1080p" || len(c.Rejections) != 0 {
		t.Errorf("episode: %+v", c)
	}
	if c := got["abc123.mkv"]; c.ItemID != 0 || len(c.Rejections) == 0 {
		t.Errorf("obfuscated: %+v", c)
	}
	if c := got["The.Film.2024.1080p.BluRay.x264-GRP.mkv"]; c.ItemID != e.movie || c.Quality.Name != "Bluray-1080p" {
		t.Errorf("movie: %+v", c)
	}
	if _, err := e.im.ManualCandidates(e.ctx, "/etc", nil); err == nil {
		t.Error("paths outside downloads and roots are refused")
	}

	admin := library.Actor{ID: "admin", Name: "Ada"}
	// The admin maps the obfuscated file to 1x03 and overrides the quality.
	out, err := e.im.ManualImport(e.ctx, admin, []ManualRequest{
		{Path: filepath.Join(dir, "abc123.mkv"), ItemID: e.series, EpisodeIDs: []int64{e.eps["1x3"]},
			Quality: &parse.Quality{Name: "HDTV-720p", Version: 1}},
		{Path: filepath.Join(dir, "The.Film.2024.1080p.BluRay.x264-GRP.mkv"), ItemID: e.movie},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Season 01/The Show - S01E03 - Three [HDTV-720p].mkv", "The Film (2024) [Bluray-1080p].mkv"}
	if len(out) != 2 || !strings.HasSuffix(out[0], want[0]) || !strings.HasSuffix(out[1], want[1]) {
		t.Fatalf("imported %v", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "abc123.mkv")); err != nil {
		t.Error("hardlink mode keeps the download's file")
	}
	if e.episodeFile("1x3") == 0 {
		t.Error("1x03 not linked")
	}
	hist, _ := e.st.Q.ListHistoryForItem(e.ctx, sql.NullInt64{Int64: e.series, Valid: true})
	if len(hist) == 0 || hist[0].Action != "file.imported" || hist[0].Actor != "admin" {
		t.Errorf("history %+v", hist)
	}

	// A stray file inside the series folder is moved into place.
	stray := filepath.Join(e.cfg.Paths.Roots.Series, "The Show (2024)", "show.s01e04.720p.hdtv.mkv")
	os.WriteFile(stray, make([]byte, 10), 0o644)
	if _, err := e.im.ManualImport(e.ctx, admin, []ManualRequest{{Path: stray, ItemID: e.series, EpisodeIDs: []int64{e.eps["1x4"]}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Error("files under the roots are moved, not linked")
	}
}

func TestRenamePlan(t *testing.T) {
	e := newEnv(t)
	dir := e.write("job", map[string]int{"The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv": 10})
	e.im.ManualImport(e.ctx, library.System, []ManualRequest{{Path: filepath.Join(dir, "The.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"),
		ItemID: e.series, EpisodeIDs: []int64{e.eps["1x1"]}}})
	// a repack keeps "Repack" in {Quality Full} (Sonarr stores IsRepack with the file's quality)
	repack := e.write("job2", map[string]int{"The.Show.S01E02.REPACK.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv": 10})
	e.im.ManualImport(e.ctx, library.System, []ManualRequest{{Path: filepath.Join(repack, "The.Show.S01E02.REPACK.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv"),
		ItemID: e.series, EpisodeIDs: []int64{e.eps["1x2"]}}})
	plan, err := e.im.RenamePlan(e.ctx, e.series)
	if err != nil || len(plan) != 0 {
		t.Fatalf("fresh import needs no rename: %v %v", plan, err)
	}
	// files recorded before the flag was kept: the release title tells
	if _, err := e.st.DB.ExecContext(e.ctx, `UPDATE files SET parse_json = '{}'`); err != nil {
		t.Fatal(err)
	}
	if plan, err = e.im.RenamePlan(e.ctx, e.series); err != nil || len(plan) != 0 {
		t.Fatalf("older records: %v %v", plan, err)
	}
	e.cfg.Naming.Episode = "{Series Title} S{season:00}E{episode:00}"
	plan, err = e.im.RenamePlan(e.ctx, e.series)
	if err != nil || len(plan) != 2 || plan[0].To != "Season 01/The Show S01E01.mkv" {
		t.Fatalf("plan %+v %v", plan, err)
	}
}

// With TRaSH's formats a name takes media info from the file, x265 from the
// release; a rename plan reads files not read yet.
func TestMediaInfoNames(t *testing.T) {
	e := newEnv(t)
	e.cfg.Naming = config.DefaultNaming()
	mkv, _ := os.ReadFile("../tracks/testdata/hdr10.mkv")
	dir := filepath.Join(e.downloads, "job")
	os.MkdirAll(dir, 0o755)
	src := filepath.Join(dir, "The.Show.S01E01.2160p.WEB-DL.DDP5.1.HDR10.x265-NTb.mkv")
	os.WriteFile(src, mkv, 0o644)
	if _, err := e.im.ManualImport(e.ctx, library.System, []ManualRequest{{Path: src, ItemID: e.series, EpisodeIDs: []int64{e.eps["1x1"]}}}); err != nil {
		t.Fatal(err)
	}
	files, _ := e.st.Q.ListFiles(e.ctx, e.series)
	want := "Season 01/The Show (2024) - S01E01 - One [WEBDL-2160p][EAC3 5.1][HDR10][x265]-NTb.mkv"
	if len(files) != 1 || files[0].RelPath != want {
		t.Fatalf("files %+v", files)
	}
	e.st.DB.ExecContext(e.ctx, `UPDATE files SET tracks_json = ''`)
	if plan, err := e.im.RenamePlan(e.ctx, e.series); err != nil || len(plan) != 0 {
		t.Errorf("unread file: %+v %v", plan, err)
	}
	e.st.DB.ExecContext(e.ctx, `UPDATE files SET tracks_json = '{}'`) // could not be read
	plan, err := e.im.RenamePlan(e.ctx, e.series)
	if err != nil || len(plan) != 1 || plan[0].To != "Season 01/The Show (2024) - S01E01 - One [WEBDL-2160p]-NTb.mkv" {
		t.Errorf("no media info: %+v %v", plan, err)
	}
}

// A name without a language tag is the item's original language, as the
// automatic import has it from the grab (AggregateLanguages); a TRaSH
// "Language: Not Original" format must not match it.
func TestManualImportOriginalLanguage(t *testing.T) {
	e := newEnv(t)
	dir := e.write("Some.Folder", map[string]int{
		"The.Show.S01E05.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb.mkv":        1000,
		"The.Show.S01E04.GERMAN.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb.mkv": 1000,
	})
	admin := library.Actor{ID: "admin", Name: "Ada"}
	if _, err := e.im.ManualImport(e.ctx, admin, []ManualRequest{
		{Path: filepath.Join(dir, "The.Show.S01E05.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb.mkv"), ItemID: e.series, EpisodeIDs: []int64{e.eps["1x5"]}},
		{Path: filepath.Join(dir, "The.Show.S01E04.GERMAN.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb.mkv"), ItemID: e.series, EpisodeIDs: []int64{e.eps["1x4"]}},
	}); err != nil {
		t.Fatal(err)
	}
	langs := map[int64]string{}
	for _, f := range e.files(e.series) {
		var extra struct{ Languages []string }
		json.Unmarshal([]byte(f.ParseJson), &extra)
		langs[f.ID] = strings.Join(extra.Languages, ",")
	}
	if got := langs[e.episodeFile("1x5")]; got != "English" {
		t.Errorf("untagged name: languages %q, want English", got)
	}
	if got := langs[e.episodeFile("1x4")]; got != "German" {
		t.Errorf("tagged name: languages %q, want German", got)
	}

	r, _ := parse.Series("The.Show.S01E05.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb")
	untagged := e.im.manualInfo("hd", "series", "English", r, nil, r.ReleaseTitle)
	r.Languages = []string{"English"}
	english := e.im.manualInfo("hd", "series", "English", r, nil, r.ReleaseTitle)
	if untagged.Score != english.Score {
		t.Errorf("untagged score %d, want the English score %d", untagged.Score, english.Score)
	}
}
