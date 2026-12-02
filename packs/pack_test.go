package packs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/clysnelzum/workey/internal/runtime"
	"github.com/clysnelzum/workey/packs"
)

const guestSearchHTMLFixture = `
<ul>
  <li>
    <div class="base-card relative base-search-card job-search-card" data-entity-urn="urn:li:jobPosting:390111222">
      <a class="base-card__full-link" href="https://www.linkedin.com/jobs/view/staff-go-engineer-at-acme-390111222?position=1&amp;pageNum=0">
        <span class="sr-only">Staff Go Engineer</span>
      </a>
      <div class="base-search-card__info">
        <h3 class="base-search-card__title">Staff Go &amp; Systems Engineer</h3>
        <h4 class="base-search-card__subtitle">
          <a class="hidden-nested-link" href="https://www.linkedin.com/company/acme-corp?trk=public_jobs">Acme Corp</a>
        </h4>
        <div class="base-search-card__metadata">
          <span class="job-search-card__location">San Francisco, CA</span>
          <time class="job-search-card__listdate" datetime="2026-11-29">2 days ago</time>
        </div>
      </div>
    </div>
  </li>
</ul>`

const guestJobDetailHTMLFixture = `
<section class="top-card-layout">
  <h1 class="top-card-layout__title">Staff Go &amp; Systems Engineer</h1>
  <div class="top-card-layout__first-subline">
    <a class="topcard__org-name-link" href="https://www.linkedin.com/company/acme-corp">Acme Corp</a>
    <span class="topcard__flavor topcard__flavor--bullet">San Francisco, CA</span>
  </div>
  <span class="posted-time-ago__text">2 days ago</span>
  <figcaption class="num-applicants__caption">42 applicants</figcaption>
</section>
<ul class="description__job-criteria-list">
  <li class="description__job-criteria-item">
    <h3 class="description__job-criteria-subheader">Seniority level</h3>
    <span class="description__job-criteria-text">Mid-Senior level</span>
  </li>
  <li class="description__job-criteria-item">
    <h3 class="description__job-criteria-subheader">Employment type</h3>
    <span class="description__job-criteria-text">Full-time</span>
  </li>
</ul>
<div class="show-more-less-html__markup">
  <p>Build distributed systems in Go.</p>
  <div><p>Remote friendly team &amp; great benefits.</p></div>
</div>`

func TestLinkedInPackLoadsAndCompiles(t *testing.T) {
	pack, err := runtime.LoadPack(packs.Embedded, "linkedin")
	if err != nil {
		t.Fatalf("LoadPack(linkedin) failed: %v", err)
	}

	m := pack.Manifest()
	if m.Name != "linkedin" {
		t.Fatalf("manifest name = %q, want %q", m.Name, "linkedin")
	}
	if m.Version != "2.0.0" {
		t.Fatalf("manifest version = %q, want %q", m.Version, "2.0.0")
	}
	if m.BaseURL != "https://www.linkedin.com" {
		t.Fatalf("manifest base_url = %q, want %q", m.BaseURL, "https://www.linkedin.com")
	}

	expectedAuth := map[string]string{
		"jobs.search":             runtime.AuthNone,
		"jobs.get":                runtime.AuthNone,
		"profile.get":             runtime.AuthPool,
		"profile.contact":         runtime.AuthPool,
		"profile.posts":           runtime.AuthPool,
		"company.get":             runtime.AuthPool,
		"company.jobs":            runtime.AuthPool,
		"school.get":              runtime.AuthPool,
		"post.get":                runtime.AuthPool,
		"post.comments":           runtime.AuthPool,
		"search.people":           runtime.AuthPool,
		"search.companies":        runtime.AuthPool,
		"search.posts":            runtime.AuthPool,
		"search.schools":          runtime.AuthPool,
		"search.groups":           runtime.AuthPool,
		"search.events":           runtime.AuthPool,
		"search.all":              runtime.AuthPool,
		"auth.me":                 runtime.AuthUser,
		"auth.validate":           runtime.AuthUser,
		"feed.list":               runtime.AuthUser,
		"jobs.tracker":            runtime.AuthUser,
		"notifications.list":      runtime.AuthUser,
		"network.connections":     runtime.AuthUser,
		"network.invitations":     runtime.AuthUser,
		"messaging.conversations": runtime.AuthUser,
	}

	if len(m.Operations) != len(expectedAuth) {
		t.Fatalf("manifest operations count = %d, want %d", len(m.Operations), len(expectedAuth))
	}
	for _, op := range m.Operations {
		wantAuth, ok := expectedAuth[op.Name]
		if !ok {
			t.Fatalf("unexpected operation %q in manifest", op.Name)
		}
		if op.Auth != wantAuth {
			t.Fatalf("operation %q auth = %q, want %q", op.Name, op.Auth, wantAuth)
		}
	}

	if _, err := runtime.NewEngine(pack); err != nil {
		t.Fatalf("NewEngine(linkedin) failed: %v", err)
	}
}

func TestLinkedInPackAllOperationsInGoja(t *testing.T) {
	pack, err := runtime.LoadPack(packs.Embedded, "linkedin")
	if err != nil {
		t.Fatalf("LoadPack(linkedin) failed: %v", err)
	}
	eng, err := runtime.NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine(linkedin) failed: %v", err)
	}

	ctx := context.Background()

	cases := []struct {
		op     string
		params map[string]any
		body   string
		check  func(t *testing.T, parsed map[string]any)
	}{
		{
			op:     "jobs.search",
			params: map[string]any{"q": "golang", "workplace": "remote", "posted_within": "week", "start": 25},
			body:   guestSearchHTMLFixture,
			check: func(t *testing.T, parsed map[string]any) {
				items := parsed["items"].([]any)
				if len(items) != 1 {
					t.Fatalf("items len = %d, want 1", len(items))
				}
				first := items[0].(map[string]any)
				if first["id"] != "390111222" || first["title"] != "Staff Go & Systems Engineer" {
					t.Fatalf("unexpected first item: %#v", first)
				}
			},
		},
		{
			op:     "jobs.get",
			params: map[string]any{"id": "390111222"},
			body:   guestJobDetailHTMLFixture,
			check: func(t *testing.T, parsed map[string]any) {
				if parsed["title"] != "Staff Go & Systems Engineer" || parsed["company"] != "Acme Corp" {
					t.Fatalf("unexpected job detail: %#v", parsed)
				}
				if !strings.Contains(parsed["description"].(string), "Remote friendly team & great benefits.") {
					t.Fatalf("unexpected description: %v", parsed["description"])
				}
			},
		},
		{
			op:     "auth.me",
			params: map[string]any{},
			body:   `{"data":{"plainId":101,"*miniProfile":"urn:li:fs_miniProfile:ada"},"included":[{"entityUrn":"urn:li:fs_miniProfile:ada","publicIdentifier":"ada-lovelace","firstName":"Ada","lastName":"Lovelace","occupation":"Mathematician"}]}`,
		},
		{
			op:     "auth.validate",
			params: map[string]any{},
			body:   `{"data":{"plainId":101,"*miniProfile":"urn:li:fs_miniProfile:ada"},"included":[{"entityUrn":"urn:li:fs_miniProfile:ada","publicIdentifier":"ada-lovelace","firstName":"Ada","lastName":"Lovelace"}]}`,
		},
		{
			op:     "profile.get",
			params: map[string]any{"slug": "ada-lovelace"},
			body:   `{"data":{"*elements":["urn:li:fsd_profile:ada"]},"included":[{"entityUrn":"urn:li:fsd_profile:ada","$type":"com.linkedin.voyager.dash.identity.profile.Profile","publicIdentifier":"ada-lovelace","firstName":"Ada","lastName":"Lovelace","headline":"Mathematician"}]}`,
		},
		{
			op:     "profile.contact",
			params: map[string]any{"slug": "ada-lovelace"},
			body:   `{"data":{"emailAddress":"ada@example.org","websites":[{"url":"https://analytical.engine","type":{"category":"PERSONAL"}}]}}`,
		},
		{
			op:     "profile.posts",
			params: map[string]any{"slug": "ada-lovelace", "count": 5, "start": 0},
			body:   `{"data":{"*elements":["urn:li:activity:9001"]},"included":[{"entityUrn":"urn:li:activity:9001","commentary":{"text":{"text":"Hello engine"}},"actor":{"name":{"text":"Ada Lovelace"}}}]}`,
		},
		{
			op:     "company.get",
			params: map[string]any{"slug": "acme-corp"},
			body:   `{"data":{"*elements":["urn:li:fs_normalized_company:42"]},"included":[{"entityUrn":"urn:li:fs_normalized_company:42","universalName":"acme-corp","name":"Acme Corp","staffCount":250}]}`,
		},
		{
			op:     "company.jobs",
			params: map[string]any{"company_id": "42", "count": 10, "start": 0},
			body:   `{"data":{"*elements":["urn:li:fsd_jobPostingCard:555"]},"included":[{"entityUrn":"urn:li:fsd_jobPostingCard:555","jobPostingTitle":"Backend Engineer","primaryDescription":{"text":"Acme Corp"}}]}`,
		},
		{
			op:     "school.get",
			params: map[string]any{"slug": "mit"},
			body:   `{"data":{"*elements":["urn:li:fs_normalized_company:77"]},"included":[{"entityUrn":"urn:li:fs_normalized_company:77","universalName":"mit","name":"MIT"}]}`,
		},
		{
			op:     "feed.list",
			params: map[string]any{"count": 10, "start": 0, "sort": "recent"},
			body:   `{"elements":[{"urn":"urn:li:activity:111","commentary":{"text":{"text":"Feed post"}},"actor":{"name":{"text":"Grace Hopper"}}}]}`,
		},
		{
			op:     "post.get",
			params: map[string]any{"id": "111"},
			body:   `{"data":{"urn":"urn:li:activity:111","commentary":{"text":{"text":"Single post"}},"actor":{"name":{"text":"Grace Hopper"}}}}`,
		},
		{
			op:     "post.comments",
			params: map[string]any{"id": "urn:li:activity:111", "count": 5, "start": 0},
			body:   `{"elements":[{"entityUrn":"urn:li:comment:1","commentV2":{"text":"Great post!"},"commenter":{"name":{"text":"Alan Turing"}}}]}`,
		},
		{
			op:     "search.people",
			params: map[string]any{"q": "ada", "current_company_id": "42", "geo_id": "103644278"},
			body:   `{"data":{"*elements":["urn:li:cluster:1"]},"included":[{"entityUrn":"urn:li:cluster:1","items":[{"*entityResult":"urn:li:er:1"}]},{"entityUrn":"urn:li:er:1","title":{"text":"Ada Lovelace"},"navigationUrl":"https://www.linkedin.com/in/ada-lovelace"}]}`,
		},
		{
			op:     "search.companies",
			params: map[string]any{"q": "acme"},
			body:   `{"elements":[{"items":[{"entityResult":{"title":{"text":"Acme Corp"},"navigationUrl":"https://www.linkedin.com/company/acme-corp"}}]}]}`,
		},
		{
			op:     "search.posts",
			params: map[string]any{"q": "golang"},
			body:   `{"elements":[{"items":[{"entityResult":{"title":{"text":"Go post"},"navigationUrl":"https://www.linkedin.com/feed/update/urn:li:activity:1"}}]}]}`,
		},
		{
			op:     "search.schools",
			params: map[string]any{"q": "mit"},
			body:   `{"elements":[{"items":[{"entityResult":{"title":{"text":"MIT"}}}]}]}`,
		},
		{
			op:     "search.groups",
			params: map[string]any{"q": "gophers"},
			body:   `{"elements":[{"items":[{"entityResult":{"title":{"text":"Gophers"}}}]}]}`,
		},
		{
			op:     "search.events",
			params: map[string]any{"q": "gophercon"},
			body:   `{"elements":[{"items":[{"entityResult":{"title":{"text":"GopherCon"}}}]}]}`,
		},
		{
			op:     "search.all",
			params: map[string]any{"q": "distributed"},
			body:   `{"elements":[{"items":[{"entityResult":{"title":{"text":"Distributed Systems"}}}]}]}`,
		},
		{
			op:     "jobs.tracker",
			params: map[string]any{"stage": "applied", "count": 5, "start": 0},
			body:   `{"elements":[{"entityUrn":"urn:li:fsd_jobPostingCard:888","jobPostingTitle":"Systems Engineer","primaryDescription":{"text":"Acme"}}]}`,
		},
		{
			op:     "notifications.list",
			params: map[string]any{"count": 5, "start": 0},
			body:   `{"elements":[{"entityUrn":"urn:li:notification:1","headline":{"text":"Ada viewed your profile"},"read":false}]}`,
		},
		{
			op:     "network.connections",
			params: map[string]any{"count": 5, "start": 0},
			body:   `{"data":{"*elements":["urn:li:conn:1"]},"included":[{"entityUrn":"urn:li:conn:1","*connectedMember":"urn:li:mp:1"},{"entityUrn":"urn:li:mp:1","publicIdentifier":"alan-turing","firstName":"Alan","lastName":"Turing"}]}`,
		},
		{
			op:     "network.invitations",
			params: map[string]any{"direction": "received", "count": 5, "start": 0},
			body:   `{"data":{"*elements":["urn:li:invView:1"]},"included":[{"entityUrn":"urn:li:invView:1","*invitation":"urn:li:inv:1"},{"entityUrn":"urn:li:inv:1","message":"Hi!","*fromMember":"urn:li:mp:2"},{"entityUrn":"urn:li:mp:2","publicIdentifier":"grace-hopper","firstName":"Grace","lastName":"Hopper"}]}`,
		},
		{
			op:     "messaging.conversations",
			params: map[string]any{"mailbox_urn": "urn:li:fsd_profile:ACoAAA1"},
			body:   `{"data":{"data":{"messengerConversationsBySyncToken":{"*elements":["urn:li:msg_conversation:1"]}}},"included":[{"$type":"com.linkedin.messenger.Conversation","entityUrn":"urn:li:msg_conversation:1","unreadCount":1,"*conversationParticipants":["urn:li:p:3"]},{"$type":"com.linkedin.messenger.MessagingParticipant","entityUrn":"urn:li:p:3","participantType":{"member":{"firstName":{"text":"Grace"},"lastName":{"text":"Hopper"}}}},{"$type":"com.linkedin.messenger.Message","entityUrn":"urn:li:m:1","*conversation":"urn:li:msg_conversation:1","deliveredAt":1,"body":{"text":"Hello!"}}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.op, func(t *testing.T) {
			req, err := eng.BuildRequest(ctx, tc.op, tc.params)
			if err != nil {
				t.Fatalf("BuildRequest(%s) error: %v", tc.op, err)
			}
			if req.Method != "GET" || !strings.HasPrefix(req.URL, "https://www.linkedin.com/") {
				t.Fatalf("unexpected request spec: %#v", req)
			}

			raw, err := eng.ParseResponse(ctx, tc.op, runtime.HTTPResponseSpec{
				Status: 200,
				Body:   tc.body,
			}, tc.params)
			if err != nil {
				t.Fatalf("ParseResponse(%s) error: %v", tc.op, err)
			}

			var parsed map[string]any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatalf("unmarshal response for %s: %v", tc.op, err)
			}
			if tc.check != nil {
				tc.check(t, parsed)
			}
		})
	}
}

func TestLinkedInPackErrorTranslationInGoja(t *testing.T) {
	pack, err := runtime.LoadPack(packs.Embedded, "linkedin")
	if err != nil {
		t.Fatalf("LoadPack(linkedin) failed: %v", err)
	}
	eng, err := runtime.NewEngine(pack)
	if err != nil {
		t.Fatalf("NewEngine(linkedin) failed: %v", err)
	}
	ctx := context.Background()

	assertCode := func(t *testing.T, err error, want string) {
		t.Helper()
		var se *runtime.ScriptError
		if !errors.As(err, &se) {
			t.Fatalf("expected ScriptError, got %T (%v)", err, err)
		}
		if se.Code != want {
			t.Fatalf("error code = %q, want %q (msg=%q)", se.Code, want, se.Message)
		}
	}

	t.Run("invalid_params", func(t *testing.T) {
		_, err := eng.BuildRequest(ctx, "profile.get", map[string]any{"slug": "../bad"})
		assertCode(t, err, runtime.ErrCodeInvalidParams)
	})
	t.Run("auth_required_401", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "auth.me", runtime.HTTPResponseSpec{Status: 401}, map[string]any{})
		assertCode(t, err, runtime.ErrCodeAuthRequired)
	})
	t.Run("rate_limited_999", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.search", runtime.HTTPResponseSpec{Status: 999}, map[string]any{})
		assertCode(t, err, runtime.ErrCodeRateLimited)
	})
	t.Run("not_found_404", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "jobs.get", runtime.HTTPResponseSpec{Status: 404}, map[string]any{"id": "123"})
		assertCode(t, err, runtime.ErrCodeNotFound)
	})
	t.Run("contract_violation_bad_json", func(t *testing.T) {
		_, err := eng.ParseResponse(ctx, "feed.list", runtime.HTTPResponseSpec{Status: 200, Body: "{bad"}, map[string]any{})
		assertCode(t, err, runtime.ErrCodeContractViolation)
	})
}
