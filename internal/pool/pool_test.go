package pool

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestLoadJSONL(t *testing.T) {
	t.Run("valid with comments and blank lines", func(t *testing.T) {
		input := `
# leading comment

  # indented comment
{"id":"s1","li_at":"li1","jsessionid":"js1"}
   
{"id":"s2","li_at":"li2","jsessionid":"js2","bcookie":"bc2","bscookie":"bsc2","proxy":"socks5://user:pass@127.0.0.1:1080","user_agent":"ua/1.0"}
{"id":"s3","li_at":"li3","jsessionid":"js3","proxy":"http://proxy.example.com:8080"}
`
		got, err := LoadJSONL(strings.NewReader(input))
		if err != nil {
			t.Fatalf("LoadJSONL returned unexpected error: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("expected 3 sessions, got %d", len(got))
		}
		if got[0].ID != "s1" || got[0].LiAt != "li1" || got[0].JSESSIONID != "js1" || got[0].BCookie != "" || got[0].BSCookie != "" {
			t.Fatalf("unexpected first session: %+v", got[0])
		}
		if got[1].Proxy != "socks5://user:pass@127.0.0.1:1080" || got[1].UserAgent != "ua/1.0" || got[1].BCookie != "bc2" || got[1].BSCookie != "bsc2" {
			t.Fatalf("unexpected second session: %+v", got[1])
		}
	})

	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "missing id",
			input: `{"li_at":"li1","jsessionid":"js1"}`,
		},
		{
			name:  "missing li_at",
			input: `{"id":"s1","jsessionid":"js1"}`,
		},
		{
			name:  "missing jsessionid",
			input: `{"id":"s1","li_at":"li1"}`,
		},
		{
			name:  "duplicate id",
			input: "{\"id\":\"s1\",\"li_at\":\"li1\",\"jsessionid\":\"js1\"}\n{\"id\":\"s1\",\"li_at\":\"li2\",\"jsessionid\":\"js2\"}\n",
		},
		{
			name:  "invalid proxy scheme",
			input: `{"id":"s1","li_at":"li1","jsessionid":"js1","proxy":"://bad"}`,
		},
		{
			name:  "invalid proxy missing host",
			input: `{"id":"s1","li_at":"li1","jsessionid":"js1","proxy":"http://"}`,
		},
		{
			name:  "invalid proxy no scheme or host",
			input: `{"id":"s1","li_at":"li1","jsessionid":"js1","proxy":"not-a-url"}`,
		},
		{
			name:  "invalid json",
			input: `{"id":"s1",`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadJSONL(strings.NewReader(tc.input)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestValidateSessionsDoesNotExposeProxy(t *testing.T) {
	err := ValidateSessions([]Session{{ID: "s1", LiAt: "secret", JSESSIONID: "secret", Proxy: "http://user:password@:bad"}})
	if err == nil || strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "user") {
		t.Fatalf("expected sanitized validation error, got %v", err)
	}
}

func TestReplaceSessionsRetiresLeasesAndPreservesUnchanged(t *testing.T) {
	p := New([]Session{
		{ID: "same", LiAt: "a", JSESSIONID: "1"},
		{ID: "rotate", LiAt: "old", JSESSIONID: "2"},
	}, WithMaxInFlightPerSession(1))
	unchanged := p.sessions[0]
	oldLease, err := p.Acquire("same")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ReplaceSessions([]Session{
		{ID: "same", LiAt: "a", JSESSIONID: "1"},
		{ID: "rotate", LiAt: "new", JSESSIONID: "3"},
	}); err != nil {
		t.Fatal(err)
	}
	if p.sessions[0] != unchanged {
		t.Fatal("unchanged entry lost identity")
	}
	if _, err := p.Acquire("same"); !errors.Is(err, ErrNoAvailableSession) {
		t.Fatalf("retired lease should count against logical ID capacity: %v", err)
	}
	oldLease.Release(OutcomeAuthFailed)
	next, err := p.Acquire("same")
	if err != nil {
		t.Fatal(err)
	}
	next.Release(OutcomeOK)
	if err := p.ReplaceSessions(nil); err != nil {
		t.Fatal(err)
	}
	if h := p.Health(); h.Total != 0 {
		t.Fatalf("empty refresh: %+v", h)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.jsonl")
	content := "# test file\n{\"id\":\"s1\",\"li_at\":\"li1\",\"jsessionid\":\"js1\"}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile returned error: %v", err)
	}
	if len(got) != 1 || got[0].ID != "s1" {
		t.Fatalf("unexpected sessions: %+v", got)
	}

	if _, err := LoadFile(filepath.Join(dir, "missing.jsonl")); err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
}

func TestSentinelErrorCodes(t *testing.T) {
	if got := ErrNoAvailableSession.ErrorCode(); got != "no_available_session" {
		t.Fatalf("ErrNoAvailableSession.ErrorCode() = %q, want %q", got, "no_available_session")
	}
	if got := ErrSessionNotFound.ErrorCode(); got != "session_not_found" {
		t.Fatalf("ErrSessionNotFound.ErrorCode() = %q, want %q", got, "session_not_found")
	}

	var coded interface{ ErrorCode() string }
	if !errors.As(ErrNoAvailableSession, &coded) || coded.ErrorCode() != "no_available_session" {
		t.Fatalf("errors.As failed for ErrNoAvailableSession")
	}
	if !errors.As(ErrSessionNotFound, &coded) || coded.ErrorCode() != "session_not_found" {
		t.Fatalf("errors.As failed for ErrSessionNotFound")
	}
}

func TestAcquireRotationExcludeLimitAndIdempotentRelease(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	sessions := []Session{
		{ID: "s1", LiAt: "a", JSESSIONID: "1"},
		{ID: "s2", LiAt: "b", JSESSIONID: "2"},
		{ID: "s3", LiAt: "c", JSESSIONID: "3"},
	}
	p := New(sessions, WithClock(clk.Now), WithMaxInFlightPerSession(2))

	// Sequential acquire/release rotates oldest-used even under frozen clock.
	var order []string
	for range 6 {
		lease, err := p.Acquire()
		if err != nil {
			t.Fatalf("Acquire failed: %v", err)
		}
		order = append(order, lease.Session.ID)
		lease.Release(OutcomeOK)
	}
	wantOrder := []string{"s1", "s2", "s3", "s1", "s2", "s3"}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Fatalf("rotation order = %v, want %v", order, wantOrder)
		}
	}

	// Exclude IDs skips specified sessions.
	l1, err := p.Acquire("s1", "s2")
	if err != nil {
		t.Fatalf("Acquire with excludes failed: %v", err)
	}
	if l1.Session.ID != "s3" {
		t.Fatalf("expected s3, got %s", l1.Session.ID)
	}
	if _, err := p.Acquire("s1", "s2", "s3"); !errors.Is(err, ErrNoAvailableSession) {
		t.Fatalf("expected ErrNoAvailableSession when all excluded, got %v", err)
	}
	l1.Release(OutcomeOK)

	// Least-busy selection and maxInFlightPerSession saturation.
	var active []Lease
	for range 6 {
		l, err := p.Acquire()
		if err != nil {
			t.Fatalf("Acquire within capacity failed: %v", err)
		}
		active = append(active, l)
	}
	if h := p.Health(); h.ActiveLeases != 6 || h.Healthy != 3 {
		t.Fatalf("unexpected health at full capacity: %+v", h)
	}
	if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
		t.Fatalf("expected ErrNoAvailableSession when saturated, got %v", err)
	}

	// Idempotent Release: multiple calls (including on a copied Lease) only release once
	// and ignore outcomes after the first Release.
	leaseCopy := active[0]
	active[0].Release(OutcomeOK)
	active[0].Release(OutcomeAuthFailed)
	leaseCopy.Release(OutcomeRateLimited)

	if h := p.Health(); h.ActiveLeases != 5 || h.Unhealthy != 0 || h.Cooldown != 0 {
		t.Fatalf("idempotent Release failed, health = %+v", h)
	}

	for _, l := range active[1:] {
		l.Release(OutcomeOK)
	}
	if h := p.Health(); h.ActiveLeases != 0 {
		t.Fatalf("expected 0 active leases, got %d", h.ActiveLeases)
	}
}

func TestCircuitBreakerBackoffAndRecovery(t *testing.T) {
	t.Run("rate limit exponential backoff capped at 30m and reset on OK", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		p := New(
			[]Session{{ID: "s1", LiAt: "a", JSESSIONID: "1"}},
			WithClock(clk.Now),
			WithBaseCooldown(10*time.Minute),
		)

		// 1st rate limit -> 10m cooldown.
		l, err := p.Acquire()
		if err != nil {
			t.Fatalf("Acquire failed: %v", err)
		}
		l.Release(OutcomeRateLimited)

		if h := p.Health(); h.Cooldown != 1 || h.Healthy != 0 {
			t.Fatalf("expected 1 cooldown session, got %+v", h)
		}
		if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
			t.Fatalf("expected ErrNoAvailableSession during cooldown, got %v", err)
		}

		clk.Advance(9*time.Minute + 59*time.Second)
		if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
			t.Fatalf("expected ErrNoAvailableSession just before expiry, got %v", err)
		}

		clk.Advance(1 * time.Second)
		l, err = p.Acquire()
		if err != nil {
			t.Fatalf("expected recovery after 10m, got %v", err)
		}

		// 2nd rate limit -> 20m cooldown.
		l.Release(OutcomeRateLimited)
		clk.Advance(19 * time.Minute)
		if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
			t.Fatalf("expected still in 20m cooldown, got %v", err)
		}
		clk.Advance(1 * time.Minute)
		l, err = p.Acquire()
		if err != nil {
			t.Fatalf("expected recovery after 20m, got %v", err)
		}

		// 3rd rate limit -> 40m uncapped, capped at 30m.
		l.Release(OutcomeRateLimited)
		clk.Advance(29 * time.Minute)
		if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
			t.Fatalf("expected still in 30m capped cooldown, got %v", err)
		}
		clk.Advance(1 * time.Minute)
		l, err = p.Acquire()
		if err != nil {
			t.Fatalf("expected recovery after 30m cap, got %v", err)
		}

		// OutcomeOK resets consecutive failure count back to 0.
		l.Release(OutcomeOK)

		l, err = p.Acquire()
		if err != nil {
			t.Fatalf("Acquire after OK failed: %v", err)
		}
		l.Release(OutcomeRateLimited)
		clk.Advance(10 * time.Minute)
		if l, err = p.Acquire(); err != nil {
			t.Fatalf("expected 10m base cooldown after reset, got %v", err)
		}
		l.Release(OutcomeOK)
	})

	t.Run("auth failed marks unhealthy until authCooldown", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		p := New(
			[]Session{{ID: "s1", LiAt: "a", JSESSIONID: "1"}},
			WithClock(clk.Now),
			WithAuthCooldown(15*time.Minute),
		)

		l, err := p.Acquire()
		if err != nil {
			t.Fatalf("Acquire failed: %v", err)
		}
		l.Release(OutcomeAuthFailed)

		if h := p.Health(); h.Unhealthy != 1 || h.Healthy != 0 || h.Cooldown != 0 {
			t.Fatalf("expected 1 unhealthy session, got %+v", h)
		}
		clk.Advance(14*time.Minute + 59*time.Second)
		if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
			t.Fatalf("expected ErrNoAvailableSession while unhealthy, got %v", err)
		}

		clk.Advance(1 * time.Second)
		if h := p.Health(); h.Healthy != 1 || h.Unhealthy != 0 {
			t.Fatalf("expected recovered healthy session, got %+v", h)
		}
		l, err = p.Acquire()
		if err != nil {
			t.Fatalf("expected Acquire after auth cooldown, got %v", err)
		}
		l.Release(OutcomeOK)
	})

	t.Run("outcome error triggers 15s cooldown after 3 consecutive errors", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		p := New(
			[]Session{{ID: "s1", LiAt: "a", JSESSIONID: "1"}},
			WithClock(clk.Now),
		)

		// 2 errors followed by OK should not trigger cooldown.
		for range 2 {
			l, err := p.Acquire()
			if err != nil {
				t.Fatalf("Acquire failed: %v", err)
			}
			l.Release(OutcomeError)
		}
		l, err := p.Acquire()
		if err != nil {
			t.Fatalf("expected available after 2 errors, got %v", err)
		}
		l.Release(OutcomeOK)

		// 3 consecutive errors trigger 15s cooldown.
		for i := range 3 {
			l, err := p.Acquire()
			if err != nil {
				t.Fatalf("Acquire %d failed: %v", i, err)
			}
			l.Release(OutcomeError)
		}

		if h := p.Health(); h.Cooldown != 1 {
			t.Fatalf("expected cooldown after 3 consecutive errors, got %+v", h)
		}
		if _, err := p.Acquire(); !errors.Is(err, ErrNoAvailableSession) {
			t.Fatalf("expected ErrNoAvailableSession during 15s error cooldown, got %v", err)
		}

		clk.Advance(15 * time.Second)
		if l, err = p.Acquire(); err != nil {
			t.Fatalf("expected recovery after 15s error cooldown, got %v", err)
		}
		l.Release(OutcomeOK)
	})
}

func TestUserSessions(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := New(nil, WithClock(clk.Now))

	sess1 := Session{ID: "u1", LiAt: "li_user1", JSESSIONID: "js_user1", Proxy: "http://127.0.0.1:8080"}
	id1, err := p.RegisterUser(sess1, 10*time.Minute)
	if err != nil {
		t.Fatalf("RegisterUser failed: %v", err)
	}
	if !strings.HasPrefix(id1, "usr_") || len(id1) != 4+32 {
		t.Fatalf("unexpected user ID format %q", id1)
	}

	// Default TTL (24h when ttl <= 0).
	sess2 := Session{ID: "u2", LiAt: "li_user2", JSESSIONID: "js_user2"}
	id2, err := p.RegisterUser(sess2, 0)
	if err != nil {
		t.Fatalf("RegisterUser default TTL failed: %v", err)
	}
	if id1 == id2 {
		t.Fatalf("expected unique user IDs, got %q", id1)
	}

	if h := p.Health(); h.UserSessions != 2 {
		t.Fatalf("expected 2 user sessions, got %+v", h)
	}

	got1, ok := p.GetUser(id1)
	if !ok || got1 != sess1 {
		t.Fatalf("GetUser(%q) = (%+v, %v), want (%+v, true)", id1, got1, ok, sess1)
	}

	// Advance past id1 expiry (10m), before id2 expiry (24h).
	clk.Advance(10 * time.Minute)
	if _, ok := p.GetUser(id1); ok {
		t.Fatalf("expected id1 to be expired")
	}
	if _, ok := p.GetUser(id2); !ok {
		t.Fatalf("expected id2 to still be valid")
	}
	if h := p.Health(); h.UserSessions != 1 {
		t.Fatalf("expected 1 active user session after expiry, got %+v", h)
	}

	// Delete active session returns true, subsequent delete returns false.
	if !p.DeleteUser(id2) {
		t.Fatalf("expected DeleteUser(id2) to return true")
	}
	if p.DeleteUser(id2) {
		t.Fatalf("expected second DeleteUser(id2) to return false")
	}
	if _, ok := p.GetUser(id2); ok {
		t.Fatalf("expected deleted session not to be found")
	}

	// Advance past default 24h TTL for a newly registered session.
	id3, err := p.RegisterUser(sess2, -time.Second)
	if err != nil {
		t.Fatalf("RegisterUser negative TTL failed: %v", err)
	}
	clk.Advance(24*time.Hour - time.Second)
	if _, ok := p.GetUser(id3); !ok {
		t.Fatalf("expected id3 valid just before 24h")
	}
	clk.Advance(1 * time.Second)
	if p.DeleteUser(id3) {
		t.Fatalf("expected DeleteUser on expired id3 to return false")
	}
}

func TestPoolConcurrentRace(t *testing.T) {
	sessions := []Session{
		{ID: "s1", LiAt: "a1", JSESSIONID: "j1"},
		{ID: "s2", LiAt: "a2", JSESSIONID: "j2"},
		{ID: "s3", LiAt: "a3", JSESSIONID: "j3"},
		{ID: "s4", LiAt: "a4", JSESSIONID: "j4"},
	}
	p := New(
		sessions,
		WithBaseCooldown(5*time.Millisecond),
		WithAuthCooldown(10*time.Millisecond),
		WithMaxInFlightPerSession(4),
	)

	const workers = 16
	const iterations = 100

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := range workers {
		go func(workerID int) {
			defer wg.Done()
			for i := range iterations {
				lease, err := p.Acquire()
				if err == nil {
					var outcome Outcome
					switch (workerID + i) % 10 {
					case 0:
						outcome = OutcomeRateLimited
					case 1:
						outcome = OutcomeError
					default:
						outcome = OutcomeOK
					}
					lease.Release(outcome)
					lease.Release(OutcomeOK) // exercise idempotency concurrently
				}

				id, err := p.RegisterUser(Session{LiAt: "u", JSESSIONID: "j"}, 50*time.Millisecond)
				if err != nil {
					t.Errorf("RegisterUser failed: %v", err)
					return
				}
				_, _ = p.GetUser(id)
				_ = p.Health()
				_ = p.DeleteUser(id)
			}
		}(w)
	}
	wg.Wait()

	if h := p.Health(); h.ActiveLeases != 0 {
		t.Fatalf("expected 0 active leases after all goroutines finished, got %d", h.ActiveLeases)
	}
}
