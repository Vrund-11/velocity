package webhook

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// IsBlockedIP returns true for loopback, RFC1918 private, link-local/cloud metadata, CGNAT, multicast, or unspecified IPs.
func IsBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr)
}

// ValidateTargetURL checks scheme, absence of userinfo, and rejects literal blocked IP targets upfront.
func ValidateTargetURL(raw string, requireHTTPS bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid webhook url: %w", err)
	}
	if u.User != nil {
		return errors.New("webhook url must not include userinfo")
	}
	if requireHTTPS {
		if u.Scheme != "https" {
			return errors.New("webhook url must use https")
		}
	} else if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("webhook url must use http or https")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("webhook url missing host")
	}
	if addr, err := netip.ParseAddr(host); err == nil && IsBlockedIP(addr) {
		return fmt.Errorf("webhook target IP %s is blocked", host)
	}
	return nil
}

// NewSSRFSafeClient builds an HTTP client that blocks redirects, proxies, and connections to internal IPs post-DNS.
func NewSSRFSafeClient(requireHTTPS bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("ssrf guard invalid address %q: %w", address, err)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("ssrf guard unparseable IP %q: %w", host, err)
			}
			if IsBlockedIP(addr) {
				return fmt.Errorf("ssrf guard blocked dial to restricted IP %s", host)
			}
			return nil
		},
	}

	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		Proxy:                 nil, // Ignore HTTP_PROXY / HTTPS_PROXY env vars
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &http.Client{
		Timeout:   5 * time.Second,
		Transport: otelhttp.NewTransport(tr),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
