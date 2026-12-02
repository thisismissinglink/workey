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

const testSecret = "0123456789abcdef0123456789abcdef" // 32 chars

func mapEnv(m map[string]string) func(string) string {
	return func(k string) string {
		return m[k]
	}
}

func TestParseConfigDefaultsAndEnvOverrides(t *testing.T) {
	cfg, err := parseConfig(nil, mapEnv(map[string]string{
		"WORKEY_SECRET": "  " + testSecret + "  ",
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
	if cfg.SessionsFile != "" {
		t.Fatalf("SessionsFile = %q, want empty", cfg.SessionsFile)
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
			_, err := parseConfig(nil, mapEnv(map[string]string{"WORKEY_SECRET": tc.secret}))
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
			args:    []string{"-listen", "127.0.0.1:9090"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "ipv6 loopback",
			args:    []string{"-listen", "[::1]:9090"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "localhost loopback",
			args:    []string{"-listen", "localhost:9090"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "non-loopback rejected by default",
			args:    []string{"-listen", "0.0.0.0:9090"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: true,
		},
		{
			name:    "empty host non-loopback rejected by default",
			args:    []string{"-listen", ":9090"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: true,
		},
		{
			name:    "non-loopback allowed via flag",
			args:    []string{"-listen", "0.0.0.0:9090", "-allow-non-loopback"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name: "non-loopback allowed via env",
			env: map[string]string{
				"WORKEY_SECRET":             testSecret,
				"WORKEY_LISTEN":             "0.0.0.0:9090",
				"WORKEY_ALLOW_NON_LOOPBACK": "1",
			},
			wantErr: false,
		},
		{
			name:    "unix socket allowed",
			args:    []string{"-listen", "unix:///tmp/workey.sock"},
			env:     map[string]string{"WORKEY_SECRET": testSecret},
			wantErr: false,
		},
		{
			name:    "empty unix socket rejected",
			args:    []string{"-listen", "unix://"},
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

func TestParseConfigSessionsAndPublicHealth(t *testing.T) {
	cfg, err := parseConfig(
		[]string{"-sessions", "/tmp/flag-sessions.jsonl", "-public-health"},
		mapEnv(map[string]string{
			"WORKEY_SECRET":        testSecret,
			"WORKEY_SESSIONS_FILE": "/tmp/env-sessions.jsonl",
			"WORKEY_PUBLIC_HEALTH": "false",
		}),
	)
	if err != nil {
		t.Fatalf("parseConfig failed: %v", err)
	}
	if cfg.SessionsFile != "/tmp/flag-sessions.jsonl" {
		t.Fatalf("SessionsFile = %q, want /tmp/flag-sessions.jsonl", cfg.SessionsFile)
	}
	if !cfg.PublicHealth {
		t.Fatalf("PublicHealth = false, want true")
	}

	cfg, err = parseConfig(
		nil,
		mapEnv(map[string]string{
			"WORKEY_SECRET":        testSecret,
			"WORKEY_SESSIONS_FILE": "  /tmp/env-sessions.jsonl  ",
			"WORKEY_PUBLIC_HEALTH": "1",
		}),
	)
	if err != nil {
		t.Fatalf("parseConfig from env failed: %v", err)
	}
	if cfg.SessionsFile != "/tmp/env-sessions.jsonl" {
		t.Fatalf("SessionsFile from env = %q, want /tmp/env-sessions.jsonl", cfg.SessionsFile)
	}
	if !cfg.PublicHealth {
		t.Fatalf("PublicHealth from env = false, want true")
	}

	if _, err := parseConfig(nil, mapEnv(map[string]string{
		"WORKEY_SECRET":        testSecret,
		"WORKEY_PUBLIC_HEALTH": "maybe",
	})); err == nil {
		t.Fatalf("expected error for invalid WORKEY_PUBLIC_HEALTH")
	}
}

func writeTempSessionsFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.jsonl")
	content := "{\"id\":\"s1\",\"li_at\":\"li_at_1\",\"jsessionid\":\"ajax:111\"}\n" +
		"{\"id\":\"s2\",\"li_at\":\"li_at_2\",\"jsessionid\":\"ajax:222\"}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp sessions file: %v", err)
	}
	return path
}

func doSignedGET(t *testing.T, client *http.Client, url string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request %s: %v", url, err)
	}
	server.SignRequest(req, testSecret, nil, time.Now())

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s failed: %v", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response %s: %v", url, err)
	}
	return resp.StatusCode, body
}

func assertHealthAndOperations(t *testing.T, client *http.Client, baseURL string, wantSessions int) {
	t.Helper()

	status, body := doSignedGET(t, client, baseURL+"/v1/health")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/health status = %d, body = %s", status, body)
	}

	var health struct {
		OK              bool   `json:"ok"`
		State           string `json:"state"`
		SessionsTotal   int    `json:"sessions_total"`
		SessionsHealthy int    `json:"sessions_healthy"`
		ScriptsDigest   string `json:"scripts_digest"`
		OperationsCount int    `json:"operations_count"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		t.Fatalf("decode /v1/health JSON: %v (body=%s)", err, body)
	}
	if !health.OK {
		t.Fatalf("health ok = false, body = %s", body)
	}
	if health.State != "healthy" {
		t.Fatalf("health state = %q, want healthy", health.State)
	}
	if health.SessionsTotal != wantSessions || health.SessionsHealthy != wantSessions {
		t.Fatalf("health sessions = (%d total, %d healthy), want (%d, %d)", health.SessionsTotal, health.SessionsHealthy, wantSessions, wantSessions)
	}
	if health.ScriptsDigest == "" {
		t.Fatalf("health scripts_digest is empty")
	}
	if health.OperationsCount != 57 {
		t.Fatalf("health operations_count = %d, want 57", health.OperationsCount)
	}

	status, body = doSignedGET(t, client, baseURL+"/v1/operations")
	if status != http.StatusOK {
		t.Fatalf("GET /v1/operations status = %d, body = %s", status, body)
	}

	var opsResp struct {
		Pack          string            `json:"pack"`
		PackVersion   string            `json:"pack_version"`
		ScriptsDigest string            `json:"scripts_digest"`
		Operations    []json.RawMessage `json:"operations"`
	}
	if err := json.Unmarshal(body, &opsResp); err != nil {
		t.Fatalf("decode /v1/operations JSON: %v (body=%s)", err, body)
	}
	if opsResp.Pack != "linkedin" {
		t.Fatalf("operations pack = %q, want linkedin", opsResp.Pack)
	}
	if opsResp.PackVersion == "" {
		t.Fatalf("operations pack_version is empty")
	}
	if opsResp.ScriptsDigest == "" {
		t.Fatalf("operations scripts_digest is empty")
	}
	if len(opsResp.Operations) != 57 {
		t.Fatalf("len(operations) = %d, want 57", len(opsResp.Operations))
	}
}

func TestRunWithReadyTCPAndUnix(t *testing.T) {
	t.Run("ephemeral TCP with sessions file", func(t *testing.T) {
		sessionsPath := writeTempSessionsFile(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ready := make(chan net.Addr, 1)
		errCh := make(chan error, 1)

		go func() {
			errCh <- runWithReady(ctx, []string{
				"-listen", "127.0.0.1:0",
				"-sessions", sessionsPath,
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

		client := &http.Client{Timeout: 5 * time.Second}
		assertHealthAndOperations(t, client, "http://"+addr.String(), 2)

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

	t.Run("unix domain socket with sessions file", func(t *testing.T) {
		sessionsPath := writeTempSessionsFile(t)
		sockPath := filepath.Join(t.TempDir(), "workey.sock")

		// Create a stale socket first to verify openListener cleans it up.
		staleLn, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		staleLn.(*net.UnixListener).SetUnlinkOnClose(false)
		_ = staleLn.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		ready := make(chan net.Addr, 1)
		errCh := make(chan error, 1)

		go func() {
			errCh <- runWithReady(ctx, []string{
				"-listen", "unix://" + sockPath,
				"-sessions", sessionsPath,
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

		// Verify unauthenticated /v1/health succeeds when -public-health is enabled.
		pubResp, err := client.Get("http://unix/v1/health")
		if err != nil {
			t.Fatalf("public GET /v1/health over unix socket failed: %v", err)
		}
		_ = pubResp.Body.Close()
		if pubResp.StatusCode != http.StatusOK {
			t.Fatalf("public /v1/health status = %d, want 200", pubResp.StatusCode)
		}

		assertHealthAndOperations(t, client, "http://unix", 2)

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
