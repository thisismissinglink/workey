package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/clysnelzum/workey/internal/browser"
	"github.com/clysnelzum/workey/internal/contract"
	"github.com/clysnelzum/workey/internal/scripts"
	"github.com/gorilla/websocket"
)

const testSecret = "0123456789abcdef0123456789abcdef" // 32 chars

type stubExecutor struct {
	executeFn func(ctx context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error)
	loginFn   func(ctx context.Context, force bool) (contract.ExecuteResult, error)
	ops       []contract.OperationInfo
}

func (s *stubExecutor) Execute(ctx context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error) {
	if s.executeFn != nil {
		return s.executeFn(ctx, req)
	}
	return contract.ExecuteResult{}, nil
}

func (s *stubExecutor) Login(ctx context.Context, force bool) (contract.ExecuteResult, error) {
	if s.loginFn != nil {
		return s.loginFn(ctx, force)
	}
	return contract.ExecuteResult{}, nil
}

func (s *stubExecutor) Operations() []contract.OperationInfo {
	return s.ops
}

type stubHealth struct {
	status browser.HealthStatus
}

func (h *stubHealth) Health() browser.HealthStatus {
	return h.status
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestServer(t *testing.T, opts ...func(*Config)) http.Handler {
	t.Helper()
	fixedNow := time.Unix(1700000000, 0)
	cfg := Config{
		Secret: testSecret,
		Executor: &stubExecutor{
			ops: []contract.OperationInfo{
				{Name: "auth.validate", ScriptID: "auth_session", Description: "Validate session"},
			},
		},
		Health: &stubHealth{
			status: browser.HealthStatus{Connected: true, SlotsBusy: 1, SlotsMax: 2},
		},
		ScriptsDigest: "sha256:abc123",
		OpenAPISpec:   []byte(`{"openapi":"3.1.0","info":{"title":"Workey API"}}`),
		PublicHealth:  false,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:           func() time.Time { return fixedNow },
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

	t.Run("health healthy and degraded", func(t *testing.T) {
		hp := &stubHealth{status: browser.HealthStatus{Connected: true, SlotsBusy: 1, SlotsMax: 4}}
		h := newTestServer(t, func(cfg *Config) {
			cfg.Health = hp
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
			OK              bool   `json:"ok"`
			State           string `json:"state"`
			ChromeConnected bool   `json:"chrome_connected"`
			SlotsBusy       int    `json:"slots_busy"`
			SlotsMax        int    `json:"slots_max"`
			ScriptsDigest   string `json:"scripts_digest"`
			OperationsCount int    `json:"operations_count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.OK || body.State != "healthy" || !body.ChromeConnected || body.SlotsBusy != 1 || body.SlotsMax != 4 || body.ScriptsDigest != "sha256:abc123" || body.OperationsCount != 1 {
			t.Fatalf("unexpected health body: %+v", body)
		}

		hp.status = browser.HealthStatus{Connected: false, SlotsBusy: 0, SlotsMax: 4}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.OK || body.State != "degraded" || body.ChromeConnected {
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
			ScriptsDigest string                   `json:"scripts_digest"`
			Operations    []contract.OperationInfo `json:"operations"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.ScriptsDigest != "sha256:abc123" || len(body.Operations) != 1 || body.Operations[0].Name != "auth.validate" {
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

		rec404 := doSignedRequest(t, h, http.MethodGet, "/v1/does-not-exist", nil, fixedNow)
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec404.Code)
		}
		env404 := decodeErrorResponse(t, rec404)
		if env404.Error.Code != "not_found" {
			t.Fatalf("code = %q, want not_found", env404.Error.Code)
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

func TestExecuteAndLoginEndpoints(t *testing.T) {
	fixedNow := time.Unix(1700000000, 0)

	t.Run("execute success", func(t *testing.T) {
		var gotReq contract.ExecuteRequest
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				executeFn: func(_ context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error) {
					gotReq = req
					return contract.ExecuteResult{
						Operation:    req.Operation,
						ScriptID:     "profile",
						ScriptDigest: "sha256:111",
						DurationMS:   42,
						Data:         json.RawMessage(`{"name":"Ada"}`),
					}, nil
				},
			}
		})

		body := []byte(`{"operation":"profile.get","params":{"handle":"ada"}}`)
		rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", body, fixedNow)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if gotReq.Operation != "profile.get" || gotReq.Params["handle"] != "ada" {
			t.Fatalf("unexpected decoded request: %+v", gotReq)
		}
		var res contract.ExecuteResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Operation != "profile.get" || string(res.Data) != `{"name":"Ada"}` {
			t.Fatalf("unexpected response: %+v", res)
		}
	})

	t.Run("execute rejects unknown fields and trailing data", func(t *testing.T) {
		h := newTestServer(t)
		for _, raw := range [][]byte{
			[]byte(`{"operation":"auth.validate","extra":true}`),
			[]byte(`{"operation":"auth.validate"}{"x":1}`),
			[]byte(`{`),
			[]byte(``),
		} {
			rec := doSignedRequest(t, h, http.MethodPost, "/v1/execute", raw, fixedNow)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body=%q status = %d, want 400", string(raw), rec.Code)
			}
			env := decodeErrorResponse(t, rec)
			if env.Error.Code != contract.CodeInvalidParams {
				t.Fatalf("code = %q, want invalid_params", env.Error.Code)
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
			{code: contract.CodeBusy, wantHTTP: http.StatusTooManyRequests, retryable: true},
			{code: contract.CodeContractViolation, wantHTTP: http.StatusBadGateway, retryable: false},
			{code: contract.CodeAuthRequired, wantHTTP: http.StatusServiceUnavailable, retryable: false},
			{code: contract.CodeDebuggerUnavailable, wantHTTP: http.StatusServiceUnavailable, retryable: true},
			{code: contract.CodeTimeout, wantHTTP: http.StatusGatewayTimeout, retryable: true},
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

	t.Run("login normal and force", func(t *testing.T) {
		var gotForces []bool
		h := newTestServer(t, func(cfg *Config) {
			cfg.Executor = &stubExecutor{
				loginFn: func(_ context.Context, force bool) (contract.ExecuteResult, error) {
					gotForces = append(gotForces, force)
					return contract.ExecuteResult{
						Operation: "auth.validate",
						ScriptID:  "auth_session",
						Data:      json.RawMessage(`{"authenticated":true}`),
					}, nil
				},
			}
		})

		rec := doSignedRequest(t, h, http.MethodPost, "/v1/login", nil, fixedNow)
		if rec.Code != http.StatusOK {
			t.Fatalf("empty body login status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		recForce := doSignedRequest(t, h, http.MethodPost, "/v1/login", []byte(`{"force":true}`), fixedNow)
		if recForce.Code != http.StatusOK {
			t.Fatalf("force login status = %d, want 200", recForce.Code)
		}

		if len(gotForces) != 2 || gotForces[0] || !gotForces[1] {
			t.Fatalf("gotForces = %v, want [false true]", gotForces)
		}

		recBad := doSignedRequest(t, h, http.MethodPost, "/v1/login", []byte(`{"force":true,"extra":1}`), fixedNow)
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("unknown field login status = %d, want 400", recBad.Code)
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

func TestSimulatedCDPIntegration(t *testing.T) {
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		defer ws.Close()
		_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))

		for {
			var req struct {
				ID        int            `json:"id"`
				Method    string         `json:"method"`
				SessionID string         `json:"sessionId"`
				Params    map[string]any `json:"params"`
			}
			if err := ws.ReadJSON(&req); err != nil {
				return
			}

			var result any = struct{}{}
			switch req.Method {
			case "Target.createTarget":
				result = map[string]string{"targetId": "tab-1"}
			case "Target.attachToTarget":
				result = map[string]string{"sessionId": "sess-1"}
			case "Page.navigate":
				result = map[string]string{}
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				if !strings.Contains(expr, "https://www.linkedin.com") {
					t.Errorf("expected evaluate expression to reference linkedin origin")
				}
				result = map[string]any{
					"result": map[string]any{
						"value": map[string]any{
							"state": "ready",
							"value": map[string]any{
								"authenticated": true,
								"name":          "Ada Lovelace",
								"handle":        "ada-lovelace",
							},
						},
					},
				}
			case "Target.closeTarget":
				result = struct{}{}
			}

			if err := ws.WriteJSON(map[string]any{
				"id":     req.ID,
				"result": result,
			}); err != nil {
				return
			}
		}
	}))
	defer cdpSrv.Close()

	scriptReg, err := scripts.NewRegistry(nil)
	if err != nil {
		t.Fatalf("scripts.NewRegistry failed: %v", err)
	}
	wsURL := "ws" + strings.TrimPrefix(cdpSrv.URL, "http") + "/devtools/browser/integration-1"
	drv, err := browser.New(
		wsURL,
		browser.WithAuthGuard(scriptReg.AuthGuard()),
		browser.WithPollInterval(5*time.Millisecond),
		browser.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		t.Fatalf("browser.New failed: %v", err)
	}
	defer func() { _ = drv.Close() }()

	exec := contract.NewExecutor(drv, scriptReg, nil, "")
	handler, err := New(Config{
		Secret:        testSecret,
		Executor:      exec,
		Health:        drv,
		ScriptsDigest: scriptReg.CombinedDigest(),
		OpenAPISpec:   []byte(`{"openapi":"3.1.0"}`),
		PublicHealth:  true,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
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

	// Execute auth.validate through Unix socket -> HMAC -> Executor -> Browser -> simulated CDP.
	payload := []byte(`{"operation":"auth.validate"}`)
	req, err := http.NewRequest(http.MethodPost, "http://unix/v1/execute", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	SignRequest(req, testSecret, payload, time.Now())
	resp, err := unixClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/execute failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, string(raw))
	}

	var execRes contract.ExecuteResult
	if err := json.NewDecoder(resp.Body).Decode(&execRes); err != nil {
		t.Fatal(err)
	}
	if execRes.Operation != "auth.validate" || execRes.ScriptID != "auth_session" || execRes.ScriptDigest == "" {
		t.Fatalf("unexpected ExecuteResult: %+v", execRes)
	}

	var authData struct {
		Authenticated bool   `json:"authenticated"`
		Name          string `json:"name"`
	}
	if err := json.Unmarshal(execRes.Data, &authData); err != nil {
		t.Fatal(err)
	}
	if !authData.Authenticated || authData.Name != "Ada Lovelace" {
		t.Fatalf("unexpected authData: %+v", authData)
	}

	// Health check should now report chrome_connected=true.
	healthResp, err := unixClient.Get("http://unix/v1/health")
	if err != nil {
		t.Fatalf("GET /v1/health failed: %v", err)
	}
	defer healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", healthResp.StatusCode)
	}
	var healthBody struct {
		OK              bool   `json:"ok"`
		State           string `json:"state"`
		ChromeConnected bool   `json:"chrome_connected"`
		ScriptsDigest   string `json:"scripts_digest"`
		OperationsCount int    `json:"operations_count"`
	}
	if err := json.NewDecoder(healthResp.Body).Decode(&healthBody); err != nil {
		t.Fatal(err)
	}
	if !healthBody.OK || healthBody.State != "healthy" || !healthBody.ChromeConnected || healthBody.ScriptsDigest == "" || healthBody.OperationsCount == 0 {
		t.Fatalf("unexpected health body: %+v", healthBody)
	}
}
