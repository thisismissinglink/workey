package pool

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultBaseCooldown    = 60 * time.Second
	maxRateLimitCooldown   = 30 * time.Minute
	defaultAuthCooldown    = 15 * time.Minute
	defaultMaxInFlight     = 4
	errorCooldown          = 15 * time.Second
	errorCooldownThreshold = 3
	defaultUserSessionTTL  = 24 * time.Hour
	userIDPrefix           = "usr_"
	userIDRandomBytes      = 16
)

// Session holds the credentials and optional transport metadata for a session.
type Session struct {
	ID         string `json:"id"`
	LiAt       string `json:"li_at"`
	JSESSIONID string `json:"jsessionid"`
	BCookie    string `json:"bcookie,omitempty"`
	BSCookie   string `json:"bscookie,omitempty"`
	Proxy      string `json:"proxy,omitempty"`
	UserAgent  string `json:"user_agent,omitempty"`
}

// Outcome describes the result of using a leased session.
type Outcome int

const (
	OutcomeOK Outcome = iota
	OutcomeRateLimited
	OutcomeAuthFailed
	OutcomeError
)

// String returns a human-readable label for the outcome.
func (o Outcome) String() string {
	switch o {
	case OutcomeOK:
		return "ok"
	case OutcomeRateLimited:
		return "rate_limited"
	case OutcomeAuthFailed:
		return "auth_failed"
	case OutcomeError:
		return "error"
	default:
		return fmt.Sprintf("outcome(%d)", int(o))
	}
}

// Health summarizes the live state of the session pool.
type Health struct {
	Total        int `json:"sessions_total"`
	Healthy      int `json:"sessions_healthy"`
	Cooldown     int `json:"sessions_cooldown"`
	Unhealthy    int `json:"sessions_unhealthy"`
	ActiveLeases int `json:"active_leases"`
	UserSessions int `json:"user_sessions"`
}

type poolError struct {
	code string
	msg  string
}

func (e *poolError) Error() string     { return e.msg }
func (e *poolError) ErrorCode() string { return e.code }

var (
	// ErrNoAvailableSession indicates no pool session is currently eligible for acquisition.
	ErrNoAvailableSession = &poolError{
		code: "no_available_session",
		msg:  "no available session in pool",
	}

	// ErrSessionNotFound indicates the requested user session does not exist or has expired.
	ErrSessionNotFound = &poolError{
		code: "session_not_found",
		msg:  "session not found",
	}
)

// LoadJSONL parses newline-delimited JSON sessions from r, ignoring blank lines
// and lines starting with '#'.
func LoadJSONL(r io.Reader) ([]Session, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var sessions []Session
	seen := make(map[string]struct{})
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		var sess Session
		if err := json.Unmarshal([]byte(trimmed), &sess); err != nil {
			return nil, fmt.Errorf("line %d: invalid json: %w", lineNum, err)
		}
		if err := validateSession(sess, seen); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}

		seen[sess.ID] = struct{}{}
		sessions = append(sessions, sess)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read sessions: %w", err)
	}
	return sessions, nil
}

// LoadFile opens path and parses its newline-delimited JSON sessions.
func LoadFile(path string) ([]Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return LoadJSONL(f)
}

func validateSession(sess Session, seen map[string]struct{}) error {
	if strings.TrimSpace(sess.ID) == "" {
		return fmt.Errorf("missing required field id")
	}
	if strings.TrimSpace(sess.LiAt) == "" {
		return fmt.Errorf("missing required field li_at")
	}
	if strings.TrimSpace(sess.JSESSIONID) == "" {
		return fmt.Errorf("missing required field jsessionid")
	}
	if _, exists := seen[sess.ID]; exists {
		return fmt.Errorf("duplicate session id %q", sess.ID)
	}
	if sess.Proxy != "" {
		u, err := url.Parse(sess.Proxy)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("invalid proxy url")
		}
	}
	return nil
}

// ValidateSessions validates a set of pooled sessions, including uniqueness of IDs.
func ValidateSessions(sessions []Session) error {
	seen := make(map[string]struct{}, len(sessions))
	for i, sess := range sessions {
		if err := validateSession(sess, seen); err != nil {
			return fmt.Errorf("session %d: %w", i+1, err)
		}
		seen[sess.ID] = struct{}{}
	}
	return nil
}

// Option configures a Pool created by New.
type Option func(*Pool)

// WithClock overrides the time source used by the pool.
func WithClock(clock func() time.Time) Option {
	return func(p *Pool) {
		if clock != nil {
			p.clock = clock
		}
	}
}

// WithBaseCooldown sets the initial cooldown duration for rate-limited sessions.
func WithBaseCooldown(d time.Duration) Option {
	return func(p *Pool) {
		if d > 0 {
			p.baseCooldown = d
		}
	}
}

// WithAuthCooldown sets how long a session remains unhealthy after an auth failure.
func WithAuthCooldown(d time.Duration) Option {
	return func(p *Pool) {
		if d > 0 {
			p.authCooldown = d
		}
	}
}

// WithMaxInFlightPerSession sets the maximum concurrent leases allowed per session.
func WithMaxInFlightPerSession(n int) Option {
	return func(p *Pool) {
		if n > 0 {
			p.maxInFlightPerSession = n
		}
	}
}

type sessionEntry struct {
	sess              Session
	inFlight          int
	lastUsed          time.Time
	lastUseSeq        uint64
	rateLimitFailures int
	consecutiveErrors int
	cooldownUntil     time.Time
	unhealthyUntil    time.Time
}

func (e *sessionEntry) isUnhealthy(now time.Time) bool {
	return now.Before(e.unhealthyUntil)
}

func (e *sessionEntry) isCooldown(now time.Time) bool {
	return now.Before(e.cooldownUntil)
}

func (e *sessionEntry) isBlocked(now time.Time) bool {
	return e.isUnhealthy(now) || e.isCooldown(now)
}

type userEntry struct {
	sess      Session
	expiresAt time.Time
}

// Pool manages session rotation, concurrency limits, circuit-breaker cooldowns,
// and ephemeral user-registered sessions.
type Pool struct {
	mu                    sync.Mutex
	clock                 func() time.Time
	baseCooldown          time.Duration
	authCooldown          time.Duration
	maxInFlightPerSession int
	seq                   uint64
	sessions              []*sessionEntry
	retired               []*sessionEntry
	users                 map[string]userEntry
}

// New constructs a Pool from the given sessions and options.
func New(sessions []Session, opts ...Option) *Pool {
	p := &Pool{
		clock:                 time.Now,
		baseCooldown:          defaultBaseCooldown,
		authCooldown:          defaultAuthCooldown,
		maxInFlightPerSession: defaultMaxInFlight,
		sessions:              make([]*sessionEntry, 0, len(sessions)),
		users:                 make(map[string]userEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	for _, sess := range sessions {
		p.sessions = append(p.sessions, &sessionEntry{sess: sess})
	}
	return p
}

// Lease represents an active checkout of a pooled session.
type Lease struct {
	Session Session
	state   *leaseState
}

type leaseState struct {
	once  sync.Once
	pool  *Pool
	entry *sessionEntry
}

// Release returns the leased session to the pool and updates its circuit-breaker state.
// Release is idempotent; subsequent calls are no-ops.
func (l Lease) Release(outcome Outcome) {
	if l.state == nil {
		return
	}
	l.state.once.Do(func() {
		l.state.pool.release(l.state.entry, outcome)
	})
}

// Acquire selects the least-busy eligible session not in excludeIDs and returns a Lease.
func (p *Pool) Acquire(excludeIDs ...string) (Lease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.clock()
	var best *sessionEntry
	inFlightByID := make(map[string]int, len(p.sessions)+len(p.retired))
	for _, entry := range p.sessions {
		inFlightByID[entry.sess.ID] += entry.inFlight
	}
	for _, entry := range p.retired {
		inFlightByID[entry.sess.ID] += entry.inFlight
	}

	for _, entry := range p.sessions {
		if len(excludeIDs) > 0 && slices.Contains(excludeIDs, entry.sess.ID) {
			continue
		}
		if entry.isBlocked(now) || inFlightByID[entry.sess.ID] >= p.maxInFlightPerSession {
			continue
		}
		if best == nil || isBetterCandidateWithLoad(entry, inFlightByID[entry.sess.ID], best, inFlightByID[best.sess.ID]) {
			best = entry
		}
	}

	if best == nil {
		return Lease{}, ErrNoAvailableSession
	}

	p.seq++
	best.inFlight++
	best.lastUsed = now
	best.lastUseSeq = p.seq

	return Lease{
		Session: best.sess,
		state: &leaseState{
			pool:  p,
			entry: best,
		},
	}, nil
}

// ReplaceSessions atomically replaces pooled sessions. Identical entries retain state.
func (p *Pool) ReplaceSessions(sessions []Session) error {
	if err := ValidateSessions(sessions); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	old := make(map[string]*sessionEntry, len(p.sessions))
	for _, e := range p.sessions {
		old[e.sess.ID] = e
	}
	next := make([]*sessionEntry, 0, len(sessions))
	used := make(map[*sessionEntry]bool)
	for _, s := range sessions {
		if e := old[s.ID]; e != nil && e.sess == s {
			next = append(next, e)
			used[e] = true
		} else {
			next = append(next, &sessionEntry{sess: s})
		}
	}
	for _, e := range p.sessions {
		if !used[e] && e.inFlight > 0 {
			p.retired = append(p.retired, e)
		}
	}
	p.sessions = next
	return nil
}

func isBetterCandidateWithLoad(candidate *sessionEntry, candidateLoad int, current *sessionEntry, currentLoad int) bool {
	if candidateLoad != currentLoad {
		return candidateLoad < currentLoad
	}
	if !candidate.lastUsed.Equal(current.lastUsed) {
		return candidate.lastUsed.Before(current.lastUsed)
	}
	return candidate.lastUseSeq < current.lastUseSeq
}

func (p *Pool) release(entry *sessionEntry, outcome Outcome) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if entry.inFlight > 0 {
		entry.inFlight--
	}
	if entry.inFlight == 0 {
		for i, e := range p.retired {
			if e == entry {
				p.retired = slices.Delete(p.retired, i, i+1)
				break
			}
		}
	}

	now := p.clock()
	switch outcome {
	case OutcomeOK:
		entry.rateLimitFailures = 0
		entry.consecutiveErrors = 0
	case OutcomeRateLimited:
		entry.rateLimitFailures++
		cooldown := backoffDuration(p.baseCooldown, maxRateLimitCooldown, entry.rateLimitFailures)
		if until := now.Add(cooldown); until.After(entry.cooldownUntil) {
			entry.cooldownUntil = until
		}
	case OutcomeAuthFailed:
		if until := now.Add(p.authCooldown); until.After(entry.unhealthyUntil) {
			entry.unhealthyUntil = until
		}
	case OutcomeError:
		entry.consecutiveErrors++
		if entry.consecutiveErrors >= errorCooldownThreshold {
			if until := now.Add(errorCooldown); until.After(entry.cooldownUntil) {
				entry.cooldownUntil = until
			}
		}
	}
}

func backoffDuration(base, max time.Duration, failures int) time.Duration {
	if base <= 0 {
		return 0
	}
	d := base
	for i := 1; i < failures; i++ {
		if d >= max || d > max/2 {
			return max
		}
		d *= 2
	}
	if d > max {
		return max
	}
	return d
}

// RegisterUser stores a user-supplied session with the given TTL (defaulting to 24h
// when ttl <= 0) and returns its generated opaque identifier.
func (p *Pool) RegisterUser(sess Session, ttl time.Duration) (string, error) {
	var buf [userIDRandomBytes]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate user session id: %w", err)
	}
	id := userIDPrefix + hex.EncodeToString(buf[:])

	if ttl <= 0 {
		ttl = defaultUserSessionTTL
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.users[id] = userEntry{
		sess:      sess,
		expiresAt: p.clock().Add(ttl),
	}
	return id, nil
}

// GetUser retrieves a non-expired user session by ID, pruning it if expired.
func (p *Pool) GetUser(id string) (Session, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	entry, ok := p.users[id]
	if !ok {
		return Session{}, false
	}
	if !p.clock().Before(entry.expiresAt) {
		delete(p.users, id)
		return Session{}, false
	}
	return entry.sess, true
}

// DeleteUser removes a user session by ID and reports whether an active entry existed.
func (p *Pool) DeleteUser(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	entry, ok := p.users[id]
	if !ok {
		return false
	}
	delete(p.users, id)
	return p.clock().Before(entry.expiresAt)
}

// Health returns a live snapshot of session counts, active leases, and user sessions.
func (p *Pool) Health() Health {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.clock()
	h := Health{
		Total: len(p.sessions),
	}

	for _, entry := range p.sessions {
		h.ActiveLeases += entry.inFlight
		switch {
		case entry.isUnhealthy(now):
			h.Unhealthy++
		case entry.isCooldown(now):
			h.Cooldown++
		default:
			h.Healthy++
		}
	}
	for _, entry := range p.retired {
		h.ActiveLeases += entry.inFlight
	}

	for id, entry := range p.users {
		if !now.Before(entry.expiresAt) {
			delete(p.users, id)
			continue
		}
		h.UserSessions++
	}

	return h
}
