package dynglance

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// Each ready-made page goes through the same check as a page built by hand. Pages that need a
// password or token are refused until it's filled in, with a message that says so.
func TestReadyPagesPassTheBuilderCheck(t *testing.T) {
	app, _ := newSettingsTestApp(t)

	w := httptest.NewRecorder()
	app.handleSettingsBuilderGet(w, httptest.NewRequest("GET", "/", nil), &settingsEditor{Name: "alice"})
	var loaded builderResponse
	if err := json.Unmarshal(w.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, ready := range loaded.ReadyPages {
		names = append(names, ready.Name)
		if ready.Description == "" {
			t.Errorf("%s has no description", ready.Name)
		}
	}
	if got := strings.Join(names, " "); got != "Apps Media Network" {
		t.Fatalf("ready pages: %s", got)
	}

	wantError := map[string]string{"Media": "is required"}
	for _, ready := range loaded.ReadyPages {
		call := callSettings(t, app.handleSettingsBuilderCheck, "POST", "/",
			builderSaveRequest{Pages: []builderPage{ready.Page}, BaseVersion: loaded.Version}, "")
		t.Logf("%s: %s", ready.Name, call.resp.Error)
		if want := wantError[ready.Name]; want == "" {
			if !call.resp.OK {
				t.Errorf("%s: %s", ready.Name, call.resp.Error)
			}
		} else if call.resp.OK || !strings.Contains(call.resp.Error, want) {
			t.Errorf("%s: ok %v, error %q; want it refused until filled in", ready.Name, call.resp.OK, call.resp.Error)
		}
	}
}
