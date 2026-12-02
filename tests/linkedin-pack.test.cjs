"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const PACK_DIR = path.join(__dirname, "..", "packs", "linkedin");

function loadPackEngine() {
  const manifestRaw = fs.readFileSync(path.join(PACK_DIR, "manifest.json"), "utf8");
  const manifest = JSON.parse(manifestRaw);

  const registry = Object.create(null);
  const sandbox = {
    JSON,
    Object,
    Array,
    String,
    Number,
    Boolean,
    Math,
    RegExp,
    Error,
    TypeError,
    parseInt,
    parseFloat,
    isNaN,
    isFinite,
    encodeURIComponent,
    decodeURIComponent,
    registry,
    register(name, handler) {
      assert.equal(typeof name, "string");
      assert.ok(name.length > 0);
      assert.equal(typeof handler.buildRequest, "function");
      assert.equal(typeof handler.parseResponse, "function");
      registry[name] = handler;
    }
  };
  sandbox.globalThis = sandbox;

  const context = vm.createContext(sandbox);

  if (manifest.common_js) {
    const commonCode = fs.readFileSync(path.join(PACK_DIR, manifest.common_js), "utf8");
    vm.runInContext(commonCode, context, { filename: manifest.common_js });
  }

  const loadedScripts = new Set();
  for (const op of manifest.operations) {
    if (op.script === manifest.common_js || loadedScripts.has(op.script)) {
      continue;
    }
    loadedScripts.add(op.script);
    const code = fs.readFileSync(path.join(PACK_DIR, op.script), "utf8");
    vm.runInContext(code, context, { filename: op.script });
  }

  function makeCtx(opName) {
    return {
      baseUrl: manifest.base_url,
      operation: opName,
      pack: manifest.name,
      version: manifest.version
    };
  }

  return {
    manifest,
    registry,
    lib: context.lib,
    buildRequest(opName, params = {}) {
      const handler = registry[opName];
      assert.ok(handler, `operation ${opName} not registered`);
      return JSON.parse(JSON.stringify(handler.buildRequest(params, makeCtx(opName))));
    },
    parseResponse(opName, res, params = {}) {
      const handler = registry[opName];
      assert.ok(handler, `operation ${opName} not registered`);
      const out = handler.parseResponse(res, params, makeCtx(opName));
      assert.notEqual(out, undefined, `${opName} parseResponse returned undefined`);
      return JSON.parse(JSON.stringify(out));
    }
  };
}

const engine = loadPackEngine();

test("manifest declares all 25 operations and every script registers them", () => {
  assert.equal(engine.manifest.name, "linkedin");
  assert.equal(engine.manifest.version, "2.0.0");
  assert.equal(engine.manifest.base_url, "https://www.linkedin.com");
  assert.equal(engine.manifest.operations.length, 25);

  for (const op of engine.manifest.operations) {
    assert.ok(engine.registry[op.name], `missing handler for ${op.name}`);
  }
});

test("jobs.search builds guest query filters and parses real LinkedIn guest HTML cards", () => {
  const req = engine.buildRequest("jobs.search", {
    q: "distributed systems",
    location: "United States",
    geo_id: "103644278",
    start: 25,
    workplace: "remote",
    experience: "mid_senior",
    employment_type: "full_time",
    posted_within: "24h"
  });

  assert.equal(req.method, "GET");
  assert.equal(req.url, "https://www.linkedin.com/jobs-guest/jobs/api/seeMoreJobPostings/search");
  assert.equal(req.headers.accept, "text/html,application/xhtml+xml");
  assert.equal(req.headers["x-requested-with"], "XMLHttpRequest");
  assert.deepEqual(req.query, {
    start: "25",
    keywords: "distributed systems",
    location: "United States",
    geoId: "103644278",
    f_WT: "2",
    f_E: "4",
    f_JT: "F",
    f_TPR: "r86400"
  });

  const html = `
  <li>
    <div class="base-card relative base-search-card job-search-card" data-entity-urn="urn:li:jobPosting:4100112233">
      <a class="base-card__full-link" href="https://www.linkedin.com/jobs/view/principal-go-engineer-at-cloudscale-4100112233?position=1&amp;pageNum=0">
        <span class="sr-only">Principal Go Engineer</span>
      </a>
      <div class="base-search-card__info">
        <h3 class="base-search-card__title">
          Principal Go &amp; Cloud Engineer
        </h3>
        <h4 class="base-search-card__subtitle">
          <a class="hidden-nested-link" href="https://www.linkedin.com/company/cloudscale?trk=public_jobs_jserp">CloudScale Inc.</a>
        </h4>
        <div class="base-search-card__metadata">
          <span class="job-search-card__location">Remote, US</span>
          <time class="job-search-card__listdate--new" datetime="2026-12-01">5 hours ago</time>
        </div>
      </div>
    </div>
  </li>
  <li>
    <div class="base-card base-search-card" data-entity-urn="urn:li:jobPosting:4100112244">
      <a class="base-card__full-link" href="https://www.linkedin.com/jobs/view/systems-architect-4100112244"></a>
      <h3 class="base-search-card__title">Systems Architect &#8211; Runtime</h3>
      <h4 class="base-search-card__subtitle">Confidential Employer</h4>
      <span class="job-search-card__location">New York, NY</span>
      <time class="job-search-card__listdate" datetime="2026-11-30">1 day ago</time>
    </div>
  </li>`;

  const parsed = engine.parseResponse("jobs.search", { status: 200, body: html }, { start: 25 });
  assert.equal(parsed.start, 25);
  assert.equal(parsed.count, 2);
  assert.deepEqual(parsed.items[0], {
    id: "4100112233",
    title: "Principal Go & Cloud Engineer",
    company: "CloudScale Inc.",
    company_url: "https://www.linkedin.com/company/cloudscale?trk=public_jobs_jserp",
    location: "Remote, US",
    posted_at: "2026-12-01",
    posted_label: "5 hours ago",
    url: "https://www.linkedin.com/jobs/view/principal-go-engineer-at-cloudscale-4100112233?position=1&pageNum=0"
  });
  assert.equal(parsed.items[1].id, "4100112244");
  assert.equal(parsed.items[1].title, "Systems Architect \u2013 Runtime");
  assert.equal(parsed.items[1].company, "Confidential Employer");
  assert.equal(parsed.items[1].company_url, "");
});

test("jobs.get parses full guest job posting HTML including nested description divs and criteria", () => {
  const req = engine.buildRequest("jobs.get", { id: "4100112233" });
  assert.equal(req.method, "GET");
  assert.equal(req.url, "https://www.linkedin.com/jobs-guest/jobs/api/jobPosting/4100112233");

  const html = `
  <div class="top-card-layout__card">
    <h1 class="top-card-layout__title">Principal Go &amp; Cloud Engineer</h1>
    <div class="top-card-layout__first-subline">
      <a class="topcard__org-name-link" href="https://www.linkedin.com/company/cloudscale">CloudScale Inc.</a>
      <span class="topcard__flavor topcard__flavor--bullet">San Francisco, CA</span>
    </div>
    <span class="posted-time-ago__text">5 hours ago</span>
    <figcaption class="num-applicants__caption">Be among the first 25 applicants</figcaption>
  </div>
  <div class="description__text description__text--rich">
    <div class="show-more-less-html__markup show-more-less-html__markup--clamp-after-5">
      <p>We are hiring a <strong>Principal Engineer</strong>.</p>
      <div class="nested-section">
        <ul>
          <li>Design pure-Go services</li>
          <li>Lead reliability &amp; observability</li>
        </ul>
      </div>
    </div>
    <ul class="description__job-criteria-list">
      <li class="description__job-criteria-item">
        <h3 class="description__job-criteria-subheader">Seniority level</h3>
        <span class="description__job-criteria-text">Director</span>
      </li>
      <li class="description__job-criteria-item">
        <h3 class="description__job-criteria-subheader">Employment type</h3>
        <span class="description__job-criteria-text">Full-time</span>
      </li>
    </ul>
  </div>`;

  const parsed = engine.parseResponse("jobs.get", { status: 200, body: html }, { id: "4100112233" });
  assert.equal(parsed.id, "4100112233");
  assert.equal(parsed.title, "Principal Go & Cloud Engineer");
  assert.equal(parsed.company, "CloudScale Inc.");
  assert.equal(parsed.company_url, "https://www.linkedin.com/company/cloudscale");
  assert.equal(parsed.location, "San Francisco, CA");
  assert.equal(parsed.posted_label, "5 hours ago");
  assert.equal(parsed.applicants_label, "Be among the first 25 applicants");
  assert.deepEqual(parsed.criteria, [
    { name: "Seniority level", value: "Director" },
    { name: "Employment type", value: "Full-time" }
  ]);
  assert.match(parsed.description, /We are hiring a Principal Engineer\./);
  assert.match(parsed.description, /- Design pure-Go services/);
  assert.match(parsed.description, /- Lead reliability & observability/);
});

test("auth.me and auth.validate parse Voyager normalized+json+2.1 /me response", () => {
  const body = JSON.stringify({
    data: {
      plainId: 987654,
      "*miniProfile": "urn:li:fs_miniProfile:ada"
    },
    included: [
      {
        entityUrn: "urn:li:fs_miniProfile:ada",
        $type: "com.linkedin.voyager.identity.shared.MiniProfile",
        publicIdentifier: "ada-lovelace",
        firstName: "Ada",
        lastName: "Lovelace",
        occupation: "First Computer Programmer",
        objectUrn: "urn:li:member:987654",
        picture: {
          rootUrl: "https://media.licdn.com/dms/image/",
          artifacts: [{ fileIdentifyingUrlPathSegment: "profile-200.jpg" }]
        }
      }
    ]
  });

  const meReq = engine.buildRequest("auth.me");
  assert.equal(meReq.url, "https://www.linkedin.com/voyager/api/me");
  assert.equal(meReq.headers["x-restli-protocol-version"], "2.0.0");

  const me = engine.parseResponse("auth.me", { status: 200, body });
  assert.equal(me.authenticated, true);
  assert.equal(me.member_id, "987654");
  assert.equal(me.public_identifier, "ada-lovelace");
  assert.equal(me.full_name, "Ada Lovelace");
  assert.equal(me.avatar_url, "https://media.licdn.com/dms/image/profile-200.jpg");

  const valid = engine.parseResponse("auth.validate", { status: 200, body });
  assert.deepEqual(valid, {
    valid: true,
    authenticated: true,
    member_id: "987654",
    fsd_profile_urn: "urn:li:fsd_profile:ada",
    public_identifier: "ada-lovelace",
    full_name: "Ada Lovelace"
  });
});

test("profile.get, profile.contact, and profile.posts parse Voyager fixtures", () => {
  const profileBody = JSON.stringify({
    data: { "*elements": ["urn:li:fsd_profile:123"] },
    included: [
      {
        entityUrn: "urn:li:fsd_profile:123",
        $type: "com.linkedin.voyager.dash.identity.profile.Profile",
        publicIdentifier: "ada-lovelace",
        firstName: "Ada",
        lastName: "Lovelace",
        headline: "Mathematician",
        summary: "Notes on the Analytical Engine",
        geoLocation: { "*geo": "urn:li:fsd_geo:100" },
        "*industry": "urn:li:fsd_industry:1"
      },
      {
        entityUrn: "urn:li:fsd_geo:100",
        defaultLocalizedName: "London, United Kingdom"
      },
      {
        entityUrn: "urn:li:fsd_industry:1",
        name: "Computer Software"
      },
      {
        $type: "com.linkedin.voyager.dash.identity.profile.Position",
        title: "Mathematician",
        companyName: "Analytical Engine Lab",
        locationName: "London"
      },
      {
        $type: "com.linkedin.voyager.dash.identity.profile.Skill",
        name: "Algorithms"
      }
    ]
  });

  const pReq = engine.buildRequest("profile.get", { slug: "ada-lovelace" });
  assert.equal(pReq.query.memberIdentity, "ada-lovelace");
  const profile = engine.parseResponse("profile.get", { status: 200, body: profileBody }, { slug: "ada-lovelace" });
  assert.equal(profile.full_name, "Ada Lovelace");
  assert.equal(profile.location, "London, United Kingdom");
  assert.equal(profile.industry, "Computer Software");
  assert.equal(profile.positions.length, 1);
  assert.deepEqual(profile.skills, ["Algorithms"]);

  const contactBody = JSON.stringify({
    data: {
      emailAddress: "ada@analytical.org",
      phoneNumbers: [{ number: "+44 20 7946 0921", type: "WORK" }],
      websites: [{ url: "https://analytical.org", type: { category: "PERSONAL" } }],
      twitterHandles: [{ name: "adalovelace" }]
    }
  });
  const cReq = engine.buildRequest("profile.contact", { slug: "ada-lovelace" });
  assert.equal(
    cReq.url,
    "https://www.linkedin.com/voyager/api/graphql?includeWebMetadata=true" +
      "&variables=(memberIdentity:ada-lovelace)" +
      "&queryId=voyagerIdentityDashProfiles.b5c27c04968c409fc0ed3546575b9b7a"
  );
  const contact = engine.parseResponse("profile.contact", { status: 200, body: contactBody }, { slug: "ada-lovelace" });
  assert.equal(contact.email, "ada@analytical.org");
  assert.equal(contact.phones[0].number, "+44 20 7946 0921");
  assert.deepEqual(contact.twitter_handles, ["adalovelace"]);

  const postsBody = JSON.stringify({
    data: { "*elements": ["urn:li:activity:777"], paging: { start: 0, count: 10, total: 1 } },
    included: [
      {
        entityUrn: "urn:li:activity:777",
        actor: { name: { text: "Ada Lovelace" } },
        commentary: { text: { text: "Algorithmic poetry" } },
        "*socialDetail": "urn:li:socialDetail:777"
      },
      {
        entityUrn: "urn:li:socialDetail:777",
        totalSocialActivityCounts: { numLikes: 42, numComments: 3, numShares: 7 }
      }
    ]
  });
  const posts = engine.parseResponse("profile.posts", { status: 200, body: postsBody }, { slug: "ada-lovelace" });
  assert.equal(posts.items.length, 1);
  assert.equal(posts.items[0].id, "777");
  assert.equal(posts.items[0].likes_count, 42);
});

test("company.get, company.jobs, and school.get parse Voyager fixtures", () => {
  const companyBody = JSON.stringify({
    data: { "*elements": ["urn:li:fs_normalized_company:500"] },
    included: [
      {
        entityUrn: "urn:li:fs_normalized_company:500",
        universalName: "acme-corp",
        name: "Acme Corp",
        tagline: "Building everything",
        staffCount: 1200,
        companyPageUrl: "https://acme.example",
        "*followingInfo": "urn:li:followingInfo:500",
        headquarter: { city: "Austin", geographicArea: "TX", country: "US" }
      },
      {
        entityUrn: "urn:li:followingInfo:500",
        followerCount: 54000
      }
    ]
  });

  const comp = engine.parseResponse("company.get", { status: 200, body: companyBody }, { slug: "acme-corp" });
  assert.equal(comp.id, "500");
  assert.equal(comp.followers_count, 54000);
  assert.equal(comp.url, "https://www.linkedin.com/company/acme-corp/");

  const school = engine.parseResponse("school.get", {
    status: 200,
    body: JSON.stringify({
      elements: [{ entityUrn: "urn:li:fs_normalized_company:99", universalName: "mit", name: "MIT" }]
    })
  }, { slug: "mit" });
  assert.equal(school.url, "https://www.linkedin.com/school/mit/");

  const jobsReq = engine.buildRequest("company.jobs", { company_id: "500", count: 15, start: 5 });
  assert.match(jobsReq.query.query, /company:List\(500\)/);
  const jobs = engine.parseResponse("company.jobs", {
    status: 200,
    body: JSON.stringify({
      elements: [{ entityUrn: "urn:li:fsd_jobPostingCard:8881", jobPostingTitle: "Go Developer", primaryDescription: { text: "Acme Corp" }, secondaryDescription: { text: "Remote" } }]
    })
  }, { company_id: "500", count: 15, start: 5 });
  assert.equal(jobs.items[0].id, "8881");
  assert.equal(jobs.items[0].title, "Go Developer");
});

test("feed.list, post.get, and post.comments parse Voyager fixtures", () => {
  const feedReq = engine.buildRequest("feed.list", { sort: "recent", count: 5, start: 10 });
  assert.equal(feedReq.query.sortOrder, "REV_CHRON");

  const feed = engine.parseResponse("feed.list", {
    status: 200,
    body: JSON.stringify({
      elements: [{ urn: "urn:li:activity:321", commentary: { text: { text: "Fresh update" } }, actor: { name: { text: "Grace Hopper" } } }]
    })
  }, { sort: "recent", count: 5, start: 10 });
  assert.equal(feed.sort, "recent");
  assert.equal(feed.items[0].text, "Fresh update");

  const postReq = engine.buildRequest("post.get", { id: "321" });
  assert.equal(postReq.url, "https://www.linkedin.com/voyager/api/feed/updates/urn%3Ali%3Aactivity%3A321");
  const post = engine.parseResponse("post.get", {
    status: 200,
    body: JSON.stringify({ data: { urn: "urn:li:activity:321", commentary: { text: { text: "Compiler notes" } }, actor: { name: { text: "Grace Hopper" } } } })
  }, { id: "321" });
  assert.equal(post.id, "321");
  assert.equal(post.author.name, "Grace Hopper");

  const comments = engine.parseResponse("post.comments", {
    status: 200,
    body: JSON.stringify({
      elements: [{ entityUrn: "urn:li:comment:9", commentV2: { text: "Agreed!" }, commenter: { name: { text: "Alan Turing" } }, numLikes: 4 }]
    })
  }, { id: "urn:li:activity:321" });
  assert.equal(comments.post_id, "321");
  assert.equal(comments.items[0].text, "Agreed!");
  assert.equal(comments.items[0].likes_count, 4);
});

test("all 7 search.* operations build SSR URLs and parse both SSR HTML and Voyager JSON", () => {
  const peopleReq = engine.buildRequest("search.people", { q: "golang engineer", current_company_id: "42", geo_id: "103644278", start: 20, count: 20 });
  assert.equal(peopleReq.url, "https://www.linkedin.com/search/results/people/");
  assert.equal(peopleReq.query.keywords, "golang engineer");
  assert.equal(peopleReq.query.page, "2");
  assert.equal(peopleReq.query.currentCompany, '["42"]');
  assert.equal(peopleReq.query.geoUrn, '["103644278"]');

  const ssrHtml = `<div role="listitem"><a href="https://www.linkedin.com/in/jane-doe/?miniProfileUrn=x">Jane Doe</a><p>Senior Go Engineer</p><p>Argentina</p></div>`;
  const ssrParsed = engine.parseResponse("search.people", { status: 200, body: ssrHtml }, { q: "golang engineer" });
  assert.equal(ssrParsed.items.length, 1);
  assert.equal(ssrParsed.items[0].id, "jane-doe");
  assert.equal(ssrParsed.items[0].title, "Jane Doe");
  assert.equal(ssrParsed.items[0].subtitle, "Senior Go Engineer");
  assert.equal(ssrParsed.items[0].secondary_subtitle, "Argentina");

  const searchCategories = [
    ["search.people", "people", "people"],
    ["search.companies", "companies", "companies"],
    ["search.posts", "posts", "content"],
    ["search.schools", "schools", "schools"],
    ["search.groups", "groups", "groups"],
    ["search.events", "events", "events"],
    ["search.all", "all", "all"]
  ];

  for (const [op, category, pathSeg] of searchCategories) {
    const req = engine.buildRequest(op, { q: "systems" });
    assert.equal(req.url, `https://www.linkedin.com/search/results/${pathSeg}/`, op);
    assert.equal(req.query.keywords, "systems", op);

    const resBody = JSON.stringify({
      data: { "*elements": ["urn:li:cluster:1"], paging: { start: 0, count: 10, total: 1 } },
      included: [
        { entityUrn: "urn:li:cluster:1", items: [{ "*entityResult": "urn:li:er:1" }] },
        {
          entityUrn: "urn:li:er:1",
          trackingUrn: "urn:li:person:101",
          title: { text: "Result for " + category },
          primarySubtitle: { text: "Subtitle" },
          navigationUrl: "https://www.linkedin.com/in/example"
        }
      ]
    });
    const parsed = engine.parseResponse(op, { status: 200, body: resBody }, { q: "systems" });
    assert.equal(parsed.category, category);
    assert.equal(parsed.items.length, 1);
    assert.equal(parsed.items[0].title, "Result for " + category);
  }
});

test("jobs.tracker and social.* user operations build and parse properly", () => {
  const trackerReq = engine.buildRequest("jobs.tracker", { stage: "interview", count: 10, start: 0 });
  assert.equal(trackerReq.url, "https://www.linkedin.com/jobs-tracker/");
  assert.deepEqual(trackerReq.query, { stage: "interview" });
  const trackerSSR = engine.parseResponse("jobs.tracker", {
    status: 200,
    body: `<a href="https://www.linkedin.com/jobs/view/4487697922/"><p>Infrastructure Engineer</p><p>Jobgether · Remote</p><p>Applied 2w ago</p></a>`
  }, { stage: "applied" });
  assert.equal(trackerSSR.stage, "applied");
  assert.equal(trackerSSR.items.length, 1);
  assert.equal(trackerSSR.items[0].id, "4487697922");
  assert.equal(trackerSSR.items[0].company, "Jobgether");
  assert.equal(trackerSSR.items[0].location, "Remote");

  const tracker = engine.parseResponse("jobs.tracker", {
    status: 200,
    body: JSON.stringify({
      elements: [{ entityUrn: "urn:li:fsd_jobPostingCard:99", jobPostingTitle: "Staff Eng", primaryDescription: { text: "Acme" } }]
    })
  }, { stage: "interview" });
  assert.equal(tracker.stage, "interview");
  assert.equal(tracker.items[0].id, "99");

  const notifReq = engine.buildRequest("notifications.list", { count: 10 });
  assert.equal(notifReq.url, "https://www.linkedin.com/voyager/api/voyagerIdentityDashNotificationCards");
  assert.equal(notifReq.query.q, "filterVanityName");
  assert.equal(notifReq.query.count, "10");
  assert.equal(notifReq.query.start, undefined);
  const notif = engine.parseResponse("notifications.list", {
    status: 200,
    body: JSON.stringify({ elements: [{ entityUrn: "urn:li:notif:1", headline: { text: "New mention" }, read: true }] })
  });
  assert.equal(notif.items[0].headline, "New mention");
  assert.equal(notif.items[0].read, true);

  const connsReq = engine.buildRequest("network.connections", { count: 15, start: 5 });
  assert.equal(connsReq.url, "https://www.linkedin.com/mynetwork/invite-connect/connections/");
  assert.deepEqual(connsReq.query, {});
  const connsSSR = engine.parseResponse("network.connections", {
    status: 200,
    body: `<div componentkey="ConnectionCard_0"><a href="https://www.linkedin.com/in/ignacio-timo/"><p>Ignacio Timo</p><p>C++ &amp; Linux</p></a><p>Connected Nov 2026</p><a href="https://www.linkedin.com/messaging/compose/?profileUrn=urn%3Ali%3Afsd_profile%3AACoAA123">Msg</a></div>`
  });
  assert.equal(connsSSR.items.length, 1);
  assert.equal(connsSSR.items[0].public_identifier, "ignacio-timo");
  assert.equal(connsSSR.items[0].full_name, "Ignacio Timo");
  assert.equal(connsSSR.items[0].member_id, "ACoAA123");

  const conns = engine.parseResponse("network.connections", {
    status: 200,
    body: JSON.stringify({
      data: { "*elements": ["urn:li:conn:1"] },
      included: [
        { entityUrn: "urn:li:conn:1", createdAt: 1700000000, "*connectedMember": "urn:li:mp:1" },
        { entityUrn: "urn:li:mp:1", publicIdentifier: "linus", firstName: "Linus", lastName: "Torvalds" }
      ]
    })
  });
  assert.equal(conns.items[0].public_identifier, "linus");
  assert.equal(conns.items[0].connected_at, 1700000000);

  const sentReq = engine.buildRequest("network.invitations", { direction: "sent" });
  assert.equal(sentReq.url, "https://www.linkedin.com/voyager/api/relationships/sentInvitationViewsV2");
  const invs = engine.parseResponse("network.invitations", {
    status: 200,
    body: JSON.stringify({
      elements: [{ entityUrn: "urn:li:inv:1", message: "Let's connect", fromMember: { publicIdentifier: "ada", firstName: "Ada", lastName: "Lovelace" } }]
    })
  }, { direction: "received" });
  assert.equal(invs.direction, "received");
  assert.equal(invs.items[0].member.public_identifier, "ada");

  assert.throws(() => engine.buildRequest("messaging.conversations", {}), /^Error: invalid_params:/);
  assert.throws(() => engine.buildRequest("messaging.conversations", { mailbox_urn: "urn:li:member:1" }), /^Error: invalid_params:/);
  const convsReq = engine.buildRequest("messaging.conversations", { mailbox_urn: "urn:li:fsd_profile:ACoAAA1" });
  assert.equal(
    convsReq.url,
    "https://www.linkedin.com/voyager/api/voyagerMessagingGraphQL/graphql" +
      "?queryId=messengerConversations.05bbed349f58585b3270fc478e2fc81c" +
      "&variables=(mailboxUrn:urn%3Ali%3Afsd_profile%3AACoAAA1)"
  );
  assert.deepEqual(convsReq.query, {});
  const convs = engine.parseResponse("messaging.conversations", {
    status: 200,
    body: JSON.stringify({
      data: { data: { messengerConversationsBySyncToken: { "*elements": ["urn:li:msg_conversation:(urn:li:fsd_profile:ME,42)"] } } },
      included: [
        {
          $type: "com.linkedin.messenger.Conversation",
          entityUrn: "urn:li:msg_conversation:(urn:li:fsd_profile:ME,42)",
          unreadCount: 2,
          read: false,
          groupChat: false,
          lastActivityAt: 1700000000,
          "*conversationParticipants": ["urn:li:msg_messagingParticipant:grace"]
        },
        {
          $type: "com.linkedin.messenger.MessagingParticipant",
          entityUrn: "urn:li:msg_messagingParticipant:grace",
          participantType: { member: { firstName: { text: "Grace" }, lastName: { text: "Hopper" }, headline: { text: "Rear Admiral" }, profileUrl: "https://www.linkedin.com/in/grace" } }
        },
        {
          $type: "com.linkedin.messenger.Message",
          entityUrn: "urn:li:msg_message:old",
          "*conversation": "urn:li:msg_conversation:(urn:li:fsd_profile:ME,42)",
          deliveredAt: 1,
          body: { text: "older" }
        },
        {
          $type: "com.linkedin.messenger.Message",
          entityUrn: "urn:li:msg_message:new",
          "*conversation": "urn:li:msg_conversation:(urn:li:fsd_profile:ME,42)",
          deliveredAt: 2,
          body: { text: "See you at 3pm" }
        }
      ]
    })
  });
  assert.equal(convs.items.length, 1);
  assert.equal(convs.items[0].unread_count, 2);
  assert.equal(convs.items[0].participants[0].first_name, "Grace");
  assert.equal(convs.items[0].last_message, "See you at 3pm");
});

test("typed error handling for invalid_params, 401/403, 404, 429/999, authwall, and bad JSON", () => {
  assert.throws(() => engine.buildRequest("jobs.get", { id: "not-numeric" }), /^Error: invalid_params:/);
  assert.throws(() => engine.buildRequest("profile.get", { slug: "../etc/passwd" }), /^Error: invalid_params:/);
  assert.throws(() => engine.buildRequest("jobs.search", { workplace: "mars" }), /^Error: invalid_params:/);
  assert.throws(() => engine.buildRequest("jobs.search", { start: 2000 }), /^Error: invalid_params:/);
  assert.throws(() => engine.buildRequest("jobs.tracker", { stage: "unknown" }), /^Error: invalid_params:/);
  assert.throws(() => engine.buildRequest("search.people", { q: "" }), /^Error: invalid_params:/);

  assert.throws(() => engine.parseResponse("auth.me", { status: 401, body: "" }), /^Error: auth_required:/);
  assert.throws(() => engine.parseResponse("profile.get", { status: 403, body: "" }, { slug: "ada" }), /^Error: auth_required:/);
  assert.throws(() => engine.parseResponse("jobs.get", { status: 404, body: "" }, { id: "123" }), /^Error: not_found:/);
  assert.throws(() => engine.parseResponse("jobs.search", { status: 429, body: "" }), /^Error: rate_limited:/);
  assert.throws(() => engine.parseResponse("profile.get", { status: 999, body: "" }, { slug: "ada" }), /^Error: rate_limited:/);
  assert.throws(() => engine.parseResponse("feed.list", { status: 500, body: "" }), /^Error: contract_violation:/);
  assert.throws(
    () => engine.parseResponse("feed.list", {
      status: 302,
      headers: { Location: "https://www.linkedin.com/feed/unexpected?secretToken=xyz123" },
      body: ""
    }),
    /^Error: contract_violation: unexpected redirect HTTP 302 -> \/feed\/unexpected$/
  );
  assert.throws(
    () => engine.parseResponse("feed.list", {
      status: 302,
      headers: { Location: "/checkpoint/challenge?token=secret" },
      body: ""
    }),
    /^Error: auth_required:/
  );
  assert.throws(() => engine.parseResponse("feed.list", { status: 200, body: "{broken" }), /^Error: contract_violation:/);
  assert.throws(
    () => engine.parseResponse("jobs.search", { status: 200, body: "<html><body><a href='/authwall'>Sign in</a></body></html>" }),
    /^Error: auth_required:/
  );
});
