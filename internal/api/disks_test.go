package api

import (
	"path/filepath"
	"testing"

	"ratatosk/internal/config"
)

func TestDisks(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Paths: config.Paths{Downloads: filepath.Join(dir, "gone"),
		Roots: config.ByKind{Series: dir, Movie: filepath.Join(dir, ".")}}}
	ds := Disks(cfg)
	if len(ds) != 2 || len(ds[0].Paths) != 2 || ds[0].Total == 0 || ds[0].Free > ds[0].Total || ds[1].Error == "" {
		t.Errorf("disks %+v", ds)
	}
	for _, c := range []struct {
		free, total int64
		low         bool
	}{{10 << 30, 100 << 30, true}, {30 << 30, 100 << 30, false}, {100 << 30, 4 << 40, true}, {300 << 30, 4 << 40, false}} {
		if lowDisk(c.free, c.total) != c.low {
			t.Errorf("lowDisk(%d, %d) != %v", c.free, c.total, c.low)
		}
	}
}
