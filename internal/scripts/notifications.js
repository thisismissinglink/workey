// Extracts notification items from https://www.linkedin.com/notifications/.
// Supports SDUI lazy-column cards and classic .nt-card fallback.
// Returns { items, empty? } or null while loading or off-route.
(opts = {}) => {
  if (!/^\/notifications(\/|$)/i.test(location.pathname)) return null;

  const rawLimit = typeof opts === 'number' ? opts : opts?.limit;
  let limit = 20;
  if (rawLimit !== undefined && rawLimit !== null && rawLimit !== 0) {
    const parsed = Number(rawLimit);
    if (!Number.isFinite(parsed) || parsed < 0) return null;
    limit = Math.min(Math.max(1, Math.trunc(parsed)), 50);
  }

  const clean = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\s+/g, ' ')
    .trim();
  const truncate = (value, max) => Array.from(String(value || '')).slice(0, max).join('');
  const hasClass = (el, name) => String(el?.getAttribute?.('class') || '').split(/\s+/).includes(name);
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

  const trackingParams = new Set(['trk', 'trkInfo', 'lipi', 'midToken', 'midSig', 'otpToken', 'refId']);
  const safeURL = raw => {
    if (!raw || typeof raw !== 'string') return '';
    const trimmed = raw.trim();
    if (!trimmed || trimmed.startsWith('#')) return '';
    try {
      const parsed = new URL(trimmed, location.origin);
      if (!['http:', 'https:'].includes(parsed.protocol) || parsed.username || parsed.password) return '';
      if (/(^|\.)linkedin\.com$/i.test(parsed.hostname)) {
        for (const key of [...parsed.searchParams.keys()]) {
          if (trackingParams.has(key)) parsed.searchParams.delete(key);
        }
      }
      return truncate(parsed.href, 2048);
    } catch {
      return '';
    }
  };

  const main = document.querySelector('main#workspace') || document.querySelector('main, [role="main"]');
  if (!main) return null;

  const column = main.querySelector('div[data-testid="lazy-column"]');
  let rawCards = column
    ? [...column.querySelectorAll(':scope > div > div[data-display-contents] > div[componentkey]')]
    : [];
  if (rawCards.length === 0) {
    rawCards = [...main.querySelectorAll('.nt-card')];
  }

  const emptyStateVisible = () => {
    if (main.querySelector('[data-testid="empty-state"], .nt-empty-state, .artdeco-empty-state')) {
      return true;
    }
    return [...main.querySelectorAll('h1, h2, h3, p')].some(el =>
      visible(el) && /^(?:no notifications|you(?:'|’)?re all caught up|no new notifications|no hay notificaciones|est[aá]s al d[ií]a|sin notificaciones)[.!]?$/i.test(clean(el))
    );
  };

  if (rawCards.length === 0) {
    return emptyStateVisible() ? {items: [], empty: true} : null;
  }

  const isPromoPath = pathname => /^\/(?:games|premium)(?:\/|$)/i.test(pathname);
  const isContentPath = pathname => /^\/(?:feed\/update|posts|pulse|events|jobs\/view|in|company|school)\//i.test(pathname);
  const timePattern = /^(?:now|just now|ahora|hace\s+\d+\s*\w+|\d+\s*(?:s|sec|m|min|h|hr|d|w|sem|mo|mes|y|yr|año|second|minute|hour|day|week|month|year)s?(?:\s+ago)?)$/i;

  const items = [];
  const seen = new Set();
  let hadNonEmptyCard = false;

  for (const card of rawCards) {
    if (!visible(card)) continue;
    const compKey = (card.getAttribute('componentkey') || '').trim();
    if (card.getAttribute('role') === 'separator' || hasClass(card, 'artdeco-divider') ||
        /^(?:divider|separator|spacer|empty)/i.test(compKey)) {
      continue;
    }

    const cardText = clean(card);
    if (!cardText) continue;
    hadNonEmptyCard = true;

    if (card.querySelector('[role="separator"], hr') && !card.querySelector('a[href], button') && cardText.length < 3) {
      continue;
    }

    // Skip promotional games/premium upsell cards when identifiable.
    const testID = card.getAttribute('data-testid') || '';
    if (/(?:^|_|-)(?:promo|upsell|premium|games?)(?:$|_|-|\d)/i.test(compKey) ||
        /(?:promo|upsell)/i.test(testID)) {
      continue;
    }
    if ([...card.querySelectorAll('p, span')].some(el => visible(el) && /^(?:promoted|promocionado|patrocinado)$/i.test(clean(el)))) {
      continue;
    }

    const links = [];
    for (const anchor of card.querySelectorAll('a[href]')) {
      const resolved = safeURL(anchor.getAttribute('href') || anchor.href);
      if (!resolved) continue;
      try {
        const parsed = new URL(resolved);
        if (/^\/notifications\/settings/i.test(parsed.pathname)) continue;
        links.push({url: resolved, pathname: parsed.pathname, hasText: Boolean(clean(anchor))});
      } catch {
        // Ignore unparseable links.
      }
    }

    const hasPromoLink = links.some(link => isPromoPath(link.pathname));
    const hasContentLink = links.some(link => isContentPath(link.pathname));
    if (hasPromoLink && !hasContentLink) {
      continue;
    }

    const id = truncate(
      compKey || (card.getAttribute('data-urn') || '').trim() || (card.getAttribute('id') || '').trim(),
      256
    );
    if (!id || seen.has(id)) continue;
    seen.add(id);

    const bestLink = links.find(link => isContentPath(link.pathname)) ||
      links.find(link => link.hasText) ||
      links[0];

    let timeLabel = '';
    const explicitTime = card.querySelector('time, [data-testid*="time"], [class*="time"]');
    if (explicitTime && visible(explicitTime)) {
      timeLabel = clean(explicitTime);
    }
    if (!timeLabel) {
      const timeCandidate = [...card.querySelectorAll('p, span')].find(el => visible(el) && timePattern.test(clean(el)));
      if (timeCandidate) timeLabel = clean(timeCandidate);
    }

    const cardClass = card.getAttribute('class') || '';
    const cardAria = card.getAttribute('aria-label') || '';
    const unread = hasClass(card, 'nt-card--unread') ||
      /\bunread\b/i.test(cardClass) ||
      card.getAttribute('data-unread') === 'true' ||
      /\b(?:unread|no le[ií]d[ao])\b/i.test(cardAria) ||
      Boolean(card.querySelector('.nt-card__unread-dot, [data-test-unread-dot], [data-testid*="unread"], [aria-label*="unread" i], [aria-label*="no leíd" i]'));

    items.push({
      id,
      text: truncate(cardText, 2000),
      ...(bestLink ? {url: bestLink.url} : {}),
      ...(timeLabel ? {time_label: truncate(timeLabel, 100)} : {}),
      ...(unread ? {unread: true} : {}),
    });
    if (items.length >= limit) break;
  }

  if (items.length === 0) {
    if (emptyStateVisible() || hadNonEmptyCard) {
      return {items: [], empty: true};
    }
    return null;
  }

  return {items};
}
