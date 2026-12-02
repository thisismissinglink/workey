// Package contract defines the platform-agnostic execution contract, DTOs,
// and structured error mapping wiring the runtime engine, session pool, and
// HTTP transport client.
package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/clysnelzum/workey/internal/runtime"
)

// ExecuteRequest specifies an operation name, its parameters, and an optional user session ID.
type ExecuteRequest struct {
	Operation string         `json:"operation"`
	Params    map[string]any `json:"params,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
}

// ExecuteResult holds the JSON output and execution metadata for a completed operation.
type ExecuteResult struct {
	Operation    string          `json:"operation"`
	Script       string          `json:"script"`
	ScriptDigest string          `json:"script_digest"`
	DurationMS   int64           `json:"duration_ms"`
	Data         json.RawMessage `json:"data"`
}

// OperationInfo describes a single pack operation for API introspection.
type OperationInfo struct {
	Name         string             `json:"name"`
	Auth         string             `json:"auth"`
	Script       string             `json:"script"`
	ScriptDigest string             `json:"script_digest"`
	Description  string             `json:"description"`
	Params       []runtime.ParamDef `json:"params,omitempty"`
}

// Standard structured error codes returned by the contract executor.
const (
	CodeInvalidParams      = "invalid_params"
	CodeUnknownOperation   = "unknown_operation"
	CodeNotFound           = "not_found"
	CodeSessionNotFound    = "session_not_found"
	CodeAuthRequired       = "auth_required"
	CodeRateLimited        = "rate_limited"
	CodeNoAvailableSession = "no_available_session"
	CodeContractViolation  = "contract_violation"
	CodeTimeout            = "timeout"
	CodeUpstreamError      = "upstream_error"
	CodeInternalError      = "internal_error"
)

type errorMeta struct {
	status    int
	retryable bool
}

var errorCatalog = map[string]errorMeta{
	CodeInvalidParams:      {status: http.StatusBadRequest, retryable: false},
	CodeUnknownOperation:   {status: http.StatusNotFound, retryable: false},
	CodeNotFound:           {status: http.StatusNotFound, retryable: false},
	CodeSessionNotFound:    {status: http.StatusUnauthorized, retryable: false},
	CodeAuthRequired:       {status: http.StatusUnauthorized, retryable: false},
	CodeRateLimited:        {status: http.StatusTooManyRequests, retryable: true},
	CodeNoAvailableSession: {status: http.StatusServiceUnavailable, retryable: true},
	CodeContractViolation:  {status: http.StatusBadGateway, retryable: false},
	CodeTimeout:            {status: http.StatusGatewayTimeout, retryable: true},
	CodeUpstreamError:      {status: http.StatusBadGateway, retryable: true},
	CodeInternalError:      {status: http.StatusInternalServerError, retryable: false},
}

// Error is a structured contract or execution failure carrying an HTTP status
// code and retryability signal.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Status    int    `json:"status"`
	Retryable bool   `json:"retryable"`
	cause     error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the underlying cause error, if any.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// ErrorCode returns the structured error code for caller inspection.
func (e *Error) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

// NewError constructs a structured Error for a known contract error code.
func NewError(code, message string) *Error {
	return newErrorWithCause(code, message, nil)
}

func newErrorWithCause(code, message string, cause error) *Error {
	meta, ok := errorCatalog[code]
	if !ok {
		code = CodeInternalError
		meta = errorCatalog[CodeInternalError]
	}
	return &Error{
		Code:      code,
		Message:   message,
		Status:    meta.status,
		Retryable: meta.retryable,
		cause:     cause,
	}
}

// MapError translates runtime, pool, context, or contract errors into a structured *Error.
func MapError(err error) *Error {
	if err == nil {
		return nil
	}

	var ce *Error
	if errors.As(err, &ce) {
		return ce
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return newErrorWithCause(CodeTimeout, "operation timed out", err)
	}
	if errors.Is(err, context.Canceled) {
		return newErrorWithCause(CodeTimeout, "operation canceled", err)
	}

	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		if _, ok := errorCatalog[coded.ErrorCode()]; ok {
			return newErrorWithCause(coded.ErrorCode(), err.Error(), err)
		}
	}

	return newErrorWithCause(CodeInternalError, err.Error(), err)
}
