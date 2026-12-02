(function () {
  "use strict";

  function findProfileEntity(payload, byUrn) {
    var elements = lib.extractElements(payload, byUrn);
    for (var i = 0; i < elements.length; i++) {
      var el = elements[i];
      if (el && typeof el === "object" && (el.publicIdentifier || el.firstName || el.lastName)) {
        return el;
      }
    }
    if (Array.isArray(payload.included)) {
      for (var j = 0; j < payload.included.length; j++) {
        var inc = payload.included[j];
        if (inc && inc.$type === "com.linkedin.voyager.dash.identity.profile.Profile") {
          return inc;
        }
      }
    }
    return null;
  }

  function extractLocation(profile, byUrn) {
    if (profile.geoLocation) {
      var geoRef = profile.geoLocation["*geo"] ? lib.resolveRef(profile.geoLocation["*geo"], byUrn) : profile.geoLocation.geo;
      if (geoRef) {
        var name = lib.textOf(geoRef.defaultLocalizedName) || lib.textOf(geoRef.defaultLocalizedNameWithoutCountryName);
        if (name) {
          return name;
        }
      }
    }
    return lib.textOf(profile.locationName) || lib.textOf(profile.geoLocationName) || "";
  }

  function extractCollection(payload, typeName, mapper) {
    if (!Array.isArray(payload.included)) {
      return [];
    }
    var out = [];
    for (var i = 0; i < payload.included.length; i++) {
      var inc = payload.included[i];
      if (inc && inc.$type === typeName) {
        out.push(mapper(inc));
      }
    }
    return out;
  }

  register("profile.get", {
    buildRequest: function (params, ctx) {
      var slug = lib.reqSlug(params, "slug");
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/identity/dash/profiles",
        query: {
          q: "memberIdentity",
          memberIdentity: slug,
          decorationId: "com.linkedin.voyager.dash.deco.identity.profile.FullProfileWithEntities-93"
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var slug = lib.reqSlug(params, "slug");
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var profile = findProfileEntity(payload, byUrn);

      if (!profile) {
        throw new Error("not_found: profile '" + slug + "' not found");
      }

      var firstName = lib.textOf(profile.firstName);
      var lastName = lib.textOf(profile.lastName);
      var publicId = typeof profile.publicIdentifier === "string" && profile.publicIdentifier ? profile.publicIdentifier : slug;
      var urn = typeof profile.entityUrn === "string" ? profile.entityUrn : "";
      var industry = "";
      if (profile["*industry"]) {
        var indObj = lib.resolveRef(profile["*industry"], byUrn);
        if (indObj) {
          industry = lib.textOf(indObj.name);
        }
      } else if (profile.industryName) {
        industry = lib.textOf(profile.industryName);
      }

      var positions = extractCollection(payload, "com.linkedin.voyager.dash.identity.profile.Position", function (p) {
        return {
          title: lib.textOf(p.title),
          company: lib.textOf(p.companyName),
          location: lib.textOf(p.locationName),
          description: lib.textOf(p.description),
          date_range: p.dateRange || null
        };
      });

      var educations = extractCollection(payload, "com.linkedin.voyager.dash.identity.profile.Education", function (ed) {
        return {
          school: lib.textOf(ed.schoolName),
          degree: lib.textOf(ed.degreeName),
          field_of_study: lib.textOf(ed.fieldOfStudy),
          date_range: ed.dateRange || null
        };
      });

      var skills = extractCollection(payload, "com.linkedin.voyager.dash.identity.profile.Skill", function (sk) {
        return lib.textOf(sk.name);
      });

      return {
        urn: urn,
        slug: publicId,
        first_name: firstName,
        last_name: lastName,
        full_name: (firstName + " " + lastName).trim(),
        headline: lib.textOf(profile.headline),
        summary: lib.textOf(profile.summary),
        location: extractLocation(profile, byUrn),
        industry: industry,
        profile_url: "https://www.linkedin.com/in/" + publicId + "/",
        avatar_url: lib.imageURL(profile.profilePicture && profile.profilePicture.displayImageReference),
        positions: positions,
        educations: educations,
        skills: skills
      };
    }
  });

  register("profile.contact", {
    buildRequest: function (params, ctx) {
      var slug = lib.reqSlug(params, "slug");
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/graphql?includeWebMetadata=true" +
          "&variables=(memberIdentity:" + encodeURIComponent(slug) + ")" +
          "&queryId=voyagerIdentityDashProfiles.b5c27c04968c409fc0ed3546575b9b7a",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var slug = lib.reqSlug(params, "slug");
      var payload = lib.parseJSON(res.body);
      var data = payload.data || payload;
      if (Array.isArray(payload.included)) {
        for (var n = 0; n < payload.included.length; n++) {
          var inc = payload.included[n];
          if (inc && typeof inc === "object" &&
              (inc.emailAddress || inc.phoneNumbers || inc.websites || inc.twitterHandles)) {
            data = inc;
            break;
          }
        }
      }
      if (!data || typeof data !== "object") {
        throw new Error("not_found: contact info not found for '" + slug + "'");
      }

      var phones = [];
      if (Array.isArray(data.phoneNumbers)) {
        for (var i = 0; i < data.phoneNumbers.length; i++) {
          var ph = data.phoneNumbers[i];
          if (ph && ph.number) {
            phones.push({ number: String(ph.number), type: ph.type || "" });
          }
        }
      }

      var websites = [];
      if (Array.isArray(data.websites)) {
        for (var j = 0; j < data.websites.length; j++) {
          var w = data.websites[j];
          if (w && w.url) {
            websites.push({
              url: String(w.url),
              category: (w.type && w.type.category) || (typeof w.type === "string" ? w.type : "")
            });
          }
        }
      }

      var twitters = [];
      if (Array.isArray(data.twitterHandles)) {
        for (var k = 0; k < data.twitterHandles.length; k++) {
          var tw = data.twitterHandles[k];
          if (tw && tw.name) {
            twitters.push(String(tw.name));
          }
        }
      }

      return {
        slug: slug,
        email: typeof data.emailAddress === "string" ? data.emailAddress : "",
        phones: phones,
        websites: websites,
        twitter_handles: twitters,
        address: typeof data.address === "string" ? data.address : "",
        birth_date: data.birthDateOn || null,
        connected_at: typeof data.connectedAt === "number" ? data.connectedAt : null
      };
    }
  });

  register("profile.posts", {
    buildRequest: function (params, ctx) {
      var slug = lib.reqSlug(params, "slug");
      var count = lib.optInt(params, "count", 10, 1, 30);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/identity/profileUpdatesV2",
        query: {
          q: "memberShareFeed",
          moduleKey: "member-shares:phone",
          profileId: slug,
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
})();
