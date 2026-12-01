package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sync"
	"testing"
)

type recordedCall struct {
	rendered  bool
	targetURL string
	script    string
}

type fakeDriver struct {
	mu         sync.Mutex
	calls      []recordedCall
	loginCalls []string
	readFunc   func(ctx context.Context, rendered bool, targetURL, script string) ([]byte, error)
	loginFunc  func(ctx context.Context, loginURL string) (string, error)
}

func (d *fakeDriver) Read(ctx context.Context, targetURL, script string) ([]byte, error) {
	d.mu.Lock()
	d.calls = append(d.calls, recordedCall{rendered: false, targetURL: targetURL, script: script})
	fn := d.readFunc
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, false, targetURL, script)
	}
	return []byte(`{"ok":true}`), nil
}

func (d *fakeDriver) ReadRendered(ctx context.Context, targetURL, script string) ([]byte, error) {
	d.mu.Lock()
	d.calls = append(d.calls, recordedCall{rendered: true, targetURL: targetURL, script: script})
	fn := d.readFunc
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, true, targetURL, script)
	}
	return []byte(`{"ok":true}`), nil
}

func (d *fakeDriver) OpenLogin(ctx context.Context, loginURL string) (string, error) {
	d.mu.Lock()
	d.loginCalls = append(d.loginCalls, loginURL)
	fn := d.loginFunc
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, loginURL)
	}
	return loginURL, nil
}

func (d *fakeDriver) lastCall() recordedCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[len(d.calls)-1]
}

type builtScript struct {
	id   string
	args []any
}

type fakeScripts struct {
	mu      sync.Mutex
	built   []builtScript
	scripts map[string]string
	digests map[string]string
}

func newFakeScripts() *fakeScripts {
	return &fakeScripts{
		scripts: map[string]string{},
		digests: map[string]string{},
	}
}

func (s *fakeScripts) Build(id string, args ...any) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.built = append(s.built, builtScript{id: id, args: args})
	if custom, ok := s.scripts[id]; ok {
		return custom, nil
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s(%s)", id, string(encoded)), nil
}

func (s *fakeScripts) Digest(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.digests[id]; ok {
		return d, true
	}
	return "sha256-" + id, true
}

func (s *fakeScripts) CombinedDigest() string {
	return "combined-digest"
}

func (s *fakeScripts) lastBuilt() builtScript {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.built[len(s.built)-1]
}

type codedErr struct {
	code string
	msg  string
}

func (e codedErr) Error() string     { return e.msg }
func (e codedErr) ErrorCode() string { return e.code }

func TestDefaultRegistryOperationsPrepare(t *testing.T) {
	const base = "https://www.linkedin.com"

	reg := DefaultRegistry()
	if reg.Count() != 30 {
		t.Fatalf("expected 30 registered operations, got %d", reg.Count())
	}

	tests := []struct {
		name         string
		params       map[string]any
		wantURL      string
		wantScriptID string
		wantRendered bool
		wantArgs     []any
	}{
		{
			name:         "auth.validate",
			wantURL:      base + "/in/me/",
			wantScriptID: "auth_session",
			wantRendered: false,
		},
		{
			name:         "auth.me",
			wantURL:      base + "/in/me/",
			wantScriptID: "auth_session",
			wantRendered: false,
		},
		{
			name:         "feed.list.default",
			wantURL:      base + "/feed/foryou/",
			wantScriptID: "feed",
			wantRendered: true,
			wantArgs:     []any{0},
		},
		{
			name:         "feed.list.recent",
			params:       map[string]any{"limit": float64(15), "sort": "recent"},
			wantURL:      base + "/feed/?sortOrder=chronological",
			wantScriptID: "feed",
			wantRendered: true,
			wantArgs:     []any{15},
		},
		{
			name:         "post.get.numeric",
			params:       map[string]any{"id": "123456789"},
			wantURL:      base + "/feed/update/urn:li:activity:123456789/",
			wantScriptID: "post_detail",
			wantRendered: true,
			wantArgs:     []any{map[string]int{"maxComments": 20}},
		},
		{
			name:         "post.get.urn",
			params:       map[string]any{"id": "urn:li:ugcPost:98765"},
			wantURL:      base + "/feed/update/urn:li:ugcPost:98765/",
			wantScriptID: "post_detail",
			wantRendered: true,
			wantArgs:     []any{map[string]int{"maxComments": 20}},
		},
		{
			name:         "post.get.slug",
			params:       map[string]any{"id": "jane-doe_hello-world-activity-123"},
			wantURL:      base + "/posts/jane-doe_hello-world-activity-123/",
			wantScriptID: "post_detail",
			wantRendered: true,
			wantArgs:     []any{map[string]int{"maxComments": 20}},
		},
		{
			name:         "post.comments",
			params:       map[string]any{"id": "123456789", "limit": 35},
			wantURL:      base + "/feed/update/urn:li:activity:123456789/",
			wantScriptID: "post_detail",
			wantRendered: true,
			wantArgs:     []any{map[string]int{"maxComments": 35}},
		},
		{
			name:         "profile.posts",
			params:       map[string]any{"slug": "ada-lovelace", "limit": 12},
			wantURL:      base + "/in/ada-lovelace/recent-activity/all/",
			wantScriptID: "entity_posts",
			wantRendered: true,
			wantArgs:     []any{map[string]int{"limit": 12}},
		},
		{
			name:         "company.posts",
			params:       map[string]any{"slug": "acme-corp"},
			wantURL:      base + "/company/acme-corp/posts/",
			wantScriptID: "entity_posts",
			wantRendered: true,
			wantArgs:     []any{map[string]int{"limit": 10}},
		},
		{
			name:         "jobs.list.recommendations",
			params:       map[string]any{"limit": 25},
			wantURL:      base + "/jobs/",
			wantScriptID: "jobs",
			wantRendered: true,
			wantArgs:     []any{25, ""},
		},
		{
			name:         "jobs.list.source",
			params:       map[string]any{"source": "preferences"},
			wantURL:      base + "/jobs/",
			wantScriptID: "jobs",
			wantRendered: true,
			wantArgs:     []any{0, "preferences"},
		},
		{
			name:         "jobs.list.source_url",
			params:       map[string]any{"source_url": base + "/jobs/search-results/?keywords=go&origin=PREFERENCES_LANDING&originToLandingJobPostings=1,2", "page": 2},
			wantURL:      base + "/jobs/search-results/?keywords=go&origin=PREFERENCES_LANDING&start=25",
			wantScriptID: "jobs",
			wantRendered: true,
			wantArgs:     []any{0, ""},
		},
		{
			name: "jobs.list.search_filters",
			params: map[string]any{
				"q":                   "golang engineer",
				"page":                2,
				"geo_id":              "103644278",
				"company_ids":         []any{"1441", "1035"},
				"posted_within":       "week",
				"workplace":           []any{"remote", "hybrid"},
				"experience":          []any{"senior"},
				"employment_type":     []any{"full_time"},
				"easy_apply":          true,
				"in_network":          true,
				"verified":            true,
				"under_10_applicants": true,
			},
			wantURL: base + "/jobs/search-results/?" + url.Values{
				"keywords": {"golang engineer"},
				"start":    {"25"},
				"geoId":    {"103644278"},
				"f_C":      {"1441,1035"},
				"f_TPR":    {"r604800"},
				"f_SAL":    {"f_SA_id_225001:272001,1621001$f_SA_id_227001:277001$f_SA_id_226001:272015"},
				"f_AL":     {"true"},
				"f_JIYN":   {"true"},
				"f_VJ":     {"true"},
				"f_EA":     {"true"},
			}.Encode(),
			wantScriptID: "jobs",
			wantRendered: true,
			wantArgs:     []any{0, ""},
		},
		{
			name:         "jobs.get",
			params:       map[string]any{"id": "400112233"},
			wantURL:      base + "/jobs/view/400112233/",
			wantScriptID: "job",
			wantRendered: false,
		},
		{
			name:         "jobs.locations",
			params:       map[string]any{"q": "San Francisco"},
			wantURL:      base + "/jobs/search-results/?keywords=jobs",
			wantScriptID: "job_locations",
			wantRendered: true,
			wantArgs:     []any{"San Francisco"},
		},
		{
			name:         "jobs.companies",
			params:       map[string]any{"q": "Acme"},
			wantURL:      base + "/jobs/search-results/?keywords=jobs",
			wantScriptID: "job_companies",
			wantRendered: true,
			wantArgs:     []any{"Acme"},
		},
		{
			name:         "jobs.tracker",
			params:       map[string]any{"stage": "interview", "page": 3},
			wantURL:      base + "/jobs-tracker/?stage=interview&page=3",
			wantScriptID: "job_tracker",
			wantRendered: true,
		},
		{
			name:         "search.people",
			params:       map[string]any{"q": "staff engineer", "page": 2, "current_company_id": "1441", "geo_id": "103644278"},
			wantURL:      base + `/search/results/people/?currentCompany=%5B%221441%22%5D&geoUrn=%5B%22103644278%22%5D&keywords=staff+engineer&origin=FACETED_SEARCH&page=2`,
			wantScriptID: "people_search",
			wantRendered: true,
			wantArgs:     []any{"staff engineer", 2},
		},
		{
			name:         "search.companies",
			params:       map[string]any{"q": "robotics", "page": 2},
			wantURL:      base + "/search/results/companies/?keywords=robotics&page=2",
			wantScriptID: "company_search",
			wantRendered: true,
			wantArgs:     []any{"robotics", 2},
		},
		{
			name:         "search.posts",
			params:       map[string]any{"q": "distributed systems", "page": 2, "sort": "date", "date_posted": "past-week"},
			wantURL:      base + "/search/results/content/?datePosted=past-week&keywords=distributed+systems&page=2&sortBy=date_posted",
			wantScriptID: "vertical_search",
			wantRendered: true,
			wantArgs:     []any{map[string]string{"vertical": "posts"}},
		},
		{
			name:         "search.schools",
			params:       map[string]any{"q": "mit"},
			wantURL:      base + "/search/results/schools/?keywords=mit&page=1",
			wantScriptID: "vertical_search",
			wantRendered: true,
			wantArgs:     []any{map[string]string{"vertical": "schools"}},
		},
		{
			name:         "search.groups",
			params:       map[string]any{"q": "gophers"},
			wantURL:      base + "/search/results/groups/?keywords=gophers&page=1",
			wantScriptID: "vertical_search",
			wantRendered: true,
			wantArgs:     []any{map[string]string{"vertical": "groups"}},
		},
		{
			name:         "search.events",
			params:       map[string]any{"q": "kubecon"},
			wantURL:      base + "/search/results/events/?keywords=kubecon&page=1",
			wantScriptID: "vertical_search",
			wantRendered: true,
			wantArgs:     []any{map[string]string{"vertical": "events"}},
		},
		{
			name:         "search.all",
			params:       map[string]any{"q": "platform"},
			wantURL:      base + "/search/results/all/?keywords=platform&page=1",
			wantScriptID: "vertical_search",
			wantRendered: true,
			wantArgs:     []any{map[string]string{"vertical": "all"}},
		},
		{
			name:         "profile.get",
			params:       map[string]any{"slug": "ada-lovelace"},
			wantURL:      base + "/in/ada-lovelace/",
			wantScriptID: "profile",
			wantRendered: true,
		},
		{
			name:         "profile.details.volunteering",
			params:       map[string]any{"slug": "ada-lovelace", "section": "volunteering"},
			wantURL:      base + "/in/ada-lovelace/details/volunteering-experiences/",
			wantScriptID: "profile_details",
			wantRendered: true,
		},
		{
			name:         "profile.contact",
			params:       map[string]any{"slug": "ada-lovelace"},
			wantURL:      base + "/in/ada-lovelace/overlay/contact-info/",
			wantScriptID: "profile_contact",
			wantRendered: true,
		},
		{
			name:         "company.get",
			params:       map[string]any{"slug": "acme-corp"},
			wantURL:      base + "/company/acme-corp/about/",
			wantScriptID: "company",
			wantRendered: false,
		},
		{
			name:         "company.jobs",
			params:       map[string]any{"slug": "Acme-Corp", "page": 4},
			wantURL:      base + "/company/acme-corp/jobs/",
			wantScriptID: "company_page_jobs",
			wantRendered: true,
			wantArgs:     []any{"Acme-Corp", 4},
		},
		{
			name:         "company.people",
			params:       map[string]any{"slug": "acme-corp", "q": "kernel"},
			wantURL:      base + "/company/acme-corp/people/?keywords=kernel",
			wantScriptID: "company_people",
			wantRendered: true,
		},
		{
			name:         "school.get",
			params:       map[string]any{"slug": "stanford-university"},
			wantURL:      base + "/school/stanford-university/about/",
			wantScriptID: "school",
			wantRendered: false,
		},
		{
			name:         "notifications.list",
			params:       map[string]any{"limit": 10},
			wantURL:      base + "/notifications/",
			wantScriptID: "notifications",
			wantRendered: true,
			wantArgs:     []any{map[string]any{"limit": 10}},
		},
		{
			name:         "network.connections",
			params:       map[string]any{"limit": 15},
			wantURL:      base + "/mynetwork/invite-connect/connections/",
			wantScriptID: "network",
			wantRendered: true,
			wantArgs:     []any{map[string]any{"mode": "connections", "limit": 15}},
		},
		{
			name:         "network.invitations",
			params:       map[string]any{"direction": "sent", "limit": 5},
			wantURL:      base + "/mynetwork/invitation-manager/sent/",
			wantScriptID: "network",
			wantRendered: true,
			wantArgs:     []any{map[string]any{"mode": "invitations", "limit": 5}},
		},
		{
			name:         "messaging.conversations",
			params:       map[string]any{"limit": 25},
			wantURL:      base + "/messaging/",
			wantScriptID: "messaging",
			wantRendered: true,
			wantArgs:     []any{map[string]any{"limit": 25}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opName := tc.name
			// Strip subtest suffix if present.
			if _, ok := reg.Get(opName); !ok {
				for idx := len(opName) - 1; idx >= 0; idx-- {
					if opName[idx] == '.' {
						if _, ok := reg.Get(opName[:idx]); ok {
							opName = opName[:idx]
							break
						}
					}
				}
			}

			drv := &fakeDriver{
				readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
					return []byte(`{"authenticated":true,"found":true}`), nil
				},
			}
			scr := newFakeScripts()
			exec := NewExecutor(drv, scr, reg, base+"/")

			res, err := exec.Execute(context.Background(), ExecuteRequest{
				Operation: opName,
				Params:    tc.params,
			})
			if err != nil {
				t.Fatalf("Execute(%s) unexpected error: %v", opName, err)
			}
			if res.Operation != opName {
				t.Errorf("Operation = %q, want %q", res.Operation, opName)
			}
			if res.ScriptID != tc.wantScriptID {
				t.Errorf("ScriptID = %q, want %q", res.ScriptID, tc.wantScriptID)
			}
			if res.ScriptDigest != "sha256-"+tc.wantScriptID {
				t.Errorf("ScriptDigest = %q, want %q", res.ScriptDigest, "sha256-"+tc.wantScriptID)
			}

			call := drv.lastCall()
			if call.rendered != tc.wantRendered {
				t.Errorf("rendered = %v, want %v", call.rendered, tc.wantRendered)
			}
			if call.targetURL != tc.wantURL {
				t.Errorf("targetURL = %q, want %q", call.targetURL, tc.wantURL)
			}

			built := scr.lastBuilt()
			if built.id != tc.wantScriptID {
				t.Errorf("built script = %q, want %q", built.id, tc.wantScriptID)
			}
			if !reflect.DeepEqual(built.args, tc.wantArgs) {
				t.Errorf("script args = %#v, want %#v", built.args, tc.wantArgs)
			}
		})
	}
}

func TestProfileDetailsAllSections(t *testing.T) {
	reg := DefaultRegistry()
	spec, ok := reg.Get("profile.details")
	if !ok {
		t.Fatal("profile.details not registered")
	}

	sections := []string{
		"experience", "education", "skills", "certifications", "recommendations",
		"projects", "interests", "languages", "publications", "honors",
		"courses", "organizations", "patents", "test-scores", "causes",
		"volunteering", "volunteering-experiences",
	}
	for _, sec := range sections {
		gotURL, _, err := spec.Prepare("https://www.linkedin.com", map[string]any{
			"slug":    "jane-doe",
			"section": sec,
		})
		if err != nil {
			t.Fatalf("section %q failed: %v", sec, err)
		}
		wantSeg := sec
		if sec == "volunteering" {
			wantSeg = "volunteering-experiences"
		}
		wantURL := "https://www.linkedin.com/in/jane-doe/details/" + wantSeg + "/"
		if gotURL != wantURL {
			t.Errorf("section %q URL = %q, want %q", sec, gotURL, wantURL)
		}
	}
}

func TestInvalidParams(t *testing.T) {
	drv := &fakeDriver{}
	scr := newFakeScripts()
	exec := NewExecutor(drv, scr, DefaultRegistry(), "")

	cases := []struct {
		name   string
		op     string
		params map[string]any
	}{
		{"feed.limit.zero", "feed.list", map[string]any{"limit": 0}},
		{"feed.limit.high", "feed.list", map[string]any{"limit": 31}},
		{"feed.limit.float", "feed.list", map[string]any{"limit": 1.5}},
		{"feed.sort.bad", "feed.list", map[string]any{"sort": "popular"}},
		{"post.get.missing", "post.get", nil},
		{"post.get.bad_id", "post.get", map[string]any{"id": "../bad"}},
		{"post.comments.limit", "post.comments", map[string]any{"id": "123", "limit": 51}},
		{"profile.posts.bad_slug", "profile.posts", map[string]any{"slug": "bad/slug"}},
		{"profile.posts.limit", "profile.posts", map[string]any{"slug": "ada", "limit": 31}},
		{"jobs.list.both_geo", "jobs.list", map[string]any{"q": "go", "geo_id": "1", "geo_ids": []string{"2"}}},
		{"jobs.list.both_company", "jobs.list", map[string]any{"q": "go", "company_id": "1", "company_ids": []string{"2"}}},
		{"jobs.list.limit_with_q", "jobs.list", map[string]any{"q": "go", "limit": 10}},
		{"jobs.list.page_without_q", "jobs.list", map[string]any{"page": 2}},
		{"jobs.list.bad_source", "jobs.list", map[string]any{"source": "unknown"}},
		{"jobs.list.bad_source_url_origin", "jobs.list", map[string]any{"source_url": "https://evil.example/jobs/search-results/?keywords=go"}},
		{"jobs.list.bad_workplace", "jobs.list", map[string]any{"q": "go", "workplace": []string{"space"}}},
		{"jobs.list.dup_workplace", "jobs.list", map[string]any{"q": "go", "workplace": []string{"remote", "remote"}}},
		{"jobs.get.non_numeric", "jobs.get", map[string]any{"id": "abc"}},
		{"jobs.locations.short", "jobs.locations", map[string]any{"q": "a"}},
		{"jobs.companies.untrimmed", "jobs.companies", map[string]any{"q": " acme "}},
		{"jobs.tracker.bad_stage", "jobs.tracker", map[string]any{"stage": "rejected"}},
		{"jobs.tracker.bad_page", "jobs.tracker", map[string]any{"page": 21}},
		{"search.people.bad_company_id", "search.people", map[string]any{"q": "eng", "current_company_id": "0"}},
		{"search.people.bad_geo_id", "search.people", map[string]any{"q": "eng", "geo_id": "abc"}},
		{"search.posts.bad_sort", "search.posts", map[string]any{"q": "go", "sort": "likes"}},
		{"search.posts.bad_date", "search.posts", map[string]any{"q": "go", "date_posted": "past-year"}},
		{"profile.details.bad_section", "profile.details", map[string]any{"slug": "ada", "section": "secrets"}},
		{"company.jobs.bad_page", "company.jobs", map[string]any{"slug": "acme", "page": 10}},
		{"network.invitations.bad_dir", "network.invitations", map[string]any{"direction": "archived"}},
		{"messaging.limit.high", "messaging.conversations", map[string]any{"limit": 51}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := exec.Execute(context.Background(), ExecuteRequest{
				Operation: tc.op,
				Params:    tc.params,
			})
			var ce *Error
			if !errors.As(err, &ce) {
				t.Fatalf("expected *Error, got %T (%v)", err, err)
			}
			if ce.Code != CodeInvalidParams || ce.Status != http.StatusBadRequest {
				t.Errorf("got (%s, %d), want (%s, %d): %v", ce.Code, ce.Status, CodeInvalidParams, http.StatusBadRequest, ce)
			}
		})
	}
}

func TestUnknownOperationAndResultValidation(t *testing.T) {
	scr := newFakeScripts()

	t.Run("unknown_operation", func(t *testing.T) {
		exec := NewExecutor(&fakeDriver{}, scr, DefaultRegistry(), "")
		_, err := exec.Execute(context.Background(), ExecuteRequest{Operation: "nope.missing"})
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != CodeUnknownOperation || ce.Status != http.StatusNotFound {
			t.Fatalf("expected unknown_operation (404), got %v", err)
		}
	})

	t.Run("found_false_returns_not_found", func(t *testing.T) {
		for _, payload := range []string{`{"found":false}`, `{"not_found":true}`} {
			drv := &fakeDriver{
				readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
					return []byte(payload), nil
				},
			}
			exec := NewExecutor(drv, scr, DefaultRegistry(), "")
			_, err := exec.Execute(context.Background(), ExecuteRequest{
				Operation: "post.get",
				Params:    map[string]any{"id": "123"},
			})
			var ce *Error
			if !errors.As(err, &ce) || ce.Code != CodeNotFound || ce.Status != http.StatusNotFound {
				t.Fatalf("payload %s: expected not_found (404), got %v", payload, err)
			}
		}
	})

	t.Run("authenticated_false_returns_auth_required", func(t *testing.T) {
		drv := &fakeDriver{
			readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
				return []byte(`{"authenticated":false}`), nil
			},
		}
		exec := NewExecutor(drv, scr, DefaultRegistry(), "")
		_, err := exec.Execute(context.Background(), ExecuteRequest{Operation: "auth.validate"})
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != CodeAuthRequired || ce.Status != http.StatusServiceUnavailable {
			t.Fatalf("expected auth_required (503), got %v", err)
		}
	})

	t.Run("contract_violations", func(t *testing.T) {
		for _, payload := range []string{"", "null", "123", `"hello"`, "{not-json"} {
			drv := &fakeDriver{
				readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
					return []byte(payload), nil
				},
			}
			exec := NewExecutor(drv, scr, DefaultRegistry(), "")
			_, err := exec.Execute(context.Background(), ExecuteRequest{Operation: "feed.list"})
			var ce *Error
			if !errors.As(err, &ce) || ce.Code != CodeContractViolation || ce.Status != http.StatusBadGateway {
				t.Fatalf("payload %q: expected contract_violation (502), got %v", payload, err)
			}
		}
	})
}

func TestLoginFlows(t *testing.T) {
	scr := newFakeScripts()

	t.Run("cached_authenticated", func(t *testing.T) {
		drv := &fakeDriver{
			readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
				return []byte(`{"authenticated":true,"slug":"ada"}`), nil
			},
		}
		exec := NewExecutor(drv, scr, DefaultRegistry(), "https://www.linkedin.com")
		res, err := exec.Login(context.Background(), false)
		if err != nil {
			t.Fatalf("Login unexpected error: %v", err)
		}
		if len(drv.loginCalls) != 0 {
			t.Fatalf("expected no OpenLogin calls, got %v", drv.loginCalls)
		}
		if res.Operation != "auth.validate" {
			t.Errorf("Operation = %q, want auth.validate", res.Operation)
		}
	})

	t.Run("redirect_on_auth_required", func(t *testing.T) {
		authenticated := false
		drv := &fakeDriver{
			readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
				if !authenticated {
					return []byte(`{"authenticated":false}`), nil
				}
				return []byte(`{"authenticated":true,"slug":"ada"}`), nil
			},
			loginFunc: func(_ context.Context, loginURL string) (string, error) {
				authenticated = true
				return loginURL, nil
			},
		}
		exec := NewExecutor(drv, scr, DefaultRegistry(), "https://www.linkedin.com/")
		res, err := exec.Login(context.Background(), false)
		if err != nil {
			t.Fatalf("Login unexpected error: %v", err)
		}
		if len(drv.loginCalls) != 1 || drv.loginCalls[0] != "https://www.linkedin.com/login" {
			t.Fatalf("loginCalls = %v, want [https://www.linkedin.com/login]", drv.loginCalls)
		}
		if len(drv.calls) != 2 {
			t.Fatalf("expected 2 auth.validate reads, got %d", len(drv.calls))
		}
		if string(res.Data) != `{"authenticated":true,"slug":"ada"}` {
			t.Errorf("unexpected data: %s", string(res.Data))
		}
	})

	t.Run("force_login", func(t *testing.T) {
		drv := &fakeDriver{
			readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
				return []byte(`{"authenticated":true,"slug":"ada"}`), nil
			},
		}
		exec := NewExecutor(drv, scr, DefaultRegistry(), "https://www.linkedin.com")
		_, err := exec.Login(context.Background(), true)
		if err != nil {
			t.Fatalf("Login(force=true) unexpected error: %v", err)
		}
		if len(drv.loginCalls) != 1 {
			t.Fatalf("expected 1 OpenLogin call, got %d", len(drv.loginCalls))
		}
		if len(drv.calls) != 1 {
			t.Fatalf("expected 1 post-login auth.validate call, got %d", len(drv.calls))
		}
	})
}

func TestErrorCodeTranslation(t *testing.T) {
	scr := newFakeScripts()
	cases := []struct {
		name          string
		err           error
		wantCode      string
		wantStatus    int
		wantRetryable bool
	}{
		{"auth_required", codedErr{code: "auth_required", msg: "login wall"}, CodeAuthRequired, http.StatusServiceUnavailable, false},
		{"busy", codedErr{code: "busy", msg: "pool full"}, CodeBusy, http.StatusTooManyRequests, true},
		{"debugger_unavailable", codedErr{code: "debugger_unavailable", msg: "ws closed"}, CodeDebuggerUnavailable, http.StatusServiceUnavailable, true},
		{"invalid_url", codedErr{code: "invalid_url", msg: "bad scheme"}, CodeInvalidParams, http.StatusBadRequest, false},
		{"deadline", fmt.Errorf("wrapped: %w", context.DeadlineExceeded), CodeTimeout, http.StatusGatewayTimeout, true},
		{"canceled", fmt.Errorf("wrapped: %w", context.Canceled), CodeTimeout, http.StatusGatewayTimeout, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			drv := &fakeDriver{
				readFunc: func(_ context.Context, _ bool, _ string, _ string) ([]byte, error) {
					return nil, tc.err
				},
			}
			exec := NewExecutor(drv, scr, DefaultRegistry(), "")
			_, err := exec.Execute(context.Background(), ExecuteRequest{Operation: "feed.list"})
			var ce *Error
			if !errors.As(err, &ce) {
				t.Fatalf("expected *Error, got %v", err)
			}
			if ce.Code != tc.wantCode || ce.Status != tc.wantStatus || ce.Retryable != tc.wantRetryable {
				t.Errorf("got (%s, %d, retryable=%v), want (%s, %d, retryable=%v)",
					ce.Code, ce.Status, ce.Retryable, tc.wantCode, tc.wantStatus, tc.wantRetryable)
			}
		})
	}
}

func TestHotSwapOperationAndScript(t *testing.T) {
	reg := DefaultRegistry()
	scr := newFakeScripts()
	drv := &fakeDriver{
		readFunc: func(_ context.Context, _ bool, targetURL, script string) ([]byte, error) {
			return json.Marshal(map[string]string{
				"url":    targetURL,
				"script": script,
			})
		},
	}
	exec := NewExecutor(drv, scr, reg, "https://www.linkedin.com")

	// Register a brand new custom operation at runtime.
	reg.Register(OperationSpec{
		Name:        "custom.echo",
		ScriptID:    "custom_script",
		Rendered:    false,
		Description: "Custom hot-swapped operation.",
		Params: []ParamSpec{
			{Name: "topic", Type: "string", Required: true, Description: "Topic name."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			topic, err := reqString(params, "topic")
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/topics/" + url.PathEscape(topic), []any{topic}, nil
		},
	})

	scr.mu.Lock()
	scr.scripts["custom_script"] = "v1-expr"
	scr.digests["custom_script"] = "digest-v1"
	scr.mu.Unlock()

	res1, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "custom.echo",
		Params:    map[string]any{"topic": "contracts"},
	})
	if err != nil {
		t.Fatalf("v1 Execute error: %v", err)
	}
	if res1.ScriptDigest != "digest-v1" {
		t.Errorf("v1 digest = %q, want digest-v1", res1.ScriptDigest)
	}

	// Hot-swap script + digest + operation spec.
	scr.mu.Lock()
	scr.scripts["custom_script"] = "v2-expr"
	scr.digests["custom_script"] = "digest-v2"
	scr.mu.Unlock()

	reg.Register(OperationSpec{
		Name:        "custom.echo",
		ScriptID:    "custom_script",
		Rendered:    true,
		Description: "Custom hot-swapped operation v2.",
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			topic, err := reqString(params, "topic")
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/v2/topics/" + url.PathEscape(topic), []any{topic}, nil
		},
	})

	res2, err := exec.Execute(context.Background(), ExecuteRequest{
		Operation: "custom.echo",
		Params:    map[string]any{"topic": "contracts"},
	})
	if err != nil {
		t.Fatalf("v2 Execute error: %v", err)
	}
	if res2.ScriptDigest != "digest-v2" {
		t.Errorf("v2 digest = %q, want digest-v2", res2.ScriptDigest)
	}
	call := drv.lastCall()
	if !call.rendered || call.targetURL != "https://www.linkedin.com/v2/topics/contracts" || call.script != "v2-expr" {
		t.Errorf("unexpected v2 call: %+v", call)
	}

	ops := exec.Operations()
	if len(ops) != 31 {
		t.Errorf("Operations() count = %d, want 31", len(ops))
	}
}
