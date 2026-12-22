package api

import (
	"database/sql"
	"testing"

	"ratatosk/internal/store/db"
)

func TestUntaggedAudio(t *testing.T) {
	anime := db.Item{Kind: "series", SeriesType: sql.NullString{String: "anime", Valid: true}, MetadataJson: `{"originalLanguage":"Japanese"}`}
	if got := untaggedAudio(anime); got != "ja" {
		t.Errorf("anime: %q", got)
	}
	show := anime
	show.SeriesType.String = "standard"
	if got := untaggedAudio(show); got != "" {
		t.Errorf("a standard series assumes nothing: %q", got)
	}
}
