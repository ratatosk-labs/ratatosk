package naming

import (
	"strings"
	"testing"

	"ratatosk/internal/parse"
	"ratatosk/internal/tracks"
)

// TRaSH formats (docs/json/sonarr/naming, radarr/naming; jellyfin variants).
const (
	trashSeries   = "{Series CleanTitleWithoutYear} {(Series Year)} [tvdbid-{TvdbId}]"
	trashSeason   = "Season {season:00}"
	trashStandard = "{Series CleanTitleWithoutYear} {(Series Year)} - S{season:00}E{episode:00} - {Episode CleanTitle:90} {[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{[MediaInfo VideoDynamicRangeType]}{[Mediainfo VideoCodec]}{-Release Group}"
	trashDaily    = "{Series CleanTitleWithoutYear} {(Series Year)} - {Air-Date} - {Episode CleanTitle:90} {[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{[MediaInfo VideoDynamicRangeType]}{[Mediainfo VideoCodec]}{-Release Group}"
	trashAnime    = "{Series CleanTitleWithoutYear} {(Series Year)} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle:90} {[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{MediaInfo AudioLanguages}{[MediaInfo VideoDynamicRangeType]}[{Mediainfo VideoCodec }{MediaInfo VideoBitDepth}bit]{-Release Group}"
	trashMovieDir = "{Movie CleanTitle} ({Release Year}) [tmdbid-{TmdbId}]"
	trashMovie    = "{Movie CleanTitle} {(Release Year)} [tmdbid-{TmdbId}] - {{Edition Tags}} {[MediaInfo 3D]}{[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{[MediaInfo VideoDynamicRangeType]}{[Mediainfo VideoCodec]}{-Release Group}"
)

func media(video string, depth int, hdr string, audio string, channels int, langs ...string) *tracks.Tracks {
	t := &tracks.Tracks{Video: &tracks.Video{Format: video, BitDepth: depth, HDR: hdr}}
	if len(langs) == 0 {
		langs = []string{"eng"}
	}
	for _, l := range langs {
		t.AudioStreams = append(t.AudioStreams, tracks.AudioStream{Format: audio, Channels: channels, Language: l})
	}
	return t
}

func ep(s, e, abs int, title string) Episode {
	return Episode{Season: s, Number: e, Absolute: abs, Title: title, AirDate: "2026-12-01"}
}

func TestTrashEpisodes(t *testing.T) {
	web := parse.Quality{Name: "WEBDL-1080p", Version: 1}
	cases := []struct {
		name, typ, format string
		d                 Data
		want              string
	}{
		{"standard", "standard", trashStandard, Data{Title: "Severance", Year: 2022, Episodes: []Episode{ep(1, 1, 0, "Good News About Hell")},
			Quality: web, Group: "NTb", Formats: []string{"ATVP"}, Media: media("h264", 8, "", "eac3", 6),
			ReleaseTitle: "Severance.S01E01.Good.News.About.Hell.1080p.ATVP.WEB-DL.DDP5.1.H.264-NTb"},
			"Season 01/Severance (2022) - S01E01 - Good News About Hell [ATVP][WEBDL-1080p][EAC3 5.1][h264]-NTb.mkv"},
		{"dv x265 from the release name", "standard", trashStandard, Data{Title: "The Last of Us", Year: 2023,
			Episodes: []Episode{ep(2, 2, 0, "Through the Valley")}, Quality: parse.Quality{Name: "WEBDL-2160p", Version: 1}, Group: "NAHOM",
			Media: media("hevc", 10, "DV HDR10", "eac3", 6), ReleaseTitle: "The.Last.of.Us.S02E02.2160p.MAX.WEB-DL.DDP5.1.DV.HDR.x265-NAHOM"},
			"Season 02/The Last of Us (2023) - S02E02 - Through the Valley [WEBDL-2160p][EAC3 5.1][DV HDR10][x265]-NAHOM.mkv"},
		{"anime", "anime", trashAnime, Data{Title: "Frieren: Beyond Journey's End", Year: 2023, Episodes: []Episode{ep(2, 7, 35, "The Divine Revolte")},
			Quality: web, Group: "Kitsune", Formats: []string{"CR"}, Media: media("h264", 8, "", "eac3", 2, "ja-JP", "en-US"),
			ReleaseTitle: "[Kitsune] Frieren - Beyond Journey's End - S02E07 (1080p CR WEB-DL x264 EAC3)"},
			"Season 02/Frieren Beyond Journeys End (2023) - S02E07 - 035 - The Divine Revolte [CR][WEBDL-1080p][EAC3 2.0][JA+EN][x264 8bit]-Kitsune.mkv"},
		{"anime v2, English only", "anime", trashAnime, Data{Title: "Kaiju No. 8", Year: 2024, Episodes: []Episode{ep(1, 1, 1, "The Man Who Became a Kaiju")},
			Quality: parse.Quality{Name: "WEBDL-1080p", Version: 2}, Group: "SubsPlease", Media: media("hevc", 10, "", "aac", 2)},
			"Season 01/Kaiju No. 8 (2024) - S01E01 - 001 - The Man Who Became a Kaiju [WEBDL-1080p v2][AAC 2.0][h265 10bit]-SubsPlease.mkv"},
		{"daily", "daily", trashDaily, Data{Title: "Late Show", Year: 2015, Episodes: []Episode{ep(2026, 120, 0, "Guest: Name")},
			Quality: web, Group: "GRP", Media: media("h264", 8, "", "aac", 2)},
			"Season 2026/Late Show (2015) - 2026-12-01 - Guest Name [WEBDL-1080p][AAC 2.0][h264]-GRP.mkv"},
		{"no media info, no group", "standard", trashStandard, Data{Title: "Show", Year: 2020, Episodes: []Episode{ep(1, 1, 0, "Pilot")}, Quality: web},
			"Season 01/Show (2020) - S01E01 - Pilot [WEBDL-1080p].mkv"},
		{"multi-episode", "standard", trashStandard, Data{Title: "Show", Year: 2020, Episodes: []Episode{ep(1, 1, 0, "Gone (1)"), ep(1, 2, 0, "Gone (2)")}, Quality: web},
			"Season 01/Show (2020) - S01E01-E02 - Gone [WEBDL-1080p].mkv"},
		{"two titles", "standard", trashStandard, Data{Title: "Show", Year: 2020, Episodes: []Episode{ep(1, 1, 0, "A & B"), ep(1, 2, 0, "C")}, Quality: web},
			"Season 01/Show (2020) - S01E01-E02 - A and B and C [WEBDL-1080p].mkv"},
		{"title cut to 90", "standard", trashStandard, Data{Title: "Show", Year: 2020, Episodes: []Episode{ep(1, 1, 0, strings.Repeat("Word ", 30))}, Quality: web},
			"Season 01/Show (2020) - S01E01 - " + strings.Repeat("Word ", 17) + "Wo... [WEBDL-1080p].mkv"},
		{"specials", "standard", trashStandard, Data{Title: "Show", Year: 2020, Episodes: []Episode{ep(0, 4, 0, "Extra")}, Quality: web},
			"Specials/Show (2020) - S00E04 - Extra [WEBDL-1080p].mkv"},
		{"p2p separators", "standard", "{Series.CleanTitleYear}.S{season:00}E{episode:00}{.Episode.CleanTitle}{.Quality.Full}{-Release Group}",
			Data{Title: "The Show", Year: 2020, Episodes: []Episode{ep(1, 1, 0, "Pilot Part")}, Quality: web, Group: "GRP"},
			"Season 01/The.Show.2020.S01E01.Pilot.Part.WEBDL-1080p-GRP.mkv"},
		{"upper case token", "standard", "{SERIES TITLE} - S{season:00}E{episode:00}", Data{Title: "Show", Episodes: []Episode{ep(1, 1, 0, "")}},
			"Season 01/SHOW - S01E01.mkv"},
	}
	for _, c := range cases {
		if got := EpisodeFile(trashSeason, c.format, c.typ, c.d, ".mkv"); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestTrashMovies(t *testing.T) {
	d := Data{Title: "1917", Year: 2019, TmdbID: 530915, Quality: parse.Quality{Name: "Remux-1080p", Version: 1}, Group: "FGT",
		Media: media("h264", 8, "", "truehd", 8), ReleaseTitle: "1917.2019.1080p.BluRay.REMUX.AVC.TrueHD.Atmos.7.1-FGT"}
	if got, want := MovieFile(trashMovie, d, ".mkv"), "1917 (2019) [tmdbid-530915] - [Remux-1080p][TrueHD Atmos 7.1][AVC]-FGT.mkv"; got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	d = Data{Title: "Blade Runner: The Final Cut", Year: 1982, TmdbID: 78, Quality: parse.Quality{Name: "Bluray-2160p", Version: 2},
		Group: "GRP", Edition: "director's cut imax", Formats: []string{"IMAX", "HYBRID"},
		Media: &tracks.Tracks{Video: &tracks.Video{Format: "hevc", BitDepth: 10, HDR: "HDR10", ThreeD: true},
			AudioStreams: []tracks.AudioStream{{Format: "dts", Channels: 8}}},
		ReleaseTitle: "Blade.Runner.1982.Directors.Cut.IMAX.2160p.UHD.BluRay.DTS-X.7.1.HDR10+.HEVC-GRP"}
	want := "Blade Runner The Final Cut (1982) [tmdbid-78] - {Director's Cut IMAX} [3D][IMAX HYBRID][Bluray-2160p Proper][DTS-X 7.1][HDR10Plus][HEVC]-GRP.mkv"
	if got := MovieFile(trashMovie, d, ".mkv"); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	if got := MovieFolder(trashMovieDir, Data{Title: "Amélie & Co: Part 2", Year: 2001, TmdbID: 194}); got != "Amelie and Co Part 2 (2001) [tmdbid-194]" {
		t.Error(got)
	}
	if got := SeriesFolder(trashSeries, Data{Title: "Doctor Who (2005)", Year: 2005, TvdbID: 78804}); got != "Doctor Who (2005) [tvdbid-78804]" {
		t.Error(got)
	}
}

func TestTokens(t *testing.T) {
	toks := Tokens("{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{{Edition Tags}}{Episode CleanTitle:90}{Air-Date}")
	got := []string{}
	for _, k := range toks {
		got = append(got, k.Prefix+"|"+k.Name+"|"+k.Format+"|"+k.Suffix+"|"+k.Separator)
	}
	want := []string{"[|Mediainfo AudioCodec||| ", " |Mediainfo AudioChannels||]| ", "{|Edition Tags||}| ", "|Episode CleanTitle|90|| ", "|Air-Date|||-"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %q", got)
	}
	if Key("MediaInfo AudioCodec") != Key("Mediainfo.Audio_Codec") {
		t.Error("keys")
	}
	if s := Strip("Season {season:00} [x{Bad"); s != "Season  [x{Bad" {
		t.Errorf("strip %q", s)
	}
}
