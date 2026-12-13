package dynglance

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
)

var errDisallowedAddress = errors.New("disallowed address")

var (
	awsMetadataIPv6 = net.ParseIP("fd00:ec2::254")
	// Carrier-grade NAT, also used by Tailscale for devices on the user's tailnet.
	sharedAddressSpace = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
)

// Refused even for hosts the user configured: the app's own container, link-local services and cloud metadata.
func isAlwaysBlockedIP(ip net.IP) bool {
	return ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() ||
		ip.IsUnspecified() || ip.Equal(awsMetadataIPv6)
}

func isDisallowedIP(ip net.IP) bool {
	return isAlwaysBlockedIP(ip) || ip.IsPrivate() || sharedAddressSpace.Contains(ip)
}

func checkFetchIP(ip net.IP, allowPrivate bool) error {
	if isAlwaysBlockedIP(ip) || (!allowPrivate && isDisallowedIP(ip)) {
		return fmt.Errorf("%w %s", errDisallowedAddress, ip)
	}
	return nil
}

// Checked again when dialing, since the name can resolve differently by then. It still matters
// behind an outbound proxy, which resolves the name itself.
func validateFetchURL(rawURL string, allowPrivate bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("scheme %q not allowed", parsed.Scheme)
	}
	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("missing host")
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("resolving host: %w", err)
	}
	for _, ip := range ips {
		if err := checkFetchIP(ip, allowPrivate); err != nil {
			return err
		}
	}
	return nil
}

func validatePublicFetchURL(rawURL string) error {
	return validateFetchURL(rawURL, false)
}

// The host:port net/http dials for u, before name resolution.
func urlAuthority(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}[u.Scheme]
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// Reports whether rawURL is on the host:port of one of the URLs the user wrote in a widget's config.
// Only those images may be fetched from a private address; any other image URL, such as one from a
// feed item or an API response, could point the app at anything on the LAN.
func onConfiguredHost(rawURL string, configuredURLs []string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return false
	}
	authority := urlAuthority(parsed)
	for _, configured := range configuredURLs {
		if c, err := url.Parse(configured); err == nil && c.Host != "" && strings.EqualFold(urlAuthority(c), authority) {
			return true
		}
	}
	return false
}

type privateAuthorityKey struct{}

// A configured proxy resolves upstream names itself, so dials to it are not checked.
var outboundProxyAddrs = sync.OnceValue(func() map[string]bool {
	cfg := httpproxy.FromEnvironment()
	addrs := map[string]bool{}
	for _, raw := range []string{cfg.HTTPProxy, cfg.HTTPSProxy} {
		if raw != "" && !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
			addrs[urlAuthority(parsed)] = true
		}
	}
	return addrs
})

// Checks the address actually connected to, so a name that re-resolves after validation (DNS
// rebinding) cannot reach a refused address. Private addresses are allowed only for the
// host:port the request was authorized for.
func guardedDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	if !outboundProxyAddrs()[addr] {
		authorized, _ := ctx.Value(privateAuthorityKey{}).(string)
		allowPrivate := authorized != "" && strings.EqualFold(authorized, addr)
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			return checkFetchIP(net.ParseIP(host), allowPrivate)
		}
	}
	return dialer.DialContext(ctx, network, addr)
}

// A redirect keeps private access only on the host:port the request was authorized for.
func checkPrivateRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return validateFetchURL(req.URL.String(), strings.EqualFold(urlAuthority(req.URL), urlAuthority(via[0].URL)))
}

func newGuardedHTTPClient(insecure bool, allowPrivate bool) *http.Client {
	transport := &http.Transport{
		MaxIdleConnsPerHost: 10,
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         guardedDialContext,
		ForceAttemptHTTP2:   true,
		// A pooled connection is reused without dialing, so one opened for a configured host
		// must not serve a later request.
		DisableKeepAlives: allowPrivate,
	}
	if insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- opt-in per widget host, see SECURITY.md
	}

	return &http.Client{
		Transport:     transport,
		Timeout:       defaultClientTimeout,
		CheckRedirect: ternary(allowPrivate, checkPrivateRedirect, checkPublicRedirect),
	}
}

var (
	publicOnlyHTTPClient         = newGuardedHTTPClient(false, false)
	publicOnlyInsecureHTTPClient = newGuardedHTTPClient(true, false)
	privateHTTPClient            = newGuardedHTTPClient(false, true)
	privateInsecureHTTPClient    = newGuardedHTTPClient(true, true)
)

// Fetches an image for the cache or the image proxy. Only pass allowPrivate for a URL on a host the
// user configured, see onConfiguredHost.
func fetchImage(ctx context.Context, rawURL string, allowInsecure bool, allowPrivate bool) (*http.Response, error) {
	if err := validateFetchURL(rawURL, allowPrivate); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/*")
	setBrowserUserAgentHeader(req)

	client := ternary(allowInsecure, publicOnlyInsecureHTTPClient, publicOnlyHTTPClient)
	if allowPrivate {
		client = ternary(allowInsecure, privateInsecureHTTPClient, privateHTTPClient)
		req = req.WithContext(context.WithValue(ctx, privateAuthorityKey{}, urlAuthority(req.URL)))
	}

	return client.Do(req)
}
