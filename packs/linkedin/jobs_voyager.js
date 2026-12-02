(function () {
  "use strict";

  var STAGE_MAP = {
    saved: "SAVED",
    applied: "APPLIED",
    interview: "INTERVIEW",
    archived: "ARCHIVED"
  };

  var DECORATION_ID = "com.linkedin.voyager.dash.deco.jobs.search.JobSearchCardsCollection-220";
  var PREFS_QUERY_ID = "voyagerJobsDashJobSeekerPreferences.53d4a0b454b82ce339abf8afc2c65190";

  function encodeRestli(str) {
    return encodeURIComponent(String(str).replace(/([():,\\])/g, "\\$1"));
  }

  function parseJobCards(res, start, count, stage) {
    lib.assertStatus(res);
    var payload = lib.parseJSON(res.body);
    var byUrn = lib.indexIncluded(payload);
    var elements = lib.extractElements(payload, byUrn);

    var items = [];
    for (var i = 0; i < elements.length; i++) {
      var el = elements[i];
      var cardRef = el && el.jobCardUnion && (el.jobCardUnion["*jobPostingCard"] || el.jobCardUnion.jobPostingCard);
      var card = cardRef ? lib.resolveRef(cardRef, byUrn) : el;
      var job = lib.normalizeJobCard(card, byUrn);
      if (job) {
        if (stage) {
          job.stage = stage;
        }
        if (card && typeof card.savedAt === "number") {
          job.updated_at = card.savedAt;
        } else if (card && typeof card.appliedAt === "number") {
          job.updated_at = card.appliedAt;
        } else {
          job.updated_at = job.listed_at;
        }
        items.push(job);
      }
    }
    var paging = lib.pagingInfo(payload, start, count);
    return {
      items: items,
      start: paging.start,
      count: items.length,
      total: paging.total
    };
  }

  register("jobs.tracker", {
    buildRequest: function (params, ctx) {
      var stageCode = lib.optEnum(params, "stage", STAGE_MAP, "SAVED");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var filterKey = stageCode === "APPLIED" ? "appliedJobs" : "savedJobs";
      return {
        method: "GET",
        url: ctx.baseUrl +
          "/voyager/api/voyagerJobsDashJobCards?decorationId=" + DECORATION_ID +
          "&count=" + count +
          "&q=jobSearch&query=(origin:JOB_SEARCH_PAGE_JOB_FILTER,selectedFilters:(" +
          filterKey + ":List(true)))&start=" + start,
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      var stage = (lib.optString(params, "stage", 32) || "saved").toLowerCase();
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var parsed = parseJobCards(res, start, count, stage);
      parsed.stage = stage;
      return parsed;
    }
  });

  register("jobs.recommended", {
    buildRequest: function (params, ctx) {
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl +
          "/voyager/api/voyagerJobsDashJobCards?decorationId=" + DECORATION_ID +
          "&count=" + count +
          "&q=jobSearch&query=(origin:JOBS_HOME_JYMBII)&start=" + start,
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return parseJobCards(res, start, count, "");
    }
  });

  register("jobs.detail", {
    buildRequest: function (params, ctx) {
      var id = lib.reqNumericID(params, "id");
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/jobs/jobPostings/" + id,
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var id = lib.reqNumericID(params, "id");
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var data = payload.data || payload;
      if (!data || typeof data !== "object") {
        throw new Error("not_found: job '" + id + "' not found");
      }

      var companyName = "";
      var companyDetails = data.companyDetails || {};
      var companyRef = companyDetails["*company"] ||
        (companyDetails["com.linkedin.voyager.jobs.JobPostingCompany"] &&
          companyDetails["com.linkedin.voyager.jobs.JobPostingCompany"]["*company"]);
      if (companyRef) {
        var co = lib.resolveRef(companyRef, byUrn);
        if (co) {
          companyName = lib.textOf(co.name);
        }
      }
      if (!companyName && companyDetails["com.linkedin.voyager.jobs.JobPostingCompanyName"]) {
        companyName = lib.textOf(companyDetails["com.linkedin.voyager.jobs.JobPostingCompanyName"].companyName);
      }

      return {
        id: id,
        urn: typeof data.entityUrn === "string" ? data.entityUrn : "urn:li:fsd_jobPosting:" + id,
        title: lib.textOf(data.title),
        company: companyName,
        location: lib.textOf(data.formattedLocation),
        description: lib.textOf(data.description),
        work_remote_allowed: data.workRemoteAllowed === true,
        listed_at: typeof data.listedAt === "number" ? data.listedAt : null,
        expire_at: typeof data.expireAt === "number" ? data.expireAt : null,
        applies: typeof data.applies === "number" ? data.applies : null,
        views: typeof data.views === "number" ? data.views : null,
        url: "https://www.linkedin.com/jobs/view/" + id + "/"
      };
    }
  });

  function registerTypeahead(opName, hitType) {
    register(opName, {
      buildRequest: function (params, ctx) {
        var q = lib.reqString(params, "q", 120);
        return {
          method: "GET",
          url: ctx.baseUrl + "/voyager/api/typeahead/hitsV2",
          query: {
            keywords: q,
            origin: "OTHER",
            q: "type",
            type: hitType
          },
          headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
        };
      },

      parseResponse: function (res, params) {
        lib.assertStatus(res);
        var q = lib.reqString(params, "q", 120);
        var payload = lib.parseJSON(res.body);
        var byUrn = lib.indexIncluded(payload);
        var elements = lib.extractElements(payload, byUrn);
        var items = [];
        for (var i = 0; i < elements.length; i++) {
          var hit = elements[i];
          if (!hit || typeof hit !== "object") {
            continue;
          }
          var urn = hit.targetUrn || hit.entityUrn || (hit.hitInfo && hit.hitInfo.id) || "";
          items.push({
            id: lib.urnID(urn),
            urn: urn,
            text: lib.textOf(hit.text),
            subtext: lib.textOf(hit.subtext)
          });
        }
        return {
          query: q,
          items: items,
          count: items.length
        };
      }
    });
  }

  registerTypeahead("jobs.locations", "GEO");
  registerTypeahead("jobs.companies", "COMPANY");

  register("jobs.preferences", {
    buildRequest: function (params, ctx) {
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/graphql?includeWebMetadata=true&variables=()&queryId=" + PREFS_QUERY_ID,
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res) {
      lib.assertStatus(res);
      var payload = lib.parseJSON(res.body);
      return {
        data: payload.data || payload,
        included_count: Array.isArray(payload.included) ? payload.included.length : 0
      };
    }
  });

  register("jobs.save", {
    buildRequest: function (params, ctx) {
      var id = lib.reqNumericID(params, "id");
      var saveUrn = "urn:li:fsd_saveState:(SAVE,urn:li:fsd_jobPosting:" + id + ")";
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/voyagerFeedDashSaveStates/" + encodeRestli(saveUrn),
        query: {},
        headers: headers,
        body: JSON.stringify({ saved: true })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var id = lib.reqNumericID(params, "id");
      return { id: id, saved: true };
    }
  });

  register("jobs.unsave", {
    buildRequest: function (params, ctx) {
      var id = lib.reqNumericID(params, "id");
      var saveUrn = "urn:li:fsd_saveState:(SAVE,urn:li:fsd_jobPosting:" + id + ")";
      return {
        method: "DELETE",
        url: ctx.baseUrl + "/voyager/api/voyagerFeedDashSaveStates/" + encodeRestli(saveUrn),
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var id = lib.reqNumericID(params, "id");
      return { id: id, saved: false };
    }
  });
})();
