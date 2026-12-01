// Extracts associated member counts, insight bars, and visible people cards from
// LinkedIn's /company/{slug}/people/ page. Returns {found: false} on 404/unavailable
// and null while loading.
() => {
  const clean = value => (typeof value === 'string' ? value : value?.innerText || value?.textContent || '')
    .replace(/\s+/g, ' ')
    .trim();
  const truncate = (value, limit) => Array.from(String(value || '')).slice(0, limit).join('');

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

  const unavailableRe = /^(?:this page is not available|company not found|page not found|esta página no está disponible|página no encontrada)[.!]?$/i;
  if (/^\/(?:404|error\/404|company\/unavailable)\/?$/i.test(location.pathname)) {
    return {found: false};
  }
  if ([...document.querySelectorAll('h1, h2')].some(el => visible(el) && unavailableRe.test(clean(el)))) {
    return {found: false};
  }

  if (location.origin !== 'https://www.linkedin.com') return null;
  const match = location.pathname.match(/^\/company\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/people\/?$/i);
  if (!match) return null;

  const slug = match[1];
  const params = new URLSearchParams(location.search || '');
  const query = (params.get('keywords') || '').trim();
  const url = `${location.origin}${location.pathname}${location.search || ''}`;

  const main = document.querySelector('main#workspace, main, [role="main"]');
  if (!main || !visible(main)) return null;

  const isDescendant = (root, node) => {
    for (let cur = node; cur; cur = cur.parentElement) {
      if (cur === root) return true;
    }
    return false;
  };

  const parseCount = raw => {
    const t = clean(raw);
    if (!/^(?:\d+|\d{1,3}(?:[.,\u00a0\u202f ]\d{3})+)$/.test(t)) return undefined;
    const n = Number(t.replace(/\D/g, ''));
    return Number.isSafeInteger(n) ? n : undefined;
  };

  // Associated members heading/label
  let associatedMembersCount;
  let associatedMembersLabel = '';
  const membersRe = /^([\d.,\u00a0\u202f ]+)\s+(?:associated\s+members?|miembros?\s+asociados?)$/i;
  for (const el of main.querySelectorAll('h1, h2, h3, p, span')) {
    if (!visible(el)) continue;
    const text = clean(el);
    const m = text.match(membersRe);
    if (m) {
      const n = parseCount(m[1]);
      if (n !== undefined) associatedMembersCount = n;
      associatedMembersLabel = truncate(text, 200);
      break;
    }
  }

  // Insights (where they live, where they studied, what they do, etc.)
  const insights = [];
  const seenCategories = new Set();
  const parseInsightEntry = entry => {
    if (!visible(entry)) return null;
    const strongCountEl = [...entry.querySelectorAll('strong, [class*="count"]')].find(el => visible(el) && parseCount(clean(el)) !== undefined);
    if (strongCountEl) {
      const count = parseCount(clean(strongCountEl));
      const countText = clean(strongCountEl);
      const labelCandidate = [...entry.querySelectorAll('span, p, [class*="category"], [class*="label"]')]
        .filter(el => visible(el) && el !== strongCountEl && clean(el) && clean(el) !== countText)
        .map(el => clean(el))
        .find(Boolean) || clean(entry).replace(countText, '').trim();
      if (labelCandidate && count !== undefined) {
        return {label: truncate(labelCandidate, 200), count};
      }
    }
    const text = clean(entry);
    if (!text) return null;
    let m = text.match(/^([\d.,\u00a0\u202f ]+)\s+(.+)$/);
    if (m) {
      const count = parseCount(m[1]);
      const label = clean(m[2]);
      if (count !== undefined && label && !/^\d+$/.test(label)) {
        return {label: truncate(label, 200), count};
      }
    }
    m = text.match(/^(.+?)\s*\(?([\d.,\u00a0\u202f ]+)\)?$/);
    if (m) {
      const count = parseCount(m[2]);
      const label = clean(m[1]);
      if (count !== undefined && label && !/^\d+$/.test(label)) {
        return {label: truncate(label, 200), count};
      }
    }
    return null;
  };

  const insightContainers = [...main.querySelectorAll('.insight-container, .org-people-bar-graph-module__organization, section, .artdeco-card')]
    .filter(visible);
  for (const container of insightContainers) {
    if (container.querySelector('a[href*="/in/"]')) continue;
    const categoryEl = [...container.querySelectorAll('h2, h3, h4, .t-16, .t-bold')]
      .find(el => visible(el) && clean(el) && !membersRe.test(clean(el)));
    const category = truncate(clean(categoryEl), 200);
    if (!category || seenCategories.has(category.toLowerCase())) continue;

    const barEls = [...container.querySelectorAll('.org-people-bar-graph-element, [class*="bar-graph-element"], button')]
      .filter(visible);
    if (!barEls.length) continue;

    const entries = [];
    const seenLabels = new Set();
    for (const bar of barEls) {
      const parsed = parseInsightEntry(bar);
      if (!parsed || seenLabels.has(parsed.label.toLowerCase())) continue;
      seenLabels.add(parsed.label.toLowerCase());
      entries.push(parsed);
      if (entries.length >= 50) break;
    }
    if (entries.length > 0) {
      seenCategories.add(category.toLowerCase());
      insights.push({category, entries});
      if (insights.length >= 20) break;
    }
  }

  // People cards
  const parseProfileAnchor = a => {
    const raw = a.getAttribute('href') || a.href || '';
    if (!raw) return null;
    try {
      const u = new URL(raw, location.origin);
      if (u.origin !== location.origin) return null;
      const m = u.pathname.match(/^\/in\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/?$/);
      if (!m) return null;
      return {slug: m[1], profile_url: `${location.origin}/in/${m[1]}/`};
    } catch {
      return null;
    }
  };

  const distinctSlugs = el => {
    const slugs = new Set();
    for (const a of el.querySelectorAll('a[href*="/in/"]')) {
      const parsed = parseProfileAnchor(a);
      if (parsed) slugs.add(parsed.slug.toLowerCase());
    }
    return slugs;
  };

  const findCardRoot = (anchor, slugLower) => {
    const semantic = anchor.closest?.('li.org-people-profile-card__profile-card-spacing, .org-people-profile-card, [role="listitem"], li, article');
    if (semantic && semantic !== main && isDescendant(main, semantic)) {
      const slugs = distinctSlugs(semantic);
      if (slugs.size === 1 && slugs.has(slugLower)) return semantic;
    }
    let best = anchor;
    for (let cur = anchor.parentElement; cur && cur !== main; cur = cur.parentElement) {
      const slugs = distinctSlugs(cur);
      if (slugs.size > 1) break;
      best = cur;
    }
    return best;
  };

  const noiseLineRe = /^(?:connect|conectar|follow|seguir|message|mensaje|pending|pendiente|1st|2nd|3rd|3rd\+|\d+(?:st|nd|rd)\+?\s+degree(?:\s+connection)?|[\d.,]+\s+mutual\s+connections?|[\d.,]+\s+contactos?\s+en\s+común|view\s+profile|ver\s+perfil)$/i;
  const degreeSuffixRe = /\s*[·•]\s*(?:1st|2nd|3rd\+?|\d+(?:\.\w+)?)$/i;

  const readLines = root => {
    const raw = (root.innerText || root.textContent || '').replace(/\r\n/g, '\n');
    const lines = [];
    const seen = new Set();
    for (const part of raw.split('\n')) {
      const line = clean(part);
      if (!line || /^[·•|,/]+$/.test(line) || noiseLineRe.test(line)) continue;
      if (!seen.has(line)) {
        seen.add(line);
        lines.push(line);
      }
    }
    return lines;
  };

  const people = [];
  const seenSlugs = new Set();
  for (const anchor of [...main.querySelectorAll('a[href*="/in/"]')].filter(visible)) {
    const info = parseProfileAnchor(anchor);
    if (!info) continue;
    const slugLower = info.slug.toLowerCase();
    if (seenSlugs.has(slugLower)) continue;

    const card = findCardRoot(anchor, slugLower);
    const buttonTexts = new Set(
      [...card.querySelectorAll('button')].filter(visible).map(b => clean(b)).filter(Boolean)
    );
    const cardLines = readLines(card).filter(line => !buttonTexts.has(line));

    const explicitNameEl = [...card.querySelectorAll('.org-people-profile-card__profile-title, .artdeco-entity-lockup__title, h3, h4')]
      .find(el => visible(el) && clean(el));
    const namedAnchor = [...card.querySelectorAll('a[href*="/in/"]')]
      .filter(visible)
      .find(a => parseProfileAnchor(a)?.slug.toLowerCase() === slugLower && readLines(a).length > 0);
    const rawName = clean(explicitNameEl) || (namedAnchor ? readLines(namedAnchor)[0] : '') || cardLines[0] || '';
    const name = truncate(rawName.replace(degreeSuffixRe, '').trim(), 300);
    if (!name) continue;

    let headline = clean(
      [...card.querySelectorAll('.artdeco-entity-lockup__subtitle, [data-testid*="headline"], .lt-line-clamp--multi-line')]
        .find(el => visible(el) && clean(el))
    );
    let locationText = clean(
      [...card.querySelectorAll('.artdeco-entity-lockup__caption, [data-testid*="location"]')]
        .find(el => visible(el) && clean(el))
    );

    const used = new Set([rawName, name, headline, locationText].filter(Boolean));
    for (const line of cardLines) {
      if (used.has(line) || line.replace(degreeSuffixRe, '').trim() === name) continue;
      if (!headline) {
        headline = line;
        used.add(line);
        continue;
      }
      if (!locationText) {
        locationText = line;
        used.add(line);
        break;
      }
    }

    seenSlugs.add(slugLower);
    people.push({
      name,
      ...(headline ? {headline: truncate(headline, 500)} : {}),
      slug: info.slug,
      profile_url: info.profile_url,
      ...(locationText ? {location: truncate(locationText, 300)} : {}),
    });
    if (people.length >= 200) break;
  }

  const emptyRe = /(?:no\s+people\s+found|no\s+results\s+found|no\s+se\s+han\s+encontrado\s+resultados|0\s+(?:associated\s+members?|miembros?\s+asociados?))/i;
  const hasEmptySignal = [...main.querySelectorAll('h1, h2, h3, p')].some(el => visible(el) && emptyRe.test(clean(el)));
  const isRendered = people.length > 0 || insights.length > 0 || associatedMembersCount !== undefined ||
    Boolean(associatedMembersLabel) || hasEmptySignal;
  if (!isRendered) return null;

  return {
    found: true,
    slug,
    url,
    ...(query ? {query} : {}),
    ...(associatedMembersCount !== undefined ? {associated_members_count: associatedMembersCount} : {}),
    ...(associatedMembersLabel ? {associated_members_label: associatedMembersLabel} : {}),
    insights,
    people,
  };
}
