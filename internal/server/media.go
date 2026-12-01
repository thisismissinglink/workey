package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultMediaTimeout      = 20 * time.Second
	defaultMediaMaxBytes     = 10 << 20 // 10 MiB
	defaultMediaMaxRedirects = 10
)

// MediaOption customizes a MediaFetcher.
type MediaOption func(*MediaFetcher)

// WithMediaHTTPClient sets the base HTTP client used for outbound media requests.
// A shallow copy is made so SSRF redirect checks are always enforced.
func WithMediaHTTPClient(client *http.Client) MediaOption {
	return func(f *MediaFetcher) {
		f.client = client
	}
}

// WithMediaMaxBytes sets the maximum allowed media payload size in bytes.
func WithMediaMaxBytes(maxBytes int64) MediaOption {
	return func(f *MediaFetcher) {
		if maxBytes > 0 {
			f.maxBytes = maxBytes
		}
	}
}

// WithMediaAllowedHostCheck sets a custom hostname allowlist predicate (primarily for tests).
func WithMediaAllowedHostCheck(fn func(host string) bool) MediaOption {
	return func(f *MediaFetcher) {
		f.allowedHostCheck = fn
	}
}

// MediaFetcher relays media from allowlisted HTTPS origins with redirect and size safeguards.
type MediaFetcher struct {
	client           *http.Client
	maxBytes         int64
	allowedHostCheck func(host string) bool
}

// NewMediaFetcher constructs a MediaFetcher with a 20s timeout, 10 MiB size cap,
// and strict LinkedIn CDN host/redirect validation.
func NewMediaFetcher(opts ...MediaOption) *MediaFetcher {
	f := &MediaFetcher{
		maxBytes:         defaultMediaMaxBytes,
		allowedHostCheck: isAllowedMediaHost,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	f.configure()
	return f
}

func (f *MediaFetcher) configure() {
	if f.maxBytes <= 0 {
		f.maxBytes = defaultMediaMaxBytes
	}
	if f.allowedHostCheck == nil {
		f.allowedHostCheck = isAllowedMediaHost
	}

	var clientCopy http.Client
	if f.client != nil {
		clientCopy = *f.client
	}
	if clientCopy.Timeout <= 0 {
		clientCopy.Timeout = defaultMediaTimeout
	}

	origCheckRedirect := clientCopy.CheckRedirect
	hostCheck := f.allowedHostCheck
	clientCopy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= defaultMediaMaxRedirects {
			return newAPIError(http.StatusBadRequest, "invalid_media_url", "too many redirects", false)
		}
		if _, err := validateMediaURL(req.URL.String(), hostCheck); err != nil {
			return err
		}
		if origCheckRedirect != nil {
			return origCheckRedirect(req, via)
		}
		return nil
	}
	f.client = &clientCopy
}

func isAllowedMediaHost(host string) bool {
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	return host == "licdn.com" || strings.HasSuffix(host, ".licdn.com")
}

func validateMediaURL(rawURL string, hostCheck func(string) bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, newAPIError(http.StatusBadRequest, "invalid_media_url", "media URL is required", false)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, newAPIError(http.StatusBadRequest, "invalid_media_url", "malformed media URL", false)
	}
	if strings.ToLower(u.Scheme) != "https" {
		return nil, newAPIError(http.StatusBadRequest, "invalid_media_url", "media URL must use https", false)
	}
	if u.User != nil {
		return nil, newAPIError(http.StatusBadRequest, "invalid_media_url", "media URL must not contain userinfo", false)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || !hostCheck(host) {
		return nil, newAPIError(http.StatusBadRequest, "invalid_media_url", fmt.Sprintf("media host %q is not allowed", host), false)
	}
	return u, nil
}

// Fetch downloads rawURL after validating every hop against the allowlist, enforces
// maxBytes, and returns the payload alongside a sanitized Content-Type.
func (f *MediaFetcher) Fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
	if f == nil {
		f = NewMediaFetcher()
	} else if f.client == nil || f.allowedHostCheck == nil || f.maxBytes <= 0 {
		f.configure()
	}

	parsed, err := validateMediaURL(rawURL, f.allowedHostCheck)
	if err != nil {
		return nil, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", newAPIError(http.StatusBadRequest, "invalid_media_url", "invalid media request URL", false)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			return nil, "", apiErr
		}
		if isTimeoutErr(ctx, err) {
			return nil, "", newAPIError(http.StatusGatewayTimeout, "timeout", "media fetch timed out", true)
		}
		return nil, "", newAPIError(http.StatusBadGateway, "media_fetch_failed", fmt.Sprintf("media fetch failed: %v", err), true)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryable := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
		return nil, "", newAPIError(http.StatusBadGateway, "media_fetch_failed", fmt.Sprintf("upstream returned status %d", resp.StatusCode), retryable)
	}

	if resp.ContentLength > f.maxBytes {
		return nil, "", newAPIError(http.StatusRequestEntityTooLarge, "media_too_large", fmt.Sprintf("media exceeds %d bytes limit", f.maxBytes), false)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBytes+1))
	if err != nil {
		if isTimeoutErr(ctx, err) {
			return nil, "", newAPIError(http.StatusGatewayTimeout, "timeout", "media read timed out", true)
		}
		return nil, "", newAPIError(http.StatusBadGateway, "media_fetch_failed", fmt.Sprintf("read media body: %v", err), true)
	}
	if int64(len(data)) > f.maxBytes {
		return nil, "", newAPIError(http.StatusRequestEntityTooLarge, "media_too_large", fmt.Sprintf("media exceeds %d bytes limit", f.maxBytes), false)
	}

	return data, sanitizeMediaContentType(resp.Header.Get("Content-Type")), nil
}

func sanitizeMediaContentType(raw string) string {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "application/octet-stream"
	}
	if strings.HasPrefix(mediaType, "image/") ||
		strings.HasPrefix(mediaType, "video/") ||
		mediaType == "application/pdf" {
		return mediaType
	}
	return "application/octet-stream"
}

func isTimeoutErr(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
