package contract

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	defaultSearchPageSize = 25
	maxSearchPage         = 100
	maxJobsLimit          = 50
	maxFeedLimit          = 30
	maxPostCommentsLimit  = 50
	maxEntityPostsLimit   = 30
	maxSocialListLimit    = 50
	maxJobTrackerPage     = 20
	maxCompanyJobsPage    = 9
)

var (
	slugPattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,99}$`)
	numericIDPattern     = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	geoIDPattern         = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)
	numericPostIDPattern = regexp.MustCompile(`^[0-9]{1,30}$`)
	postURNPattern       = regexp.MustCompile(`^urn:li:(?:activity|ugcPost|share):[A-Za-z0-9_-]{1,64}$`)
	postSlugPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$`)

	jobDateFacets = map[string]string{
		"day":   "r86400",
		"week":  "r604800",
		"month": "r2592000",
	}
	jobWorkplaceFacets = map[string]string{
		"remote": "272001",
		"hybrid": "1621001",
		"onsite": "296001",
	}
	jobExperienceFacets = map[string]string{
		"entry":     "276001",
		"senior":    "277001",
		"manager":   "278001",
		"director":  "272003",
		"executive": "279001",
	}
	jobEmploymentFacets = map[string]string{
		"full_time":  "272015",
		"part_time":  "273001",
		"contract":   "274001",
		"internship": "275001",
		"volunteer":  "272002",
	}
	profileDetailSections = map[string]string{
		"experience":               "experience",
		"education":                "education",
		"skills":                   "skills",
		"certifications":           "certifications",
		"recommendations":          "recommendations",
		"projects":                 "projects",
		"interests":                "interests",
		"languages":                "languages",
		"publications":             "publications",
		"honors":                   "honors",
		"courses":                  "courses",
		"organizations":            "organizations",
		"patents":                  "patents",
		"test-scores":              "test-scores",
		"causes":                   "causes",
		"volunteering":             "volunteering-experiences",
		"volunteering-experiences": "volunteering-experiences",
	}
)

func registerLinkedInOps(reg *Registry) {
	// Authentication operations.
	for _, opName := range []string{"auth.validate", "auth.me"} {
		name := opName
		reg.Register(OperationSpec{
			Name:           name,
			ScriptID:       "auth_session",
			Rendered:       false,
			Description:    "Validate the active browser session and return authenticated viewer identity.",
			Prepare:        func(baseURL string, _ map[string]any) (string, []any, error) { return baseURL + "/in/me/", nil, nil },
			ValidateResult: validateAuthenticated,
		})
	}

	// Feed.
	reg.Register(OperationSpec{
		Name:        "feed.list",
		ScriptID:    "feed",
		Rendered:    true,
		Description: "Read posts from the authenticated user's home feed.",
		Params: []ParamSpec{
			{Name: "limit", Type: "integer", Description: "Maximum posts to load (1..30)."},
			{Name: "sort", Type: "string", Description: "Feed sort order: top or recent."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			limit, _, err := optIntPresent(params, "limit", 0, 1, maxFeedLimit)
			if err != nil {
				return "", nil, err
			}
			sort, _, err := optString(params, "sort")
			if err != nil {
				return "", nil, err
			}
			path := "/feed/foryou/"
			switch sort {
			case "", "top":
			case "recent":
				path = "/feed/?sortOrder=chronological"
			default:
				return "", nil, NewError(CodeInvalidParams, `sort must be "top" or "recent"`)
			}
			return baseURL + path, []any{limit}, nil
		},
	})

	// Posts & entity timelines.
	reg.Register(OperationSpec{
		Name:        "post.get",
		ScriptID:    "post_detail",
		Rendered:    true,
		Description: "Read a rendered post and its initial comments by ID, URN, or slug.",
		Params: []ParamSpec{
			{Name: "id", Type: "string", Required: true, Description: "Numeric activity ID, post URN, or post slug."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			id, err := reqString(params, "id")
			if err != nil {
				return "", nil, err
			}
			if !validPostID(id) {
				return "", nil, NewError(CodeInvalidParams, "invalid post id")
			}
			return baseURL + postPath(id), []any{map[string]int{"maxComments": 20}}, nil
		},
		ValidateResult: validateNotFound("post.get"),
	})

	reg.Register(OperationSpec{
		Name:        "post.comments",
		ScriptID:    "post_detail",
		Rendered:    true,
		Description: "Read comments rendered under a post.",
		Params: []ParamSpec{
			{Name: "id", Type: "string", Required: true, Description: "Numeric activity ID, post URN, or post slug."},
			{Name: "limit", Type: "integer", Description: "Maximum comments to extract (1..50, default 20)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			id, err := reqString(params, "id")
			if err != nil {
				return "", nil, err
			}
			if !validPostID(id) {
				return "", nil, NewError(CodeInvalidParams, "invalid post id")
			}
			limit, err := optInt(params, "limit", 20, 1, maxPostCommentsLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + postPath(id), []any{map[string]int{"maxComments": limit}}, nil
		},
		ValidateResult: validateNotFound("post.comments"),
	})

	reg.Register(OperationSpec{
		Name:        "profile.posts",
		ScriptID:    "entity_posts",
		Rendered:    true,
		Description: "Read recent posts from a personal profile activity timeline.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Profile URL slug."},
			{Name: "limit", Type: "integer", Description: "Maximum posts to extract (1..30, default 10)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			limit, err := optInt(params, "limit", 10, 1, maxEntityPostsLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/in/" + slug + "/recent-activity/all/", []any{map[string]int{"limit": limit}}, nil
		},
		ValidateResult: validateNotFound("profile.posts"),
	})

	reg.Register(OperationSpec{
		Name:        "company.posts",
		ScriptID:    "entity_posts",
		Rendered:    true,
		Description: "Read recent posts from a company timeline.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Company URL slug."},
			{Name: "limit", Type: "integer", Description: "Maximum posts to extract (1..30, default 10)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			limit, err := optInt(params, "limit", 10, 1, maxEntityPostsLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/company/" + slug + "/posts/", []any{map[string]int{"limit": limit}}, nil
		},
		ValidateResult: validateNotFound("company.posts"),
	})

	// Jobs operations.
	reg.Register(OperationSpec{
		Name:        "jobs.list",
		ScriptID:    "jobs",
		Rendered:    true,
		Description: "List job recommendations, resolve recommendation sources, or search jobs with filters.",
		Params: []ParamSpec{
			{Name: "limit", Type: "integer", Description: "Recommendation items limit (1..50)."},
			{Name: "q", Type: "string", Description: "Keyword search query."},
			{Name: "page", Type: "integer", Description: "1-based results page (1..100)."},
			{Name: "source", Type: "string", Description: "Recommendation source: preferences or profile_match."},
			{Name: "source_url", Type: "string", Description: "Resolved job search source URL."},
			{Name: "geo_id", Type: "string", Description: "Single numeric geography ID filter."},
			{Name: "geo_ids", Type: "string[]", Description: "Multiple numeric geography ID filters (up to 20)."},
			{Name: "company_id", Type: "string", Description: "Single numeric company ID filter."},
			{Name: "company_ids", Type: "string[]", Description: "Multiple numeric company ID filters (up to 20)."},
			{Name: "posted_within", Type: "string", Description: "Recency filter: day, week, or month."},
			{Name: "workplace", Type: "string[]", Description: "Workplace types: remote, hybrid, onsite."},
			{Name: "experience", Type: "string[]", Description: "Experience levels: entry, senior, manager, director, executive."},
			{Name: "employment_type", Type: "string[]", Description: "Employment types: full_time, part_time, contract, internship, volunteer."},
			{Name: "easy_apply", Type: "boolean", Description: "Filter for Easy Apply postings."},
			{Name: "in_network", Type: "boolean", Description: "Filter for postings in the viewer's network."},
			{Name: "verified", Type: "boolean", Description: "Filter for verified job postings."},
			{Name: "under_10_applicants", Type: "boolean", Description: "Filter for postings with fewer than 10 applicants."},
		},
		Prepare: prepareJobsList,
	})

	reg.Register(OperationSpec{
		Name:        "jobs.get",
		ScriptID:    "job",
		Rendered:    false,
		Description: "Read full details for a single numeric job posting ID.",
		Params: []ParamSpec{
			{Name: "id", Type: "string", Required: true, Description: "Numeric job posting ID."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			id, err := reqString(params, "id")
			if err != nil {
				return "", nil, err
			}
			if !validNumericID(id) {
				return "", nil, NewError(CodeInvalidParams, "invalid numeric job id")
			}
			return baseURL + "/jobs/view/" + id + "/", nil, nil
		},
		ValidateResult: validateNotFound("jobs.get"),
	})

	for _, ta := range []struct {
		name     string
		scriptID string
		desc     string
	}{
		{"jobs.locations", "job_locations", "Look up geography IDs matching a location query."},
		{"jobs.companies", "job_companies", "Look up organization IDs matching a company query."},
	} {
		spec := ta
		reg.Register(OperationSpec{
			Name:        spec.name,
			ScriptID:    spec.scriptID,
			Rendered:    true,
			Description: spec.desc,
			Params: []ParamSpec{
				{Name: "q", Type: "string", Required: true, Description: "Typeahead query (2..120 characters)."},
			},
			Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
				q, err := reqString(params, "q")
				if err != nil {
					return "", nil, err
				}
				if !validTypeaheadQuery(q) {
					return "", nil, NewError(CodeInvalidParams, "invalid typeahead query")
				}
				return baseURL + "/jobs/search-results/?keywords=jobs", []any{q}, nil
			},
		})
	}

	reg.Register(OperationSpec{
		Name:        "jobs.tracker",
		ScriptID:    "job_tracker",
		Rendered:    true,
		Description: "List tracked job cards from the job tracker workspace.",
		Params: []ParamSpec{
			{Name: "stage", Type: "string", Description: "Tracker stage: applied, saved, interview, or archived (default saved)."},
			{Name: "page", Type: "integer", Description: "1-based tracker page (1..20, default 1)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			stage, hasStage, err := optString(params, "stage")
			if err != nil {
				return "", nil, err
			}
			if !hasStage || stage == "" {
				stage = "saved"
			}
			switch stage {
			case "applied", "saved", "interview", "archived":
			default:
				return "", nil, NewError(CodeInvalidParams, "stage must be applied, saved, interview, or archived")
			}
			page, err := optInt(params, "page", 1, 1, maxJobTrackerPage)
			if err != nil {
				return "", nil, err
			}
			path := "/jobs-tracker/?stage=" + stage
			if page > 1 {
				path += "&page=" + strconv.Itoa(page)
			}
			return baseURL + path, nil, nil
		},
	})

	// Search operations.
	reg.Register(OperationSpec{
		Name:        "search.people",
		ScriptID:    "people_search",
		Rendered:    true,
		Description: "Search people with optional current company and geography filters.",
		Params: []ParamSpec{
			{Name: "q", Type: "string", Required: true, Description: "People search query."},
			{Name: "page", Type: "integer", Description: "1-based page index (1..100, default 1)."},
			{Name: "current_company_id", Type: "string", Description: "Optional numeric current company ID filter."},
			{Name: "geo_id", Type: "string", Description: "Optional numeric geography ID filter."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			q, err := reqString(params, "q")
			if err != nil {
				return "", nil, err
			}
			if !validSearchQuery(q, 240, 240) {
				return "", nil, NewError(CodeInvalidParams, "invalid people search query")
			}
			page, err := optInt(params, "page", 1, 1, maxSearchPage)
			if err != nil {
				return "", nil, err
			}
			companyID, _, err := optString(params, "current_company_id")
			if err != nil {
				return "", nil, err
			}
			if companyID != "" && !validNumericID(companyID) {
				return "", nil, NewError(CodeInvalidParams, "invalid current_company_id")
			}
			geoID, _, err := optString(params, "geo_id")
			if err != nil {
				return "", nil, err
			}
			if geoID != "" && !validGeoID(geoID) {
				return "", nil, NewError(CodeInvalidParams, "invalid geo_id")
			}
			return baseURL + peopleSearchPath(q, page, companyID, geoID), []any{q, page}, nil
		},
	})

	reg.Register(OperationSpec{
		Name:        "search.companies",
		ScriptID:    "company_search",
		Rendered:    true,
		Description: "Search companies by keyword.",
		Params: []ParamSpec{
			{Name: "q", Type: "string", Required: true, Description: "Company search query."},
			{Name: "page", Type: "integer", Description: "1-based page index (1..100, default 1)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			q, err := reqString(params, "q")
			if err != nil {
				return "", nil, err
			}
			if !validSearchQuery(q, 240, 240) {
				return "", nil, NewError(CodeInvalidParams, "invalid company search query")
			}
			page, err := optInt(params, "page", 1, 1, maxSearchPage)
			if err != nil {
				return "", nil, err
			}
			return baseURL + verticalSearchPath("companies", q, page), []any{q, page}, nil
		},
	})

	reg.Register(OperationSpec{
		Name:        "search.posts",
		ScriptID:    "vertical_search",
		Rendered:    true,
		Description: "Search posts/content with optional sort and date filters.",
		Params: []ParamSpec{
			{Name: "q", Type: "string", Required: true, Description: "Posts search query (<= 200 characters)."},
			{Name: "page", Type: "integer", Description: "1-based page index (1..100, default 1)."},
			{Name: "sort", Type: "string", Description: "Sort order: relevance or date."},
			{Name: "date_posted", Type: "string", Description: "Recency filter: past-24h, past-week, or past-month."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			q, err := reqString(params, "q")
			if err != nil {
				return "", nil, err
			}
			if !validSearchQuery(q, 800, 200) {
				return "", nil, NewError(CodeInvalidParams, "invalid posts search query")
			}
			page, err := optInt(params, "page", 1, 1, maxSearchPage)
			if err != nil {
				return "", nil, err
			}
			sort, _, err := optString(params, "sort")
			if err != nil {
				return "", nil, err
			}
			if sort != "" && sort != "relevance" && sort != "date" {
				return "", nil, NewError(CodeInvalidParams, "sort must be relevance or date")
			}
			datePosted, _, err := optString(params, "date_posted")
			if err != nil {
				return "", nil, err
			}
			switch datePosted {
			case "", "past-24h", "past-week", "past-month":
			default:
				return "", nil, NewError(CodeInvalidParams, "date_posted must be past-24h, past-week, or past-month")
			}
			values := url.Values{}
			values.Set("keywords", q)
			values.Set("page", strconv.Itoa(page))
			if sort == "date" {
				values.Set("sortBy", "date_posted")
			}
			if datePosted != "" {
				values.Set("datePosted", datePosted)
			}
			return baseURL + "/search/results/content/?" + values.Encode(), []any{map[string]string{"vertical": "posts"}}, nil
		},
	})

	for _, vertical := range []string{"schools", "groups", "events", "all"} {
		v := vertical
		reg.Register(OperationSpec{
			Name:        "search." + v,
			ScriptID:    "vertical_search",
			Rendered:    true,
			Description: "Search " + v + " by keyword.",
			Params: []ParamSpec{
				{Name: "q", Type: "string", Required: true, Description: "Search query (<= 200 characters)."},
				{Name: "page", Type: "integer", Description: "1-based page index (1..100, default 1)."},
			},
			Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
				q, err := reqString(params, "q")
				if err != nil {
					return "", nil, err
				}
				if !validSearchQuery(q, 800, 200) {
					return "", nil, NewError(CodeInvalidParams, "invalid "+v+" search query")
				}
				page, err := optInt(params, "page", 1, 1, maxSearchPage)
				if err != nil {
					return "", nil, err
				}
				return baseURL + verticalSearchPath(v, q, page), []any{map[string]string{"vertical": v}}, nil
			},
		})
	}

	// Profile, company, and school operations.
	reg.Register(OperationSpec{
		Name:        "profile.get",
		ScriptID:    "profile",
		Rendered:    true,
		Description: "Read a personal profile page by slug.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Personal profile URL slug."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/in/" + slug + "/", nil, nil
		},
		ValidateResult: validateNotFound("profile.get"),
	})

	reg.Register(OperationSpec{
		Name:        "profile.details",
		ScriptID:    "profile_details",
		Rendered:    true,
		Description: "Read a profile detail sub-section page.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Personal profile URL slug."},
			{Name: "section", Type: "string", Required: true, Description: "Profile detail section name."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			section, err := reqString(params, "section")
			if err != nil {
				return "", nil, err
			}
			routeSection, ok := profileDetailSections[section]
			if !ok {
				return "", nil, NewError(CodeInvalidParams, fmt.Sprintf("unsupported profile detail section %q", section))
			}
			return baseURL + "/in/" + slug + "/details/" + routeSection + "/", nil, nil
		},
		ValidateResult: validateNotFound("profile.details"),
	})

	reg.Register(OperationSpec{
		Name:        "profile.contact",
		ScriptID:    "profile_contact",
		Rendered:    true,
		Description: "Read a profile's contact-info overlay.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Personal profile URL slug."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/in/" + slug + "/overlay/contact-info/", nil, nil
		},
		ValidateResult: validateNotFound("profile.contact"),
	})

	reg.Register(OperationSpec{
		Name:        "company.get",
		ScriptID:    "company",
		Rendered:    false,
		Description: "Read a company's About page and overview metadata.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Company URL slug."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/company/" + slug + "/about/", nil, nil
		},
		ValidateResult: validateNotFound("company.get"),
	})

	reg.Register(OperationSpec{
		Name:        "company.jobs",
		ScriptID:    "company_page_jobs",
		Rendered:    true,
		Description: "Read job listings shown on a company's Jobs tab.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Company URL slug."},
			{Name: "page", Type: "integer", Description: "1-based jobs page (1..9, default 1)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			page, err := optInt(params, "page", 1, 1, maxCompanyJobsPage)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/company/" + strings.ToLower(slug) + "/jobs/", []any{slug, page}, nil
		},
	})

	reg.Register(OperationSpec{
		Name:        "company.people",
		ScriptID:    "company_people",
		Rendered:    true,
		Description: "Read member insights and visible employee cards on a company's People tab.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "Company URL slug."},
			{Name: "q", Type: "string", Description: "Optional keyword filter."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			q, hasQ, err := optString(params, "q")
			if err != nil {
				return "", nil, err
			}
			path := "/company/" + slug + "/people/"
			if hasQ {
				trimmed := strings.TrimSpace(q)
				if trimmed != "" {
					if !validSearchQuery(trimmed, 240, 240) {
						return "", nil, NewError(CodeInvalidParams, "invalid company people query")
					}
					path += "?keywords=" + url.QueryEscape(trimmed)
				}
			}
			return baseURL + path, nil, nil
		},
		ValidateResult: validateNotFound("company.people"),
	})

	reg.Register(OperationSpec{
		Name:        "school.get",
		ScriptID:    "school",
		Rendered:    false,
		Description: "Read a school's About page details.",
		Params: []ParamSpec{
			{Name: "slug", Type: "string", Required: true, Description: "School URL slug."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			slug, err := reqSlug(params)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/school/" + slug + "/about/", nil, nil
		},
		ValidateResult: validateNotFound("school.get"),
	})

	// Social surfaces.
	reg.Register(OperationSpec{
		Name:        "notifications.list",
		ScriptID:    "notifications",
		Rendered:    true,
		Description: "Read notification cards for the signed-in user.",
		Params: []ParamSpec{
			{Name: "limit", Type: "integer", Description: "Maximum notifications to extract (1..50, default 20)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			limit, err := optInt(params, "limit", 20, 1, maxSocialListLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/notifications/", []any{map[string]any{"limit": limit}}, nil
		},
	})

	reg.Register(OperationSpec{
		Name:        "network.connections",
		ScriptID:    "network",
		Rendered:    true,
		Description: "Read 1st-degree connections for the signed-in user.",
		Params: []ParamSpec{
			{Name: "limit", Type: "integer", Description: "Maximum connections to extract (1..50, default 20)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			limit, err := optInt(params, "limit", 20, 1, maxSocialListLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/mynetwork/invite-connect/connections/", []any{map[string]any{"mode": "connections", "limit": limit}}, nil
		},
	})

	reg.Register(OperationSpec{
		Name:        "network.invitations",
		ScriptID:    "network",
		Rendered:    true,
		Description: "Read pending received or sent network invitations.",
		Params: []ParamSpec{
			{Name: "direction", Type: "string", Description: "Invitation direction: received or sent (default received)."},
			{Name: "limit", Type: "integer", Description: "Maximum invitations to extract (1..50, default 20)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			direction, hasDir, err := optString(params, "direction")
			if err != nil {
				return "", nil, err
			}
			if !hasDir || direction == "" {
				direction = "received"
			}
			if direction != "received" && direction != "sent" {
				return "", nil, NewError(CodeInvalidParams, `direction must be "received" or "sent"`)
			}
			limit, err := optInt(params, "limit", 20, 1, maxSocialListLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/mynetwork/invitation-manager/" + direction + "/", []any{map[string]any{"mode": "invitations", "limit": limit}}, nil
		},
	})

	reg.Register(OperationSpec{
		Name:        "messaging.conversations",
		ScriptID:    "messaging",
		Rendered:    true,
		Description: "Read conversation summaries from messaging.",
		Params: []ParamSpec{
			{Name: "limit", Type: "integer", Description: "Maximum conversations to extract (1..50, default 20)."},
		},
		Prepare: func(baseURL string, params map[string]any) (string, []any, error) {
			limit, err := optInt(params, "limit", 20, 1, maxSocialListLimit)
			if err != nil {
				return "", nil, err
			}
			return baseURL + "/messaging/", []any{map[string]any{"limit": limit}}, nil
		},
	})
}

func prepareJobsList(baseURL string, params map[string]any) (string, []any, error) {
	limit, hasLimit, err := optIntPresent(params, "limit", 0, 1, maxJobsLimit)
	if err != nil {
		return "", nil, err
	}
	q, hasQ, err := optString(params, "q")
	if err != nil {
		return "", nil, err
	}
	page, hasPage, err := optIntPresent(params, "page", 1, 1, maxSearchPage)
	if err != nil {
		return "", nil, err
	}
	source, _, err := optString(params, "source")
	if err != nil {
		return "", nil, err
	}
	sourceURL, _, err := optString(params, "source_url")
	if err != nil {
		return "", nil, err
	}
	geoID, _, err := optString(params, "geo_id")
	if err != nil {
		return "", nil, err
	}
	geoIDs, _, err := optStringSlice(params, "geo_ids")
	if err != nil {
		return "", nil, err
	}
	companyID, _, err := optString(params, "company_id")
	if err != nil {
		return "", nil, err
	}
	companyIDs, _, err := optStringSlice(params, "company_ids")
	if err != nil {
		return "", nil, err
	}
	postedWithin, _, err := optString(params, "posted_within")
	if err != nil {
		return "", nil, err
	}
	workplace, _, err := optStringSlice(params, "workplace")
	if err != nil {
		return "", nil, err
	}
	experience, _, err := optStringSlice(params, "experience")
	if err != nil {
		return "", nil, err
	}
	employmentType, _, err := optStringSlice(params, "employment_type")
	if err != nil {
		return "", nil, err
	}
	easyApply, err := optBool(params, "easy_apply")
	if err != nil {
		return "", nil, err
	}
	inNetwork, err := optBool(params, "in_network")
	if err != nil {
		return "", nil, err
	}
	verified, err := optBool(params, "verified")
	if err != nil {
		return "", nil, err
	}
	under10, err := optBool(params, "under_10_applicants")
	if err != nil {
		return "", nil, err
	}

	hasFilters := geoID != "" || len(geoIDs) > 0 || companyID != "" || len(companyIDs) > 0 ||
		postedWithin != "" || len(workplace) > 0 || len(experience) > 0 || len(employmentType) > 0 ||
		easyApply || inNetwork || verified || under10

	if source != "" && source != "preferences" && source != "profile_match" {
		return "", nil, NewError(CodeInvalidParams, `source must be "preferences" or "profile_match"`)
	}

	if sourceURL != "" {
		if q != "" || hasLimit || hasFilters {
			return "", nil, NewError(CodeInvalidParams, "source_url can only be combined with source and page")
		}
		resolvedURL, err := resolveJobsSourceURL(baseURL, sourceURL, page, hasPage)
		if err != nil {
			return "", nil, err
		}
		return resolvedURL, []any{0, ""}, nil
	}

	if source != "" {
		if q != "" || hasLimit || hasFilters {
			return "", nil, NewError(CodeInvalidParams, "source can only be combined with page or source_url")
		}
		return baseURL + "/jobs/", []any{0, source}, nil
	}

	if hasQ && q == "" {
		return "", nil, NewError(CodeInvalidParams, "q must not be empty when provided")
	}

	if q == "" {
		if hasPage || hasFilters {
			return "", nil, NewError(CodeInvalidParams, "page and filters require a keyword search (q)")
		}
		return baseURL + "/jobs/", []any{limit, ""}, nil
	}

	if hasLimit {
		return "", nil, NewError(CodeInvalidParams, "limit is only supported for recommendations without q")
	}
	if !validSearchQuery(q, 240, 240) {
		return "", nil, NewError(CodeInvalidParams, "q must contain 1 to 240 non-control UTF-8 bytes")
	}

	args := url.Values{"keywords": {q}}
	if page > 1 {
		args.Set("start", strconv.Itoa((page-1)*defaultSearchPageSize))
	}

	locations, err := mergeIDFilters(geoID, geoIDs, "geo_id", "geo_ids", geoIDPattern)
	if err != nil {
		return "", nil, err
	}
	if len(locations) > 0 {
		args.Set("geoId", strings.Join(locations, ","))
	}

	companies, err := mergeIDFilters(companyID, companyIDs, "company_id", "company_ids", numericIDPattern)
	if err != nil {
		return "", nil, err
	}
	if len(companies) > 0 {
		args.Set("f_C", strings.Join(companies, ","))
	}

	if postedWithin != "" {
		dateVal, ok := jobDateFacets[postedWithin]
		if !ok {
			return "", nil, NewError(CodeInvalidParams, "posted_within must be day, week, or month")
		}
		args.Set("f_TPR", dateVal)
	}

	var encodedFacets []string
	for _, facet := range []struct {
		param   string
		group   string
		options []string
		table   map[string]string
	}{
		{"workplace", "225001", workplace, jobWorkplaceFacets},
		{"experience", "227001", experience, jobExperienceFacets},
		{"employment_type", "226001", employmentType, jobEmploymentFacets},
	} {
		if len(facet.options) == 0 {
			continue
		}
		ids, err := mapDistinctFacetOptions(facet.param, facet.options, facet.table)
		if err != nil {
			return "", nil, err
		}
		encodedFacets = append(encodedFacets, "f_SA_id_"+facet.group+":"+strings.Join(ids, ","))
	}
	if len(encodedFacets) > 0 {
		args.Set("f_SAL", strings.Join(encodedFacets, "$"))
	}
	if easyApply {
		args.Set("f_AL", "true")
	}
	if inNetwork {
		args.Set("f_JIYN", "true")
	}
	if verified {
		args.Set("f_VJ", "true")
	}
	if under10 {
		args.Set("f_EA", "true")
	}

	return baseURL + "/jobs/search-results/?" + args.Encode(), []any{0, ""}, nil
}

func resolveJobsSourceURL(baseURL, rawURL string, page int, hasPage bool) (string, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", NewError(CodeInternalError, "invalid base URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", NewError(CodeInvalidParams, "invalid source_url")
	}
	if u.IsAbs() {
		if !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Host, base.Host) {
			return "", NewError(CodeInvalidParams, "source_url must match base URL origin")
		}
	}
	if !strings.HasPrefix(u.Path, "/jobs/search-results/") || u.RawQuery == "" {
		return "", NewError(CodeInvalidParams, "source_url must target /jobs/search-results/ with query parameters")
	}
	if hasPage && page > 1 {
		q := u.Query()
		q.Set("start", strconv.Itoa((page-1)*defaultSearchPageSize))
		q.Del("originToLandingJobPostings")
		if origin := q.Get("origin"); origin != "" {
			q.Set("origin", strings.TrimPrefix(origin, "JobSearchOrigin_"))
		}
		u.RawQuery = q.Encode()
	}
	return baseURL + u.Path + "?" + u.RawQuery, nil
}

func mergeIDFilters(single string, multi []string, singleName, multiName string, pattern *regexp.Regexp) ([]string, error) {
	if single != "" && len(multi) > 0 {
		return nil, NewError(CodeInvalidParams, fmt.Sprintf("use either %s or %s, not both", singleName, multiName))
	}
	ids := multi
	if single != "" {
		ids = []string{single}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 20 {
		return nil, NewError(CodeInvalidParams, fmt.Sprintf("%s accepts at most 20 IDs", multiName))
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if !pattern.MatchString(id) {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("invalid %s entry %q", multiName, id))
		}
		if _, dup := seen[id]; dup {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("duplicate %s entry %q", multiName, id))
		}
		seen[id] = struct{}{}
	}
	return ids, nil
}

func mapDistinctFacetOptions(param string, opts []string, table map[string]string) ([]string, error) {
	seen := make(map[string]struct{}, len(opts))
	ids := make([]string, 0, len(opts))
	for _, opt := range opts {
		mapped, ok := table[opt]
		if !ok {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("unsupported %s value %q", param, opt))
		}
		if _, dup := seen[opt]; dup {
			return nil, NewError(CodeInvalidParams, fmt.Sprintf("duplicate %s value %q", param, opt))
		}
		seen[opt] = struct{}{}
		ids = append(ids, mapped)
	}
	return ids, nil
}

func peopleSearchPath(query string, page int, companyID, geoID string) string {
	if companyID == "" && geoID == "" {
		return verticalSearchPath("people", query, page)
	}
	values := url.Values{}
	values.Set("keywords", query)
	values.Set("page", strconv.Itoa(page))
	values.Set("origin", "FACETED_SEARCH")
	if companyID != "" {
		encoded, _ := json.Marshal([]string{companyID})
		values.Set("currentCompany", string(encoded))
	}
	if geoID != "" {
		encoded, _ := json.Marshal([]string{geoID})
		values.Set("geoUrn", string(encoded))
	}
	return "/search/results/people/?" + values.Encode()
}

func verticalSearchPath(kind, query string, page int) string {
	return fmt.Sprintf("/search/results/%s/?keywords=%s&page=%d", kind, url.QueryEscape(query), page)
}

func postPath(id string) string {
	switch {
	case numericPostIDPattern.MatchString(id):
		return "/feed/update/urn:li:activity:" + id + "/"
	case postURNPattern.MatchString(id):
		return "/feed/update/" + id + "/"
	default:
		return "/posts/" + id + "/"
	}
}

// --- Result Validators ---

func validateAuthenticated(raw json.RawMessage) (json.RawMessage, error) {
	validated, err := validateJSONObject(raw)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(validated, &payload); err != nil {
		return nil, NewError(CodeContractViolation, "decode auth payload: "+err.Error())
	}
	if !payload.Authenticated {
		return nil, NewError(CodeAuthRequired, "authentication required")
	}
	return validated, nil
}

func validateNotFound(op string) func(json.RawMessage) (json.RawMessage, error) {
	return func(raw json.RawMessage) (json.RawMessage, error) {
		validated, err := validateJSONObject(raw)
		if err != nil {
			return nil, err
		}
		var payload struct {
			Found    *bool `json:"found"`
			NotFound bool  `json:"not_found"`
		}
		if err := json.Unmarshal(validated, &payload); err != nil {
			return nil, NewError(CodeContractViolation, "decode "+op+" payload: "+err.Error())
		}
		if payload.NotFound || (payload.Found != nil && !*payload.Found) {
			return nil, NewError(CodeNotFound, op+" target not found")
		}
		return validated, nil
	}
}

// --- Parameter Helpers ---

func reqString(params map[string]any, key string) (string, error) {
	if params == nil {
		return "", NewError(CodeInvalidParams, fmt.Sprintf("missing required parameter %q", key))
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return "", NewError(CodeInvalidParams, fmt.Sprintf("missing required parameter %q", key))
	}
	s, ok := raw.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be a non-empty string", key))
	}
	return s, nil
}

func reqSlug(params map[string]any) (string, error) {
	slug, err := reqString(params, "slug")
	if err != nil {
		return "", err
	}
	if !validSlug(slug) {
		return "", NewError(CodeInvalidParams, "invalid slug")
	}
	return slug, nil
}

func optString(params map[string]any, key string) (string, bool, error) {
	if params == nil {
		return "", false, nil
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be a string", key))
	}
	return s, true, nil
}

func optInt(params map[string]any, key string, def, min, max int) (int, error) {
	val, _, err := optIntPresent(params, key, def, min, max)
	return val, err
}

func optIntPresent(params map[string]any, key string, def, min, max int) (int, bool, error) {
	if params == nil {
		return def, false, nil
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return def, false, nil
	}
	val, err := parseExactInt(raw, key)
	if err != nil {
		return 0, false, err
	}
	if val < min || val > max {
		return 0, false, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be between %d and %d", key, min, max))
	}
	return val, true, nil
}

func parseExactInt(raw any, key string) (int, error) {
	switch v := raw.(type) {
	case int:
		return v, nil
	case int64:
		if v < math.MinInt || v > math.MaxInt {
			return 0, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q is out of range", key))
		}
		return int(v), nil
	case int32:
		return int(v), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < math.MinInt || v > math.MaxInt {
			return 0, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be an integer", key))
		}
		return int(v), nil
	case json.Number:
		n, err := v.Int64()
		if err != nil || n < math.MinInt || n > math.MaxInt {
			return 0, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be an integer", key))
		}
		return int(n), nil
	default:
		return 0, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be an integer", key))
	}
}

func optBool(params map[string]any, key string) (bool, error) {
	if params == nil {
		return false, nil
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be a boolean", key))
	}
	return b, nil
}

func optStringSlice(params map[string]any, key string) ([]string, bool, error) {
	if params == nil {
		return nil, false, nil
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return nil, false, nil
	}
	switch v := raw.(type) {
	case []string:
		return v, true, nil
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q elements must be strings", key))
			}
			out[i] = s
		}
		return out, true, nil
	default:
		return nil, false, NewError(CodeInvalidParams, fmt.Sprintf("parameter %q must be an array of strings", key))
	}
}

func validSlug(s string) bool {
	return slugPattern.MatchString(s)
}

func validNumericID(s string) bool {
	return numericIDPattern.MatchString(s)
}

func validGeoID(s string) bool {
	return geoIDPattern.MatchString(s)
}

func validPostID(s string) bool {
	return numericPostIDPattern.MatchString(s) ||
		postURNPattern.MatchString(s) ||
		postSlugPattern.MatchString(s)
}

func validSearchQuery(s string, maxBytes, maxRunes int) bool {
	return utf8.ValidString(s) &&
		len(s) >= 1 &&
		len(s) <= maxBytes &&
		utf8.RuneCountInString(s) <= maxRunes &&
		strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, unicode.IsControl) == -1
}

func validTypeaheadQuery(s string) bool {
	return utf8.ValidString(s) &&
		len(s) <= 120 &&
		utf8.RuneCountInString(s) >= 2 &&
		strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, unicode.IsControl) == -1
}
