// Extracts conversation summaries from https://www.linkedin.com/messaging/.
// Returns { items, empty? } or null while loading or off-route.
(opts = {}) => {
  if (!/^\/messaging(\/|$)/i.test(location.pathname)) return null;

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

  const emptyStateVisible = () => {
    if (document.querySelector('.msg-conversations-container__empty-state, .artdeco-empty-state, [data-testid="empty-state"]')) {
      return true;
    }
    return [...document.querySelectorAll('main h1, main h2, main h3, main p, [role="main"] h1, [role="main"] h2, [role="main"] h3, [role="main"] p')]
      .some(el => visible(el) && /^(?:no messages|no conversations|you don'?t have any messages|no tienes mensajes|sin mensajes|no hay conversaciones)[.!]?$/i.test(clean(el)));
  };

  const list = document.querySelector('ul.msg-conversations-container__conversations-list');
  if (!list) {
    return emptyStateVisible() ? {items: [], empty: true} : null;
  }

  const listItems = [...list.querySelectorAll(':scope > li.msg-conversation-listitem')];
  if (listItems.length === 0) {
    return emptyStateVisible() ? {items: [], empty: true} : null;
  }

  const items = [];
  const seen = new Set();

  for (const li of listItems) {
    if (!visible(li)) continue;
    const card = li.querySelector('.msg-conversation-card') || li;
    const occluded = hasClass(li, 'msg-conversation-card--occluded') ||
      hasClass(card, 'msg-conversation-card--occluded') ||
      Boolean(li.querySelector('.msg-conversation-card--occluded'));
    const rawText = clean(li);
    if (occluded && !rawText) continue;
    if (!rawText) continue;

    const participants = truncate(clean(li.querySelector('h3.msg-conversation-listitem__participant-names')), 300);
    const snippet = truncate(clean(li.querySelector('p.msg-conversation-card__message-snippet')), 1000);
    if (!participants && !snippet) continue;
    if (!participants) continue;

    const urnEl = li.querySelector('[data-entity-urn]');
    const id = truncate(
      (card.getAttribute('data-entity-urn') || '').trim() ||
      (li.getAttribute('data-entity-urn') || '').trim() ||
      (urnEl?.getAttribute?.('data-entity-urn') || '').trim() ||
      (card.getAttribute('id') || '').trim() ||
      (li.getAttribute('id') || '').trim(),
      256
    );
    if (!id || seen.has(id)) continue;
    seen.add(id);

    const timestampLabel = truncate(clean(li.querySelector('time.msg-conversation-listitem__time-stamp')), 100);
    const liClass = li.getAttribute('class') || '';
    const cardClass = card.getAttribute('class') || '';
    const unread = Boolean(li.querySelector('.msg-conversation-card__unread-count')) ||
      /\bunread\b/i.test(liClass) ||
      /\bunread\b/i.test(cardClass) ||
      Boolean(li.querySelector('[class*="unread"]'));

    items.push({
      id,
      participants,
      ...(timestampLabel ? {timestamp_label: timestampLabel} : {}),
      ...(snippet ? {snippet} : {}),
      unread,
    });
    if (items.length >= limit) break;
  }

  if (items.length === 0) {
    return emptyStateVisible() ? {items: [], empty: true} : null;
  }
  return {items};
}
