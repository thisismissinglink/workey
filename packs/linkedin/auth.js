(function () {
  "use strict";

  function buildAuthRequest(params, ctx) {
    return {
      method: "GET",
      url: ctx.baseUrl + "/voyager/api/me",
      headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
    };
  }

  function extractMe(res) {
    lib.assertStatus(res);
    var payload = lib.parseJSON(res.body);
    var byUrn = lib.indexIncluded(payload);
    var data = payload.data || payload;

    var mp = null;
    if (data && data["*miniProfile"]) {
      mp = lib.resolveRef(data["*miniProfile"], byUrn);
    } else if (data && data.miniProfile) {
      mp = data.miniProfile;
    } else if (payload.miniProfile) {
      mp = payload.miniProfile;
    }

    if (!mp && Array.isArray(payload.included)) {
      for (var i = 0; i < payload.included.length; i++) {
        var inc = payload.included[i];
        if (inc && (inc.$type === "com.linkedin.voyager.identity.shared.MiniProfile" || typeof inc.publicIdentifier === "string")) {
          mp = inc;
          break;
        }
      }
    }

    var summary = mp ? lib.miniProfileSummary(mp, byUrn) : null;
    var plainId = (data && data.plainId !== undefined) ? String(data.plainId) : (payload.plainId !== undefined ? String(payload.plainId) : "");
    var memberId = (summary && summary.member_id) || plainId;
    var slug = (summary && summary.public_identifier) || "";

    if (!memberId && !slug) {
      throw new Error("auth_required: active LinkedIn session not found");
    }

    var fsdProfileURN = "";
    var rawURN = mp && typeof mp.entityUrn === "string" ? mp.entityUrn : "";
    var urnMatch = /^urn:li:fs(?:d)?_(?:miniProfile|profile):(.+)$/.exec(rawURN);
    if (urnMatch) {
      fsdProfileURN = "urn:li:fsd_profile:" + urnMatch[1];
    }

    return {
      authenticated: true,
      member_id: memberId,
      fsd_profile_urn: fsdProfileURN,
      public_identifier: slug,
      first_name: summary ? summary.first_name : "",
      last_name: summary ? summary.last_name : "",
      full_name: summary ? summary.full_name : "",
      headline: summary ? summary.headline : "",
      profile_url: summary ? summary.profile_url : "",
      avatar_url: summary ? summary.avatar_url : ""
    };
  }

  register("auth.me", {
    buildRequest: buildAuthRequest,
    parseResponse: function (res) {
      return extractMe(res);
    }
  });

  register("auth.validate", {
    buildRequest: buildAuthRequest,
    parseResponse: function (res) {
      var me = extractMe(res);
      return {
        valid: true,
        authenticated: true,
        member_id: me.member_id,
        fsd_profile_urn: me.fsd_profile_urn,
        public_identifier: me.public_identifier,
        full_name: me.full_name
      };
    }
  });
})();
