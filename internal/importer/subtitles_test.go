package importer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"ratatosk/internal/parse"
)

func TestSubtitleLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"Show.S01E02.en.srt": "en", "Show.S01E02.eng.forced.srt": "en forced", "Show.S01E02.ja.sdh.ass": "ja sdh",
		"2_English.srt": "en", "3_Japanese.ass": "ja", "Show.S01E02.srt": "",
	} {
		lang, tags := parse.SubtitleLanguage(in)
		got := lang
		for _, t := range tags {
			got += " " + t
		}
		if got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// Subtitles come along on import (Sonarr's extra files, always on): by name,
// by season and episode in a Subs folder, or as the folder's only video's.
func TestImportSubtitles(t *testing.T) {
	season := func(e *env) string { return filepath.Join(e.cfg.Paths.Roots.Series, "The Show (2024)", "Season 01") }
	video := "The Show - S01E02 - Two [WEBDL-1080p]"

	t.Run("by name and Subs folder", func(t *testing.T) {
		e := newEnv(t)
		title := "The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb"
		dl := e.grab(title, e.series, web, "1x2")
		dir := e.write(title, map[string]int{title + ".mkv": 2000, title + ".en.srt": 5, title + ".en.forced.srt": 5,
			"Subs/The.Show.S01E02/2_English.srt": 5, "Subs/The.Show.S01E02/3_Japanese.ass": 5, "Subs/The.Show.S01E03/2_English.srt": 5})
		if out, err := e.im.Import(e.ctx, dl, dir); err != nil || !out.Complete {
			t.Fatalf("%+v %v", out, err)
		}
		got := dirNames(t, season(e))
		for _, want := range []string{video + ".mkv", video + ".1.en.srt", video + ".2.en.srt", video + ".en.forced.srt", video + ".ja.ass"} {
			if !slices.Contains(got, want) {
				t.Errorf("missing %s in %v", want, got)
			}
		}
		if len(got) != 5 {
			t.Errorf("another episode's subtitle came along: %v", got)
		}
		if fs := e.files(e.series); len(fs) != 1 || fs[0].SubFilesJson == "" || fs[0].SubFilesJson == "[]" {
			t.Errorf("subtitle languages not recorded: %+v", fs)
		}
	})

	t.Run("the only video", func(t *testing.T) {
		e := newEnv(t)
		title := "[Group] The Show - 02 [1080p]"
		dl := e.grab("The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb", e.series, web, "1x2")
		dir := e.write(title, map[string]int{"The.Show.S01E02.1080p.WEB-DL.DDP5.1.H.264-NTb.mkv": 2000, "subs.eng.ass": 5})
		if out, err := e.im.Import(e.ctx, dl, dir); err != nil || !out.Complete {
			t.Fatalf("%+v %v", out, err)
		}
		if got := dirNames(t, season(e)); !slices.Contains(got, video+".en.ass") {
			t.Errorf("%v", got)
		}
	})
}
