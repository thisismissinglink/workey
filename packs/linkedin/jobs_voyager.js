(function () {
  "use strict";

  var STAGE_MAP = {
    saved: "saved",
    applied: "applied",
    interview: "interview",
    archived: "archived"
  };

  var SSR_HTML_HEADERS = {
    "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
  };

  function parseSSRTrackerHTML(html, stage, count) {
    var re = /<a\b[^>]*href="(https?:\/\/www\.linkedin\.com\/jobs\/view\/(\d+)\/?[^"]*)"[^>]*>([\s\S]*?)<\/a>/gi;
    var items = [];
    var seen = {};
    var m;
    while ((m = re.exec(String(html || ""))) !== null && items.length < count) {
      var id = m[2];
      if (seen[id]) {
        continue;
      }
      var inner = m[3];
      var paragraphs = [];
      var pRe = /<p\b[^>]*>([\s\S]*?)<\/p>/gi;
      var pm;
      while ((pm = pRe.exec(inner)) !== null) {
        var text = lib.cleanText(lib.stripTags(pm[1]));
        if (text) {
          paragraphs.push(text);
        }
      }
      var title = paragraphs.length > 0 ? paragraphs[0] : lib.cleanText(lib.stripTags(inner));
      if (!title) {
        continue;
      }
      var company = "";
      var location = "";
      if (paragraphs.length > 1) {
        var parts = paragraphs[1].split(/\s*[·•]\s*/);
        company = parts[0] || "";
        location = parts.length > 1 ? parts.slice(1).join(" · ") : "";
      }
      var statusLabel = paragraphs.length > 2 ? paragraphs.slice(2).join(" ") : "";
      seen[id] = true;
      items.push({
        id: id,
        urn: "urn:li:fsd_jobPosting:" + id,
        title: title,
        company: company,
        location: location,
        stage: stage,
        status_label: statusLabel,
        url: "https://www.linkedin.com/jobs/view/" + id + "/",
        listed_at: null,
        updated_at: null
      });
    }
    return items;
  }

  register("jobs.tracker", {
    buildRequest: function (params, ctx) {
      var stage = lib.optEnum(params, "stage", STAGE_MAP, "saved");
      return {
        method: "GET",
        url: ctx.baseUrl + "/jobs-tracker/",
        query: {
          stage: stage
        },
        headers: lib.cloneHeaders(SSR_HTML_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var stage = lib.optEnum(params, "stage", STAGE_MAP, "saved");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var body = typeof res.body === "string" ? res.body.trim() : "";

      if (body.length > 0 && body.charAt(0) === "{") {
        var payload = lib.parseJSON(body);
        var byUrn = lib.indexIncluded(payload);
        var elements = lib.extractElements(payload, byUrn);

        var jsonItems = [];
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
            jsonItems.push(job);
          }
        }
        var paging = lib.pagingInfo(payload, start, count);

        return {
          stage: stage,
          items: jsonItems,
          start: paging.start,
          count: jsonItems.length,
          total: paging.total
        };
      }

      var items = parseSSRTrackerHTML(body, stage, count);
      return {
        stage: stage,
        items: items,
        start: start,
        count: items.length,
        total: null
      };
    }
  });
})();
