// Extracts connections or invitations from LinkedIn's My Network SDUI surfaces.
// opts = { mode: "connections"|"invitations", limit: number }
// Returns { items, empty? } or null while loading or off-route.
(opts = {}) => {
  const mode = typeof opts?.mode === 'string' ? opts.mode.trim() : '';
  if (mode !== 'connections' && mode !== 'invitations') return null;

  const rawLimit = opts?.limit;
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
  const visible = el => {
    if (!el || !el.getClientRects) return false;
    for (let node = el; node; node = node.parentElement) {
      const style = typeof getComputedStyle === 'function' ? getComputedStyle(node) : null;
      if (style && (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse' ||
          Number.parseFloat(style.opacity) === 0)) {
        return false;
      }
    }
    if (el.getClientRects().length) return true;
    const style = typeof getComputedStyle === 'function' ? getComputedStyle(el) : null;
    if (style && style.display === 'contents') {
      return [...(el.children || [])].some(visible);
    }
    return false;
  };

  const main = document.querySelector('main#workspace') || document.querySelector('main, [role="main"]');
  if (!main) return null;

  const validSlugRe = /^[A-Za-z0-9][A-Za-z0-9-]{0,99}$/;
  const isLinkedInURL = parsed => parsed.protocol === 'https:' &&
    (parsed.hostname === 'linkedin.com' || parsed.hostname.endsWith('.linkedin.com'));

  const parseProfileAnchor = anchor => {
    const rawHref = anchor.getAttribute('href') || anchor.href || '';
    try {
      const parsed = new URL(rawHref, location.origin);
      if (parsed.origin !== location.origin && !isLinkedInURL(parsed)) return null;
      const m = parsed.pathname.match(/^\/in\/([^/?#]+)(?:\/.*)?$/);
      if (!m) return null;
      const rawSlug = m[1];
      const slug = validSlugRe.test(rawSlug) ? rawSlug : '';
      return {
        slug,
        profileURL: `https://www.linkedin.com/in/${slug || rawSlug}/`,
      };
    } catch {
      return null;
    }
  };

  const extractProfile = card => {
    for (const anchor of card.querySelectorAll('a[href]')) {
      if (!visible(anchor)) continue;
      const profile = parseProfileAnchor(anchor);
      if (profile) {
        return {
          ...profile,
          anchor,
        };
      }
    }
    return null;
  };

  const firstTextAnchor = card => {
    const matches = [];
    for (const anchor of card.querySelectorAll('a[href]')) {
      if (!visible(anchor)) continue;
      const profile = parseProfileAnchor(anchor);
      if (!profile) continue;
      const labelNode = [...anchor.querySelectorAll('p, strong, span')].find(el => visible(el) && clean(el));
      const label = clean(labelNode) || clean(anchor);
      if (label) {
        return {...profile, name: label};
      }
      matches.push(profile);
    }
    return matches[0] ? {...matches[0], name: ''} : null;
  };

  const hasEmptyState = re => {
    if (main.querySelector('[data-testid="empty-state"], .artdeco-empty-state, .mn-connections__empty-state, .mn-invitation-manager__empty-state')) {
      return true;
    }
    return [...main.querySelectorAll('h1, h2, h3, h4, p, span, [role="heading"]')].some(el => visible(el) && re.test(clean(el)));
  };

  if (mode === 'connections') {
    if (!/^\/mynetwork\/invite-connect\/connections\/?$/i.test(location.pathname)) return null;

    const column = main.querySelector('div[data-testid="lazy-column"]');
    let cards = column ? [...column.querySelectorAll('div[componentkey^="ConnectionCard_"]')] : [];
    if (cards.length === 0) cards = [...main.querySelectorAll('div[componentkey^="ConnectionCard_"]')];
    if (cards.length === 0) cards = [...main.querySelectorAll('.mn-connection-card')];

    const emptyRe = /^(?:you don'?t have any connections yet|no connections|no tienes contactos|a[uú]n no tienes contactos|0\s+(?:connections|contactos))[.!]?$/i;
    if (cards.length === 0) {
      return hasEmptyState(emptyRe) ? {items: [], empty: true} : null;
    }

    const connectedRe = /^(?:connected\s+(?:on\s+)?|conectado\s+(?:el\s+)?|hace\s+\d+)/i;
    const actionRe = /^(?:message|mensaje|remove connection|eliminar contacto|more actions)$/i;
    const items = [];
    const seen = new Set();
    let hadNonEmptyCard = false;

    for (const card of cards) {
      if (!visible(card)) continue;
      if (!clean(card)) continue;
      hadNonEmptyCard = true;

      const profile = firstTextAnchor(card) || extractProfile(card);
      if (!profile || !profile.slug) continue;

      const key = profile.slug.toLowerCase();
      if (seen.has(key)) continue;

      const explicitName = clean(card.querySelector('.mn-connection-card__name'));
      const name = truncate(explicitName || profile.name, 200);
      if (!name) continue;
      seen.add(key);

      let connectedLabel = clean(card.querySelector('time, .time-badge, .mn-connection-card__connected-time'));
      if (!connectedLabel) {
        const timeNode = [...card.querySelectorAll('p, span')].find(el => visible(el) && connectedRe.test(clean(el)));
        if (timeNode) connectedLabel = clean(timeNode);
      }

      let headline = clean(card.querySelector('.mn-connection-card__occupation'));
      if (!headline) {
        for (const candidate of card.querySelectorAll('p, span')) {
          if (!visible(candidate) || candidate.closest('button')) continue;
          const t = clean(candidate);
          if (!t || t === name || t === connectedLabel || actionRe.test(t) || connectedRe.test(t)) continue;
          headline = t;
          break;
        }
      }

      items.push({
        slug: profile.slug,
        name,
        ...(headline ? {headline: truncate(headline, 500)} : {}),
        ...(connectedLabel ? {connected_label: truncate(connectedLabel, 120)} : {}),
        profile_url: profile.profileURL,
      });
      if (items.length >= limit) break;
    }

    if (items.length === 0) {
      return hasEmptyState(emptyRe) && !hadNonEmptyCard ? {items: [], empty: true} : null;
    }
    return {items};
  }

  // mode === 'invitations'
  if (!/^\/mynetwork\/invitation-manager(?:\/(?:received|sent))?\/?$/i.test(location.pathname)) return null;

  // Strictly match invitation_manager_row_ cards and never PYMK cards (ConnectButtonstate:invitation:).
  const cards = [...main.querySelectorAll('[componentkey^="invitation_manager_row_"]')].filter(card => {
    const key = card.getAttribute('componentkey') || '';
    if (!key.startsWith('invitation_manager_row_')) return false;
    return !card.closest('[componentkey^="ConnectButtonstate:invitation:"]') &&
      !card.querySelector('[componentkey^="ConnectButtonstate:invitation:"]');
  });

  const emptyRe = /^(?:no (?:new |pending |sent )?invitations(?: yet)?|no invitations sent|you (?:have no|don'?t have any|haven'?t sent any) (?:pending |sent )?invitations(?: yet)?|0 (?:pending |sent )?invitations|no (?:tienes|hay) invitaciones(?: pendientes| enviadas)?|sin invitaciones(?: pendientes| enviadas)?|(?:a[uú]n )?no (?:tienes|has enviado) (?:ninguna )?invitaci[oó]n(?:es)?|0 invitaciones(?: pendientes| enviadas)?)[.!]?$/i;
  if (cards.length === 0) {
    return hasEmptyState(emptyRe) ? {items: [], empty: true} : null;
  }

  const sentRe = /^(?:sent\s+|received\s+|enviad[ao]\s+|recibid[ao]\s+|hace\s+\d+|\d+\s*(?:min|m|h|d|w|sem|mo|mes|y|yr|a[nñ]o)\w*(?:\s+ago)?)/i;
  const actionRe = /^(?:accept|ignore|withdraw|message|aceptar|ignorar|retirar|mensaje)$/i;
  const items = [];
  const seen = new Set();
  let hadNonEmptyCard = false;

  for (const card of cards) {
    if (!visible(card)) continue;
    if (!clean(card)) continue;
    hadNonEmptyCard = true;

    const compKey = (card.getAttribute('componentkey') || '').trim();
    const rawURN = (card.getAttribute('data-urn') || '').trim();
    const id = truncate(rawURN || compKey.replace(/^invitation_manager_row_/, '') || compKey, 256);
    if (!id || seen.has(id)) continue;

    const profile = firstTextAnchor(card) || extractProfile(card);
    const explicitName = clean(card.querySelector('.invitation-card__title'));
    let name = truncate(explicitName || profile?.name || '', 200);
    if (!name) {
      for (const anchor of card.querySelectorAll('a[href]')) {
        if (!visible(anchor)) continue;
        const label = clean(anchor);
        if (label && !actionRe.test(label)) {
          name = truncate(label, 200);
          break;
        }
      }
    }
    if (!name && profile?.anchor) {
      const containerText = clean(profile.anchor.closest('p, strong, span, h1, h2, h3'));
      if (containerText && !actionRe.test(containerText) && !sentRe.test(containerText)) {
        name = truncate(containerText, 200);
      }
    }
    if (!name) {
      for (const candidate of card.querySelectorAll('p, span, strong, h1, h2, h3')) {
        if (!visible(candidate) || candidate.closest('button')) continue;
        const t = clean(candidate);
        if (!t || actionRe.test(t) || sentRe.test(t)) continue;
        name = truncate(t, 200);
        break;
      }
    }
    if (!name) continue;
    seen.add(id);

    const message = clean(card.querySelector('.invitation-card__custom-message, [data-testid*="message"], blockquote'));
    let sentLabel = clean(card.querySelector('time, .time-badge'));
    if (!sentLabel) {
      const sentNode = [...card.querySelectorAll('p, span')].find(el => visible(el) && !el.closest('button') && sentRe.test(clean(el)));
      if (sentNode) sentLabel = clean(sentNode);
    }

    let headline = clean(card.querySelector('.invitation-card__subtitle'));
    if (!headline) {
      for (const candidate of card.querySelectorAll('p, span')) {
        if (!visible(candidate) || candidate.closest('button')) continue;
        const t = clean(candidate);
        if (!t || t === name || t === message || t === sentLabel || actionRe.test(t) || sentRe.test(t)) continue;
        headline = t;
        break;
      }
    }

    items.push({
      id,
      ...(profile?.slug ? {slug: profile.slug} : {}),
      name,
      ...(headline ? {headline: truncate(headline, 500)} : {}),
      ...(message ? {message: truncate(message, 2000)} : {}),
      ...(sentLabel ? {sent_label: truncate(sentLabel, 120)} : {}),
      ...(profile?.profileURL ? {profile_url: profile.profileURL} : {}),
    });
    if (items.length >= limit) break;
  }

  if (items.length === 0) {
    return hasEmptyState(emptyRe) && !hadNonEmptyCard ? {items: [], empty: true} : null;
  }
  return {items};
}
