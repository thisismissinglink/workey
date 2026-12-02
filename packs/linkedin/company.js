(function () {
  "use strict";

  function findOrgEntity(payload, byUrn) {
    var elements = lib.extractElements(payload, byUrn);
    for (var i = 0; i < elements.length; i++) {
      var el = elements[i];
      if (el && typeof el === "object" && (el.name || el.universalName)) {
        return el;
      }
    }
    if (Array.isArray(payload.included)) {
      for (var j = 0; j < payload.included.length; j++) {
        var inc = payload.included[j];
        if (inc && (inc.$type === "com.linkedin.voyager.organization.Company" || inc.$type === "com.linkedin.voyager.organization.School")) {
          return inc;
        }
      }
    }
    return null;
  }

  function formatAddress(addr) {
    if (!addr || typeof addr !== "object") {
      return null;
    }
    return {
      city: typeof addr.city === "string" ? addr.city : "",
      state: typeof addr.geographicArea === "string" ? addr.geographicArea : "",
      country: typeof addr.country === "string" ? addr.country : "",
      line1: typeof addr.line1 === "string" ? addr.line1 : "",
      postal_code: typeof addr.postalCode === "string" ? addr.postalCode : ""
    };
  }

  function registerOrgOp(opName, kind) {
    register(opName, {
      buildRequest: function (params, ctx) {
        var slug = lib.reqSlug(params, "slug");
        return {
          method: "GET",
          url: ctx.baseUrl + "/voyager/api/organization/companies",
          query: {
            q: "universalName",
            universalName: slug,
            decorationId: "com.linkedin.voyager.deco.organization.web.WebFullCompanyMain-12"
          },
          headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
        };
      },

      parseResponse: function (res, params) {
        lib.assertStatus(res);
        var slug = lib.reqSlug(params, "slug");
        var payload = lib.parseJSON(res.body);
        var byUrn = lib.indexIncluded(payload);
        var org = findOrgEntity(payload, byUrn);
        if (!org) {
          throw new Error("not_found: " + kind + " '" + slug + "' not found");
        }

        var urn = typeof org.entityUrn === "string" ? org.entityUrn : "";
        var id = lib.urnID(urn);
        var universalName = typeof org.universalName === "string" && org.universalName ? org.universalName : slug;

        var industries = [];
        if (Array.isArray(org.companyIndustries)) {
          for (var i = 0; i < org.companyIndustries.length; i++) {
            var ind = lib.resolveRef(org.companyIndustries[i], byUrn);
            if (ind && (ind.localizedName || ind.name)) {
              industries.push(lib.textOf(ind.localizedName || ind.name));
            }
          }
        }

        var followingInfo = org.followingInfo ? lib.resolveRef(org.followingInfo, byUrn) : null;
        if (!followingInfo && org["*followingInfo"]) {
          followingInfo = lib.resolveRef(org["*followingInfo"], byUrn);
        }
        var followersCount = followingInfo && typeof followingInfo.followerCount === "number" ? followingInfo.followerCount : null;

        var pathPrefix = kind === "school" ? "/school/" : "/company/";

        return {
          id: id,
          urn: urn,
          slug: universalName,
          name: lib.textOf(org.name),
          tagline: lib.textOf(org.tagline),
          description: lib.textOf(org.description),
          website: typeof org.companyPageUrl === "string" ? org.companyPageUrl : (typeof org.websiteUrl === "string" ? org.websiteUrl : ""),
          industries: industries,
          staff_count: typeof org.staffCount === "number" ? org.staffCount : null,
          staff_range: org.staffCountRange || null,
          followers_count: followersCount,
          headquarters: formatAddress(org.headquarter),
          founded_year: org.foundedOn && typeof org.foundedOn.year === "number" ? org.foundedOn.year : null,
          specialities: Array.isArray(org.specialities) ? org.specialities : [],
          url: "https://www.linkedin.com" + pathPrefix + universalName + "/",
          logo_url: lib.imageURL(org.logo && org.logo.image)
        };
      }
    });
  }

  registerOrgOp("company.get", "company");
  registerOrgOp("school.get", "school");

  register("company.jobs", {
    buildRequest: function (params, ctx) {
      var companyId = lib.reqNumericID(params, "company_id");
      var count = lib.optInt(params, "count", 25, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl +
          "/voyager/api/voyagerJobsDashJobCards?decorationId=com.linkedin.voyager.dash.deco.jobs.search.JobSearchCardsCollection-220" +
          "&q=jobSearch&query=(origin:COMPANY_PAGE_JOBS_CLUSTER_EXPANSION,selectedFilters:(company:List(" +
          companyId + ")),spellCorrectionEnabled:true)&count=" + count + "&start=" + start,
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var companyId = lib.reqNumericID(params, "company_id");
      var count = lib.optInt(params, "count", 25, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var el = elements[i];
        var cardRef = el && el.jobCardUnion && (el.jobCardUnion["*jobPostingCard"] || el.jobCardUnion.jobPostingCard);
        var job = lib.normalizeJobCard(cardRef ? lib.resolveRef(cardRef, byUrn) : el, byUrn);
        if (job) {
          items.push(job);
        }
      }
      var paging = lib.pagingInfo(payload, start, count);

      return {
        company_id: companyId,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("company.people", {
    buildRequest: function (params, ctx) {
      var companyId = lib.reqNumericID(params, "company_id");
      var start = lib.optInt(params, "start", 0, 0, 1000);
      lib.optInt(params, "count", 10, 1, 50);
      var q = lib.optString(params, "q", 120);
      var kwPart = q ? "keywords:" + encodeURIComponent(q.replace(/([():,\\])/g, "\\$1")) + "," : "";
      var variables = "(start:" + start + ",origin:FACETED_SEARCH,query:(" + kwPart +
        "flagshipSearchIntent:SEARCH_SRP,queryParameters:List((key:currentCompany,value:List(" +
        companyId + ")),(key:resultType,value:List(PEOPLE))),includeFiltersInResponse:false))";
      return {
        method: "GET",
        url: ctx.baseUrl +
          "/voyager/api/graphql?variables=" + variables +
          "&queryId=voyagerSearchDashClusters.52fec77d08aa4598c8a056ca6bce6c11",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var companyId = lib.reqNumericID(params, "company_id");
      var count = lib.optInt(params, "count", 10, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var items = [];
      if (Array.isArray(payload.included)) {
        for (var i = 0; i < payload.included.length && items.length < count; i++) {
          var inc = payload.included[i];
          if (inc && typeof inc === "object" &&
              (inc.$type === "com.linkedin.voyager.dash.search.EntityResultViewModel" || (inc.title && inc.navigationUrl))) {
            items.push({
              urn: inc.trackingUrn || inc.entityUrn || "",
              title: lib.textOf(inc.title),
              subtitle: lib.textOf(inc.primarySubtitle),
              location: lib.textOf(inc.secondarySubtitle),
              url: typeof inc.navigationUrl === "string" ? inc.navigationUrl : ""
            });
          }
        }
      }
      var paging = lib.pagingInfo(payload, start, count);
      return {
        company_id: companyId,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("company.posts", {
    buildRequest: function (params, ctx) {
      var slug = lib.reqSlug(params, "slug");
      var count = lib.optInt(params, "count", 10, 1, 30);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/feed/updatesV2",
        query: {
          q: "companyFeedByUniversalName",
          companyUniversalName: slug,
          moduleKey: "ORGANIZATION_MEMBER_FEED_DESKTOP",
          count: String(count),
          start: String(start)
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var slug = lib.reqSlug(params, "slug");
      var count = lib.optInt(params, "count", 10, 1, 30);
      var start = lib.optInt(params, "start", 0, 0, 1000);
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
        slug: slug,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  function registerCompanyFollow(opName, following) {
    register(opName, {
      buildRequest: function (params, ctx) {
        var companyId = lib.reqNumericID(params, "company_id");
        var followUrn = "urn:li:fs_followingInfo:urn:li:company:" + companyId;
        var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
        headers["content-type"] = "application/json";
        return {
          method: "POST",
          url: ctx.baseUrl + "/voyager/api/feed/follows/" + encodeURIComponent(followUrn),
          query: {},
          headers: headers,
          body: JSON.stringify({ patch: { $set: { following: following } } })
        };
      },

      parseResponse: function (res, params) {
        lib.assertStatus(res);
        var companyId = lib.reqNumericID(params, "company_id");
        return { company_id: companyId, following: following };
      }
    });
  }

  registerCompanyFollow("company.follow", true);
  registerCompanyFollow("company.unfollow", false);
})();
