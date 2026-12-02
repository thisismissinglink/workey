(function () {
  "use strict";

  var SORT_MAP = {
    top: "RELEVANCE",
    recent: "REV_CHRON"
  };

  function normalizeComment(raw, byUrn) {
    var c = lib.resolveRef(raw, byUrn);
    if (!c || typeof c !== "object") {
      return null;
    }
    var commenter = c.commenter ? lib.resolveRef(c.commenter, byUrn) : null;
    var author = null;
    if (commenter) {
      if (commenter["*miniProfile"] || commenter.miniProfile) {
        author = lib.miniProfileSummary(commenter["*miniProfile"] || commenter.miniProfile, byUrn);
      } else {
        author = {
          name: lib.textOf(commenter.name) || lib.textOf(commenter.title),
          headline: lib.textOf(commenter.subtitle)
        };
      }
    }

    var text = (c.commentV2 && lib.textOf(c.commentV2.text)) || lib.textOf(c.comment) || lib.textOf(c.message) || "";
    var socialDetail = c["*socialDetail"] ? lib.resolveRef(c["*socialDetail"], byUrn) : c.socialDetail;
    var counts = socialDetail && socialDetail.totalSocialActivityCounts ? lib.resolveRef(socialDetail.totalSocialActivityCounts, byUrn) : null;
    if (!counts && socialDetail && socialDetail["*totalSocialActivityCounts"]) {
      counts = lib.resolveRef(socialDetail["*totalSocialActivityCounts"], byUrn);
    }

    return {
      urn: c.entityUrn || c.urn || "",
      author: author,
      text: text,
      created_at: typeof c.createdAt === "number" ? c.createdAt : null,
      likes_count: counts && typeof counts.numLikes === "number" ? counts.numLikes : (typeof c.numLikes === "number" ? c.numLikes : 0)
    };
  }

  register("feed.list", {
    buildRequest: function (params, ctx) {
      var count = lib.optInt(params, "count", 20, 1, 30);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var sortOrder = lib.optEnum(params, "sort", SORT_MAP, "RELEVANCE");
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/feed/updatesV2",
        query: {
          q: "feed",
          sortOrder: sortOrder,
          count: String(count),
          start: String(start)
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var count = lib.optInt(params, "count", 20, 1, 30);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var sort = lib.optString(params, "sort", 32) || "top";
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var post = lib.normalizePost(elements[i], byUrn);
        if (post) {
          items.push(post);
        }
      }
      var paging = lib.pagingInfo(payload, start, count);

      return {
        sort: sort.toLowerCase(),
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("post.get", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/feed/updates/" + encodeURIComponent(urn),
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);

      var candidate = payload.data || payload;
      if (candidate && candidate["*elements"] && Array.isArray(candidate["*elements"]) && candidate["*elements"].length > 0) {
        candidate = lib.resolveRef(candidate["*elements"][0], byUrn);
      } else if (Array.isArray(payload.elements) && payload.elements.length > 0) {
        candidate = lib.resolveRef(payload.elements[0], byUrn);
      } else if (candidate && !candidate.urn && !candidate.entityUrn && !candidate.commentary && !candidate.actor) {
        candidate = byUrn[urn] || null;
      }

      var post = lib.normalizePost(candidate, byUrn);
      if (!post || (!post.urn && !post.text && !post.author.name)) {
        throw new Error("not_found: post '" + urn + "' not found");
      }
      if (!post.urn) {
        post.urn = urn;
        post.id = lib.urnID(urn);
        post.url = "https://www.linkedin.com/feed/update/" + urn + "/";
      }
      return post;
    }
  });

  register("post.comments", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/feed/comments",
        query: {
          q: "comments",
          updateId: urn,
          count: String(count),
          start: String(start)
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var comment = normalizeComment(elements[i], byUrn);
        if (comment) {
          items.push(comment);
        }
      }
      var paging = lib.pagingInfo(payload, start, count);

      return {
        post_id: lib.urnID(urn),
        urn: urn,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  var REACTION_TYPES = {
    like: "LIKE",
    praise: "PRAISE",
    celebrate: "PRAISE",
    empathy: "EMPATHY",
    love: "EMPATHY",
    interest: "INTEREST",
    insightful: "INTEREST",
    appreciation: "APPRECIATION",
    support: "APPRECIATION",
    entertainment: "ENTERTAINMENT",
    funny: "ENTERTAINMENT"
  };

  register("post.reactions", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/voyagerSocialDashReactions",
        query: {
          q: "reactionType",
          threadUrn: urn,
          count: String(count),
          start: String(start)
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);
      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var r = elements[i];
        if (!r || typeof r !== "object") {
          continue;
        }
        var actor = r.reactorLockup ? {
          name: lib.textOf(r.reactorLockup.title),
          headline: lib.textOf(r.reactorLockup.subtitle),
          url: typeof r.reactorLockup.navigationUrl === "string" ? r.reactorLockup.navigationUrl : ""
        } : null;
        items.push({
          urn: r.entityUrn || "",
          reaction_type: typeof r.reactionType === "string" ? r.reactionType : "",
          actor: actor
        });
      }
      var paging = lib.pagingInfo(payload, start, count);
      return {
        post_id: lib.urnID(urn),
        urn: urn,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("post.create", {
    buildRequest: function (params, ctx) {
      var text = lib.reqString(params, "text", 3000);
      var visibility = lib.optEnum(params, "visibility", {
        anyone: "ANYONE",
        connections: "CONNECTIONS_ONLY"
      }, "ANYONE");
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/contentcreation/normShares",
        query: {},
        headers: headers,
        body: JSON.stringify({
          visibleToConnectionsOnly: visibility === "CONNECTIONS_ONLY",
          externalAudienceProviders: [],
          commentaryV2: { text: text, attributes: [] },
          origin: "FEED",
          allowedCommentersScope: "ALL",
          postState: "PUBLISHED"
        })
      };
    },

    parseResponse: function (res) {
      lib.assertStatus(res);
      var payload = res.body ? lib.parseJSON(res.body) : {};
      var data = payload.data || payload;
      var urn = (data && (data.urn || data.entityUrn || data.value)) || "";
      return {
        created: true,
        urn: typeof urn === "string" ? urn : "",
        id: typeof urn === "string" ? lib.urnID(urn) : ""
      };
    }
  });

  register("post.delete", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      return {
        method: "DELETE",
        url: ctx.baseUrl + "/voyager/api/contentcreation/normShares/" + encodeURIComponent(urn),
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      return { deleted: true, urn: urn, id: lib.urnID(urn) };
    }
  });

  register("post.react", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      var reactionType = lib.optEnum(params, "type", REACTION_TYPES, "LIKE");
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/voyagerSocialDashReactions?threadUrn=" + encodeURIComponent(urn),
        query: {},
        headers: headers,
        body: JSON.stringify({ reactionType: reactionType })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      var reactionType = lib.optEnum(params, "type", REACTION_TYPES, "LIKE");
      return { reacted: true, urn: urn, type: reactionType };
    }
  });

  register("post.unreact", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      return {
        method: "DELETE",
        url: ctx.baseUrl + "/voyager/api/voyagerSocialDashReactions/" + encodeURIComponent(urn),
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      return { reacted: false, urn: urn };
    }
  });

  register("post.comment", {
    buildRequest: function (params, ctx) {
      var urn = lib.extractActivityURN(params, "id");
      var text = lib.reqString(params, "text", 1250);
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/feed/comments",
        query: {},
        headers: headers,
        body: JSON.stringify({
          threadId: urn,
          commentV2: { text: text, attributes: [] }
        })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.extractActivityURN(params, "id");
      var payload = res.body ? lib.parseJSON(res.body) : {};
      var data = payload.data || payload;
      return {
        created: true,
        post_urn: urn,
        comment_urn: (data && typeof data.urn === "string") ? data.urn : ""
      };
    }
  });
})();
