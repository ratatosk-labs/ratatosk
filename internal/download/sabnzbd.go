package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ratatosk-labs/yggdrasil/redact"
)

// SABnzbd is a port of Sonarr's Sabnzbd client.
type SABnzbd struct {
	URL    string
	APIKey string
	HTTP   *http.Client
}

func (s *SABnzbd) call(ctx context.Context, mode string, q url.Values, body *bytes.Buffer, contentType string, out any) error {
	if q == nil {
		q = url.Values{}
	}
	q.Set("mode", mode)
	q.Set("apikey", s.APIKey)
	q.Set("output", "json")
	u := strings.TrimRight(s.URL, "/") + "/api?" + q.Encode()
	method, rdr := http.MethodGet, io.Reader(nil)
	if body != nil {
		method, rdr = http.MethodPost, body
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("sabnzbd: %w", redact.Err(err, s.APIKey))
	}
	data, err := readJSON(resp, "sabnzbd")
	if err != nil {
		return err
	}
	var e struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return fmt.Errorf("sabnzbd: %s", e.Error)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("sabnzbd %s: %w", mode, err)
	}
	return nil
}

func (s *SABnzbd) Add(ctx context.Context, nzb []byte, filename, category string) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("name", filename)
	if err != nil {
		return "", err
	}
	fw.Write(nzb)
	w.Close()
	var resp struct {
		Status bool     `json:"status"`
		IDs    []string `json:"nzo_ids"`
	}
	q := url.Values{"cat": {category}, "priority": {"-100"}} // -100: the category's default
	if err := s.call(ctx, "addfile", q, &body, w.FormDataContentType(), &resp); err != nil {
		return "", err
	}
	if !resp.Status || len(resp.IDs) == 0 {
		return "", errors.New("SABnzbd rejected the NZB for an unknown reason")
	}
	return resp.IDs[0], nil
}

// flexFloat accepts SABnzbd's numbers-as-strings.
type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	*f = flexFloat(v)
	return err
}

type sabQueue struct {
	Queue struct {
		Paused   bool      `json:"paused"`
		KBPerSec flexFloat `json:"kbpersec"`
		Slots    []struct {
			ID       string    `json:"nzo_id"`
			Title    string    `json:"filename"`
			Category string    `json:"cat"`
			Status   string    `json:"status"`
			Priority string    `json:"priority"`
			MB       flexFloat `json:"mb"`
			MBLeft   flexFloat `json:"mbleft"`
			TimeLeft string    `json:"timeleft"`
		} `json:"slots"`
	} `json:"queue"`
}

// sabTimeLeft reads a slot's timeleft ("[D:]H:MM:SS").
func sabTimeLeft(s string) time.Duration {
	var d time.Duration
	parts := strings.Split(s, ":")
	units := []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second}[max(0, 4-len(parts)):]
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || i >= len(units) {
			return 0
		}
		d += time.Duration(n) * units[i]
	}
	return d
}

type sabHistory struct {
	History struct {
		Slots []struct {
			ID          string    `json:"nzo_id"`
			Title       string    `json:"name"`
			Category    string    `json:"category"`
			Status      string    `json:"status"`
			Bytes       flexFloat `json:"bytes"`
			Storage     string    `json:"storage"`
			FailMessage string    `json:"fail_message"`
		} `json:"slots"`
	} `json:"history"`
}

func (s *SABnzbd) queue(ctx context.Context) (*sabQueue, error) {
	var q sabQueue
	err := s.call(ctx, "queue", url.Values{"start": {"0"}, "limit": {"0"}}, nil, "", &q)
	return &q, err
}

// sabPostProcessing names the history states of a downloaded job SABnzbd is
// still working on, as NZBGet's are named (postProcessing).
var sabPostProcessing = map[string]string{
	"Queued": "waiting", "QuickCheck": "verifying", "Verifying": "verifying", "Repairing": "repairing",
	"Fetching": "fetching repair blocks", "Extracting": "unpacking", "Moving": "moving", "Running": "running scripts",
}

func (s *SABnzbd) Items(ctx context.Context) ([]Item, error) {
	q, err := s.queue(ctx)
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, sl := range q.Queue.Slots {
		if sl.Status == "Deleted" {
			continue
		}
		it := Item{ID: sl.ID, Title: strings.TrimPrefix(sl.Title, "ENCRYPTED / "), Category: sl.Category,
			Size: int64(sl.MB * 1024 * 1024), Remaining: int64(sl.MBLeft * 1024 * 1024), Speed: int64(q.Queue.KBPerSec * 1024)}
		if it.Speed > 0 {
			it.ETA = sabTimeLeft(sl.TimeLeft)
		}
		switch {
		case (q.Queue.Paused && sl.Priority != "Force") || sl.Status == "Paused":
			it.Status = Paused
		case sl.Status == "Queued" || sl.Status == "Grabbing" || sl.Status == "Propagating":
			it.Status = Queued
		default:
			it.Status = Downloading
		}
		items = append(items, it)
	}
	var h sabHistory
	if err := s.call(ctx, "history", url.Values{"start": {"0"}, "limit": {"200"}}, nil, "", &h); err != nil {
		return nil, err
	}
	for _, sl := range h.History.Slots {
		if sl.Status == "Deleted" {
			continue
		}
		it := Item{ID: sl.ID, Title: sl.Title, Category: sl.Category, Size: int64(sl.Bytes), Message: sl.FailMessage}
		switch sl.Status {
		case "Failed":
			it.Status = Failed
			if strings.EqualFold(sl.FailMessage, "Unpacking failed, write error or disk is full?") {
				it.Status = Warning
			}
		case "Completed":
			it.Status = Completed
		default:
			it.Status = Downloading
			if stage := sabPostProcessing[sl.Status]; stage != "" {
				it.Message = "post-processing: " + stage
			}
		}
		// The job folder is the storage path's ancestor named like the job.
		if sl.Storage != "" {
			it.OutputPath = sl.Storage
			for p := path.Dir(sl.Storage); p != "/" && p != "."; p = path.Dir(p) {
				if path.Base(p) == sl.Title {
					it.OutputPath = p
				}
			}
		}
		items = append(items, it)
	}
	return items, nil
}

func (s *SABnzbd) Remove(ctx context.Context, id string, deleteData bool) error {
	q, err := s.queue(ctx)
	if err != nil {
		return err
	}
	del := "0"
	if deleteData {
		del = "1"
	}
	for _, sl := range q.Queue.Slots {
		if sl.ID == id {
			return s.call(ctx, "queue", url.Values{"name": {"delete"}, "value": {id}, "del_files": {del}}, nil, "", nil)
		}
	}
	var h sabHistory
	if err := s.call(ctx, "history", url.Values{"start": {"0"}, "limit": {"200"}}, nil, "", &h); err != nil {
		return err
	}
	archive := "1"
	for _, sl := range h.History.Slots {
		if sl.ID == id && sl.Status == "Failed" {
			archive = "0"
		}
	}
	return s.call(ctx, "history", url.Values{"name": {"delete"}, "value": {id}, "del_files": {del}, "archive": {archive}}, nil, "", nil)
}
