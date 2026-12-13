package dynglance

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var allowedMonitorMethods = []string{http.MethodGet, http.MethodHead, http.MethodOptions}

var (
	monitorWidgetTemplate        = mustParseTemplate("monitor.html", "widget-base.html")
	monitorWidgetCompactTemplate = mustParseTemplate("monitor-compact.html", "widget-base.html")
)

type monitorWidget struct {
	widgetBase `yaml:",inline"`
	Frameless  bool `yaml:"frameless"`
	Sites      []struct {
		*SiteStatusRequest `yaml:",inline"`
		Status             *siteStatus     `yaml:"-"`
		URL                string          `yaml:"-"`
		ErrorURL           string          `yaml:"error-url"`
		Title              string          `yaml:"title"`
		Description        string          `yaml:"description"`
		Icon               customIconField `yaml:"icon"`
		SameTab            bool            `yaml:"same-tab"`
		StatusText         string          `yaml:"-"`
		StatusLabel        string          `yaml:"-"`
		StatusStyle        string          `yaml:"-"`
		AltStatusCodes     []int           `yaml:"alt-status-codes"`
	} `yaml:"sites"`
	Style           string `yaml:"style"`
	ShowFailingOnly bool   `yaml:"show-failing-only"`
	HasFailing      bool   `yaml:"-"`
}

func (widget *monitorWidget) initialize() error {
	widget.withTitle("Monitor").withCacheDuration(2 * time.Minute)

	if widget.UpdateInterval == nil {
		interval := updateIntervalField(2 * time.Minute)
		widget.UpdateInterval = &interval
	}

	if *widget.UpdateInterval <= 0 {
		return errors.New("update-interval must be greater than 0")
	}

	for i := range widget.Sites {
		req := widget.Sites[i].SiteStatusRequest
		// A site without url or check-url used to pass here and crash on the first fetch.
		if req == nil || req.statusURL() == "" {
			return fmt.Errorf("site %q: url is required", widget.Sites[i].Title)
		}
		if isTCPURL(req.statusURL()) {
			if _, err := tcpCheckAddress(req.statusURL()); err != nil {
				return fmt.Errorf("site %q: %w", widget.Sites[i].Title, err)
			}
		}
		if req.Method == "" {
			continue
		}
		method := strings.ToUpper(req.Method)
		if !slices.Contains(allowedMonitorMethods, method) {
			return fmt.Errorf("site %q: invalid method %q, must be one of %v", widget.Sites[i].Title, req.Method, allowedMonitorMethods)
		}
		req.Method = method
	}

	return nil
}

func (widget *monitorWidget) setProviders(providers *widgetProviders) {
	widget.widgetBase.setProviders(providers)

	if widget.Providers == nil {
		return
	}

	for i := range widget.Sites {
		widget.Sites[i].Icon.prepare(widget.Providers)
	}
}

func (widget *monitorWidget) update(ctx context.Context) {
	requests := make([]*SiteStatusRequest, len(widget.Sites))

	for i := range widget.Sites {
		requests[i] = widget.Sites[i].SiteStatusRequest
	}

	statuses, err := fetchStatusForSites(requests)

	if !widget.canContinueUpdateAfterHandlingErr(err) {
		return
	}

	widget.HasFailing = false

	for i := range widget.Sites {
		site := &widget.Sites[i]
		status := &statuses[i]
		site.Status = status

		if !slices.Contains(site.AltStatusCodes, status.Code) && (status.Code >= 400 || status.Error != nil) {
			widget.HasFailing = true
		}

		if status.Error != nil && site.ErrorURL != "" {
			site.URL = site.ErrorURL
		} else if isTCPURL(site.DefaultURL) {
			site.URL = ""
		} else {
			site.URL = site.DefaultURL
		}

		if isTCPURL(site.statusURL()) {
			site.StatusStyle = "ok"
			site.StatusLabel = "Open"
			if status.Error != nil {
				widget.HasFailing = true
				site.StatusStyle = "error"
				site.StatusLabel = monitorStatusLabel(status, "", nil)
			}
			site.StatusText = site.StatusLabel
			continue
		}

		site.StatusText = statusCodeToText(status.Code, site.AltStatusCodes)
		site.StatusLabel = monitorStatusLabel(status, site.StatusText, site.AltStatusCodes)
		site.StatusStyle = statusCodeToStyle(status.Code, site.AltStatusCodes)
	}
}

func (widget *monitorWidget) Render() template.HTML {
	if widget.Style == "compact" {
		return widget.renderTemplate(widget, monitorWidgetCompactTemplate)
	}

	return widget.renderTemplate(widget, monitorWidgetTemplate)
}

func statusCodeToText(status int, altStatusCodes []int) string {
	if status == 200 || slices.Contains(altStatusCodes, status) {
		return "OK"
	}
	if status == 404 {
		return "Not Found"
	}
	if status == 403 {
		return "Forbidden"
	}
	if status == 401 {
		return "Unauthorized"
	}
	if status >= 500 {
		return "Server Error"
	}
	if status >= 400 {
		return "Client Error"
	}

	return strconv.Itoa(status)
}

func statusCodeToStyle(status int, altStatusCodes []int) string {
	if status == 200 || slices.Contains(altStatusCodes, status) {
		return "ok"
	}

	return "error"
}

func monitorStatusLabel(status *siteStatus, statusText string, altStatusCodes []int) string {
	if status.Error != nil {
		if status.TimedOut {
			return "Timed Out"
		}

		return "ERROR"
	}

	if status.Code == 200 || slices.Contains(altStatusCodes, status.Code) {
		return strconv.Itoa(status.Code) + " OK"
	}

	return strconv.Itoa(status.Code) + " " + statusText
}

type SiteStatusRequest struct {
	DefaultURL    string            `yaml:"url"`
	CheckURL      string            `yaml:"check-url"`
	Method        string            `yaml:"method"`
	AllowInsecure bool              `yaml:"allow-insecure"`
	Timeout       durationField     `yaml:"timeout"`
	Headers       map[string]string `yaml:"headers"`
	BasicAuth     struct {
		Username string `yaml:"username"`
		Password string `yaml:"password"`
	} `yaml:"basic-auth"`
}

type siteStatus struct {
	Code         int
	TimedOut     bool
	ResponseTime time.Duration
	Error        error
}

func (statusRequest *SiteStatusRequest) statusURL() string {
	if statusRequest.CheckURL != "" {
		return statusRequest.CheckURL
	}

	return statusRequest.DefaultURL
}

func isTCPURL(rawURL string) bool {
	return len(rawURL) >= 6 && strings.EqualFold(rawURL[:6], "tcp://")
}

func tcpCheckAddress(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}

	port, _ := strconv.Atoi(u.Port())
	if u.Hostname() == "" || port < 1 || port > 65535 {
		return "", fmt.Errorf("tcp url %q must be tcp://host:port", rawURL)
	}

	return u.Host, nil
}

func fetchTCPStatus(ctx context.Context, rawURL string) siteStatus {
	address, err := tcpCheckAddress(rawURL)
	if err != nil {
		return siteStatus{Error: err}
	}

	var dialer net.Dialer
	dialedAt := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", address)
	status := siteStatus{ResponseTime: time.Since(dialedAt)}

	if err != nil {
		status.TimedOut = errors.Is(err, context.DeadlineExceeded)
		status.Error = err
		return status
	}

	_ = conn.Close()
	return status
}

// Go sends request.Host, not a Host entry in request.Header.
func setRequestHeaders(request *http.Request, headers map[string]string) {
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			request.Host = value
		} else {
			request.Header.Set(key, value)
		}
	}
}

// Go's client forwards custom headers on a cross-host redirect and drops only
// its own credential headers, so configured headers would leak to the new host.
func clientForHeaders(client *http.Client, headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return client
	}

	withHeaders := *client
	withHeaders.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if request.URL.Host != via[0].URL.Host {
			for key := range headers {
				request.Header.Del(key)
			}
		}
		return nil
	}

	return &withHeaders
}

func fetchSiteStatusTask(statusRequest *SiteStatusRequest) (siteStatus, error) {
	var url string
	if statusRequest.CheckURL != "" {
		url = statusRequest.CheckURL
	} else {
		url = statusRequest.DefaultURL
	}

	timeout := ternary(statusRequest.Timeout > 0, time.Duration(statusRequest.Timeout), 3*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if isTCPURL(url) {
		return fetchTCPStatus(ctx, url), nil
	}

	method := statusRequest.Method
	if method == "" {
		method = http.MethodGet
	}

	request, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return siteStatus{
			Error: err,
		}, nil
	}

	setRequestHeaders(request, statusRequest.Headers)

	if statusRequest.BasicAuth.Username != "" || statusRequest.BasicAuth.Password != "" {
		request.SetBasicAuth(statusRequest.BasicAuth.Username, statusRequest.BasicAuth.Password)
	}

	requestSentAt := time.Now()
	var response *http.Response

	if !statusRequest.AllowInsecure {
		response, err = clientForHeaders(defaultHTTPClient, statusRequest.Headers).Do(request)
	} else {
		response, err = clientForHeaders(defaultInsecureHTTPClient, statusRequest.Headers).Do(request)
	}

	status := siteStatus{ResponseTime: time.Since(requestSentAt)}

	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			status.TimedOut = true
		}

		status.Error = err
		return status, nil
	}

	defer response.Body.Close()

	status.Code = response.StatusCode

	return status, nil
}

func fetchStatusForSites(requests []*SiteStatusRequest) ([]siteStatus, error) {
	job := newJob(fetchSiteStatusTask, requests).withWorkers(20)
	results, _, err := workerPoolDo(job)
	if err != nil {
		return nil, err
	}

	return results, nil
}
