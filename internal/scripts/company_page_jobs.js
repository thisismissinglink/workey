// Extracts only the visible recent-jobs module on /company/{slug}/jobs/.
// This is a partial company-page view and may contain affiliated-company jobs.
(() => {
  const clean = value => (value || '').replace(/\s+/g, ' ').trim();
  const limitText = (value, max) => Array.from(clean(value)).slice(0, max).join('');
  const visible = el => el.getClientRects().length > 0;
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  return async (targetSlug, targetPage) => {
    const findRoot = () => {
      if (location.origin !== 'https://www.linkedin.com' ||
          location.pathname.toLowerCase() !== `/company/${String(targetSlug || '').toLowerCase()}/jobs/`) return null;
      const heading = [...document.querySelectorAll('main h2, main [role="heading"][aria-level="2"]')]
        .find(el => /^(?:empleos publicados recientemente|recently posted jobs)$/i.test(clean(el.innerText)));
      const root = heading?.closest('section');
      return root && visible(root) ? {heading, root} : null;
    };
    let found = findRoot();
    if (!found) return null;
    let {heading, root} = found;
    const currentPage = () => {
      const fresh = findRoot();
      if (!fresh) return undefined;
      root = fresh.root;
      const active = root.querySelector('button[aria-current="true"]');
      const fromAria = active?.getAttribute('aria-label')?.match(/(?:Página|Page)\s+(\d+)/i)?.[1];
      const fromText = active && clean(active.innerText).match(/^\d+$/)?.[0];
      const value = Number(fromAria || fromText);
      return Number.isInteger(value) && value > 0 ? value : undefined;
    };
    if (targetPage !== undefined) {
      if (!Number.isInteger(targetPage) || targetPage < 1) return null;
      const oldPage = currentPage();
      const oldCards = [...root.querySelectorAll('li.artdeco-carousel__item')].map(card => clean(card.innerText)).join('\n');
      const control = [...root.querySelectorAll('button[aria-label]')].find(button => {
        const n = button.getAttribute('aria-label')?.match(/(?:Página|Page)\s+(\d+)/i)?.[1];
        return Number(n) === targetPage;
      });
      if (targetPage !== oldPage) {
        if (!control || control.disabled || control.getAttribute('aria-disabled') === 'true' || !visible(control)) return null;
        control.click();
        let transitioned = false;
        let previous = '';
        let stable = 0;
        for (let i = 0; i < 40; i++) {
          await sleep(100);
          found = findRoot();
          if (!found) return null;
          heading = found.heading;
          root = found.root;
          const active = currentPage();
          const cards = [...root.querySelectorAll('li.artdeco-carousel__item')].map(card => clean(card.innerText)).join('\n');
          stable = cards && cards === previous ? stable + 1 : 0;
          previous = cards;
          if (active === targetPage && cards && cards !== oldCards && stable >= 1) { transitioned = true; break; }
        }
        if (!transitioned) return null;
        root = heading.closest('section');
      }
    }
    const activePage = currentPage();
    if (!activePage) return null;
    const items = [];
    let omitted = 0;
    for (const card of root.querySelectorAll('li.artdeco-carousel__item')) {
      if (!visible(card)) continue;
      const text = clean(card.innerText);
      if (!text) continue;
      const title = limitText(card.querySelector('.job-card-square__title strong')?.innerText, 500);
      if (!title) continue;
      const links = [...card.querySelectorAll('a[href]')];
      const job = links.find(a => {
        try {
          const u = new URL(a.href);
          return u.origin === location.origin && /^\/jobs\/view\/\d+\/?$/.test(u.pathname);
        } catch { return false; }
      });
      const id = job && new URL(job.href).pathname.match(/^\/jobs\/view\/(\d+)/)?.[1];
      const item = {title};
      if (id) {
        item.id = id;
        item.url = `https://www.linkedin.com/jobs/view/${id}/`;
      } else omitted++;
      const company = limitText(clean(card.querySelector('.artdeco-entity-lockup__subtitle')?.innerText)
        .replace(/^(?:Nombre de la empresa|Company name)\s*/i, ''), 300);
      const locationText = limitText(card.querySelector('.artdeco-entity-lockup__caption')?.innerText, 300);
      if (company) item.company = company;
      if (locationText) item.location = locationText;
      items.push(item);
    }
    if (!items.length) return null;
    return {
      source: 'company_page',
      partial: true,
      company_scope_guaranteed: false,
      items,
      ...(omitted ? {cards_without_id: omitted} : {}),
      ...(activePage ? {page: activePage} : {}),
    };
  };
})()
