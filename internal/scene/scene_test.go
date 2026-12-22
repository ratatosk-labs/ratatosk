package scene

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ratatosk-labs/yggdrasil/metadata"
)

// Ports of Sonarr SceneMappingServiceFixture.

func ip(n int) *int { return &n }

func scenes(ms ...*metadata.SceneMapping) *Scenes {
	for i, m := range ms {
		m.MappingID = fmt.Sprint("m", i)
		if m.SearchTerm == "" {
			m.SearchTerm = m.Title
		}
	}
	return New(ms)
}

func TestSceneSingleMatch(t *testing.T) {
	for _, tt := range []struct {
		parse  string
		season int
	}{{"Working!!", 1}, {"Working`!!", 2}, {"Working!!!", 3}, {"Working!!!!", 3}, {"Working !!", 1}} {
		s := scenes(&metadata.SceneMapping{Title: "Working!!", TvdbID: 100, SceneSeason: ip(1)},
			&metadata.SceneMapping{Title: "Working`!!", TvdbID: 100, SceneSeason: ip(2)},
			&metadata.SceneMapping{Title: "Working!!!", TvdbID: 100, SceneSeason: ip(3)})
		id, err := s.FindTvdbID(tt.parse, "", -1)
		season, _ := s.SceneSeasonNumber(tt.parse, "")
		if id != 100 || err != nil || season != tt.season {
			t.Errorf("%s: tvdb %d season %d %v", tt.parse, id, season, err)
		}
	}
}

func TestSceneFilters(t *testing.T) {
	s := scenes(&metadata.SceneMapping{Title: "Amareto", TvdbID: 100}, &metadata.SceneMapping{Title: "Amareto", TvdbID: 101, FilterRegex: "-Viva$"})
	if id, _ := s.FindTvdbID("Amareto", "Amareto.S01E01.720p.WEB-DL-Viva", -1); id != 101 {
		t.Errorf("regex match: %d", id)
	}
	if id, _ := s.FindTvdbID("Amareto", "Amareto.S01E01.720p.WEB-DL-DMO", -1); id != 100 {
		t.Errorf("regex miss: %d", id)
	}

	s = scenes(&metadata.SceneMapping{Title: "Amareto", TvdbID: 100}, &metadata.SceneMapping{Title: "Amareto", TvdbID: 101})
	if _, err := s.FindTvdbID("Amareto", "Amareto.S01E01.720p.WEB-DL-Viva", -1); !errors.Is(err, ErrAmbiguousMapping) {
		t.Errorf("multiple mappings: %v", err)
	}
	if got := s.FindSceneMappings("Amareto", "Amareto.S01-S02.720p.WEB-DL-Viva", 101, []int{1, 2}); len(got) != 2 || got[1].TvdbID != 101 {
		t.Errorf("shared title per season: %v", got)
	}
	s = scenes(&metadata.SceneMapping{Title: "Amareto", TvdbID: 100}, &metadata.SceneMapping{Title: "Amareto", TvdbID: 100})
	if id, err := s.FindTvdbID("Amareto", "Amareto.S01E01.720p.WEB-DL-Viva", -1); id != 100 || err != nil {
		t.Errorf("same tvdb: %d %v", id, err)
	}

	s = scenes(&metadata.SceneMapping{Title: "Amareto", SceneSeason: ip(2), Season: ip(3), TvdbID: 100},
		&metadata.SceneMapping{Title: "Amareto", SceneSeason: ip(3), Season: ip(3), TvdbID: 101})
	if id, _ := s.FindTvdbID("Amareto", "Amareto.S01E01.720p.WEB-DL-Viva", 4); id != 101 {
		t.Errorf("best season: %d", id)
	}

	s = scenes(&metadata.SceneMapping{Title: "Amareto", SceneSeason: ip(1), Season: ip(1), TvdbID: 100},
		&metadata.SceneMapping{Title: "Amareto", SceneSeason: ip(2), Season: ip(4), TvdbID: 100})
	got := s.FindSceneMappings("Amareto", "Amareto.S01-S03.720p.WEB-DL-Viva", 100, []int{1, 2, 3})
	if len(got) != 3 || *got[1].Season != 1 || *got[2].Season != 4 || *got[3].Season != 4 {
		t.Errorf("per season: %v", got)
	}
	s = scenes(&metadata.SceneMapping{Title: "Amareto", TvdbID: 100}, &metadata.SceneMapping{Title: "Amareto", SceneSeason: ip(3), Season: ip(1), TvdbID: 101})
	for _, m := range s.FindSceneMappings("Amareto", "Amareto.S01-S03.720p.WEB-DL-Viva", 100, []int{1, 2, 3}) {
		if m.TvdbID != 100 {
			t.Errorf("other series' mapping: %+v", m)
		}
	}
}
