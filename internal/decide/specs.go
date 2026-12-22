package decide

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/dlclark/regexp2/v2"

	"ratatosk/internal/cf"
	"ratatosk/internal/parse"
)

// Ports of Sonarr/Radarr DecisionEngine/Specifications with upstream default
// settings (SPEC §8): propers "prefer and upgrade", season pack upgrade
// "all", completed download handling on, no retention/age/size limits, no
// delay or release profiles, usenet only.

const mb = 1 << 20

// revisionCompare is Revision.CompareTo.
func revisionCompare(a, b parse.Quality) int {
	switch {
	case a.Real != b.Real:
		return a.Real - b.Real
	case a.Version != b.Version:
		return a.Version - b.Version
	}
	return 0
}

func qualityCompare(p *cf.Profile, a, b string) int { return p.Rank(a) - p.Rank(b) }

func isRevisionUpgrade(cur, next parse.Quality) bool {
	return cur.Name == next.Name && revisionCompare(next, cur) > 0
}

// cutoffIndex is the cutoff tier, or the first allowed tier when upgrades are off.
func cutoffIndex(p *cf.Profile) int {
	if p.UpgradeAllowed {
		return p.Cutoff
	}
	for i, t := range p.Tiers {
		if t.Allowed {
			return i
		}
	}
	return 0
}

func qualityCutoffNotMet(p *cf.Profile, cur parse.Quality, next *parse.Quality) bool {
	if p.Rank(cur.Name) < cutoffIndex(p) {
		return true
	}
	return next != nil && isRevisionUpgrade(cur, *next)
}

func cutoffNotMet(p *cf.Profile, cur parse.Quality, curScore int, next *parse.Quality) bool {
	if qualityCutoffNotMet(p, cur, next) {
		return true
	}
	cutoff := p.CutoffScore
	if !p.UpgradeAllowed {
		cutoff = p.MinScore
	}
	return curScore < cutoff
}

type upgradeReject int

const (
	upgradeOK upgradeReject = iota
	betterQuality
	betterRevision
	qualityCutoff
	cfCutoff
	cfScore
	minCFScore
	upgradesNotAllowed
)

// isUpgradable is UpgradableSpecification.IsUpgradable (propers preferred).
func isUpgradable(p *cf.Profile, cur parse.Quality, curScore int, next parse.Quality, nextScore int) upgradeReject {
	qc := qualityCompare(p, next.Name, cur.Name)
	if qc > 0 && qualityCutoffNotMet(p, cur, &next) {
		return upgradeOK
	}
	if qc < 0 {
		return betterQuality
	}
	rc := revisionCompare(next, cur)
	if rc > 0 {
		return upgradeOK
	}
	if !p.UpgradeAllowed {
		return upgradesNotAllowed
	}
	if rc < 0 {
		return betterRevision
	}
	if qc > 0 {
		return qualityCutoff
	}
	if nextScore <= curScore {
		return cfScore
	}
	if curScore >= p.CutoffScore {
		return cfCutoff
	}
	if nextScore < curScore+p.MinUpgradeScore {
		return minCFScore
	}
	return upgradeOK
}

func isUpgradeAllowed(p *cf.Profile, cur parse.Quality, curScore int, next parse.Quality, nextScore int) bool {
	qc := qualityCompare(p, next.Name, cur.Name)
	if qc == 0 {
		qc = revisionCompare(next, cur)
	}
	if isRevisionUpgrade(cur, next) {
		return true
	}
	if qc > 0 || nextScore > curScore {
		return p.UpgradeAllowed
	}
	return true
}

func tierName(p *cf.Profile, i int) string {
	if i >= 0 && i < len(p.Tiers) {
		return p.Tiers[i].Name
	}
	return "?"
}

// upgradeRejection words an upgrade rejection against what (disk, queue, history).
func (d *Decision) upgradeRejection(what string, r upgradeReject, cur parse.Quality, curScore int) {
	p := d.profile
	switch r {
	case betterQuality:
		d.reject(what+"HigherPreference", "%s is of equal or higher preference: %s", what, cur.Name)
	case betterRevision:
		d.reject(what+"HigherRevision", "%s is of equal or higher revision: %d", what, cur.Version)
	case qualityCutoff:
		d.reject(what+"CutoffMet", "%s meets quality cutoff: %s", what, tierName(p, p.Cutoff))
	case cfCutoff:
		d.reject(what+"CustomFormatCutoffMet", "%s meets Custom Format cutoff: %d", what, p.CutoffScore)
	case cfScore:
		d.reject(what+"CustomFormatScore", "%s has an equal or higher Custom Format score: %d", what, curScore)
	case minCFScore:
		d.reject(what+"CustomFormatScoreIncrement", "%s has Custom Format score within Custom Format score increment: %d", what, p.MinUpgradeScore)
	case upgradesNotAllowed:
		d.reject(what+"UpgradesNotAllowed", "%s and Quality Profile '%s' does not allow upgrades", what, p.Name)
	}
}

var discRegex = []*regexp2.Regexp{
	regexp2.MustCompile(`(?:dis[ck])(?:[-_. ]\d+[-_. ])(?:(?:(?:480|720|1080|2160)[ip]|)[-_. ])?(?:Blu\-?ray)`, regexp2.IgnoreCase),
	regexp2.MustCompile(`(?:(?:480|720|1080|2160)[ip]|)[-_. ](?:full)[-_. ](?:Blu\-?ray)`, regexp2.IgnoreCase),
	regexp2.MustCompile(`(?:\d?x?M?DVD-?[R59])(?:[ ._]|$)`, regexp2.IgnoreCase),
}

func (d *Decision) commonSpecs(e *Engine, files []*File, original string, itemID int64) {
	r, p := d.Parsed, d.profile
	// QualityAllowedByProfileSpecification
	if !p.Allowed(r.Quality.Name) {
		d.reject("QualityNotWanted", "%s is not wanted in profile", r.Quality.Name)
	}
	// CustomFormatAllowedByProfileSpecification
	if d.Score < p.MinScore {
		d.reject("CustomFormatMinimumScore", "Custom Formats %s have score %d below profile minimum %d", strings.Join(d.Formats, ", "), d.Score, p.MinScore)
	}
	// NotSampleSpecification
	if strings.Contains(strings.ToLower(d.Release.Title), "sample") && d.Release.Size < 70*mb {
		d.reject("Sample", "Sample")
	}
	// RawDiskSpecification
	for _, re := range discRegex {
		if ok, _ := re.MatchString(d.Release.Title); ok {
			d.reject("Raw", "Raw Bluray/DVD release")
			break
		}
	}
	// BlocklistSpecification
	for _, b := range e.Lib.Blocks {
		if b.ItemID == itemID && strings.EqualFold(b.Title, d.Release.Title) && (b.Indexer == "" || b.Indexer == d.Release.Indexer) {
			d.reject("Blocklisted", "Release is blocklisted")
			break
		}
	}
	// UpgradeAllowedSpecification, RepackSpecification, ProperSpecification (RSS)
	for _, f := range files {
		fs := fileScore(p, d.Kind, f, original)
		if !isUpgradeAllowed(p, f.Quality, fs, r.Quality, d.Score) {
			d.reject("QualityUpgradesDisabled", "Existing file and the Quality profile does not allow upgrades")
			break
		}
	}
	if r.Quality.Repack {
		for _, f := range files {
			if !isRevisionUpgrade(f.Quality, r.Quality) {
				continue
			}
			switch {
			case strings.TrimSpace(f.Group) == "":
				d.reject("RepackUnknownReleaseGroup", "Unable to determine release group for the existing file")
			case strings.TrimSpace(r.Group) == "":
				d.reject("RepackUnknownReleaseGroup", "Unable to determine release group for this release")
			case !strings.EqualFold(f.Group, r.Group):
				d.reject("RepackReleaseGroupDoesNotMatch", "Release is a repack for a different release group. Release Group: %s. File release group: %s", r.Group, f.Group)
			default:
				continue
			}
			break
		}
	}
	today := time.Date(e.now().Year(), e.now().Month(), e.now().Day(), 0, 0, 0, 0, time.UTC)
	for _, f := range files {
		if d.criteria == nil && isRevisionUpgrade(f.Quality, r.Quality) && f.Imported.Before(today.AddDate(0, 0, -7)) {
			d.reject("ProperForOldFile", "Proper for old file")
			break
		}
	}
	e.queueAndHistory(d, original, itemID)
}

// queueAndHistory are QueueSpecification and HistorySpecification (RSS) over
// recorded grabs: active downloads form the queue; grabs of the last 12h
// that no file import has superseded form the history.
func (e *Engine) queueAndHistory(d *Decision, original string, itemID int64) {
	p, r := d.profile, d.Parsed
	ids := map[int64]bool{}
	for _, ep := range d.Episodes {
		ids[ep.ID] = true
	}
	overlaps := func(g Grab) bool {
		if g.ItemID != itemID {
			return false
		}
		if d.Kind == "movie" {
			return true
		}
		for _, id := range g.EpisodeIDs {
			if ids[id] {
				return true
			}
		}
		return false
	}
	now := e.now()
	for _, g := range e.Lib.Grabs {
		if !overlaps(g) {
			continue
		}
		active := g.State == "queued" || g.State == "downloading" || g.State == "completed" || g.State == "importing"
		gs := grabScore(p, d.Kind, g, original)
		if active {
			if !cutoffNotMet(p, g.Quality, gs, &r.Quality) {
				d.reject("QueueCutoffMet", "Release in queue already meets cutoff: %s", g.Quality.Name)
				return
			}
			if u := isUpgradable(p, g.Quality, gs, r.Quality, d.Score); u != upgradeOK {
				d.upgradeRejection("Queue", u, g.Quality, gs)
				return
			}
		}
	}
	if d.criteria != nil {
		return // skipped during searches
	}
	// HistorySpecification: per episode, the most recent event must be a grab
	// within 12h (completed download handling is on).
	check := func(g Grab) bool {
		if now.Sub(g.At) > 12*time.Hour {
			return true
		}
		gs := grabScore(p, d.Kind, g, original)
		if !cutoffNotMet(p, g.Quality, gs, &r.Quality) {
			d.reject("HistoryRecentCutoffMet", "Recent grab event in history already meets cutoff: %s", g.Quality.Name)
			return false
		}
		if u := isUpgradable(p, g.Quality, gs, r.Quality, d.Score); u != upgradeOK {
			d.upgradeRejection("History", u, g.Quality, gs)
			return false
		}
		return true
	}
	if d.Kind == "movie" {
		if g, ok := e.lastGrab(itemID, 0, d.Movie.File); ok && !check(g) {
			return
		}
		return
	}
	for _, ep := range d.Episodes {
		if g, ok := e.lastGrab(itemID, ep.ID, ep.File); ok && !check(g) {
			return
		}
	}
}

// lastGrab returns the newest grab for an episode (or movie) when no file
// was imported after it.
func (e *Engine) lastGrab(itemID, episodeID int64, f *File) (Grab, bool) {
	for i := len(e.Lib.Grabs) - 1; i >= 0; i-- {
		g := e.Lib.Grabs[i]
		if g.ItemID != itemID || (episodeID != 0 && !containsID(g.EpisodeIDs, episodeID)) {
			continue
		}
		if f != nil && !f.Imported.Before(g.At) {
			return Grab{}, false
		}
		return g, true
	}
	return Grab{}, false
}

func containsID(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func (e *Engine) sizeLimits(kind, quality string) (cf.Size, bool) {
	s, ok := e.Sizes[kind][quality]
	return s, ok
}

func (e *Engine) seriesSpecs(d *Decision, m *SeriesMatch) {
	r, s, p := d.Parsed, d.Series, d.profile
	var files []*File
	seen := map[int64]bool{}
	for _, ep := range d.Episodes {
		if ep.File != nil && !seen[ep.File.ID] {
			seen[ep.File.ID] = true
			files = append(files, ep.File)
		}
	}

	// MonitoredEpisodeSpecification (RSS)
	monitored := 0
	for _, ep := range d.Episodes {
		if ep.Monitored {
			monitored++
		}
	}
	switch {
	case d.criteria != nil && !d.criteria.MonitoredOnly:
	case !s.Monitored:
		d.reject("SeriesNotMonitored", "Series is not monitored")
	case monitored == len(d.Episodes):
	case len(d.Episodes) == 1:
		d.reject("EpisodeNotMonitored", "Episode is not monitored")
	default:
		d.reject("EpisodeNotMonitored", "One or more episodes is not monitored")
	}
	// AcceptableSizeSpecification
	e.seriesSize(d)
	// FullSeasonSpecification
	if r.FullSeason {
		for _, ep := range d.Episodes {
			if ep.AirDateUTC.IsZero() || ep.AirDateUTC.After(e.now().Add(24*time.Hour)) {
				d.reject("FullSeasonNotAired", "Full season release rejected. All episodes haven't aired yet.")
				break
			}
		}
	}
	// MultiSeasonSpecification, SplitEpisodeSpecification
	if r.MultiSeason {
		d.reject("MultiSeason", "Multi-season release, not grabbed automatically. Grab it from interactive search to import all seasons")
	}
	if r.SplitEpisode {
		d.reject("SplitEpisode", "Split episode releases are not supported")
	}
	// SceneMappingSpecification
	if sm := m.SceneMapping; sm != nil && sm.SceneOrigin != "" && strings.Split(sm.SceneOrigin, ":")[0] == "mixed" {
		if sm.Comment != "" {
			d.reject("AmbiguousNumbering", "%s has ambiguous numbering", sm.Comment)
		} else {
			d.reject("AmbiguousNumbering", "Ambiguous numbering")
		}
	}
	// SameEpisodesGrabSpecification
	ids := map[int64]bool{}
	for _, ep := range d.Episodes {
		ids[ep.ID] = true
	}
	for _, f := range files {
		for _, id := range f.Episodes {
			if !ids[id] {
				d.reject("ExistingFileHasMoreEpisodes", "Episode file on disk contains more episodes than this release contains")
				goto sameDone
			}
		}
	}
sameDone:
	// AnimeVersionUpgradeSpecification
	if s.Type == "anime" {
		for _, f := range files {
			if !isRevisionUpgrade(f.Quality, r.Quality) {
				continue
			}
			switch {
			case strings.TrimSpace(f.Group) == "":
				d.reject("UnknownReleaseGroup", "Existing release group is unknown")
			case strings.TrimSpace(r.Group) == "":
				d.reject("UnknownReleaseGroup", "Release group is unknown")
			case f.Group != r.Group:
				d.reject("ReleaseGroupDoesNotMatch", "%s does not match existing release group %s", r.Group, f.Group)
			default:
				continue
			}
			break
		}
	}
	// UpgradeDiskSpecification
	if r.FullSeason {
		upgraded := 0
		for _, ep := range d.Episodes {
			if ep.File == nil {
				upgraded++
			}
		}
		if len(files) > 0 {
			for _, f := range files {
				fs := fileScore(p, "series", f, s.OriginalLanguage)
				if cutoffNotMet(p, f.Quality, fs, &r.Quality) && isUpgradable(p, f.Quality, fs, r.Quality, d.Score) == upgradeOK {
					upgraded++
				}
			}
			if pct := float64(upgraded) / float64(len(d.Episodes)) * 100; pct < 100 {
				d.reject("DiskNotUpgrade", "Season pack does not meet the upgrade criteria. Upgradable: %d/%d (%.4g%%), Mode: All, Threshold: 100%%", upgraded, len(d.Episodes), pct)
			}
		}
	} else {
		for _, f := range files {
			if d.diskUpgrade(f, s.OriginalLanguage) {
				break
			}
		}
	}
	d.commonSpecs(e, files, s.OriginalLanguage, s.ID)
}

// diskUpgrade is UpgradeDiskSpecification.CheckUpgradeSpecification; it
// reports whether it rejected.
func (d *Decision) diskUpgrade(f *File, original string) bool {
	p, r := d.profile, d.Parsed
	fs := fileScore(p, d.Kind, f, original)
	if !cutoffNotMet(p, f.Quality, fs, &r.Quality) {
		d.reject("DiskCutoffMet", "Existing file meets cutoff: %s", tierName(p, cutoffIndex(p)))
		return true
	}
	if u := isUpgradable(p, f.Quality, fs, r.Quality, d.Score); u != upgradeOK {
		d.upgradeRejection("Disk", u, f.Quality, fs)
		return true
	}
	return false
}

func (e *Engine) seriesSize(d *Decision) {
	r, s := d.Parsed, d.Series
	if r.Special || d.Release.Size == 0 {
		return
	}
	seriesRuntime := s.Runtime
	if seriesRuntime == 0 {
		first := math.MaxInt
		for _, ep := range s.Episodes {
			if ep.Season > 0 && ep.Season < first {
				first = ep.Season
			}
		}
		var pilot *Episode
		for _, ep := range s.Episodes {
			if ep.Season == first {
				pilot = ep
				break
			}
		}
		if pilot != nil && d.Episodes[0].Season == pilot.Season {
			grace := pilot.AirDateUTC
			if grace.IsZero() {
				grace = d.Release.PublishDate
			}
			grace = grace.Add(24 * time.Hour)
			all := true
			for _, ep := range d.Episodes {
				if !ep.AirDateUTC.IsZero() && !ep.AirDateUTC.Before(grace) {
					all = false
				}
			}
			if all {
				seriesRuntime = 45
			}
		}
	}
	runtime := 0
	for _, ep := range d.Episodes {
		if ep.Runtime > 0 {
			runtime += ep.Runtime
		} else {
			runtime += seriesRuntime
		}
	}
	if runtime == 0 {
		d.reject("UnknownRuntime", "Runtime of all episodes is 0, unable to validate size until it is available")
		return
	}
	kind := "series"
	if s.Type == "anime" {
		kind = "anime"
	}
	lim, ok := e.sizeLimits(kind, r.Quality.Name)
	if !ok {
		return
	}
	what := fmt.Sprintf("%dmin", runtime)
	if len(d.Episodes) > 1 {
		what = fmt.Sprintf("%d episodes totalling %dmin", len(d.Episodes), runtime)
	}
	if min := int64(lim.Min * mb * float64(runtime)); d.Release.Size < min {
		d.reject("BelowMinimumSize", "%s is smaller than minimum allowed %s (for %s)", sizeStr(d.Release.Size), sizeStr(min), what)
	}
	if lim.Max > 0 {
		if max := int64(lim.Max * mb * float64(runtime)); d.Release.Size > max {
			d.reject("AboveMaximumSize", "%s is larger than maximum allowed %s (for %s)", sizeStr(d.Release.Size), sizeStr(max), what)
		}
	}
}

func sizeStr(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

func (e *Engine) movieSpecs(d *Decision) {
	r, m, p := d.Parsed, d.Movie, d.profile
	var files []*File
	if m.File != nil {
		files = []*File{m.File}
	}
	user := d.criteria != nil && d.criteria.UserInvoked
	// MonitoredMovieSpecification
	if !m.Monitored && !user {
		d.reject("MovieNotMonitored", "Movie is not monitored")
	}
	// AvailabilitySpecification (minimum availability "released")
	if !m.Available(e.now()) && !user {
		d.reject("Availability", "Movie %s will only be considered available 0 days after Released", m.Title)
	}
	// AcceptableSizeSpecification
	if d.Release.Size > 0 {
		runtime := m.Runtime
		if runtime == 0 {
			runtime = 110
		}
		if lim, ok := e.sizeLimits("movie", r.Quality.Name); ok {
			if min := int64(lim.Min * mb * float64(runtime)); d.Release.Size < min {
				d.reject("BelowMinimumSize", "%s is smaller than minimum allowed %s (for %s)", sizeStr(d.Release.Size), sizeStr(min), m.Title)
			}
			if max := int64(lim.Max * mb * float64(runtime)); lim.Max > 0 && d.Release.Size > max {
				d.reject("AboveMaximumSize", "%s is larger than maximum allowed %s (for %s)", sizeStr(d.Release.Size), sizeStr(max), m.Title)
			}
		}
	}
	// HardcodeSubsSpecification
	if r.HardcodedSubs != "" {
		d.reject("HardcodeSubtitles", "Hardcode subs found: %s", r.HardcodedSubs)
	}
	// LanguageSpecification
	switch p.Language {
	case "", "Any":
	case "Original":
		orig := m.OriginalLanguage
		if orig == "" {
			orig = "Unknown"
		}
		if !contains(d.Languages, orig) {
			d.reject("WantedLanguage", "Original Language (%s) is wanted, but found %s", orig, strings.Join(d.Languages, ", "))
		}
	default:
		if !contains(d.Languages, p.Language) {
			d.reject("WantedLanguage", "%s is wanted, but found %s", p.Language, strings.Join(d.Languages, ", "))
		}
	}
	// UpgradeDiskSpecification
	for _, f := range files {
		d.diskUpgrade(f, m.OriginalLanguage)
	}
	d.commonSpecs(e, files, m.OriginalLanguage, m.ID)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// Available is Movie.IsAvailable with minimum availability "released".
func (m *Movie) Available(now time.Time) bool {
	var at time.Time
	switch {
	case !m.Physical.IsZero() && !m.Digital.IsZero():
		at = m.Physical
		if m.Digital.Before(at) {
			at = m.Digital
		}
	case !m.Physical.IsZero():
		at = m.Physical
	case !m.Digital.IsZero():
		at = m.Digital
	case !m.Cinema.IsZero():
		at = m.Cinema.AddDate(0, 0, 90)
	default:
		return false
	}
	return !now.Before(at)
}
