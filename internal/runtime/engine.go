package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/dop251/goja"
)

// Structured error codes recognized from JS Error messages and returned by the engine.
const (
	ErrCodeInvalidParams     = "invalid_params"
	ErrCodeNotFound          = "not_found"
	ErrCodeAuthRequired      = "auth_required"
	ErrCodeRateLimited       = "rate_limited"
	ErrCodeContractViolation = "contract_violation"
)

var knownScriptErrorCodes = []string{
	ErrCodeInvalidParams,
	ErrCodeNotFound,
	ErrCodeAuthRequired,
	ErrCodeRateLimited,
	ErrCodeContractViolation,
}

// ScriptError represents a structured failure raised by a pack operation script
// or a contract violation in its output.
type ScriptError struct {
	Code    string
	Message string
}

// Error implements the error interface.
func (e *ScriptError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// ErrorCode returns the structured error code for caller inspection.
func (e *ScriptError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

// HTTPRequestSpec describes the outbound HTTP request produced by a JS buildRequest handler.
type HTTPRequestSpec struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// HTTPResponseSpec describes the HTTP response passed into a JS parseResponse handler.
type HTTPResponseSpec struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body"`
}

type opHandlers struct {
	thisObj       goja.Value
	buildRequest  goja.Callable
	parseResponse goja.Callable
}

type vmInstance struct {
	rt            *goja.Runtime
	ops           map[string]opHandlers
	jsonStringify goja.Callable
}

// Engine executes pre-compiled pack operations against a pool of isolated goja VMs.
type Engine struct {
	pack *Pack
	pool sync.Pool
}

// NewEngine creates an Engine for pack and eagerly initializes one VM to verify
// all scripts execute and register every operation declared in the manifest.
func NewEngine(pack *Pack) (*Engine, error) {
	if pack == nil {
		return nil, fmt.Errorf("new engine: pack is nil")
	}
	e := &Engine{pack: pack}
	vm, err := e.newVM()
	if err != nil {
		return nil, fmt.Errorf("new engine: %w", err)
	}
	e.pool.Put(vm)
	return e, nil
}

// Pack returns the Pack bound to this Engine.
func (e *Engine) Pack() *Pack {
	if e == nil {
		return nil
	}
	return e.pack
}

// BuildRequest invokes the operation's JS buildRequest(params, ctx) handler and
// validates the returned HTTPRequestSpec.
func (e *Engine) BuildRequest(ctx context.Context, opName string, params map[string]any) (HTTPRequestSpec, error) {
	if e == nil {
		return HTTPRequestSpec{}, &ScriptError{Code: ErrCodeContractViolation, Message: "engine is nil"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return HTTPRequestSpec{}, err
	}
	if _, ok := e.pack.Operation(opName); !ok {
		return HTTPRequestSpec{}, &ScriptError{
			Code:    ErrCodeNotFound,
			Message: fmt.Sprintf("unknown operation %q", opName),
		}
	}

	vm, err := e.acquireVM()
	if err != nil {
		return HTTPRequestSpec{}, err
	}

	var spec HTTPRequestSpec
	err = e.runWithVM(ctx, vm, func() error {
		handlers, ok := vm.ops[opName]
		if !ok {
			return &ScriptError{
				Code:    ErrCodeNotFound,
				Message: fmt.Sprintf("operation %q is not registered", opName),
			}
		}
		jsParams := mapToJSObject(vm.rt, params)
		jsCtx := e.buildJSContext(vm.rt, opName)
		val, callErr := handlers.buildRequest(handlers.thisObj, jsParams, jsCtx)
		if callErr != nil {
			return callErr
		}
		var exportErr error
		spec, exportErr = exportHTTPRequestSpec(vm.rt, val, opName)
		return exportErr
	})
	if err != nil {
		return HTTPRequestSpec{}, err
	}
	return spec, nil
}

// ParseResponse invokes the operation's JS parseResponse(res, params, ctx) handler
// and returns the JSON-serialized result.
func (e *Engine) ParseResponse(ctx context.Context, opName string, resp HTTPResponseSpec, params map[string]any) (json.RawMessage, error) {
	if e == nil {
		return nil, &ScriptError{Code: ErrCodeContractViolation, Message: "engine is nil"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := e.pack.Operation(opName); !ok {
		return nil, &ScriptError{
			Code:    ErrCodeNotFound,
			Message: fmt.Sprintf("unknown operation %q", opName),
		}
	}

	vm, err := e.acquireVM()
	if err != nil {
		return nil, err
	}

	var raw json.RawMessage
	err = e.runWithVM(ctx, vm, func() error {
		handlers, ok := vm.ops[opName]
		if !ok {
			return &ScriptError{
				Code:    ErrCodeNotFound,
				Message: fmt.Sprintf("operation %q is not registered", opName),
			}
		}
		jsResp := responseToJSObject(vm.rt, resp)
		jsParams := mapToJSObject(vm.rt, params)
		jsCtx := e.buildJSContext(vm.rt, opName)

		val, callErr := handlers.parseResponse(handlers.thisObj, jsResp, jsParams, jsCtx)
		if callErr != nil {
			return callErr
		}
		if val == nil || goja.IsUndefined(val) {
			return &ScriptError{
				Code:    ErrCodeContractViolation,
				Message: fmt.Sprintf("operation %q parseResponse returned undefined", opName),
			}
		}
		strVal, jsonErr := vm.jsonStringify(goja.Undefined(), val)
		if jsonErr != nil {
			return jsonErr
		}
		if strVal == nil || goja.IsUndefined(strVal) {
			return &ScriptError{
				Code:    ErrCodeContractViolation,
				Message: fmt.Sprintf("operation %q parseResponse returned non-JSON value", opName),
			}
		}
		raw = json.RawMessage(strVal.String())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func (e *Engine) acquireVM() (*vmInstance, error) {
	if v := e.pool.Get(); v != nil {
		return v.(*vmInstance), nil
	}
	return e.newVM()
}

func (e *Engine) newVM() (*vmInstance, error) {
	rt := goja.New()
	rt.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))

	registry := rt.NewObject()
	if err := rt.Set("registry", registry); err != nil {
		return nil, fmt.Errorf("set registry: %w", err)
	}
	if err := rt.Set("register", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(rt.NewTypeError("register(name, handler) requires 2 arguments"))
		}
		nameVal := call.Argument(0)
		if goja.IsUndefined(nameVal) || goja.IsNull(nameVal) || strings.TrimSpace(nameVal.String()) == "" {
			panic(rt.NewTypeError("register: operation name must be a non-empty string"))
		}
		handlerVal := call.Argument(1)
		if goja.IsUndefined(handlerVal) || goja.IsNull(handlerVal) {
			panic(rt.NewTypeError("register: handler must be an object"))
		}
		if err := registry.Set(nameVal.String(), handlerVal); err != nil {
			panic(rt.NewGoError(err))
		}
		return goja.Undefined()
	}); err != nil {
		return nil, fmt.Errorf("set register: %w", err)
	}

	if e.pack.commonProgram != nil {
		if _, err := rt.RunProgram(e.pack.commonProgram); err != nil {
			return nil, fmt.Errorf("run %s: %w", e.pack.manifest.CommonJS, err)
		}
	}
	for _, cs := range e.pack.scriptPrograms {
		if _, err := rt.RunProgram(cs.program); err != nil {
			return nil, fmt.Errorf("run %s: %w", cs.name, err)
		}
	}

	jsonObjVal := rt.Get("JSON")
	jsonObj, ok := jsonObjVal.(*goja.Object)
	if !ok {
		return nil, fmt.Errorf("JSON global is not an object")
	}
	jsonStringify, ok := goja.AssertFunction(jsonObj.Get("stringify"))
	if !ok {
		return nil, fmt.Errorf("JSON.stringify is not callable")
	}

	ops := make(map[string]opHandlers, len(e.pack.manifest.Operations))
	for _, op := range e.pack.manifest.Operations {
		entry := registry.Get(op.Name)
		if entry == nil || goja.IsUndefined(entry) || goja.IsNull(entry) {
			return nil, fmt.Errorf("operation %q not registered by script %q", op.Name, op.Script)
		}
		handlerObj, ok := entry.(*goja.Object)
		if !ok {
			return nil, fmt.Errorf("operation %q handler must be an object", op.Name)
		}
		buildFn, ok := goja.AssertFunction(handlerObj.Get("buildRequest"))
		if !ok {
			return nil, fmt.Errorf("operation %q missing buildRequest function", op.Name)
		}
		parseFn, ok := goja.AssertFunction(handlerObj.Get("parseResponse"))
		if !ok {
			return nil, fmt.Errorf("operation %q missing parseResponse function", op.Name)
		}
		ops[op.Name] = opHandlers{
			thisObj:       handlerObj,
			buildRequest:  buildFn,
			parseResponse: parseFn,
		}
	}

	return &vmInstance{
		rt:            rt,
		ops:           ops,
		jsonStringify: jsonStringify,
	}, nil
}

// runWithVM executes fn on vm while watching ctx.Done(). If interrupted or if
// fn panics, the VM is discarded instead of being returned to the pool.
func (e *Engine) runWithVM(ctx context.Context, vm *vmInstance, fn func() error) (retErr error) {
	done := make(chan struct{})
	var interrupted atomic.Bool
	var wg sync.WaitGroup

	if ctx.Done() != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-ctx.Done():
				interrupted.Store(true)
				vm.rt.Interrupt("context canceled")
			case <-done:
			}
		}()
	}

	panicked := true
	defer func() {
		close(done)
		// Wait for the watcher goroutine before clearing interrupt or pooling vm.
		wg.Wait()
		if panicked || interrupted.Load() {
			return
		}
		vm.rt.ClearInterrupt()
		e.pool.Put(vm)
	}()

	err := fn()
	panicked = false

	var intErr *goja.InterruptedError
	if errors.As(err, &intErr) {
		interrupted.Store(true)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return &ScriptError{Code: ErrCodeContractViolation, Message: intErr.Error()}
	}
	if interrupted.Load() && ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return translateScriptError(err)
	}
	return nil
}

func (e *Engine) buildJSContext(rt *goja.Runtime, opName string) goja.Value {
	ctxObj := rt.NewObject()
	_ = ctxObj.Set("baseUrl", e.pack.manifest.BaseURL)
	_ = ctxObj.Set("operation", opName)
	_ = ctxObj.Set("pack", e.pack.manifest.Name)
	_ = ctxObj.Set("version", e.pack.manifest.Version)
	return ctxObj
}

func translateScriptError(err error) error {
	var se *ScriptError
	if errors.As(err, &se) {
		return se
	}
	var ex *goja.Exception
	if errors.As(err, &ex) {
		msg := extractExceptionMessage(ex)
		if code, detail, ok := parseCodedErrorMessage(msg); ok {
			return &ScriptError{Code: code, Message: detail}
		}
		return &ScriptError{Code: ErrCodeContractViolation, Message: err.Error()}
	}
	return &ScriptError{Code: ErrCodeContractViolation, Message: err.Error()}
}

func extractExceptionMessage(ex *goja.Exception) string {
	val := ex.Value()
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return ex.Error()
	}
	if obj, ok := val.(*goja.Object); ok {
		msgVal := obj.Get("message")
		if msgVal != nil && !goja.IsUndefined(msgVal) && !goja.IsNull(msgVal) {
			return msgVal.String()
		}
	}
	return val.String()
}

func parseCodedErrorMessage(msg string) (code, detail string, ok bool) {
	for _, c := range knownScriptErrorCodes {
		prefix := c + ":"
		if strings.HasPrefix(msg, prefix) {
			rest := strings.TrimPrefix(msg, prefix)
			if rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t") {
				return c, strings.TrimLeft(rest, " \t"), true
			}
		}
	}
	return "", "", false
}

func exportHTTPRequestSpec(rt *goja.Runtime, val goja.Value, opName string) (HTTPRequestSpec, error) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return HTTPRequestSpec{}, &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest returned null or undefined", opName),
		}
	}
	obj, ok := val.(*goja.Object)
	if !ok || obj.ClassName() == "Array" {
		return HTTPRequestSpec{}, &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest must return an object", opName),
		}
	}

	method, err := readRequiredStringField(obj, "method", opName)
	if err != nil {
		return HTTPRequestSpec{}, err
	}
	urlStr, err := readRequiredStringField(obj, "url", opName)
	if err != nil {
		return HTTPRequestSpec{}, err
	}
	body, err := readOptionalStringField(obj, "body", opName)
	if err != nil {
		return HTTPRequestSpec{}, err
	}
	query, err := readOptionalStringMap(obj, "query", opName)
	if err != nil {
		return HTTPRequestSpec{}, err
	}
	headers, err := readOptionalStringMap(obj, "headers", opName)
	if err != nil {
		return HTTPRequestSpec{}, err
	}

	return HTTPRequestSpec{
		Method:  method,
		URL:     urlStr,
		Query:   query,
		Headers: headers,
		Body:    body,
	}, nil
}

func readRequiredStringField(obj *goja.Object, field, opName string) (string, error) {
	v := obj.Get(field)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return "", &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest result missing %q", opName, field),
		}
	}
	et := v.ExportType()
	if et == nil || et.Kind() != reflect.String {
		return "", &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest field %q must be a string", opName, field),
		}
	}
	s := v.String()
	if strings.TrimSpace(s) == "" {
		return "", &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest field %q must be non-empty", opName, field),
		}
	}
	return s, nil
}

func readOptionalStringField(obj *goja.Object, field, opName string) (string, error) {
	v := obj.Get(field)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return "", nil
	}
	et := v.ExportType()
	if et == nil || et.Kind() != reflect.String {
		return "", &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest field %q must be a string", opName, field),
		}
	}
	return v.String(), nil
}

func readOptionalStringMap(obj *goja.Object, field, opName string) (map[string]string, error) {
	v := obj.Get(field)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	mapObj, ok := v.(*goja.Object)
	if !ok || mapObj.ClassName() == "Array" {
		return nil, &ScriptError{
			Code:    ErrCodeContractViolation,
			Message: fmt.Sprintf("operation %q buildRequest field %q must be an object", opName, field),
		}
	}
	keys := mapObj.Keys()
	if len(keys) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		item := mapObj.Get(k)
		if item == nil || goja.IsUndefined(item) || goja.IsNull(item) {
			continue
		}
		if _, isObj := item.(*goja.Object); isObj {
			return nil, &ScriptError{
				Code:    ErrCodeContractViolation,
				Message: fmt.Sprintf("operation %q buildRequest %s[%q] must be a primitive value", opName, field, k),
			}
		}
		out[k] = item.String()
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func responseToJSObject(rt *goja.Runtime, resp HTTPResponseSpec) goja.Value {
	obj := rt.NewObject()
	_ = obj.Set("status", resp.Status)
	_ = obj.Set("body", resp.Body)
	headersObj := rt.NewObject()
	for k, v := range resp.Headers {
		_ = headersObj.Set(k, v)
	}
	_ = obj.Set("headers", headersObj)
	return obj
}

func mapToJSObject(rt *goja.Runtime, m map[string]any) goja.Value {
	obj := rt.NewObject()
	for k, v := range m {
		_ = obj.Set(k, toJSValue(rt, v))
	}
	return obj
}

func toJSValue(rt *goja.Runtime, v any) goja.Value {
	switch typed := v.(type) {
	case nil:
		return goja.Null()
	case map[string]any:
		return mapToJSObject(rt, typed)
	case []any:
		items := make([]any, len(typed))
		for i, elem := range typed {
			items[i] = toJSValue(rt, elem)
		}
		return rt.NewArray(items...)
	default:
		return rt.ToValue(v)
	}
}
