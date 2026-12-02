(function () {
  "use strict";

  var DIRECTION_MAP = {
    received: "received",
    sent: "sent"
  };

  register("notifications.list", {
    buildRequest: function (params, ctx) {
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var query = {
        decorationId: "com.linkedin.voyager.dash.deco.identity.notifications.CardsCollectionWithInjectionsNoPills-25",
        count: String(count),
        q: "filterVanityName"
      };
      if (start > 0) {
        query.start = String(start);
      }
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/voyagerIdentityDashNotificationCards",
        query: query,
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var n = elements[i];
        if (!n || typeof n !== "object") {
          continue;
        }
        items.push({
          urn: n.entityUrn || n.urn || "",
          id: lib.urnID(n.entityUrn || n.urn || ""),
          headline: lib.textOf(n.headline) || lib.textOf(n.headerText),
          body: lib.textOf(n.subHeadline) || lib.textOf(n.body) || lib.textOf(n.secondaryText),
          read: typeof n.read === "boolean" ? n.read : false,
          created_at: typeof n.publishedAt === "number" ? n.publishedAt : (typeof n.createdAt === "number" ? n.createdAt : null),
          url: (n.cardAction && typeof n.cardAction.actionTarget === "string" ? n.cardAction.actionTarget : "") ||
            (typeof n.navigationUrl === "string" ? n.navigationUrl : "")
        });
      }
      var paging = lib.pagingInfo(payload, start, count);

      return {
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("network.connections", {
    buildRequest: function (params, ctx) {
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/relationships/connections",
        query: {
          q: "viewer",
          sortType: "RECENTLY_ADDED",
          count: String(count),
          start: String(start)
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var el = elements[i];
        if (!el || typeof el !== "object") {
          continue;
        }
        var mp = el["*connectedMember"]
          ? lib.resolveRef(el["*connectedMember"], byUrn)
          : (el.connectedMember || el["*miniProfile"] ? lib.resolveRef(el["*miniProfile"], byUrn) : el);
        var summary = lib.miniProfileSummary(mp, byUrn);
        if (summary) {
          summary.connected_at = typeof el.createdAt === "number" ? el.createdAt : null;
          items.push(summary);
        }
      }
      var paging = lib.pagingInfo(payload, start, count);

      return {
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("network.invitations", {
    buildRequest: function (params, ctx) {
      var direction = lib.optEnum(params, "direction", DIRECTION_MAP, "received");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var endpoint = direction === "sent"
        ? "/voyager/api/relationships/sentInvitationViewsV2"
        : "/voyager/api/relationships/invitationViews";
      return {
        method: "GET",
        url: ctx.baseUrl + endpoint,
        query: {
          q: direction === "sent" ? "sent" : "receivedInvitation",
          count: String(count),
          start: String(start)
        },
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var direction = lib.optEnum(params, "direction", DIRECTION_MAP, "received");
      var count = lib.optInt(params, "count", 20, 1, 50);
      var start = lib.optInt(params, "start", 0, 0, 1000);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var view = elements[i];
        if (!view || typeof view !== "object") {
          continue;
        }
        var inv = view["*invitation"]
          ? lib.resolveRef(view["*invitation"], byUrn)
          : (view.invitation || view);
        if (!inv || typeof inv !== "object") {
          inv = view;
        }
        var memberRef = direction === "sent"
          ? (inv["*toMember"] || inv.toMember || inv["*fromMember"] || inv.fromMember)
          : (inv["*fromMember"] || inv.fromMember || inv["*toMember"] || inv.toMember);
        var member = memberRef ? lib.miniProfileSummary(memberRef, byUrn) : null;
        var urn = inv.entityUrn || view.entityUrn || "";

        items.push({
          urn: urn,
          id: lib.urnID(urn),
          message: lib.textOf(inv.message) || lib.textOf(view.message),
          sent_at: typeof inv.sentTime === "number" ? inv.sentTime : null,
          member: member
        });
      }
      var paging = lib.pagingInfo(payload, start, count);

      return {
        direction: direction,
        items: items,
        start: paging.start,
        count: items.length,
        total: paging.total
      };
    }
  });

  register("messaging.conversations", {
    buildRequest: function (params, ctx) {
      var mailboxURN = lib.reqString(params, "mailbox_urn", 200);
      if (mailboxURN.indexOf("urn:li:fsd_profile:") !== 0) {
        throw new Error("invalid_params: mailbox_urn must start with urn:li:fsd_profile: (see auth.me fsd_profile_urn)");
      }
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/voyagerMessagingGraphQL/graphql" +
          "?queryId=messengerConversations.05bbed349f58585b3270fc478e2fc81c" +
          "&variables=(mailboxUrn:" + encodeURIComponent(mailboxURN) + ")",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var count = lib.optInt(params, "count", 20, 1, 50);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var elements = lib.extractElements(payload, byUrn);

      var items = [];
      for (var i = 0; i < elements.length; i++) {
        var conv = elements[i];
        if (!conv || typeof conv !== "object") {
          continue;
        }
        var rawParticipants = conv["*participants"] || conv.participants || [];
        var participants = [];
        for (var j = 0; j < rawParticipants.length; j++) {
          var part = lib.resolveRef(rawParticipants[j], byUrn);
          var mp = part && (part["*miniProfile"] || part.miniProfile ||
            (part["com.linkedin.voyager.messaging.MessagingMember"] &&
              (part["com.linkedin.voyager.messaging.MessagingMember"]["*miniProfile"] ||
               part["com.linkedin.voyager.messaging.MessagingMember"].miniProfile))) || part;
          var summary = lib.miniProfileSummary(mp, byUrn);
          if (summary) {
            participants.push(summary);
          }
        }

        var lastMessageText = "";
        var evList = conv["*events"] || conv.events || [];
        if (Array.isArray(evList) && evList.length > 0) {
          var lastEv = lib.resolveRef(evList[0], byUrn);
          if (lastEv && lastEv.eventContent) {
            var msgEv = lastEv.eventContent["com.linkedin.voyager.messaging.event.MessageEvent"] || lastEv.eventContent;
            lastMessageText = lib.textOf(msgEv.attributedBody) || lib.textOf(msgEv.body);
          }
        }

        var urn = conv.entityUrn || conv.urn || "";
        items.push({
          urn: urn,
          id: lib.urnID(urn),
          participants: participants,
          last_activity_at: typeof conv.lastActivityAt === "number" ? conv.lastActivityAt : null,
          unread_count: typeof conv.unreadCount === "number" ? conv.unreadCount : 0,
          last_message: lastMessageText
        });
      }
      var paging = lib.pagingInfo(payload, 0, count);

      return {
        items: items,
        count: items.length,
        total: paging.total
      };
    }
  });
})();
