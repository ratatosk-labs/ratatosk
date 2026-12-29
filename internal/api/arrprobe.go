package api

import (
	"net/http"
	"os"
	"syscall"

	"ratatosk/internal/auth"
)

// Two read-only routes in Sonarr/Radarr's shape, for API keys: apps that hold a
// connection to an arr test it with system/status and suggest path rewrites from
// its root folders, so a connection to ratatosk works the same way.

func (s *Server) arrStatus(_ *http.Request, _ auth.User) (any, error) {
	return map[string]string{"appName": "ratatosk", "instanceName": "ratatosk", "version": s.Version}, nil
}

type arrRootFolder struct {
	ID         int    `json:"id"`
	Path       string `json:"path"`
	Accessible bool   `json:"accessible"`
	FreeSpace  int64  `json:"freeSpace"`
	TotalSpace int64  `json:"totalSpace"`
}

// arrRootFolders lists the library roots that are on.
func (s *Server) arrRootFolders(_ *http.Request, _ auth.User) (any, error) {
	cfg := s.Config()
	out := []arrRootFolder{}
	for i, l := range cfg.Libraries() {
		f := arrRootFolder{ID: i + 1, Path: cfg.Paths.Roots.For(l)}
		if fi, err := os.Stat(f.Path); err == nil && fi.IsDir() {
			f.Accessible = true
			var st syscall.Statfs_t
			if syscall.Statfs(f.Path, &st) == nil {
				f.FreeSpace, f.TotalSpace = int64(st.Bavail)*int64(st.Bsize), int64(st.Blocks)*int64(st.Bsize)
			}
		}
		out = append(out, f)
	}
	return out, nil
}
