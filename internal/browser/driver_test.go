package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type mockCDPRequest struct {
	ID        int            `json:"id"`
	Method    string         `json:"method"`
	SessionID string         `json:"sessionId"`
	Params    map[string]any `json:"params"`
}

func startMockCDP(t *testing.T, handler func(req mockCDPRequest) (result any, protoErr map[string]any, closeConn bool)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("websocket upgrade failed: %v", err)
			return
		}
		defer ws.Close()
		_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		for {
			var req mockCDPRequest
			if err := ws.ReadJSON(&req); err != nil {
				return
			}
			result, protoErr, closeConn := handler(req)
			reply := map[string]any{"id": req.ID}
			if protoErr != nil {
				reply["error"] = protoErr
			} else {
				if result == nil {
					result = struct{}{}
				}
				reply["result"] = result
			}
			if err := ws.WriteJSON(reply); err != nil {
				return
			}
			if closeConn {
				return
			}
		}
	}))
}

func wsURLFromServer(s *httptest.Server) string {
	return "ws" + strings.TrimPrefix(s.URL, "http") + "/devtools/browser/test-id"
}

func TestErrorCodes(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrAuthRequired, "auth_required"},
		{ErrBusy, "busy"},
		{ErrUnavailable, "debugger_unavailable"},
		{ErrInvalidURL, "invalid_url"},
	}
	for _, tc := range cases {
		var coded interface{ ErrorCode() string }
		if !errors.As(tc.err, &coded) {
			t.Fatalf("%v does not implement ErrorCode() string", tc.err)
		}
		if got := coded.ErrorCode(); got != tc.want {
			t.Fatalf("ErrorCode() = %q, want %q", got, tc.want)
		}
	}
}

func TestNewWSURLValidation(t *testing.T) {
	valid := []string{
		"ws://127.0.0.1:9222/devtools/browser/abc-123",
		"ws://[::1]:9222/devtools/browser/abc-123",
	}
	for _, u := range valid {
		b, err := New(u, WithLogger(nil))
		if err != nil {
			t.Fatalf("New(%q) unexpected error: %v", u, err)
		}
		_ = b.Close()
	}

	invalid := []string{
		"",
		"http://127.0.0.1:9222/devtools/browser/abc",
		"wss://127.0.0.1:9222/devtools/browser/abc",
		"ws://localhost:9222/devtools/browser/abc",
		"ws://192.168.1.10:9222/devtools/browser/abc",
		"ws://user@127.0.0.1:9222/devtools/browser/abc",
		"ws://127.0.0.1/devtools/browser/abc",
		"ws://127.0.0.1:9222/devtools/browser/",
		"ws://127.0.0.1:9222/devtools/page/abc",
		"ws://127.0.0.1:9222/devtools/browser/abc?x=1",
		"ws://127.0.0.1:9222/devtools/browser/abc#frag",
	}
	for _, u := range invalid {
		if _, err := New(u); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("New(%q) error = %v, want ErrInvalidURL", u, err)
		}
	}
}

func TestReadAndReadRendered(t *testing.T) {
	for _, rendered := range []bool{false, true} {
		name := "Read"
		if rendered {
			name = "ReadRendered"
		}
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var methods []string
			var evalCount atomic.Int32
			var capturedExpr string

			srv := startMockCDP(t, func(req mockCDPRequest) (any, map[string]any, bool) {
				mu.Lock()
				methods = append(methods, req.Method)
				mu.Unlock()

				switch req.Method {
				case "Target.createTarget":
					if req.Params["url"] != "about:blank" || req.Params["background"] != true {
						t.Errorf("unexpected createTarget params: %v", req.Params)
					}
					return map[string]string{"targetId": "tab-1"}, nil, false
				case "Target.attachToTarget":
					if req.Params["targetId"] != "tab-1" || req.Params["flatten"] != true {
						t.Errorf("unexpected attachToTarget params: %v", req.Params)
					}
					return map[string]string{"sessionId": "sess-1"}, nil, false
				case "Emulation.setFocusEmulationEnabled":
					if !rendered || req.SessionID != "sess-1" || req.Params["enabled"] != true {
						t.Errorf("unexpected focus emulation call: %+v", req)
					}
					return struct{}{}, nil, false
				case "Emulation.setDeviceMetricsOverride":
					if !rendered || req.SessionID != "sess-1" ||
						req.Params["width"] != float64(1280) ||
						req.Params["height"] != float64(900) ||
						req.Params["deviceScaleFactor"] != float64(1) ||
						req.Params["mobile"] != false {
						t.Errorf("unexpected device metrics override: %+v", req)
					}
					return struct{}{}, nil, false
				case "Page.navigate":
					if req.SessionID != "sess-1" || req.Params["url"] != "https://www.linkedin.com/jobs/" {
						t.Errorf("unexpected navigate call: %+v", req)
					}
					return map[string]string{"frameId": "frame-1"}, nil, false
				case "Runtime.evaluate":
					mu.Lock()
					capturedExpr, _ = req.Params["expression"].(string)
					mu.Unlock()
					if evalCount.Add(1) == 1 {
						return nil, map[string]any{"code": -32000, "message": "Execution context was destroyed"}, false
					}
					return map[string]any{
						"result": map[string]any{
							"value": map[string]any{
								"state": "ready",
								"value": map[string]any{"title": "Jobs", "count": 3},
							},
						},
					}, nil, false
				case "Target.closeTarget":
					if req.Params["targetId"] != "tab-1" {
						t.Errorf("unexpected closeTarget params: %v", req.Params)
					}
					return map[string]bool{"success": true}, nil, false
				default:
					t.Errorf("unexpected CDP method: %s", req.Method)
					return nil, nil, false
				}
			})
			defer srv.Close()

			b, err := New(
				wsURLFromServer(srv),
				WithPollInterval(5*time.Millisecond),
				WithAuthGuard(`() => location.pathname.startsWith('/login')`),
				WithLogger(nil),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			var raw []byte
			if rendered {
				raw, err = b.ReadRendered(ctx, "https://www.linkedin.com/jobs/", "() => ({title: 'Jobs', count: 3})")
			} else {
				raw, err = b.Read(ctx, "https://www.linkedin.com/jobs/", "() => ({title: 'Jobs', count: 3})")
			}
			if err != nil {
				t.Fatalf("%s failed: %v", name, err)
			}

			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("unmarshal result: %v", err)
			}
			if got["title"] != "Jobs" || got["count"] != float64(3) {
				t.Fatalf("unexpected value: %v", got)
			}

			mu.Lock()
			defer mu.Unlock()
			if !strings.Contains(capturedExpr, "https://www.linkedin.com") || !strings.Contains(capturedExpr, "location.pathname.startsWith('/login')") {
				t.Fatalf("expected injected origin and authGuard in evaluate JS, got:\n%s", capturedExpr)
			}

			wantMethods := []string{"Target.createTarget", "Target.attachToTarget"}
			if rendered {
				wantMethods = append(wantMethods, "Emulation.setFocusEmulationEnabled", "Emulation.setDeviceMetricsOverride")
			}
			wantMethods = append(wantMethods, "Page.navigate", "Runtime.evaluate", "Runtime.evaluate", "Target.closeTarget")
			if !reflect.DeepEqual(methods, wantMethods) {
				t.Fatalf("CDP method sequence = %v, want %v", methods, wantMethods)
			}
		})
	}
}

func TestOpenLoginTransition(t *testing.T) {
	var evalCount atomic.Int32
	var closed atomic.Bool
	var createBackground any

	srv := startMockCDP(t, func(req mockCDPRequest) (any, map[string]any, bool) {
		switch req.Method {
		case "Target.createTarget":
			createBackground = req.Params["background"]
			return map[string]string{"targetId": "login-tab"}, nil, false
		case "Target.attachToTarget":
			return map[string]string{"sessionId": "login-sess"}, nil, false
		case "Page.navigate":
			return map[string]string{"frameId": "f1"}, nil, false
		case "Runtime.evaluate":
			switch evalCount.Add(1) {
			case 1:
				return nil, map[string]any{"code": -32000, "message": "navigating"}, false
			case 2:
				return map[string]any{"result": map[string]any{"value": map[string]any{
					"auth": true,
					"url":  "https://www.linkedin.com/login",
				}}}, nil, false
			case 3:
				// Off-origin redirect with auth=false must still keep polling.
				return map[string]any{"result": map[string]any{"value": map[string]any{
					"auth": false,
					"url":  "https://accounts.example.com/sso",
				}}}, nil, false
			default:
				return map[string]any{"result": map[string]any{"value": map[string]any{
					"auth": false,
					"url":  "https://www.linkedin.com/feed/",
				}}}, nil, false
			}
		case "Target.closeTarget":
			closed.Store(true)
			return map[string]bool{"success": true}, nil, false
		default:
			t.Errorf("unexpected CDP method: %s", req.Method)
			return nil, nil, false
		}
	})
	defer srv.Close()

	b, err := New(wsURLFromServer(srv), WithPollInterval(5*time.Millisecond), WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	finalURL, err := b.OpenLogin(ctx, "https://www.linkedin.com/login")
	if err != nil {
		t.Fatalf("OpenLogin failed: %v", err)
	}
	if finalURL != "https://www.linkedin.com/feed/" {
		t.Fatalf("finalURL = %q, want %q", finalURL, "https://www.linkedin.com/feed/")
	}
	if createBackground != false {
		t.Fatalf("expected visible tab (background=false), got %v", createBackground)
	}
	if !closed.Load() {
		t.Fatal("expected login tab to be closed")
	}
	if evalCount.Load() != 4 {
		t.Fatalf("evalCount = %d, want 4", evalCount.Load())
	}
}

func TestReadAuthRequired(t *testing.T) {
	srv := startMockCDP(t, func(req mockCDPRequest) (any, map[string]any, bool) {
		switch req.Method {
		case "Target.createTarget":
			return map[string]string{"targetId": "t1"}, nil, false
		case "Target.attachToTarget":
			return map[string]string{"sessionId": "s1"}, nil, false
		case "Page.navigate":
			return struct{}{}, nil, false
		case "Runtime.evaluate":
			return map[string]any{
				"result": map[string]any{
					"value": map[string]any{"state": "auth"},
				},
			}, nil, false
		case "Target.closeTarget":
			return map[string]bool{"success": true}, nil, false
		default:
			return struct{}{}, nil, false
		}
	})
	defer srv.Close()

	b, err := New(wsURLFromServer(srv), WithPollInterval(5*time.Millisecond), WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err = b.Read(ctx, "https://www.linkedin.com/feed/", "() => 1")
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("err = %v, want ErrAuthRequired", err)
	}
}

func TestReadInvalidOrigin(t *testing.T) {
	b, err := New("ws://127.0.0.1:9222/devtools/browser/test", WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	for _, badURL := range []string{
		"https://evil.example.com/jobs",
		"http://www.linkedin.com/jobs",
		"https://user:pass@www.linkedin.com/jobs",
		"javascript:alert(1)",
	} {
		if _, err := b.Read(context.Background(), badURL, "() => 1"); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("Read(%q) err = %v, want ErrInvalidURL", badURL, err)
		}
		if _, err := b.OpenLogin(context.Background(), badURL); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("OpenLogin(%q) err = %v, want ErrInvalidURL", badURL, err)
		}
	}
}

func TestBusySlotsAndHealth(t *testing.T) {
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var closeOnce sync.Once

	srv := startMockCDP(t, func(req mockCDPRequest) (any, map[string]any, bool) {
		switch req.Method {
		case "Target.createTarget":
			return map[string]string{"targetId": "t1"}, nil, false
		case "Target.attachToTarget":
			return map[string]string{"sessionId": "s1"}, nil, false
		case "Page.navigate":
			return struct{}{}, nil, false
		case "Runtime.evaluate":
			closeOnce.Do(func() { close(firstEntered) })
			<-releaseFirst
			return map[string]any{
				"result": map[string]any{"value": map[string]any{"state": "ready", "value": "ok"}},
			}, nil, false
		case "Target.closeTarget":
			return map[string]bool{"success": true}, nil, false
		default:
			return struct{}{}, nil, false
		}
	})
	defer srv.Close()

	b, err := New(wsURLFromServer(srv), WithMaxSlots(1), WithPollInterval(5*time.Millisecond), WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// Verify MaxSlots capping at 8.
	capped, err := New(wsURLFromServer(srv), WithMaxSlots(99), WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	if h := capped.Health(); h.SlotsMax != 8 || h.Connected || h.SlotsBusy != 0 {
		t.Fatalf("unexpected capped health: %+v", h)
	}
	_ = capped.Close()

	if h := b.Health(); h.Connected || h.SlotsBusy != 0 || h.SlotsMax != 1 {
		t.Fatalf("unexpected initial health: %+v", h)
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := b.Read(context.Background(), "https://www.linkedin.com/feed/", "() => 'ok'")
		readDone <- err
	}()

	<-firstEntered
	if h := b.Health(); !h.Connected || h.SlotsBusy != 1 || h.SlotsMax != 1 {
		t.Fatalf("unexpected busy health: %+v", h)
	}

	if _, err := b.Read(context.Background(), "https://www.linkedin.com/jobs/", "() => 2"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second concurrent Read err = %v, want ErrBusy", err)
	}

	close(releaseFirst)
	if err := <-readDone; err != nil {
		t.Fatalf("first Read failed: %v", err)
	}

	if h := b.Health(); !h.Connected || h.SlotsBusy != 0 || h.SlotsMax != 1 {
		t.Fatalf("unexpected post-read health: %+v", h)
	}

	_ = b.Close()
	if h := b.Health(); h.Connected {
		t.Fatalf("expected Connected=false after Close, got %+v", h)
	}
}

func TestPacingDelay(t *testing.T) {
	srv := startMockCDP(t, func(req mockCDPRequest) (any, map[string]any, bool) {
		switch req.Method {
		case "Target.createTarget":
			return map[string]string{"targetId": "t1"}, nil, false
		case "Target.attachToTarget":
			return map[string]string{"sessionId": "s1"}, nil, false
		case "Page.navigate":
			return struct{}{}, nil, false
		case "Runtime.evaluate":
			return map[string]any{
				"result": map[string]any{"value": map[string]any{"state": "ready", "value": 123}},
			}, nil, false
		case "Target.closeTarget":
			return map[string]bool{"success": true}, nil, false
		default:
			return struct{}{}, nil, false
		}
	})
	defer srv.Close()

	b, err := New(
		wsURLFromServer(srv),
		WithPacing(50*time.Millisecond, 15*time.Millisecond),
		WithPollInterval(5*time.Millisecond),
		WithLogger(nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	start := time.Now()
	val, err := b.Read(context.Background(), "https://www.linkedin.com/jobs/", "() => 123")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if string(val) != "123" {
		t.Fatalf("val = %s, want 123", val)
	}
	if elapsed < 45*time.Millisecond {
		t.Fatalf("expected pacing delay >= 45ms, got %v", elapsed)
	}

	cancelCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := b.Read(cancelCtx, "https://www.linkedin.com/jobs/", "() => 123"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded during pacing, got %v", err)
	}
}

func TestMultiplexedSessionsAndReconnect(t *testing.T) {
	var connCount atomic.Int32
	var targetSeq atomic.Int32

	srv := startMockCDP(t, func(req mockCDPRequest) (any, map[string]any, bool) {
		switch req.Method {
		case "Target.createTarget":
			n := targetSeq.Add(1)
			return map[string]string{"targetId": "tab-" + string(rune('0'+n))}, nil, false
		case "Target.attachToTarget":
			return map[string]string{"sessionId": "sess-" + req.Params["targetId"].(string)}, nil, false
		case "Page.navigate":
			return struct{}{}, nil, false
		case "Runtime.evaluate":
			return map[string]any{
				"result": map[string]any{"value": map[string]any{"state": "ready", "value": req.SessionID}},
			}, nil, false
		case "Target.closeTarget":
			c := connCount.Load()
			return map[string]bool{"success": true}, nil, c == 0 && targetSeq.Load() == 2
		default:
			return struct{}{}, nil, false
		}
	})
	defer srv.Close()

	b, err := New(wsURLFromServer(srv), WithMaxSlots(2), WithPollInterval(5*time.Millisecond), WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, err := b.Read(context.Background(), "https://www.linkedin.com/jobs/", "() => 'ok'")
			if err != nil {
				errs <- err
				return
			}
			if !strings.Contains(string(val), "sess-tab-") {
				errs <- errors.New("missing session id in result: " + string(val))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Wait for the simulated disconnect after the second closeTarget, then verify reconnect.
	connCount.Store(1)
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c != nil {
		select {
		case <-c.done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for disconnect detection")
		}
	}

	val, err := b.Read(context.Background(), "https://www.linkedin.com/feed/", "() => 'reconnected'")
	if err != nil {
		t.Fatalf("Read after reconnect failed: %v", err)
	}
	if !strings.Contains(string(val), "sess-tab-") {
		t.Fatalf("unexpected reconnect result: %s", val)
	}
}

func TestUnavailableDebugger(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	wsURL := wsURLFromServer(srv)
	srv.Close()

	b, err := New(wsURL, WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if _, err := b.Read(context.Background(), "https://www.linkedin.com/feed/", "() => 1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestDiscoverWSPriority(t *testing.T) {
	root := t.TempDir()
	xdgDir := filepath.Join(root, "xdg")
	homeDir := filepath.Join(root, "home")

	writePortFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	xdgChrome := filepath.Join(xdgDir, "google-chrome", "DevToolsActivePort")
	homeChrome := filepath.Join(homeDir, ".config", "google-chrome", "DevToolsActivePort")
	homeChromium := filepath.Join(homeDir, ".config", "chromium", "DevToolsActivePort")

	// Empty env returns ErrUnavailable.
	if _, err := DiscoverWS(func(string) string { return "" }); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}

	// Priority 3: $HOME/.config/chromium/DevToolsActivePort
	writePortFile(homeChromium, "9224\n/devtools/browser/chromium\n")
	env := map[string]string{"XDG_CONFIG_HOME": xdgDir, "HOME": homeDir}
	getenv := func(k string) string { return env[k] }

	got, err := DiscoverWS(getenv)
	if err != nil || got != "ws://127.0.0.1:9224/devtools/browser/chromium" {
		t.Fatalf("priority 3 got (%q, %v)", got, err)
	}

	// Priority 2: $HOME/.config/google-chrome/DevToolsActivePort beats chromium
	writePortFile(homeChrome, "9223\n/devtools/browser/home-chrome\n")
	got, err = DiscoverWS(getenv)
	if err != nil || got != "ws://127.0.0.1:9223/devtools/browser/home-chrome" {
		t.Fatalf("priority 2 got (%q, %v)", got, err)
	}

	// Priority 1: $XDG_CONFIG_HOME/google-chrome/DevToolsActivePort beats $HOME
	writePortFile(xdgChrome, "9222\n/devtools/browser/xdg-chrome\n")
	got, err = DiscoverWS(getenv)
	if err != nil || got != "ws://127.0.0.1:9222/devtools/browser/xdg-chrome" {
		t.Fatalf("priority 1 got (%q, %v)", got, err)
	}
}
