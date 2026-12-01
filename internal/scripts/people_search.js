(query, requestedPage) => {
  const expectedQuery = String(query || '').trim();
  const page = Number(requestedPage);
  if (!/^\/search\/results\/people\/?$/.test(location.pathname) ||
      !expectedQuery || !Number.isInteger(page) || page < 1) return null;
  const url = new URL(location.href);
  if (url.searchParams.get('keywords') !== expectedQuery ||
      Number(url.searchParams.get('page') || 1) !== page) return null;
  let currentCompanyID = '';
  const currentCompany = url.searchParams.get('currentCompany');
  if (currentCompany !== null) {
    let companyIDs;
    try { companyIDs = JSON.parse(currentCompany); } catch { return null; }
    if (!Array.isArray(companyIDs) || companyIDs.length !== 1 ||
        typeof companyIDs[0] !== 'string' || !/^[1-9][0-9]{0,19}$/.test(companyIDs[0])) return null;
    currentCompanyID = companyIDs[0];
  }
  const companyEvidence = currentCompanyID ? {current_company_id: currentCompanyID} : {};
  let geoID = '';
  const geoUrn = url.searchParams.get('geoUrn');
  if (geoUrn !== null) {
    let geoIDs;
    try { geoIDs = JSON.parse(geoUrn); } catch { return null; }
    if (!Array.isArray(geoIDs) || geoIDs.length !== 1 ||
        typeof geoIDs[0] !== 'string' || !/^[1-9][0-9]{0,11}$/.test(geoIDs[0])) return null;
    geoID = geoIDs[0];
  }
  const geoEvidence = geoID ? {geo_id: geoID} : {};

  const visible = el => Boolean(el && el.getClientRects?.().length);
  const main = document.querySelector('main, [role="main"]');
  if (!main) return null;
  const emptyHeading = [...main.querySelectorAll('h1, h2')].find(el =>
    visible(el) && /^(?:no se han encontrado resultados|no results found)[.!]?$/i.test((el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim()));
  const pageButtons = [...main.querySelectorAll('button[aria-current]')].filter(visible);
  const current = pageButtons.find(button => button.getAttribute('aria-current') === 'true');
  const currentPage = current && (current.getAttribute('aria-label') || '').match(/^(?:página|page)\s+(\d+)$/i);
  if (emptyHeading) {
    if ((current && (!currentPage || Number(currentPage[1]) !== page)) || (!current && page !== 1)) return null;
    return {query: expectedQuery, people: [], empty: true, page, has_next: false, ...companyEvidence, ...geoEvidence};
  }
  if (!currentPage || Number(currentPage[1]) !== page) return null;

  const people = [];
  const seen = new Set();
  for (const item of [...main.querySelectorAll('[role="list"] [role="listitem"]')].filter(visible)) {
    const link = [...item.querySelectorAll('a[href*="/in/"]')].find(anchor => {
      if (!visible(anchor)) return false;
      try {
        const target = new URL(anchor.getAttribute('href') || anchor.href, location.origin);
        return target.origin === location.origin && /^\/in\/[A-Za-z0-9][A-Za-z0-9-]{0,99}\/?$/.test(target.pathname);
      } catch { return false; }
    });
    if (!link) continue;
    const target = new URL(link.getAttribute('href') || link.href, location.origin);
    const slug = target.pathname.match(/^\/in\/([^/]+)/)?.[1];
    if (!slug || seen.has(slug.toLowerCase())) continue;
    const nameNode = [...link.querySelectorAll('p')].find(visible);
    const name = (nameNode ? nameNode.innerText || nameNode.textContent : link.innerText || link.textContent || '')
      .replace(/\s+/g, ' ').trim();
    if (!name) continue;
    seen.add(slug.toLowerCase());
    people.push({name: name.slice(0, 300), slug, url: `https://www.linkedin.com/in/${slug}/`});
  }
  if (!people.length) return null; // Could be a loading skeleton; only a verified heading means empty.

  const next = [...main.querySelectorAll('button')].find(button => {
    const label = (button.getAttribute('aria-label') || button.innerText || '').replace(/\s+/g, ' ').trim();
    return visible(button) && /^(?:siguiente|next)$/i.test(label) && !button.disabled && button.getAttribute('aria-disabled') !== 'true';
  });
  return {query: expectedQuery, people, empty: false, page, has_next: page < 100 && Boolean(next), ...companyEvidence, ...geoEvidence};
}
