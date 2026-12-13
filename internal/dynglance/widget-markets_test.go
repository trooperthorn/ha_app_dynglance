package dynglance

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type marketsRoundTripper func(*http.Request) (*http.Response, error)

func (f marketsRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMarketCurrencySymbolIsCaseSensitive(t *testing.T) {
	cases := map[string]string{
		"USD": "$",
		"GBP": "£",
		// Yahoo reports London listings in pence as GBp; showing £ would overstate the price 100 times.
		"GBp": "GBp",
		"ZAc": "ZAc",
		"MXN": "MXN",
	}

	for code, want := range cases {
		t.Run(code, func(t *testing.T) {
			client := &http.Client{Transport: marketsRoundTripper(func(r *http.Request) (*http.Response, error) {
				body := `{"chart":{"result":[{"meta":{"currency":"` + code + `","regularMarketPrice":100},"indicators":{"quote":[{"close":[99,100]}]}}]}}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}

			markets, err := fetchMarketsDataFromYahoo([]marketRequest{{Symbol: "TEST"}}, client)
			if err != nil {
				t.Fatalf("fetch: %v", err)
			}
			if got := markets[0].Currency; got != want {
				t.Fatalf("currency for %q = %q, want %q", code, got, want)
			}
		})
	}
}
