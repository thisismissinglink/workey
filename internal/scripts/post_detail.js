// Extracts post details and rendered comments from LinkedIn /feed/update/<urn>/
// or /posts/<slug>/ pages (supporting both SDUI main#workspace and classic DOM).
// Returns null while loading and {found: false} on 404/unavailable pages.
(opts = {}) => {
  const maxComments = opts && Number.isInteger(opts.maxComments) && opts.maxComments >= 0
    ? Math.min(opts.maxComments, 50)
    : 20;

  const clean = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\s+/g, ' ')
    .trim();
  const cleanMultiline = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\r\n/g, '\n')
    .replace(/[ \t]+/g, ' ')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
  const truncate = (value, limit) => Array.from(String(value || '')).slice(0, limit).join('');
  const getAttr = (el, name) => el?.getAttribute?.(name) ?? el?.[name] ?? '';

  const visible = el => {
    if (!el || !el.getClientRects || !el.getClientRects().length) return false;
    for (let node = el; node; node = node.parentElement) {
      const style = typeof getComputedStyle === 'function' ? getComputedStyle(node) : null;
      if (style && (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse' ||
          Number.parseFloat(style.opacity) === 0)) {
        return false;
      }
    }
    return true;
  };

  const hasClass = (el, name) => String(getAttr(el, 'class') || '').split(/\s+/).includes(name);
  const hasClassLike = (el, fragment) => String(getAttr(el, 'class') || '').toLowerCase().includes(fragment);

  const isCommentRoot = el => {
    if (!el) return false;
    const id = String(getAttr(el, 'id') || '');
    const key = String(getAttr(el, 'componentkey') || '');
    return id.startsWith('replaceableComment_') ||
      key.startsWith('CommentComponentReference_') ||
      hasClass(el, 'comments-comment-item') ||
      hasClass(el, 'comments-comment-entity');
  };

  const closestNode = (el, pred, stop) => {
    for (let cur = el; cur && cur !== stop; cur = cur.parentElement) {
      if (pred(cur)) return cur;
    }
    return null;
  };

  const safeURL = (raw, {requireHTTPS = false, stripLinkedInQuery = true} = {}) => {
    if (!raw || typeof raw !== 'string') return '';
    const trimmed = raw.trim();
    if (!trimmed || trimmed.startsWith('#')) return '';
    try {
      const parsed = new URL(trimmed, location.origin);
      const allowedProtocol = requireHTTPS
        ? parsed.protocol === 'https:'
        : parsed.protocol === 'https:' || parsed.protocol === 'http:';
      if (!allowedProtocol || parsed.username || parsed.password) return '';
      if (stripLinkedInQuery && /(^|\.)linkedin\.com$/i.test(parsed.hostname)) {
        return truncate(`${parsed.origin}${parsed.pathname}`, 2048);
      }
      return truncate(parsed.href, 2048);
    } catch {
      return '';
    }
  };

  const unavailableRe = /^(?:this post (?:is not|isn't|is no longer) available|this post is unavailable|this update (?:is not|isn't|is no longer) available|post not found|page not found|página no encontrada|esta publicación no está disponible|no se ha encontrado esta publicación)[.!]?$/i;

  if (/^\/(?:404|error\/404)\/?$/i.test(location.pathname)) {
    return {found: false};
  }
  if ([...document.querySelectorAll('h1, h2, [role="heading"], p')].some(el => visible(el) && unavailableRe.test(clean(el)))) {
    return {found: false};
  }
  if (!/^\/(?:feed\/update|posts)\//i.test(location.pathname)) {
    return null;
  }

  const main = [...document.querySelectorAll('main#workspace, main, [role="main"]')].find(visible);
  if (!main) return null;

  const postRoot = [...main.querySelectorAll('.feed-shared-update-v2, [componentkey^="update-card-focus"], [data-testid="main-feed-activity-card"], [data-urn]')]
    .find(el => visible(el) && !closestNode(el, isCommentRoot, main)) || main;

  const inComment = el => Boolean(closestNode(el, isCommentRoot, postRoot));

  const timePattern = /^(?:hace\s+)?\d+\s*(?:s|sec|min|m|h|hr|d|day|w|wk|sem|mo|mes|y|yr|año|week|month|year)s?(?:\s+ago)?$|^just now$|^ahora$/i;
  const extractTimeLabel = raw => {
    const parts = String(raw || '').split(/[·•]/).map(s => s.trim()).filter(Boolean);
    return parts.find(p => timePattern.test(p)) || '';
  };

  // Extract URN and ID from URL first, then fall back to DOM attributes.
  let urn = '';
  let id = '';
  const urlUrnMatch = location.pathname.match(/^\/feed\/update\/(urn:li:(?:activity|ugcPost|share):([A-Za-z0-9_-]+))\/?/i);
  if (urlUrnMatch) {
    urn = urlUrnMatch[1];
    id = urlUrnMatch[2];
  } else {
    const slugMatch = location.pathname.match(/^\/posts\/([^/?#]+)\/?/i);
    if (slugMatch) {
      const slug = slugMatch[1];
      const embeddedID = slug.match(/(?:activity|ugcPost|share)-(\d+)/i);
      id = embeddedID ? embeddedID[1] : slug;
    }
  }

  const domUrnNode = [postRoot, ...postRoot.querySelectorAll('[data-urn]')]
    .find(el => !inComment(el) && /^urn:li:(?:activity|ugcPost|share):[A-Za-z0-9_-]+$/i.test(String(getAttr(el, 'data-urn') || '')));
  if (domUrnNode) {
    const domUrn = String(getAttr(domUrnNode, 'data-urn')).trim();
    if (!urn) urn = domUrn;
    if (!id) {
      const m = domUrn.match(/^urn:li:(?:activity|ugcPost|share):([A-Za-z0-9_-]+)$/i);
      if (m) id = m[1];
    }
  }
  if (!id) {
    const compKey = String(getAttr(postRoot, 'componentkey') || '');
    const keyMatch = compKey.match(/^update-card-focus([A-Za-z0-9_-]+?)(?:FeedType_[A-Z_]+)?$/);
    if (keyMatch) id = keyMatch[1];
  }

  // Locate post body box early so we can distinguish actor metadata above it.
  const box = [...postRoot.querySelectorAll(
    'span[data-testid="expandable-text-box"], [data-testid="expandable-text-box"], .feed-shared-update-v2__description, .update-components-text, .feed-shared-text'
  )].find(el => visible(el) && !inComment(el));

  const docOrder = [];
  const walkOrder = node => {
    docOrder.push(node);
    for (const ch of (node.children || [])) walkOrder(ch);
  };
  walkOrder(postRoot);
  const orderMap = new Map(docOrder.map((n, idx) => [n, idx]));
  const isAheadOfBox = el => !box || (orderMap.get(el) ?? Infinity) < (orderMap.get(box) ?? Infinity);

  const isEntityLink = a => {
    const raw = String(getAttr(a, 'href') || '');
    if (!raw) return null;
    try {
      const u = new URL(raw, location.origin);
      if (u.origin !== location.origin) return null;
      const m = u.pathname.match(/^\/(in|company)\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/?$/i);
      return m ? {kind: m[1].toLowerCase() === 'company' ? 'company' : 'person', url: `${u.origin}${u.pathname}`} : null;
    } catch {
      return null;
    }
  };

  // Author extraction (classic actor container or SDUI top link).
  const actorRoot = [...postRoot.querySelectorAll('.update-components-actor__container, .update-components-actor, .feed-shared-actor')]
    .find(el => visible(el) && !inComment(el));

  let authorName = '';
  let authorHeadline = '';
  let authorURL = '';
  let authorType = '';

  if (actorRoot) {
    const nameEl = actorRoot.querySelector('.update-components-actor__name span[aria-hidden="true"], .update-components-actor__name, .feed-shared-actor__name');
    const headlineEl = actorRoot.querySelector('.update-components-actor__description, .feed-shared-actor__description, .update-components-actor__subtitle');
    const actorLink = [...actorRoot.querySelectorAll('a[href]')].find(a => visible(a) && isEntityLink(a));
    const entity = actorLink ? isEntityLink(actorLink) : null;
    if (entity) {
      authorURL = entity.url;
      authorType = entity.kind;
    }
    authorName = truncate(clean(nameEl || actorLink).split('\n')[0].replace(/\s*[·•]\s*(?:1st|2nd|3rd|\d+(?:st|nd|rd|th))\+?$/i, '').trim(), 300);
    authorHeadline = truncate(clean(headlineEl), 500);
  } else {
    const candidateLinks = [...postRoot.querySelectorAll('a[href]')]
      .filter(a => visible(a) && !inComment(a) && isAheadOfBox(a));
    let pickedLink = null;
    let pickedEntity = null;
    for (const a of candidateLinks) {
      const entity = isEntityLink(a);
      if (!entity) continue;
      const label = clean(a.querySelector('p, span') || a);
      if (label) {
        pickedLink = a;
        pickedEntity = entity;
        authorName = truncate(label.split('\n')[0].replace(/\s*[·•]\s*(?:1st|2nd|3rd|\d+(?:st|nd|rd|th))\+?$/i, '').trim(), 300);
        authorURL = entity.url;
        authorType = entity.kind;
        break;
      }
    }
    if (pickedLink) {
      const headerContainer = pickedLink.parentElement?.parentElement || pickedLink.parentElement || postRoot;
      const metaLines = [...headerContainer.querySelectorAll('p, span')]
        .filter(el => visible(el) && !inComment(el) && isAheadOfBox(el) && !closestNode(el, n => n === pickedLink, headerContainer))
        .map(clean)
        .filter(Boolean);
      for (const line of metaLines) {
        if (line === authorName || extractTimeLabel(line)) continue;
        if (/^(?:promoted|promocionado|patrocinado|sponsored|follow|following|seguir|siguiendo|connect|conectar|\+?\s*follow)$/i.test(line)) continue;
        authorHeadline = truncate(line, 500);
        break;
      }
    }
  }

  // Post body extraction.
  let text = '';
  if (box) {
    text = cleanMultiline(box);
    const expandBtn = box.querySelector('[data-testid="expandable-text-button"], .feed-shared-inline-show-more-text__see-more-less-toggle');
    const expandLabel = expandBtn && visible(expandBtn) ? clean(expandBtn) : '';
    if (expandLabel && text.endsWith(expandLabel)) {
      text = text.slice(0, -expandLabel.length).trimEnd();
    }
  } else {
    const paragraphs = [...postRoot.querySelectorAll('p')]
      .filter(p => visible(p) && !inComment(p) && !(actorRoot && closestNode(p, n => n === actorRoot, postRoot)) && !closestNode(p, n => n.tagName === 'A' && isEntityLink(n), postRoot))
      .map(cleanMultiline)
      .filter(t => t && !extractTimeLabel(t) && !/^(?:promoted|promocionado|patrocinado|sponsored)$/i.test(t));
    if (paragraphs.length) {
      text = paragraphs.sort((a, b) => b.length - a.length)[0];
    }
  }
  text = truncate(text, 50000);

  if (!text && !authorName) {
    return null;
  }

  // Published label extraction.
  let publishedLabel = '';
  const classicTimeEl = [...postRoot.querySelectorAll('.update-components-actor__sub-description, .feed-shared-actor__sub-description, time')]
    .find(el => visible(el) && !inComment(el) && isAheadOfBox(el));
  if (classicTimeEl) {
    publishedLabel = extractTimeLabel(clean(classicTimeEl)) || truncate(clean(classicTimeEl).split(/[·•]/)[0].trim(), 100);
  }
  if (!publishedLabel) {
    for (const el of [...postRoot.querySelectorAll('p, span, time')].filter(n => visible(n) && !inComment(n) && isAheadOfBox(n))) {
      const foundTime = extractTimeLabel(clean(el));
      if (foundTime) {
        publishedLabel = truncate(foundTime, 100);
        break;
      }
    }
  }

  // Engagement counts (exact or abbreviated integers when visible).
  const parseCount = raw => {
    const s = clean(raw);
    if (!s) return undefined;
    const abbr = s.match(/(\d+(?:[.,]\d+)?)\s*([km])\b/i);
    if (abbr) {
      const base = Number.parseFloat(abbr[1].replace(',', '.'));
      if (!Number.isFinite(base)) return undefined;
      const mult = abbr[2].toLowerCase() === 'm' ? 1_000_000 : 1_000;
      const val = Math.round(base * mult);
      return Number.isSafeInteger(val) && val >= 0 ? val : undefined;
    }
    const exactMatch = s.match(/\b(\d{1,3}(?:[.,\u00a0\u202f ]\d{3})+|\d+)\b/);
    if (!exactMatch) return undefined;
    const val = Number(exactMatch[1].replace(/\D/g, ''));
    return Number.isSafeInteger(val) && val >= 0 ? val : undefined;
  };

  let reactionsCount;
  let commentsCount;
  let repostsCount;

  const pickCountFromSelectors = (selectors, labelFilter) => {
    for (const sel of selectors) {
      for (const el of postRoot.querySelectorAll(sel)) {
        if (!visible(el) || inComment(el)) continue;
        const candidate = labelFilter ? labelFilter(el) : clean(el);
        if (!candidate) continue;
        const parsed = parseCount(candidate);
        if (parsed !== undefined) return parsed;
      }
    }
    return undefined;
  };

  reactionsCount = pickCountFromSelectors([
    '.social-details-social-counts__reactions-count',
    '[data-test-id="social-actions__reaction-count"]',
    'button[aria-label*="reaction" i]',
    'button[aria-label*="reacci" i]',
    'span[aria-label*="reaction" i]',
  ], el => clean(el) || getAttr(el, 'aria-label'));

  commentsCount = pickCountFromSelectors([
    '.social-details-social-counts__comments',
    'button[aria-label*="comment" i]',
    'button[aria-label*="comentario" i]',
    'a[aria-label*="comment" i]',
  ], el => clean(el) || getAttr(el, 'aria-label'));

  repostsCount = pickCountFromSelectors([
    '.social-details-social-counts__reposts',
    'button[aria-label*="repost" i]',
    'button[aria-label*="compartid" i]',
  ], el => clean(el) || getAttr(el, 'aria-label'));

  // SDUI icon buttons and explicit social-count labels.
  const iconToMetric = {
    'thumbs-up-outline-feed-compact': 'reactions',
    'comment-outline-feed-compact': 'comments',
    'arrows-swap-outline-feed-compact': 'reposts',
  };
  for (const btn of postRoot.querySelectorAll('button, span')) {
    if (!visible(btn) || inComment(btn)) continue;
    const tag = (btn.tagName || '').toUpperCase();
    if (tag === 'BUTTON') {
      const iconKind = [...btn.querySelectorAll('svg[id]')].map(svg => iconToMetric[getAttr(svg, 'id')]).find(Boolean);
      if (iconKind) {
        const val = parseCount(clean(btn));
        if (val !== undefined) {
          if (iconKind === 'reactions' && reactionsCount === undefined) reactionsCount = val;
          if (iconKind === 'comments' && commentsCount === undefined) commentsCount = val;
          if (iconKind === 'reposts' && repostsCount === undefined) repostsCount = val;
        }
        continue;
      }
    }
    const txt = clean(btn);
    if (!txt || txt.length > 60) continue;
    if (reactionsCount === undefined && /\b(?:reactions?|likes?|reacciones|me gusta)\b/i.test(txt)) {
      reactionsCount = parseCount(txt);
    } else if (commentsCount === undefined && /\b(?:comments?|comentarios?)\b/i.test(txt)) {
      commentsCount = parseCount(txt);
    } else if (repostsCount === undefined && /\b(?:reposts?|veces compartido|compartidos?)\b/i.test(txt)) {
      repostsCount = parseCount(txt);
    }
  }

  // Media URLs (safe https:// image/video/document URLs inside post, outside comments/avatars).
  const mediaURLs = [];
  const seenMedia = new Set();
  const pushMedia = raw => {
    const u = safeURL(raw, {requireHTTPS: true, stripLinkedInQuery: false});
    if (!u || seenMedia.has(u) || mediaURLs.length >= 30) return;
    seenMedia.add(u);
    mediaURLs.push(u);
  };
  const isAvatarMedia = el => {
    const alt = String(getAttr(el, 'alt') || '').trim();
    if (/^(?:view profile|ver perfil|view company|ver empresa|profile photo|foto de perfil)/i.test(alt)) return true;
    if (hasClassLike(el, 'avatar') || hasClassLike(el, 'entityphoto-circle')) return true;
    if (closestNode(el, n => (n.tagName || '').toUpperCase() === 'A' && Boolean(isEntityLink(n)), postRoot)) return true;
    if (actorRoot && closestNode(el, n => n === actorRoot, postRoot)) return true;
    return false;
  };
  for (const el of postRoot.querySelectorAll('img, video, source, iframe, a[href]')) {
    if (!visible(el) || inComment(el)) continue;
    const tag = (el.tagName || '').toUpperCase();
    if (tag === 'IMG') {
      if (isAvatarMedia(el)) continue;
      pushMedia(el.currentSrc || el.src || getAttr(el, 'src'));
    } else if (tag === 'VIDEO' || tag === 'SOURCE') {
      pushMedia(el.currentSrc || el.src || getAttr(el, 'src'));
    } else if (tag === 'IFRAME') {
      const src = el.src || getAttr(el, 'src');
      if (/document|slideshare|licdn\.com/i.test(String(src || ''))) {
        pushMedia(src);
      }
    } else if (tag === 'A') {
      const href = String(getAttr(el, 'href') || '');
      if (hasClassLike(el, 'document') || /media\.licdn\.com\/dms\/document|\.pdf(?:$|\?)/i.test(href)) {
        pushMedia(href);
      }
    }
  }

  // Comment extraction.
  const comments = [];
  const seenComments = new Set();
  if (maxComments > 0) {
    const commentNodes = [...main.querySelectorAll(
      '[id^="replaceableComment_"], [componentkey^="CommentComponentReference_"], .comments-comment-item, .comments-comment-entity'
    )].filter(visible);

    for (const node of commentNodes) {
      if (comments.length >= maxComments) break;
      // Skip inner classic wrappers when an outer replaceableComment_/CommentComponentReference_ node already owns it.
      const parentComment = closestNode(node.parentElement, isCommentRoot, main);
      if (parentComment && !closestNode(node.parentElement, n => hasClassLike(n, 'replies'), parentComment)) {
        const nodeIdAttr = String(getAttr(node, 'id') || '') + String(getAttr(node, 'componentkey') || '');
        if (!nodeIdAttr) continue;
      }

      const rawIdAttr = String(getAttr(node, 'id') || '');
      const rawKeyAttr = String(getAttr(node, 'componentkey') || '');
      const rawDataId = String(getAttr(node, 'data-id') || getAttr(node, 'data-urn') || '');
      let commentId = '';
      if (rawIdAttr.startsWith('replaceableComment_')) {
        commentId = rawIdAttr.slice('replaceableComment_'.length);
      } else if (rawKeyAttr.startsWith('CommentComponentReference_')) {
        commentId = rawKeyAttr.slice('CommentComponentReference_'.length);
      } else if (rawDataId) {
        commentId = rawDataId;
      }

      const cActorLink = [...node.querySelectorAll('a[href]')].find(a => visible(a) && isEntityLink(a));
      const cEntity = cActorLink ? isEntityLink(cActorLink) : null;
      const cNameEl = node.querySelector('.comments-post-meta__name-text, .comments-comment-meta__description-title, .comments-post-meta__name span[aria-hidden="true"]');
      const cAuthorName = truncate(
        clean(cNameEl || cActorLink?.querySelector('p, span') || cActorLink)
          .split('\n')[0]
          .replace(/\s*[·•]\s*(?:1st|2nd|3rd|\d+(?:st|nd|rd|th))\+?$/i, '')
          .trim(),
        300
      );
      const cHeadlineEl = node.querySelector('.comments-post-meta__headline, .comments-comment-meta__description-subtitle');
      let cAuthorHeadline = truncate(clean(cHeadlineEl), 500);
      const cAuthorURL = cEntity ? cEntity.url : '';

      const cTimeEl = node.querySelector('time, .comments-comment-item__timestamp, .comments-comment-meta__data');
      let cPublished = extractTimeLabel(clean(cTimeEl)) || truncate(clean(cTimeEl), 100);

      const cBox = [...node.querySelectorAll(
        '.comments-comment-item__main-content, .comments-comment-entity__content, [data-testid="expandable-text-box"], .update-components-text'
      )].find(visible);
      let cText = cBox ? cleanMultiline(cBox) : '';

      if (!cText) {
        const bodyCandidates = [...node.querySelectorAll('p, span')]
          .filter(el => visible(el) && !closestNode(el, n => n === cActorLink, node))
          .map(cleanMultiline)
          .filter(t => t && t !== cAuthorName && t !== cAuthorHeadline && !extractTimeLabel(t) &&
            !/^(?:like|reply|me gusta|responder|author|autor)$/i.test(t));
        if (bodyCandidates.length) {
          cText = bodyCandidates[bodyCandidates.length - 1];
        }
      }
      cText = truncate(cText, 10000);

      if (!cPublished) {
        for (const el of [...node.querySelectorAll('p, span, time')].filter(visible)) {
          const t = extractTimeLabel(clean(el));
          if (t) {
            cPublished = truncate(t, 100);
            break;
          }
        }
      }
      if (!cAuthorHeadline && cActorLink) {
        const metaRoot = cActorLink.parentElement?.parentElement || cActorLink.parentElement || node;
        for (const el of [...metaRoot.querySelectorAll('p, span')].filter(visible)) {
          if (closestNode(el, n => n === cActorLink, metaRoot)) continue;
          const line = clean(el);
          if (!line || line === cAuthorName || line === cText || extractTimeLabel(line)) continue;
          if (/^(?:author|autor|like|reply|me gusta|responder)$/i.test(line)) continue;
          cAuthorHeadline = truncate(line, 500);
          break;
        }
      }

      if (!cText && !cAuthorName) continue;
      const dedupeKey = commentId ? `id:${commentId}` : `body:${cAuthorName}\0${cText}`;
      if (seenComments.has(dedupeKey)) continue;
      seenComments.add(dedupeKey);

      comments.push({
        ...(commentId ? {id: truncate(commentId, 200)} : {}),
        ...(cAuthorName ? {author_name: cAuthorName} : {}),
        ...(cAuthorHeadline ? {author_headline: cAuthorHeadline} : {}),
        ...(cAuthorURL ? {author_url: cAuthorURL} : {}),
        text: cText,
        ...(cPublished ? {published_label: cPublished} : {}),
      });
    }
  }

  const author = authorName ? {
    name: authorName,
    ...(authorHeadline ? {headline: authorHeadline} : {}),
    ...(authorURL ? {url: authorURL} : {}),
    ...(authorType ? {entity_type: authorType} : {}),
  } : undefined;

  return {
    found: true,
    id: truncate(id || urn || location.pathname, 200),
    ...(urn ? {urn: truncate(urn, 200)} : {}),
    url: truncate(location.href, 2048),
    ...(author ? {author} : {}),
    ...(text ? {text} : {}),
    ...(publishedLabel ? {published_label: publishedLabel} : {}),
    ...(reactionsCount !== undefined ? {reactions_count: reactionsCount} : {}),
    ...(commentsCount !== undefined ? {comments_count: commentsCount} : {}),
    ...(repostsCount !== undefined ? {reposts_count: repostsCount} : {}),
    ...(mediaURLs.length ? {media_urls: mediaURLs} : {}),
    comments,
  };
}
