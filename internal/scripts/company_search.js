(query, requestedPage) => {
  const expectedQuery = String(query || '').trim();
  const page = Number(requestedPage);
  if (!/^\/search\/results\/companies\/?$/.test(location.pathname) ||
      !expectedQuery || !Number.isInteger(page) || page < 1) return null;
  const url = new URL(location.href);
  if (url.searchParams.get('keywords') !== expectedQuery ||
      Number(url.searchParams.get('page') || 1) !== page) return null;

  const visible = el => Boolean(el && el.getClientRects?.().length);
  const main = document.querySelector('main, [role="main"]');
  if (!main) return null;
  const emptyHeading = [...main.querySelectorAll('h1, h2')].find(el =>
    visible(el) && /^(?:no se han encontrado resultados|no results found)[.!]?$/i.test((el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim()));
  const current = [...main.querySelectorAll('button[aria-current]')].find(button =>
    visible(button) && button.getAttribute('aria-current') === 'true');
  const currentPage = current && (current.getAttribute('aria-label') || '').match(/^(?:página|page)\s+(\d+)$/i);
  if (emptyHeading) {
    if ((current && (!currentPage || Number(currentPage[1]) !== page)) || (!current && page !== 1)) return null;
    return {query: expectedQuery, companies: [], empty: true, page, has_next: false};
  }
  if (!currentPage || Number(currentPage[1]) !== page) return null;

  const companies = [];
  const seen = new Set();
  const resultSections = [...main.querySelectorAll('section')].filter(visible).map(section => ({
    section,
    items: [...section.querySelectorAll('[role="listitem"]')].filter(visible),
  })).filter(candidate => candidate.items.some(item => item.querySelector('a[href*="/company/"]')));
  resultSections.sort((a, b) => b.items.length - a.items.length);
  const resultSection = resultSections[0];
  if (!resultSection) return null;
  for (const item of resultSection.items) {
    const link = [...item.querySelectorAll('a[href*="/company/"]')].find(visible);
    if (!link) continue;
    let target;
    try { target = new URL(link.getAttribute('href') || link.href, location.origin); } catch { continue; }
    const match = target.origin === location.origin && target.pathname.match(/^\/company\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/?$/);
    if (!match || seen.has(match[1].toLowerCase())) continue;
    const nameNode = [...item.querySelectorAll('p')].find(visible);
    const name = nameNode ? (nameNode.innerText || nameNode.textContent || '').replace(/\s+/g, ' ').trim() : '';
    if (!name) continue;
    seen.add(match[1].toLowerCase());
    companies.push({name: name.slice(0, 300), slug: match[1], url: `https://www.linkedin.com/company/${match[1]}/`});
  }
  if (!companies.length) return null; // Missing cards without an explicit empty heading are not an empty result.

  const next = [...main.querySelectorAll('button')].find(button => {
    const label = (button.getAttribute('aria-label') || button.innerText || '').replace(/\s+/g, ' ').trim();
    return visible(button) && /^(?:siguiente|next)$/i.test(label) && !button.disabled && button.getAttribute('aria-disabled') !== 'true';
  });
  return {query: expectedQuery, companies, empty: false, page, has_next: page < 100 && Boolean(next)};
}
