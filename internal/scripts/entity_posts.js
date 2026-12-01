// Extracts recent posts from LinkedIn /in/{slug}/recent-activity/all/
// or /company/{slug}/posts/ pages (supporting both SDUI and classic DOM).
// Returns null while loading, {found: false} on 404/unavailable, and
// {found: true, empty: true, items: []} on empty activity pages.
(opts = {}) => {
  const limit = opts && Number.isInteger(opts.limit)
    ? Math.min(Math.max(opts.limit, 1), 30)
    : 10;

  const clean = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\s+/g, ' ')
    .trim();
  const cleanMultiline = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\r\n/g, '\n')
    .replace(/[ \t]+/g, ' ')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
  const truncate = (value, max) => Array.from(String(value || '')).slice(0, max).join('');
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

  const closestNode = (el, pred, stop) => {
    for (let cur = el; cur && cur !== stop; cur = cur.parentElement) {
      if (pred(cur)) return cur;
    }
    return null;
  };

  const unavailableRe = /^(?:this profile is not available|this profile is unavailable|this page is not available|company not found|profile not found|page not found|este perfil no está disponible|esta página no está disponible|página no encontrada)[.!]?$/i;

  if (/^\/(?:404|error\/404|in\/unavailable|company\/unavailable)\/?$/i.test(location.pathname)) {
    return {found: false};
  }
  if ([...document.querySelectorAll('h1, h2, [role="heading"]')].some(el => visible(el) && unavailableRe.test(clean(el)))) {
    return {found: false};
  }

  const isProfilePosts = /^\/in\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/recent-activity(?:\/all)?\/?$/i.test(location.pathname);
  const isCompanyPosts = /^\/company\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/posts\/?$/i.test(location.pathname);
  if (!isProfilePosts && !isCompanyPosts) {
    return null;
  }

  const main = [...document.querySelectorAll('main#workspace, main, [role="main"]')].find(visible);
  if (!main) return null;

  const lazyColumn = [...main.querySelectorAll('div[data-testid="lazy-column"]')].find(visible);
  const searchScope = lazyColumn || main;

  const cardSelector = [
    'div[role="listitem"][componentkey^="update-card-focus"]',
    '[componentkey^="update-card-focus"][role="listitem"]',
    '[componentkey^="update-card-focus"]',
    '.feed-shared-update-v2',
    '[data-urn]',
  ].join(', ');

  const isCardNode = el => {
    const key = String(getAttr(el, 'componentkey') || '');
    const cls = String(getAttr(el, 'class') || '').split(/\s+/);
    const urn = String(getAttr(el, 'data-urn') || '');
    return key.startsWith('update-card-focus') ||
      cls.includes('feed-shared-update-v2') ||
      /^urn:li:(?:activity|ugcPost|share):/i.test(urn);
  };

  const rawCards = [...searchScope.querySelectorAll(cardSelector)]
    .filter(el => visible(el) && isCardNode(el))
    .filter(el => !closestNode(el.parentElement, isCardNode, searchScope));

  if (!rawCards.length) {
    const emptyEl = [...main.querySelectorAll('.artdeco-empty-state, [data-test-id="empty-state"], .pv-recent-activity-detail__no-updates, .org-updates-empty-state')]
      .find(visible);
    const emptyTextRe = /(?:nothing to see for now|no posts yet|no recent activity|hasn't posted|has not posted|no hay publicaciones|sin actividad reciente|todavía no ha publicado)/i;
    const hasEmptyText = [...main.querySelectorAll('h1, h2, h3, p, span')]
      .some(el => visible(el) && emptyTextRe.test(clean(el)));
    if (emptyEl || hasEmptyText) {
      return {found: true, empty: true, url: truncate(location.href, 2048), items: []};
    }
    return null;
  }

  const timePattern = /^(?:hace\s+)?\d+\s*(?:s|sec|min|m|h|hr|d|day|w|wk|sem|mo|mes|y|yr|año|week|month|year)s?(?:\s+ago)?$|^just now$|^ahora$/i;
  const extractTimeLabel = raw => {
    const parts = String(raw || '').split(/[·•]/).map(s => s.trim()).filter(Boolean);
    return parts.find(p => timePattern.test(p)) || '';
  };

  const isEntityLink = a => {
    const raw = String(getAttr(a, 'href') || '');
    if (!raw) return '';
    try {
      const u = new URL(raw, location.origin);
      if (u.origin !== location.origin) return '';
      if (/^\/(?:in|company)\/[A-Za-z0-9][A-Za-z0-9-]{0,99}\/?$/i.test(u.pathname)) {
        return `${u.origin}${u.pathname}`;
      }
      return '';
    } catch {
      return '';
    }
  };

  const isPostLink = a => {
    const raw = String(getAttr(a, 'href') || '');
    if (!raw) return '';
    try {
      const u = new URL(raw, location.origin);
      if (u.origin !== location.origin) return '';
      if (/^\/(?:feed\/update|posts)\//i.test(u.pathname)) {
        return `${u.origin}${u.pathname}`;
      }
      return '';
    } catch {
      return '';
    }
  };

  const items = [];
  const seen = new Set();

  for (const card of rawCards) {
    if (items.length >= limit) break;

    let urn = '';
    const urnAttr = String(getAttr(card, 'data-urn') || '');
    if (/^urn:li:(?:activity|ugcPost|share):[A-Za-z0-9_-]+$/i.test(urnAttr)) {
      urn = urnAttr;
    } else {
      const innerUrn = card.querySelector('[data-urn]');
      const val = String(getAttr(innerUrn, 'data-urn') || '');
      if (/^urn:li:(?:activity|ugcPost|share):[A-Za-z0-9_-]+$/i.test(val)) {
        urn = val;
      }
    }

    const postLinkEl = [...card.querySelectorAll('a[href]')].find(a => visible(a) && Boolean(isPostLink(a)));
    let postURL = postLinkEl ? isPostLink(postLinkEl) : '';
    if (!urn && postURL) {
      const m = postURL.match(/\/feed\/update\/(urn:li:(?:activity|ugcPost|share):[A-Za-z0-9_-]+)/i);
      if (m) urn = m[1];
    }
    if (!postURL && urn) {
      postURL = `${location.origin}/feed/update/${urn}/`;
    }

    let id = '';
    if (urn) {
      const m = urn.match(/^urn:li:(?:activity|ugcPost|share):([A-Za-z0-9_-]+)$/i);
      if (m) id = m[1];
    }
    if (!id && postURL) {
      const slugMatch = postURL.match(/\/posts\/([^/?#]+)/i);
      if (slugMatch) {
        const embedded = slugMatch[1].match(/(?:activity|ugcPost|share)-(\d+)/i);
        id = embedded ? embedded[1] : slugMatch[1];
      }
    }
    if (!id) {
      const key = String(getAttr(card, 'componentkey') || '');
      const keyMatch = key.match(/^update-card-focus([A-Za-z0-9_-]+?)(?:FeedType_[A-Z_]+)?$/);
      if (keyMatch) id = keyMatch[1];
    }

    const box = [...card.querySelectorAll(
      'span[data-testid="expandable-text-box"], [data-testid="expandable-text-box"], .feed-shared-update-v2__description, .update-components-text, .feed-shared-text'
    )].find(visible);

    const docOrder = [];
    const walkOrder = node => {
      docOrder.push(node);
      for (const ch of (node.children || [])) walkOrder(ch);
    };
    walkOrder(card);
    const orderMap = new Map(docOrder.map((n, idx) => [n, idx]));
    const isAheadOfBox = el => !box || (orderMap.get(el) ?? Infinity) < (orderMap.get(box) ?? Infinity);

    const actorRoot = [...card.querySelectorAll('.update-components-actor__container, .update-components-actor, .feed-shared-actor')]
      .find(visible);
    let authorName = '';
    let authorURL = '';
    if (actorRoot) {
      const nameEl = actorRoot.querySelector('.update-components-actor__name span[aria-hidden="true"], .update-components-actor__name, .feed-shared-actor__name');
      const actorLink = [...actorRoot.querySelectorAll('a[href]')].find(a => visible(a) && Boolean(isEntityLink(a)));
      authorURL = actorLink ? isEntityLink(actorLink) : '';
      authorName = truncate(clean(nameEl || actorLink).split('\n')[0].replace(/\s*[·•]\s*(?:1st|2nd|3rd|\d+(?:st|nd|rd|th))\+?$/i, '').trim(), 300);
    } else {
      for (const a of [...card.querySelectorAll('a[href]')].filter(n => visible(n) && isAheadOfBox(n))) {
        const u = isEntityLink(a);
        if (!u) continue;
        const label = clean(a.querySelector('p, span') || a);
        if (!label) continue;
        authorURL = u;
        authorName = truncate(label.split('\n')[0].replace(/\s*[·•]\s*(?:1st|2nd|3rd|\d+(?:st|nd|rd|th))\+?$/i, '').trim(), 300);
        break;
      }
    }

    let text = '';
    if (box) {
      text = cleanMultiline(box);
      const expandBtn = box.querySelector('[data-testid="expandable-text-button"], .feed-shared-inline-show-more-text__see-more-less-toggle');
      const expandLabel = expandBtn && visible(expandBtn) ? clean(expandBtn) : '';
      if (expandLabel && text.endsWith(expandLabel)) {
        text = text.slice(0, -expandLabel.length).trimEnd();
      }
    } else {
      const paragraphs = [...card.querySelectorAll('p')]
        .filter(p => visible(p) && !(actorRoot && closestNode(p, n => n === actorRoot, card)) && !closestNode(p, n => n.tagName === 'A' && Boolean(isEntityLink(n)), card))
        .map(cleanMultiline)
        .filter(t => t && !extractTimeLabel(t) && !/^(?:promoted|promocionado|patrocinado|sponsored)$/i.test(t));
      if (paragraphs.length) {
        text = paragraphs.sort((a, b) => b.length - a.length)[0];
      }
    }
    text = truncate(text, 20000);

    if (!text && !authorName) continue;

    let publishedLabel = '';
    const timeEl = [...card.querySelectorAll('.update-components-actor__sub-description, .feed-shared-actor__sub-description, time')]
      .find(el => visible(el) && isAheadOfBox(el));
    if (timeEl) {
      publishedLabel = extractTimeLabel(clean(timeEl)) || truncate(clean(timeEl).split(/[·•]/)[0].trim(), 100);
    }
    if (!publishedLabel) {
      for (const el of [...card.querySelectorAll('p, span, time')].filter(n => visible(n) && isAheadOfBox(n))) {
        const t = extractTimeLabel(clean(el));
        if (t) {
          publishedLabel = truncate(t, 100);
          break;
        }
      }
    }

    let reactionsLabel = '';
    let commentsLabel = '';

    const rxEl = [...card.querySelectorAll('.social-details-social-counts__reactions-count, [data-test-id="social-actions__reaction-count"], button[aria-label*="reaction" i], button[aria-label*="reacci" i]')].find(visible);
    if (rxEl) reactionsLabel = truncate(clean(rxEl) || clean(getAttr(rxEl, 'aria-label')), 100);

    const cmEl = [...card.querySelectorAll('.social-details-social-counts__comments, button[aria-label*="comment" i], button[aria-label*="comentario" i], a[aria-label*="comment" i]')].find(visible);
    if (cmEl) commentsLabel = truncate(clean(cmEl) || clean(getAttr(cmEl, 'aria-label')), 100);

    for (const btn of card.querySelectorAll('button')) {
      if (!visible(btn)) continue;
      if (!reactionsLabel && btn.querySelector('svg[id="thumbs-up-outline-feed-compact"]')) {
        reactionsLabel = truncate(clean(btn), 100);
      } else if (!commentsLabel && btn.querySelector('svg[id="comment-outline-feed-compact"]')) {
        commentsLabel = truncate(clean(btn), 100);
      }
    }

    const dedupeKey = id || urn || `${authorName}\0${text}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);

    items.push({
      id: truncate(id || `post-${items.length + 1}`, 200),
      ...(urn ? {urn: truncate(urn, 200)} : {}),
      ...(postURL ? {url: truncate(postURL, 2048)} : {}),
      ...(authorName ? {author_name: authorName} : {}),
      ...(authorURL ? {author_url: authorURL} : {}),
      ...(text ? {text} : {}),
      ...(publishedLabel ? {published_label: publishedLabel} : {}),
      ...(reactionsLabel ? {reactions_label: reactionsLabel} : {}),
      ...(commentsLabel ? {comments_label: commentsLabel} : {}),
    });
  }

  return {
    found: true,
    url: truncate(location.href, 2048),
    items,
  };
}
