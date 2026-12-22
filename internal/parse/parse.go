// Package parse turns release titles and file paths into structured
// information, matching Sonarr (series) and Radarr (movies) behaviour.
package parse

// Result is everything parsed from one release title. Kind-specific fields
// stay zero for the other kind.
type Result struct {
	Title            string // series or primary movie title as written in the release
	TitleWithoutYear string
	Year             int

	// Series numbering.
	Seasons         []int
	Episodes        []int
	Absolute        []int
	SpecialAbsolute []float64
	AirDate         string // YYYY-MM-DD for daily episodes
	DailyPart       int
	FullSeason      bool
	MultiSeason     bool
	PartialSeason   bool
	SeasonPart      int
	SeasonExtra     bool
	Special         bool
	SplitEpisode    bool
	IsSeasonTitle   bool // from SeasonTitle: season named, not numbered

	// Titles are all names the release gives ("A AKA B"): Sonarr AllTitles
	// (nil unless there are several), Radarr MovieTitles (the full name first).
	Titles []string

	// Movie-only.
	Edition       string
	TmdbID        int
	ImdbID        string
	HardcodedSubs string

	// ReleaseTitle is what custom-format title conditions match: Sonarr's cleaned
	// release title, or Radarr's simplified title with the movie name replaced.
	ReleaseTitle string

	Quality   Quality
	Group     string
	Languages []string // upstream Language enum names, e.g. "English", "PortugueseBR"

	releaseTokens string // the title after the numbering; languages are read from it
	miniSeries    bool
}

// Quality is a quality name of the parsed kind plus its revision.
type Quality struct {
	Name       string
	Resolution int // the quality's, except Radarr TELESYNC which keeps the parsed one
	Version    int // 1, or 2+ for PROPER/REPACK/v2
	Real       int
	Repack     bool
}

// ReleaseType classifies a series release (Sonarr ParsedEpisodeInfo.ReleaseType).
type ReleaseType int

const (
	ReleaseUnknown ReleaseType = iota
	SingleEpisode
	MultiEpisode
	SeasonPack
	MultiSeasonPack
)

func (r *Result) ReleaseType() ReleaseType {
	switch {
	case len(r.Episodes) > 1 || len(r.Absolute) > 1:
		return MultiEpisode
	case len(r.Episodes) == 1 || len(r.Absolute) == 1:
		return SingleEpisode
	case r.FullSeason && r.MultiSeason:
		return MultiSeasonPack
	case r.FullSeason:
		return SeasonPack
	}
	return ReleaseUnknown
}
