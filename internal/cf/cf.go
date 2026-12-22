// Package cf loads TRaSH Guides custom formats and quality profiles and
// evaluates custom formats exactly as Sonarr/Radarr do
// (CustomFormatCalculationService and CustomFormats/Specifications).
package cf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/dlclark/regexp2/v2"

	"ratatosk/internal/parse"
	"ratatosk/internal/quality"
)

// CF is one custom format.
type CF struct {
	ID     string         `json:"trash_id"`
	Name   string         `json:"name"`
	Scores map[string]int `json:"trash_scores"`
	Rename bool           `json:"includeCustomFormatWhenRenaming"` // named in {Custom Formats}
	Specs  []*Spec        `json:"specifications"`

	err   error           // load problem; reported only when a profile references the format
	specs json.RawMessage // the specifications as written, to tell a changed definition (M10)
}

// SameDefinition reports whether two versions of a format match the same releases.
func (c *CF) SameDefinition(o *CF) bool { return bytes.Equal(c.specs, o.specs) }

// Spec is one condition of a custom format.
type Spec struct {
	Name           string `json:"name"`
	Implementation string `json:"implementation"`
	Negate         bool   `json:"negate"`
	Required       bool   `json:"required"`
	Fields         struct {
		Value          json.RawMessage `json:"value"`
		ExceptLanguage bool            `json:"exceptLanguage"`
		Min            float64         `json:"min"`
		Max            float64         `json:"max"`
	} `json:"fields"`

	kind  string // "series" or "movie"
	re    *regexp2.Regexp
	value int
}

// Implementations supported per kind; others are a validate error.
var implementations = map[string][]string{
	"series": {"ReleaseTitleSpecification", "ReleaseGroupSpecification", "SourceSpecification",
		"ResolutionSpecification", "LanguageSpecification", "IndexerFlagSpecification",
		"SizeSpecification", "ReleaseTypeSpecification"},
	"movie": {"ReleaseTitleSpecification", "ReleaseGroupSpecification", "SourceSpecification",
		"ResolutionSpecification", "QualityModifierSpecification", "LanguageSpecification",
		"IndexerFlagSpecification", "SizeSpecification", "EditionSpecification"},
}

const regexTimeout = 250 * time.Millisecond

// compile prepares a spec read from JSON for kind.
func (s *Spec) compile(kind string) error {
	s.kind = kind
	if !slices.Contains(implementations[kind], s.Implementation) {
		return fmt.Errorf("unsupported implementation %q", s.Implementation)
	}
	switch s.Implementation {
	case "ReleaseTitleSpecification", "ReleaseGroupSpecification", "EditionSpecification":
		var pattern string
		if err := json.Unmarshal(s.Fields.Value, &pattern); err != nil {
			return fmt.Errorf("%s: value: %w", s.Name, err)
		}
		if pattern != "" {
			re, err := regexp2.Compile(pattern, regexp2.IgnoreCase)
			if err != nil {
				return fmt.Errorf("%s: %w", s.Name, err)
			}
			re.MatchTimeout = regexTimeout
			s.re = re
		}
	case "SizeSpecification":
	default:
		if err := json.Unmarshal(s.Fields.Value, &s.value); err != nil {
			return fmt.Errorf("%s: value: %w", s.Name, err)
		}
	}
	return nil
}

// Input is what custom formats are evaluated against.
type Input struct {
	Release *parse.Result
	// Languages after aggregation (series/movie fallbacks applied by the caller).
	Languages []string
	// OriginalLanguage of the matched series or movie; "" when unknown.
	OriginalLanguage string
	Size             int64 // bytes
	IndexerFlags     int
	Filename         string // for files on disk
}

// Matches reports whether the custom format matches: within each group of
// specs of one implementation all required specs and at least one spec must
// match (SpecificationMatchesGroup.DidMatch).
func (c *CF) Matches(in Input) bool {
	type group struct{ any, requiredFailed bool }
	groups := map[string]*group{}
	for _, s := range c.Specs {
		g := groups[s.Implementation]
		if g == nil {
			g = &group{}
			groups[s.Implementation] = g
		}
		ok := s.satisfied(in)
		g.any = g.any || ok
		g.requiredFailed = g.requiredFailed || (s.Required && !ok)
	}
	for _, g := range groups {
		if !g.any || g.requiredFailed {
			return false
		}
	}
	return true
}

func (s *Spec) satisfied(in Input) bool {
	ok := s.match(in)
	if s.Negate {
		return !ok
	}
	return ok
}

func (s *Spec) match(in Input) bool {
	r := in.Release
	if r == nil {
		r = &parse.Result{}
	}
	def, _ := quality.Find(s.kind, r.Quality.Name)
	switch s.Implementation {
	case "ReleaseTitleSpecification":
		return s.regex(r.ReleaseTitle, true) || s.regex(in.Filename, in.Filename != "")
	case "ReleaseGroupSpecification":
		return s.regex(r.Group, r.Group != "")
	case "EditionSpecification":
		return s.regex(r.Edition, true)
	case "SourceSpecification":
		return quality.SourceOrder(s.kind)[def.Source] == s.value
	case "ResolutionSpecification":
		return r.Quality.Resolution == s.value
	case "QualityModifierSpecification":
		return modifiers[def.Modifier] == s.value
	case "LanguageSpecification":
		target := s.value
		if orig, ok := parse.LanguageID(s.kind, "Original"); ok && target == orig && in.OriginalLanguage != "" && in.OriginalLanguage != "Unknown" {
			target, _ = parse.LanguageID(s.kind, in.OriginalLanguage)
		}
		for _, l := range in.Languages {
			id, _ := parse.LanguageID(s.kind, l)
			if s.Fields.ExceptLanguage && id != target || !s.Fields.ExceptLanguage && id == target {
				return true
			}
		}
		return false
	case "IndexerFlagSpecification":
		return in.IndexerFlags&s.value == s.value
	case "ReleaseTypeSpecification":
		return int(r.ReleaseType()) == s.value
	case "SizeSpecification":
		const gb = 1 << 30
		return in.Size > int64(s.Fields.Min*gb) && in.Size <= int64(s.Fields.Max*gb)
	}
	return false
}

// regex matches s against the spec's pattern; present=false mirrors a null
// upstream value, which never matches.
func (s *Spec) regex(str string, present bool) bool {
	if !present || s.re == nil {
		return false
	}
	ok, err := s.re.MatchString(str)
	return err == nil && ok
}

// Radarr Modifier enum.
var modifiers = map[string]int{"": 0, "REGIONAL": 1, "SCREENER": 2, "RAWHD": 3, "BRDISK": 4, "REMUX": 5}

// Match returns the matching formats among cfs, sorted by name as upstream.
func Match(cfs []*CF, in Input) []*CF {
	var out []*CF
	for _, c := range cfs {
		if c.Matches(in) {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
