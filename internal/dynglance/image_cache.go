package dynglance

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type imageCache struct {
	baseURL  string
	dir      string
	mu       sync.Mutex
	inFlight map[string]*cacheEntry
	fetch    func(ctx context.Context, rawURL string, allowInsecure bool, allowPrivate bool) (*http.Response, error)
}

type cacheEntry struct {
	done     chan struct{}
	filename string
	err      error
}

const (
	// A failed refetch keeps serving the old file.
	imageCacheMaxAge = REMOTE_IMAGE_CACHE_DURATION
	// Long enough that an image still on a dashboard is served, or returned to a widget, well within it.
	imageCacheMaxIdle       = 30 * 24 * time.Hour
	imageCacheSweepInterval = time.Hour
	imageCacheTempMaxAge    = time.Hour
)

// Shared across config reloads, which create a new cache on the same directory. Keyed by file path.
var imageCacheUsage = struct {
	sync.Mutex
	lastUsed map[string]time.Time
	// See withPinnedImages.
	pinned    map[string]bool
	lastSweep map[string]time.Time
}{
	lastUsed:  make(map[string]time.Time),
	pinned:    make(map[string]bool),
	lastSweep: make(map[string]time.Time),
}

var allowedImageExtensions = []string{
	".svg",
	".png",
	".jpg",
	".jpeg",
	".gif",
	".webp",
	".avif",
	".ico",
	".bmp",
	".img",
}

var contentTypeToExtension = map[string]string{
	"image/svg+xml":            ".svg",
	"image/png":                ".png",
	"image/jpeg":               ".jpg",
	"image/jpg":                ".jpg",
	"image/gif":                ".gif",
	"image/webp":               ".webp",
	"image/avif":               ".avif",
	"image/x-icon":             ".ico",
	"image/vnd.microsoft.icon": ".ico",
	"image/bmp":                ".bmp",
}

func newImageCache(baseURL string, dir string) *imageCache {
	return &imageCache{
		baseURL:  strings.TrimRight(baseURL, "/"),
		dir:      dir,
		inFlight: make(map[string]*cacheEntry),
		fetch:    fetchImage,
	}
}

// For icons, whose URLs the user wrote in the config or in a Docker label.
func (c *imageCache) CacheURL(ctx context.Context, rawURL string) (string, error) {
	return c.CacheURLWithClient(withPinnedImages(ctx), rawURL, false, true)
}

type pinnedImagesKey struct{}

// For images fetched only when the config loads, like icons and html widget images: idle time
// says nothing about whether they are still shown.
func withPinnedImages(ctx context.Context) context.Context {
	return context.WithValue(ctx, pinnedImagesKey{}, true)
}

// Only pass allowPrivate for a URL on a host the user configured, see onConfiguredHost.
func (c *imageCache) CacheURLWithClient(ctx context.Context, rawURL string, allowInsecure bool, allowPrivate bool) (string, error) {
	filename, err := c.cacheFile(ctx, rawURL, allowInsecure, allowPrivate)
	if filename == "" {
		return "", err
	}

	if ctx.Value(pinnedImagesKey{}) != nil {
		imageCacheUsage.Lock()
		imageCacheUsage.pinned[filepath.Join(c.dir, filename)] = true
		imageCacheUsage.Unlock()
	}

	return c.publicURL(filename), nil
}

// Public-only fetches get their own files and proxy entries, so they never reuse one fetched with private access.
func imageCacheKey(rawURL string, allowPrivate bool) string {
	return ternary(allowPrivate, rawURL, "public:"+rawURL)
}

func (c *imageCache) cacheFile(ctx context.Context, rawURL string, allowInsecure bool, allowPrivate bool) (string, error) {
	if c == nil || rawURL == "" {
		return "", nil
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", nil
	}

	key := imageCacheKey(rawURL, allowPrivate)
	hashHex := hashString(key)

	// Marked under the lock so a sweep cannot delete the file between finding and returning it.
	imageCacheUsage.Lock()
	existing, found := c.findExistingFile(hashHex, parsed.Path)
	if found {
		imageCacheUsage.lastUsed[filepath.Join(c.dir, existing)] = time.Now()
	}
	imageCacheUsage.Unlock()

	if found && !c.isStale(existing) {
		return existing, nil
	}

	c.mu.Lock()
	if entry, ok := c.inFlight[key]; ok {
		c.mu.Unlock()
		<-entry.done
		return entry.filename, entry.err
	}

	entry := &cacheEntry{done: make(chan struct{})}
	c.inFlight[key] = entry
	c.mu.Unlock()

	entry.filename, entry.err = c.downloadAndCacheWithClient(ctx, rawURL, hashHex, parsed.Path, allowInsecure, allowPrivate)
	if entry.err != nil && found {
		entry.filename, entry.err = existing, nil
	} else if entry.err == nil {
		c.markUsedAndSweep(entry.filename)
	}

	c.mu.Lock()
	delete(c.inFlight, key)
	c.mu.Unlock()
	close(entry.done)

	return entry.filename, entry.err
}

func (c *imageCache) isStale(filename string) bool {
	info, err := os.Stat(filepath.Join(c.dir, filename))
	return err != nil || time.Since(info.ModTime()) > imageCacheMaxAge
}

// Sweeps after a write, since only writes grow the cache.
func (c *imageCache) markUsedAndSweep(filename string) {
	imageCacheUsage.Lock()
	defer imageCacheUsage.Unlock()

	now := time.Now()
	imageCacheUsage.lastUsed[filepath.Join(c.dir, filename)] = now
	if now.Sub(imageCacheUsage.lastSweep[c.dir]) < imageCacheSweepInterval {
		return
	}
	imageCacheUsage.lastSweep[c.dir] = now

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		slog.Warn("Could not read image cache directory", "path", c.dir, "error", err)
		return
	}

	removed := 0
	for _, entry := range entries {
		ext := cacheFileExt(entry.Name())
		info, err := entry.Info()
		if ext == "" || err != nil || !info.Mode().IsRegular() {
			continue
		}

		path := filepath.Join(c.dir, entry.Name())
		lastUse := info.ModTime()
		if used := imageCacheUsage.lastUsed[path]; used.After(lastUse) {
			lastUse = used
		}

		maxIdle := ternary(ext == ".tmp", imageCacheTempMaxAge, imageCacheMaxIdle)
		if imageCacheUsage.pinned[path] || now.Sub(lastUse) <= maxIdle {
			continue
		}
		if os.Remove(path) == nil {
			delete(imageCacheUsage.lastUsed, path)
			removed++
		}
	}

	if removed > 0 {
		slog.Info("Removed unused files from the image cache", "files", removed)
	}
}

// Records each file served from /.cache/ as used, so images a dashboard still shows are kept.
func (c *imageCache) trackUse(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if ext := cacheFileExt(name); ext != "" && ext != ".tmp" {
			imageCacheUsage.Lock()
			if _, err := fs.Stat(os.DirFS(c.dir), name); err == nil {
				imageCacheUsage.lastUsed[filepath.Join(c.dir, name)] = time.Now()
			}
			imageCacheUsage.Unlock()
		}

		next.ServeHTTP(w, r)
	})
}

// Returns the extension of a file the cache wrote, or "" for anything else in the directory.
func cacheFileExt(name string) string {
	if len(name) <= 64 || strings.Trim(name[:64], "0123456789abcdef") != "" {
		return ""
	}
	if ext := name[64:]; ext == ".tmp" || slices.Contains(allowedImageExtensions, ext) {
		return ext
	}
	return ""
}

func (c *imageCache) findExistingFile(hashHex string, urlPath string) (string, bool) {
	if ext := extensionFromPath(urlPath); ext != "" {
		filename := hashHex + ext
		if fileExists(filepath.Join(c.dir, filename)) {
			return filename, true
		}
	}

	for _, ext := range allowedImageExtensions {
		filename := hashHex + ext
		if fileExists(filepath.Join(c.dir, filename)) {
			return filename, true
		}
	}

	return "", false
}

func (c *imageCache) downloadAndCacheWithClient(ctx context.Context, rawURL string, hashHex string, urlPath string, allowInsecure bool, allowPrivate bool) (string, error) {
	resp, err := c.fetch(ctx, rawURL, allowInsecure, allowPrivate)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected status code %d for %s", resp.StatusCode, rawURL)
	}

	declaredExt := extensionFromPath(urlPath)
	if declaredExt == "" {
		declaredExt = extensionFromContentType(resp.Header.Get("Content-Type"))
	}
	if declaredExt == "" {
		return "", fmt.Errorf("unsupported content type %q for %s", resp.Header.Get("Content-Type"), rawURL)
	}

	body := bufio.NewReaderSize(io.LimitReader(resp.Body, maxResponseBytes+1), imageSniffBytes)
	head, err := body.Peek(imageSniffBytes)
	if err != nil && err != io.EOF {
		return "", err
	}
	ext := extensionFromContentType(sniffImageType(head, declaredExt))
	if ext == "" {
		return "", fmt.Errorf("response body for %s is not an image", rawURL)
	}

	tmpPath := filepath.Join(c.dir, hashHex+".tmp")
	file, err := os.Create(tmpPath) // #nosec G304 -- hashHex is a hex-encoded sha256 sum, fixed charset, cannot traverse
	if err != nil {
		return "", err
	}

	written, copyErr := io.Copy(file, body)
	closeErr := file.Close()
	if copyErr == nil && written > maxResponseBytes {
		copyErr = errResponseTooLarge
	}
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}

	filename := hashHex + ext
	if err := os.Rename(tmpPath, filepath.Join(c.dir, filename)); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	// A refetch can change the type, which would leave the old file to be found first.
	for _, other := range allowedImageExtensions {
		if other != ext {
			_ = os.Remove(filepath.Join(c.dir, hashHex+other))
		}
	}

	return filename, nil
}

func (c *imageCache) publicURL(filename string) string {
	return appLocalURL(c.baseURL, "/.cache/"+filename)
}

func (c *imageCache) IsBuildingCache() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.inFlight) > 0
}

func extensionFromPath(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return ""
	}

	for _, allowed := range allowedImageExtensions {
		if ext == allowed {
			return allowed
		}
	}

	return ""
}

func extensionFromContentType(contentType string) string {
	contentType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return contentTypeToExtension[contentType]
}

// Enough to reach the root element of SVGs that open with a long comment or doctype.
const imageSniffBytes = 8 << 10

// Returns the type the bytes really have, or "" when they are not an image, since a server can
// label anything as one. SVG is text to the sniffer, so it passes on its declared type and an
// <svg> element; the cache and the proxy serve it under a sandbox CSP, so scripts in it cannot run.
func sniffImageType(head []byte, declaredExt string) string {
	if sniffed := http.DetectContentType(head); strings.HasPrefix(sniffed, "image/") {
		return sniffed
	}
	if len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")) {
		if brands := head[8:min(len(head), 64)]; bytes.Contains(brands, []byte("avif")) || bytes.Contains(brands, []byte("avis")) {
			return "image/avif"
		}
	}
	if declaredExt == ".svg" && bytes.Contains(bytes.ToLower(head), []byte("<svg")) {
		return "image/svg+xml"
	}
	return ""
}

func hashString(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
