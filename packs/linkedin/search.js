(function () {
  "use strict";

  var SEARCH_TARGETS = [
    { op: "search.people", category: "people", path: "people", supportsPeopleFilters: true },
    { op: "search.companies", category: "companies", path: "companies", supportsPeopleFilters: false },
    { op: "search.posts", category: "posts", path: "content", supportsPeopleFilters: false },
    { op: "search.schools", category: "schools", path: "schools", supportsPeopleFilters: false },
    { op: "search.groups", category: "groups", path: "groups", supportsPeopleFilters: false },
    { op: "search.events", category: "events", path: "events", supportsPeopleFilters: false },
    { op: "search.all", category: "all", path: "all", supportsPeopleFilters: false }
  ];

  var SSR_HTML_HEADERS = {
    "accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
  };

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

  function extractJSONSearchItems(payload, byUrn) {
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

  function extractParagraphs(html) {
    var out = [];
    var re = /<p\b[^>]*>([\s\S]*?)<\/p>/gi;
    var m;
    while ((m = re.exec(html)) !== null) {
      var text = lib.cleanText(lib.stripTags(m[1]));
      if (text) {
        out.push(text);
      }
    }
    return out;
  }

  function primaryEntityLink(html) {
    var re = /<a\b[^>]*href="([^"]+)"[^>]*>([\s\S]*?)<\/a>/gi;
    var m;
    while ((m = re.exec(html)) !== null) {
      var href = lib.decodeHTML(m[1]).split("?")[0];
      if (/\/(in|company|school|groups|events|feed\/update|posts|jobs\/view)\//i.test(href)) {
        return { url: href, text: lib.cleanText(lib.stripTags(m[2])) };
      }
    }
    return null;
  }

  function idFromURL(url) {
    var m = /\/(in|company|school|groups|events|jobs\/view)\/([^\/?#]+)/i.exec(url || "");
    return m ? m[2] : "";
  }

  function parseSSRSearchHTML(html, count) {
    var marker = 'role="listitem"';
    var parts = String(html || "").split(marker);
    var items = [];
    var seen = {};
    for (var i = 1; i < parts.length && items.length < count; i++) {
      var chunk = parts[i].slice(0, 8000);
      var link = primaryEntityLink(chunk);
      if (!link || !link.url) {
        continue;
      }
      if (seen[link.url]) {
        continue;
      }
      var paragraphs = extractParagraphs(chunk);
      var title = link.text;
      if (!title && paragraphs.length > 0) {
        title = paragraphs[0].replace(/\s*[•·]\s*\d+[ºªa-z]*\+?$/i, "").trim();
      }
      if (!title) {
        var figMatch = /aria-label="([^"]+)"/i.exec(chunk);
        if (figMatch) {
          title = lib.cleanText(lib.decodeHTML(figMatch[1]));
        }
      }
      if (!title) {
        continue;
      }
      var subtitle = "";
      var secondarySubtitle = "";
      var summary = "";
      for (var p = 0; p < paragraphs.length; p++) {
        var line = paragraphs[p];
        if (line === title || line.indexOf(title + " •") === 0 || line.indexOf(title + " ·") === 0) {
          continue;
        }
        if (!subtitle) {
          subtitle = line;
        } else if (!secondarySubtitle) {
          secondarySubtitle = line;
        } else if (!summary) {
          summary = line;
        }
      }
      seen[link.url] = true;
      items.push({
        urn: "",
        id: idFromURL(link.url),
        title: title,
        subtitle: subtitle,
        secondary_subtitle: secondarySubtitle,
        summary: summary,
        url: link.url,
        image_url: ""
      });
    }
    return items;
  }

  function registerSearchOp(spec) {
    register(spec.op, {
      buildRequest: function (params, ctx) {
        var q = lib.reqString(params, "q", 240);
        var start = lib.optInt(params, "start", 0, 0, 1000);
        var count = lib.optInt(params, "count", 10, 1, 50);
        var page = Math.floor(start / count) + 1;

        var query = {
          keywords: q,
          origin: "GLOBAL_SEARCH_HEADER"
        };
        if (page > 1) {
          query.page = String(page);
        }
        if (spec.supportsPeopleFilters) {
          var companyId = lib.optNumericID(params, "current_company_id");
          var geoId = lib.optNumericID(params, "geo_id");
          if (companyId !== null) {
            query.currentCompany = '["' + companyId + '"]';
          }
          if (geoId !== null) {
            query.geoUrn = '["' + geoId + '"]';
          }
        }

        return {
          method: "GET",
          url: ctx.baseUrl + "/search/results/" + spec.path + "/",
          query: query,
          headers: lib.cloneHeaders(SSR_HTML_HEADERS)
        };
      },

      parseResponse: function (res, params) {
        lib.assertStatus(res);
        var q = lib.reqString(params, "q", 240);
        var start = lib.optInt(params, "start", 0, 0, 1000);
        var count = lib.optInt(params, "count", 10, 1, 50);
        var body = typeof res.body === "string" ? res.body.trim() : "";

        if (body.length > 0 && body.charAt(0) === "{") {
          var payload = lib.parseJSON(body);
          var byUrn = lib.indexIncluded(payload);
          var jsonItems = extractJSONSearchItems(payload, byUrn);
          var paging = lib.pagingInfo(payload, start, count);
          return {
            query: q,
            category: spec.category,
            items: jsonItems,
            start: paging.start,
            count: jsonItems.length,
            total: paging.total
          };
        }

        var items = parseSSRSearchHTML(body, count);
        return {
          query: q,
          category: spec.category,
          items: items,
          start: start,
          count: items.length,
          total: null
        };
      }
    });
  }

  for (var i = 0; i < SEARCH_TARGETS.length; i++) {
    registerSearchOp(SEARCH_TARGETS[i]);
  }
})();
