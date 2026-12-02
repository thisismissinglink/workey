package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newHTTP2TestServer(handler http.Handler) *httptest.Server {
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	return srv
}

func TestTLSClient_GuestRequest(t *testing.T) {
	t.Parallel()

	var (
		gotMethod string
		gotQuery  string
		gotProto  string
		gotHeader http.Header
		gotBody   string
	)

	srv := newHTTP2TestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotQuery = r.URL.RawQuery
		gotProto = r.Proto
		gotHeader = r.Header.Clone()
		rawBody, _ := io.ReadAll(r.Body)
		gotBody = string(rawBody)

		w.Header().Set("X-Server-Reply", "ok")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"guest":true}`))
	}))
	defer srv.Close()

	client, err := NewTLSClient(
		WithAllowedHosts("127.0.0.1"),
		WithInsecureSkipVerify(true),
	)
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}

	resp, err := client.Do(context.Background(), Request{
		Method: "POST",
		URL:    srv.URL + "/voyager/api/guest?existing=1",
		Query: map[string]string{
			"count": "10",
			"start": "0",
		},
		Headers: map[string]string{
			"X-Custom-Header": "custom-value",
			"Accept-Language": "pt-BR,pt;q=0.9",
		},
		Body: `{"hello":"world"}`,
	})
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}

	if resp.Status != http.StatusCreated {
		t.Fatalf("Status = %d, want %d", resp.Status, http.StatusCreated)
	}
	if resp.Body != `{"guest":true}` {
		t.Fatalf("Body = %q, want %q", resp.Body, `{"guest":true}`)
	}
	if resp.Headers["X-Server-Reply"] != "ok" {
		t.Fatalf("Headers[X-Server-Reply] = %q, want %q", resp.Headers["X-Server-Reply"], "ok")
	}

	if gotProto != "HTTP/2.0" {
		t.Fatalf("server observed Proto = %q, want HTTP/2.0", gotProto)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("Method = %q, want POST", gotMethod)
	}
	if gotBody != `{"hello":"world"}` {
		t.Fatalf("request body = %q, want %q", gotBody, `{"hello":"world"}`)
	}
	if !strings.Contains(gotQuery, "existing=1") || !strings.Contains(gotQuery, "count=10") || !strings.Contains(gotQuery, "start=0") {
		t.Fatalf("unexpected RawQuery = %q", gotQuery)
	}

	if gotHeader.Get("Cookie") != "" {
		t.Fatalf("expected no Cookie on guest request, got %q", gotHeader.Get("Cookie"))
	}
	if gotHeader.Get("csrf-token") != "" {
		t.Fatalf("expected no csrf-token on guest request, got %q", gotHeader.Get("csrf-token"))
	}
	if gotHeader.Get("x-restli-protocol-version") != "" {
		t.Fatalf("expected no x-restli-protocol-version on guest request, got %q", gotHeader.Get("x-restli-protocol-version"))
	}
	if gotHeader.Get("User-Agent") == "" {
		t.Fatal("expected non-empty default User-Agent")
	}
	if gotHeader.Get("Accept-Language") != "pt-BR,pt;q=0.9" {
		t.Fatalf("Accept-Language = %q, want overridden value", gotHeader.Get("Accept-Language"))
	}
	if gotHeader.Get("sec-ch-ua-platform") != `"Linux"` {
		t.Fatalf("sec-ch-ua-platform = %q, want %q", gotHeader.Get("sec-ch-ua-platform"), `"Linux"`)
	}
	if gotHeader.Get("sec-fetch-dest") != "empty" {
		t.Fatalf("sec-fetch-dest = %q, want empty", gotHeader.Get("sec-fetch-dest"))
	}
	if gotHeader.Get("sec-fetch-mode") != "cors" {
		t.Fatalf("sec-fetch-mode = %q, want cors", gotHeader.Get("sec-fetch-mode"))
	}
	if gotHeader.Get("sec-fetch-site") != "same-origin" {
		t.Fatalf("sec-fetch-site = %q, want same-origin", gotHeader.Get("sec-fetch-site"))
	}
	if gotHeader.Get("X-Custom-Header") != "custom-value" {
		t.Fatalf("X-Custom-Header = %q, want custom-value", gotHeader.Get("X-Custom-Header"))
	}
}

func TestTLSClient_AuthenticatedRequest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		jsessionid     string
		headers        map[string]string
		wantCookie     string
		wantCSRF       string
		wantRestli     string
		wantUserAgent  string
		credsUserAgent string
	}{
		{
			name:           "unquoted jsessionid gets quoted in cookie and unquoted in csrf-token",
			jsessionid:     "ajax:9876543210",
			wantCookie:     `li_at=li-at-secret; JSESSIONID="ajax:9876543210"`,
			wantCSRF:       "ajax:9876543210",
			wantRestli:     "2.0.0",
			credsUserAgent: "CustomAgent/1.0",
			wantUserAgent:  "CustomAgent/1.0",
		},
		{
			name:       "already quoted jsessionid is normalized without double quoting",
			jsessionid: `"ajax:1122334455"`,
			headers: map[string]string{
				"x-restli-protocol-version": "1.0.0",
			},
			wantCookie:    `li_at=li-at-secret; JSESSIONID="ajax:1122334455"`,
			wantCSRF:      "ajax:1122334455",
			wantRestli:    "1.0.0",
			wantUserAgent: defaultUserAgent,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotHeader http.Header
			srv := newHTTP2TestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHeader = r.Header.Clone()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()

			client, err := NewTLSClient(
				WithAllowedHosts("127.0.0.1"),
				WithInsecureSkipVerify(true),
			)
			if err != nil {
				t.Fatalf("NewTLSClient() error = %v", err)
			}

			resp, err := client.Do(context.Background(), Request{
				Method:  http.MethodGet,
				URL:     srv.URL + "/voyager/api/me",
				Headers: tc.headers,
				Auth: &Credentials{
					LiAt:       "li-at-secret",
					JSESSIONID: tc.jsessionid,
					UserAgent:  tc.credsUserAgent,
				},
			})
			if err != nil {
				t.Fatalf("Do() error = %v", err)
			}
			if resp.Status != http.StatusOK {
				t.Fatalf("Status = %d, want 200", resp.Status)
			}

			if gotHeader.Get("Cookie") != tc.wantCookie {
				t.Fatalf("Cookie = %q, want %q", gotHeader.Get("Cookie"), tc.wantCookie)
			}
			if gotHeader.Get("csrf-token") != tc.wantCSRF {
				t.Fatalf("csrf-token = %q, want %q", gotHeader.Get("csrf-token"), tc.wantCSRF)
			}
			if gotHeader.Get("x-restli-protocol-version") != tc.wantRestli {
				t.Fatalf("x-restli-protocol-version = %q, want %q", gotHeader.Get("x-restli-protocol-version"), tc.wantRestli)
			}
			if gotHeader.Get("User-Agent") != tc.wantUserAgent {
				t.Fatalf("User-Agent = %q, want %q", gotHeader.Get("User-Agent"), tc.wantUserAgent)
			}
		})
	}
}

func TestTLSClient_DeviceCookies(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		bcookie    string
		bscookie   string
		wantCookie string
	}{
		{
			name:       "both bcookie and bscookie included when present",
			bcookie:    `"v=2&abc"`,
			bscookie:   `"v=1&xyz"`,
			wantCookie: `li_at=li-at-secret; JSESSIONID="ajax:9876543210"; bcookie="v=2&abc"; bscookie="v=1&xyz"`,
		},
		{
			name:       "only bcookie included when bscookie is empty",
			bcookie:    `"v=2&abc"`,
			bscookie:   "",
			wantCookie: `li_at=li-at-secret; JSESSIONID="ajax:9876543210"; bcookie="v=2&abc"`,
		},
		{
			name:       "only bscookie included when bcookie is empty",
			bcookie:    "   ",
			bscookie:   `"v=1&xyz"`,
			wantCookie: `li_at=li-at-secret; JSESSIONID="ajax:9876543210"; bscookie="v=1&xyz"`,
		},
		{
			name:       "both omitted when empty",
			bcookie:    "",
			bscookie:   "  ",
			wantCookie: `li_at=li-at-secret; JSESSIONID="ajax:9876543210"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotCookie string
			srv := newHTTP2TestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotCookie = r.Header.Get("Cookie")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()

			client, err := NewTLSClient(
				WithAllowedHosts("127.0.0.1"),
				WithInsecureSkipVerify(true),
			)
			if err != nil {
				t.Fatalf("NewTLSClient() error = %v", err)
			}

			resp, err := client.Do(context.Background(), Request{
				Method: http.MethodGet,
				URL:    srv.URL + "/voyager/api/me",
				Auth: &Credentials{
					LiAt:       "li-at-secret",
					JSESSIONID: "ajax:9876543210",
					BCookie:    tc.bcookie,
					BSCookie:   tc.bscookie,
				},
			})
			if err != nil {
				t.Fatalf("Do() error = %v", err)
			}
			if resp.Status != http.StatusOK {
				t.Fatalf("Status = %d, want 200", resp.Status)
			}
			if gotCookie != tc.wantCookie {
				t.Fatalf("Cookie header mismatch: got length %d, want length %d", len(gotCookie), len(tc.wantCookie))
			}
		})
	}
}

func TestTLSClient_HostAndSchemeValidation(t *testing.T) {
	t.Parallel()

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("plain-http-ok"))
	}))
	defer httpSrv.Close()

	// Default client allows only www.linkedin.com and linkedin.com over HTTPS.
	defaultClient, err := NewTLSClient()
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}

	if _, err := defaultClient.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    "https://evil.example.com/api",
	}); err == nil {
		t.Fatal("expected disallowed host error, got nil")
	}

	if _, err := defaultClient.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    "http://www.linkedin.com/feed",
	}); err == nil {
		t.Fatal("expected disallowed http scheme error, got nil")
	}

	// Client allowing 127.0.0.1 over HTTPS still rejects plain HTTP unless WithAllowHTTP(true).
	noHTTPClient, err := NewTLSClient(WithAllowedHosts("127.0.0.1"))
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}
	if _, err := noHTTPClient.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    httpSrv.URL,
	}); err == nil {
		t.Fatal("expected plain http rejection when allowHTTP=false, got nil")
	}

	// WithAllowHTTP(true) permits httptest.NewServer.
	allowHTTPClient, err := NewTLSClient(
		WithAllowedHosts("127.0.0.1"),
		WithAllowHTTP(true),
	)
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}
	resp, err := allowHTTPClient.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    httpSrv.URL,
	})
	if err != nil {
		t.Fatalf("Do() with allowHTTP=true error = %v", err)
	}
	if resp.Body != "plain-http-ok" {
		t.Fatalf("Body = %q, want plain-http-ok", resp.Body)
	}
}

func TestTLSClient_MaxBodyBytes(t *testing.T) {
	t.Parallel()

	srv := newHTTP2TestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/exact":
			_, _ = w.Write([]byte(strings.Repeat("a", 16)))
		case "/too-big":
			_, _ = w.Write([]byte(strings.Repeat("b", 17)))
		}
	}))
	defer srv.Close()

	client, err := NewTLSClient(
		WithAllowedHosts("127.0.0.1"),
		WithInsecureSkipVerify(true),
		WithMaxBodyBytes(16),
	)
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}

	resp, err := client.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    srv.URL + "/exact",
	})
	if err != nil {
		t.Fatalf("exact-size Do() error = %v", err)
	}
	if len(resp.Body) != 16 {
		t.Fatalf("len(Body) = %d, want 16", len(resp.Body))
	}

	if _, err := client.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    srv.URL + "/too-big",
	}); err == nil {
		t.Fatal("expected max body size error, got nil")
	}
}

func TestTLSClient_ContextCancellationAndTimeout(t *testing.T) {
	t.Parallel()

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	srv := newHTTP2TestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()

	client, err := NewTLSClient(
		WithAllowedHosts("127.0.0.1"),
		WithInsecureSkipVerify(true),
		WithTimeout(5*time.Second),
	)
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}

	// Pre-cancelled context must fail immediately.
	cancelledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := client.Do(cancelledCtx, Request{
		Method: http.MethodGet,
		URL:    srv.URL,
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled Do() error = %v, want context.Canceled", err)
	}

	// In-flight cancellation via caller context.
	inflightCtx, cancelInflight := context.WithCancel(context.Background())
	go func() {
		<-started
		cancelInflight()
	}()
	if _, err := client.Do(inflightCtx, Request{
		Method: http.MethodGet,
		URL:    srv.URL,
	}); err == nil {
		t.Fatal("expected error after in-flight cancellation, got nil")
	}

	// Client-level timeout enforcement.
	shortClient, err := NewTLSClient(
		WithAllowedHosts("127.0.0.1"),
		WithInsecureSkipVerify(true),
		WithTimeout(100*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}
	if _, err := shortClient.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    srv.URL,
	}); err == nil {
		t.Fatal("expected timeout error from short WithTimeout, got nil")
	}
}

func TestTLSClient_PreservesRawRestliQueryWhenQueryEmpty(t *testing.T) {
	t.Parallel()

	rawRestliQuery := "q=all&origin=GLOBAL_SEARCH_HEADER&start=0&count=10&query=(keywords:golang%20engineer,flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false)"

	var gotRawQuery string
	srv := newHTTP2TestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRawQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	client, err := NewTLSClient(
		WithAllowedHosts("127.0.0.1"),
		WithInsecureSkipVerify(true),
	)
	if err != nil {
		t.Fatalf("NewTLSClient() error = %v", err)
	}

	for _, emptyQuery := range []map[string]string{nil, {}} {
		gotRawQuery = ""
		resp, err := client.Do(context.Background(), Request{
			Method: http.MethodGet,
			URL:    srv.URL + "/voyager/api/search/dash/clusters?" + rawRestliQuery,
			Query:  emptyQuery,
		})
		if err != nil {
			t.Fatalf("Do() error = %v", err)
		}
		if resp.Status != http.StatusOK {
			t.Fatalf("Status = %d, want 200", resp.Status)
		}
		if gotRawQuery != rawRestliQuery {
			t.Fatalf("RawQuery = %q, want %q", gotRawQuery, rawRestliQuery)
		}
	}
}
