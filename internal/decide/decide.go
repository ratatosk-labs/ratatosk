// Package decide decides which releases to grab: it maps a release to library
// items (ports of Sonarr/Radarr ParsingService), evaluates the upstream
// decision specifications and ranks accepted releases
// (DownloadDecisionComparer).
package decide

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"ratatosk/internal/cf"
	"ratatosk/internal/indexer"
	"ratatosk/internal/parse"
	"ratatosk/internal/quality"
)

// parseCache keeps parse results across RSS syncs.
var parseCache = parse.NewCache(20000)

// Engine evaluates releases against a library snapshot.
type Engine struct {
	Lib      *Library
	Profiles map[string]*cf.Profile
	Sizes    map[string]map[string]cf.Size // "series", "anime", "movie" -> quality -> limits
	Now      func() time.Time
}

func (e *Engine) now() time.Time {
	if e.Now == nil {
		return time.Now().UTC()
	}
	return e.Now().UTC()
}

// Rejection is one reason a release is not grabbed.
type Rejection struct {
	Reason    string `json:"reason"` // upstream DownloadRejectionReason name
	Message   string `json:"message"`
	Temporary bool   `json:"temporary,omitempty"`
}

// Decision is the outcome for one release.
type Decision struct {
	Release      indexer.Release `json:"release"`
	Kind         string          `json:"kind"`
	Parsed       *parse.Result   `json:"parsed,omitempty"`
	Series       *Series         `json:"-"`
	Episodes     []*Episode      `json:"-"`
	Movie        *Movie          `json:"-"`
	Languages    []string        `json:"languages,omitempty"`
	Formats      []string        `json:"formats,omitempty"`
	FormatScores []int           `json:"formatScores,omitempty"` // per entry of Formats
	Score        int             `json:"score"`
	Rejections   []Rejection     `json:"rejections,omitempty"`

	profile  *cf.Profile
	criteria *Criteria
}

func (d *Decision) Accepted() bool { return len(d.Rejections) == 0 }

// Redecide decides a search decision's release again, against the engine's
// library as it is now.
func (e *Engine) Redecide(d *Decision) *Decision {
	if d.criteria == nil {
		return e.Decide(d.Release, d.Kind)
	}
	return e.DecideSearch(d.Release, d.criteria)
}

// ItemID is the matched series or movie, 0 when none.
func (d *Decision) ItemID() int64 {
	switch {
	case d.Series != nil:
		return d.Series.ID
	case d.Movie != nil:
		return d.Movie.ID
	}
	return 0
}

// Library of the matched item: movie, anime or series ("" for none).
func (d *Decision) Library() string {
	switch {
	case d.Movie != nil:
		return "movie"
	case d.Series != nil && d.Series.Type == "anime":
		return "anime"
	case d.Series != nil:
		return "series"
	}
	return ""
}

// EpisodeIDs of the matched episodes.
func (d *Decision) EpisodeIDs() []int64 {
	var out []int64
	for _, e := range d.Episodes {
		out = append(out, e.ID)
	}
	return out
}

func (d *Decision) reject(reason, format string, args ...any) {
	d.Rejections = append(d.Rejections, Rejection{Reason: reason, Message: fmt.Sprintf(format, args...)})
}

// Decide evaluates one release of kind ("series" or "movie") from RSS.
func (e *Engine) Decide(rel indexer.Release, kind string) *Decision {
	if kind == "movie" {
		return e.decideMovie(rel, nil)
	}
	return e.decideSeries(rel, nil)
}

func (e *Engine) decideSeries(rel indexer.Release, c *Criteria) *Decision {
	d := &Decision{Release: rel, Kind: "series", criteria: c}
	r, ok := parseCache.Series(rel.Title)
	if !ok || IsPossibleSpecialEpisode(r) {
		sp := (*parse.Result)(nil)
		if c != nil && rel.TvdbID > 0 && rel.TvdbID == c.Series.TvdbID {
			sp = e.Lib.specialEpisodeTitle(r, rel.Title, c.Series)
		} else {
			sp = e.Lib.SpecialEpisode(r, &rel)
		}
		if sp != nil {
			r, ok = sp, true
		}
	}
	if !ok {
		r, ok = parse.SeasonTitle(rel.Title)
	}
	if !ok || strings.TrimSpace(r.Title) == "" {
		d.reject("UnableToParse", "Unable to parse release")
		return d
	}
	d.Parsed = r
	m, err := e.Lib.mapSeries(r, &rel, e.Lib.searchSeries(r, &rel, c))
	if err != nil {
		d.reject("Error", "Unexpected error processing release: %v", err)
		return d
	}
	d.Series, d.Episodes = m.Series, m.Episodes
	switch {
	case m.Series == nil && len(m.Ambiguous) > 1:
		var names []string
		for _, s := range m.Ambiguous {
			names = append(names, s.Title)
		}
		d.reject("MultipleSeries", "Release matches multiple series: %s", strings.Join(names, ", "))
		return d
	case m.Series == nil:
		if tvdb, _ := e.Lib.Scenes.FindTvdbID(r.Title, r.ReleaseTitle, firstSeason(r)); tvdb != 0 {
			d.reject("MatchesAnotherSeries", "%s matches an alias for series with TVDB ID: %d", r.Title, tvdb)
		} else {
			d.reject("UnknownSeries", "Unknown Series")
		}
		return d
	case len(m.Episodes) == 0:
		d.reject("UnknownEpisode", "Unable to identify correct episode(s) using release name and scene mappings")
		return d
	}
	d.profile = e.Profiles[m.Series.Profile]
	if d.profile == nil {
		d.reject("Error", "Series profile %q is not configured", m.Series.Profile)
		return d
	}
	d.Languages = e.seriesLanguages(d, r)
	d.score(r, d.Series.OriginalLanguage)
	if c != nil {
		d.seriesSearchSpecs(c)
	}
	e.seriesSpecs(d, m)
	return d
}

func (e *Engine) decideMovie(rel indexer.Release, c *Criteria) *Decision {
	d := &Decision{Release: rel, Kind: "movie", criteria: c}
	r, ok := parseCache.Movie(rel.Title)
	if !ok {
		d.reject("UnableToParse", "Unable to parse release")
		return d
	}
	d.Parsed = r
	m, err := e.Lib.MapMovie(r, &rel)
	if c != nil && ((rel.TmdbID > 0 && rel.TmdbID == c.Movie.TmdbID) || (rel.ImdbID != "" && rel.ImdbID == c.Movie.ImdbID)) {
		m, err = c.Movie, nil
	}
	if err != nil {
		d.reject("Error", "Unexpected error processing release: %v", err)
		return d
	}
	if m == nil {
		d.reject("UnknownMovie", "Unknown Movie")
		return d
	}
	d.Movie = m
	d.profile = e.Profiles[m.Profile]
	if d.profile == nil {
		d.reject("Error", "Movie profile %q is not configured", m.Profile)
		return d
	}
	d.Languages = movieLanguages(r, rel, m)
	d.score(r, m.OriginalLanguage)
	if c != nil && m.ID != c.Movie.ID {
		d.reject("WrongMovie", "Wrong movie")
	}
	e.movieSpecs(d)
	return d
}

func (d *Decision) score(r *parse.Result, original string) {
	matched := cf.Match(d.profile.Formats, cf.Input{Release: r, Languages: d.Languages, OriginalLanguage: original,
		Size: d.Release.Size, IndexerFlags: d.Release.IndexerFlags})
	for _, c := range matched {
		d.Formats = append(d.Formats, c.Name)
		d.FormatScores = append(d.FormatScores, d.profile.Scores[c.ID])
	}
	d.Score = d.profile.Score(matched)
}

// FileScore is the profile score of an existing file.
func FileScore(p *cf.Profile, kind string, f *File, original string) int {
	return fileScore(p, kind, f, original)
}

// fileScore is the profile score of an existing file.
func fileScore(p *cf.Profile, kind string, f *File, original string) int {
	return p.Score(fileFormats(p, kind, f, original))
}

// RenameFormats names the custom formats of a file that go in its name
// ({Custom Formats}: those included when renaming).
func RenameFormats(p *cf.Profile, kind string, f *File, original string) []string {
	var names []string
	for _, c := range fileFormats(p, kind, f, original) {
		if c.Rename {
			names = append(names, c.Name)
		}
	}
	return names
}

// fileFormats are the custom formats of an existing file
// (CustomFormatCalculationService.ParseCustomFormat(EpisodeFile)).
func fileFormats(p *cf.Profile, kind string, f *File, original string) []*cf.CF {
	title := f.ReleaseTitle
	if strings.TrimSpace(title) == "" {
		title = path.Base(f.RelPath)
	}
	var r *parse.Result
	if kind == "movie" {
		r, _ = parse.Movie(title)
	} else {
		r, _ = parse.Series(title)
	}
	if r == nil {
		r = &parse.Result{ReleaseTitle: title}
	} else if kind == "series" {
		r.ReleaseTitle = title
	}
	q := f.Quality
	def, _ := quality.Find(kind, q.Name)
	q.Resolution = def.Resolution
	r.Quality, r.Group, r.Languages = q, f.Group, f.Languages
	if f.Edition != "" {
		r.Edition = f.Edition
	}
	return cf.Match(p.Formats, cf.Input{Release: r, Languages: f.Languages, OriginalLanguage: original,
		Size: f.Size, Filename: path.Base(f.RelPath)})
}

// grabScore is the profile score of a grabbed release (ParseCustomFormat(EpisodeHistory)).
func grabScore(p *cf.Profile, kind string, g Grab, original string) int {
	var r *parse.Result
	if kind == "movie" {
		r, _ = parse.Movie(g.Title)
	} else {
		r, _ = parse.Series(g.Title)
	}
	if r == nil {
		r = &parse.Result{ReleaseTitle: g.Title}
	}
	r.Quality, r.Languages = g.Quality, g.Languages
	return p.Score(cf.Match(p.Formats, cf.Input{Release: r, Languages: g.Languages, OriginalLanguage: original, Size: g.Size}))
}

// seriesLanguages is AggregateLanguages (no indexer multi-language settings:
// Prowlarr does not sync them).
func (e *Engine) seriesLanguages(d *Decision, r *parse.Result) []string {
	langs := slices.Clone(r.Languages)
	if len(d.Release.Languages) > 0 {
		langs = nil
		for _, l := range d.Release.Languages {
			if n := languageByName(d.Kind, l); n != "" {
				langs = append(langs, n)
			}
		}
	} else {
		tokens := r.ReleaseTitle
		norm := parse.NormalizeEpisodeTitle(tokens)
		var remove []string
		for _, ep := range d.Episodes {
			epLangs := parse.ParseLanguages("series", ep.Title)
			if slices.Contains(epLangs, "Unknown") {
				continue
			}
			normEp := parse.NormalizeEpisodeTitle(ep.Title)
			if i := strings.Index(strings.ToLower(norm), strings.ToLower(normEp)); i >= 0 && normEp != "" {
				rs := []rune(tokens)
				start := len([]rune(strings.ToLower(norm)[:i]))
				if end := start + len([]rune(normEp)); end <= len(rs) {
					tokens = string(rs[:start]) + string(rs[end:])
				}
				remove = append(remove, epLangs...)
			}
		}
		still := parse.ParseLanguages("series", tokens)
		remove = slices.DeleteFunc(remove, func(l string) bool { return slices.Contains(still, l) })
		langs = slices.DeleteFunc(langs, func(l string) bool { return slices.Contains(remove, l) })
	}
	orig := d.Series.OriginalLanguage
	if orig == "" {
		orig = "Unknown"
	}
	if len(langs) == 0 || (len(langs) == 1 && langs[0] == "Unknown") {
		langs = []string{orig}
	}
	if i := slices.Index(langs, "Original"); i >= 0 {
		langs = slices.Delete(langs, i, i+1)
		if !slices.Contains(langs, orig) {
			langs = append(langs, orig)
		} else {
			langs = append(langs, "Unknown")
		}
	}
	return langs
}

// movieLanguages is Radarr's AggregateLanguages.
func movieLanguages(r *parse.Result, rel indexer.Release, m *Movie) []string {
	langs := slices.Clone(r.Languages)
	if len(rel.Languages) > 0 {
		langs = nil
		for _, l := range rel.Languages {
			if n := languageByName("movie", l); n != "" {
				langs = append(langs, n)
			}
		}
	}
	orig := m.OriginalLanguage
	if orig == "" {
		orig = "Unknown"
	}
	if len(langs) == 0 || (len(langs) == 1 && langs[0] == "Unknown") {
		langs = []string{orig}
	}
	if i := slices.Index(langs, "Original"); i >= 0 {
		langs = slices.Delete(langs, i, i+1)
		if !slices.Contains(langs, orig) {
			langs = append(langs, orig)
		} else {
			langs = append(langs, "Unknown")
		}
	}
	return langs
}

func languageByName(kind, name string) string {
	n, _ := parse.LanguageByName(kind, name)
	return n
}
