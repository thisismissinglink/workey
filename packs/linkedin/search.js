(function () {
  "use strict";

  var SEARCH_QUERY_ID = "voyagerSearchDashClusters.52fec77d08aa4598c8a056ca6bce6c11";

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
    if (item.item) {
      var inner = item.item;
      if (inner.entityResult) {
        item = lib.resolveRef(inner.entityResult, byUrn);
      } else if (inner["*entityResult"]) {
        item = lib.resolveRef(inner["*entityResult"], byUrn);
      }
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
    var clusters = [];
    var gqlRoot = payload && payload.data && payload.data.data &&
      (payload.data.data.searchDashClustersByAll || payload.data.data.searchDashClustersByByAll);
    if (gqlRoot && Array.isArray(gqlRoot.elements)) {
      clusters = gqlRoot.elements;
    } else if (gqlRoot && Array.isArray(gqlRoot["*elements"])) {
      for (var r = 0; r < gqlRoot["*elements"].length; r++) {
        clusters.push(lib.resolveRef(gqlRoot["*elements"][r], byUrn));
      }
    } else {
      clusters = lib.extractElements(payload, byUrn);
    }

    var out = [];
    var seen = {};
    function pushNormalized(n) {
      if (!n) {
        return;
      }
      var key = n.urn || n.url || n.title;
      if (seen[key]) {
        return;
      }
      seen[key] = true;
      out.push(n);
    }

    for (var i = 0; i < clusters.length; i++) {
      var el = lib.resolveRef(clusters[i], byUrn);
      if (!el || typeof el !== "object") {
        continue;
      }
      if (Array.isArray(el.items)) {
        for (var j = 0; j < el.items.length; j++) {
          pushNormalized(normalizeEntityResult(el.items[j], byUrn));
        }
      } else {
        pushNormalized(normalizeEntityResult(el, byUrn));
      }
    }

    // Fallback: collect EntityResultViewModel entities directly from normalized included graph.
    if (out.length === 0 && Array.isArray(payload.included)) {
      for (var k = 0; k < payload.included.length; k++) {
        var inc = payload.included[k];
        if (inc && typeof inc === "object" &&
            (inc.$type === "com.linkedin.voyager.dash.search.EntityResultViewModel" ||
             (inc.title && inc.navigationUrl))) {
          pushNormalized(normalizeEntityResult(inc, byUrn));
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
        lib.optInt(params, "count", 10, 1, 50);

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

        var innerQuery = "(keywords:" + encodeRestliValue(q) + ",flagshipSearchIntent:SEARCH_SRP";
        if (queryParts.length > 0) {
          innerQuery += ",queryParameters:List(" + queryParts.join(",") + ")";
        }
        innerQuery += ",includeFiltersInResponse:false)";

        var variables = "(start:" + start + ",origin:GLOBAL_SEARCH_HEADER,query:" + innerQuery + ")";

        return {
          method: "GET",
          url: ctx.baseUrl +
            "/voyager/api/graphql?variables=" + variables +
            "&queryId=" + SEARCH_QUERY_ID,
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
        if (items.length > count) {
          items = items.slice(0, count);
        }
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
