package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"ratatosk/internal/auth"
	"ratatosk/internal/store/db"
)

// The file changes feed, for a media server's autoscan.
// It reads the history: every change to a file or folder on disk is a row.

// changesPage is how many history rows one call reads.
const changesPage = 500

type change struct {
	Path string `json:"path"` // absolute, as ratatosk sees it
	// Kind: "file" (a media file, there or gone), "folder" (scan it) or
	// "gone" (a folder that no longer exists: scan its parent).
	Kind string `json:"kind"`
}

type changesPageBody struct {
	Next    string   `json:"next"` // the last history row read: pass it as after
	More    bool     `json:"more"` // more rows after next
	Changes []change `json:"changes"`
}

// changes lists the files and folders changed after the history row named
// by ?after=. Without it the answer starts from now: no changes, and next.
func (s *Server) changes(r *http.Request, _ auth.User) (any, error) {
	ctx := r.Context()
	last, err := s.Store.Q.LastHistoryID(ctx)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(r.URL.Query().Get("after"))
	if raw == "" {
		return changesPageBody{Next: strconv.FormatInt(last, 10), Changes: []change{}}, nil
	}
	after, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || after < 0 {
		return nil, bad("after must be a history id")
	}
	if after > last { // a newer marker than this database has (a restored backup): start from now
		return changesPageBody{Next: strconv.FormatInt(last, 10), Changes: []change{}}, nil
	}
	rows, err := s.Store.Q.ListHistoryAfter(ctx, db.ListHistoryAfterParams{ID: after, Limit: changesPage})
	if err != nil {
		return nil, err
	}
	out := changesPageBody{Next: raw, Changes: []change{}}
	seen := map[change]bool{}
	folders := map[int64]string{} // item folders, read once
	folder := func(id int64) string {
		if p, ok := folders[id]; ok {
			return p
		}
		it, err := s.Store.Q.GetItem(ctx, id)
		if err != nil { // deleted since: its delete row reports the folder
			folders[id] = ""
			return ""
		}
		folders[id] = it.Path
		return it.Path
	}
	for _, h := range rows {
		out.Next = strconv.FormatInt(h.ID, 10)
		for _, c := range rowChanges(h, folder) {
			if c.Path != "" && filepath.IsAbs(c.Path) && !seen[c] {
				seen[c] = true
				out.Changes = append(out.Changes, c)
			}
		}
	}
	out.More = len(rows) == changesPage && rows[len(rows)-1].ID < last
	return out, nil
}

// rowChanges is what one history row changed on disk.
func rowChanges(h db.History, folder func(int64) string) []change {
	var d struct {
		Path, From, To string
		FromItem       int64
		DeleteFiles    bool
	}
	json.Unmarshal([]byte(h.DataJson), &d)
	item := ""
	if h.ItemID.Valid {
		item = folder(h.ItemID.Int64)
	}
	file := func(rel string) change {
		if rel == "" || item == "" {
			return change{Path: item, Kind: "folder"}
		}
		return change{Path: filepath.Join(item, rel), Kind: "file"}
	}
	switch h.Action {
	case "file.imported", "download.imported", "file.recorded", "file.removed":
		return []change{file(d.Path)}
	case "file.renamed":
		return []change{file(d.From), file(d.To)}
	case "file.reassigned":
		return []change{file(d.Path), {Path: folder(d.FromItem), Kind: "folder"}}
	case "series.moved", "movie.moved":
		return []change{{Path: d.From, Kind: "gone"}, {Path: d.To, Kind: "folder"}}
	case "series.deleted", "movie.deleted":
		if d.DeleteFiles {
			return []change{{Path: d.Path, Kind: "gone"}}
		}
	}
	return nil
}
