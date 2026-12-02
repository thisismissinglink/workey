package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/clysnelzum/workey/internal/pool"
	"github.com/clysnelzum/workey/internal/runtime"
	"github.com/clysnelzum/workey/internal/transport"
)

const (
	maxPoolAttempts       = 3
	authValidateOperation = "auth.validate"
)

// ClientFactory constructs a transport.Client configured for proxyURL (empty for direct).
type ClientFactory func(proxyURL string) (transport.Client, error)

func defaultClientFactory(proxyURL string) (transport.Client, error) {
	if proxyURL != "" {
		return transport.NewTLSClient(transport.WithProxy(proxyURL))
	}
	return transport.NewTLSClient()
}

// Executor orchestrates pack operation execution across the JS runtime engine,
// session pool, and cached HTTP transport clients.
type Executor struct {
	engine  *runtime.Engine
	pool    *pool.Pool
	factory ClientFactory

	mu      sync.Mutex
	clients map[string]transport.Client
}

// NewExecutor constructs an Executor wiring engine, sessPool, and factory.
// If factory is nil, a default Chrome TLSClient factory is used.
func NewExecutor(engine *runtime.Engine, sessPool *pool.Pool, factory ClientFactory) *Executor {
	if factory == nil {
		factory = defaultClientFactory
	}
	return &Executor{
		engine:  engine,
		pool:    sessPool,
		factory: factory,
		clients: make(map[string]transport.Client),
	}
}

// Execute builds an outbound request via the JS runtime, routes authentication
// and retries via the session pool, and parses the response via the JS runtime.
func (e *Executor) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error) {
	if e == nil || e.engine == nil || e.engine.Pack() == nil || e.factory == nil {
		return ExecuteResult{}, NewError(CodeInternalError, "executor is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	opDef, ok := e.engine.Pack().Operation(req.Operation)
	if !ok {
		return ExecuteResult{}, NewError(CodeUnknownOperation, fmt.Sprintf("unknown operation %q", req.Operation))
	}

	spec, err := e.engine.BuildRequest(ctx, opDef.Name, req.Params)
	if err != nil {
		return ExecuteResult{}, MapError(err)
	}

	start := time.Now()
	switch opDef.Auth {
	case runtime.AuthNone:
		return e.executeSingle(ctx, opDef, spec, req.Params, "", nil, start)
	case runtime.AuthUser:
		return e.executeUser(ctx, opDef, spec, req.Params, req.SessionID, start)
	case runtime.AuthPool:
		if strings.TrimSpace(req.SessionID) != "" {
			return e.executeUser(ctx, opDef, spec, req.Params, req.SessionID, start)
		}
		return e.executePool(ctx, opDef, spec, req.Params, start)
	default:
		return ExecuteResult{}, NewError(CodeInternalError, fmt.Sprintf("unsupported auth mode %q", opDef.Auth))
	}
}

// RegisterSession verifies sess against auth.validate and registers it as a user session.
func (e *Executor) RegisterSession(ctx context.Context, sess pool.Session, ttl time.Duration) (string, json.RawMessage, error) {
	if e == nil || e.engine == nil || e.engine.Pack() == nil || e.pool == nil || e.factory == nil {
		return "", nil, NewError(CodeInternalError, "executor is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if strings.TrimSpace(sess.LiAt) == "" || strings.TrimSpace(sess.JSESSIONID) == "" {
		return "", nil, NewError(CodeInvalidParams, "li_at and jsessionid are required")
	}

	if _, ok := e.engine.Pack().Operation(authValidateOperation); !ok {
		return "", nil, NewError(CodeUnknownOperation, fmt.Sprintf("unknown operation %q", authValidateOperation))
	}

	spec, err := e.engine.BuildRequest(ctx, authValidateOperation, nil)
	if err != nil {
		return "", nil, MapError(err)
	}

	resp, err := e.doHTTP(ctx, sess.Proxy, spec, credentialsFromSession(sess))
	if err != nil {
		return "", nil, err
	}

	account, err := e.engine.ParseResponse(ctx, authValidateOperation, toRuntimeResponse(resp), nil)
	if err != nil {
		return "", nil, MapError(err)
	}

	sessionID, err := e.pool.RegisterUser(sess, ttl)
	if err != nil {
		return "", nil, MapError(err)
	}
	return sessionID, account, nil
}

// DeleteSession revokes a user-registered session by ID.
func (e *Executor) DeleteSession(id string) bool {
	if e == nil || e.pool == nil {
		return false
	}
	return e.pool.DeleteUser(id)
}

// Operations returns metadata for all operations in the loaded pack with script digests.
func (e *Executor) Operations() []OperationInfo {
	if e == nil || e.engine == nil || e.engine.Pack() == nil {
		return nil
	}
	pack := e.engine.Pack()
	defs := pack.Operations()
	out := make([]OperationInfo, len(defs))
	for i, op := range defs {
		out[i] = OperationInfo{
			Name:         op.Name,
			Auth:         op.Auth,
			Script:       op.Script,
			ScriptDigest: pack.ScriptDigest(op.Script),
			Description:  op.Description,
			Params:       op.Params,
		}
	}
	return out
}

// Health returns a live snapshot of the underlying session pool.
func (e *Executor) Health() pool.Health {
	if e == nil || e.pool == nil {
		return pool.Health{}
	}
	return e.pool.Health()
}

// ScriptsDigest returns the combined SHA-256 digest of the loaded pack.
func (e *Executor) ScriptsDigest() string {
	if e == nil || e.engine == nil || e.engine.Pack() == nil {
		return ""
	}
	return e.engine.Pack().CombinedDigest()
}

func (e *Executor) executeSingle(
	ctx context.Context,
	opDef runtime.OperationDef,
	spec runtime.HTTPRequestSpec,
	params map[string]any,
	proxyURL string,
	auth *transport.Credentials,
	start time.Time,
) (ExecuteResult, error) {
	resp, err := e.doHTTP(ctx, proxyURL, spec, auth)
	if err != nil {
		return ExecuteResult{}, err
	}
	data, err := e.engine.ParseResponse(ctx, opDef.Name, toRuntimeResponse(resp), params)
	if err != nil {
		return ExecuteResult{}, MapError(err)
	}
	return e.buildResult(opDef, data, start), nil
}

func (e *Executor) executeUser(
	ctx context.Context,
	opDef runtime.OperationDef,
	spec runtime.HTTPRequestSpec,
	params map[string]any,
	sessionID string,
	start time.Time,
) (ExecuteResult, error) {
	if e.pool == nil {
		return ExecuteResult{}, NewError(CodeInternalError, "session pool is not initialized")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return ExecuteResult{}, NewError(CodeSessionNotFound, "session_id is required")
	}
	sess, ok := e.pool.GetUser(id)
	if !ok {
		return ExecuteResult{}, NewError(CodeSessionNotFound, "session not found or expired")
	}
	return e.executeSingle(ctx, opDef, spec, params, sess.Proxy, credentialsFromSession(sess), start)
}

func (e *Executor) executePool(
	ctx context.Context,
	opDef runtime.OperationDef,
	spec runtime.HTTPRequestSpec,
	params map[string]any,
	start time.Time,
) (ExecuteResult, error) {
	if e.pool == nil {
		return ExecuteResult{}, NewError(CodeInternalError, "session pool is not initialized")
	}

	triedIDs := make([]string, 0, maxPoolAttempts)
	var lastErr error

	for attempt := 0; attempt < maxPoolAttempts; attempt++ {
		lease, err := e.pool.Acquire(triedIDs...)
		if err != nil {
			if errors.Is(err, pool.ErrNoAvailableSession) && len(triedIDs) > 0 && lastErr != nil {
				return ExecuteResult{}, lastErr
			}
			return ExecuteResult{}, MapError(err)
		}

		res, retryErr, fatalErr := e.executePoolAttempt(ctx, lease, opDef, spec, params, start)
		if fatalErr != nil {
			return ExecuteResult{}, fatalErr
		}
		if retryErr != nil {
			triedIDs = append(triedIDs, lease.Session.ID)
			lastErr = retryErr
			continue
		}
		return res, nil
	}

	if lastErr != nil {
		return ExecuteResult{}, lastErr
	}
	return ExecuteResult{}, NewError(CodeNoAvailableSession, pool.ErrNoAvailableSession.Error())
}

func (e *Executor) executePoolAttempt(
	ctx context.Context,
	lease pool.Lease,
	opDef runtime.OperationDef,
	spec runtime.HTTPRequestSpec,
	params map[string]any,
	start time.Time,
) (res ExecuteResult, retryErr error, fatalErr error) {
	defer lease.Release(pool.OutcomeError)

	resp, err := e.doHTTP(ctx, lease.Session.Proxy, spec, credentialsFromSession(lease.Session))
	if err != nil {
		lease.Release(pool.OutcomeError)
		return ExecuteResult{}, nil, err
	}

	switch resp.Status {
	case http.StatusTooManyRequests, 999:
		lease.Release(pool.OutcomeRateLimited)
		return ExecuteResult{}, NewError(CodeRateLimited, fmt.Sprintf("upstream returned status %d", resp.Status)), nil
	case http.StatusUnauthorized, http.StatusForbidden:
		lease.Release(pool.OutcomeAuthFailed)
		return ExecuteResult{}, NewError(CodeAuthRequired, fmt.Sprintf("upstream returned status %d", resp.Status)), nil
	}

	data, parseErr := e.engine.ParseResponse(ctx, opDef.Name, toRuntimeResponse(resp), params)
	outcome := pool.OutcomeOK
	var se *runtime.ScriptError
	if errors.As(parseErr, &se) {
		switch se.Code {
		case runtime.ErrCodeRateLimited:
			outcome = pool.OutcomeRateLimited
		case runtime.ErrCodeAuthRequired:
			outcome = pool.OutcomeAuthFailed
		}
	}
	lease.Release(outcome)

	if parseErr != nil {
		return ExecuteResult{}, nil, MapError(parseErr)
	}
	return e.buildResult(opDef, data, start), nil, nil
}

func (e *Executor) doHTTP(
	ctx context.Context,
	proxyURL string,
	spec runtime.HTTPRequestSpec,
	auth *transport.Credentials,
) (transport.Response, error) {
	client, err := e.getClient(proxyURL)
	if err != nil {
		return transport.Response{}, newErrorWithCause(CodeUpstreamError, err.Error(), err)
	}

	req := transport.Request{
		Method:  spec.Method,
		URL:     spec.URL,
		Query:   spec.Query,
		Headers: spec.Headers,
		Body:    spec.Body,
		Auth:    auth,
	}
	resp, err := client.Do(ctx, req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return transport.Response{}, newErrorWithCause(CodeTimeout, "upstream request timed out", err)
		}
		return transport.Response{}, newErrorWithCause(CodeUpstreamError, err.Error(), err)
	}
	return resp, nil
}

func (e *Executor) getClient(proxyURL string) (transport.Client, error) {
	key := strings.TrimSpace(proxyURL)

	e.mu.Lock()
	defer e.mu.Unlock()

	if c, ok := e.clients[key]; ok {
		return c, nil
	}
	c, err := e.factory(key)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("client factory returned nil client")
	}
	e.clients[key] = c
	return c, nil
}

func (e *Executor) buildResult(opDef runtime.OperationDef, data json.RawMessage, start time.Time) ExecuteResult {
	return ExecuteResult{
		Operation:    opDef.Name,
		Script:       opDef.Script,
		ScriptDigest: e.engine.Pack().ScriptDigest(opDef.Script),
		DurationMS:   time.Since(start).Milliseconds(),
		Data:         data,
	}
}

func credentialsFromSession(sess pool.Session) *transport.Credentials {
	return &transport.Credentials{
		LiAt:       sess.LiAt,
		JSESSIONID: sess.JSESSIONID,
		BCookie:    sess.BCookie,
		BSCookie:   sess.BSCookie,
		UserAgent:  sess.UserAgent,
	}
}

func toRuntimeResponse(resp transport.Response) runtime.HTTPResponseSpec {
	return runtime.HTTPResponseSpec{
		Status:  resp.Status,
		Headers: resp.Headers,
		Body:    resp.Body,
	}
}
