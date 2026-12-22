package library

import (
	"context"

	"github.com/ratatosk-labs/yggdrasil/metadata"
	"ratatosk/internal/parse"
)

// The metadata package gives a title's original language as the provider's
// ISO 639 code; ratatosk works with parse's language names ("Japanese").
// These wrap the providers to name them.

// NamedTMDB wraps TMDB's series lookups.
func NamedTMDB(p metadata.TMDBSeries) metadata.TMDBSeries { return tmdbNamed{p} }

// NamedTVDB wraps TheTVDB's series lookups.
func NamedTVDB(p metadata.SeriesProvider) metadata.SeriesProvider { return tvdbNamed{p} }

// NamedMovies wraps the movie lookups.
func NamedMovies(p metadata.MovieProvider) metadata.MovieProvider { return moviesNamed{p} }

type tmdbNamed struct{ metadata.TMDBSeries }

func (t tmdbNamed) Series(ctx context.Context, id int, group string) (*metadata.Series, error) {
	return seriesNamed(t.TMDBSeries.Series(ctx, id, group))
}

func (t tmdbNamed) SearchSeries(ctx context.Context, term string) ([]metadata.Series, error) {
	return seriesListNamed(t.TMDBSeries.SearchSeries(ctx, term))
}

type tvdbNamed struct{ metadata.SeriesProvider }

func (t tvdbNamed) Series(ctx context.Context, id int) (*metadata.Series, error) {
	return seriesNamed(t.SeriesProvider.Series(ctx, id))
}

func (t tvdbNamed) SearchSeries(ctx context.Context, term string) ([]metadata.Series, error) {
	return seriesListNamed(t.SeriesProvider.SearchSeries(ctx, term))
}

type moviesNamed struct{ metadata.MovieProvider }

func (m moviesNamed) Movie(ctx context.Context, id int) (*metadata.Movie, error) {
	mv, err := m.MovieProvider.Movie(ctx, id)
	if mv != nil {
		mv.OriginalLanguage = languageName("movie", mv.OriginalLanguage)
	}
	return mv, err
}

func (m moviesNamed) SearchMovies(ctx context.Context, term string) ([]metadata.Movie, error) {
	ms, err := m.MovieProvider.SearchMovies(ctx, term)
	for i := range ms {
		ms[i].OriginalLanguage = languageName("movie", ms[i].OriginalLanguage)
	}
	return ms, err
}

func seriesNamed(s *metadata.Series, err error) (*metadata.Series, error) {
	if s != nil {
		s.OriginalLanguage = languageName("series", s.OriginalLanguage)
	}
	return s, err
}

func seriesListNamed(ss []metadata.Series, err error) ([]metadata.Series, error) {
	for i := range ss {
		ss[i].OriginalLanguage = languageName("series", ss[i].OriginalLanguage)
	}
	return ss, err
}

func languageName(kind, code string) string {
	if code == "" {
		return ""
	}
	return parse.LanguageFromISO(kind, code)
}
