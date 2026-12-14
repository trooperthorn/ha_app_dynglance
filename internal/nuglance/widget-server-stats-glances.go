package nuglance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/trooperthorn/ha_app_nuglance/pkg/sysinfo"
)

var errGlancesNotFound = errors.New("not found")

// fetchGlancesInfo reads a Glances server's REST API. It tries API version 5 first and
// falls back to 4, remembering the one that answered.
func fetchGlancesInfo(infoReq *serverStatsRequest) (*sysinfo.SystemInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(infoReq.Timeout))
	defer cancel()

	if infoReq.glancesAPI == "" {
		for _, version := range []string{"5", "4"} {
			_, err := glancesGet(ctx, infoReq, version, "system")
			if errors.Is(err, errGlancesNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			infoReq.glancesAPI = version
			break
		}
		if infoReq.glancesAPI == "" {
			return nil, fmt.Errorf("no Glances API v5 or v4 at %s", infoReq.URL)
		}
	}

	plugins := make(map[string]json.RawMessage, len(sysinfo.GlancesPlugins))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for _, plugin := range sysinfo.GlancesPlugins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, err := glancesGet(ctx, infoReq, infoReq.glancesAPI, plugin)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				plugins[plugin] = body
			case errors.Is(err, errGlancesNotFound):
				// A disabled plugin; its part of the widget stays empty.
			case firstErr == nil:
				firstErr = err
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		// Version cached from a server that was replaced: detect again next time.
		infoReq.glancesAPI = ""
		return nil, firstErr
	}

	info, errs := sysinfo.ParseGlances(plugins, infoReq.SystemInfoRequest)
	for i := range errs {
		slog.Warn("Parsing Glances answer: " + errs[i].Error())
	}
	return info, nil
}

func glancesGet(ctx context.Context, infoReq *serverStatsRequest, version, plugin string) (json.RawMessage, error) {
	request, err := http.NewRequestWithContext(ctx, "GET", infoReq.URL+"/api/"+version+"/"+plugin, nil)
	if err != nil {
		return nil, err
	}
	setRequestHeaders(request, infoReq.Headers)
	if infoReq.Password != "" {
		request.SetBasicAuth(infoReq.Username, infoReq.Password)
	} else if infoReq.Token != "" {
		request.Header.Set("Authorization", "Bearer "+infoReq.Token)
	}

	response, err := clientForHeaders(defaultHTTPClient, infoReq.Headers).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusNotFound {
		return nil, errGlancesNotFound
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code %d from %s", response.StatusCode, infoReq.URL)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	return body, nil
}
