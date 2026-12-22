package decide

import (
	"fmt"

	"ratatosk/internal/cf"
	"ratatosk/internal/parse"
)

// ImportUpgrade is the import UpgradeSpecification (propers preferred): ""
// when a file of quality q and score may replace the existing files.
func ImportUpgrade(p *cf.Profile, kind string, existing []*File, original string, q parse.Quality, score int) string {
	for _, f := range existing {
		qc := qualityCompare(p, q.Name, f.Quality.Name)
		if qc < 0 {
			return fmt.Sprintf("Not an upgrade for existing file(s). Existing quality: %s. New Quality %s.", f.Quality.Name, q.Name)
		}
		if qc == 0 && revisionCompare(q, f.Quality) < 0 {
			return "Not a quality revision upgrade for existing file(s)"
		}
		if cur := fileScore(p, kind, f, original); qc == 0 && score < cur {
			return fmt.Sprintf("Not a Custom Format upgrade for existing file(s). New: %d, existing: %d", score, cur)
		}
	}
	return ""
}
