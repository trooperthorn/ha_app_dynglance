package dynglance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newUsenetTestWidget(t *testing.T, hosts ...TorrentingHostConfig) *torrentingWidget {
	t.Helper()
	widget := &torrentingWidget{Hosts: hosts}
	if err := widget.initialize(); err != nil {
		t.Fatal(err)
	}
	return widget
}

func TestTorrentingReadsSABnzbdQueue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/sab/api" || q.Get("mode") != "queue" || q.Get("output") != "json" {
			http.NotFound(w, r)
			return
		}
		if q.Get("apikey") != "sab-key" {
			w.Write([]byte("error: API Key Incorrect\n"))
			return
		}
		w.Write([]byte(`{"queue":{"status":"Downloading","slots":[
			{"filename":"Show.S01E01","percentage":"25","mb":"1024.00","mbleft":"768.00","status":"Downloading","timeleft":"0:16:44"},
			{"filename":"Movie","percentage":"0","mb":"2048.00","mbleft":"2048.00","status":"Paused","timeleft":"0:00:00"},
			{"filename":"Album","percentage":"0","mb":"100.00","mbleft":"100.00","status":"Queued","timeleft":"1:02:03:04"}]}}`))
	}))
	defer server.Close()

	widget := newUsenetTestWidget(t, TorrentingHostConfig{URL: server.URL + "/sab/", Client: "SABnzbd", Password: "sab-key"})
	jobs, err := widget.fetchFromHost(context.Background(), &widget.Hosts[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d, want 3", len(jobs))
	}
	show := jobs[0]
	if show.Name != "Show.S01E01" || !show.IsActive || show.Icon != "↓" || show.ProgressWidth != "25.0%" {
		t.Errorf("show = %+v", show)
	}
	if show.FmtProgress != "256.00 MB / 1.00 GB" && show.FmtProgress != "0.25 GB / 1.00 GB" {
		t.Errorf("show progress = %q", show.FmtProgress)
	}
	if show.FmtETA != "16m" {
		t.Errorf("show eta = %q, want 16m", show.FmtETA)
	}
	if jobs[1].Icon != "❚❚" || jobs[1].IsActive {
		t.Errorf("paused = %+v", jobs[1])
	}
	if jobs[2].Icon != "…" || jobs[2].FmtETA != "26h 3m" {
		t.Errorf("queued = icon %q eta %q, want … and 26h 3m", jobs[2].Icon, jobs[2].FmtETA)
	}

	widget.Hosts[0].Password = "wrong"
	if _, err := widget.fetchFromHost(context.Background(), &widget.Hosts[0]); err == nil || !strings.Contains(err.Error(), "API Key Incorrect") {
		t.Errorf("bad key error = %v", err)
	}
}

func TestTorrentingReadsNZBGetGroups(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if r.URL.Path != "/jsonrpc" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if !ok || user != "nzbget" || pass != "tegbzn6789" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			Method string `json:"method"`
			Params []int  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "listgroups" || len(req.Params) != 1 || req.Params[0] != 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Write([]byte(`{"result":[
			{"NZBName":"Show.S01E02","Status":"DOWNLOADING","FileSizeLo":1073741824,"FileSizeHi":0,"RemainingSizeLo":805306368,"RemainingSizeHi":0,"FileSizeMB":1024,"RemainingSizeMB":768},
			{"NZBName":"Big","Status":"QUEUED","FileSizeLo":0,"FileSizeHi":2,"RemainingSizeLo":0,"RemainingSizeHi":2,"FileSizeMB":8192,"RemainingSizeMB":8192},
			{"NZBName":"Done","Status":"UNPACKING","FileSizeLo":1048576,"FileSizeHi":0,"RemainingSizeLo":0,"RemainingSizeHi":0,"FileSizeMB":1,"RemainingSizeMB":0}]}`))
	}))
	defer server.Close()

	widget := newUsenetTestWidget(t, TorrentingHostConfig{URL: server.URL, Client: "nzbget", Username: "nzbget", Password: "tegbzn6789"})
	jobs, err := widget.fetchFromHost(context.Background(), &widget.Hosts[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 3 {
		t.Fatalf("jobs = %d, want 3", len(jobs))
	}
	if jobs[0].Name != "Show.S01E02" || !jobs[0].IsActive || jobs[0].ProgressWidth != "25.0%" || jobs[0].FmtETA != "" {
		t.Errorf("downloading = %+v", jobs[0])
	}
	if jobs[1].Size != 8<<30 || jobs[1].Icon != "…" {
		t.Errorf("queued = size %d icon %q, want 8 GiB from the Hi field and …", jobs[1].Size, jobs[1].Icon)
	}
	if jobs[2].Icon != "⟳" || jobs[2].IsCompleted {
		t.Errorf("unpacking = %+v, want ⟳ and not completed until it leaves the queue", jobs[2])
	}

	widget.Hosts[0].Password = "wrong"
	if _, err := widget.fetchFromHost(context.Background(), &widget.Hosts[0]); err == nil {
		t.Error("wrong password gave no error")
	}
}

func TestTorrentingUsenetHostRules(t *testing.T) {
	cases := map[string]func() TorrentingHostConfig{
		"nzbget without username": func() TorrentingHostConfig {
			return TorrentingHostConfig{URL: "http://x", Client: "nzbget", Password: "p"}
		},
		"sabnzbd without api key": func() TorrentingHostConfig { return TorrentingHostConfig{URL: "http://x", Client: "sabnzbd"} },
	}
	for name, host := range cases {
		widget := &torrentingWidget{Hosts: []TorrentingHostConfig{host()}}
		if err := widget.initialize(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
