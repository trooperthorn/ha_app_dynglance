package dynglance

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	stdhtml "html"
	"html/template"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var imgSrcPattern = regexp.MustCompile(`(?i)<img([^>]*)\ssrc="([^"]*)"([^>]*)>`)

// Only semicolon-terminated references are decoded. Browsers leave a bare "&timestamp=" alone
// inside attributes, while html.UnescapeString would turn its "&times" into a multiplication sign.
var charRefPattern = regexp.MustCompile(`&(#[0-9]+|#[xX][0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]*);`)

func rewriteImgSrcs(ctx context.Context, html template.HTML, providers *widgetProviders, configuredURLs ...string) template.HTML {
	if providers == nil {
		return html
	}
	result := imgSrcPattern.ReplaceAllStringFunc(string(html), func(match string) string {
		parts := imgSrcPattern.FindStringSubmatch(match)
		if len(parts) < 4 {
			return match
		}
		originalSrc := charRefPattern.ReplaceAllStringFunc(parts[2], stdhtml.UnescapeString)
		newSrc := providers.SecureImageURL(ctx, originalSrc, false, configuredURLs...)
		if newSrc == originalSrc {
			return match
		}
		fallback := ` data-fallback-src="` + template.HTMLEscapeString(originalSrc) + `"`
		return "<img" + parts[1] + ` src="` + newSrc + `"` + parts[3] + fallback + ">"
	})
	return template.HTML(result) // #nosec G203 -- rewriting img src in already-rendered widget HTML, not new external input
}

var (
	errNoContent      = errors.New("failed to retrieve any content")
	errPartialContent = errors.New("failed to retrieve some of the content")
)

const defaultClientTimeout = 5 * time.Second

// Upstreams are not trusted to stop sending, so every buffered response body is bounded.
const maxResponseBytes = 16 << 20

var errResponseTooLarge = errors.New("response exceeds the maximum size of 16MB")

// Jellyfin/Emby 12+ rejects the legacy ?api_key= query param; use the header instead.
// Emby also gets X-Emby-Token in case it does not read the MediaBrowser Authorization header.
func setJellyfinEmbyAuth(req *http.Request, serverType string, token string) {
	req.Header.Set("Authorization", fmt.Sprintf(`MediaBrowser Token="%s"`, token))
	if serverType == "emby" {
		req.Header.Set("X-Emby-Token", token)
	}
}

func readLimited(body io.Reader) ([]byte, error) {
	contents, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}

	if len(contents) > maxResponseBytes {
		return nil, errResponseTooLarge
	}

	return contents, nil
}

// Remote feeds pick their own link schemes and templates render links through safeURL, so anything but http(s) is dropped.
func httpURLOrEmpty(rawURL string) string {
	if parsed, err := url.Parse(rawURL); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		return rawURL
	}
	return ""
}

// Keeps relative paths and app schemes, trimming like browsers do so " javascript:" can't sneak past.
func linkURLOrEmpty(rawURL string) string {
	parsed, err := url.Parse(strings.TrimFunc(rawURL, func(r rune) bool { return r <= ' ' }))
	if err != nil {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "javascript", "data", "vbscript":
		return ""
	}
	return rawURL
}

var defaultHTTPClient = &http.Client{
	Transport: &http.Transport{
		MaxIdleConnsPerHost: 10,
		Proxy:               http.ProxyFromEnvironment,
	},
	Timeout: defaultClientTimeout,
}

// defaultInsecureHTTPClient backs widget requests with allow-insecure opted
// in per-request (see CustomAPIRequest.AllowInsecure), for self-signed
// internal HTTPS endpoints; see SECURITY.md.
var defaultInsecureHTTPClient = &http.Client{
	Timeout: defaultClientTimeout,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- opt-in per request, not a default
		Proxy:           http.ProxyFromEnvironment,
	},
}

// Re-checks every hop so a public host cannot redirect the fetch to a private address.
func checkPublicRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}

	return validatePublicFetchURL(req.URL.String())
}

type requestDoer interface {
	Do(*http.Request) (*http.Response, error)
}

var dynglanceUserAgentString = "DynGlance/" + resolveVersion() + " +https://github.com/trooperthorn/ha_app_dynglance"
var userAgentPersistentVersion atomic.Int32

func getBrowserUserAgentHeader() string {
	if rand.IntN(2000) == 0 { // #nosec G404 -- cosmetic User-Agent rotation, not security-sensitive
		userAgentPersistentVersion.Store(rand.Int32N(5)) // #nosec G404
	}

	version := strconv.Itoa(148 + int(userAgentPersistentVersion.Load()))
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:" + version + ".0) Gecko/20100101 Firefox/" + version + ".0"
}

func setBrowserUserAgentHeader(request *http.Request) {
	request.Header.Set("User-Agent", getBrowserUserAgentHeader())
}

// fetchRequestBody fetches a request body, sharing the result with other
// widgets when the request is a cacheable GET, otherwise issuing it directly.
func fetchRequestBody(client requestDoer, request *http.Request) (int, []byte, error) {
	if request.Method == "" || request.Method == http.MethodGet {
		status, _, body, err := globalSharedFetcher.do(client, request, sharedFetchMaxAgeForRequest(request))
		return status, body, err
	}

	status, _, body, err := doRequestReadAll(client, request)
	return status, body, err
}

func decodeJsonFromRequest[T any](client requestDoer, request *http.Request) (T, error) {
	var result T

	status, body, err := fetchRequestBody(client, request)
	if err != nil {
		return result, err
	}

	if status != http.StatusOK {
		truncatedBody, _ := limitStringLength(string(body), 256)

		return result, fmt.Errorf(
			"unexpected status code %d from %s, response: %s",
			status,
			request.URL,
			truncatedBody,
		)
	}

	err = json.Unmarshal(body, &result)
	if err != nil {
		return result, err
	}

	return result, nil
}

func decodeJsonFromRequestTask[T any](client requestDoer) func(*http.Request) (T, error) {
	return func(request *http.Request) (T, error) {
		return decodeJsonFromRequest[T](client, request)
	}
}

func decodeXmlFromRequest[T any](client requestDoer, request *http.Request) (T, error) {
	var result T

	status, body, err := fetchRequestBody(client, request)
	if err != nil {
		return result, err
	}

	if status != http.StatusOK {
		truncatedBody, _ := limitStringLength(string(body), 256)

		return result, fmt.Errorf(
			"unexpected status code %d for %s, response: %s",
			status,
			request.URL,
			truncatedBody,
		)
	}

	err = xml.Unmarshal(body, &result) // #nosec G709 -- decoding operator-configured feed URLs (RSS/Atom); encoding/xml does not resolve external entities/DTDs
	if err != nil {
		return result, err
	}

	return result, nil
}

func decodeXmlFromRequestTask[T any](client requestDoer) func(*http.Request) (T, error) {
	return func(request *http.Request) (T, error) {
		return decodeXmlFromRequest[T](client, request)
	}
}

type workerPoolTask[I any, O any] struct {
	index  int
	input  I
	output O
	err    error
}

type workerPoolJob[I any, O any] struct {
	data    []I
	workers int
	task    func(I) (O, error)
	ctx     context.Context
}

const defaultNumWorkers = 10

func (job *workerPoolJob[I, O]) withWorkers(workers int) *workerPoolJob[I, O] {
	if workers == 0 {
		job.workers = defaultNumWorkers
	} else {
		job.workers = min(workers, len(job.data))
	}

	return job
}

func newJob[I any, O any](task func(I) (O, error), data []I) *workerPoolJob[I, O] {
	return &workerPoolJob[I, O]{
		workers: defaultNumWorkers,
		task:    task,
		data:    data,
		ctx:     context.Background(),
	}
}

func workerPoolDo[I any, O any](job *workerPoolJob[I, O]) ([]O, []error, error) {
	results := make([]O, len(job.data))
	errs := make([]error, len(job.data))

	if len(job.data) == 0 {
		return results, errs, nil
	}

	if len(job.data) == 1 {
		results[0], errs[0] = job.task(job.data[0])
		return results, errs, nil
	}

	tasksQueue := make(chan *workerPoolTask[I, O])
	resultsQueue := make(chan *workerPoolTask[I, O])

	var wg sync.WaitGroup

	for range job.workers {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for t := range tasksQueue {
				t.output, t.err = job.task(t.input)
				resultsQueue <- t
			}
		}()
	}

	var err error

	go func() {
	loop:
		for i := range job.data {
			select {
			default:
				tasksQueue <- &workerPoolTask[I, O]{
					index: i,
					input: job.data[i],
				}
			case <-job.ctx.Done():
				err = job.ctx.Err()
				break loop
			}
		}

		close(tasksQueue)
		wg.Wait()
		close(resultsQueue)
	}()

	for task := range resultsQueue {
		errs[task.index] = task.err
		results[task.index] = task.output
	}

	return results, errs, err
}
