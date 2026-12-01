(opts = {}) => {
  const options = typeof opts === 'string' ? {vertical: opts} : (opts && typeof opts === 'object' ? opts : {});
  const vertical = String(options.vertical || '').trim().toLowerCase();
  const routePatterns = {
    posts: /^\/search\/results\/content\/?$/i,
    schools: /^\/search\/results\/schools\/?$/i,
    groups: /^\/search\/results\/groups\/?$/i,
    events: /^\/search\/results\/events\/?$/i,
    all: /^\/search\/results\/all\/?$/i,
  };
  const routePattern = routePatterns[vertical];
  if (!routePattern || !routePattern.test(location.pathname)) return null;

  const url = new URL(location.href);
  const query = (url.searchParams.get('keywords') || '').trim();
  if (typeof options.query === 'string' && options.query.trim() && query !== options.query.trim()) {
    return null;
  }

  let urlPage = 1;
  if (url.searchParams.has('page')) {
    const parsed = Number(url.searchParams.get('page'));
    if (!Number.isInteger(parsed) || parsed < 1 || parsed > 100) return null;
    urlPage = parsed;
  }
  if (options.page !== undefined && options.page !== null) {
    const expectedPage = Number(options.page);
    if (!Number.isInteger(expectedPage) || expectedPage < 1 || expectedPage > 100 || urlPage !== expectedPage) {
      return null;
    }
  }

  const clean = value => (typeof value === 'string'
    ? value
    : value?.innerText || value?.textContent || '')
    .replace(/\s+/g, ' ')
    .trim();
  const truncate = (value, limit) => Array.from(String(value || '')).slice(0, limit).join('');

  const visible = el => {
    if (!el || !el.getClientRects?.().length) return false;
    for (let node = el; node; node = node.parentElement) {
      const style = typeof getComputedStyle === 'function' ? getComputedStyle(node) : null;
      if (style && (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse' ||
          Number.parseFloat(style.opacity) === 0)) {
        return false;
      }
    }
    return true;
  };

  const containsNode = (parent, child) => {
    if (!parent || !child || parent === child) return false;
    if (typeof parent.contains === 'function') return parent.contains(child);
    return (parent.children || []).some(c => c === child || containsNode(c, child));
  };

  const dedupeContainers = els => els.filter((el, idx) =>
    !els.some((other, otherIdx) => otherIdx !== idx && containsNode(other, el)));

  const main = document.querySelector('main#workspace, main, [role="main"]');
  if (!main) return null;

  const emptyHeading = [...main.querySelectorAll('h1, h2, h3, .artdeco-empty-state__headline')].find(el =>
    visible(el) &&
    /^(?:no se han encontrado resultados|no results found|ningún resultado encontrado|no matching results)[.!]?$/i.test(clean(el)));

  const currentButton = [...main.querySelectorAll('button[aria-current]')].find(button =>
    visible(button) && button.getAttribute('aria-current') === 'true');
  const currentPageMatch = currentButton && (
    (currentButton.getAttribute('aria-label') || '').match(/^(?:página|page)\s+(\d+)$/i) ||
    clean(currentButton).match(/^(\d+)$/)
  );
  const currentPage = currentPageMatch ? Number(currentPageMatch[1]) : 0;
  if (url.searchParams.has('page') && currentPage && currentPage !== urlPage) return null;
  if (options.page !== undefined && options.page !== null && currentPage && currentPage !== Number(options.page)) {
    return null;
  }
  const page = currentPage || urlPage;

  const isEnabledButton = button =>
    Boolean(button && visible(button) && !button.disabled && button.getAttribute('aria-disabled') !== 'true');
  const findNavButton = pattern => [...main.querySelectorAll('button')].find(button => {
    const label = clean(button.getAttribute('aria-label') || button);
    return isEnabledButton(button) && pattern.test(label);
  });
  const nextButton = findNavButton(/^(?:siguiente|next)$/i);
  const prevButton = findNavButton(/^(?:anterior|previous|prev)$/i);

  if (emptyHeading) {
    return {
      vertical,
      query,
      page,
      url: location.href,
      empty: true,
      has_next: false,
      has_previous: page > 1 && Boolean(prevButton),
      items: [],
    };
  }

  const aheadOf = (node, ref) => {
    if (!ref) return true;
    if (typeof node.compareDocumentPosition === 'function' && typeof Node !== 'undefined') {
      return Boolean(node.compareDocumentPosition(ref) & Node.DOCUMENT_POSITION_FOLLOWING);
    }
    return true;
  };

  const extractBoxText = box => {
    if (!box) return '';
    let content = clean(box);
    const expandBtn = box.querySelector?.('[data-testid="expandable-text-button"]');
    const expandLabel = expandBtn && visible(expandBtn) ? clean(expandBtn) : '';
    if (expandLabel && content.endsWith(expandLabel)) {
      content = content.slice(0, -expandLabel.length).trimEnd();
    }
    return truncate(content, 20000);
  };

  const extractPostCard = card => {
    const box = [...card.querySelectorAll('span[data-testid="expandable-text-box"], [data-testid="expandable-text-box"], .feed-shared-update-v2__description, .update-components-text, .feed-shared-text')]
      .find(visible);
    const text = extractBoxText(box);
    const links = [...card.querySelectorAll('a[href]')];

    let postURL = '';
    for (const anchor of links) {
      let target;
      try { target = new URL(anchor.getAttribute('href') || anchor.href, location.origin); } catch { continue; }
      if (target.origin !== location.origin) continue;
      if (/^\/(?:feed\/update|posts)\//.test(target.pathname)) {
        postURL = `${target.origin}${target.pathname}`;
        break;
      }
    }

    const componentKey = card.getAttribute?.('componentkey') || '';
    let id = componentKey.match(/^update-card-focus[-_]?([A-Za-z0-9_:-]{1,220}?)(?:FeedType_[A-Z_]+)?$/)?.[1] || '';
    if (!id) {
      const urnHolder = card.getAttribute?.('data-urn') ? card : card.querySelector?.('[data-urn]');
      const urn = urnHolder?.getAttribute?.('data-urn') || '';
      if (urn) id = urn;
    }
    if (!id && postURL) {
      id = postURL.match(/urn:li:(?:activity|ugcPost|share):[0-9]+/i)?.[0] ||
        postURL.match(/activity-([0-9]+)/i)?.[1] || '';
    }

    const authorLink = links.find(anchor => {
      if (!aheadOf(anchor, box)) return false;
      let target;
      try { target = new URL(anchor.getAttribute('href') || anchor.href, location.origin); } catch { return false; }
      return target.origin === location.origin &&
        /^\/(?:in|company|school)\/[A-Za-z0-9][A-Za-z0-9-]{0,99}\/?$/.test(target.pathname);
    });

    let authorURL = '';
    let authorName = '';
    if (authorLink) {
      const target = new URL(authorLink.getAttribute('href') || authorLink.href, location.origin);
      const [, kind, slug] = target.pathname.split('/');
      authorURL = `${target.origin}/${kind}/${slug}/`;
      const nameNode = [...authorLink.querySelectorAll('p, span[aria-hidden="true"], .update-components-actor__name, .update-components-actor__title')]
        .find(visible);
      const rawName = (nameNode ? nameNode.innerText || nameNode.textContent : authorLink.innerText || authorLink.textContent || '')
        .split('\n')[0];
      authorName = truncate(clean(rawName), 300);
    } else {
      const actorNode = [...card.querySelectorAll('.update-components-actor__name, .update-components-actor__title')].find(visible);
      if (actorNode) {
        authorName = truncate(clean((actorNode.innerText || actorNode.textContent || '').split('\n')[0]), 300);
      }
    }

    const timeNode = [...card.querySelectorAll('time, .update-components-actor__sub-description, p, span')]
      .find(node => {
        if (!visible(node) || (box && (node === box || containsNode(box, node)))) return false;
        if (!aheadOf(node, box)) return false;
        const value = clean(node);
        return /^(?:hace\s+)?\d+\s*(?:min|h|hr|hrs|d|s|sem|mes|año|m|w|mo|y|day|days|week|weeks|month|months|year|years)s?(?:\s+ago)?(?:\s*[·•]|$)/i.test(value);
      });
    const publishedLabel = timeNode ? truncate(clean(timeNode).split(/[·•]/)[0].trim(), 120) : '';

    if (!text && !postURL && !authorName && !id) return null;

    const item = {entity_type: 'post'};
    if (id) item.id = truncate(id, 300);
    if (authorName) item.author_name = authorName;
    if (authorURL) item.author_url = authorURL;
    if (text) item.text = text;
    if (publishedLabel) item.published_label = publishedLabel;
    if (postURL) item.url = postURL;
    return item;
  };

  const parseEntityLink = rawHref => {
    let target;
    try { target = new URL(rawHref, location.origin); } catch { return null; }
    if (target.origin !== location.origin) return null;
    const p = target.pathname;
    let m;
    if ((m = p.match(/^\/in\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/?$/))) {
      return {entity_type: 'person', slug: m[1], url: `${target.origin}/in/${m[1]}/`};
    }
    if ((m = p.match(/^\/company\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/?$/))) {
      return {entity_type: 'company', slug: m[1], url: `${target.origin}/company/${m[1]}/`};
    }
    if ((m = p.match(/^\/school\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/?$/))) {
      return {entity_type: 'school', slug: m[1], url: `${target.origin}/school/${m[1]}/`};
    }
    if ((m = p.match(/^\/groups\/([A-Za-z0-9_-]{1,100})\/?$/))) {
      return {entity_type: 'group', id: m[1], url: `${target.origin}/groups/${m[1]}/`};
    }
    if ((m = p.match(/^\/events\/([A-Za-z0-9_-]{1,100})\/?$/))) {
      return {entity_type: 'event', id: m[1], url: `${target.origin}/events/${m[1]}/`};
    }
    if ((m = p.match(/^\/jobs\/view\/([1-9][0-9]{0,19})\/?$/))) {
      return {entity_type: 'job', id: m[1], url: `${target.origin}/jobs/view/${m[1]}/`};
    }
    if ((m = p.match(/^\/feed\/update\/([^/]+)\/?$/))) {
      return {entity_type: 'post', id: m[1], url: `${target.origin}/feed/update/${m[1]}/`};
    }
    if (/^\/posts\/[^/]+/.test(p)) {
      const act = p.match(/activity-([0-9]+)/i)?.[1] || '';
      return {entity_type: 'post', ...(act ? {id: act} : {}), url: `${target.origin}${p}`};
    }
    return null;
  };

  const lazyColumns = [...main.querySelectorAll('div[data-testid="lazy-column"]')].filter(visible);
  const items = [];
  const seen = new Set();

  if (vertical === 'posts') {
    let cards = lazyColumns.flatMap(col =>
      [...col.querySelectorAll('div[role="listitem"][componentkey^="update-card-focus"]')].filter(visible));
    if (!cards.length) {
      cards = [...main.querySelectorAll('div[role="listitem"][componentkey^="update-card-focus"]')].filter(visible);
    }
    if (!cards.length) {
      cards = dedupeContainers(
        [...main.querySelectorAll('.reusable-search__result-container, .feed-shared-update-v2')].filter(visible)
      );
    }
    for (const card of cards) {
      const item = extractPostCard(card);
      if (!item) continue;
      const key = (item.id || item.url || `${item.author_url}|${item.text}`).toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      items.push(item);
      if (items.length >= 100) break;
    }
  } else {
    const preferredType = {schools: 'school', groups: 'group', events: 'event'}[vertical] || '';
    let cards = dedupeContainers(
      lazyColumns.flatMap(col =>
        [...col.querySelectorAll('.reusable-search__result-container, [role="listitem"]')].filter(visible))
    );
    if (!cards.length) {
      cards = dedupeContainers([...main.querySelectorAll('.reusable-search__result-container')].filter(visible));
    }
    if (!cards.length) {
      cards = dedupeContainers([...main.querySelectorAll('[role="list"] [role="listitem"]')].filter(visible));
    }
    if (!cards.length) {
      cards = dedupeContainers([...main.querySelectorAll('[role="listitem"]')].filter(visible));
    }

    for (const card of cards) {
      const isPostCard = (card.getAttribute?.('componentkey') || '').startsWith('update-card-focus') ||
        Boolean(card.querySelector?.('.feed-shared-update-v2, [data-testid="expandable-text-box"]')) &&
        [...card.querySelectorAll('a[href]')].some(a => /^\/(?:feed\/update|posts)\//.test((() => {
          try { return new URL(a.getAttribute('href') || a.href, location.origin).pathname; } catch { return ''; }
        })()));

      if (vertical === 'all' && isPostCard) {
        const postItem = extractPostCard(card);
        if (postItem) {
          const key = `post:${(postItem.id || postItem.url || postItem.text).toLowerCase()}`;
          if (!seen.has(key)) {
            seen.add(key);
            items.push(postItem);
            if (items.length >= 100) break;
          }
        }
        continue;
      }

      const links = [...card.querySelectorAll('a[href]')].filter(visible);
      let chosenLink = null;
      let chosenMeta = null;
      for (const anchor of links) {
        const meta = parseEntityLink(anchor.getAttribute('href') || anchor.href);
        if (!meta) continue;
        if (preferredType && meta.entity_type !== preferredType) continue;
        chosenLink = anchor;
        chosenMeta = meta;
        break;
      }
      if (!chosenMeta) continue;

      const key = `${chosenMeta.entity_type}:${(chosenMeta.slug || chosenMeta.id || chosenMeta.url).toLowerCase()}`;
      if (seen.has(key)) continue;

      const buttons = [...card.querySelectorAll('button, [role="button"]')];
      const inButton = node => buttons.some(btn => btn === node || containsNode(btn, node));

      const classicTitle = [...card.querySelectorAll('.entity-result__title-text a span[aria-hidden="true"], .entity-result__title-text a')]
        .find(visible);
      const linkTitleNode = [...chosenLink.querySelectorAll('p, span[aria-hidden="true"]')].find(visible);
      let title = '';
      if (classicTitle) {
        title = clean(classicTitle);
      } else if (linkTitleNode) {
        title = clean(linkTitleNode);
      } else {
        title = clean((chosenLink.innerText || chosenLink.textContent || '').split('\n')[0]);
      }
      if (!title) {
        const fallbackHeading = [...card.querySelectorAll('p, h3, h4')].find(node => visible(node) && !inButton(node));
        title = fallbackHeading ? clean(fallbackHeading) : '';
      }
      title = truncate(title, 300);
      if (!title) continue;

      const classicSubtitle = [...card.querySelectorAll('.entity-result__primary-subtitle')].find(visible);
      const classicSecondary = [...card.querySelectorAll('.entity-result__secondary-subtitle')].find(visible);
      const classicSummary = [...card.querySelectorAll('.entity-result__summary')].find(visible);

      const paragraphTexts = [...card.querySelectorAll('p')]
        .filter(p => visible(p) && !inButton(p) && !containsNode(chosenLink, p))
        .map(clean)
        .filter(text => text && text !== title);

      let subtitle = classicSubtitle ? clean(classicSubtitle) : (paragraphTexts[0] || '');
      let summary = classicSummary
        ? clean(classicSummary)
        : (classicSecondary && classicSecondary !== classicSubtitle ? clean(classicSecondary) : (paragraphTexts[1] || ''));

      if (summary === subtitle) summary = '';
      subtitle = truncate(subtitle, 500);
      summary = truncate(summary, 2000);

      seen.add(key);
      const item = {
        entity_type: chosenMeta.entity_type,
        title,
        url: chosenMeta.url,
      };
      if (chosenMeta.slug) item.slug = chosenMeta.slug;
      if (chosenMeta.id) item.id = chosenMeta.id;
      if (subtitle) item.subtitle = subtitle;
      if (summary) item.summary = summary;
      items.push(item);
      if (items.length >= 100) break;
    }
  }

  if (!items.length) return null;

  return {
    vertical,
    query,
    page,
    url: location.href,
    empty: false,
    has_next: page < 100 && Boolean(nextButton),
    has_previous: page > 1 && Boolean(prevButton),
    items,
  };
}
