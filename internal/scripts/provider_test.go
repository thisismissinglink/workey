package scripts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

type failingFS struct {
	err error
}

func (f failingFS) Open(string) (fs.File, error) {
	return nil, f.err
}

func TestNewRegistryLoadsEmbeddedScriptsAndDigests(t *testing.T) {
	reg, err := NewRegistry(nil)
	if err != nil {
		t.Fatalf("NewRegistry(nil) failed: %v", err)
	}

	ids := reg.AllIDs()
	if len(ids) != 25 {
		t.Fatalf("got %d scripts, want 25: %v", len(ids), ids)
	}
	if !slices.IsSorted(ids) {
		t.Fatalf("AllIDs() is not sorted: %v", ids)
	}

	// AllIDs returns a defensive copy.
	firstID := ids[0]
	ids[0] = "mutated"
	if reg.AllIDs()[0] != firstID {
		t.Fatal("AllIDs() leaked internal slice")
	}

	for _, id := range reg.AllIDs() {
		digest, ok := reg.Digest(id)
		if !ok {
			t.Fatalf("missing digest for %q", id)
		}
		if !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
			t.Fatalf("invalid digest format for %q: %q", id, digest)
		}
		raw, err := fs.ReadFile(Embedded, id+".js")
		if err != nil {
			t.Fatalf("read embedded %s.js: %v", id, err)
		}
		sum := sha256.Sum256(raw)
		wantDigest := "sha256:" + hex.EncodeToString(sum[:])
		if digest != wantDigest {
			t.Fatalf("digest mismatch for %q: got %q, want %q", id, digest, wantDigest)
		}
	}

	if _, ok := reg.Digest("does_not_exist"); ok {
		t.Fatal("expected ok=false for unknown script digest")
	}

	combined := reg.CombinedDigest()
	if !strings.HasPrefix(combined, "sha256:") || len(combined) != len("sha256:")+64 {
		t.Fatalf("invalid combined digest: %q", combined)
	}
	reg2, err := NewRegistry(nil)
	if err != nil {
		t.Fatalf("second NewRegistry(nil) failed: %v", err)
	}
	if reg2.CombinedDigest() != combined {
		t.Fatalf("CombinedDigest() not deterministic: %q != %q", reg2.CombinedDigest(), combined)
	}

	guard := reg.AuthGuard()
	wantGuard := `() => location.origin !== 'https://www.linkedin.com' || /^\/(login|uas|checkpoint|authwall)(\/|$)/.test(location.pathname) || Boolean(document.querySelector('form[action*="login-submit"]'))`
	if guard != wantGuard {
		t.Fatalf("AuthGuard() = %q, want %q", guard, wantGuard)
	}
}

func TestBuildZeroOneMultiAndComposedScripts(t *testing.T) {
	override := fstest.MapFS{
		"profile.js":             {Data: []byte("async () => ({profile: {}})")},
		"job_cards.js":           {Data: []byte("// helper\n(() => ({clean: v => v}))()")},
		"job_description.js":     {Data: []byte("box => [box]")},
		"job_company_records.js": {Data: []byte("body => ({items: [body]})")},
		"job.js":                 {Data: []byte("(tools, readDesc) => ({tools, readDesc})")},
		"jobs.js":                {Data: []byte("async (tools, limit = 0, source = '') => ({tools, limit, source})")},
		"job_companies.js":       {Data: []byte("async (query, parseRecords) => ({query, parseRecords})")},
		"feed.js":                {Data: []byte("async (limit = 0) => ({limit})")},
		"people_search.js":       {Data: []byte("(query, page) => ({query, page})")},
		"company_page_jobs.js":   {Data: []byte("(() => async (slug, page) => ({slug, page}))()")},
	}
	reg, err := NewRegistry(override)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}

	// 0-arg function script.
	profExpr, err := reg.Build("profile")
	if err != nil {
		t.Fatalf("Build(profile) failed: %v", err)
	}
	if want := "(() => (async () => ({profile: {}}))())()"; profExpr != want {
		t.Fatalf("Build(profile) = %q, want %q", profExpr, want)
	}

	// 0-arg IIFE script is not double-wrapped.
	cardsExpr, err := reg.Build("job_cards")
	if err != nil {
		t.Fatalf("Build(job_cards) failed: %v", err)
	}
	if want := "// helper\n(() => ({clean: v => v}))()"; cardsExpr != want {
		t.Fatalf("Build(job_cards) = %q, want %q", cardsExpr, want)
	}

	// 1-arg script with special characters.
	feedExpr, err := reg.Build("feed", 15)
	if err != nil {
		t.Fatalf("Build(feed, 15) failed: %v", err)
	}
	if want := "((async (limit = 0) => ({limit}))(15))"; feedExpr != want {
		t.Fatalf("Build(feed, 15) = %q, want %q", feedExpr, want)
	}

	// Multi-arg script with JSON encoding.
	searchExpr, err := reg.Build("people_search", `ACME & "Co"`, 2)
	if err != nil {
		t.Fatalf("Build(people_search) failed: %v", err)
	}
	if want := `(((query, page) => ({query, page}))("ACME \u0026 \"Co\"", 2))`; searchExpr != want {
		t.Fatalf("Build(people_search) = %q, want %q", searchExpr, want)
	}

	// IIFE returning a function invoked with multiple args.
	cpjExpr, err := reg.Build("company_page_jobs", "acme", 3)
	if err != nil {
		t.Fatalf("Build(company_page_jobs) failed: %v", err)
	}
	if want := `(((() => async (slug, page) => ({slug, page}))())("acme", 3))`; cpjExpr != want {
		t.Fatalf("Build(company_page_jobs) = %q, want %q", cpjExpr, want)
	}

	// Composed "jobs" with 0 args and 2 args.
	jobs0, err := reg.Build("jobs")
	if err != nil {
		t.Fatalf("Build(jobs) failed: %v", err)
	}
	wantJobs0 := "((async (tools, limit = 0, source = '') => ({tools, limit, source}))((// helper\n(() => ({clean: v => v}))())))"
	if jobs0 != wantJobs0 {
		t.Fatalf("Build(jobs) = %q, want %q", jobs0, wantJobs0)
	}

	jobs2, err := reg.Build("jobs", 25, "profile_match")
	if err != nil {
		t.Fatalf("Build(jobs, 25, profile_match) failed: %v", err)
	}
	wantJobs2 := `((async (tools, limit = 0, source = '') => ({tools, limit, source}))((// helper` + "\n" + `(() => ({clean: v => v}))()), 25, "profile_match"))`
	if jobs2 != wantJobs2 {
		t.Fatalf("Build(jobs, 25, profile_match) = %q, want %q", jobs2, wantJobs2)
	}

	// Composed "job".
	jobExpr, err := reg.Build("job")
	if err != nil {
		t.Fatalf("Build(job) failed: %v", err)
	}
	wantJob := `(((tools, readDesc) => ({tools, readDesc}))((// helper` + "\n" + `(() => ({clean: v => v}))()), (box => [box])))`
	if jobExpr != wantJob {
		t.Fatalf("Build(job) = %q, want %q", jobExpr, wantJob)
	}
	if _, err := reg.Build("job", "extra"); err == nil {
		t.Fatal("expected error when passing args to composed job script")
	}

	// Composed "job_companies" with 1 arg and 0 args.
	jc1, err := reg.Build("job_companies", "Microsoft")
	if err != nil {
		t.Fatalf("Build(job_companies, Microsoft) failed: %v", err)
	}
	wantJC1 := `((async (query, parseRecords) => ({query, parseRecords}))("Microsoft", (body => ({items: [body]}))))`
	if jc1 != wantJC1 {
		t.Fatalf("Build(job_companies, Microsoft) = %q, want %q", jc1, wantJC1)
	}

	jc0, err := reg.Build("job_companies")
	if err != nil {
		t.Fatalf("Build(job_companies) failed: %v", err)
	}
	wantJC0 := `((async (query, parseRecords) => ({query, parseRecords}))("", (body => ({items: [body]}))))`
	if jc0 != wantJC0 {
		t.Fatalf("Build(job_companies) = %q, want %q", jc0, wantJC0)
	}
	if _, err := reg.Build("job_companies", "a", "b"); err == nil {
		t.Fatal("expected error for too many args to job_companies")
	}
}

func TestBuildAllEmbeddedScripts(t *testing.T) {
	reg, err := NewRegistry(nil)
	if err != nil {
		t.Fatalf("NewRegistry(nil) failed: %v", err)
	}

	for _, id := range reg.AllIDs() {
		var expr string
		switch id {
		case "feed":
			expr, err = reg.Build(id, 10)
		case "jobs":
			expr, err = reg.Build(id, 10, "preferences")
		case "job_locations", "job_companies":
			expr, err = reg.Build(id, "Acme")
		case "people_search", "company_search", "company_page_jobs":
			expr, err = reg.Build(id, "engineer", 1)
		case "job_description", "job_company_records":
			expr, err = reg.Build(id, map[string]any{})
		default:
			expr, err = reg.Build(id)
		}
		if err != nil {
			t.Fatalf("Build(%q) failed: %v", id, err)
		}
		if strings.TrimSpace(expr) == "" {
			t.Fatalf("Build(%q) produced empty expression", id)
		}
	}
}

func TestOverrideExistingAndAddCustomScript(t *testing.T) {
	base, err := NewRegistry(nil)
	if err != nil {
		t.Fatalf("NewRegistry(nil) failed: %v", err)
	}

	customFeed := "async limit => ({items: [], limit})"
	customExtractor := "(opts) => ({custom: opts.flag})"
	override := fstest.MapFS{
		"feed.js":             {Data: []byte(customFeed)},
		"custom_extractor.js": {Data: []byte(customExtractor)},
	}
	reg, err := NewRegistry(override)
	if err != nil {
		t.Fatalf("NewRegistry(override) failed: %v", err)
	}

	if got, want := len(reg.AllIDs()), len(base.AllIDs())+1; got != want {
		t.Fatalf("got %d scripts, want %d", got, want)
	}
	if !slices.Contains(reg.AllIDs(), "custom_extractor") {
		t.Fatal("expected custom_extractor in AllIDs()")
	}

	// Overridden script digest and expression changed.
	wantFeedSum := sha256.Sum256([]byte(customFeed))
	wantFeedDigest := "sha256:" + hex.EncodeToString(wantFeedSum[:])
	if got, ok := reg.Digest("feed"); !ok || got != wantFeedDigest {
		t.Fatalf("overridden feed digest = (%q, %v), want (%q, true)", got, ok, wantFeedDigest)
	}

	// Non-overridden embedded script remains unchanged.
	baseProfileDigest, _ := base.Digest("profile")
	regProfileDigest, _ := reg.Digest("profile")
	if regProfileDigest != baseProfileDigest {
		t.Fatalf("non-overridden profile digest changed: %q != %q", regProfileDigest, baseProfileDigest)
	}

	if reg.CombinedDigest() == base.CombinedDigest() {
		t.Fatal("expected CombinedDigest() to change with override")
	}

	customExpr, err := reg.Build("custom_extractor", map[string]bool{"flag": true})
	if err != nil {
		t.Fatalf("Build(custom_extractor) failed: %v", err)
	}
	if want := `(((opts) => ({custom: opts.flag}))({"flag":true}))`; customExpr != want {
		t.Fatalf("Build(custom_extractor) = %q, want %q", customExpr, want)
	}
}

func TestUnknownScriptAndErrorsAndReload(t *testing.T) {
	reg, err := NewRegistry(nil)
	if err != nil {
		t.Fatalf("NewRegistry(nil) failed: %v", err)
	}

	if _, err := reg.Build("unknown_script"); err == nil {
		t.Fatal("expected error for unknown script")
	}
	if _, err := reg.Build("feed", func() {}); err == nil {
		t.Fatal("expected error for unencodable argument")
	}

	if _, err := NewRegistry(fstest.MapFS{
		"feed.js": {Data: []byte("   \n\t ")},
	}); err == nil {
		t.Fatal("expected error for whitespace-only override script")
	}

	sentinel := errors.New("permission denied")
	if _, err := NewRegistry(failingFS{err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("expected wrapped sentinel error, got %v", err)
	}

	// Reload preserves prior state on error and updates on success.
	beforeCombined := reg.CombinedDigest()
	if err := reg.Reload(failingFS{err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("Reload expected sentinel error, got %v", err)
	}
	if reg.CombinedDigest() != beforeCombined {
		t.Fatal("Reload mutated registry state on failure")
	}

	if err := reg.Reload(fstest.MapFS{"extra.js": {Data: []byte("() => 1")}}); err != nil {
		t.Fatalf("Reload with valid override failed: %v", err)
	}
	if _, ok := reg.Digest("extra"); !ok {
		t.Fatal("expected extra script after Reload")
	}

	// Concurrent reads and reloads under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = reg.AllIDs()
				_ = reg.CombinedDigest()
				_, _ = reg.Digest("profile")
				_, _ = reg.Build("jobs", 5, "preferences")
				_ = reg.AuthGuard()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 5; j++ {
			_ = reg.Reload(fstest.MapFS{"extra.js": {Data: []byte("() => 2")}})
		}
	}()
	wg.Wait()
}
