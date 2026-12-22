package library

import (
	"context"
	"testing"

	"github.com/ratatosk-labs/yggdrasil/metadata"
)

type isoProvider struct{}

func (isoProvider) Series(context.Context, int, string) (*metadata.Series, error) {
	return &metadata.Series{OriginalLanguage: "ja"}, nil
}
func (isoProvider) SearchSeries(context.Context, string) ([]metadata.Series, error) {
	return []metadata.Series{{OriginalLanguage: "jpn"}, {}}, nil
}
func (isoProvider) EpisodeGroups(context.Context, int) ([]metadata.EpisodeGroup, error) {
	return nil, nil
}
func (isoProvider) FindByTvdb(context.Context, int) (int, error) { return 0, nil }
func (isoProvider) Movie(context.Context, int) (*metadata.Movie, error) {
	return &metadata.Movie{OriginalLanguage: "en"}, nil
}
func (isoProvider) SearchMovies(context.Context, string) ([]metadata.Movie, error) {
	return []metadata.Movie{{OriginalLanguage: "fr"}}, nil
}

// The wrappers name the ISO codes the metadata package gives; unknown stays "".
func TestNamedProviders(t *testing.T) {
	ctx := context.Background()
	s, _ := NamedTMDB(isoProvider{}).Series(ctx, 1, "")
	ss, _ := NamedTMDB(isoProvider{}).SearchSeries(ctx, "x")
	m, _ := NamedMovies(isoProvider{}).Movie(ctx, 1)
	ms, _ := NamedMovies(isoProvider{}).SearchMovies(ctx, "x")
	if s.OriginalLanguage != "Japanese" || ss[0].OriginalLanguage != "Japanese" || ss[1].OriginalLanguage != "" ||
		m.OriginalLanguage != "English" || ms[0].OriginalLanguage != "French" {
		t.Errorf("%q %q %q %q %q", s.OriginalLanguage, ss[0].OriginalLanguage, ss[1].OriginalLanguage, m.OriginalLanguage, ms[0].OriginalLanguage)
	}
}
