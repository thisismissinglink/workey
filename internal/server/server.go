package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/clysnelzum/workey/internal/contract"
	"github.com/clysnelzum/workey/internal/pool"
)

const minSecretLength = 32

// Executor executes provider pack operations, manages ephemeral user sessions,
// and reports pack and session pool metadata.
type Executor interface {
	Execute(ctx context.Context, req contract.ExecuteRequest) (contract.ExecuteResult, error)
	RegisterSession(ctx context.Context, sess pool.Session, ttl time.Duration) (string, json.RawMessage, error)
	DeleteSession(id string) bool
	Operations() []contract.OperationInfo
	Health() pool.Health
	ScriptsDigest() string
}

// Config configures the HTTP / Unix-socket API server.
type Config struct {
	Secret       string
	Executor     Executor
	PackName     string
	PackVersion  string
	OpenAPISpec  []byte
	PublicHealth bool
	Media        *MediaFetcher
	Logger       *slog.Logger
	Now          func() time.Time
}

type apiError struct {
	status    int
	code      string
	message   string
	retryable bool
}

func newAPIError(status int, code, message string, retryable bool) *apiError {
	return &apiError{
		status:    status,
		code:      code,
		message:   message,
		retryable: retryable,
	}
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s: %s", e.code, e.message)
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

type server struct {
	executor    Executor
	packName    string
	packVersion string
	openAPISpec []byte
	media       *MediaFetcher
	logger      *slog.Logger
}

// New validates cfg and constructs the authenticated HTTP handler for all /v1 routes.
func New(cfg Config) (http.Handler, error) {
	if len(cfg.Secret) < minSecretLength {
		return nil, fmt.Errorf("server secret must be at least %d characters", minSecretLength)
	}
	if cfg.Executor == nil {
		return nil, errors.New("server executor is required")
	}
	media := cfg.Media
	if media == nil {
		media = NewMediaFetcher()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	s := &server{
		executor:    cfg.Executor,
		packName:    cfg.PackName,
		packVersion: cfg.PackVersion,
		openAPISpec: bytes.Clone(cfg.OpenAPISpec),
		media:       media,
		logger:      logger,
	}

	authed := withHMACAuth(cfg.Secret, cfg.PublicHealth, now, http.HandlerFunc(s.route))
	return withRecovery(logger, withSecurityHeaders(authed)), nil
}

func (s *server) route(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/health":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.handleHealth(w, r)
	case "/v1/openapi.json":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.handleOpenAPI(w, r)
	case "/v1/operations":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.handleOperations(w, r)
	case "/v1/execute":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		s.handleExecute(w, r)
	case "/v1/sessions":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		s.handleCreateSession(w, r)
	case "/v1/media":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		s.handleMedia(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/v1/sessions/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/sessions/")
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, contract.CodeNotFound, "route not found", false)
				return
			}
			if !requireMethod(w, r, http.MethodDelete) {
				return
			}
			s.handleDeleteSession(w, r, id)
			return
		}
		writeError(w, http.StatusNotFound, contract.CodeNotFound, "route not found", false)
	}
}

func requireMethod(w http.ResponseWriter, r *http.Request, expected string) bool {
	if r.Method == expected {
		return true
	}
	w.Header().Set("Allow", expected)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", fmt.Sprintf("method %s not allowed", r.Method), false)
	return false
}

func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	h := s.executor.Health()
	state := "degraded"
	if h.Total == 0 || h.Healthy > 0 {
		state = "healthy"
	}

	ops := s.executor.Operations()
	writeJSON(w, http.StatusOK, struct {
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
	}{
		OK:                true,
		State:             state,
		SessionsTotal:     h.Total,
		SessionsHealthy:   h.Healthy,
		SessionsCooldown:  h.Cooldown,
		SessionsUnhealthy: h.Unhealthy,
		ActiveLeases:      h.ActiveLeases,
		UserSessions:      h.UserSessions,
		ScriptsDigest:     s.executor.ScriptsDigest(),
		OperationsCount:   len(ops),
	})
}

func (s *server) handleOpenAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if len(s.openAPISpec) == 0 {
		_, _ = w.Write([]byte("{}"))
		return
	}
	_, _ = w.Write(s.openAPISpec)
}

func (s *server) handleOperations(w http.ResponseWriter, _ *http.Request) {
	ops := s.executor.Operations()
	if ops == nil {
		ops = []contract.OperationInfo{}
	}
	writeJSON(w, http.StatusOK, struct {
		Pack          string                   `json:"pack"`
		PackVersion   string                   `json:"pack_version"`
		ScriptsDigest string                   `json:"scripts_digest"`
		Operations    []contract.OperationInfo `json:"operations"`
	}{
		Pack:          s.packName,
		PackVersion:   s.packVersion,
		ScriptsDigest: s.executor.ScriptsDigest(),
		Operations:    ops,
	})
}

func (s *server) handleExecute(w http.ResponseWriter, r *http.Request) {
	var req contract.ExecuteRequest
	if err := decodeJSONBody(r.Body, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, contract.CodeInvalidParams, err.Error(), false)
		return
	}
	if strings.TrimSpace(req.Operation) == "" {
		writeError(w, http.StatusBadRequest, contract.CodeInvalidParams, "operation is required", false)
		return
	}

	res, err := s.executor.Execute(r.Context(), req)
	if err != nil {
		writeMappedContractError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LiAt       string `json:"li_at"`
		JSESSIONID string `json:"jsessionid"`
		BCookie    string `json:"bcookie,omitempty"`
		BSCookie   string `json:"bscookie,omitempty"`
		Proxy      string `json:"proxy"`
		UserAgent  string `json:"user_agent"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if err := decodeJSONBody(r.Body, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, contract.CodeInvalidParams, err.Error(), false)
		return
	}
	if strings.TrimSpace(req.LiAt) == "" || strings.TrimSpace(req.JSESSIONID) == "" {
		writeError(w, http.StatusBadRequest, contract.CodeInvalidParams, "li_at and jsessionid are required", false)
		return
	}

	var ttl time.Duration
	if req.TTLSeconds > 0 {
		const maxTTLSeconds = math.MaxInt64 / int64(time.Second)
		if req.TTLSeconds > maxTTLSeconds {
			writeError(w, http.StatusBadRequest, contract.CodeInvalidParams, "ttl_seconds exceeds maximum duration", false)
			return
		}
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}

	sess := pool.Session{
		LiAt:       req.LiAt,
		JSESSIONID: req.JSESSIONID,
		BCookie:    req.BCookie,
		BSCookie:   req.BSCookie,
		Proxy:      req.Proxy,
		UserAgent:  req.UserAgent,
	}
	sessionID, account, err := s.executor.RegisterSession(r.Context(), sess, ttl)
	if err != nil {
		writeMappedContractError(w, err)
		return
	}
	if len(account) == 0 {
		account = json.RawMessage("{}")
	}

	writeJSON(w, http.StatusCreated, struct {
		SessionID string          `json:"session_id"`
		Account   json.RawMessage `json:"account"`
	}{
		SessionID: sessionID,
		Account:   account,
	})
}

func (s *server) handleDeleteSession(w http.ResponseWriter, _ *http.Request, id string) {
	if !s.executor.DeleteSession(id) {
		writeError(w, http.StatusNotFound, contract.CodeSessionNotFound, "session not found", false)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Deleted bool `json:"deleted"`
	}{
		Deleted: true,
	})
}

func (s *server) handleMedia(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeJSONBody(r.Body, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, contract.CodeInvalidParams, err.Error(), false)
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		writeError(w, http.StatusBadRequest, "invalid_media_url", "media URL is required", false)
		return
	}

	data, contentType, err := s.media.Fetch(r.Context(), req.URL)
	if err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			writeError(w, apiErr.status, apiErr.code, apiErr.message, apiErr.retryable)
			return
		}
		writeError(w, http.StatusBadGateway, "media_fetch_failed", err.Error(), true)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func decodeJSONBody(r io.Reader, dst any, allowEmpty bool) error {
	if r == nil {
		if allowEmpty {
			return nil
		}
		return errors.New("request body is required")
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxAuthBodyBytes+1))
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(raw) > maxAuthBodyBytes {
		return errors.New("request body exceeds 1 MiB limit")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}
		return errors.New("request body is required")
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing data after JSON body")
	}
	return nil
}

func writeMappedContractError(w http.ResponseWriter, err error) {
	ce := contract.MapError(err)
	status := ce.Status
	if status < 100 {
		status = http.StatusInternalServerError
	}
	writeError(w, status, ce.Code, ce.Message, ce.Retryable)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, contract.CodeInternalError, "failed to encode JSON response", false)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string, retryable bool) {
	payload, _ := json.Marshal(errorEnvelope{
		Error: errorBody{
			Code:      code,
			Message:   message,
			Retryable: retryable,
		},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

type responseTracker struct {
	http.ResponseWriter
	wroteHeader bool
}

func (rt *responseTracker) WriteHeader(statusCode int) {
	rt.wroteHeader = true
	rt.ResponseWriter.WriteHeader(statusCode)
}

func (rt *responseTracker) Write(p []byte) (int, error) {
	rt.wroteHeader = true
	return rt.ResponseWriter.Write(p)
}

func (rt *responseTracker) Unwrap() http.ResponseWriter {
	return rt.ResponseWriter
}

func withRecovery(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tracker := &responseTracker{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				if logger != nil {
					logger.Error("http handler panic recovered", "path", r.URL.Path, "panic", rec)
				}
				if !tracker.wroteHeader {
					writeError(tracker, http.StatusInternalServerError, contract.CodeInternalError, "internal server error", false)
				}
			}
		}()
		next.ServeHTTP(tracker, r)
	})
}
