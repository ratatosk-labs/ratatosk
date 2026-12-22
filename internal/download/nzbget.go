package download

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// NZBGet is a port of Sonarr's Nzbget client (API v16+). Downloads are
// identified by a "drone" post-processing parameter, as Sonarr does.
type NZBGet struct {
	URL                string
	Username, Password string
	HTTP               *http.Client
}

func (n *NZBGet) call(ctx context.Context, method string, out any, params ...any) error {
	if params == nil {
		params = []any{}
	}
	body, _ := json.Marshal(map[string]any{"method": method, "params": params, "id": 1})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(n.URL, "/")+"/jsonrpc", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(n.Username, n.Password)
	resp, err := n.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("nzbget: %w", err)
	}
	data, err := readJSON(resp, "nzbget")
	if err != nil {
		return err
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("nzbget %s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("nzbget %s: %s", method, r.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

func (n *NZBGet) Add(ctx context.Context, nzb []byte, filename, category string) (string, error) {
	b := make([]byte, 16)
	rand.Read(b)
	id := hex.EncodeToString(b)
	var nzbID int64
	// DupeMode FORCE, where Sonarr sends ALL: ratatosk decides what to grab (history, queue,
	// blocklist), and a client that keeps its own fingerprints (Weaver: article hashes, kept apart
	// from its history) would refuse a deliberate re-grab with no reason given (SPEC §6).
	err := n.call(ctx, "append", &nzbID, filename, nzb, category, 0, false, false, "", 0, "force",
		[]map[string]string{{"Name": "drone", "Value": id}})
	if err != nil {
		return "", err
	}
	if nzbID <= 0 {
		return "", errors.New("the download client refused the NZB: a duplicate it keeps refusing, or not a valid NZB")
	}
	return id, nil
}

type nzbParam struct {
	Name  string `json:"Name"`
	Value any    `json:"Value"`
}

type nzbGroup struct {
	NZBID                            int64
	NZBName                          string
	Category                         string
	FileSizeLo, FileSizeHi           uint32
	RemainingSizeLo, RemainingSizeHi uint32
	PausedSizeLo, PausedSizeHi       uint32
	ActiveDownloads                  int
	Status                           string
	Parameters                       []nzbParam
}

// postProcessing names NZBGet's post-processing job states. The job's own
// status is preferred over Sonarr's size rule, which reads a job with only
// paused pars left (repair, unpack, move) as paused.
var postProcessing = map[string]string{
	"PP_QUEUED": "waiting", "LOADING_PARS": "loading pars", "VERIFYING_SOURCES": "verifying",
	"REPAIRING": "repairing", "VERIFYING_REPAIRED": "verifying repair", "RENAMING": "renaming",
	"UNPACKING": "unpacking", "MOVING": "moving", "EXECUTING_SCRIPT": "running scripts", "PP_FINISHED": "finishing",
}

type nzbHistory struct {
	NZBID, ID                                                       int64
	Name, Category                                                  string
	FileSizeLo, FileSizeHi                                          uint32
	ParStatus, UnpackStatus, MoveStatus, ScriptStatus, DeleteStatus string
	MarkStatus, DestDir, FinalDir                                   string
	Parameters                                                      []nzbParam
}

func size(hi, lo uint32) int64 { return int64(hi)<<32 | int64(lo) }

func droneID(ps []nzbParam, nzbID int64) string {
	for _, p := range ps {
		if p.Name == "drone" {
			if s, ok := p.Value.(string); ok {
				return s
			}
		}
	}
	return strconv.FormatInt(nzbID, 10)
}

var (
	nzbSuccess      = []string{"SUCCESS", "NONE"}
	nzbDeleteFailed = []string{"HEALTH", "DUPE", "SCAN", "COPY", "BAD"}
)

func (n *NZBGet) lists(ctx context.Context) ([]nzbGroup, []nzbHistory, error) {
	var groups []nzbGroup
	if err := n.call(ctx, "listgroups", &groups); err != nil {
		return nil, nil, err
	}
	var hist []nzbHistory
	if err := n.call(ctx, "history", &hist); err != nil {
		return nil, nil, err
	}
	for i := range hist {
		if hist[i].NZBID == 0 {
			hist[i].NZBID = hist[i].ID
		}
	}
	return groups, hist, nil
}

func (n *NZBGet) Items(ctx context.Context) ([]Item, error) {
	var status struct {
		DownloadPaused bool
		DownloadRate   int64 // bytes/s
	}
	if err := n.call(ctx, "status", &status); err != nil {
		return nil, err
	}
	groups, hist, err := n.lists(ctx)
	if err != nil {
		return nil, err
	}
	var items []Item
	var ahead int64 // left in this job and those before it (Sonarr's RemainingTime)
	for _, g := range groups {
		remaining, paused := size(g.RemainingSizeHi, g.RemainingSizeLo), size(g.PausedSizeHi, g.PausedSizeLo)
		it := Item{ID: droneID(g.Parameters, g.NZBID), Title: g.NZBName, Category: g.Category,
			Size: size(g.FileSizeHi, g.FileSizeLo), Remaining: remaining - paused}
		pp, inPP := postProcessing[g.Status]
		switch {
		case inPP:
			it.Status, it.Remaining, it.Message = Downloading, 0, "post-processing: "+pp
		case g.Status == "PAUSED":
			it.Status, it.Remaining = Paused, remaining
		case g.Status == "QUEUED" && !status.DownloadPaused:
			it.Status = Queued
		case (g.Status == "DOWNLOADING" || g.Status == "FETCHING") && !status.DownloadPaused:
			it.Status = Downloading
		case status.DownloadPaused || (remaining == paused && remaining != 0):
			it.Status, it.Remaining = Paused, remaining
		case g.ActiveDownloads == 0 && remaining != 0:
			it.Status = Queued
		default:
			it.Status = Downloading
		}
		if it.Status != Paused && it.Remaining > 0 && status.DownloadRate > 0 {
			ahead += it.Remaining
			it.ETA, it.Speed = time.Duration(ahead/status.DownloadRate)*time.Second, status.DownloadRate
		}
		items = append(items, it)
	}
	for _, h := range hist {
		it := Item{ID: droneID(h.Parameters, h.NZBID), Title: h.Name, Category: h.Category,
			Size: size(h.FileSizeHi, h.FileSizeLo), Status: Completed, OutputPath: h.FinalDir,
			Message: fmt.Sprintf("PAR: %s, Unpack: %s, Move: %s, Script: %s, Delete: %s, Mark: %s",
				h.ParStatus, h.UnpackStatus, h.MoveStatus, h.ScriptStatus, h.DeleteStatus, h.MarkStatus)}
		if strings.TrimSpace(it.OutputPath) == "" {
			it.OutputPath = h.DestDir
		}
		if h.DeleteStatus == "MANUAL" {
			if h.MarkStatus == "BAD" {
				it.Status = Failed
				items = append(items, it)
			}
			continue
		}
		if !slices.Contains(nzbSuccess, h.ParStatus) {
			it.Status = Failed
		}
		if h.UnpackStatus == "SPACE" {
			it.Status = Warning
		} else if !slices.Contains(nzbSuccess, h.UnpackStatus) {
			it.Status = Failed
		}
		if !slices.Contains(nzbSuccess, h.MoveStatus) {
			it.Status = Warning
		}
		if !slices.Contains(nzbSuccess, h.ScriptStatus) {
			it.Status = Failed
		}
		if !slices.Contains(nzbSuccess, h.DeleteStatus) && strings.TrimSpace(h.DeleteStatus) != "" {
			if slices.Contains(nzbDeleteFailed, h.DeleteStatus) {
				it.Status = Failed
			} else {
				it.Status = Warning
			}
		}
		items = append(items, it)
	}
	return items, nil
}

// Remove deletes from the queue or history. NZBGet keeps the files of a
// deleted history item; deleteData only applies to SABnzbd (Sonarr deletes
// the folder itself, which the importer does for imported downloads).
func (n *NZBGet) Remove(ctx context.Context, id string, _ bool) error {
	groups, hist, err := n.lists(ctx)
	if err != nil {
		return err
	}
	edit := func(cmd string, nzbID int64) error {
		var ok bool
		if err := n.call(ctx, "editqueue", &ok, cmd, 0, "", nzbID); err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("nzbget: %s %d refused", cmd, nzbID)
		}
		return nil
	}
	for _, g := range groups {
		if droneID(g.Parameters, g.NZBID) == id {
			return edit("GroupFinalDelete", g.NZBID)
		}
	}
	for _, h := range hist {
		if droneID(h.Parameters, h.NZBID) == id {
			return edit("HistoryDelete", h.NZBID)
		}
	}
	return fmt.Errorf("nzbget: unknown id %s", id)
}
