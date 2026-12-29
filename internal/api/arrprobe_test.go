package api

import (
	"os"
	"testing"
)

// Apps that keep connections to arrs test them and read their root folders with
// these two routes; a read key reaches both, the UI neither.
func TestArrProbe(t *testing.T) {
	e := newEnv(t)
	for _, user := range []string{"reader", "app"} {
		var st struct{ AppName, Version string }
		if code := e.do(user, "GET", "/api/v3/system/status", nil, &st); code != 200 || st.AppName != "ratatosk" || st.Version != "test" {
			t.Errorf("%s: status %d %+v", user, code, st)
		}
	}
	if code := e.do("admin", "GET", "/api/v3/system/status", nil, nil); code != 403 {
		t.Errorf("session user: %d", code)
	}

	os.MkdirAll(e.cfg.Paths.Roots.Movie, 0o755)
	var folders []arrRootFolder
	e.do("reader", "GET", "/api/v3/rootfolder", nil, &folders)
	if len(folders) != 3 {
		t.Fatalf("folders %+v", folders)
	}
	for _, f := range folders {
		want := f.Path == e.cfg.Paths.Roots.Movie // the only root made on disk
		if f.Accessible != want || (want && f.TotalSpace == 0) {
			t.Errorf("folder %+v", f)
		}
	}
}
