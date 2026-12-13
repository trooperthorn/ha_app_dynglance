package dynglance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Usenet downloaders share the torrent list. Their jobs map onto four states, so the
// icons and sorting below don't need a case per client.
const (
	usenetDownloading = "nzb-downloading"
	usenetQueued      = "nzb-queued"
	usenetPaused      = "nzb-paused"
	usenetProcessing  = "nzb-processing" // repairing, unpacking, moving, running a script
)

type sabnzbdQueueJSON struct {
	Queue *struct {
		Slots []struct {
			Filename   string `json:"filename"`
			Percentage string `json:"percentage"`
			MB         string `json:"mb"`
			MBLeft     string `json:"mbleft"`
			Status     string `json:"status"`
			TimeLeft   string `json:"timeleft"`
		} `json:"slots"`
	} `json:"queue"`
	Error string `json:"error"`
}

// fetchFromSABnzbd reads the queue; the API key goes in the password option.
func (widget *torrentingWidget) fetchFromSABnzbd(ctx context.Context, host *TorrentingHostConfig) ([]torrentInfo, error) {
	query := url.Values{"mode": {"queue"}, "output": {"json"}, "apikey": {host.Password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(host.URL, "/")+"/api?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	body, err := usenetDo(host, req)
	if err != nil {
		return nil, err
	}
	// A missing or wrong key comes back as plain text, "error: API Key Incorrect".
	if text := strings.TrimSpace(string(body)); strings.HasPrefix(text, "error:") {
		return nil, fmt.Errorf("sabnzbd: %s", strings.TrimSpace(strings.TrimPrefix(text, "error:")))
	}
	var parsed sabnzbdQueueJSON
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("sabnzbd: unexpected answer: %w", err)
	}
	if parsed.Queue == nil {
		if parsed.Error != "" {
			return nil, fmt.Errorf("sabnzbd: %s", parsed.Error)
		}
		return nil, fmt.Errorf("sabnzbd: answer has no queue")
	}

	jobs := make([]torrentInfo, 0, len(parsed.Queue.Slots))
	for _, slot := range parsed.Queue.Slots {
		size := megabytesToBytes(slot.MB)
		left := megabytesToBytes(slot.MBLeft)
		state := usenetQueued
		switch slot.Status {
		case "Downloading":
			state = usenetDownloading
		case "Paused":
			state = usenetPaused
		}
		// Queued jobs carry SABnzbd's estimate until they finish; a paused job's 0:00:00 means nothing.
		eta := parseColonDuration(slot.TimeLeft)
		if state == usenetPaused {
			eta = -1
		}
		jobs = append(jobs, computeTorrentInfo(qbTorrentJSON{
			Name:       slot.Filename,
			State:      state,
			Progress:   usenetProgress(size, left),
			Downloaded: size - left,
			Size:       size,
			ETA:        eta,
		}))
	}
	return jobs, nil
}

type nzbgetGroupJSON struct {
	NZBName         string `json:"NZBName"`
	Status          string `json:"Status"`
	FileSizeLo      uint32 `json:"FileSizeLo"`
	FileSizeHi      uint32 `json:"FileSizeHi"`
	RemainingSizeLo uint32 `json:"RemainingSizeLo"`
	RemainingSizeHi uint32 `json:"RemainingSizeHi"`
}

// fetchFromNZBGet calls listgroups over JSON-RPC with basic auth.
func (widget *torrentingWidget) fetchFromNZBGet(ctx context.Context, host *TorrentingHostConfig) ([]torrentInfo, error) {
	// listgroups takes one positional parameter, NumberOfLogEntries, which must be 0.
	payload, _ := json.Marshal(map[string]any{"method": "listgroups", "params": []int{0}, "id": 1})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(host.URL, "/")+"/jsonrpc", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(host.Username, host.Password)
	body, err := usenetDo(host, req)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Result []nzbgetGroupJSON `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("nzbget: unexpected answer: %w", err)
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("nzbget: %s", parsed.Error.Message)
	}

	jobs := make([]torrentInfo, 0, len(parsed.Result))
	for _, group := range parsed.Result {
		size := int64(group.FileSizeHi)<<32 | int64(group.FileSizeLo)
		left := int64(group.RemainingSizeHi)<<32 | int64(group.RemainingSizeLo)
		state := usenetProcessing
		switch group.Status {
		case "DOWNLOADING":
			state = usenetDownloading
		case "QUEUED", "FETCHING":
			state = usenetQueued
		case "PAUSED":
			state = usenetPaused
		}
		progress := usenetProgress(size, left)
		if state == usenetProcessing && progress >= 1 {
			// Downloaded but still being repaired or unpacked: not done yet.
			progress = 0.999
		}
		job := computeTorrentInfo(qbTorrentJSON{
			Name:       group.NZBName,
			State:      state,
			Progress:   progress,
			Downloaded: size - left,
			Size:       size,
			ETA:        -1,
		})
		job.FmtETA = "" // listgroups gives no time left per job
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func usenetDo(host *TorrentingHostConfig, req *http.Request) ([]byte, error) {
	resp, err := host.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w: HTTP %d", errTorrentUnauthorized, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func megabytesToBytes(mb string) int64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(mb), 64)
	if err != nil || value < 0 {
		return 0
	}
	return int64(value * 1_048_576)
}

func usenetProgress(size, left int64) float64 {
	if size <= 0 {
		return 0
	}
	return float64(size-left) / float64(size)
}

// parseColonDuration reads SABnzbd's time left, h:mm:ss or d:hh:mm:ss, as seconds; -1 when it can't.
func parseColonDuration(value string) int64 {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) < 2 || len(parts) > 4 {
		return -1
	}
	units := []int64{1, 60, 3600, 86400}
	var total int64
	for i := range parts {
		n, err := strconv.ParseInt(parts[len(parts)-1-i], 10, 64)
		if err != nil || n < 0 {
			return -1
		}
		total += n * units[i]
	}
	return total
}
