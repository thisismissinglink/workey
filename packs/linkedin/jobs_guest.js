(function () {
  "use strict";

  var WORKPLACE_MAP = {
    onsite: "1",
    remote: "2",
    hybrid: "3"
  };

  var POSTED_WITHIN_MAP = {
    "24h": "r86400",
    week: "r604800",
    month: "r2592000"
  };

  var EXPERIENCE_MAP = {
    "1": "1",
    "2": "2",
    "3": "3",
    "4": "4",
    "5": "5",
    "6": "6",
    internship: "1",
    entry: "2",
    associate: "3",
    mid_senior: "4",
    senior: "4",
    manager: "5",
    director: "5",
    executive: "6"
  };

  var EMPLOYMENT_TYPE_MAP = {
    f: "F",
    p: "P",
    c: "C",
    t: "T",
    i: "I",
    v: "V",
    o: "O",
    full_time: "F",
    part_time: "P",
    contract: "C",
    temporary: "T",
    internship: "I",
    volunteer: "V",
    other: "O"
  };

  function escapeRegex(str) {
    return str.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  }

  function extractAttr(tagHtml, attrName) {
    if (!tagHtml) {
      return "";
    }
    var re = new RegExp("\\b" + escapeRegex(attrName) + "\\s*=\\s*(?:\"([^\"]*)\"|'([^']*)')", "i");
    var m = tagHtml.match(re);
    if (!m) {
      return "";
    }
    return lib.decodeHTML(m[1] !== undefined ? m[1] : (m[2] || "")).trim();
  }

  function extractElementByClass(html, className, startFrom) {
    if (!html) {
      return null;
    }
    var cls = escapeRegex(className);
    var openRe = new RegExp(
      "<([a-zA-Z][a-zA-Z0-9]*)\\b[^>]*\\bclass\\s*=\\s*(?:\"[^\"]*\\b" + cls + "\\b[^\"]*\"|'[^']*\\b" + cls + "\\b[^']*')[^>]*>",
      "ig"
    );
    openRe.lastIndex = startFrom || 0;
    var openMatch = openRe.exec(html);
    if (!openMatch) {
      return null;
    }
    var tagName = openMatch[1];
    var openTag = openMatch[0];
    var contentStart = openMatch.index + openTag.length;

    if (/\/\s*>$/.test(openTag)) {
      return {
        tagName: tagName,
        openTag: openTag,
        innerHTML: "",
        start: openMatch.index,
        end: contentStart
      };
    }

    var tagRe = new RegExp("<(/?)(" + escapeRegex(tagName) + ")\\b[^>]*>", "ig");
    tagRe.lastIndex = contentStart;
    var depth = 1;
    var m;
    while ((m = tagRe.exec(html)) !== null) {
      var isClose = m[1] === "/";
      var fullTag = m[0];
      if (!isClose && /\/\s*>$/.test(fullTag)) {
        continue;
      }
      if (isClose) {
        depth--;
        if (depth === 0) {
          return {
            tagName: tagName,
            openTag: openTag,
            innerHTML: html.slice(contentStart, m.index),
            start: openMatch.index,
            end: m.index + fullTag.length
          };
        }
      } else {
        depth++;
      }
    }

    return {
      tagName: tagName,
      openTag: openTag,
      innerHTML: html.slice(contentStart),
      start: openMatch.index,
      end: html.length
    };
  }

  function extractAllElementsByClass(html, className) {
    var results = [];
    var cursor = 0;
    while (cursor < html.length) {
      var found = extractElementByClass(html, className, cursor);
      if (!found) {
        break;
      }
      results.push(found);
      cursor = found.end > cursor ? found.end : cursor + 1;
    }
    return results;
  }

  function extractFirstTag(html, tagName) {
    if (!html) {
      return null;
    }
    var re = new RegExp("<" + escapeRegex(tagName) + "\\b([^>]*)>([\\s\\S]*?)<\\/" + escapeRegex(tagName) + "\\s*>", "i");
    var m = html.match(re);
    if (!m) {
      return null;
    }
    return {
      openTag: "<" + tagName + m[1] + ">",
      innerHTML: m[2]
    };
  }

  function splitGuestJobCards(html) {
    var cards = [];
    var liRe = /<li\b[^>]*>([\s\S]*?)<\/li>/gi;
    var m;
    while ((m = liRe.exec(html)) !== null) {
      if (m[1].indexOf("urn:li:jobPosting:") !== -1 || m[1].indexOf("base-search-card") !== -1) {
        cards.push(m[1]);
      }
    }
    if (cards.length > 0) {
      return cards;
    }
    var fallback = extractAllElementsByClass(html, "base-search-card");
    for (var i = 0; i < fallback.length; i++) {
      cards.push(fallback[i].openTag + fallback[i].innerHTML);
    }
    return cards;
  }

  function parseGuestSearchCard(cardHtml) {
    var urnMatch = cardHtml.match(/data-entity-urn\s*=\s*["']urn:li:jobPosting:(\d+)["']/i);
    var fullLinkEl = extractElementByClass(cardHtml, "base-card__full-link", 0);
    var url = fullLinkEl ? extractAttr(fullLinkEl.openTag, "href") : "";

    var id = urnMatch ? urnMatch[1] : "";
    if (!id && url) {
      var urlIdMatch = url.match(/\/jobs\/view\/(?:[^/?#]*-)?(\d+)(?:[/?#]|$)/i);
      if (urlIdMatch) {
        id = urlIdMatch[1];
      }
    }
    if (!id) {
      return null;
    }

    var titleEl = extractElementByClass(cardHtml, "base-search-card__title", 0);
    var title = titleEl ? lib.cleanText(lib.stripTags(titleEl.innerHTML)) : "";
    if (!title && fullLinkEl) {
      title = lib.cleanText(lib.stripTags(fullLinkEl.innerHTML));
    }

    var subtitleEl = extractElementByClass(cardHtml, "base-search-card__subtitle", 0);
    var company = subtitleEl ? lib.cleanText(lib.stripTags(subtitleEl.innerHTML)) : "";
    var companyUrl = "";
    if (subtitleEl) {
      var compAnchor = extractFirstTag(subtitleEl.innerHTML, "a");
      if (compAnchor) {
        companyUrl = extractAttr(compAnchor.openTag, "href");
      }
    }

    var locationEl = extractElementByClass(cardHtml, "job-search-card__location", 0);
    var location = locationEl ? lib.cleanText(lib.stripTags(locationEl.innerHTML)) : "";

    var timeTag = extractFirstTag(cardHtml, "time");
    var postedAt = timeTag ? extractAttr(timeTag.openTag, "datetime") : "";
    var postedLabel = timeTag ? lib.cleanText(lib.stripTags(timeTag.innerHTML)) : "";

    if (!url) {
      url = "https://www.linkedin.com/jobs/view/" + id + "/";
    }

    return {
      id: id,
      title: title,
      company: company,
      company_url: companyUrl,
      location: location,
      posted_at: postedAt,
      posted_label: postedLabel,
      url: url
    };
  }

  register("jobs.search", {
    buildRequest: function (params, ctx) {
      var q = lib.optString(params, "q", 240);
      var location = lib.optString(params, "location", 200);
      var geoId = lib.optNumericID(params, "geo_id");
      var start = lib.optInt(params, "start", 0, 0, 975);
      var workplace = lib.optEnum(params, "workplace", WORKPLACE_MAP, null);
      var experience = lib.optEnum(params, "experience", EXPERIENCE_MAP, null);
      var employmentType = lib.optEnum(params, "employment_type", EMPLOYMENT_TYPE_MAP, null);
      var postedWithin = lib.optEnum(params, "posted_within", POSTED_WITHIN_MAP, null);

      var query = {
        start: String(start)
      };
      if (q !== null) {
        query.keywords = q;
      }
      if (location !== null) {
        query.location = location;
      }
      if (geoId !== null) {
        query.geoId = geoId;
      }
      if (workplace !== null) {
        query.f_WT = workplace;
      }
      if (experience !== null) {
        query.f_E = experience;
      }
      if (employmentType !== null) {
        query.f_JT = employmentType;
      }
      if (postedWithin !== null) {
        query.f_TPR = postedWithin;
      }

      return {
        method: "GET",
        url: ctx.baseUrl + "/jobs-guest/jobs/api/seeMoreJobPostings/search",
        query: query,
        headers: lib.cloneHeaders(lib.GUEST_HTML_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var start = lib.optInt(params, "start", 0, 0, 975);
      var html = typeof res.body === "string" ? res.body : "";
      var cards = splitGuestJobCards(html);
      var items = [];
      for (var i = 0; i < cards.length; i++) {
        var parsed = parseGuestSearchCard(cards[i]);
        if (parsed) {
          items.push(parsed);
        }
      }
      return {
        items: items,
        start: start,
        count: items.length
      };
    }
  });

  register("jobs.get", {
    buildRequest: function (params, ctx) {
      var id = lib.reqNumericID(params, "id");
      return {
        method: "GET",
        url: ctx.baseUrl + "/jobs-guest/jobs/api/jobPosting/" + id,
        headers: lib.cloneHeaders(lib.GUEST_HTML_HEADERS)
      };
    },

    parseResponse: function (res, params, ctx) {
      lib.assertStatus(res);
      var id = lib.reqNumericID(params, "id");
      var html = typeof res.body === "string" ? res.body : "";
      if (html.trim() === "") {
        throw new Error("not_found: job posting " + id + " returned empty response");
      }

      var titleEl = extractElementByClass(html, "top-card-layout__title", 0) ||
        extractElementByClass(html, "topcard__title", 0);
      var title = titleEl ? lib.cleanText(lib.stripTags(titleEl.innerHTML)) : "";

      var companyEl = extractElementByClass(html, "topcard__org-name-link", 0);
      var company = companyEl ? lib.cleanText(lib.stripTags(companyEl.innerHTML)) : "";
      var companyUrl = companyEl ? extractAttr(companyEl.openTag, "href") : "";

      if (!company) {
        var sublineEl = extractElementByClass(html, "top-card-layout__first-subline", 0);
        if (sublineEl) {
          var subFlavor = extractElementByClass(sublineEl.innerHTML, "topcard__flavor", 0);
          if (subFlavor) {
            company = lib.cleanText(lib.stripTags(subFlavor.innerHTML));
          }
        }
      }

      var locationEl = extractElementByClass(html, "topcard__flavor--bullet", 0);
      var location = locationEl ? lib.cleanText(lib.stripTags(locationEl.innerHTML)) : "";

      var postedEl = extractElementByClass(html, "posted-time-ago__text", 0);
      var postedLabel = postedEl ? lib.cleanText(lib.stripTags(postedEl.innerHTML)) : "";

      var applicantsEl = extractElementByClass(html, "num-applicants__caption", 0);
      var applicantsLabel = applicantsEl ? lib.cleanText(lib.stripTags(applicantsEl.innerHTML)) : "";

      var criteriaEls = extractAllElementsByClass(html, "description__job-criteria-item");
      var criteria = [];
      for (var i = 0; i < criteriaEls.length; i++) {
        var itemHtml = criteriaEls[i].innerHTML;
        var headerEl = extractElementByClass(itemHtml, "description__job-criteria-subheader", 0);
        var valEl = extractElementByClass(itemHtml, "description__job-criteria-text", 0);
        var name = headerEl ? lib.cleanText(lib.stripTags(headerEl.innerHTML)) : "";
        var value = valEl ? lib.cleanText(lib.stripTags(valEl.innerHTML)) : "";
        if (name || value) {
          criteria.push({ name: name, value: value });
        }
      }

      var descEl = extractElementByClass(html, "show-more-less-html__markup", 0) ||
        extractElementByClass(html, "description__text", 0);
      var description = descEl ? lib.cleanMultiline(lib.stripTags(descEl.innerHTML)) : "";

      if (!title && !description) {
        throw new Error("not_found: job posting " + id + " not found");
      }

      var topLinkEl = extractElementByClass(html, "topcard__link", 0);
      var url = topLinkEl ? extractAttr(topLinkEl.openTag, "href") : "";
      if (!url) {
        url = (ctx && ctx.baseUrl ? ctx.baseUrl : "https://www.linkedin.com") + "/jobs/view/" + id + "/";
      }

      return {
        id: id,
        title: title,
        company: company,
        company_url: companyUrl,
        location: location,
        posted_label: postedLabel,
        applicants_label: applicantsLabel,
        criteria: criteria,
        description: description,
        url: url
      };
    }
  });
})();
