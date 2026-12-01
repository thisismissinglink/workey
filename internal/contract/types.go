// Package contract defines the declarative operation contracts, parameter
// validators, URL builders, and execution engine decoupled from concrete
// browser transport and JavaScript extractor implementations.
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// BrowserDriver executes navigation and JavaScript evaluation against a browser session.
type BrowserDriver interface {
	Read(ctx context.Context, targetURL, script string) ([]byte, error)
	ReadRendered(ctx context.Context, targetURL, script string) ([]byte, error)
	OpenLogin(ctx context.Context, loginURL string) (string, error)
}

// ScriptProvider supplies versioned JavaScript extractor expressions and digests.
type ScriptProvider interface {
	Build(id string, args ...any) (string, error)
	Digest(id string) (string, bool)
	CombinedDigest() string
}

// ParamSpec describes one operation parameter for API introspection.
type ParamSpec struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
}

// OperationSpec declaratively defines a single executable operation.
type OperationSpec struct {
	Name        string
	ScriptID    string
	Rendered    bool
	Description string
	Params      []ParamSpec
	// Prepare validates params and returns (targetURL, scriptArgs, error).
	Prepare func(baseURL string, params map[string]any) (targetURL string, scriptArgs []any, err error)
	// ValidateResult validates/normalizes raw JSON returned by the JS extractor.
	// If nil, verifies the payload is valid non-null JSON object/array.
	ValidateResult func(raw json.RawMessage) (json.RawMessage, error)
}

// OperationInfo is the serializable metadata DTO returned by operation introspection.
type OperationInfo struct {
	Name         string      `json:"name"`
	ScriptID     string      `json:"script_id"`
	ScriptDigest string      `json:"script_digest,omitempty"`
	Rendered     bool        `json:"rendered"`
	Description  string      `json:"description"`
	Params       []ParamSpec `json:"params,omitempty"`
}

// ExecuteRequest specifies an operation name and its raw parameter map.
type ExecuteRequest struct {
	Operation string         `json:"operation"`
	Params    map[string]any `json:"params,omitempty"`
}

// ExecuteResult holds the validated JSON output and execution metadata for an operation.
type ExecuteResult struct {
	Operation    string          `json:"operation"`
	ScriptID     string          `json:"script_id"`
	ScriptDigest string          `json:"script_digest,omitempty"`
	DurationMS   int64           `json:"duration_ms"`
	Data         json.RawMessage `json:"data"`
}

// Standard structured error codes returned by the contract executor.
const (
	CodeInvalidParams       = "invalid_params"
	CodeUnknownOperation    = "unknown_operation"
	CodeNotFound            = "not_found"
	CodeAuthRequired        = "auth_required"
	CodeBusy                = "busy"
	CodeDebuggerUnavailable = "debugger_unavailable"
	CodeContractViolation   = "contract_violation"
	CodeTimeout             = "timeout"
	CodeInternalError       = "internal_error"
)

type errorMeta struct {
	status    int
	retryable bool
}

var errorCatalog = map[string]errorMeta{
	CodeInvalidParams:       {status: http.StatusBadRequest, retryable: false},
	CodeUnknownOperation:    {status: http.StatusNotFound, retryable: false},
	CodeNotFound:            {status: http.StatusNotFound, retryable: false},
	CodeAuthRequired:        {status: http.StatusServiceUnavailable, retryable: false},
	CodeBusy:                {status: http.StatusTooManyRequests, retryable: true},
	CodeDebuggerUnavailable: {status: http.StatusServiceUnavailable, retryable: true},
	CodeContractViolation:   {status: http.StatusBadGateway, retryable: false},
	CodeTimeout:             {status: http.StatusGatewayTimeout, retryable: true},
	CodeInternalError:       {status: http.StatusInternalServerError, retryable: false},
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

// ErrorCode returns the structured error code for transport/caller inspection.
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

// MapError translates transport, context, or contract errors into a structured *Error.
func MapError(err error) *Error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) {
		return ce
	}

	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		switch coded.ErrorCode() {
		case CodeAuthRequired:
			return newErrorWithCause(CodeAuthRequired, err.Error(), err)
		case CodeBusy:
			return newErrorWithCause(CodeBusy, err.Error(), err)
		case CodeDebuggerUnavailable:
			return newErrorWithCause(CodeDebuggerUnavailable, err.Error(), err)
		case "invalid_url", CodeInvalidParams:
			return newErrorWithCause(CodeInvalidParams, err.Error(), err)
		case CodeTimeout:
			return newErrorWithCause(CodeTimeout, err.Error(), err)
		case CodeNotFound:
			return newErrorWithCause(CodeNotFound, err.Error(), err)
		case CodeContractViolation:
			return newErrorWithCause(CodeContractViolation, err.Error(), err)
		}
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return newErrorWithCause(CodeTimeout, "operation timed out", err)
	}
	if errors.Is(err, context.Canceled) {
		return newErrorWithCause(CodeTimeout, "operation canceled", err)
	}

	return newErrorWithCause(CodeInternalError, err.Error(), err)
}

// validateJSONContainer ensures raw is valid, non-null JSON representing an object or array.
func validateJSONContainer(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, NewError(CodeContractViolation, "empty or null browser payload")
	}
	if !json.Valid(trimmed) {
		return nil, NewError(CodeContractViolation, "invalid JSON payload from browser")
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return nil, NewError(CodeContractViolation, "browser payload must be a JSON object or array")
	}
	return json.RawMessage(bytes.Clone(trimmed)), nil
}

// validateJSONObject ensures raw is a valid, non-null JSON object.
func validateJSONObject(raw json.RawMessage) (json.RawMessage, error) {
	validated, err := validateJSONContainer(raw)
	if err != nil {
		return nil, err
	}
	if validated[0] != '{' {
		return nil, NewError(CodeContractViolation, "browser payload must be a JSON object")
	}
	return validated, nil
}
