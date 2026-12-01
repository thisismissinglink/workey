package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	defaultAllowedOrigin     = "https://www.linkedin.com"
	defaultMaxSlots          = 2
	maxAllowedSlots          = 8
	defaultPollInterval      = 250 * time.Millisecond
	defaultLoginPollInterval = 500 * time.Millisecond
	defaultReadTimeout       = 30 * time.Second
	defaultRenderedTimeout   = 90 * time.Second
	defaultDialTimeout       = 10 * time.Second
)

type codedError struct {
	code string
	msg  string
}

func (e *codedError) Error() string     { return e.msg }
func (e *codedError) ErrorCode() string { return e.code }

var (
	// ErrAuthRequired indicates an authentication wall or off-origin redirect.
	ErrAuthRequired = &codedError{code: "auth_required", msg: "browser session requires authentication"}
	// ErrBusy indicates that all concurrent browser slots are currently in use.
	ErrBusy = &codedError{code: "busy", msg: "browser slots are busy"}
	// ErrUnavailable indicates the Chrome DevTools debugger is unreachable or disconnected.
	ErrUnavailable = &codedError{code: "debugger_unavailable", msg: "browser debugger is unavailable"}
	// ErrInvalidURL indicates an invalid debugger WebSocket URL or disallowed target origin.
	ErrInvalidURL = &codedError{code: "invalid_url", msg: "invalid or disallowed URL"}

	errClosed = fmt.Errorf("%w: driver closed", ErrUnavailable)
)

// HealthStatus reports the debugger connection state and slot utilization.
type HealthStatus struct {
	Connected bool `json:"chrome_connected"`
	SlotsBusy int  `json:"slots_busy"`
	SlotsMax  int  `json:"slots_max"`
}

// Driver defines the Chrome CDP browser automation operations.
type Driver interface {
	Read(ctx context.Context, targetURL, script string) ([]byte, error)
	ReadRendered(ctx context.Context, targetURL, script string) ([]byte, error)
	OpenLogin(ctx context.Context, loginURL string) (string, error)
	Health() HealthStatus
	Close() error
}

// Config holds configuration values for constructing a Browser driver.
type Config struct {
	AllowedOrigins []string
	AuthGuard      string
	MaxSlots       int
	PollInterval   time.Duration
	PacingMin      time.Duration
	PacingJitter   time.Duration
	Logger         *slog.Logger
}

// Option customizes a Browser configuration.
type Option func(*Config)

// WithAllowedOrigins restricts navigation targets to the provided origins (e.g. "https://www.linkedin.com").
func WithAllowedOrigins(origins ...string) Option {
	return func(c *Config) {
		c.AllowedOrigins = append([]string(nil), origins...)
	}
}

// WithAuthGuard configures a JavaScript expression or predicate used to detect auth walls.
func WithAuthGuard(jsExpr string) Option {
	return func(c *Config) {
		c.AuthGuard = jsExpr
	}
}

// WithMaxSlots sets the maximum concurrent browser slots (default 2, capped at 8).
func WithMaxSlots(n int) Option {
	return func(c *Config) {
		if n > 0 {
			if n > maxAllowedSlots {
				n = maxAllowedSlots
			}
			c.MaxSlots = n
		}
	}
}

// WithPollInterval sets the polling interval for script and login readiness checks.
func WithPollInterval(d time.Duration) Option {
	return func(c *Config) {
		if d > 0 {
			c.PollInterval = d
		}
	}
}

// WithPacing configures an optional delay (minDelay + random [0, jitter)) before navigation.
func WithPacing(minDelay, jitter time.Duration) Option {
	return func(c *Config) {
		if minDelay >= 0 {
			c.PacingMin = minDelay
		}
		if jitter >= 0 {
			c.PacingJitter = jitter
		}
	}
}

// WithLogger sets the structured logger; passing nil disables logging.
func WithLogger(l *slog.Logger) Option {
	return func(c *Config) {
		if l == nil {
			c.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
			return
		}
		c.Logger = l
	}
}

type dialAttempt struct {
	done   chan struct{}
	cancel context.CancelFunc
	conn   *cdp
	err    error
}

// Browser drives an existing Chrome instance over a shared CDP WebSocket endpoint.
type Browser struct {
	wsURL             string
	allowedOrigins    []string
	allowedOriginSet  map[string]struct{}
	authGuard         string
	maxSlots          int
	pollInterval      time.Duration
	loginPollInterval time.Duration
	pacingMin         time.Duration
	pacingJitter      time.Duration
	logger            *slog.Logger

	mu        sync.Mutex
	conn      *cdp
	dialing   *dialAttempt
	slotsBusy int
	closed    bool
}

var _ Driver = (*Browser)(nil)

// New validates wsURL as a loopback Chrome DevTools browser endpoint and returns a configured Browser.
func New(wsURL string, opts ...Option) (*Browser, error) {
	if err := validateWSURL(wsURL); err != nil {
		return nil, err
	}

	cfg := Config{
		AllowedOrigins: []string{defaultAllowedOrigin},
		MaxSlots:       defaultMaxSlots,
		Logger:         slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	originSet := make(map[string]struct{}, len(cfg.AllowedOrigins))
	origins := make([]string, 0, len(cfg.AllowedOrigins))
	for _, raw := range cfg.AllowedOrigins {
		origin, ok := normalizeOrigin(raw)
		if !ok {
			return nil, fmt.Errorf("%w: invalid allowed origin %q", ErrInvalidURL, raw)
		}
		if _, exists := originSet[origin]; exists {
			continue
		}
		originSet[origin] = struct{}{}
		origins = append(origins, origin)
	}

	pollInterval := defaultPollInterval
	loginPollInterval := defaultLoginPollInterval
	if cfg.PollInterval > 0 {
		pollInterval = cfg.PollInterval
		loginPollInterval = cfg.PollInterval
	}

	return &Browser{
		wsURL:             wsURL,
		allowedOrigins:    origins,
		allowedOriginSet:  originSet,
		authGuard:         cfg.AuthGuard,
		maxSlots:          cfg.MaxSlots,
		pollInterval:      pollInterval,
		loginPollInterval: loginPollInterval,
		pacingMin:         cfg.PacingMin,
		pacingJitter:      cfg.PacingJitter,
		logger:            cfg.Logger,
	}, nil
}

func validateWSURL(wsURL string) error {
	u, err := url.Parse(wsURL)
	if err != nil || u.Scheme != "ws" || u.User != nil || u.Port() == "" ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/devtools/browser/") || u.Path == "/devtools/browser/" {
		return fmt.Errorf("%w: expected ws://<loopback-ip>:<port>/devtools/browser/<id>", ErrInvalidURL)
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: debugger host must be a loopback IP", ErrInvalidURL)
	}
	return nil
}

func normalizeOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

func (b *Browser) validateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || u.Host == "" {
		return fmt.Errorf("%w: malformed URL", ErrInvalidURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURL, u.Scheme)
	}
	origin := scheme + "://" + strings.ToLower(u.Host)
	if _, ok := b.allowedOriginSet[origin]; !ok {
		return fmt.Errorf("%w: origin %s is not allowed", ErrInvalidURL, origin)
	}
	return nil
}

// Health returns the current debugger connectivity and slot usage.
func (b *Browser) Health() HealthStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return HealthStatus{
		Connected: !b.closed && b.conn != nil && b.conn.alive(),
		SlotsBusy: b.slotsBusy,
		SlotsMax:  b.maxSlots,
	}
}

// Close closes the shared debugger WebSocket without terminating Chrome.
func (b *Browser) Close() error {
	b.mu.Lock()
	b.closed = true
	if b.dialing != nil {
		b.dialing.cancel()
	}
	c := b.conn
	b.conn = nil
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	return nil
}

func (b *Browser) acquireSlot(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return errClosed
	}
	if b.slotsBusy >= b.maxSlots {
		return ErrBusy
	}
	b.slotsBusy++
	return nil
}

func (b *Browser) releaseSlot() {
	b.mu.Lock()
	b.slotsBusy--
	b.mu.Unlock()
}

func (b *Browser) ensureConnected(ctx context.Context) (*cdp, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, errClosed
	}
	if c := b.conn; c != nil && c.alive() {
		b.mu.Unlock()
		return c, nil
	}
	attempt := b.dialing
	if attempt == nil {
		dialCtx, cancel := context.WithTimeout(context.Background(), defaultDialTimeout)
		attempt = &dialAttempt{done: make(chan struct{}), cancel: cancel}
		b.dialing = attempt
		go b.connect(dialCtx, attempt)
	}
	b.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-attempt.done:
		return attempt.conn, attempt.err
	}
}

func (b *Browser) connect(ctx context.Context, attempt *dialAttempt) {
	defer attempt.cancel()
	dialer := websocket.Dialer{}
	ws, resp, err := dialer.DialContext(ctx, b.wsURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	defer close(attempt.done)
	b.dialing = nil

	switch {
	case b.closed:
		if ws != nil {
			_ = ws.Close()
		}
		attempt.err = errClosed
	case err != nil:
		attempt.err = fmt.Errorf("%w: %w", ErrUnavailable, err)
	default:
		b.conn = newCDP(ws)
		attempt.conn = b.conn
	}
}

func (b *Browser) pace(ctx context.Context) error {
	delay := b.pacingMin
	if b.pacingJitter > 0 {
		delay += rand.N(b.pacingJitter)
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Read opens a background tab, navigates to targetURL, and polls script until a value is ready.
func (b *Browser) Read(ctx context.Context, targetURL, script string) ([]byte, error) {
	return b.readTab(ctx, targetURL, script, false)
}

// ReadRendered performs Read with focus and viewport emulation enabled for lazy views.
func (b *Browser) ReadRendered(ctx context.Context, targetURL, script string) ([]byte, error) {
	return b.readTab(ctx, targetURL, script, true)
}

func (b *Browser) readTab(ctx context.Context, targetURL, script string, rendered bool) ([]byte, error) {
	if err := b.validateURL(targetURL); err != nil {
		return nil, err
	}
	if err := b.acquireSlot(ctx); err != nil {
		return nil, err
	}
	defer b.releaseSlot()

	timeout := defaultReadTimeout
	if rendered {
		timeout = defaultRenderedTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := b.pace(ctx); err != nil {
		return nil, err
	}

	c, err := b.ensureConnected(ctx)
	if err != nil {
		return nil, err
	}
	sessionID, cleanup, err := b.openTab(ctx, c, targetURL, true, rendered)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	return b.pollEvaluate(ctx, c, sessionID, b.buildEvaluateJS(script))
}

// OpenLogin opens a visible tab at loginURL and polls until authGuard clears on an allowed origin.
func (b *Browser) OpenLogin(ctx context.Context, loginURL string) (string, error) {
	if err := b.validateURL(loginURL); err != nil {
		return "", err
	}
	if err := b.acquireSlot(ctx); err != nil {
		return "", err
	}
	defer b.releaseSlot()

	c, err := b.ensureConnected(ctx)
	if err != nil {
		return "", err
	}
	sessionID, cleanup, err := b.openTab(ctx, c, loginURL, false, false)
	if err != nil {
		return "", err
	}
	defer cleanup()

	return b.pollLogin(ctx, c, sessionID, b.buildLoginEvaluateJS())
}

func (b *Browser) openTab(ctx context.Context, c *cdp, targetURL string, background, rendered bool) (string, func(), error) {
	var created struct {
		TargetID string `json:"targetId"`
	}
	createCtx, stopCreate := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCreate()
	if err := c.call(createCtx, "", "Target.createTarget", map[string]any{
		"url":        "about:blank",
		"background": background,
	}, &created); err != nil {
		return "", nil, err
	}
	if created.TargetID == "" {
		return "", nil, errors.New("Chrome returned empty targetId")
	}

	cleanup := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := c.call(closeCtx, "", "Target.closeTarget", map[string]string{"targetId": created.TargetID}, nil); err != nil {
			b.logger.Warn("failed to close temporary tab", "target_id", created.TargetID, "error", err)
		}
	}

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": created.TargetID,
		"flatten":  true,
	}, &attached); err != nil {
		cleanup()
		return "", nil, err
	}
	if attached.SessionID == "" {
		cleanup()
		return "", nil, errors.New("Chrome returned empty sessionId")
	}

	if rendered {
		if err := c.call(ctx, attached.SessionID, "Emulation.setFocusEmulationEnabled", map[string]bool{"enabled": true}, nil); err != nil {
			cleanup()
			return "", nil, err
		}
		if err := c.call(ctx, attached.SessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             1280,
			"height":            900,
			"deviceScaleFactor": 1,
			"mobile":            false,
		}, nil); err != nil {
			cleanup()
			return "", nil, err
		}
	}

	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := c.call(ctx, attached.SessionID, "Page.navigate", map[string]string{"url": targetURL}, &nav); err != nil {
		cleanup()
		return "", nil, err
	}
	if nav.ErrorText != "" {
		cleanup()
		return "", nil, fmt.Errorf("navigation failed: %s", nav.ErrorText)
	}
	return attached.SessionID, cleanup, nil
}

func (b *Browser) buildEvaluateJS(script string) string {
	originsJSON, _ := json.Marshal(b.allowedOrigins)
	var authCheck string
	if guard := strings.TrimSpace(b.authGuard); guard != "" {
		authCheck = fmt.Sprintf(`
	const __authGuard = (%s);
	if (typeof __authGuard === 'function' ? await __authGuard() : Boolean(__authGuard)) return {state:'auth'};`, guard)
	}
	return fmt.Sprintf(`(async () => {
	if (location.href === 'about:blank') return null;
	if (!%s.includes(location.origin)) return {state:'auth'};%s
	if (document.readyState === 'loading' && !document.querySelector('main, [role="main"]')) return null;
	const __fn = (%s);
	const value = typeof __fn === 'function' ? await __fn() : await __fn;
	return value === null || value === undefined ? null : {state:'ready', value};
})()`, originsJSON, authCheck, script)
}

func (b *Browser) buildLoginEvaluateJS() string {
	guard := strings.TrimSpace(b.authGuard)
	if guard == "" {
		guard = "() => false"
	}
	return fmt.Sprintf(`(async () => {
	const __g = (%s);
	const auth = typeof __g === 'function' ? await __g() : Boolean(__g);
	return { auth: Boolean(auth), url: String(location.href || '') };
})()`, guard)
}

func (b *Browser) pollEvaluate(ctx context.Context, c *cdp, sessionID, js string) ([]byte, error) {
	tick := time.NewTicker(b.pollInterval)
	defer tick.Stop()
	for {
		raw, ok, err := evaluateOnce(ctx, c, sessionID, js)
		if err != nil {
			return nil, err
		}
		if ok {
			return decodeEvaluateEnvelope(raw)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func (b *Browser) pollLogin(ctx context.Context, c *cdp, sessionID, js string) (string, error) {
	tick := time.NewTicker(b.loginPollInterval)
	defer tick.Stop()
	for {
		raw, ok, err := evaluateOnce(ctx, c, sessionID, js)
		if err != nil {
			return "", err
		}
		if ok {
			var state struct {
				Auth bool   `json:"auth"`
				URL  string `json:"url"`
			}
			if err := json.Unmarshal(raw, &state); err == nil {
				if !state.Auth && b.validateURL(state.URL) == nil {
					return state.URL, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

func evaluateOnce(ctx context.Context, c *cdp, sessionID, js string) (json.RawMessage, bool, error) {
	var evaluated struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	err := c.call(ctx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    js,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &evaluated)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		var netErr net.Error
		if errors.As(err, &netErr) {
			return nil, false, err
		}
		// Execution context resets during page navigation return CDP code -32000; keep polling.
		var cmdErr *CommandError
		if !errors.As(err, &cmdErr) || cmdErr.Code != -32000 {
			return nil, false, err
		}
		return nil, false, nil
	}
	if len(evaluated.ExceptionDetails) > 0 && string(evaluated.ExceptionDetails) != "null" {
		return nil, false, fmt.Errorf("page script failed: %s", extractExceptionMessage(evaluated.ExceptionDetails))
	}
	v := evaluated.Result.Value
	if len(v) == 0 || string(v) == "null" {
		return nil, false, nil
	}
	return v, true, nil
}

func extractExceptionMessage(raw json.RawMessage) string {
	var details struct {
		Text      string `json:"text"`
		Exception struct {
			Description string `json:"description"`
		} `json:"exception"`
	}
	if err := json.Unmarshal(raw, &details); err != nil {
		return ""
	}
	if details.Text != "" {
		return details.Text
	}
	return details.Exception.Description
}

func decodeEvaluateEnvelope(raw json.RawMessage) ([]byte, error) {
	var envelope struct {
		State string          `json:"state"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decode evaluate envelope: %w", err)
	}
	switch envelope.State {
	case "auth":
		return nil, ErrAuthRequired
	case "ready":
		if len(envelope.Value) == 0 {
			return []byte("null"), nil
		}
		return []byte(envelope.Value), nil
	default:
		return nil, fmt.Errorf("unexpected evaluate state %q", envelope.State)
	}
}

// DiscoverWS locates a running Chrome/Chromium DevToolsActivePort file and builds a ws://127.0.0.1 URL.
func DiscoverWS(getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	var candidates []string
	if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "google-chrome", "DevToolsActivePort"))
	}
	if home := strings.TrimSpace(getenv("HOME")); home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".config", "google-chrome", "DevToolsActivePort"),
			filepath.Join(home, ".config", "chromium", "DevToolsActivePort"),
		)
	}
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) < 2 {
			continue
		}
		portStr := strings.TrimSpace(lines[0])
		wsPath := strings.TrimSpace(lines[1])
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		wsURL := fmt.Sprintf("ws://127.0.0.1:%d%s", port, wsPath)
		if validateWSURL(wsURL) != nil {
			continue
		}
		return wsURL, nil
	}
	return "", fmt.Errorf("%w: DevToolsActivePort not found", ErrUnavailable)
}
