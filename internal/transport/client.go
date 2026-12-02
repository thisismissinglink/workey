// Package transport provides a pure-Go HTTP/2 client impersonating a Chrome
// TLS fingerprint and header ordering for upstream requests.
package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

const (
	defaultTimeout      = 20 * time.Second
	defaultMaxBodyBytes = int64(8 << 20) // 8 MiB
	defaultUserAgent    = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36"
)

// defaultChromeProfile is the latest stable Chrome desktop profile in tls-client/profiles.
var defaultChromeProfile = profiles.Chrome_154

var defaultAllowedHosts = []string{
	"www.linkedin.com",
	"linkedin.com",
}

var defaultPseudoHeaderOrder = []string{
	":method",
	":authority",
	":scheme",
	":path",
}

var defaultHeaderOrder = []string{
	"content-length",
	"sec-ch-ua",
	"sec-ch-ua-mobile",
	"sec-ch-ua-platform",
	"user-agent",
	"accept",
	"content-type",
	"csrf-token",
	"x-restli-protocol-version",
	"origin",
	"sec-fetch-site",
	"sec-fetch-mode",
	"sec-fetch-dest",
	"referer",
	"accept-encoding",
	"accept-language",
	"cookie",
}

// Credentials holds upstream session cookies and user agent for authenticated requests.
type Credentials struct {
	LiAt       string
	JSESSIONID string
	BCookie    string
	BSCookie   string
	UserAgent  string
}

// Request describes a single upstream HTTP request.
type Request struct {
	Method  string
	URL     string
	Query   map[string]string
	Headers map[string]string
	Body    string
	Auth    *Credentials // nil for unauthenticated/guest requests
}

// Response captures the status code, headers, and body of an upstream HTTP response.
type Response struct {
	Status  int
	Headers map[string]string
	Body    string
}

// Client executes upstream HTTP requests.
type Client interface {
	Do(ctx context.Context, req Request) (Response, error)
}

var _ Client = (*TLSClient)(nil)

type clientConfig struct {
	proxyURL           string
	timeout            time.Duration
	maxBodyBytes       int64
	allowedHosts       []string
	allowHTTP          bool
	insecureSkipVerify bool
}

// Option configures a TLSClient.
type Option func(*clientConfig)

// WithProxy configures an HTTP, HTTPS, or SOCKS5 proxy URL.
func WithProxy(proxyURL string) Option {
	return func(cfg *clientConfig) {
		cfg.proxyURL = proxyURL
	}
}

// WithTimeout sets the overall request timeout (default 20s).
func WithTimeout(d time.Duration) Option {
	return func(cfg *clientConfig) {
		cfg.timeout = d
	}
}

// WithMaxBodyBytes sets the maximum allowed response body size in bytes (default 8 MiB).
func WithMaxBodyBytes(n int64) Option {
	return func(cfg *clientConfig) {
		cfg.maxBodyBytes = n
	}
}

// WithAllowedHosts replaces the default host allowlist ("www.linkedin.com", "linkedin.com").
func WithAllowedHosts(hosts ...string) Option {
	return func(cfg *clientConfig) {
		cfg.allowedHosts = append([]string(nil), hosts...)
	}
}

// WithAllowHTTP permits plain HTTP requests. Intended only for unit tests using httptest.NewServer.
func WithAllowHTTP(allow bool) Option {
	return func(cfg *clientConfig) {
		cfg.allowHTTP = allow
	}
}

// WithInsecureSkipVerify disables TLS certificate verification. Intended only for unit tests using httptest.NewTLSServer.
func WithInsecureSkipVerify(skip bool) Option {
	return func(cfg *clientConfig) {
		cfg.insecureSkipVerify = skip
	}
}

// TLSClient is a pure-Go HTTP/2 client backed by bogdanfinn/tls-client using a Chrome TLS profile.
type TLSClient struct {
	client       tls_client.HttpClient
	timeout      time.Duration
	maxBodyBytes int64
	allowedHosts map[string]struct{}
	allowHTTP    bool
}

// NewTLSClient constructs a Chrome-fingerprinted TLSClient with the provided options.
func NewTLSClient(opts ...Option) (*TLSClient, error) {
	cfg := clientConfig{
		timeout:      defaultTimeout,
		maxBodyBytes: defaultMaxBodyBytes,
		allowedHosts: append([]string(nil), defaultAllowedHosts...),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.timeout <= 0 {
		return nil, errors.New("transport: timeout must be positive")
	}
	if cfg.maxBodyBytes <= 0 {
		return nil, errors.New("transport: maxBodyBytes must be positive")
	}

	allowed := make(map[string]struct{}, len(cfg.allowedHosts))
	for _, h := range cfg.allowedHosts {
		normalized := strings.ToLower(strings.TrimSpace(h))
		if normalized != "" {
			allowed[normalized] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil, errors.New("transport: at least one allowed host is required")
	}

	timeoutMS := int(cfg.timeout.Milliseconds())
	if timeoutMS < 1 {
		timeoutMS = 1
	}

	tlsOpts := []tls_client.HttpClientOption{
		tls_client.WithClientProfile(defaultChromeProfile),
		tls_client.WithDisableHttp3(),
		tls_client.WithNotFollowRedirects(),
		tls_client.WithTimeoutMilliseconds(timeoutMS),
	}

	if proxyURL := strings.TrimSpace(cfg.proxyURL); proxyURL != "" {
		if err := validateProxyURL(proxyURL); err != nil {
			return nil, err
		}
		tlsOpts = append(tlsOpts, tls_client.WithProxyUrl(proxyURL))
	}
	if cfg.insecureSkipVerify {
		tlsOpts = append(tlsOpts, tls_client.WithInsecureSkipVerify())
	}

	// Always pass a no-op logger so raw cookies and CSRF tokens are never logged.
	httpClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), tlsOpts...)
	if err != nil {
		return nil, fmt.Errorf("transport: initialize tls client: %w", err)
	}

	return &TLSClient{
		client:       httpClient,
		timeout:      cfg.timeout,
		maxBodyBytes: cfg.maxBodyBytes,
		allowedHosts: allowed,
		allowHTTP:    cfg.allowHTTP,
	}, nil
}

// Do validates and executes an upstream HTTP request within ctx and the client's configured bounds.
func (c *TLSClient) Do(ctx context.Context, req Request) (Response, error) {
	if ctx == nil {
		return Response{}, errors.New("transport: nil context")
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}

	targetURL, err := c.prepareURL(req.URL, req.Query)
	if err != nil {
		return Response{}, err
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = fhttp.MethodGet
	}

	headers, err := buildHeaders(req)
	if err != nil {
		return Response{}, err
	}

	reqCtx, cancel := withBoundedTimeout(ctx, c.timeout)
	defer cancel()

	var bodyReader io.Reader
	if req.Body != "" {
		bodyReader = strings.NewReader(req.Body)
	}

	freq, err := fhttp.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
	if err != nil {
		return Response{}, fmt.Errorf("transport: build request: %w", err)
	}
	freq.Header = headers

	resp, err := c.client.Do(freq)
	if err != nil {
		return Response{}, fmt.Errorf("transport: execute request: %w", err)
	}
	if resp == nil {
		return Response{}, errors.New("transport: empty response")
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}

	bodyBytes, err := readBoundedBody(resp.Body, c.maxBodyBytes)
	if err != nil {
		return Response{}, err
	}

	return Response{
		Status:  resp.StatusCode,
		Headers: flattenHeaders(resp.Header),
		Body:    string(bodyBytes),
	}, nil
}

func (c *TLSClient) prepareURL(rawURL string, query map[string]string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("transport: empty URL")
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("transport: invalid URL: %w", err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && !(c.allowHTTP && scheme == "http") {
		return "", fmt.Errorf("transport: disallowed URL scheme %q", parsed.Scheme)
	}

	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return "", errors.New("transport: URL missing hostname")
	}
	if _, ok := c.allowedHosts[host]; !ok {
		return "", fmt.Errorf("transport: disallowed host %q", host)
	}

	if len(query) == 0 {
		// Preserve raw query strings (such as Rest.li 2.0 unencoded tuple syntax) verbatim.
		return parsed.String(), nil
	}

	q := parsed.Query()
	for k, v := range query {
		q.Set(k, v)
	}
	parsed.RawQuery = q.Encode()

	return parsed.String(), nil
}

func buildHeaders(req Request) (fhttp.Header, error) {
	h := fhttp.Header{}
	h.Set("User-Agent", defaultUserAgent)
	h.Set("Accept", "*/*")
	h.Set("Accept-Language", "en-US,en;q=0.9")
	h.Set("sec-ch-ua", `"Chromium";v="154", "Not:A-Brand";v="99", "Google Chrome";v="154"`)
	h.Set("sec-ch-ua-mobile", "?0")
	h.Set("sec-ch-ua-platform", `"Linux"`)
	h.Set("sec-fetch-dest", "empty")
	h.Set("sec-fetch-mode", "cors")
	h.Set("sec-fetch-site", "same-origin")

	if req.Auth != nil {
		liAt := strings.TrimSpace(req.Auth.LiAt)
		cleanJSESSIONID := strings.Trim(strings.TrimSpace(req.Auth.JSESSIONID), `"`)
		if liAt == "" || cleanJSESSIONID == "" {
			return nil, errors.New("transport: auth credentials require non-empty li_at and JSESSIONID")
		}
		if ua := strings.TrimSpace(req.Auth.UserAgent); ua != "" {
			h.Set("User-Agent", ua)
		}
		cookie := fmt.Sprintf(`li_at=%s; JSESSIONID="%s"`, liAt, cleanJSESSIONID)
		if bcookie := strings.TrimSpace(req.Auth.BCookie); bcookie != "" {
			cookie += "; bcookie=" + bcookie
		}
		if bscookie := strings.TrimSpace(req.Auth.BSCookie); bscookie != "" {
			cookie += "; bscookie=" + bscookie
		}
		h.Set("Cookie", cookie)
		h.Set("csrf-token", cleanJSESSIONID)
		h.Set("x-restli-protocol-version", "2.0.0")
	}

	for k, v := range req.Headers {
		if strings.EqualFold(k, fhttp.HeaderOrderKey) || strings.EqualFold(k, fhttp.PHeaderOrderKey) {
			continue
		}
		h.Set(k, v)
	}

	h[fhttp.HeaderOrderKey] = append([]string(nil), defaultHeaderOrder...)
	h[fhttp.PHeaderOrderKey] = append([]string(nil), defaultPseudoHeaderOrder...)
	return h, nil
}

func readBoundedBody(body io.Reader, maxBytes int64) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	limited := io.LimitReader(body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("transport: read response body: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("transport: response body exceeds limit of %d bytes", maxBytes)
	}
	return data, nil
}

func flattenHeaders(hdr fhttp.Header) map[string]string {
	out := make(map[string]string, len(hdr))
	for k, vals := range hdr {
		if k == fhttp.HeaderOrderKey || k == fhttp.PHeaderOrderKey {
			continue
		}
		out[k] = strings.Join(vals, ", ")
	}
	return out
}

func withBoundedTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return ctx, func() {}
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= d {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func validateProxyURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("transport: invalid proxy URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("transport: unsupported proxy scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("transport: proxy URL missing host")
	}
	return nil
}
