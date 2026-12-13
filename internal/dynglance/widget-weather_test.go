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
