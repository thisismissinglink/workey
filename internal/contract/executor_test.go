package contract

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/clysnelzum/workey/internal/pool"
	"github.com/clysnelzum/workey/internal/runtime"
	"github.com/clysnelzum/workey/internal/transport"
)

type recordedCall struct {
	Proxy string
	Req   transport.Request
}

type mockTransportClient struct {
	proxy string
	fn    func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error)
}

func (m *mockTransportClient) Do(ctx context.Context, req transport.Request) (transport.Response, error) {
	return m.fn(ctx, m.proxy, req)
}

func newTestPack(t *testing.T) *runtime.Pack {
	t.Helper()

	manifest := `{
  "name": "synthetic-test-pack",
  "version": "1.0.0",
  "base_url": "https://api.example.test",
  "operations": [
    {
      "name": "guest.ping",
      "auth": "none",
      "script": "ops.js",
      "description": "Public ping endpoint",
      "params": [
        {"name": "echo", "type": "string", "required": true, "description": "Value to echo"}
      ]
    },
    {
      "name": "item.read",
      "auth": "pool",
      "script": "ops.js",
      "description": "Read an item using pooled session",
      "params": [
        {"name": "id", "type": "string", "required": true, "description": "Item ID"}
      ]
    },
    {
      "name": "user.profile",
      "auth": "user",
      "script": "ops.js",
      "description": "Read authenticated user profile"
    },
    {
      "name": "auth.validate",
      "auth": "user",
      "script": "ops.js",
      "description": "Validate session credentials"
    }
  ]
}`

	opsJS := `
register("guest.ping", {
  buildRequest: function(params, ctx) {
    if (!params || typeof params.echo !== "string" || params.echo.trim() === "") {
      throw new Error("invalid_params: echo is required");
    }
    return {
      method: "GET",
      url: ctx.baseUrl + "/public/ping",
      query: { echo: params.echo }
    };
  },
  parseResponse: function(res, params, ctx) {
    if (res.status === 404) {
      throw new Error("not_found: resource not found");
    }
    if (res.status !== 200) {
      throw new Error("contract_violation: unexpected status " + res.status);
    }
    return JSON.parse(res.body);
  }
});

register("item.read", {
  buildRequest: function(params, ctx) {
    if (!params || typeof params.id !== "string" || params.id.trim() === "") {
      throw new Error("invalid_params: id is required");
    }
    return {
      method: "GET",
      url: ctx.baseUrl + "/items/" + params.id
    };
  },
  parseResponse: function(res, params, ctx) {
    if (res.status === 404) {
      throw new Error("not_found: item not found");
    }
    if (res.status === 429) {
      throw new Error("rate_limited: throttled");
    }
    if (res.status === 401) {
      throw new Error("auth_required: unauthorized");
    }
    if (res.status !== 200) {
      throw new Error("contract_violation: unexpected status " + res.status);
    }
    return JSON.parse(res.body);
  }
});

register("user.profile", {
  buildRequest: function(params, ctx) {
    return {
      method: "GET",
      url: ctx.baseUrl + "/me"
    };
  },
  parseResponse: function(res, params, ctx) {
    if (res.status === 401 || res.status === 403) {
      throw new Error("auth_required: invalid session");
    }
    if (res.status !== 200) {
      throw new Error("contract_violation: unexpected status " + res.status);
    }
    return JSON.parse(res.body);
  }
});

register("auth.validate", {
  buildRequest: function(params, ctx) {
    return {
      method: "GET",
      url: ctx.baseUrl + "/auth/check"
    };
  },
  parseResponse: function(res, params, ctx) {
    if (res.status === 401 || res.status === 403) {
      throw new Error("auth_required: invalid credentials");
    }
    if (res.status !== 200) {
      throw new Error("contract_violation: unexpected status " + res.status);
    }
    return JSON.parse(res.body);
  }
});
`

	fsys := fstest.MapFS{
		"manifest.json": &fstest.MapFile{Data: []byte(manifest)},
		"ops.js":        &fstest.MapFile{Data: []byte(opsJS)},
	}
	pack, err := runtime.LoadPack(fsys, ".")
	if err != nil {
		t.Fatalf("LoadPack() error = %v", err)
	}
	return pack
}

func newTestExecutor(
	t *testing.T,
	sessions []pool.Session,
	handler func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error),
) (*Executor, *atomic.Int32) {
	t.Helper()

	pack := newTestPack(t)
	engine, err := runtime.NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	sessPool := pool.New(sessions)
	var createdClients atomic.Int32
	factory := func(proxyURL string) (transport.Client, error) {
		createdClients.Add(1)
		return &mockTransportClient{proxy: proxyURL, fn: handler}, nil
	}
	return NewExecutor(engine, sessPool, factory), &createdClients
}

func assertContractError(t *testing.T, err error, wantCode string, wantStatus int) *Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s (%d), got nil", wantCode, wantStatus)
	}
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("expected *contract.Error, got %T (%v)", err, err)
	}
	if ce.Code != wantCode {
		t.Fatalf("error code = %q, want %q (msg: %s)", ce.Code, wantCode, ce.Message)
	}
	if ce.Status != wantStatus {
		t.Fatalf("error status = %d, want %d", ce.Status, wantStatus)
	}
	return ce
}

func TestExecuteGuestOpWithEmptyPool(t *testing.T) {
	var calls []recordedCall
	exec, created := newTestExecutor(t, nil, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
		calls = append(calls, recordedCall{Proxy: proxy, Req: req})
		return transport.Response{
			Status: http.StatusOK,
			Body:   `{"ok":true,"echo":"hello"}`,
		}, nil
	})

	res, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "guest.ping",
		Params:    map[string]any{"echo": "hello"},
	})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if res.Operation != "guest.ping" {
		t.Errorf("Operation = %q, want %q", res.Operation, "guest.ping")
	}
	if res.Script != "ops.js" {
		t.Errorf("Script = %q, want %q", res.Script, "ops.js")
	}
	if res.ScriptDigest == "" {
		t.Errorf("ScriptDigest should be non-empty")
	}
	if string(res.Data) != `{"ok":true,"echo":"hello"}` {
		t.Errorf("Data = %s, want %s", string(res.Data), `{"ok":true,"echo":"hello"}`)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if calls[0].Proxy != "" {
		t.Errorf("Proxy = %q, want empty", calls[0].Proxy)
	}
	if calls[0].Req.Auth != nil {
		t.Errorf("Auth = %+v, want nil for guest op", calls[0].Req.Auth)
	}

	// Second call reuses the cached client for proxy="".
	if _, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "guest.ping",
		Params:    map[string]any{"echo": "again"},
	}); err != nil {
		t.Fatalf("second Execute() error = %v", err)
	}
	if got := created.Load(); got != 1 {
		t.Errorf("created clients = %d, want 1 (cached)", got)
	}
}

func TestExecutePoolRotationAndRetries(t *testing.T) {
	tests := []struct {
		name          string
		firstStatus   int
		wantHealthy   int
		wantCooldown  int
		wantUnhealthy int
	}{
		{
			name:         "retries on 429 rate limit",
			firstStatus:  http.StatusTooManyRequests,
			wantHealthy:  1,
			wantCooldown: 1,
		},
		{
			name:         "retries on 999 rate limit",
			firstStatus:  999,
			wantHealthy:  1,
			wantCooldown: 1,
		},
		{
			name:          "retries on 401 auth failure",
			firstStatus:   http.StatusUnauthorized,
			wantHealthy:   1,
			wantUnhealthy: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sessions := []pool.Session{
				{ID: "s1", LiAt: "li-1", JSESSIONID: "js-1", Proxy: "http://proxy-1:8080"},
				{ID: "s2", LiAt: "li-2", JSESSIONID: "js-2", Proxy: "http://proxy-2:8080"},
			}

			var mu sync.Mutex
			var usedTokens []string
			exec, created := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
				if req.Auth == nil {
					t.Fatal("expected non-nil Auth credentials for pool op")
				}
				mu.Lock()
				usedTokens = append(usedTokens, req.Auth.LiAt)
				attempt := len(usedTokens)
				mu.Unlock()

				if attempt == 1 {
					return transport.Response{Status: tc.firstStatus, Body: `{}`}, nil
				}
				return transport.Response{Status: http.StatusOK, Body: `{"id":"42","by":"` + req.Auth.LiAt + `"}`}, nil
			})

			res, err := exec.Execute(context.Background(), ExecuteRequest{
				Operation: "item.read",
				Params:    map[string]any{"id": "42"},
			})
			if err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if len(usedTokens) != 2 {
				t.Fatalf("attempts = %d, want 2 (%v)", len(usedTokens), usedTokens)
			}
			if usedTokens[0] == usedTokens[1] {
				t.Fatalf("expected rotation to a different session, got %v", usedTokens)
			}
			if got := created.Load(); got != 2 {
				t.Errorf("created clients = %d, want 2 (one per proxy)", got)
			}

			var payload map[string]string
			if err := json.Unmarshal(res.Data, &payload); err != nil {
				t.Fatalf("unmarshal Data: %v", err)
			}
			if payload["by"] != usedTokens[1] {
				t.Errorf("payload.by = %q, want %q", payload["by"], usedTokens[1])
			}

			health := exec.Health()
			if health.Total != 2 || health.Healthy != tc.wantHealthy || health.Cooldown != tc.wantCooldown || health.Unhealthy != tc.wantUnhealthy {
				t.Errorf("unexpected health = %+v", health)
			}
		})
	}
}

func TestExecutePoolExhaustion(t *testing.T) {
	t.Run("empty pool returns no_available_session 503", func(t *testing.T) {
		exec, _ := newTestExecutor(t, nil, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			t.Fatal("transport should not be called when pool is empty")
			return transport.Response{}, nil
		})
		_, err := exec.Execute(context.Background(), ExecuteRequest{
			Operation: "item.read",
			Params:    map[string]any{"id": "1"},
		})
		ce := assertContractError(t, err, CodeNoAvailableSession, http.StatusServiceUnavailable)
		if !ce.Retryable {
			t.Errorf("expected Retryable=true for no_available_session")
		}
	})

	t.Run("all sessions rate limited returns last upstream error 429", func(t *testing.T) {
		sessions := []pool.Session{
			{ID: "s1", LiAt: "li-1", JSESSIONID: "js-1"},
		}
		exec, _ := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			return transport.Response{Status: http.StatusTooManyRequests}, nil
		})
		_, err := exec.Execute(context.Background(), ExecuteRequest{
			Operation: "item.read",
			Params:    map[string]any{"id": "1"},
		})
		ce := assertContractError(t, err, CodeRateLimited, http.StatusTooManyRequests)
		if !ce.Retryable {
			t.Errorf("expected Retryable=true for rate_limited")
		}
	})
}

func TestUserSessionLifecycleAndAuth(t *testing.T) {
	var seenBCookie, seenBSCookie string
	exec, _ := newTestExecutor(t, nil, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
		if req.Auth == nil {
			return transport.Response{Status: http.StatusUnauthorized}, nil
		}
		if req.Auth.LiAt == "bad-li" {
			return transport.Response{Status: http.StatusUnauthorized, Body: `{}`}, nil
		}
		seenBCookie = req.Auth.BCookie
		seenBSCookie = req.Auth.BSCookie
		return transport.Response{
			Status: http.StatusOK,
			Body:   `{"account":"user-123","li_at":"` + req.Auth.LiAt + `"}`,
		}, nil
	})

	// Missing session_id rejected with 401.
	_, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "user.profile",
	})
	assertContractError(t, err, CodeSessionNotFound, http.StatusUnauthorized)

	// Unknown session_id rejected with 401.
	_, err = exec.Execute(context.Background(), ExecuteRequest{
		Operation: "user.profile",
		SessionID: "usr_does_not_exist",
	})
	assertContractError(t, err, CodeSessionNotFound, http.StatusUnauthorized)

	// RegisterSession rejects missing credentials with 400.
	_, _, err = exec.RegisterSession(context.Background(), pool.Session{LiAt: "only-li"}, time.Hour)
	assertContractError(t, err, CodeInvalidParams, http.StatusBadRequest)

	// RegisterSession rejects upstream 401 via auth.validate.
	_, _, err = exec.RegisterSession(context.Background(), pool.Session{
		LiAt:       "bad-li",
		JSESSIONID: "js-bad",
	}, time.Hour)
	assertContractError(t, err, CodeAuthRequired, http.StatusUnauthorized)
	if exec.Health().UserSessions != 0 {
		t.Fatalf("expected 0 user sessions after failed registration, got %d", exec.Health().UserSessions)
	}

	// RegisterSession succeeds for valid credentials.
	sid, account, err := exec.RegisterSession(context.Background(), pool.Session{
		LiAt:       "good-li",
		JSESSIONID: "js-good",
		BCookie:    "bc-good",
		BSCookie:   "bsc-good",
		Proxy:      "http://user-proxy:9000",
	}, time.Hour)
	if err != nil {
		t.Fatalf("RegisterSession() error = %v", err)
	}
	if seenBCookie != "bc-good" || seenBSCookie != "bsc-good" {
		t.Fatalf("unexpected device cookies forwarded during validation: bcookie=%q bscookie=%q", seenBCookie, seenBSCookie)
	}
	if sid == "" {
		t.Fatal("expected non-empty session ID")
	}
	if string(account) != `{"account":"user-123","li_at":"good-li"}` {
		t.Errorf("account = %s", string(account))
	}
	if exec.Health().UserSessions != 1 {
		t.Fatalf("expected 1 user session, got %d", exec.Health().UserSessions)
	}

	// User op succeeds with registered session_id.
	res, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "user.profile",
		SessionID: sid,
	})
	if err != nil {
		t.Fatalf("Execute(user.profile) error = %v", err)
	}
	if string(res.Data) != `{"account":"user-123","li_at":"good-li"}` {
		t.Errorf("Data = %s", string(res.Data))
	}

	// Pool op can also explicitly route to a user session when session_id is supplied.
	poolRes, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "item.read",
		Params:    map[string]any{"id": "99"},
		SessionID: sid,
	})
	if err != nil {
		t.Fatalf("Execute(item.read with session_id) error = %v", err)
	}
	if string(poolRes.Data) != `{"account":"user-123","li_at":"good-li"}` {
		t.Errorf("Data = %s", string(poolRes.Data))
	}

	// DeleteSession revokes it.
	if !exec.DeleteSession(sid) {
		t.Fatal("DeleteSession() = false, want true")
	}
	if exec.DeleteSession(sid) {
		t.Fatal("second DeleteSession() = true, want false")
	}
	_, err = exec.Execute(context.Background(), ExecuteRequest{
		Operation: "user.profile",
		SessionID: sid,
	})
	assertContractError(t, err, CodeSessionNotFound, http.StatusUnauthorized)
}

func TestExecuteErrorsAndMetadata(t *testing.T) {
	sessions := []pool.Session{
		{ID: "s1", LiAt: "li-1", JSESSIONID: "js-1"},
	}

	t.Run("unknown operation 404", func(t *testing.T) {
		exec, _ := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			return transport.Response{}, nil
		})
		_, err := exec.Execute(context.Background(), ExecuteRequest{Operation: "nope.op"})
		assertContractError(t, err, CodeUnknownOperation, http.StatusNotFound)
	})

	t.Run("invalid params 400", func(t *testing.T) {
		exec, _ := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			t.Fatal("transport should not be called on invalid_params")
			return transport.Response{}, nil
		})
		_, err := exec.Execute(context.Background(), ExecuteRequest{
			Operation: "guest.ping",
			Params:    map[string]any{},
		})
		assertContractError(t, err, CodeInvalidParams, http.StatusBadRequest)
	})

	t.Run("not found 404", func(t *testing.T) {
		exec, _ := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			return transport.Response{Status: http.StatusNotFound, Body: `{}`}, nil
		})
		_, err := exec.Execute(context.Background(), ExecuteRequest{
			Operation: "item.read",
			Params:    map[string]any{"id": "missing"},
		})
		assertContractError(t, err, CodeNotFound, http.StatusNotFound)
	})

	t.Run("timeout 504", func(t *testing.T) {
		exec, _ := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			<-ctx.Done()
			return transport.Response{}, ctx.Err()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()

		_, err := exec.Execute(ctx, ExecuteRequest{
			Operation: "item.read",
			Params:    map[string]any{"id": "slow"},
		})
		ce := assertContractError(t, err, CodeTimeout, http.StatusGatewayTimeout)
		if !ce.Retryable {
			t.Errorf("expected Retryable=true for timeout")
		}
	})

	t.Run("operations and digest metadata", func(t *testing.T) {
		exec, _ := newTestExecutor(t, sessions, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			return transport.Response{}, nil
		})
		if exec.ScriptsDigest() == "" {
			t.Fatal("ScriptsDigest() should be non-empty")
		}
		ops := exec.Operations()
		if len(ops) != 4 {
			t.Fatalf("len(Operations()) = %d, want 4", len(ops))
		}
		for _, op := range ops {
			if op.ScriptDigest == "" {
				t.Errorf("operation %q missing ScriptDigest", op.Name)
			}
			if op.Auth == "" {
				t.Errorf("operation %q missing Auth", op.Name)
			}
		}
	})

	t.Run("concurrent client cache safety", func(t *testing.T) {
		exec, created := newTestExecutor(t, nil, func(ctx context.Context, proxy string, req transport.Request) (transport.Response, error) {
			return transport.Response{Status: http.StatusOK, Body: `{"ok":true}`}, nil
		})
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := exec.Execute(context.Background(), ExecuteRequest{
					Operation: "guest.ping",
					Params:    map[string]any{"echo": "race"},
				})
				if err != nil {
					t.Errorf("concurrent Execute() error = %v", err)
				}
			}()
		}
		wg.Wait()
		if got := created.Load(); got != 1 {
			t.Errorf("created clients = %d, want 1", got)
		}
	})
}
