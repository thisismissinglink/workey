package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/clysnelzum/workey/docs"
	"github.com/clysnelzum/workey/internal/contract"
	"github.com/clysnelzum/workey/internal/pool"
	"github.com/clysnelzum/workey/internal/runtime"
	"github.com/clysnelzum/workey/internal/transport"
	"github.com/clysnelzum/workey/packs"
)

const testSecret = "0123456789abcdef0123456789abcdef" // 32 chars

type stubExecutor struct {
	executeFn         func(ctx context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error)
	registerSessionFn func(ctx context.Context, sess pool.Session, ttl time.Duration) (string, json.RawMessage, error)
	deleteSessionFn   func(id string) bool
	ops               []contract.OperationInfo
	health            pool.Health
	scriptsDigest     string
}

func (s *stubExecutor) Execute(ctx context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error) {
	if s.executeFn != nil {
		return s.executeFn(ctx, req)
	}
	return contract.ExecuteResult{Data: json.RawMessage(`{}`)}, nil
}

func (s *stubExecutor) RegisterSession(ctx context.Context, sess pool.Session, ttl time.Duration) (string, json.RawMessage, error) {
	if s.registerSessionFn != nil {
		return s.registerSessionFn(ctx, sess, ttl)
	}
	return "usr_stub", json.RawMessage(`{"valid":true}`), nil
}

func (s *stubExecutor) DeleteSession(id string) bool {
	if s.deleteSessionFn != nil {
		return s.deleteSessionFn(id)
	}
	return false
}

func (s *stubExecutor) Operations() []contract.OperationInfo {
	return s.ops
}

func (s *stubExecutor) Health() pool.Health {
	return s.health
}

func (s *stubExecutor) ScriptsDigest() string {
	return s.scriptsDigest
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type rewriteHostClient struct {
	targetBase *url.URL
	inner      transport.Client
}

func (c *rewriteHostClient) Do(ctx context.Context, req transport.Request) (transport.Response, error) {
	parsed, err := url.Parse(req.URL)
	if err != nil {
		return transport.Response{}, err
	}
	parsed.Scheme = c.targetBase.Scheme
	parsed.Host = c.targetBase.Host
	req.URL = parsed.String()
	return c.inner.Do(ctx, req)
}

func newTestServer(t *testing.T, opts ...func(*Config)) http.Handler {
	t.Helper()
	fixedNow := time.Unix(1700000000, 0)
	cfg := Config{
		Secret: testSecret,
		Executor: &stubExecutor{
			scriptsDigest: "sha256:abc123",
			health: pool.Health{
				Total:        2,
				Healthy:      2,
				Cooldown:     0,
				Unhealthy:    0,
				ActiveLeases: 1,
				UserSessions: 0,
			},
			ops: []contract.OperationInfo{
				{
					Name:         "auth.validate",
					Auth:         runtime.AuthUser,
					Script:       "auth.js",
					ScriptDigest: "sha256:def456",
					Description:  "Validate session",
				},
			},
		},
		PackName:     "linkedin",
		PackVersion:  "2.0.0",
		OpenAPISpec:  []byte(`{"openapi":"3.1.0","info":{"title":"workey API"}}`),
		PublicHealth: false,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:          func() time.Time { return fixedNow },
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	return h
}

func doSignedRequest(t *testing.T, h http.Handler, method, path string, body []byte, now time.Time) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	SignRequest(req, testSecret, body, now)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeErrorResponse(t *testing.T, rec *httptest.ResponseRecorder) errorEnvelope {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("failed to decode error JSON %q: %v", rec.Body.String(), err)
	}
	return env
}

func TestNewConfigValidation(t *testing.T) {
	if _, err := New(Config{Secret: "short", Executor: &stubExecutor{}}); err == nil {
		t.Fatal("expected error for short secret")
	}
	if _, err := New(Config{Secret: testSecret, Executor: nil}); err == nil {
		t.Fatal("expected error for nil executor")
	}
}

func TestHMACAuth(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)
	h := newTestServer(t, func(cfg *Config) {
		cfg.Now = func() time.Time { return fixedNow }
	})

	t.Run("valid signature", func(t *testing.T) {
		rec := doSignedRequest(t, h, http.MethodGet, "/v1/operations", nil, fixedNow)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/operations", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		env := decodeErrorResponse(t, rec)
		if env.Error.Code != "unauthorized" || env.Error.Retryable {
			t.Fatalf("unexpected error envelope: %+v", env)
		}
	})

	t.Run("missing signature header only", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/operations", nil)
		req.Header.Set(HeaderTimestamp, strconv.FormatInt(fixedNow.Unix(), 10))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("invalid timestamp format", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/operations", nil)
		req.Header.Set(HeaderTimestamp, "not-a-number")
		req.Header.Set(HeaderSignature, SignPayload(testSecret, http.MethodGet, "/v1/operations", "not-a-number", nil))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("replay window boundaries", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			offset time.Duration
			want   int
		}{
			{name: "exact -60s", offset: -60 * time.Second, want: http.StatusOK},
			{name: "exact +60s", offset: 60 * time.Second, want: http.StatusOK},
			{name: "expired -61s", offset: -61 * time.Second, want: http.StatusUnauthorized},
			{name: "future +61s", offset: 61 * time.Second, want: http.StatusUnauthorized},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := doSignedRequest(t, h, http.MethodGet, "/v1/operations", nil, fixedNow.Add(tc.offset))
				if rec.Code != tc.want {
					t.Fatalf("status = %d, want %d", rec.Code, tc.want)
				}
			})
		}
	})

	t.Run("tampered body", func(t *testing.T) {
		origBody := []byte(`{"operation":"auth.validate"}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/execute", bytes.NewReader([]byte(`{"operation":"feed.list"}`)))
		SignRequest(req, testSecret, origBody, fixedNow)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("tampered path", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
		ts := strconv.FormatInt(fixedNow.Unix(), 10)
		req.Header.Set(HeaderTimestamp, ts)
		req.Header.Set(HeaderSignature, SignPayload(testSecret, http.MethodGet, "/v1/operations", ts, nil))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("public health true vs false", func(t *testing.T) {
		privateHealth := newTestServer(t, func(cfg *Config) {
			cfg.PublicHealth = false
			cfg.Now = func() time.Time { return fixedNow }
		})
		req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
		rec := httptest.NewRecorder()
		privateHealth.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("PublicHealth=false status = %d, want 401", rec.Code)
		}

		publicHealth := newTestServer(t, func(cfg *Config) {
			cfg.PublicHealth = true
			cfg.Now = func() time.Time { return fixedNow }
		})
		req = httptest.NewRequest(http.MethodGet, "/v1/health", nil)
		rec = httptest.NewRecorder()
		publicHealth.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PublicHealth=true status = %d, want 200", rec.Code)
		}

		// Non-GET on /v1/health must still require auth even when PublicHealth=true.
		reqPost := httptest.NewRequest(http.MethodPost, "/v1/health", nil)
		recPost := httptest.NewRecorder()
		publicHealth.ServeHTTP(recPost, reqPost)
		if recPost.Code != http.StatusUnauthorized {
			t.Fatalf("POST /v1/health without HMAC status = %d, want 401", recPost.Code)
		}
	})

	t.Run("body exceeding 1 MiB rejected", func(t *testing.T) {
		oversized := bytes.Repeat([]byte("a"), maxAuthBodyBytes+1)
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", oversized, fixedNow)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", rec.Code)
		}
	})
}

func TestReadEndpointsAndHeaders(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)

	t.Run("health healthy empty pool and degraded", func(t *testing.T) {
		exec := &stubExecutor{
			scriptsDigest: "sha256:abc123",
			ops: []contract.OperationInfo{
				{Name: "jobs.search", Auth: runtime.AuthNone, Script: "jobs_guest.js", ScriptDigest: "sha256:111"},
			},
			health: pool.Health{
				Total:        3,
				Healthy:      1,
				Cooldown:     1,
				Unhealthy:    1,
				ActiveLeases: 2,
				UserSessions: 4,
			},
		}
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = exec
			cfg.PublicHealth = true
		})

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}

		var body struct {
			OK                bool   `json:"ok"`
			State             string `json:"state"`
			SessionsTotal     int    `json:"sessions_total"`
			SessionsHealthy   int    `json:"sessions_healthy"`
			SessionsCooldown  int    `json:"sessions_cooldown"`
			SessionsUnhealthy int    `json:"sessions_unhealthy"`
			ActiveLeases      int    `json:"active_leases"`
			UserSessions      int    `json:"user_sessions"`
			ScriptsDigest     string `json:"scripts_digest"`
			OperationsCount   int    `json:"operations_count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.OK || body.State != "healthy" ||
			body.SessionsTotal != 3 || body.SessionsHealthy != 1 ||
			body.SessionsCooldown != 1 || body.SessionsUnhealthy != 1 ||
			body.ActiveLeases != 2 || body.UserSessions != 4 ||
			body.ScriptsDigest != "sha256:abc123" || body.OperationsCount != 1 {
			t.Fatalf("unexpected health body: %+v", body)
		}

		// Empty pool (Total == 0) is healthy (guest/user mode).
		exec.health = pool.Health{Total: 0, Healthy: 0, UserSessions: 1}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.OK || body.State != "healthy" || body.UserSessions != 1 {
			t.Fatalf("unexpected empty-pool health body: %+v", body)
		}

		// Non-empty pool with 0 healthy sessions is degraded.
		exec.health = pool.Health{Total: 2, Healthy: 0, Cooldown: 1, Unhealthy: 1}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.OK || body.State != "degraded" || body.SessionsCooldown != 1 || body.SessionsUnhealthy != 1 {
			t.Fatalf("unexpected degraded health body: %+v", body)
		}
	})

	t.Run("operations", func(t *testing.T) {
		h := newTestServer(t)
		rec := doSignedRequest(t, h, http.MethodGet, "/v1/operations", nil, fixedNow)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			Pack          string                   `json:"pack"`
			PackVersion   string                   `json:"pack_version"`
			ScriptsDigest string                   `json:"scripts_digest"`
			Operations    []contract.OperationInfo `json:"operations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Pack != "linkedin" || body.PackVersion != "2.0.0" || body.ScriptsDigest != "sha256:abc123" ||
			len(body.Operations) != 1 || body.Operations[0].Name != "auth.validate" {
			t.Fatalf("unexpected operations response: %+v", body)
		}
	})

	t.Run("openapi.json", func(t *testing.T) {
		spec := []byte(`{"openapi":"3.1.0","paths":{"/v1/health":{}}}`)
		h := newTestServer(t, func(cfg *Config) {
			cfg.OpenAPISpec = spec
		})
		rec := doSignedRequest(t, h, http.MethodGet, "/v1/openapi.json", nil, fixedNow)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", ct)
		}
		if !bytes.Equal(rec.Body.Bytes(), spec) {
			t.Fatalf("body = %q, want %q", rec.Body.String(), string(spec))
		}
	})

	t.Run("method not allowed and not found", func(t *testing.T) {
		h := newTestServer(t)
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/operations", []byte("{}"), fixedNow)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != http.MethodGet {
			t.Fatalf("Allow = %q, want GET", allow)
		}
		env := decodeErrorResponse(t, rec)
		if env.Error.Code != "method_not_allowed" {
			t.Fatalf("code = %q, want method_not_allowed", env.Error.Code)
		}

		for _, missingPath := range []string{"/v1/does-not-exist", "/v1/login", "/v1/sessions/", "/v1/sessions/a/b"} {
			rec404 := doSignedRequest(t, h, http.MethodGet, missingPath, nil, fixedNow)
			if rec404.Code != http.StatusNotFound {
				t.Fatalf("path=%s status = %d, want 404", missingPath, rec404.Code)
			}
			env404 := decodeErrorResponse(t, rec404)
			if env404.Error.Code != contract.CodeNotFound {
				t.Fatalf("path=%s code = %q, want not_found", missingPath, env404.Error.Code)
			}
		}
	})

	t.Run("panic recovery", func(t *testing.T) {
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				executeFn: func(context.Context, contract.ExecuteRequest) (contract.ExecuteResult, error) {
					panic("boom")
				},
			}
		})
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", []byte(`{"operation":"auth.validate"}`), fixedNow)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		env := decodeErrorResponse(t, rec)
		if env.Error.Code != contract.CodeInternalError {
			t.Fatalf("code = %q, want internal_error", env.Error.Code)
		}
	})
}

func TestExecuteEndpoint(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)

	t.Run("execute success", func(t *testing.T) {
		var gotReq contract.ExecuteRequest
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				executeFn: func(_ context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error) {
					gotReq = req
					return contract.ExecuteResult{
						Operation:    req.Operation,
						Script:       "profile.js",
						ScriptDigest: "sha256:111",
						DurationMS:   42,
						Data:         json.RawMessage(`{"name":"Ada"}`),
					}, nil
				},
			}
		})

		body := []byte(`{"operation":"profile.get","params":{"slug":"ada"},"session_id":"usr_123"}`)
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", body, fixedNow)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if gotReq.Operation != "profile.get" || gotReq.Params["slug"] != "ada" || gotReq.SessionID != "usr_123" {
			t.Fatalf("unexpected decoded request: %+v", gotReq)
		}
		var res contract.ExecuteResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Operation != "profile.get" || res.Script != "profile.js" || string(res.Data) != `{"name":"Ada"}` {
			t.Fatalf("unexpected response: %+v", res)
		}
	})

	t.Run("execute rejects unknown fields missing operation and trailing data", func(t *testing.T) {
		h := newTestServer(t)
		for _, raw := range [][]byte{
			[]byte(`{"operation":"auth.validate","extra":true}`),
			[]byte(`{"operation":"auth.validate"}{"x":1}`),
			[]byte(`{"operation":"   "}`),
			[]byte(`{}`),
			[]byte(`{`),
			[]byte(``),
		} {
			rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", raw, fixedNow)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body=%q status = %d, want 400", string(raw), rec.Code)
			}
			env := decodeErrorResponse(t, rec)
			if env.Error.Code != contract.CodeInvalidParams {
				t.Fatalf("body=%q code = %q, want invalid_params", string(raw), env.Error.Code)
			}
		}
	})

	t.Run("execute contract error mappings", func(t *testing.T) {
		cases := []struct {
			code      string
			wantHTTP  int
			retryable bool
		}{
			{code: contract.CodeInvalidParams, wantHTTP: http.StatusBadRequest, retryable: false},
			{code: contract.CodeUnknownOperation, wantHTTP: http.StatusNotFound, retryable: false},
			{code: contract.CodeNotFound, wantHTTP: http.StatusNotFound, retryable: false},
			{code: contract.CodeSessionNotFound, wantHTTP: http.StatusUnauthorized, retryable: false},
			{code: contract.CodeAuthRequired, wantHTTP: http.StatusUnauthorized, retryable: false},
			{code: contract.CodeRateLimited, wantHTTP: http.StatusTooManyRequests, retryable: true},
			{code: contract.CodeNoAvailableSession, wantHTTP: http.StatusServiceUnavailable, retryable: true},
			{code: contract.CodeContractViolation, wantHTTP: http.StatusBadGateway, retryable: false},
			{code: contract.CodeTimeout, wantHTTP: http.StatusGatewayTimeout, retryable: true},
			{code: contract.CodeUpstreamError, wantHTTP: http.StatusBadGateway, retryable: true},
			{code: contract.CodeInternalError, wantHTTP: http.StatusInternalServerError, retryable: false},
		}

		for _, tc := range cases {
			t.Run(tc.code, func(t *testing.T) {
				h := newTestServer(t, func(cfg *Config) {
					cfg.Executor = &stubExecutor{
						executeFn: func(context.Context, contract.ExecuteRequest) (contract.ExecuteResult, error) {
							return contract.ExecuteResult{}, contract.NewError(tc.code, "boom")
						},
					}
				})
				rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", []byte(`{"operation":"auth.validate"}`), fixedNow)
				if rec.Code != tc.wantHTTP {
					t.Fatalf("status = %d, want %d", rec.Code, tc.wantHTTP)
				}
				env := decodeErrorResponse(t, rec)
				if env.Error.Code != tc.code || env.Error.Retryable != tc.retryable {
					t.Fatalf("error = %+v, want code=%s retryable=%v", env.Error, tc.code, tc.retryable)
				}
			})
		}
	})
}

func TestSessionsEndpoints(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)

	t.Run("create session success", func(t *testing.T) {
		var gotSess pool.Session
		var gotTTL time.Duration
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				registerSessionFn: func(_ context.Context, sess pool.Session, ttl time.Duration) (string, json.RawMessage, error) {
					gotSess = sess
					gotTTL = ttl
					return "usr_abcdef1234", json.RawMessage(`{"valid":true,"member_id":"42"}`), nil
				},
			}
		})

		body := []byte(`{"li_at":"AQED_li","jsessionid":"ajax:999","bcookie":"bc_val","bscookie":"bsc_val","proxy":"socks5://127.0.0.1:1080","user_agent":"CustomUA/1.0","ttl_seconds":3600}`)
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/sessions", body, fixedNow)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
		}
		if gotSess.LiAt != "AQED_li" || gotSess.JSESSIONID != "ajax:999" ||
			gotSess.BCookie != "bc_val" || gotSess.BSCookie != "bsc_val" ||
			gotSess.Proxy != "socks5://127.0.0.1:1080" || gotSess.UserAgent != "CustomUA/1.0" ||
			gotTTL != time.Hour {
			t.Fatalf("unexpected decoded session=%+v ttl=%v", gotSess, gotTTL)
		}

		var res struct {
			SessionID string          `json:"session_id"`
			Account   json.RawMessage `json:"account"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.SessionID != "usr_abcdef1234" || string(res.Account) != `{"valid":true,"member_id":"42"}` {
			t.Fatalf("unexpected response: %+v", res)
		}
	})

	t.Run("create session defaults non-positive ttl to zero", func(t *testing.T) {
		var gotTTL time.Duration
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				registerSessionFn: func(_ context.Context, _ pool.Session, ttl time.Duration) (string, json.RawMessage, error) {
					gotTTL = ttl
					return "usr_default", nil, nil
				},
			}
		})

		rec := doSignedRequest(t, h, http.MethodPost, "/v1/sessions", []byte(`{"li_at":"li","jsessionid":"js"}`), fixedNow)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
		}
		if gotTTL != 0 {
			t.Fatalf("ttl = %v, want 0", gotTTL)
		}
	})

	t.Run("create session validation errors", func(t *testing.T) {
		h := newTestServer(t)
		tooBigTTL, _ := json.Marshal(map[string]any{
			"li_at":       "li",
			"jsessionid":  "js",
			"ttl_seconds": int64(math.MaxInt64/int64(time.Second)) + 1,
		})
		for _, raw := range [][]byte{
			[]byte(`{"li_at":"li","jsessionid":"js","extra":1}`),
			[]byte(`{"li_at":"li"}`),
			[]byte(`{"jsessionid":"js"}`),
			[]byte(`{"li_at":" ","jsessionid":"js"}`),
			[]byte(`{"li_at":"li","jsessionid":"js"}{}`),
			[]byte(``),
			tooBigTTL,
		} {
			rec := doSignedRequest(t, h, http.MethodPost, "/v1/sessions", raw, fixedNow)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body=%q status = %d, want 400", string(raw), rec.Code)
			}
			env := decodeErrorResponse(t, rec)
			if env.Error.Code != contract.CodeInvalidParams {
				t.Fatalf("body=%q code = %q, want invalid_params", string(raw), env.Error.Code)
			}
		}
	})

	t.Run("create session mapped executor errors", func(t *testing.T) {
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				registerSessionFn: func(context.Context, pool.Session, time.Duration) (string, json.RawMessage, error) {
					return "", nil, contract.NewError(contract.CodeAuthRequired, "invalid cookies")
				},
			}
		})
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/sessions", []byte(`{"li_at":"bad","jsessionid":"js"}`), fixedNow)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		env := decodeErrorResponse(t, rec)
		if env.Error.Code != contract.CodeAuthRequired {
			t.Fatalf("code = %q, want auth_required", env.Error.Code)
		}
	})

	t.Run("delete session found, not found, and method check", func(t *testing.T) {
		active := map[string]bool{"usr_123": true}
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				deleteSessionFn: func(id string) bool {
					if active[id] {
						delete(active, id)
						return true
					}
					return false
				},
			}
		})

		recMethod := doSignedRequest(t, h, http.MethodGet, "/v1/sessions/usr_123", nil, fixedNow)
		if recMethod.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET /v1/sessions/usr_123 status = %d, want 405", recMethod.Code)
		}
		if allow := recMethod.Header().Get("Allow"); allow != http.MethodDelete {
			t.Fatalf("Allow = %q, want DELETE", allow)
		}

		recDel := doSignedRequest(t, h, http.MethodDelete, "/v1/sessions/usr_123", nil, fixedNow)
		if recDel.Code != http.StatusOK {
			t.Fatalf("DELETE /v1/sessions/usr_123 status = %d, want 200; body=%s", recDel.Code, recDel.Body.String())
		}
		var delBody struct {
			Deleted bool `json:"deleted"`
		}
		if err := json.Unmarshal(recDel.Body.Bytes(), &delBody); err != nil {
			t.Fatal(err)
		}
		if !delBody.Deleted {
			t.Fatalf("deleted = false, want true")
		}

		recMissing := doSignedRequest(t, h, http.MethodDelete, "/v1/sessions/usr_123", nil, fixedNow)
		if recMissing.Code != http.StatusNotFound {
			t.Fatalf("second DELETE status = %d, want 404; body=%s", recMissing.Code, recMissing.Body.String())
		}
		env := decodeErrorResponse(t, recMissing)
		if env.Error.Code != contract.CodeSessionNotFound || env.Error.Retryable {
			t.Fatalf("unexpected error envelope: %+v", env)
		}
	})
}

func TestMediaEndpointAndFetcher(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)

	t.Run("valid mocked licdn fetch and content-type sanitization", func(t *testing.T) {
		cases := []struct {
			name       string
			url        string
			upstreamCT string
			wantCT     string
			payload    []byte
		}{
			{
				name:       "media.licdn.com jpeg with params",
				url:        "https://media.licdn.com/dms/image/avatar.jpg",
				upstreamCT: "image/jpeg; charset=utf-8",
				wantCT:     "image/jpeg",
				payload:    []byte("jpeg-bytes"),
			},
			{
				name:       "static.licdn.com video",
				url:        "https://static.licdn.com/video/clip.mp4",
				upstreamCT: "VIDEO/MP4",
				wantCT:     "video/mp4",
				payload:    []byte("mp4-bytes"),
			},
			{
				name:       "licdn.com pdf",
				url:        "https://licdn.com/doc.pdf",
				upstreamCT: "application/pdf",
				wantCT:     "application/pdf",
				payload:    []byte("%PDF-1.7"),
			},
			{
				name:       "unsafe html sanitized to octet-stream",
				url:        "https://media.licdn.com/evil.html",
				upstreamCT: "text/html; charset=utf-8",
				wantCT:     "application/octet-stream",
				payload:    []byte("<script>alert(1)</script>"),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fetcher := NewMediaFetcher(WithMediaHTTPClient(&http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{tc.upstreamCT}},
							Body:       io.NopCloser(bytes.NewReader(tc.payload)),
						}, nil
					}),
				}))

				h := newTestServer(t, func(cfg *Config) {
					cfg.Media = fetcher
				})

				body, _ := json.Marshal(map[string]string{"url": tc.url})
				rec := doSignedRequest(t, h, http.MethodPost, "/v1/media", body, fixedNow)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
				}
				if got := rec.Header().Get("Content-Type"); got != tc.wantCT {
					t.Fatalf("Content-Type = %q, want %q", got, tc.wantCT)
				}
				if got := rec.Header().Get("Cache-Control"); got != "private, max-age=300" {
					t.Fatalf("Cache-Control = %q, want private, max-age=300", got)
				}
				if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
					t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
				}
				if !bytes.Equal(rec.Body.Bytes(), tc.payload) {
					t.Fatalf("body = %q, want %q", rec.Body.Bytes(), tc.payload)
				}
			})
		}
	})

	t.Run("SSRF rejections", func(t *testing.T) {
		var transportCalled atomic.Bool
		fetcher := NewMediaFetcher(WithMediaHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "media.licdn.com" && r.URL.Path == "/redirect-evil" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": []string{"https://evil.com/secret"}},
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}
				if r.URL.Host == "media.licdn.com" && r.URL.Path == "/redirect-http" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": []string{"http://media.licdn.com/insecure"}},
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}
				transportCalled.Store(true)
				return nil, errors.New("should not have reached upstream")
			}),
		}))

		h := newTestServer(t, func(cfg *Config) {
			cfg.Media = fetcher
		})

		disallowed := []string{
			"http://127.0.0.1/secret",
			"https://127.0.0.1/secret",
			"https://[::1]/secret",
			"https://evil.com/image.png",
			"https://notlicdn.com/image.png",
			"http://media.licdn.com/image.png",
			"https://user:pass@media.licdn.com/image.png",
			"https://media.licdn.com/redirect-evil",
			"https://media.licdn.com/redirect-http",
		}
		for _, rawURL := range disallowed {
			body, _ := json.Marshal(map[string]string{"url": rawURL})
			rec := doSignedRequest(t, h, http.MethodPost, "/v1/media", body, fixedNow)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("url=%q status = %d, want 400; body=%s", rawURL, rec.Code, rec.Body.String())
			}
			env := decodeErrorResponse(t, rec)
			if env.Error.Code != "invalid_media_url" {
				t.Fatalf("url=%q code = %q, want invalid_media_url", rawURL, env.Error.Code)
			}
		}
		if transportCalled.Load() {
			t.Fatal("transport was unexpectedly called for disallowed target")
		}
	})

	t.Run("oversized media rejected with 413", func(t *testing.T) {
		fetcher := NewMediaFetcher(
			WithMediaMaxBytes(16),
			WithMediaHTTPClient(&http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode:    http.StatusOK,
						ContentLength: -1,
						Header:        http.Header{"Content-Type": []string{"image/png"}},
						Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("x"), 32))),
					}, nil
				}),
			}),
		)
		h := newTestServer(t, func(cfg *Config) {
			cfg.Media = fetcher
		})
		body := []byte(`{"url":"https://media.licdn.com/big.png"}`)
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/media", body, fixedNow)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body=%s", rec.Code, rec.Body.String())
		}
		env := decodeErrorResponse(t, rec)
		if env.Error.Code != "media_too_large" {
			t.Fatalf("code = %q, want media_too_large", env.Error.Code)
		}
	})

	t.Run("custom allowedHostCheck with TLS test server", func(t *testing.T) {
		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/webp")
			_, _ = w.Write([]byte("webp-ok"))
		}))
		defer tlsSrv.Close()

		fetcher := NewMediaFetcher(
			WithMediaHTTPClient(tlsSrv.Client()),
			WithMediaAllowedHostCheck(func(host string) bool { return host == "127.0.0.1" }),
		)
		data, ct, err := fetcher.Fetch(context.Background(), tlsSrv.URL+"/pic.webp")
		if err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		if ct != "image/webp" || string(data) != "webp-ok" {
			t.Fatalf("got (%q, %q), want (webp-ok, image/webp)", string(data), ct)
		}
	})
}

func TestUnixSocketEndToEndIntegration(t *testing.T) {
	mockLinkedIn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jobs-guest/jobs/api/seeMoreJobPostings/search":
			if r.Header.Get("Cookie") != "" {
				t.Errorf("guest jobs.search unexpectedly sent Cookie: %q", r.Header.Get("Cookie"))
			}
			if got := r.URL.Query().Get("keywords"); got != "golang" {
				t.Errorf("keywords query = %q, want golang", got)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, `<ul>
  <li>
    <div class="base-search-card" data-entity-urn="urn:li:jobPosting:1234567890">
      <a class="base-card__full-link" href="https://www.linkedin.com/jobs/view/1234567890/">
        <span class="sr-only">Senior Go Engineer</span>
      </a>
      <h3 class="base-search-card__title">Senior Go Engineer</h3>
      <h4 class="base-search-card__subtitle">
        <a href="https://www.linkedin.com/company/acme-corp/">Acme Corp</a>
      </h4>
      <span class="job-search-card__location">Remote</span>
      <time datetime="2026-11-30">1 day ago</time>
    </div>
  </li>
</ul>`)

		case "/voyager/api/me":
			cookie := r.Header.Get("Cookie")
			if !strings.Contains(cookie, "li_at=good-li") || r.Header.Get("csrf-token") != "ajax:123456" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"status":401}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
  "data": {
    "plainId": 987654,
    "*miniProfile": "urn:li:fs_miniProfile:ACoAAA123"
  },
  "included": [
    {
      "entityUrn": "urn:li:fs_miniProfile:ACoAAA123",
      "objectUrn": "urn:li:member:987654",
      "publicIdentifier": "ada-lovelace",
      "firstName": "Ada",
      "lastName": "Lovelace",
      "occupation": "Staff Engineer"
    }
  ]
}`)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockLinkedIn.Close()

	targetURL, err := url.Parse(mockLinkedIn.URL)
	if err != nil {
		t.Fatalf("url.Parse(mockLinkedIn.URL): %v", err)
	}

	pack, err := runtime.LoadPack(packs.Embedded, "linkedin")
	if err != nil {
		t.Fatalf("runtime.LoadPack failed: %v", err)
	}
	engine, err := runtime.NewEngine(pack)
	if err != nil {
		t.Fatalf("runtime.NewEngine failed: %v", err)
	}
	sessPool := pool.New([]pool.Session{
		{ID: "pool-1", LiAt: "pool-li", JSESSIONID: "ajax:pool"},
	})

	exec := contract.NewExecutor(engine, sessPool, func(proxyURL string) (transport.Client, error) {
		tlsClient, err := transport.NewTLSClient(
			transport.WithAllowedHosts(targetURL.Hostname()),
			transport.WithInsecureSkipVerify(true),
		)
		if err != nil {
			return nil, err
		}
		return &rewriteHostClient{targetBase: targetURL, inner: tlsClient}, nil
	})

	manifest := pack.Manifest()
	handler, err := New(Config{
		Secret:       testSecret,
		Executor:     exec,
		PackName:     manifest.Name,
		PackVersion:  manifest.Version,
		OpenAPISpec:  docs.OpenAPISpec,
		PublicHealth: true,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("server.New failed: %v", err)
	}

	sockPath := filepath.Join(t.TempDir(), "workey.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen unix failed: %v", err)
	}
	httpSrv := &http.Server{Handler: handler}
	serveErr := make(chan error, 1)
	go func() {
		err := httpSrv.Serve(ln)
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		if err := <-serveErr; err != nil {
			t.Errorf("httpSrv.Serve error: %v", err)
		}
	}()

	unixClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sockPath)
			},
		},
	}

	doUnixSigned := func(method, path string, body []byte) *http.Response {
		t.Helper()
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, "http://unix"+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		SignRequest(req, testSecret, body, time.Now())
		resp, err := unixClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// 1. Public GET /v1/health.
	healthResp, err := unixClient.Get("http://unix/v1/health")
	if err != nil {
		t.Fatalf("GET /v1/health failed: %v", err)
	}
	var healthBody struct {
		OK              bool   `json:"ok"`
		State           string `json:"state"`
		SessionsTotal   int    `json:"sessions_total"`
		SessionsHealthy int    `json:"sessions_healthy"`
		UserSessions    int    `json:"user_sessions"`
		ScriptsDigest   string `json:"scripts_digest"`
		OperationsCount int    `json:"operations_count"`
	}
	if err := json.NewDecoder(healthResp.Body).Decode(&healthBody); err != nil {
		t.Fatal(err)
	}
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK || !healthBody.OK || healthBody.State != "healthy" ||
		healthBody.SessionsTotal != 1 || healthBody.SessionsHealthy != 1 ||
		healthBody.ScriptsDigest != exec.ScriptsDigest() || healthBody.OperationsCount != len(exec.Operations()) {
		t.Fatalf("unexpected health response (%d): %+v", healthResp.StatusCode, healthBody)
	}

	// 2. Signed GET /v1/operations.
	opsResp := doUnixSigned(http.MethodGet, "/v1/operations", nil)
	var opsBody struct {
		Pack          string                   `json:"pack"`
		PackVersion   string                   `json:"pack_version"`
		ScriptsDigest string                   `json:"scripts_digest"`
		Operations    []contract.OperationInfo `json:"operations"`
	}
	if err := json.NewDecoder(opsResp.Body).Decode(&opsBody); err != nil {
		t.Fatal(err)
	}
	_ = opsResp.Body.Close()
	if opsResp.StatusCode != http.StatusOK || opsBody.Pack != "linkedin" || opsBody.PackVersion != "2.1.0" || len(opsBody.Operations) != 57 {
		t.Fatalf("unexpected operations response (%d): %+v", opsResp.StatusCode, opsBody)
	}

	// 3. Guest execution: jobs.search over Unix socket -> Goja runtime -> TLSClient -> mock LinkedIn HTML.
	execResp := doUnixSigned(http.MethodPost, "/v1/execute", []byte(`{"operation":"jobs.search","params":{"q":"golang"}}`))
	if execResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(execResp.Body)
		_ = execResp.Body.Close()
		t.Fatalf("jobs.search status = %d, want 200; body=%s", execResp.StatusCode, string(raw))
	}
	var execRes contract.ExecuteResult
	if err := json.NewDecoder(execResp.Body).Decode(&execRes); err != nil {
		t.Fatal(err)
	}
	_ = execResp.Body.Close()
	if execRes.Operation != "jobs.search" || execRes.Script != "jobs_guest.js" || execRes.ScriptDigest == "" {
		t.Fatalf("unexpected ExecuteResult: %+v", execRes)
	}
	var jobsData struct {
		Items []struct {
			ID       string `json:"id"`
			Title    string `json:"title"`
			Company  string `json:"company"`
			Location string `json:"location"`
		} `json:"items"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal(execRes.Data, &jobsData); err != nil {
		t.Fatal(err)
	}
	if jobsData.Count != 1 || len(jobsData.Items) != 1 ||
		jobsData.Items[0].ID != "1234567890" ||
		jobsData.Items[0].Title != "Senior Go Engineer" ||
		jobsData.Items[0].Company != "Acme Corp" ||
		jobsData.Items[0].Location != "Remote" {
		t.Fatalf("unexpected jobs.search parsed data: %+v", jobsData)
	}

	// 4. POST /v1/sessions rejects invalid credentials via /voyager/api/me.
	badSessResp := doUnixSigned(http.MethodPost, "/v1/sessions", []byte(`{"li_at":"bad-li","jsessionid":"ajax:123456"}`))
	var badSessErr errorEnvelope
	_ = json.NewDecoder(badSessResp.Body).Decode(&badSessErr)
	_ = badSessResp.Body.Close()
	if badSessResp.StatusCode != http.StatusUnauthorized || badSessErr.Error.Code != contract.CodeAuthRequired {
		t.Fatalf("invalid session status=%d err=%+v, want 401 auth_required", badSessResp.StatusCode, badSessErr)
	}

	// 5. POST /v1/sessions registers valid session via /voyager/api/me (201 Created).
	createSessResp := doUnixSigned(http.MethodPost, "/v1/sessions", []byte(`{"li_at":"good-li","jsessionid":"\"ajax:123456\"","ttl_seconds":3600}`))
	if createSessResp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(createSessResp.Body)
		_ = createSessResp.Body.Close()
		t.Fatalf("POST /v1/sessions status = %d, want 201; body=%s", createSessResp.StatusCode, string(raw))
	}
	var created struct {
		SessionID string `json:"session_id"`
		Account   struct {
			Valid            bool   `json:"valid"`
			Authenticated    bool   `json:"authenticated"`
			MemberID         string `json:"member_id"`
			PublicIdentifier string `json:"public_identifier"`
			FullName         string `json:"full_name"`
		} `json:"account"`
	}
	if err := json.NewDecoder(createSessResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	_ = createSessResp.Body.Close()
	if !strings.HasPrefix(created.SessionID, "usr_") || !created.Account.Valid || !created.Account.Authenticated ||
		created.Account.MemberID != "987654" || created.Account.PublicIdentifier != "ada-lovelace" ||
		created.Account.FullName != "Ada Lovelace" {
		t.Fatalf("unexpected CreateSessionResponse: %+v", created)
	}

	// 6. Execute user operation auth.me using the registered session_id.
	mePayload, _ := json.Marshal(contract.ExecuteRequest{
		Operation: "auth.me",
		SessionID: created.SessionID,
	})
	meResp := doUnixSigned(http.MethodPost, "/v1/execute", mePayload)
	if meResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(meResp.Body)
		_ = meResp.Body.Close()
		t.Fatalf("auth.me status = %d, want 200; body=%s", meResp.StatusCode, string(raw))
	}
	var meExecRes contract.ExecuteResult
	if err := json.NewDecoder(meResp.Body).Decode(&meExecRes); err != nil {
		t.Fatal(err)
	}
	_ = meResp.Body.Close()
	var meAccount struct {
		Authenticated    bool   `json:"authenticated"`
		MemberID         string `json:"member_id"`
		PublicIdentifier string `json:"public_identifier"`
		FullName         string `json:"full_name"`
	}
	if err := json.Unmarshal(meExecRes.Data, &meAccount); err != nil {
		t.Fatal(err)
	}
	if !meAccount.Authenticated || meAccount.MemberID != "987654" || meAccount.PublicIdentifier != "ada-lovelace" || meAccount.FullName != "Ada Lovelace" {
		t.Fatalf("unexpected auth.me data: %+v", meAccount)
	}

	// 7. DELETE /v1/sessions/{id} revokes the session, and subsequent auth.me fails with 401 session_not_found.
	delResp := doUnixSigned(http.MethodDelete, "/v1/sessions/"+created.SessionID, nil)
	if delResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(delResp.Body)
		_ = delResp.Body.Close()
		t.Fatalf("DELETE /v1/sessions status = %d, want 200; body=%s", delResp.StatusCode, string(raw))
	}
	_ = delResp.Body.Close()

	afterDelResp := doUnixSigned(http.MethodPost, "/v1/execute", mePayload)
	var afterDelErr errorEnvelope
	_ = json.NewDecoder(afterDelResp.Body).Decode(&afterDelErr)
	_ = afterDelResp.Body.Close()
	if afterDelResp.StatusCode != http.StatusUnauthorized || afterDelErr.Error.Code != contract.CodeSessionNotFound {
		t.Fatalf("auth.me after delete status=%d err=%+v, want 401 session_not_found", afterDelResp.StatusCode, afterDelErr)
	}
}
