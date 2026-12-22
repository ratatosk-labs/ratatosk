package importer

import (
	"fmt"
	"ratatosk/internal/scene"
	"testing"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/decide"
	"ratatosk/internal/parse"
)

// bleach is shaped as Bleach is in a real library: anime, XEM numbering with
// every scene name for the last season ("Sennen Kessen-hen" = 17).
func bleach() (*decide.Library, *decide.Series) {
	ptr := func(n int) *int { return &n }
	s := &decide.Series{ID: 12, TvdbID: 74796, Title: "Bleach", CleanTitle: parse.CleanTitle("Bleach"), Year: 2004,
		Type: "anime", OnTMDB: true, TvdbNumbering: true, SceneNumbering: true}
	add := func(id int64, season, number, abs, sceneSeason, sceneEp int) {
		s.Episodes = append(s.Episodes, &decide.Episode{ID: id, Season: season, Number: number, Absolute: abs,
			SceneSeason: ptr(sceneSeason), SceneEpisode: ptr(sceneEp), SceneAbsolute: ptr(abs)})
	}
	add(14, 1, 14, 14, 1, 14)
	for n := 1; n <= 17; n++ {
		add(int64(3904+n), 12, n, 212+n, 1, 212+n)
	}
	add(4072, 17, 14, 380, 17, 14)
	scenes := scene.New([]*metadata.SceneMapping{{MappingID: "x", Title: "Bleach Sennen Kessen-hen",
		SearchTerm: "Bleach Sennen Kessen-hen", TvdbID: 74796, SceneSeason: ptr(17), Type: "XemService"}})
	return &decide.Library{Series: []*decide.Series{s}, Scenes: scenes}, s
}

func eps(es []*decide.Episode) string {
	out := ""
	for _, e := range es {
		out += fmt.Sprintf("%dx%d ", e.Season, e.Number)
	}
	return out
}

func TestFileEpisodes(t *testing.T) {
	lib, s := bleach()
	im := &Importer{}
	season12 := []int64{}
	for n := 1; n <= 17; n++ {
		season12 = append(season12, int64(3904+n))
	}
	ente := "/dl/[ENTE] Bleach (2004) S12 [AV1] [OPUS] [BD Viz] [720p]/"
	for _, tt := range []struct {
		name, path string
		g          grab
		want       string
	}{
		// a lone file: the grabbed release's XEM name places absolute 14 in season 17 (Sonarr
		// GetBestEpisodeInfo); the file's own name, with the group in front, would say 1x14
		{"lone file, release title", "/dl/x/Almighty Bleach Sennen Kessen Hen 14 BD 1920x1080.mkv",
			grab{release: "[Almighty].Bleach.Sennen.Kessen.Hen-14.[BD.1920x1080.x264.10bit.FLAC]", episodes: []int64{4072}, lone: true}, "17x14 "},
		// ENTE's season packs name files by the absolute number alone
		{"bare absolute in a pack", ente + "E213.mkv",
			grab{release: "[ENTE] Bleach (2004) S12 [AV1] [OPUS] [BD Viz] [720p]", episodes: season12}, "12x1 "},
		{"bare season number in a pack", ente + "E05.mkv",
			grab{release: "[ENTE] Bleach (2004) S12 [AV1] [OPUS] [BD Viz] [720p]", episodes: season12}, "12x5 "},
		{"bare number without a grab, by the folder", ente + "E229.mkv", grab{}, "12x17 "},
		{"bare number outside the grab", ente + "E380.mkv",
			grab{release: "[ENTE] Bleach (2004) S12 [AV1] [OPUS] [BD Viz] [720p]", episodes: season12}, ""},
		// a name that only says the season is no single file's episodes
		{"whole season", ente + "Extras.mkv", grab{episodes: season12}, ""},
	} {
		got, err := im.fileEpisodes(lib, s, &candidate{path: tt.path}, tt.g)
		if eps(got) != tt.want {
			t.Errorf("%s: %q (%v), want %q", tt.name, eps(got), err, tt.want)
		}
	}

	// a name that parses but numbers an episode the series' order lacks says so
	// (TMDB numbers some anime on through the seasons: S12E243, not S12E01)
	_, err := im.fileEpisodes(lib, s, &candidate{path: "/dl/x/Bleach (2004) - S12E99 - Title [Bluray-1080p]-GRP.mkv"}, grab{})
	if err == nil || err.Error() != "the series has no episode S12E99 in the episode order it follows" {
		t.Errorf("missing episode: %v", err)
	}
}

func TestBareNumber(t *testing.T) {
	for in, want := range map[string]int{"E213.mkv": 213, "07.mkv": 7, "e05 - The Title.mkv": 5, "S01E02.mkv": -1, "E01-E02.mkv": -1, "Show.mkv": -1} {
		n, ok := parse.BareNumber(in)
		if !ok {
			n = -1
		}
		if n != want {
			t.Errorf("%s: %d, want %d", in, n, want)
		}
	}
}
