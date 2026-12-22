package download

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const nzb = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE nzb PUBLIC "-//newzBin//DTD NZB 1.1//EN" "http://www.newzbin.com/DTD/nzb/nzb-1.1.dtd">
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file poster="p" date="1" subject="s"><segments/></file></nzb>`

func TestFetchNZB(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			io.WriteString(w, nzb)
		case "/error":
			io.WriteString(w, `<?xml version="1.0"?><error code="300" description="no such item"/>`)
		case "/empty":
			io.WriteString(w, `<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"></nzb>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	if b, err := FetchNZB(ctx, srv.Client(), srv.URL+"/ok"); err != nil || string(b) != nzb {
		t.Errorf("ok: %v", err)
	}
	for _, p := range []string{"/error", "/empty"} {
		if _, err := FetchNZB(ctx, srv.Client(), srv.URL+p); err == nil || !strings.Contains(err.Error(), "invalid NZB") {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := FetchNZB(ctx, srv.Client(), srv.URL+"/gone"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("gone: %v", err)
	}
}

// SABnzbd 5.1 shapes (queue/history wrappers recorded from a live 5.1.3; slots per the API docs).
const sabQueueJSON = `{"queue":{"version":"5.1.3","paused":false,"kbpersec":"2048.00","noofslots_total":3,"status":"Downloading","limit":0,"slots":[
 {"status":"Downloading","index":0,"password":"","avg_age":"2d","script":"None","direct_unpack":null,"mb":"1277.65","mbleft":"1277.65","mbmissing":"0.0","size":"1.2 GB","sizeleft":"1.2 GB","filename":"Show.S01E01.1080p.WEB-DL-NTb","labels":[],"priority":"Normal","cat":"tv","timeleft":"0:16:44","percentage":"0","nzo_id":"SABnzbd_nzo_aaa","unpackopts":"3"},
 {"status":"Queued","index":1,"mb":"100","mbleft":"100","filename":"ENCRYPTED / Film.2024.1080p.WEB-DL-NTb","priority":"Normal","cat":"movies","nzo_id":"SABnzbd_nzo_bbb"},
 {"status":"Paused","index":2,"mb":"100","mbleft":"50","filename":"Other","priority":"Normal","cat":"tv","nzo_id":"SABnzbd_nzo_ccc"}]}}`

const sabHistoryJSON = `{"history":{"total_size":"23.5 T","noofslots":3,"version":"5.1.3","slots":[
 {"id":3,"completed":1700000000,"name":"Show.S01E02.1080p.WEB-DL-NTb","nzb_name":"Show.S01E02.1080p.WEB-DL-NTb.nzb","category":"tv","pp":"D","script":"None","report":"","url":"","status":"Completed","nzo_id":"SABnzbd_nzo_ddd","storage":"/data/usenet/downloads/Show.S01E02.1080p.WEB-DL-NTb/show.s01e02.mkv","path":"/data/usenet/incomplete-downloads/Show.S01E02.1080p.WEB-DL-NTb","script_log":"","script_line":"","download_time":120,"postproc_time":10,"stage_log":[],"downloaded":1500000000,"completeness":null,"fail_message":"","url_info":"","bytes":1500000000,"meta":null,"series":"","md5sum":"","password":"","duplicate_key":"","archive":false,"time_added":1699999000,"retry":0},
 {"name":"Broken","category":"tv","status":"Failed","nzo_id":"SABnzbd_nzo_eee","storage":"","fail_message":"Aborted, cannot be completed","bytes":0},
 {"name":"Full","category":"tv","status":"Failed","nzo_id":"SABnzbd_nzo_fff","storage":"/data/usenet/downloads/Full","fail_message":"Unpacking failed, write error or disk is full?","bytes":"10"},
 {"name":"Unpacking","category":"tv","status":"Extracting","nzo_id":"SABnzbd_nzo_ggg","storage":"","fail_message":"","bytes":"10"},
 {"name":"Waiting","category":"tv","status":"Queued","nzo_id":"SABnzbd_nzo_hhh","storage":"","fail_message":"","bytes":"10"}]}}`

func TestSABnzbd(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("apikey") != "key" || q.Get("output") != "json" {
			io.WriteString(w, `{"status":false,"error":"API Key Incorrect"}`)
			return
		}
		switch q.Get("mode") {
		case "addfile":
			f, h, err := r.FormFile("name")
			if err != nil || q.Get("cat") != "tv" || h.Filename != "Show.S01E01.nzb" {
				t.Errorf("addfile: %v %v", err, q)
			}
			b, _ := io.ReadAll(f)
			if string(b) != nzb {
				t.Errorf("nzb content %q", b)
			}
			io.WriteString(w, `{"status":true,"nzo_ids":["SABnzbd_nzo_new"]}`)
		case "queue":
			if q.Get("name") == "delete" {
				deleted = append(deleted, "queue:"+q.Get("value")+":"+q.Get("del_files"))
				io.WriteString(w, `{"status":true}`)
				return
			}
			io.WriteString(w, sabQueueJSON)
		case "history":
			if q.Get("name") == "delete" {
				deleted = append(deleted, "history:"+q.Get("value")+":"+q.Get("del_files")+":"+q.Get("archive"))
				io.WriteString(w, `{"status":true}`)
				return
			}
			io.WriteString(w, sabHistoryJSON)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	s := &SABnzbd{URL: srv.URL + "/", APIKey: "key", HTTP: srv.Client()}
	id, err := s.Add(ctx, []byte(nzb), "Show.S01E01.nzb", "tv")
	if err != nil || id != "SABnzbd_nzo_new" {
		t.Fatalf("add: %q %v", id, err)
	}
	items, err := s.Items(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, it := range items {
		got = append(got, fmt.Sprintf("%s %s %s %d %s", it.ID, it.Status, it.Title, it.Remaining, it.OutputPath))
		if it.ETA > 0 {
			got[len(got)-1] += fmt.Sprintf("eta=%s speed=%d", it.ETA, it.Speed)
		}
		if it.Status == Downloading && it.Message != "" {
			got[len(got)-1] += "(" + it.Message + ")"
		}
	}
	want := []string{
		"SABnzbd_nzo_aaa downloading Show.S01E01.1080p.WEB-DL-NTb 1339713126 eta=16m44s speed=2097152",
		"SABnzbd_nzo_bbb queued Film.2024.1080p.WEB-DL-NTb 104857600 ",
		"SABnzbd_nzo_ccc paused Other 52428800 ",
		"SABnzbd_nzo_ddd completed Show.S01E02.1080p.WEB-DL-NTb 0 /data/usenet/downloads/Show.S01E02.1080p.WEB-DL-NTb",
		"SABnzbd_nzo_eee failed Broken 0 ",
		"SABnzbd_nzo_fff warning Full 0 /data/usenet/downloads/Full",
		// downloaded jobs sit in history while SABnzbd post-processes them
		"SABnzbd_nzo_ggg downloading Unpacking 0 (post-processing: unpacking)",
		"SABnzbd_nzo_hhh downloading Waiting 0 (post-processing: waiting)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, id := range []string{"SABnzbd_nzo_aaa", "SABnzbd_nzo_ddd", "SABnzbd_nzo_eee"} {
		if err := s.Remove(ctx, id, true); err != nil {
			t.Error(err)
		}
	}
	if strings.Join(deleted, " ") != "queue:SABnzbd_nzo_aaa:1 history:SABnzbd_nzo_ddd:1:1 history:SABnzbd_nzo_eee:1:0" {
		t.Errorf("deletes %v", deleted)
	}
	bad := &SABnzbd{URL: srv.URL, APIKey: "wrong", HTTP: srv.Client()}
	if _, err := bad.Items(ctx); err == nil || !strings.Contains(err.Error(), "API Key Incorrect") {
		t.Errorf("bad key: %v", err)
	}
}

// NZBGet shapes as weaver 0.17.9's NZBGet facade emits them.
func TestNZBGet(t *testing.T) {
	var edits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "user" || p != "pass" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"version":"1.1","id":null,"error":{"name":"JSONRPCError","code":401,"message":"Access denied"}}`)
			return
		}
		var req struct {
			Method string `json:"method"`
			Params []json.RawMessage
		}
		json.NewDecoder(r.Body).Decode(&req)
		reply := func(result string) { fmt.Fprintf(w, `{"version":"1.1","id":1,"result":%s}`, result) }
		switch req.Method {
		case "append":
			var name, content, cat string
			json.Unmarshal(req.Params[0], &name)
			json.Unmarshal(req.Params[1], &content)
			json.Unmarshal(req.Params[2], &cat)
			b, _ := base64.StdEncoding.DecodeString(content)
			if name != "Film.nzb" || cat != "movies" || string(b) != nzb || !strings.Contains(string(req.Params[9]), `"Name":"drone"`) || string(req.Params[8]) != `"force"` {
				t.Errorf("append %s %s %s", name, cat, req.Params[9])
			}
			reply("17")
		case "status":
			reply(`{"DownloadPaused":false,"DownloadRate":10}`)
		case "listgroups":
			reply(`[{"NZBID":5,"NZBName":"Film.2024.1080p.WEB-DL-NTb","Category":"movies","FileSizeLo":1000,"FileSizeHi":0,
				"RemainingSizeLo":600,"RemainingSizeHi":0,"PausedSizeLo":0,"PausedSizeHi":0,"ActiveDownloads":2,"Status":"DOWNLOADING",
				"Parameters":[{"Name":"drone","Value":"d5"}]},
				{"NZBID":6,"NZBName":"Queued","Category":"tv","FileSizeLo":10,"RemainingSizeLo":10,"ActiveDownloads":0,"Parameters":[]},
				{"NZBID":11,"NZBName":"Unpacking","Category":"tv","FileSizeLo":100,"RemainingSizeLo":8,"PausedSizeLo":8,"ActiveDownloads":0,"Status":"UNPACKING","Parameters":[]},
				{"NZBID":12,"NZBName":"PausedJob","Category":"tv","FileSizeLo":100,"RemainingSizeLo":50,"PausedSizeLo":8,"ActiveDownloads":0,"Status":"PAUSED","Parameters":[]},
				{"NZBID":13,"NZBName":"Waiting","Category":"tv","FileSizeLo":100,"RemainingSizeLo":50,"PausedSizeLo":8,"ActiveDownloads":0,"Status":"QUEUED","Parameters":[]}]`)
		case "history":
			reply(`[{"ID":7,"NZBID":7,"Name":"Show.S01E02.1080p.WEB-DL-NTb","Category":"tv","FileSizeLo":0,"FileSizeHi":1,
				"DestDir":"/data/usenet/complete/tv/Show.S01E02.1080p.WEB-DL-NTb","FinalDir":"","ParStatus":"SUCCESS","UnpackStatus":"SUCCESS",
				"MoveStatus":"SUCCESS","ScriptStatus":"NONE","DeleteStatus":"NONE","MarkStatus":"NONE","Parameters":[{"Name":"drone","Value":"d7"}]},
				{"ID":8,"NZBID":8,"Name":"Bad","Category":"tv","ParStatus":"FAILURE","UnpackStatus":"NONE","MoveStatus":"NONE","ScriptStatus":"NONE",
				"DeleteStatus":"NONE","MarkStatus":"NONE","Parameters":[{"Name":"drone","Value":"d8"}]},
				{"ID":9,"NZBID":9,"Name":"Health","Category":"tv","ParStatus":"NONE","UnpackStatus":"NONE","MoveStatus":"NONE","ScriptStatus":"NONE",
				"DeleteStatus":"HEALTH","MarkStatus":"NONE","Parameters":[]},
				{"ID":10,"NZBID":10,"Name":"Manual","Category":"tv","ParStatus":"NONE","UnpackStatus":"NONE","MoveStatus":"NONE","ScriptStatus":"NONE",
				"DeleteStatus":"MANUAL","MarkStatus":"NONE","Parameters":[]}]`)
		case "editqueue":
			var cmd string
			var id int
			json.Unmarshal(req.Params[0], &cmd)
			json.Unmarshal(req.Params[3], &id)
			edits = append(edits, fmt.Sprintf("%s:%d", cmd, id))
			reply("true")
		default:
			t.Errorf("method %s", req.Method)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	n := &NZBGet{URL: srv.URL, Username: "user", Password: "pass", HTTP: srv.Client()}
	id, err := n.Add(ctx, []byte(nzb), "Film.nzb", "movies")
	if err != nil || len(id) != 32 {
		t.Fatalf("add %q %v", id, err)
	}
	items, err := n.Items(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, fmt.Sprintf("%s %s %s %d %d %s", it.ID, it.Status, it.Title, it.Size, it.Remaining, it.OutputPath))
		if it.ETA > 0 {
			got[len(got)-1] += fmt.Sprintf("eta=%s", it.ETA)
		}
		if it.Status != Completed && it.Status != Failed && it.Message != "" {
			got[len(got)-1] += "(" + it.Message + ")"
		}
	}
	want := []string{
		"d5 downloading Film.2024.1080p.WEB-DL-NTb 1000 600 eta=1m0s",
		"6 queued Queued 10 10 eta=1m1s",
		// the job's own status wins over the sizes (only paused pars left while unpacking)
		"11 downloading Unpacking 100 0 (post-processing: unpacking)",
		"12 paused PausedJob 100 50 ",
		"13 queued Waiting 100 42 eta=1m5s",
		"d7 completed Show.S01E02.1080p.WEB-DL-NTb 4294967296 0 /data/usenet/complete/tv/Show.S01E02.1080p.WEB-DL-NTb",
		"d8 failed Bad 0 0 ",
		"9 failed Health 0 0 ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := n.Remove(ctx, "d5", true); err != nil {
		t.Error(err)
	}
	if err := n.Remove(ctx, "d7", true); err != nil {
		t.Error(err)
	}
	if strings.Join(edits, " ") != "GroupFinalDelete:5 HistoryDelete:7" {
		t.Errorf("edits %v", edits)
	}
	bad := &NZBGet{URL: srv.URL, HTTP: srv.Client()}
	if _, err := bad.Items(ctx); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Errorf("bad auth: %v", err)
	}
}

func TestErrorsHideAPIKeys(t *testing.T) {
	s := &SABnzbd{URL: "http://127.0.0.1:1", APIKey: "sekrit", HTTP: http.DefaultClient}
	if _, err := s.Items(context.Background()); err == nil || strings.Contains(err.Error(), "sekrit") {
		t.Errorf("sab error: %v", err)
	}
	if _, err := FetchNZB(context.Background(), http.DefaultClient, "http://127.0.0.1:1/1/download?apikey=sekrit&link=x"); err == nil ||
		strings.Contains(err.Error(), "sekrit") {
		t.Errorf("fetch error: %v", err)
	}
}

func TestSABTimeLeft(t *testing.T) {
	for in, want := range map[string]time.Duration{"0:16:44": 16*time.Minute + 44*time.Second, "1:02:03:04": 26*time.Hour + 3*time.Minute + 4*time.Second, "": 0, "x": 0} {
		if got := sabTimeLeft(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}
