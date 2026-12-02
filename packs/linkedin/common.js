(function (root) {
  "use strict";

  var hasOwnProp = Object.prototype.hasOwnProperty;

  var HTML_ENTITIES = {
    amp: "&",
    lt: "<",
    gt: ">",
    quot: '"',
    apos: "'",
    nbsp: " ",
    ndash: "-",
    mdash: "--",
    hellip: "...",
    bull: "*",
    middot: "*",
    rsquo: "'",
    lsquo: "'",
    rdquo: '"',
    ldquo: '"',
    copy: "(c)",
    reg: "(R)",
    trade: "(TM)"
  };

  function hasOwn(obj, key) {
    return !!obj && typeof obj === "object" && hasOwnProp.call(obj, key);
  }

  function cloneHeaders(base) {
    var out = {};
    for (var k in base) {
      if (hasOwn(base, k)) {
        out[k] = base[k];
      }
    }
    return out;
  }

  function codePointToString(code) {
    if (isNaN(code) || code < 0 || code > 0x10ffff) {
      return "";
    }
    if (code <= 0xffff) {
      return String.fromCharCode(code);
    }
    var cp = code - 0x10000;
    return String.fromCharCode(0xd800 + (cp >> 10), 0xdc00 + (cp & 0x3ff));
  }

  function decodeHTML(str) {
    if (str === null || str === undefined) {
      return "";
    }
    return String(str).replace(/&(#x[0-9a-fA-F]+|#[0-9]+|[a-zA-Z][a-zA-Z0-9]+);/g, function (full, entity) {
      if (entity.charAt(0) === "#") {
        var code = entity.charAt(1).toLowerCase() === "x"
          ? parseInt(entity.slice(2), 16)
          : parseInt(entity.slice(1), 10);
        return codePointToString(code) || full;
      }
      var lower = entity.toLowerCase();
      if (hasOwn(HTML_ENTITIES, lower)) {
        return HTML_ENTITIES[lower];
      }
      return full;
    });
  }

  function stripTags(html) {
    if (html === null || html === undefined) {
      return "";
    }
    var s = String(html);
    s = s.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, " ");
    s = s.replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, " ");
    s = s.replace(/<br\s*\/?>/gi, "\n");
    s = s.replace(/<\/(p|div|li|h[1-6]|tr|section|article|ul|ol)>/gi, "\n");
    s = s.replace(/<li\b[^>]*>/gi, "- ");
    s = s.replace(/<\/?(p|div|h[1-6]|tr|td|th|section|article|ul|ol|hr)\b[^>]*>/gi, " ");
    s = s.replace(/<[^>]+>/g, "");
    return decodeHTML(s);
  }

  function cleanText(str) {
    if (str === null || str === undefined) {
      return "";
    }
    return decodeHTML(String(str))
      .replace(/[\s\u00a0]+/g, " ")
      .trim();
  }

  function cleanMultiline(str) {
    if (str === null || str === undefined) {
      return "";
    }
    var lines = String(str).replace(/\r\n?/g, "\n").split("\n");
    var out = [];
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i].replace(/[ \t\u00a0]+/g, " ").trim();
      if (line !== "") {
        out.push(line);
      }
    }
    return out.join("\n");
  }

  function headerLookup(headers, name) {
    if (!headers || typeof headers !== "object") {
      return "";
    }
    var target = String(name).toLowerCase();
    for (var k in headers) {
      if (hasOwn(headers, k) && String(k).toLowerCase() === target) {
        return String(headers[k] || "");
      }
    }
    return "";
  }

  function sanitizeRedirectPath(location) {
    if (!location) {
      return "";
    }
    var s = String(location).trim();
    var qIdx = s.indexOf("?");
    if (qIdx !== -1) {
      s = s.slice(0, qIdx);
    }
    var hIdx = s.indexOf("#");
    if (hIdx !== -1) {
      s = s.slice(0, hIdx);
    }
    var schemeMatch = s.match(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//);
    if (schemeMatch) {
      var slashIdx = s.indexOf("/", schemeMatch[0].length);
      return slashIdx !== -1 ? s.slice(slashIdx) : "/";
    }
    if (s.indexOf("//") === 0) {
      var protoRelSlash = s.indexOf("/", 2);
      return protoRelSlash !== -1 ? s.slice(protoRelSlash) : "/";
    }
    return s;
  }

  function assertStatus(res) {
    if (!res || typeof res.status !== "number") {
      throw new Error("contract_violation: response missing numeric status");
    }
    var status = res.status;
    if (status === 401 || status === 403) {
      throw new Error("auth_required: upstream returned HTTP " + status);
    }
    if (status === 429 || status === 999) {
      throw new Error("rate_limited: upstream returned HTTP " + status);
    }
    if (status === 404) {
      throw new Error("not_found: upstream returned HTTP 404");
    }
    if (status >= 300 && status < 400) {
      var rawLoc = headerLookup(res.headers, "location");
      var loc = rawLoc.toLowerCase();
      if (loc.indexOf("/login") !== -1 || loc.indexOf("/authwall") !== -1 || loc.indexOf("/checkpoint") !== -1) {
        throw new Error("auth_required: redirected to authentication wall");
      }
      var safePath = sanitizeRedirectPath(rawLoc);
      var suffix = safePath ? " -> " + safePath : "";
      throw new Error("contract_violation: unexpected redirect HTTP " + status + suffix);
    }
    if (status < 200 || status >= 300) {
      throw new Error("contract_violation: upstream returned HTTP " + status);
    }
    if (typeof res.body === "string") {
      var lowerBody = res.body.slice(0, 2048).toLowerCase();
      if (lowerBody.indexOf("<!doctype html") !== -1 || lowerBody.indexOf("<html") !== -1) {
        if (lowerBody.indexOf("/authwall") !== -1 || lowerBody.indexOf("session_password") !== -1) {
          throw new Error("auth_required: authentication wall returned");
        }
      }
    }
  }

  function parseJSON(body) {
    if (typeof body !== "string" || body.trim() === "") {
      throw new Error("contract_violation: empty JSON response body");
    }
    try {
      return JSON.parse(body);
    } catch (e) {
      throw new Error("contract_violation: invalid JSON response: " + (e && e.message ? e.message : String(e)));
    }
  }

  function indexIncluded(payload) {
    var byUrn = {};
    if (!payload || typeof payload !== "object") {
      return byUrn;
    }
    var inc = payload.included;
    if (!Array.isArray(inc)) {
      return byUrn;
    }
    for (var i = 0; i < inc.length; i++) {
      var item = inc[i];
      if (!item || typeof item !== "object") {
        continue;
      }
      if (typeof item.entityUrn === "string" && item.entityUrn !== "") {
        byUrn[item.entityUrn] = item;
      }
      if (typeof item.urn === "string" && item.urn !== "" && !byUrn[item.urn]) {
        byUrn[item.urn] = item;
      }
      if (typeof item.$id === "string" && item.$id !== "" && !byUrn[item.$id]) {
        byUrn[item.$id] = item;
      }
    }
    return byUrn;
  }

  function resolveRef(val, byUrn) {
    if (typeof val === "string" && byUrn && hasOwn(byUrn, val)) {
      return byUrn[val];
    }
    return val;
  }

  function extractElements(payload, byUrn) {
    if (!payload || typeof payload !== "object") {
      return [];
    }
    var raw = null;
    if (Array.isArray(payload.elements)) {
      raw = payload.elements;
    } else if (payload.data && Array.isArray(payload.data.elements)) {
      raw = payload.data.elements;
    } else if (payload.data && Array.isArray(payload.data["*elements"])) {
      raw = payload.data["*elements"];
    }
    if (!raw) {
      return [];
    }
    var out = [];
    for (var i = 0; i < raw.length; i++) {
      var resolved = resolveRef(raw[i], byUrn);
      if (resolved !== null && resolved !== undefined) {
        out.push(resolved);
      }
    }
    return out;
  }

  function pagingInfo(payload, fallbackStart, fallbackCount) {
    var p = null;
    if (payload && payload.paging) {
      p = payload.paging;
    } else if (payload && payload.data && payload.data.paging) {
      p = payload.data.paging;
    }
    return {
      start: p && typeof p.start === "number" ? p.start : fallbackStart,
      count: p && typeof p.count === "number" ? p.count : fallbackCount,
      total: p && typeof p.total === "number" ? p.total : null
    };
  }

  function textOf(val) {
    if (val === null || val === undefined) {
      return "";
    }
    if (typeof val === "string") {
      return val.trim();
    }
    if (typeof val === "object") {
      if (typeof val.text === "string") {
        return val.text.trim();
      }
      if (val.text && typeof val.text.text === "string") {
        return val.text.text.trim();
      }
      if (typeof val.value === "string") {
        return val.value.trim();
      }
    }
    return "";
  }

  function urnID(urn) {
    if (typeof urn !== "string" || urn === "") {
      return "";
    }
    var idx = urn.lastIndexOf(":");
    if (idx !== -1 && idx + 1 < urn.length) {
      return urn.slice(idx + 1);
    }
    return urn;
  }

  function imageURL(img) {
    if (!img || typeof img !== "object") {
      return "";
    }
    var vec = img.vectorImage || (img.attributes && img.attributes[0] && img.attributes[0].detailData && img.attributes[0].detailData.nonEntityProfilePicture && img.attributes[0].detailData.nonEntityProfilePicture.vectorImage) || img;
    if (vec && typeof vec.rootUrl === "string" && Array.isArray(vec.artifacts) && vec.artifacts.length > 0) {
      var best = vec.artifacts[vec.artifacts.length - 1];
      if (best && typeof best.fileIdentifyingUrlPathSegment === "string") {
        return vec.rootUrl + best.fileIdentifyingUrlPathSegment;
      }
    }
    if (typeof img.url === "string") {
      return img.url;
    }
    return "";
  }

  function miniProfileSummary(mp, byUrn) {
    var obj = resolveRef(mp, byUrn);
    if (!obj || typeof obj !== "object") {
      return null;
    }
    var firstName = textOf(obj.firstName);
    var lastName = textOf(obj.lastName);
    var fullName = textOf(obj.fullName) || textOf(obj.name) || (firstName + " " + lastName).trim();
    var slug = typeof obj.publicIdentifier === "string" ? obj.publicIdentifier : "";
    var urn = typeof obj.entityUrn === "string" ? obj.entityUrn : (typeof obj.urn === "string" ? obj.urn : "");
    var memberId = typeof obj.objectUrn === "string" ? urnID(obj.objectUrn) : urnID(urn);
    return {
      urn: urn,
      member_id: memberId,
      public_identifier: slug,
      first_name: firstName,
      last_name: lastName,
      full_name: fullName,
      headline: textOf(obj.occupation) || textOf(obj.headline),
      profile_url: slug ? "https://www.linkedin.com/in/" + slug : "",
      avatar_url: imageURL(obj.picture || obj.profilePicture)
    };
  }

  function reqString(params, key, maxLen) {
    if (!params || typeof params !== "object" || typeof params[key] !== "string") {
      throw new Error("invalid_params: " + key + " must be a non-empty string");
    }
    var trimmed = params[key].trim();
    if (trimmed === "") {
      throw new Error("invalid_params: " + key + " must be a non-empty string");
    }
    if (maxLen && trimmed.length > maxLen) {
      throw new Error("invalid_params: " + key + " exceeds max length " + maxLen);
    }
    return trimmed;
  }

  function optString(params, key, maxLen) {
    if (!params || !hasOwn(params, key) || params[key] === undefined || params[key] === null) {
      return null;
    }
    if (typeof params[key] !== "string") {
      throw new Error("invalid_params: " + key + " must be a string");
    }
    var trimmed = params[key].trim();
    if (trimmed === "") {
      return null;
    }
    if (maxLen && trimmed.length > maxLen) {
      throw new Error("invalid_params: " + key + " exceeds max length " + maxLen);
    }
    return trimmed;
  }

  function reqSlug(params, key) {
    var val = reqString(params, key, 200).replace(/^\/+|\/+$/g, "");
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$/.test(val) || val.indexOf("..") !== -1) {
      throw new Error("invalid_params: " + key + " must be a valid slug");
    }
    return val;
  }

  function reqNumericID(params, key) {
    if (!params || !hasOwn(params, key) || params[key] === undefined || params[key] === null) {
      throw new Error("invalid_params: " + key + " is required");
    }
    var raw = typeof params[key] === "number" ? String(params[key]) : (typeof params[key] === "string" ? params[key].trim() : "");
    if (!/^[1-9][0-9]{0,24}$/.test(raw)) {
      throw new Error("invalid_params: " + key + " must be a positive numeric ID");
    }
    return raw;
  }

  function optNumericID(params, key) {
    if (!params || !hasOwn(params, key) || params[key] === undefined || params[key] === null || params[key] === "") {
      return null;
    }
    return reqNumericID(params, key);
  }

  function optInt(params, key, defaultVal, min, max) {
    if (!params || !hasOwn(params, key) || params[key] === undefined || params[key] === null) {
      return defaultVal;
    }
    var v = params[key];
    if (typeof v !== "number" || !isFinite(v) || Math.floor(v) !== v) {
      throw new Error("invalid_params: " + key + " must be an integer");
    }
    if (v < min || v > max) {
      throw new Error("invalid_params: " + key + " must be between " + min + " and " + max);
    }
    return v;
  }

  function optEnum(params, key, mapping, defaultVal) {
    var raw = optString(params, key, 64);
    if (raw === null) {
      return defaultVal !== undefined ? defaultVal : null;
    }
    var norm = raw.toLowerCase();
    if (!hasOwn(mapping, norm)) {
      throw new Error("invalid_params: invalid " + key + " value '" + raw + "'");
    }
    return mapping[norm];
  }

  function extractActivityURN(params, key) {
    var raw = reqString(params, key, 256);
    if (/^urn:li:(activity|ugcPost|share):[A-Za-z0-9_-]+$/.test(raw)) {
      return raw;
    }
    if (/^[1-9][0-9]{0,29}$/.test(raw)) {
      return "urn:li:activity:" + raw;
    }
    var m = raw.match(/(?:activity|ugcPost|share)[:\-]([0-9]{5,30})/);
    if (m) {
      return "urn:li:activity:" + m[1];
    }
    throw new Error("invalid_params: " + key + " must be a numeric activity ID or post URN");
  }

  function normalizePost(raw, byUrn) {
    var update = resolveRef(raw, byUrn);
    if (!update || typeof update !== "object") {
      return null;
    }
    var urn = update.urn || update.entityUrn || (update.metadata && update.metadata.backendUrn) || "";
    var id = urnID(urn);

    var actor = update.actor ? resolveRef(update.actor, byUrn) : null;
    var authorName = "";
    var authorHeadline = "";
    var authorUrl = "";
    if (actor) {
      authorName = textOf(actor.name);
      authorHeadline = textOf(actor.description) || textOf(actor.subDescription);
      if (actor.navigationContext && typeof actor.navigationContext.actionTarget === "string") {
        authorUrl = actor.navigationContext.actionTarget;
      }
      if (!authorName && (actor["*miniProfile"] || actor.miniProfile)) {
        var mp = miniProfileSummary(actor["*miniProfile"] || actor.miniProfile, byUrn);
        if (mp) {
          authorName = mp.full_name;
          authorHeadline = mp.headline;
          authorUrl = mp.profile_url;
        }
      }
    }

    var commentary = update.commentary ? resolveRef(update.commentary, byUrn) : null;
    var text = (commentary && textOf(commentary.text)) || textOf(update.commentary) || textOf(update.text) || "";

    var socialDetail = update["*socialDetail"] ? resolveRef(update["*socialDetail"], byUrn) : (update.socialDetail || null);
    var counts = socialDetail && socialDetail.totalSocialActivityCounts ? resolveRef(socialDetail.totalSocialActivityCounts, byUrn) : null;
    if (!counts && socialDetail && socialDetail["*totalSocialActivityCounts"]) {
      counts = resolveRef(socialDetail["*totalSocialActivityCounts"], byUrn);
    }

    var likesCount = counts && typeof counts.numLikes === "number" ? counts.numLikes : (typeof update.numLikes === "number" ? update.numLikes : 0);
    var commentsCount = counts && typeof counts.numComments === "number" ? counts.numComments : (typeof update.numComments === "number" ? update.numComments : 0);
    var repostsCount = counts && typeof counts.numShares === "number" ? counts.numShares : (typeof update.numShares === "number" ? update.numShares : 0);

    var createdAt = null;
    if (actor && actor.subDescription && typeof actor.subDescription.text === "string") {
      createdAt = actor.subDescription.text;
    } else if (typeof update.createdAt === "number") {
      createdAt = update.createdAt;
    }

    var url = "";
    if (urn) {
      url = "https://www.linkedin.com/feed/update/" + urn + "/";
    }

    return {
      id: id,
      urn: urn,
      author: {
        name: authorName,
        headline: authorHeadline,
        url: authorUrl
      },
      text: text,
      created_at: createdAt,
      likes_count: likesCount,
      comments_count: commentsCount,
      reposts_count: repostsCount,
      url: url
    };
  }

  function normalizeJobCard(raw, byUrn) {
    var card = resolveRef(raw, byUrn);
    if (!card || typeof card !== "object") {
      return null;
    }
    var jobPosting = card["*jobPosting"] ? resolveRef(card["*jobPosting"], byUrn) : (card.jobPosting || card);
    if (!jobPosting || typeof jobPosting !== "object") {
      jobPosting = card;
    }

    var urn = jobPosting.entityUrn || card.entityUrn || jobPosting.preDashNormalizedJobPostingUrn || "";
    var id = urnID(urn);
    var title = textOf(card.jobPostingTitle) || textOf(jobPosting.title) || textOf(card.title);
    var company = textOf(card.primaryDescription) || textOf(jobPosting.companyName) || "";
    if (!company && jobPosting.companyDetails && jobPosting.companyDetails.company) {
      var compObj = resolveRef(jobPosting.companyDetails.company, byUrn);
      if (compObj) {
        company = textOf(compObj.name);
      }
    }
    var location = textOf(card.secondaryDescription) || textOf(jobPosting.formattedLocation) || "";
    var workplace = textOf(card.tertiaryDescription) || textOf(jobPosting.workplaceTypesResolutionResults) || "";
    var listedAt = typeof jobPosting.listedAt === "number" ? jobPosting.listedAt : (typeof card.listedAt === "number" ? card.listedAt : null);

    return {
      id: id,
      urn: urn,
      title: title,
      company: company,
      location: location,
      workplace: workplace,
      listed_at: listedAt,
      url: id ? "https://www.linkedin.com/jobs/view/" + id + "/" : ""
    };
  }

  root.lib = {
    VOYAGER_HEADERS: {
      accept: "application/vnd.linkedin.normalized+json+2.1",
      "x-restli-protocol-version": "2.0.0"
    },
    GUEST_HTML_HEADERS: {
      accept: "text/html,application/xhtml+xml",
      "x-requested-with": "XMLHttpRequest"
    },
    cloneHeaders: cloneHeaders,
    hasOwn: hasOwn,
    assertStatus: assertStatus,
    parseJSON: parseJSON,
    indexIncluded: indexIncluded,
    resolveRef: resolveRef,
    extractElements: extractElements,
    pagingInfo: pagingInfo,
    textOf: textOf,
    urnID: urnID,
    imageURL: imageURL,
    miniProfileSummary: miniProfileSummary,
    decodeHTML: decodeHTML,
    stripTags: stripTags,
    cleanText: cleanText,
    cleanMultiline: cleanMultiline,
    reqString: reqString,
    optString: optString,
    reqSlug: reqSlug,
    reqNumericID: reqNumericID,
    optNumericID: optNumericID,
    optInt: optInt,
    optEnum: optEnum,
    extractActivityURN: extractActivityURN,
    normalizePost: normalizePost,
    normalizeJobCard: normalizeJobCard
  };
})(typeof globalThis !== "undefined" ? globalThis : this);
