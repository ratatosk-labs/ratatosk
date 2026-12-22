package api

import (
	"syscall"

	"ratatosk/internal/config"
)

// disk is the free space of a filesystem holding library roots or the
// downloads folder (SPEC §12 Status).
type disk struct {
	Paths []string `json:"paths"` // the configured paths on it
	Free  int64    `json:"free"`  // bytes available to ratatosk
	Total int64    `json:"total"`
	Low   bool     `json:"low,omitempty"`
	Error string   `json:"error,omitempty"`
}

// lowDisk: under 5% or 20 GiB free, an import or download is likely to fail soon.
func lowDisk(free, total int64) bool { return free < 20<<30 || free*20 < total }

// Disks reports the filesystems of the library roots and downloads, one
// entry per filesystem.
func Disks(cfg *config.Config) []disk {
	paths := []string{}
	for _, l := range cfg.Libraries() {
		paths = append(paths, cfg.Paths.Roots.For(l))
	}
	if cfg.Paths.Downloads != "" {
		paths = append(paths, cfg.Paths.Downloads)
	}
	out := []disk{}
	byFS := map[[2]int32]int{}
	for _, p := range paths {
		var st syscall.Statfs_t
		if err := syscall.Statfs(p, &st); err != nil {
			out = append(out, disk{Paths: []string{p}, Error: err.Error()})
			continue
		}
		free, total := int64(st.Bavail)*int64(st.Bsize), int64(st.Blocks)*int64(st.Bsize)
		// one filesystem may hold several paths; the sizes tell apart filesystems that share an id (NFS)
		id := [2]int32{st.Fsid.X__val[0], st.Fsid.X__val[1]}
		if i, ok := byFS[id]; ok && out[i].Total == total {
			out[i].Paths = append(out[i].Paths, p)
			continue
		}
		byFS[id] = len(out)
		out = append(out, disk{Paths: []string{p}, Free: free, Total: total, Low: lowDisk(free, total)})
	}
	return out
}
