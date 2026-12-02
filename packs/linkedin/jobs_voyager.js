(function () {
  "use strict";

  var STAGE_MAP = {
    saved: "SAVED",
    applied: "APPLIED",
    interview: "INTERVIEW",
    archived: "ARCHIVED"
  };

  var DECORATION_ID = "com.linkedin.voyager.dash.deco.jobs.search.JobSearchCardsCollection-220";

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
      lib.assertStatus(res);
      var stage = (lib.optString(params, "stage", 32) || "saved").toLowerCase();
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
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
          job.stage = stage;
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
        stage: stage,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });
})();
