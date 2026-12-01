// Extracts school profile top card and <dl> overview fields from /school/{slug}/about/.
// Returns { found: true, ... }, { found: false } on 404/unavailable, or null while loading.
() => {
  const clean = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\s+/g, ' ')
    .trim();
  const cleanMultiline = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
    .replace(/\r\n/g, '\n')
    .trim();
  const truncate = (value, max) => Array.from(String(value || '')).slice(0, max).join('');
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
  const safeURL = (raw, allowedHost) => {
    if (!raw || typeof raw !== 'string') return '';
    const s = raw.trim();
    if (!s || s.startsWith('#')) return '';
    try {
      const u = new URL(s, location.origin);
      if (!['http:', 'https:'].includes(u.protocol) || u.username || u.password) return '';
      if (allowedHost && !allowedHost(u)) return '';
      return truncate(u.href, 2048);
    } catch {
      return '';
    }
  };
  const exactNumber = label => {
    const t = clean(label);
    if (!/^(?:\d+|\d{1,3}(?:[.,\u00a0\u202f ]\d{3})+)$/.test(t)) return undefined;
    const n = Number(t.replace(/\D/g, ''));
    return Number.isSafeInteger(n) ? n : undefined;
  };
  const licdnHost = u => /(^|\.)licdn\.com$/i.test(u.hostname);
  const hrefOf = el => el?.getAttribute?.('href') || el?.href || '';

  const unavailableRe = /^(?:this page is not available|this school is not available|school not found|page not found|esta página no está disponible|página no encontrada)[.!]?$/i;
  if (/^\/(?:404|error\/404|school\/unavailable|company\/unavailable)\/?$/i.test(location.pathname)) {
    return {found: false};
  }

  const match = location.pathname.match(/^\/school\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/about\/?$/i);
  if (!match) return null;

  const main = document.querySelector('main, [role="main"]');
  if (!main) return null;

  if ([...main.querySelectorAll('h1, h2')].some(el => visible(el) && unavailableRe.test(clean(el)))) {
    return {found: false};
  }

  const name = clean([...main.querySelectorAll('h1')].find(e => visible(e) && clean(e)));
  if (!name) return null;

  const overview = [...main.querySelectorAll('section')].find(e =>
    visible(e) && (/^(?:overview|resumen|acerca de|about)$/i.test(clean(e.querySelector(':scope > h2, h2'))) || Boolean(e.querySelector('dl')))
  );
  if (!overview) return null;

  const slug = match[1];
  const school = {
    found: true,
    slug,
    url: `https://www.linkedin.com/school/${slug}/`,
    name: truncate(name, 300),
  };

  const topCard = [...main.querySelectorAll('section.org-top-card, .org-top-card')].find(visible);
  const infoExtras = [];
  if (topCard) {
    const tagline = truncate(clean(topCard.querySelector('.org-top-card-summary__tagline')), 500);
    if (tagline) school.tagline = tagline;

    const logoEl = topCard.querySelector('img.org-top-card-primary-content__logo') || topCard.querySelector('img');
    const logoURL = safeURL(logoEl?.getAttribute?.('src') || logoEl?.src, licdnHost);
    if (logoURL) school.logo_url = logoURL;

    for (const item of topCard.querySelectorAll('.org-top-card-summary-info-list__info-item')) {
      if (!visible(item)) continue;
      const text = clean(item);
      if (!text) continue;
      if (/\b(?:seguidores|followers)\b/i.test(text)) {
        if (!school.followers_label) school.followers_label = truncate(text, 120);
      } else if (/\b(?:alumni|exalumnos|antiguos alumnos)\b/i.test(text) ||
          Boolean(item.querySelector('a[href*="/alumni/"]'))) {
        const am = text.match(/^([\d.,\u00a0\u202f ]+)\s+(?:alumni|exalumnos|antiguos alumnos)\b/i);
        if (am) {
          const count = exactNumber(am[1]);
          if (count !== undefined && school.alumni_count === undefined) school.alumni_count = count;
        }
      } else {
        infoExtras.push(text);
      }
    }
  }

  const description = truncate(cleanMultiline(overview.querySelector(':scope > p')), 16000);
  if (description) school.description = description;

  const labels = new Map([
    ['website', 'website'], ['sitio web', 'website'],
    ['industry', 'industry'], ['sector', 'industry'],
    ['company size', 'size'], ['school size', 'size'],
    ['tamaño de la empresa', 'size'], ['tamano de la empresa', 'size'],
    ['tamaño de la institución', 'size'], ['tamano de la institucion', 'size'],
    ['tamaño', 'size'], ['size', 'size'],
    ['alumni', 'alumni'], ['exalumnos', 'alumni'], ['antiguos alumnos', 'alumni'],
    ['headquarters', 'headquarters'], ['sede', 'headquarters'], ['location', 'headquarters'], ['ubicación', 'headquarters'], ['ubicacion', 'headquarters'],
    ['founded', 'founded'], ['fundación', 'founded'], ['fundacion', 'founded'], ['fundada', 'founded'],
    ['specialties', 'specialties'], ['especialidades', 'specialties'],
  ]);

  for (const dt of overview.querySelectorAll('dl dt')) {
    const field = labels.get(clean(dt.querySelector('h3') || dt).toLowerCase());
    if (!field) continue;
    for (let dd = dt.nextElementSibling; dd && dd.tagName === 'DD'; dd = dd.nextElementSibling) {
      if (field === 'website') {
        const a = dd.querySelector('a[href]');
        const url = safeURL(hrefOf(a));
        if (url && !school.website) school.website = url;
      } else if (field === 'alumni') {
        const am = clean(dd).match(/^([\d.,\u00a0\u202f ]+)(?:\s+(?:alumni|exalumnos|antiguos alumnos|associated members|miembros asociados))?\b/i);
        if (am) {
          const count = exactNumber(am[1]);
          if (count !== undefined && school.alumni_count === undefined) school.alumni_count = count;
        }
      } else if (field === 'size') {
        const rawText = clean(dd);
        if (!rawText) continue;
        const link = dd.querySelector('a');
        const alumniMatch = rawText.match(/^([\d.,\u00a0\u202f ]+)\s+(?:miembros asociados|associated members|alumni|exalumnos|antiguos alumnos)\b/i) ||
          (link && clean(link).match(/^([\d.,\u00a0\u202f ]+)\s+(?:miembros asociados|associated members|alumni|exalumnos|antiguos alumnos)\b/i));
        if (alumniMatch) {
          const count = exactNumber(alumniMatch[1]);
          if (count !== undefined && school.alumni_count === undefined) school.alumni_count = count;
        } else if (!school.size) {
          school.size = truncate(rawText, 200);
        }
      } else {
        const val = truncate(clean(dd), 2000);
        if (val && !school[field]) school[field] = val;
      }
    }
  }

  if (infoExtras.length === 2) {
    if (!school.industry) school.industry = truncate(infoExtras[0], 2000);
    if (!school.headquarters) school.headquarters = truncate(infoExtras[1], 2000);
  } else if (infoExtras.length === 1) {
    if (!school.industry && school.headquarters && infoExtras[0] !== school.headquarters) {
      school.industry = truncate(infoExtras[0], 2000);
    } else if (!school.headquarters && school.industry && infoExtras[0] !== school.industry) {
      school.headquarters = truncate(infoExtras[0], 2000);
    }
  }

  return school;
}
