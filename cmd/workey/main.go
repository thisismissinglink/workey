package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	"github.com/clysnelzum/workey/internal/contract"
	"github.com/clysnelzum/workey/internal/pool"
	"github.com/clysnelzum/workey/internal/runtime"
	"github.com/clysnelzum/workey/internal/server"
	"github.com/clysnelzum/workey/internal/transport"
	"github.com/clysnelzum/workey/packs"
)

const (
	defaultListenAddr    = "127.0.0.1:9001"
	minSecretLength      = 32
	readHeaderTimeout    = 10 * time.Second
	writeTimeout         = 95 * time.Second
	gracefulShutdownWait = 10 * time.Second
)

type config struct {
	Listen           string
	AllowNonLoopback bool
	Secret           string
	SessionsFile     string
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

	pack, err := runtime.LoadPack(packs.Embedded, "linkedin")
	if err != nil {
		return fmt.Errorf("load pack: %w", err)
	}

	engine, err := runtime.NewEngine(pack)
	if err != nil {
		return fmt.Errorf("initialize runtime engine: %w", err)
	}

	var sessions []pool.Session
	if cfg.SessionsFile != "" {
		sessions, err = pool.LoadFile(cfg.SessionsFile)
		if err != nil {
			return fmt.Errorf("load sessions file %q: %w", cfg.SessionsFile, err)
		}
	}
	sessPool := pool.New(sessions)

	factory := func(proxyURL string) (transport.Client, error) {
		if proxyURL == "" {
			return transport.NewTLSClient()
		}
		return transport.NewTLSClient(transport.WithProxy(proxyURL))
	}

	exec := contract.NewExecutor(engine, sessPool, factory)

	manifest := pack.Manifest()
	handler, err := server.New(server.Config{
		Secret:       cfg.Secret,
		Executor:     exec,
		PackName:     manifest.Name,
		PackVersion:  manifest.Version,
		OpenAPISpec:  docs.OpenAPISpec,
		PublicHealth: cfg.PublicHealth,
		Logger:       logger,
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

	logger.Info(
		"workey listening",
		"addr", ln.Addr().String(),
		"pack", manifest.Name,
		"pack_version", manifest.Version,
		"sessions", len(sessions),
		"scripts_digest", pack.CombinedDigest(),
	)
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

	var cfg config

	fs := flag.NewFlagSet("workey", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Listen, "listen", listenDefault, "listen address (loopback host:port or unix:///path/to/workey.sock)")
	fs.BoolVar(&cfg.AllowNonLoopback, "allow-non-loopback", allowNonLoopbackDefault, "allow non-loopback TCP listen addresses")
	fs.StringVar(&cfg.SessionsFile, "sessions", strings.TrimSpace(getenv("WORKEY_SESSIONS_FILE")), "path to sessions.jsonl file")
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

	cfg.SessionsFile = strings.TrimSpace(cfg.SessionsFile)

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
