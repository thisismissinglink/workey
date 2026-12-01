package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/clysnelzum/workey/internal/server"
)

const (
	testSecret   = "0123456789abcdef0123456789abcdef" // 32 chars
	testChromeWS = "ws://127.0.0.1:9222/devtools/browser/test-id"
)

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string {
		return m[k]
	}
}

func TestParseConfigDefaultsAndEnvOverrides(t *testing.T) {
	cfg, err := parseConfig(nil, mapEnv(map[string]string{
		"WORKEY_SECRET":    "  " + testSecret + "  ",
		"WORKEY_CHROME_WS": testChromeWS,
	}))
	if err != nil {
		t.Fatalf("parseConfig failed: %v", err)
	}
	if cfg.Listen != "127.0.0.1:9001" {
		t.Fatalf("Listen = %q, want 127.0.0.1:9001", cfg.Listen)
	}
	if cfg.AllowNonLoopback {
		t.Fatalf("AllowNonLoopback = true, want false")
	}
	if cfg.Secret != testSecret {
		t.Fatalf("Secret = %q, want trimmed secret", cfg.Secret)
	}
	if cfg.ChromeWS != testChromeWS {
		t.Fatalf("ChromeWS = %q, want %q", cfg.ChromeWS, testChromeWS)
	}
	if cfg.MaxSlots != 2 {
		t.Fatalf("MaxSlots = %d, want 2", cfg.MaxSlots)
	}
	if cfg.MinDelay != 0 || cfg.Jitter != 0 {
		t.Fatalf("MinDelay/Jitter = (%v, %v), want (0, 0)", cfg.MinDelay, cfg.Jitter)
	}
	if cfg.PublicHealth {
		t.Fatalf("PublicHealth = true, want false")
	}
}

func TestParseConfigSecretValidation(t *testing.T) {
	tests := []struct {
		name    string
		secret  string
		wantErr bool
	}{
		{name: "missing", secret: "", wantErr: true},
		{name: "whitespace only", secret: strings.Repeat(" ", 40), wantErr: true},
		{name: "too short", secret: strings.Repeat("a", 31), wantErr: true},
		{name: "trimmed too short", secret: "  " + strings.Repeat("a", 31) + "  ", wantErr: true},
		{name: "exact 32", secret: strings.Repeat("a", 32), wantErr: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseConfig(
				[]string{"-chrome-ws", testChromeWS},
				mapEnv(map[string]string{"WORKEY_SECRET": tc.secret}),
			)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestParseConfigListenLoopbackAndUnix(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr bool
	}{
		{
			name:    "ipv4 loopback",
			args:    []string{"-listen", "127.0.0.1:9090", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "ipv6 loopback",
			args:    []string{"-listen", "[::1]:9090", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "localhost loopback",
			args:    []string{"-listen", "localhost:9090", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "non-loopback rejected by default",
			args:    []string{"-listen", "0.0.0.0:9090", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: true,
		},
		{
			name:    "empty host non-loopback rejected by default",
			args:    []string{"-listen", ":9090", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: true,
		},
		{
			name:    "non-loopback allowed via flag",
			args:    []string{"-listen", "0.0.0.0:9090", "-allow-non-loopback", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name: "non-loopback allowed via env",
			args: []string{"-chrome-ws", testChromeWS},
			env: map[string]string{
				"WORKEY_SECRET":             testSecret,
				"WORKEY_LISTEN":             "0.0.0.0:9090",
				"WORKEY_ALLOW_NON_LOOPBACK": "1",
			},
			wantErr: false,
		},
		{
			name:    "unix socket allowed",
			args:    []string{"-listen", "unix:///tmp/workey.sock", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "empty unix socket rejected",
			args:    []string{"-listen", "unix://", "-chrome-ws", testChromeWS},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseConfig(tc.args, mapEnv(tc.env))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestParseConfigScriptsDir(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "not-a-dir.js")
	if err := os.WriteFile(filePath, []byte("() => ({})"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := parseConfig(
		[]string{"-scripts-dir", dir, "-chrome-ws", testChromeWS},
		mapEnv(map[string]string{"WORKEY_SECRET": testSecret}),
	)
	if err != nil {
		t.Fatalf("valid scripts-dir failed: %v", err)
	}
	if cfg.ScriptsDir != dir {
		t.Fatalf("ScriptsDir = %q, want %q", cfg.ScriptsDir, dir)
	}

	if _, err := parseConfig(
		[]string{"-scripts-dir", filepath.Join(dir, "missing"), "-chrome-ws", testChromeWS},
		mapEnv(map[string]string{"WORKEY_SECRET": testSecret}),
	); err == nil {
		t.Fatalf("expected error for missing scripts-dir")
	}

	if _, err := parseConfig(
		[]string{"-scripts-dir", filePath, "-chrome-ws", testChromeWS},
		mapEnv(map[string]string{"WORKEY_SECRET": testSecret}),
	); err == nil {
		t.Fatalf("expected error when scripts-dir points to a file")
	}
}

func TestParseConfigMaxSlotsPacingAndPublicHealth(t *testing.T) {
	// Valid bounds and overrides
	cfg, err := parseConfig(
		[]string{"-max-slots", "8", "-min-delay", "250ms", "-jitter", "750ms", "-public-health", "-chrome-ws", testChromeWS},
		mapEnv(map[string]string{
			"WORKEY_SECRET":        testSecret,
			"WORKEY_MAX_SLOTS":     "3",
			"WORKEY_MIN_DELAY":     "100ms",
			"WORKEY_JITTER":        "100ms",
			"WORKEY_PUBLIC_HEALTH": "false",
		}),
	)
	if err != nil {
		t.Fatalf("parseConfig failed: %v", err)
	}
	if cfg.MaxSlots != 8 {
		t.Fatalf("MaxSlots = %d, want 8", cfg.MaxSlots)
	}
	if cfg.MinDelay != 250*time.Millisecond || cfg.Jitter != 750*time.Millisecond {
		t.Fatalf("MinDelay/Jitter = (%v, %v), want (250ms, 750ms)", cfg.MinDelay, cfg.Jitter)
	}
	if !cfg.PublicHealth {
		t.Fatalf("PublicHealth = false, want true")
	}

	// Env WORKEY_PUBLIC_HEALTH=1
	cfg, err = parseConfig(
		[]string{"-chrome-ws", testChromeWS},
		mapEnv(map[string]string{
			"WORKEY_SECRET":        testSecret,
			"WORKEY_PUBLIC_HEALTH": "1",
		}),
	)
	if err != nil || !cfg.PublicHealth {
		t.Fatalf("PublicHealth from env = (%v, %v), want (true, nil)", cfg.PublicHealth, err)
	}

	// Out-of-bounds max-slots and invalid durations
	badCases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{name: "slots 0", args: []string{"-max-slots", "0", "-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret}},
		{name: "slots 9", args: []string{"-max-slots", "9", "-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret}},
		{name: "env slots non-int", args: []string{"-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret, "WORKEY_MAX_SLOTS": "abc"}},
		{name: "bad min-delay", args: []string{"-min-delay", "soon", "-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret}},
		{name: "negative min-delay", args: []string{"-min-delay", "-10ms", "-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret}},
		{name: "bad jitter", args: []string{"-jitter", "nope", "-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret}},
		{name: "negative jitter", args: []string{"-jitter", "-1ms", "-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret}},
		{name: "bad public-health env", args: []string{"-chrome-ws", testChromeWS}, env: map[string]string{"WORKEY_SECRET": testSecret, "WORKEY_PUBLIC_HEALTH": "maybe"}},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseConfig(tc.args, mapEnv(tc.env)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParseConfigDiscoverWS(t *testing.T) {
	xdgDir := t.TempDir()
	chromeDir := filepath.Join(xdgDir, "google-chrome")
	if err := os.MkdirAll(chromeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	portFile := filepath.Join(chromeDir, "DevToolsActivePort")
	if err := os.WriteFile(portFile, []byte("9333\n/devtools/browser/auto-discovered\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := parseConfig(nil, mapEnv(map[string]string{
		"WORKEY_SECRET":   testSecret,
		"XDG_CONFIG_HOME": xdgDir,
	}))
	if err != nil {
		t.Fatalf("parseConfig with DevToolsActivePort failed: %v", err)
	}
	want := "ws://127.0.0.1:9333/devtools/browser/auto-discovered"
	if cfg.ChromeWS != want {
		t.Fatalf("ChromeWS = %q, want %q", cfg.ChromeWS, want)
	}

	// Missing DevToolsActivePort without -chrome-ws must fail.
	if _, err := parseConfig(nil, mapEnv(map[string]string{
		"WORKEY_SECRET": testSecret,
	})); err == nil {
		t.Fatalf("expected error when DevToolsActivePort is missing and -chrome-ws is unset")
	}
}

func TestRunWithReadyTCPAndUnix(t *testing.T) {
	t.Run("ephemeral TCP", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ready := make(chan net.Addr, 1)
		errCh := make(chan error, 1)

		go func() {
			errCh <- runWithReady(ctx, []string{
				"-listen", "127.0.0.1:0",
				"-chrome-ws", testChromeWS,
			}, mapEnv(map[string]string{
				"WORKEY_SECRET": testSecret,
			}), io.Discard, ready)
		}()

		var addr net.Addr
		select {
		case addr = <-ready:
		case err := <-errCh:
			t.Fatalf("runWithReady exited early: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for server ready")
		}

		req, err := http.NewRequest(http.MethodGet, "http://"+addr.String()+"/v1/health", nil)
		if err != nil {
			t.Fatal(err)
		}
		server.SignRequest(req, testSecret, nil, time.Now())

		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET /v1/health failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
		}

		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatalf("decode health JSON: %v", err)
		}
		if payload["ok"] != true {
			t.Fatalf("unexpected health payload: %v", payload)
		}

		cancel()
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatalf("shutdown returned error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for TCP server shutdown")
		}
	})

	t.Run("unix domain socket", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "workey.sock")

		// Create a stale socket first to verify openListener cleans it up.
		staleLn, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		// Close without unlink? Go unlinks on Close, so re-create via Syscall or check file creation.
		// Actually SetUnlinkOnClose(false) preserves the stale socket file!
		staleLn.(*net.UnixListener).SetUnlinkOnClose(false)
		_ = staleLn.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ready := make(chan net.Addr, 1)
		errCh := make(chan error, 1)

		go func() {
			errCh <- runWithReady(ctx, []string{
				"-listen", "unix://" + sockPath,
				"-chrome-ws", testChromeWS,
				"-public-health",
			}, mapEnv(map[string]string{
				"WORKEY_SECRET": testSecret,
			}), io.Discard, ready)
		}()

		select {
		case <-ready:
		case err := <-errCh:
			t.Fatalf("runWithReady exited early: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for unix server ready")
		}

		info, err := os.Stat(sockPath)
		if err != nil {
			t.Fatalf("stat socket: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("socket perm = %o, want 0600", perm)
		}

		client := &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
				},
			},
		}
		resp, err := client.Get("http://unix/v1/health")
		if err != nil {
			t.Fatalf("GET /v1/health over unix socket failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
		}

		cancel()
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatalf("shutdown returned error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for unix server shutdown")
		}

		if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
			t.Fatalf("expected socket %q to be removed on shutdown, stat err = %v", sockPath, err)
		}
	})
}
