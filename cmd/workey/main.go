package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/clysnelzum/workey/docs"
	"github.com/clysnelzum/workey/internal/browser"
	"github.com/clysnelzum/workey/internal/contract"
	"github.com/clysnelzum/workey/internal/scripts"
	"github.com/clysnelzum/workey/internal/server"
)

const (
	defaultListenAddr    = "127.0.0.1:9001"
	defaultMaxSlots      = 2
	minAllowedSlots      = 1
	maxAllowedSlots      = 8
	minSecretLength      = 32
	linkedInBaseURL      = "https://www.linkedin.com"
	readHeaderTimeout    = 10 * time.Second
	writeTimeout         = 95 * time.Second
	gracefulShutdownWait = 10 * time.Second
)

type config struct {
	Listen           string
	AllowNonLoopback bool
	Secret           string
	ChromeWS         string
	ScriptsDir       string
	MaxSlots         int
	MinDelay         time.Duration
	Jitter           time.Duration
	PublicHealth     bool
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "workey: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) error {
	return runWithReady(ctx, args, getenv, stderr, nil)
}

func runWithReady(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer, ready chan<- net.Addr) error {
	if stderr == nil {
		stderr = io.Discard
	}
	logger := slog.New(slog.NewJSONHandler(stderr, nil))

	cfg, err := parseConfig(args, getenv)
	if err != nil {
		return err
	}

	var overrideFS fs.FS
	if cfg.ScriptsDir != "" {
		overrideFS = os.DirFS(cfg.ScriptsDir)
	}
	reg, err := scripts.NewRegistry(overrideFS)
	if err != nil {
		return fmt.Errorf("initialize scripts registry: %w", err)
	}

	drv, err := browser.New(
		cfg.ChromeWS,
		browser.WithAuthGuard(reg.AuthGuard()),
		browser.WithMaxSlots(cfg.MaxSlots),
		browser.WithPacing(cfg.MinDelay, cfg.Jitter),
		browser.WithLogger(logger),
	)
	if err != nil {
		return fmt.Errorf("initialize browser driver: %w", err)
	}
	defer func() {
		_ = drv.Close()
	}()

	exec := contract.NewExecutor(drv, reg, contract.DefaultRegistry(), linkedInBaseURL)

	handler, err := server.New(server.Config{
		Secret:        cfg.Secret,
		Executor:      exec,
		Health:        drv,
		ScriptsDigest: reg.CombinedDigest(),
		OpenAPISpec:   docs.OpenAPISpec,
		PublicHealth:  cfg.PublicHealth,
		Logger:        logger,
	})
	if err != nil {
		return fmt.Errorf("initialize server: %w", err)
	}

	ln, cleanup, err := openListener(cfg.Listen)
	if err != nil {
		return fmt.Errorf("open listener %q: %w", cfg.Listen, err)
	}
	defer cleanup()

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		WriteTimeout:      writeTimeout,
	}

	logger.Info("workey listening", "addr", ln.Addr().String(), "scripts_digest", reg.CombinedDigest())
	if ready != nil {
		ready <- ln.Addr()
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownWait)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			_ = srv.Close()
		}
		serveErr := <-errCh
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return shutdownErr
	}
}

func parseConfig(args []string, getenv func(string) string) (config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	listenDefault := defaultListenAddr
	if v := strings.TrimSpace(getenv("WORKEY_LISTEN")); v != "" {
		listenDefault = v
	}

	allowNonLoopbackDefault, err := parseBoolEnv("WORKEY_ALLOW_NON_LOOPBACK", getenv("WORKEY_ALLOW_NON_LOOPBACK"))
	if err != nil {
		return config{}, err
	}

	publicHealthDefault, err := parseBoolEnv("WORKEY_PUBLIC_HEALTH", getenv("WORKEY_PUBLIC_HEALTH"))
	if err != nil {
		return config{}, err
	}

	maxSlotsDefault := defaultMaxSlots
	if v := strings.TrimSpace(getenv("WORKEY_MAX_SLOTS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return config{}, fmt.Errorf("invalid WORKEY_MAX_SLOTS %q: %w", v, err)
		}
		maxSlotsDefault = n
	}

	minDelayDefault := "0"
	if v := strings.TrimSpace(getenv("WORKEY_MIN_DELAY")); v != "" {
		minDelayDefault = v
	}

	jitterDefault := "0"
	if v := strings.TrimSpace(getenv("WORKEY_JITTER")); v != "" {
		jitterDefault = v
	}

	var cfg config
	var minDelayRaw, jitterRaw string

	fs := flag.NewFlagSet("workey", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Listen, "listen", listenDefault, "listen address (loopback host:port or unix:///path/to/workey.sock)")
	fs.BoolVar(&cfg.AllowNonLoopback, "allow-non-loopback", allowNonLoopbackDefault, "allow non-loopback TCP listen addresses")
	fs.StringVar(&cfg.ChromeWS, "chrome-ws", strings.TrimSpace(getenv("WORKEY_CHROME_WS")), "Chrome DevTools browser WebSocket URL")
	fs.StringVar(&cfg.ScriptsDir, "scripts-dir", strings.TrimSpace(getenv("WORKEY_SCRIPTS_DIR")), "optional directory of override JS scripts")
	fs.IntVar(&cfg.MaxSlots, "max-slots", maxSlotsDefault, "maximum concurrent browser slots (1..8)")
	fs.StringVar(&minDelayRaw, "min-delay", minDelayDefault, "minimum navigation pacing delay (duration)")
	fs.StringVar(&jitterRaw, "jitter", jitterDefault, "maximum random pacing jitter (duration)")
	fs.BoolVar(&cfg.PublicHealth, "public-health", publicHealthDefault, "allow unauthenticated GET /v1/health")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	cfg.Secret = strings.TrimSpace(getenv("WORKEY_SECRET"))
	if len(cfg.Secret) < minSecretLength {
		return config{}, fmt.Errorf("WORKEY_SECRET is required and must be at least %d characters", minSecretLength)
	}

	cfg.Listen = strings.TrimSpace(cfg.Listen)
	if err := validateListenAddr(cfg.Listen, cfg.AllowNonLoopback); err != nil {
		return config{}, err
	}

	if cfg.MaxSlots < minAllowedSlots || cfg.MaxSlots > maxAllowedSlots {
		return config{}, fmt.Errorf("max-slots must be between %d and %d, got %d", minAllowedSlots, maxAllowedSlots, cfg.MaxSlots)
	}

	cfg.MinDelay, err = parseNonNegativeDuration("min-delay", minDelayRaw)
	if err != nil {
		return config{}, err
	}
	cfg.Jitter, err = parseNonNegativeDuration("jitter", jitterRaw)
	if err != nil {
		return config{}, err
	}

	cfg.ScriptsDir = strings.TrimSpace(cfg.ScriptsDir)
	if cfg.ScriptsDir != "" {
		info, err := os.Stat(cfg.ScriptsDir)
		if err != nil {
			return config{}, fmt.Errorf("scripts-dir %q: %w", cfg.ScriptsDir, err)
		}
		if !info.IsDir() {
			return config{}, fmt.Errorf("scripts-dir %q is not a directory", cfg.ScriptsDir)
		}
	}

	cfg.ChromeWS = strings.TrimSpace(cfg.ChromeWS)
	if cfg.ChromeWS == "" {
		wsURL, err := browser.DiscoverWS(getenv)
		if err != nil {
			return config{}, fmt.Errorf("discover chrome websocket: %w", err)
		}
		cfg.ChromeWS = wsURL
	}

	return cfg, nil
}

func parseBoolEnv(name, raw string) (bool, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return false, nil
	}
	switch {
	case v == "1" || strings.EqualFold(v, "true"):
		return true, nil
	case v == "0" || strings.EqualFold(v, "false"):
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value %q for %s (expected 1, 0, true, or false)", raw, name)
	}
}

func parseNonNegativeDuration(name, raw string) (time.Duration, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", name, raw, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s must be non-negative, got %s", name, d)
	}
	return d, nil
}

func validateListenAddr(addr string, allowNonLoopback bool) error {
	if addr == "" {
		return errors.New("listen address cannot be empty")
	}
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if strings.TrimSpace(sockPath) == "" || sockPath == "/" {
			return fmt.Errorf("invalid unix listen address %q", addr)
		}
		return nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 0 || p > 65535 {
		return fmt.Errorf("invalid listen port in %q", addr)
	}
	if !allowNonLoopback && !isLoopbackHost(host) {
		return fmt.Errorf("non-loopback listen address %q rejected (pass -allow-non-loopback or WORKEY_ALLOW_NON_LOOPBACK=1 to allow)", addr)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func openListener(addr string) (net.Listener, func(), error) {
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if info, err := os.Lstat(sockPath); err == nil {
			if info.Mode()&os.ModeSocket == 0 {
				return nil, nil, fmt.Errorf("refusing to remove non-socket file %q", sockPath)
			}
			if err := os.Remove(sockPath); err != nil {
				return nil, nil, fmt.Errorf("remove stale socket %q: %w", sockPath, err)
			}
		} else if !os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("stat socket %q: %w", sockPath, err)
		}

		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			return nil, nil, err
		}
		if err := os.Chmod(sockPath, 0o600); err != nil {
			_ = ln.Close()
			_ = os.Remove(sockPath)
			return nil, nil, fmt.Errorf("chmod socket %q: %w", sockPath, err)
		}
		var once sync.Once
		cleanup := func() {
			once.Do(func() {
				_ = ln.Close()
				_ = os.Remove(sockPath)
			})
		}
		return ln, cleanup, nil
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = ln.Close()
		})
	}
	return ln, cleanup, nil
}
