package importer

import (
	"strings"
	"testing"

	"ratatosk/internal/config"
	"ratatosk/internal/parse"
)

var testNaming = config.Naming{
	Season:      "Season {season:00}",
	Episode:     "{Series Title} - S{season:00}E{episode:00} - {Episode Title} [{Quality Full}]",
	Daily:       "{Series Title} - {Air-Date} - {Episode Title} [{Quality Full}]",
	Anime:       "{Series Title} - S{season:00}E{episode:00} - {absolute:000} - {Episode Title} [{Quality Full}]-{Release Group}",
	MovieFolder: "{Movie Title} ({Year}) [tmdbid-{TmdbId}]",
	Movie:       "{Movie Title} ({Year}) [{Quality Full}] {Release Group}",
}

func TestEpisodeName(t *testing.T) {
	web := parse.Quality{Name: "WEBDL-1080p", Version: 1}
	ep := func(s, e, abs int, title string) NameEpisode {
		return NameEpisode{Season: s, Number: e, Absolute: abs, Title: title, AirDate: "2026-12-01"}
	}
	cases := []struct {
		typ  string
		d    NameData
		want string
	}{
		{"standard", NameData{Title: "The Show", Episodes: []NameEpisode{ep(1, 2, 0, "Pilot")}, Quality: web},
			"Season 01/The Show - S01E02 - Pilot [WEBDL-1080p].mkv"},
		{"standard", NameData{Title: "Show: Origins", Episodes: []NameEpisode{ep(1, 1, 0, "Part 1: Who?")}, Quality: parse.Quality{Name: "WEBDL-1080p", Version: 2, Real: 1}},
			"Season 01/Show - Origins - S01E01 - Part 1 - Who [WEBDL-1080p Proper REAL].mkv"},
		{"standard", NameData{Title: "Show", Episodes: []NameEpisode{ep(2, 1, 0, "Gone (1)"), ep(2, 2, 0, "Gone (2)"), ep(2, 3, 0, "Gone (3)")}, Quality: parse.Quality{Name: "Bluray-1080p", Version: 2, Repack: true}},
			"Season 02/Show - S02E01-E03 - Gone [Bluray-1080p Repack].mkv"},
		{"standard", NameData{Title: "Show", Episodes: []NameEpisode{ep(2, 1, 0, "A"), ep(2, 2, 0, "B")}, Quality: web},
			"Season 02/Show - S02E01-E02 - A + B [WEBDL-1080p].mkv"},
		{"standard", NameData{Title: "Show", Episodes: []NameEpisode{ep(0, 4, 0, "Behind the Scenes")}, Quality: web},
			"Specials/Show - S00E04 - Behind the Scenes [WEBDL-1080p].mkv"},
		{"standard", NameData{Title: "Show", Episodes: []NameEpisode{ep(1, 1, 0, "")}, Quality: web},
			"Season 01/Show - S01E01 - [WEBDL-1080p].mkv"},
		{"daily", NameData{Title: "Late Show", Episodes: []NameEpisode{ep(2026, 120, 0, "Guest <Name>")}, Quality: web},
			"Season 2026/Late Show - 2026-12-01 - Guest Name [WEBDL-1080p].mkv"},
		{"anime", NameData{Title: "Anime", Episodes: []NameEpisode{ep(1, 1, 13, "Start")}, Quality: parse.Quality{Name: "WEBDL-1080p", Version: 2}, Group: "SubsPlease"},
			"Season 01/Anime - S01E01 - 013 - Start [WEBDL-1080p v2]-SubsPlease.mkv"},
		{"anime", NameData{Title: "Anime", Episodes: []NameEpisode{ep(1, 1, 13, "A"), ep(1, 2, 14, "B")}, Quality: web},
			"Season 01/Anime - S01E01-E02 - 013-014 - A + B [WEBDL-1080p].mkv"},
	}
	for _, c := range cases {
		if got := EpisodePath(testNaming, c.typ, c.d, ".mkv"); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.typ, got, c.want)
		}
	}
}

func TestEpisodeNameTruncatesTitle(t *testing.T) {
	long := strings.Repeat("Word ", 80)
	got := EpisodePath(testNaming, "standard", NameData{Title: "Show", Quality: parse.Quality{Name: "HDTV-720p"},
		Episodes: []NameEpisode{{Season: 1, Number: 1, Title: long}}}, ".mkv")
	name := got[strings.LastIndex(got, "/")+1:]
	if len(name) > 255 || !strings.Contains(name, "Word...") || !strings.HasSuffix(name, "[HDTV-720p].mkv") {
		t.Errorf("%d %s", len(name), name)
	}
}

func TestMovieName(t *testing.T) {
	got := MoviePath(testNaming, NameData{Title: "Mission: Impossible", Year: 1996, Quality: parse.Quality{Name: "Bluray-1080p", Version: 1}}, ".mkv")
	if got != "Mission - Impossible (1996) [Bluray-1080p].mkv" {
		t.Error(got)
	}
	got = MoviePath(testNaming, NameData{Title: "Film", Year: 2024, Quality: parse.Quality{Name: "WEBDL-2160p"}, Group: "FLUX"}, ".mkv")
	if got != "Film (2024) [WEBDL-2160p] FLUX.mkv" {
		t.Error(got)
	}
}
