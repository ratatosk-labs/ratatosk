package importer

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"ratatosk/internal/decide"
	"ratatosk/internal/parse"
)

// grab is what a download was grabbed as: it helps map its files.
type grab struct {
	itemID   int64
	release  string  // the grabbed release title
	episodes []int64 // the grabbed episodes (decide.Target)
	lone     bool    // the download has a single video file
}

// fileEpisodes maps a file to episodes of s (Sonarr AggregateEpisodes):
//   - the file's own name, helped by its folder (Sonarr ParsePath);
//   - for a lone file whose name is not a scene name, the grabbed release
//     title instead, unless that is a whole season or would trade the
//     file's season numbering for absolute numbering (GetBestEpisodeInfo);
//   - a name that only says a whole season maps no single file (Sonarr
//     rejects it as FullSeason). ratatosk goes one step further for files
//     named only by a number ("E213.mkv"): the number is looked up in the
//     folder's season, or as an absolute number for anime, among the
//     grabbed episodes (SPEC §8 import).
func (im *Importer) fileEpisodes(lib *decide.Library, s *decide.Series, c *candidate, g grab) ([]*decide.Episode, error) {
	info, _ := parse.Path("series", c.path)
	base := filepath.Base(c.path)
	if g.lone && g.release != "" && !parse.IsSceneTitle(strings.TrimSuffix(base, filepath.Ext(base))) {
		if rel, ok := parseCache.Series(g.release); ok && !rel.FullSeason && preferOther(info, rel) {
			info = rel
		}
	}
	if info != nil && !info.FullSeason {
		if eps, err := lib.MapEpisodes(info, s); err == nil && len(eps) > 0 {
			return eps, nil
		}
	}
	if e := bareNumber(lib, s, base, info, g); e != nil {
		return []*decide.Episode{e}, nil
	}
	if info != nil && info.FullSeason {
		return nil, errors.New("the file name only names a whole season")
	}
	if info != nil && len(info.Seasons) > 0 && len(info.Episodes) > 0 {
		return nil, fmt.Errorf("the series has no episode S%02dE%02d in the episode order it follows", info.Seasons[0], info.Episodes[0])
	}
	return nil, errors.New("unable to parse the file name")
}

// preferOther is Sonarr PreferOtherEpisodeInfo.
func preferOther(file, other *parse.Result) bool {
	return file == nil || len(file.Absolute) > 0 || len(other.Absolute) == 0
}

// bareNumber places a file named only by an episode number: in the season
// its folder (or the grab) names, or by absolute number for anime. Only the
// grabbed episodes count when the grab is known; nil unless exactly one fits.
func bareNumber(lib *decide.Library, s *decide.Series, base string, info *parse.Result, g grab) *decide.Episode {
	n, ok := parse.BareNumber(base)
	if !ok {
		return nil
	}
	season := -1
	if info != nil && info.FullSeason && len(info.Seasons) == 1 {
		season = info.Seasons[0]
	} else if rel, ok := parseCache.Series(g.release); ok && rel.FullSeason && len(rel.Seasons) == 1 {
		season = rel.Seasons[0]
	}
	var found *decide.Episode
	for _, e := range s.Episodes {
		if len(g.episodes) > 0 && !slices.Contains(g.episodes, e.ID) || len(g.episodes) == 0 && season < 0 {
			continue
		}
		if e.Season == season && e.Number == n || s.Type == "anime" && e.Season > 0 && e.Absolute == n {
			if found != nil && found != e {
				return nil
			}
			found = e
		}
	}
	return found
}
