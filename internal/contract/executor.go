package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const defaultBaseURL = "https://www.linkedin.com"

// Executor runs declarative operations against a BrowserDriver and ScriptProvider.
type Executor struct {
	driver  BrowserDriver
	scripts ScriptProvider
	reg     *Registry
	baseURL string
}

// NewExecutor constructs an Executor. If reg is nil, DefaultRegistry() is used.
// If baseURL is empty, it defaults to https://www.linkedin.com.
func NewExecutor(driver BrowserDriver, scripts ScriptProvider, reg *Registry, baseURL string) *Executor {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedBase == "" {
		trimmedBase = defaultBaseURL
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	return &Executor{
		driver:  driver,
		scripts: scripts,
		reg:     reg,
		baseURL: trimmedBase,
	}
}

// Execute validates parameters, builds the extractor script, runs it via the
// BrowserDriver, and validates the returned JSON payload.
func (e *Executor) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error) {
	if e == nil || e.driver == nil || e.scripts == nil || e.reg == nil {
		return ExecuteResult{}, NewError(CodeInternalError, "executor is not initialized")
	}

	spec, ok := e.reg.Get(req.Operation)
	if !ok {
		return ExecuteResult{}, NewError(CodeUnknownOperation, fmt.Sprintf("unknown operation %q", req.Operation))
	}
	if spec.Prepare == nil {
		return ExecuteResult{}, NewError(CodeInternalError, fmt.Sprintf("operation %q has no prepare function", spec.Name))
	}

	targetURL, scriptArgs, err := spec.Prepare(e.baseURL, req.Params)
	if err != nil {
		var ce *Error
		if errors.As(err, &ce) {
			return ExecuteResult{}, ce
		}
		return ExecuteResult{}, newErrorWithCause(CodeInvalidParams, err.Error(), err)
	}

	expr, err := e.scripts.Build(spec.ScriptID, scriptArgs...)
	if err != nil {
		return ExecuteResult{}, newErrorWithCause(CodeInternalError, fmt.Sprintf("build script %q: %v", spec.ScriptID, err), err)
	}
	digest, _ := e.scripts.Digest(spec.ScriptID)

	start := time.Now()
	var raw []byte
	if spec.Rendered {
		raw, err = e.driver.ReadRendered(ctx, targetURL, expr)
	} else {
		raw, err = e.driver.Read(ctx, targetURL, expr)
	}
	durationMS := time.Since(start).Milliseconds()
	if err != nil {
		return ExecuteResult{}, MapError(err)
	}

	var data json.RawMessage
	if spec.ValidateResult != nil {
		data, err = spec.ValidateResult(raw)
	} else {
		data, err = validateJSONContainer(raw)
	}
	if err != nil {
		var ce *Error
		if errors.As(err, &ce) {
			return ExecuteResult{}, ce
		}
		return ExecuteResult{}, newErrorWithCause(CodeContractViolation, err.Error(), err)
	}

	return ExecuteResult{
		Operation:    spec.Name,
		ScriptID:     spec.ScriptID,
		ScriptDigest: digest,
		DurationMS:   durationMS,
		Data:         data,
	}, nil
}

// Login ensures an authenticated browser session. When force is false, it first
// checks auth.validate and only opens the login page if authentication is required.
func (e *Executor) Login(ctx context.Context, force bool) (ExecuteResult, error) {
	if e == nil || e.driver == nil || e.scripts == nil || e.reg == nil {
		return ExecuteResult{}, NewError(CodeInternalError, "executor is not initialized")
	}

	if !force {
		res, err := e.Execute(ctx, ExecuteRequest{Operation: "auth.validate"})
		if err == nil {
			return res, nil
		}
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != CodeAuthRequired {
			return ExecuteResult{}, err
		}
	}

	if _, err := e.driver.OpenLogin(ctx, e.baseURL+"/login"); err != nil {
		return ExecuteResult{}, MapError(err)
	}
	return e.Execute(ctx, ExecuteRequest{Operation: "auth.validate"})
}

// Operations returns metadata for all registered operations with current script digests.
func (e *Executor) Operations() []OperationInfo {
	if e == nil || e.reg == nil {
		return nil
	}
	return e.reg.List(e.scripts)
}
