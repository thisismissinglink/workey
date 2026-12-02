(function () {
  "use strict";

  var SEARCH_TARGETS = [
    { op: "search.people", category: "people", resultType: "PEOPLE", supportsPeopleFilters: true },
    { op: "search.companies", category: "companies", resultType: "COMPANIES", supportsPeopleFilters: false },
    { op: "search.posts", category: "posts", resultType: "CONTENT", supportsPeopleFilters: false },
    { op: "search.schools", category: "schools", resultType: "SCHOOLS", supportsPeopleFilters: false },
    { op: "search.groups", category: "groups", resultType: "GROUPS", supportsPeopleFilters: false },
    { op: "search.events", category: "events", resultType: "EVENTS", supportsPeopleFilters: false },
    { op: "search.all", category: "all", resultType: "ALL", supportsPeopleFilters: false }
  ];

  function encodeRestliValue(str) {
    return encodeURIComponent(str.replace(/([():,\\])/g, "\\$1"));
  }

  function normalizeEntityResult(raw, byUrn) {
    var item = lib.resolveRef(raw, byUrn);
    if (!item || typeof item !== "object") {
      return null;
    }
    if (item.item && item.item.entityResult) {
      item = lib.resolveRef(item.item.entityResult, byUrn);
    } else if (item.item && item.item["*entityResult"]) {
      item = lib.resolveRef(item.item["*entityResult"], byUrn);
    } else if (item["*entityResult"]) {
      item = lib.resolveRef(item["*entityResult"], byUrn);
    }
    if (!item || typeof item !== "object") {
      return null;
    }

    var title = lib.textOf(item.title);
    var subtitle = lib.textOf(item.primarySubtitle);
    var secondarySubtitle = lib.textOf(item.secondarySubtitle);
    var summary = lib.textOf(item.summary);
    var url = typeof item.navigationUrl === "string" ? item.navigationUrl : "";
    var urn = item.trackingUrn || item.entityUrn || "";
    var imageUrl = lib.imageURL(item.image);

    if (!title && !url && !urn) {
      return null;
    }

    return {
      urn: urn,
      id: lib.urnID(urn),
      title: title,
      subtitle: subtitle,
      secondary_subtitle: secondarySubtitle,
      summary: summary,
      url: url,
      image_url: imageUrl
    };
  }

  function extractSearchItems(payload, byUrn) {
    var elements = lib.extractElements(payload, byUrn);
    var out = [];
    for (var i = 0; i < elements.length; i++) {
      var el = elements[i];
      if (!el || typeof el !== "object") {
        continue;
      }
      if (Array.isArray(el.items)) {
        for (var j = 0; j < el.items.length; j++) {
          var normalized = normalizeEntityResult(el.items[j], byUrn);
          if (normalized) {
            out.push(normalized);
          }
        }
      } else {
        var direct = normalizeEntityResult(el, byUrn);
        if (direct) {
          out.push(direct);
        }
      }
    }
    return out;
  }

  function registerSearchOp(spec) {
    register(spec.op, {
      buildRequest: function (params, ctx) {
        var q = lib.reqString(params, "q", 240);
        var start = lib.optInt(params, "start", 0, 0, 1000);
        var count = lib.optInt(params, "count", 10, 1, 50);

        var queryParts = [];
        if (spec.resultType !== "ALL") {
          queryParts.push("(key:resultType,value:List(" + spec.resultType + "))");
        }
        if (spec.supportsPeopleFilters) {
          var companyId = lib.optNumericID(params, "current_company_id");
          var geoId = lib.optNumericID(params, "geo_id");
          if (companyId !== null) {
            queryParts.push("(key:currentCompany,value:List(" + companyId + "))");
          }
          if (geoId !== null) {
            queryParts.push("(key:geoUrn,value:List(" + geoId + "))");
          }
        }

        var tupleQuery = "(keywords:" + encodeRestliValue(q) + ",flagshipSearchIntent:SEARCH_SRP";
        if (queryParts.length > 0) {
          tupleQuery += ",queryParameters:List(" + queryParts.join(",") + ")";
        }
        tupleQuery += ",includeFiltersInResponse:false)";

        return {
          method: "GET",
          url: ctx.baseUrl +
            "/voyager/api/search/dash/clusters?q=all&origin=GLOBAL_SEARCH_HEADER&start=" +
            start +
            "&count=" +
            count +
            "&query=" +
            tupleQuery,
          query: {},
          headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
        };
      },

      parseResponse: function (res, params) {
        lib.assertStatus(res);
        var q = lib.reqString(params, "q", 240);
        var start = lib.optInt(params, "start", 0, 0, 1000);
        var count = lib.optInt(params, "count", 10, 1, 50);
        var payload = lib.parseJSON(res.body);
        var byUrn = lib.indexIncluded(payload);
        var items = extractSearchItems(payload, byUrn);
        var paging = lib.pagingInfo(payload, start, count);

        return {
          query: q,
          category: spec.category,
          items: items,
          start: paging.start,
          count: items.length,
          total: paging.total
        };
      }
    });
  }

  for (var i = 0; i < SEARCH_TARGETS.length; i++) {
    registerSearchOp(SEARCH_TARGETS[i]);
  }
})();
