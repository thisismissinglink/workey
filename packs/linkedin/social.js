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
        url: ctx.baseUrl + "/voyager/api/relationships/dash/connections",
        query: {
          decorationId: "com.linkedin.voyager.dash.deco.web.mynetwork.ConnectionListWithProfile-16",
          q: "search",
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
        var mp = el["*connectedMemberResolutionResult"]
          ? lib.resolveRef(el["*connectedMemberResolutionResult"], byUrn)
          : (el["*connectedMember"]
            ? lib.resolveRef(el["*connectedMember"], byUrn)
            : (el.connectedMember || (el["*miniProfile"] ? lib.resolveRef(el["*miniProfile"], byUrn) : el)));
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

    parseResponse: function (res) {
      lib.assertStatus(res);
      var payload = lib.parseJSON(res.body);
      var byUrn = lib.indexIncluded(payload);
      var root = payload && payload.data && payload.data.data && payload.data.data.messengerConversationsBySyncToken;
      var refs = root && Array.isArray(root["*elements"]) ? root["*elements"] : [];

      // Latest message per conversation, taken from the included Message entities.
      var lastByConv = {};
      var included = Array.isArray(payload.included) ? payload.included : [];
      for (var m = 0; m < included.length; m++) {
        var msg = included[m];
        if (!msg || msg.$type !== "com.linkedin.messenger.Message" || typeof msg["*conversation"] !== "string") {
          continue;
        }
        var prev = lastByConv[msg["*conversation"]];
        if (!prev || (msg.deliveredAt || 0) > (prev.deliveredAt || 0)) {
          lastByConv[msg["*conversation"]] = msg;
        }
      }

      var items = [];
      for (var i = 0; i < refs.length; i++) {
        var conv = lib.resolveRef(refs[i], byUrn);
        if (!conv || typeof conv !== "object") {
          continue;
        }
        var partRefs = Array.isArray(conv["*conversationParticipants"]) ? conv["*conversationParticipants"] : [];
        var participants = [];
        for (var j = 0; j < partRefs.length; j++) {
          var part = lib.resolveRef(partRefs[j], byUrn);
          var type = part && part.participantType;
          var member = type && type.member;
          if (member) {
            participants.push({
              kind: "member",
              first_name: lib.textOf(member.firstName),
              last_name: lib.textOf(member.lastName),
              headline: lib.textOf(member.headline),
              profile_url: typeof member.profileUrl === "string" ? member.profileUrl : "",
              distance: typeof member.distance === "string" ? member.distance : ""
            });
          } else if (type && type.organization) {
            participants.push({ kind: "organization", name: lib.textOf(type.organization.name) });
          }
        }

        var last = lastByConv[conv.entityUrn];
        var urn = conv.entityUrn || "";
        items.push({
          urn: urn,
          backend_urn: typeof conv.backendUrn === "string" ? conv.backendUrn : "",
          title: lib.textOf(conv.title),
          participants: participants,
          group_chat: conv.groupChat === true,
          read: conv.read === true,
          unread_count: typeof conv.unreadCount === "number" ? conv.unreadCount : 0,
          last_activity_at: typeof conv.lastActivityAt === "number" ? conv.lastActivityAt : null,
          last_message: last ? lib.textOf(last.body) : "",
          last_message_at: last && typeof last.deliveredAt === "number" ? last.deliveredAt : null
        });
      }

      return { items: items, count: items.length };
    }
  });

  register("notifications.badge", {
    buildRequest: function (params, ctx) {
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/voyagerNotificationsDashBadgingItemCounts",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res) {
      lib.assertStatus(res);
      var payload = lib.parseJSON(res.body);
      var data = payload.data || payload;
      return {
        unseen_count: typeof data.unseenCount === "number" ? data.unseenCount : (typeof data.count === "number" ? data.count : 0),
        data: data
      };
    }
  });

  register("notifications.mark_read", {
    buildRequest: function (params, ctx) {
      var urn = lib.reqString(params, "urn", 200);
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/voyagerIdentityDashNotificationCards/" + encodeURIComponent(urn),
        query: {},
        headers: headers,
        body: JSON.stringify({ patch: { $set: { read: true } } })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var urn = lib.reqString(params, "urn", 200);
      return { urn: urn, read: true };
    }
  });

  register("network.invite", {
    buildRequest: function (params, ctx) {
      var profileUrn = lib.reqString(params, "profile_urn", 200);
      if (profileUrn.indexOf("urn:li:fsd_profile:") !== 0) {
        throw new Error("invalid_params: profile_urn must start with urn:li:fsd_profile:");
      }
      var message = lib.optString(params, "message", 300);
      var body = {
        invitee: { inviteeUnion: { memberProfile: profileUrn } }
      };
      if (message) {
        body.customMessage = message;
      }
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/voyagerRelationshipsDashMemberRelationships?action=verifyQuotaAndCreateV2",
        query: {},
        headers: headers,
        body: JSON.stringify(body)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var profileUrn = lib.reqString(params, "profile_urn", 200);
      return { invited: true, profile_urn: profileUrn };
    }
  });

  register("network.invitation_respond", {
    buildRequest: function (params, ctx) {
      var id = lib.reqNumericID(params, "id");
      var action = lib.optEnum(params, "action", { accept: "accept", ignore: "ignore" }, "accept");
      var sharedSecret = lib.optString(params, "shared_secret", 200);
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/relationships/invitations/" + id + "?action=" + action,
        query: {},
        headers: headers,
        body: JSON.stringify({
          invitationId: id,
          invitationSharedSecret: sharedSecret,
          isGenericInvitation: false
        })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var id = lib.reqNumericID(params, "id");
      var action = lib.optEnum(params, "action", { accept: "accept", ignore: "ignore" }, "accept");
      return { id: id, action: action, ok: true };
    }
  });

  register("network.connection_remove", {
    buildRequest: function (params, ctx) {
      var profileUrn = lib.reqString(params, "profile_urn", 200);
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/relationships/dash/connections?action=removeFromMyConnections",
        query: {},
        headers: headers,
        body: JSON.stringify({ connectedMember: profileUrn })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var profileUrn = lib.reqString(params, "profile_urn", 200);
      return { removed: true, profile_urn: profileUrn };
    }
  });

  function registerMemberFollow(opName, following) {
    register(opName, {
      buildRequest: function (params, ctx) {
        var profileUrn = lib.reqString(params, "profile_urn", 200);
        var followUrn = "urn:li:fs_followingInfo:" + profileUrn;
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
        var profileUrn = lib.reqString(params, "profile_urn", 200);
        return { profile_urn: profileUrn, following: following };
      }
    });
  }

  registerMemberFollow("network.follow", true);
  registerMemberFollow("network.unfollow", false);

  register("messaging.messages", {
    buildRequest: function (params, ctx) {
      var convUrn = lib.reqString(params, "conversation_urn", 240);
      if (convUrn.indexOf("urn:li:msg_conversation:") !== 0) {
        throw new Error("invalid_params: conversation_urn must start with urn:li:msg_conversation:");
      }
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/voyagerMessagingGraphQL/graphql" +
          "?queryId=messengerMessages.b88ffdf26effae7a346a4df9ee0e764c" +
          "&variables=(conversationUrn:" + encodeURIComponent(convUrn) + ")",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var convUrn = lib.reqString(params, "conversation_urn", 240);
      var payload = lib.parseJSON(res.body);
      var included = Array.isArray(payload.included) ? payload.included : [];
      var items = [];
      for (var i = 0; i < included.length; i++) {
        var msg = included[i];
        if (!msg || msg.$type !== "com.linkedin.messenger.Message") {
          continue;
        }
        items.push({
          urn: msg.entityUrn || "",
          body: lib.textOf(msg.body),
          delivered_at: typeof msg.deliveredAt === "number" ? msg.deliveredAt : null,
          sender_urn: msg["*actor"] || (msg.actor && msg.actor.entityUrn) || ""
        });
      }
      return {
        conversation_urn: convUrn,
        items: items,
        count: items.length
      };
    }
  });

  register("messaging.mailbox_counts", {
    buildRequest: function (params, ctx) {
      var mailboxURN = lib.reqString(params, "mailbox_urn", 200);
      if (mailboxURN.indexOf("urn:li:fsd_profile:") !== 0) {
        throw new Error("invalid_params: mailbox_urn must start with urn:li:fsd_profile:");
      }
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/voyagerMessagingGraphQL/graphql" +
          "?queryId=messengerMailboxCounts.fc528a5a81a76dff212a4a3d2d48e84b" +
          "&variables=(mailboxUrn:" + encodeURIComponent(mailboxURN) + ")",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var mailboxURN = lib.reqString(params, "mailbox_urn", 200);
      var payload = lib.parseJSON(res.body);
      return {
        mailbox_urn: mailboxURN,
        data: payload.data || payload
      };
    }
  });

  register("messaging.send", {
    buildRequest: function (params, ctx) {
      var convUrn = lib.reqString(params, "conversation_urn", 240);
      var text = lib.reqString(params, "text", 8000);
      var mailboxURN = lib.reqString(params, "mailbox_urn", 200);
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/voyagerMessagingDashMessengerMessages?action=createMessage",
        query: {},
        headers: headers,
        body: JSON.stringify({
          message: {
            body: { attributes: [], text: text },
            originToken: "workey-" + Date.now(),
            renderContentUnions: []
          },
          mailboxUrn: mailboxURN,
          trackingId: "workey-" + Date.now(),
          dedupeByClientGeneratedToken: false,
          hostRecipientUrns: [],
          conversationUrn: convUrn
        })
      };
    },

    parseResponse: function (res, params) {
      lib.assertStatus(res);
      var convUrn = lib.reqString(params, "conversation_urn", 240);
      var payload = res.body ? lib.parseJSON(res.body) : {};
      return { sent: true, conversation_urn: convUrn, data: payload.data || payload };
    }
  });

  register("messaging.seen", {
    buildRequest: function (params, ctx) {
      var headers = lib.cloneHeaders(lib.VOYAGER_HEADERS);
      headers["content-type"] = "application/json";
      return {
        method: "POST",
        url: ctx.baseUrl + "/voyager/api/voyagerMessagingDashMessagingBadge?action=markAllMessagesAsSeen",
        query: {},
        headers: headers,
        body: "{}"
      };
    },

    parseResponse: function (res) {
      lib.assertStatus(res);
      return { marked_seen: true };
    }
  });

  register("account.settings", {
    buildRequest: function (params, ctx) {
      return {
        method: "GET",
        url: ctx.baseUrl + "/voyager/api/graphql?includeWebMetadata=true&variables=()&queryId=voyagerDashMySettings.8fdc6cac2e41f88f83e8d17dc78ac26c",
        query: {},
        headers: lib.cloneHeaders(lib.VOYAGER_HEADERS)
      };
    },

    parseResponse: function (res) {
      lib.assertStatus(res);
      var payload = lib.parseJSON(res.body);
      return {
        data: payload.data || payload,
        included_count: Array.isArray(payload.included) ? payload.included.length : 0
      };
    }
  });
})();
