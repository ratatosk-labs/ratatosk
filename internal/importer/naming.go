package importer

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"ratatosk/internal/cf"
	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/naming"
	"ratatosk/internal/parse"
	"ratatosk/internal/tracks"
)

// NameData is what a file name is built from.
type NameData = naming.Data

type NameEpisode = naming.Episode

// EpisodePath is "<season folder>/<file name><ext>" relative to the series
// folder. Anime uses the anime format when every episode has an absolute
// number.
func EpisodePath(n config.Naming, seriesType string, d NameData, ext string) string {
	format := n.Episode
	switch seriesType {
	case "daily":
		if d.Episodes[0].Season > 0 {
			format = n.Daily
		}
	case "anime":
		if !slices.ContainsFunc(d.Episodes, func(e NameEpisode) bool { return e.Absolute == 0 }) {
			format = n.Anime
		}
	}
	return naming.EpisodeFile(n.Season, format, seriesType, d, ext)
}

// MoviePath is the movie's file name.
func MoviePath(n config.Naming, d NameData, ext string) string {
	return naming.MovieFile(n.Movie, d, ext)
}

// SeriesFolder is a new series' folder name (naming.series).
func SeriesFolder(n config.Naming, d NameData) string { return naming.SeriesFolder(n.Series, d) }

// MovieFolder is a new movie's folder name (naming.movieFolder).
func MovieFolder(n config.Naming, d NameData) string { return naming.MovieFolder(n.MovieFolder, d) }

// withFile fills what a name takes from the file: quality, group, release
// title (or file name), edition, media info and the custom formats named
// in it (from the item's profile, as Sonarr computes them on rename).
func withFile(d NameData, p *cf.Profile, kind, original string, f *decide.File, media *tracks.Tracks) NameData {
	d.Quality, d.Group, d.ReleaseTitle, d.Media = f.Quality, f.Group, f.ReleaseTitle, media
	base := path.Base(f.RelPath)
	d.FileName = strings.TrimSuffix(base, path.Ext(base))
	d.Edition = f.Edition
	if d.Edition == "" && kind == "movie" {
		if r, ok := parse.Movie(cmp.Or(f.ReleaseTitle, base)); ok {
			d.Edition = r.Edition
		}
	}
	if p != nil {
		d.Formats = decide.RenameFormats(p, kind, f, original)
	}
	return d
}

// probe reads a file's media info for its name; nil when it cannot be read.
func probe(p string) *tracks.Tracks {
	t, err := tracks.Probe(p)
	if err != nil {
		return nil
	}
	return &t
}
