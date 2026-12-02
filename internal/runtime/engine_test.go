package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func samplePackFS() fstest.MapFS {
	return fstest.MapFS{
		"pack/manifest.json": &fstest.MapFile{
			Data: []byte(`{
  "name": "sample",
  "version": "1.0.0",
  "base_url": "https://api.example.test",
  "common_js": "common.js",
  "operations": [
    {
      "name": "jobs.search",
      "auth": "user",
      "script": "sample.js",
      "description": "Search jobs",
      "params": [
        {"name": "query", "type": "string", "required": true, "description": "Search query"}
      ]
    },
    {
      "name": "jobs.error_demo",
      "auth": "none",
      "script": "sample.js",
      "description": "Throws typed errors for testing"
    },
    {
      "name": "jobs.infinite",
      "auth": "pool",
      "script": "sample.js",
      "description": "Infinite loop for cancellation testing"
    }
  ]
}`),
		},
		"pack/common.js": &fstest.MapFile{
			Data: []byte(`
globalThis.lib = {
  requireString: function(params, key) {
    if (!params || typeof params[key] !== "string" || params[key].trim() === "") {
      throw new Error("invalid_params: missing required string " + key);
    }
    return params[key].trim();
  },
  parseJSON: function(body) {
    try {
      return JSON.parse(body);
    } catch (e) {
      throw new Error("contract_violation: invalid upstream json");
    }
  }
};
`),
		},
		"pack/sample.js": &fstest.MapFile{
			Data: []byte(`
register("jobs.search", {
  buildRequest: function(params, ctx) {
    var q = lib.requireString(params, "query");
    return {
      method: "GET",
      url: ctx.baseUrl + "/v1/jobs",
      query: { q: q, page: params.page || 1 },
      headers: { "Accept": "application/json" }
    };
  },
  parseResponse: function(res, params, ctx) {
    if (res.status === 401) {
      throw new Error("auth_required: session expired");
    }
    if (res.status === 404) {
      throw new Error("not_found: job listing not found");
    }
    if (res.status === 429) {
      throw new Error("rate_limited: slow down");
    }
    var payload = lib.parseJSON(res.body);
    return {
      query: params.query,
      contentType: res.headers["content-type"] || "",
      count: payload.items.length,
      items: payload.items
    };
  }
});

register("jobs.error_demo", {
  buildRequest: function(params, ctx) {
    if (params.mode === "generic") {
      throw new TypeError("unexpected internal failure");
    }
    if (params.mode === "unknown_code") {
      throw new Error("weird_code: should become contract_violation");
    }
    if (params.mode === "bad_shape") {
      return { method: "GET" };
    }
    return { method: "POST", url: ctx.baseUrl + "/v1/echo", body: "ping" };
  },
  parseResponse: function(res, params, ctx) {
    if (params && params.mode === "undefined") {
      return undefined;
    }
    return { ok: true, status: res.status };
  }
});

register("jobs.infinite", {
  buildRequest: function(params, ctx) {
    while (true) {}
  },
  parseResponse: function(res, params, ctx) {
    while (true) {}
  }
});
`),
		},
	}
}

func TestLoadPackDigestsAndAccessors(t *testing.T) {
	fsys := samplePackFS()
	p1, err := LoadPack(fsys, "pack")
	if err != nil {
		t.Fatalf("LoadPack() unexpected error: %v", err)
	}
	p2, err := LoadPack(fsys, "pack")
	if err != nil {
		t.Fatalf("LoadPack() second load error: %v", err)
	}

	if got := p1.ScriptDigest("common.js"); !strings.HasPrefix(got, "sha256:") || len(got) != 7+64 {
		t.Fatalf("unexpected common.js digest: %q", got)
	}
	if got := p1.ScriptDigest("sample.js"); !strings.HasPrefix(got, "sha256:") || len(got) != 7+64 {
		t.Fatalf("unexpected sample.js digest: %q", got)
	}
	if got := p1.ScriptDigest("missing.js"); got != "" {
		t.Fatalf("expected empty digest for missing script, got %q", got)
	}
	if p1.CombinedDigest() == "" || p1.CombinedDigest() != p2.CombinedDigest() {
		t.Fatalf("CombinedDigest not deterministic: %q vs %q", p1.CombinedDigest(), p2.CombinedDigest())
	}

	// Mutating a script must change CombinedDigest.
	fsys["pack/common.js"].Data = append(fsys["pack/common.js"].Data, []byte("\n// changed\n")...)
	p3, err := LoadPack(fsys, "pack")
	if err != nil {
		t.Fatalf("LoadPack() mutated error: %v", err)
	}
	if p3.CombinedDigest() == p1.CombinedDigest() {
		t.Fatalf("expected CombinedDigest to change after script edit")
	}

	op, ok := p1.Operation("jobs.search")
	if !ok {
		t.Fatalf("Operation(jobs.search) not found")
	}
	if op.Auth != "user" || op.Script != "sample.js" {
		t.Fatalf("unexpected operation def: %+v", op)
	}
	if len(p1.Operations()) != 3 {
		t.Fatalf("expected 3 operations, got %d", len(p1.Operations()))
	}
	if p1.Manifest().Name != "sample" {
		t.Fatalf("unexpected manifest name: %q", p1.Manifest().Name)
	}
}

func TestLoadPackValidationAndSyntaxErrors(t *testing.T) {
	tests := []struct {
		name  string
		files fstest.MapFS
	}{
		{
			name: "unknown json field",
			files: fstest.MapFS{
				"manifest.json": &fstest.MapFile{Data: []byte(`{"name":"x","extra":1,"operations":[]}`)},
			},
		},
		{
			name: "invalid auth mode",
			files: fstest.MapFS{
				"manifest.json": &fstest.MapFile{Data: []byte(`{"name":"x","operations":[{"name":"op","auth":"oauth","script":"a.js"}]}`)},
				"a.js":          &fstest.MapFile{Data: []byte(`register("op", {buildRequest(){}, parseResponse(){}});`)},
			},
		},
		{
			name: "empty operation name",
			files: fstest.MapFS{
				"manifest.json": &fstest.MapFile{Data: []byte(`{"name":"x","operations":[{"name":"","auth":"none","script":"a.js"}]}`)},
			},
		},
		{
			name: "empty operation script",
			files: fstest.MapFS{
				"manifest.json": &fstest.MapFile{Data: []byte(`{"name":"x","operations":[{"name":"op","auth":"none","script":""}]}`)},
			},
		},
		{
			name: "path traversal in script",
			files: fstest.MapFS{
				"manifest.json": &fstest.MapFile{Data: []byte(`{"name":"x","operations":[{"name":"op","auth":"none","script":"../secret.js"}]}`)},
			},
		},
		{
			name: "js syntax error fails at load time",
			files: fstest.MapFS{
				"manifest.json": &fstest.MapFile{Data: []byte(`{"name":"x","operations":[{"name":"op","auth":"none","script":"bad.js"}]}`)},
				"bad.js":        &fstest.MapFile{Data: []byte(`function broken( { return 1;`)},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadPack(tc.files, "."); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestBuildRequestAndParseResponseRoundTrip(t *testing.T) {
	pack, err := LoadPack(samplePackFS(), "pack")
	if err != nil {
		t.Fatalf("LoadPack: %v", err)
	}
	eng, err := NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	if eng.Pack() != pack {
		t.Fatalf("Engine.Pack() mismatch")
	}

	ctx := context.Background()
	params := map[string]any{"query": "golang engineer", "page": 2}
	req, err := eng.BuildRequest(ctx, "jobs.search", params)
	if err != nil {
		t.Fatalf("BuildRequest: %v", err)
	}
	if req.Method != "GET" || req.URL != "https://api.example.test/v1/jobs" {
		t.Fatalf("unexpected request: %+v", req)
	}
	if req.Query["q"] != "golang engineer" || req.Query["page"] != "2" {
		t.Fatalf("unexpected query: %+v", req.Query)
	}
	if req.Headers["Accept"] != "application/json" {
		t.Fatalf("unexpected headers: %+v", req.Headers)
	}

	raw, err := eng.ParseResponse(ctx, "jobs.search", HTTPResponseSpec{
		Status:  200,
		Headers: map[string]string{"content-type": "application/json"},
		Body:    `{"items":[{"id":"1","title":"Staff Go"}]}`,
	}, params)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}

	var parsed struct {
		Query       string `json:"query"`
		ContentType string `json:"contentType"`
		Count       int    `json:"count"`
		Items       []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal parsed response: %v (raw=%s)", err, string(raw))
	}
	if parsed.Query != "golang engineer" || parsed.ContentType != "application/json" || parsed.Count != 1 || parsed.Items[0].ID != "1" {
		t.Fatalf("unexpected parsed payload: %+v", parsed)
	}
}

func TestTypedScriptErrors(t *testing.T) {
	pack, err := LoadPack(samplePackFS(), "pack")
	if err != nil {
		t.Fatalf("LoadPack: %v", err)
	}
	eng, err := NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	ctx := context.Background()

	t.Run("invalid_params", func(t *testing.T) {
		_, err := eng.BuildRequest(ctx, "jobs.search", map[string]any{})
		assertScriptError(t, err, ErrCodeInvalidParams, "missing required string query")
	})

	t.Run("auth_required", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.search", HTTPResponseSpec{Status: 401}, map[string]any{"query": "go"})
		assertScriptError(t, err, ErrCodeAuthRequired, "session expired")
	})

	t.Run("not_found", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.search", HTTPResponseSpec{Status: 404}, map[string]any{"query": "go"})
		assertScriptError(t, err, ErrCodeNotFound, "job listing not found")
	})

	t.Run("rate_limited", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.search", HTTPResponseSpec{Status: 429}, map[string]any{"query": "go"})
		assertScriptError(t, err, ErrCodeRateLimited, "slow down")
	})

	t.Run("contract_violation explicit", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.search", HTTPResponseSpec{Status: 200, Body: "{bad"}, map[string]any{"query": "go"})
		assertScriptError(t, err, ErrCodeContractViolation, "invalid upstream json")
	})

	t.Run("generic js error wraps as contract_violation", func(t *testing.T) {
		_, err := eng.BuildRequest(ctx, "jobs.error_demo", map[string]any{"mode": "generic"})
		assertScriptError(t, err, ErrCodeContractViolation, "")
	})

	t.Run("unknown code prefix wraps as contract_violation", func(t *testing.T) {
		_, err := eng.BuildRequest(ctx, "jobs.error_demo", map[string]any{"mode": "unknown_code"})
		assertScriptError(t, err, ErrCodeContractViolation, "")
	})

	t.Run("missing url wraps as contract_violation", func(t *testing.T) {
		_, err := eng.BuildRequest(ctx, "jobs.error_demo", map[string]any{"mode": "bad_shape"})
		assertScriptError(t, err, ErrCodeContractViolation, "")
	})

	t.Run("undefined parseResponse wraps as contract_violation", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.error_demo", HTTPResponseSpec{Status: 200}, map[string]any{"mode": "undefined"})
		assertScriptError(t, err, ErrCodeContractViolation, "")
	})
}

func assertScriptError(t *testing.T, err error, wantCode, wantMessage string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected *ScriptError(%s), got nil", wantCode)
	}
	var se *ScriptError
	if !errors.As(err, &se) {
		t.Fatalf("expected *ScriptError, got %T: %v", err, err)
	}
	if se.ErrorCode() != wantCode {
		t.Fatalf("ErrorCode() = %q, want %q (err=%v)", se.ErrorCode(), wantCode, err)
	}
	if wantMessage != "" && se.Message != wantMessage {
		t.Fatalf("Message = %q, want %q", se.Message, wantMessage)
	}
}

func TestConcurrentExecution(t *testing.T) {
	pack, err := LoadPack(samplePackFS(), "pack")
	if err != nil {
		t.Fatalf("LoadPack: %v", err)
	}
	eng, err := NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	const workers = 32
	const iterations = 25

	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterations)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			ctx := context.Background()
			for i := 0; i < iterations; i++ {
				params := map[string]any{"query": "worker", "page": i + 1}
				req, err := eng.BuildRequest(ctx, "jobs.search", params)
				if err != nil {
					errCh <- err
					return
				}
				if req.URL != "https://api.example.test/v1/jobs" {
					errCh <- errors.New("unexpected URL from BuildRequest")
					return
				}

				raw, err := eng.ParseResponse(ctx, "jobs.search", HTTPResponseSpec{
					Status: 200,
					Body:   `{"items":[{"id":"1"}]}`,
				}, params)
				if err != nil {
					errCh <- err
					return
				}
				if !strings.Contains(string(raw), `"count":1`) {
					errCh <- errors.New("unexpected ParseResponse output")
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent worker error: %v", err)
	}
}

func TestContextCancellationInterruptsInfiniteLoop(t *testing.T) {
	pack, err := LoadPack(samplePackFS(), "pack")
	if err != nil {
		t.Fatalf("LoadPack: %v", err)
	}
	eng, err := NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = eng.BuildRequest(ctx, "jobs.infinite", nil)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("interrupt took too long: %v", elapsed)
	}

	// Interrupted VM must have been discarded; subsequent calls must succeed cleanly.
	req, err := eng.BuildRequest(context.Background(), "jobs.search", map[string]any{"query": "after-interrupt"})
	if err != nil {
		t.Fatalf("BuildRequest after interrupt failed: %v", err)
	}
	if req.Query["q"] != "after-interrupt" {
		t.Fatalf("unexpected query after interrupt: %+v", req.Query)
	}

	// Also verify ParseResponse interrupts cleanly on context cancel.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel2()
	_, err = eng.ParseResponse(ctx2, "jobs.infinite", HTTPResponseSpec{Status: 200}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on ParseResponse, got %v", err)
	}
}
