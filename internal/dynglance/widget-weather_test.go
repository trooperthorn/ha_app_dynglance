package dynglance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Sends every request from defaultHTTPClient to a test server, so the
// hard-coded Open-Meteo hosts can be served locally.
type rewriteToServerTransport struct {
	target *url.URL
}

func (rt rewriteToServerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme = rt.target.Scheme
	r2.URL.Host = rt.target.Host
	r2.Host = rt.target.Host
	return http.DefaultTransport.RoundTrip(r2)
}

func useTestServerForDefaultHTTPClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	target, _ := url.Parse(server.URL)
	previous := defaultHTTPClient
	defaultHTTPClient = &http.Client{Transport: rewriteToServerTransport{target: target}, Timeout: 5 * time.Second}
	t.Cleanup(func() { defaultHTTPClient = previous })
}

func testForecastJSON(timezone string) string {
	hourly := strings.TrimSuffix(strings.Repeat("3.0,", 24), ",")
	precipitation := strings.TrimSuffix(strings.Repeat("0,", 24), ",")
	return `{"timezone":"` + timezone + `",` +
		`"daily":{"sunrise":[1765609200],"sunset":[1765641600]},` +
		`"hourly":{"temperature_2m":[` + hourly + `],"precipitation_probability":[` + precipitation + `]},` +
		`"current":{"temperature_2m":4.6,"apparent_temperature":-1.9,"weather_code":3}}`
}

func TestWeatherRoundsCurrentTemperatures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(testForecastJSON("UTC")))
	}))
	defer server.Close()
	useTestServerForDefaultHTTPClient(t, server)

	place := &openMeteoPlaceResponseJson{Name: "Round", Latitude: 1, Longitude: 2, Timezone: "UTC", location: time.UTC}
	weather, err := fetchWeatherForOpenMeteoPlace(context.Background(), place, "metric")
	if err != nil {
		t.Fatalf("fetching weather: %v", err)
	}

	if weather.Temperature != 5 {
		t.Errorf("current temperature 4.6 shown as %d, want 5", weather.Temperature)
	}
	if weather.ApparentTemperature != -2 {
		t.Errorf("feels-like temperature -1.9 shown as %d, want -2", weather.ApparentTemperature)
	}
	if got := weather.Columns[weather.CurrentColumn].Temperature; got != 5 {
		t.Errorf("current column shows %d, want 5", got)
	}
}

func TestParseWeatherCoordinates(t *testing.T) {
	tests := []struct {
		location string
		isCoords bool
		wantErr  bool
		lat, lon float64
	}{
		{"52.37,4.89", true, false, 52.37, 4.89},
		{" -33.8688 , 151.2093 ", true, false, -33.8688, 151.2093},
		{"+40,-74", true, false, 40, -74},
		{"London, UK", false, false, 0, 0},
		{"Portland, Oregon, US", false, false, 0, 0},
		{"52.37", false, false, 0, 0},
		{"1e3,2", false, false, 0, 0},
		{"91,0", true, true, 0, 0},
		{"0,-180.5", true, true, 0, 0},
	}

	for _, tt := range tests {
		place, err := parseWeatherCoordinates(tt.location)
		if tt.wantErr {
			if err == nil {
				t.Errorf("%q: expected a range error", tt.location)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", tt.location, err)
			continue
		}
		if (place != nil) != tt.isCoords {
			t.Errorf("%q: coordinates detected = %v, want %v", tt.location, place != nil, tt.isCoords)
			continue
		}
		if place != nil && (place.Latitude != tt.lat || place.Longitude != tt.lon) {
			t.Errorf("%q: got %v,%v", tt.location, place.Latitude, place.Longitude)
		}
	}
}

func TestWeatherFromCoordinatesSkipsGeocoding(t *testing.T) {
	var forecastQuery url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/forecast":
			forecastQuery = r.URL.Query()
			w.Write([]byte(testForecastJSON("Europe/Amsterdam")))
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useTestServerForDefaultHTTPClient(t, server)

	widget := &weatherWidget{Location: "52.37, 4.89"}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	widget.update(context.Background())

	if widget.Error != nil {
		t.Fatalf("update: %v", widget.Error)
	}
	if forecastQuery.Get("latitude") != "52.370000" || forecastQuery.Get("longitude") != "4.890000" {
		t.Errorf("forecast asked for %s,%s", forecastQuery.Get("latitude"), forecastQuery.Get("longitude"))
	}
	if forecastQuery.Get("timezone") != "auto" {
		t.Errorf("forecast timezone = %q, want auto", forecastQuery.Get("timezone"))
	}
	if widget.Place.location == nil || widget.Place.location.String() != "Europe/Amsterdam" {
		t.Errorf("place time zone not taken from the forecast: %v", widget.Place.location)
	}
	if widget.Weather == nil || widget.Weather.Temperature != 5 {
		t.Errorf("weather not filled in: %+v", widget.Weather)
	}

	html := string(widget.Render())
	if !strings.Contains(html, ">52.37, 4.89</div>") {
		t.Errorf("location line missing or has stray commas:\n%s", html)
	}
}

func TestWeatherLocationLineKeepsCountry(t *testing.T) {
	widget := &weatherWidget{Location: "Paris", ShowAreaName: true}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	widget.Place = &openMeteoPlaceResponseJson{Name: "Paris", Area: "Ile-de-France", Country: "France"}
	widget.Weather = &weather{}
	widget.withError(nil)

	html := string(widget.Render())
	if !strings.Contains(html, ">Paris, Ile-de-France, France</div>") {
		t.Errorf("location line changed:\n%s", html)
	}
}

func homeAssistantTestServer(t *testing.T, configCalls *int, configBody string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			*configCalls++
			if r.Header.Get("Authorization") != "Bearer test-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Write([]byte(configBody))
		case "/v1/forecast":
			w.Write([]byte(testForecastJSON("America/Chicago")))
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func TestWeatherFromHomeAssistantConfig(t *testing.T) {
	t.Setenv("HA_TOKEN", "test-token")
	configCalls := 0
	server := homeAssistantTestServer(t, &configCalls, `{"location_name":"Lake House","latitude":44.5,"longitude":-89.25,"time_zone":"America/Chicago"}`)
	defer server.Close()
	useTestServerForDefaultHTTPClient(t, server)

	widget := &weatherWidget{Location: "home-assistant", HAURL: server.URL + "/"}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	widget.update(context.Background())
	widget.update(context.Background())

	if widget.Error != nil {
		t.Fatalf("update: %v", widget.Error)
	}
	if configCalls != 1 {
		t.Errorf("Home Assistant config fetched %d times, want 1 (cached)", configCalls)
	}
	if widget.Place.Name != "Lake House" || widget.Place.Latitude != 44.5 || widget.Place.Longitude != -89.25 {
		t.Errorf("place = %+v", widget.Place)
	}
	if widget.Weather == nil {
		t.Fatal("weather not filled in")
	}
}

func TestWeatherHomeAssistantDefaultURL(t *testing.T) {
	widget := &weatherWidget{Location: "home-assistant"}
	if err := widget.initialize(); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if widget.HAURL != "http://homeassistant:8123" {
		t.Errorf("default ha-url = %q", widget.HAURL)
	}

	for _, bad := range []string{"homeassistant:8123", "ftp://homeassistant", "http://"} {
		widget := &weatherWidget{Location: "home-assistant", HAURL: bad}
		if err := widget.initialize(); err == nil {
			t.Errorf("ha-url %q accepted", bad)
		}
	}
}

func TestWeatherHomeAssistantErrors(t *testing.T) {
	tests := []struct {
		name, token, body, wantErr string
	}{
		{"missing token", "", `{}`, "HA_TOKEN"},
		{"rejected token", "wrong-token", `{}`, "401"},
		{"bad coordinates", "test-token", `{"location_name":"Home","latitude":95,"longitude":0}`, "latitude"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HA_TOKEN", tt.token)
			configCalls := 0
			server := homeAssistantTestServer(t, &configCalls, tt.body)
			defer server.Close()
			useTestServerForDefaultHTTPClient(t, server)

			widget := &weatherWidget{Location: "home-assistant", HAURL: server.URL}
			if err := widget.initialize(); err != nil {
				t.Fatalf("initialize: %v", err)
			}
			widget.update(context.Background())

			if widget.Error == nil || !strings.Contains(widget.Error.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to mention %q", widget.Error, tt.wantErr)
			}
			if widget.Place != nil {
				t.Errorf("failed lookup was cached: %+v", widget.Place)
			}
			if tt.token == "" && configCalls != 0 {
				t.Errorf("requested Home Assistant without a token")
			}
		})
	}
}
