(function () {
  "use strict";

  var STAGE_MAP = {
    saved: "SAVED",
    applied: "APPLIED",
    interview: "INTERVIEW",
    archived: "ARCHIVED"
  };

  register("jobs.tracker", {
    buildRequest: function (params, ctx) {
      var stageCode = lib.optEnum(params, "stage", STAGE_MAP, "SAVED");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl +
          "/voyager/api/voyagerJobsDashJobCards?q=myJobs&jobState=" +
          stageCode +
          "&count=" +
          count +
          "&start=" +
          start,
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
        var job = lib.normalizeJobCard(el, byUrn);
        if (job) {
          job.stage = stage;
          if (el && typeof el.savedAt === "number") {
            job.updated_at = el.savedAt;
          } else if (el && typeof el.appliedAt === "number") {
            job.updated_at = el.appliedAt;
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
