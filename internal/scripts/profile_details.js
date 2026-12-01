// Extracts rendered rows from one supported third-party profile details route.
// This intentionally reports every result as partial: LinkedIn does not expose
// a stable end-of-list signal in the DOM observed so far.
async () => {
  const match = location.pathname.match(
    /^\/in\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/details\/(experience|education|skills|certifications|recommendations|projects|interests|languages|volunteering|volunteering-experiences|publications|honors|courses|organizations|patents|test-scores|causes)\/?$/i
  );
  if (!match) return null;

  const slug = match[1];
  const sectionName = match[2].toLowerCase();
  const suffixes = {
    experience: 'ExperienceDetailsSection',
    education: 'EducationDetailsSection',
    skills: 'SkillDetails',
    certifications: 'CertificationDetailsLevel',
    recommendations: 'RecommendationsDetails',
    projects: 'ProjectsDetails',
  };
  const getMain = () => document.querySelector('main#workspace, main, [role="main"]');
  let main = getMain();
  if (!main) return null;
  const unavailable = [...main.querySelectorAll('h1, h2')].some(el =>
    /^(?:this profile is not available|this profile is unavailable|este perfil no está disponible|page not found|página no encontrada)[.!]?$/i
      .test((el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim())
  );
  if (unavailable) return {not_found: true};

  let section = null;
  const visible = el => {
    if (!el || !el.getClientRects().length) return false;
    for (let node = el; node; node = node.parentElement) {
      const style = typeof getComputedStyle === 'function' ? getComputedStyle(node) : null;
      if (style && (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse' ||
          Number.parseFloat(style.opacity) === 0)) {
        return false;
      }
    }
    return true;
  };
  const clean = el => (el?.innerText || el?.textContent || '').replace(/\s+/g, ' ').trim();
  // Array.from truncates by Unicode code point, matching Go rune-count limits.
  const truncate = (value, limit) => Array.from(value).slice(0, limit).join('');

  const findSection = () => {
    if (suffixes[sectionName]) {
      return [...main.querySelectorAll('[componentkey]')]
        .find(el => visible(el) && (el.getAttribute('componentkey') || '').endsWith(suffixes[sectionName])) || null;
    }
    const lazyColumns = [...main.querySelectorAll('[data-component-type="LazyColumn"]')].filter(visible);
    if (sectionName === 'interests') {
      return lazyColumns.length === 1 ? lazyColumns[0] : null;
    }
    if (lazyColumns.length === 1) return lazyColumns[0];
    const detailComponent = [...main.querySelectorAll('[componentkey]')].find(el => {
      if (!visible(el)) return false;
      const key = el.getAttribute('componentkey') || '';
      return !key.startsWith('entity-collection-item-') && (/(?:DetailsSection|DetailsLevel|Details)$/i.test(key) ||
        [...el.querySelectorAll('[componentkey^="entity-collection-item-"]')].some(visible));
    });
    if (detailComponent) return detailComponent;
    return [...main.querySelectorAll('[componentkey^="entity-collection-item-"]')].some(visible) ? main : null;
  };
  const isPersonProfileLink = anchor => {
    try {
      const parsed = new URL(anchor.getAttribute('href') || anchor.href || '', location.origin);
      return parsed.origin === location.origin && /^\/in\/[A-Za-z0-9][A-Za-z0-9-]{0,99}\/?$/.test(parsed.pathname);
    } catch { return false; }
  };
  const findInterestRows = () => {
    const rows = [];
    const seenURLs = new Set();
    for (const anchor of [...section.querySelectorAll('a[href]')].filter(visible)) {
      if (!isPersonProfileLink(anchor)) continue;
      let row = null;
      // The observed Interests LazyColumn has no entity-collection-item keys.
      // Its repeated person cards each contain one profile link, one button,
      // and visible paragraph text. Require that full shape; never guess rows
      // from the whole list shell or a partial loading state.
      for (let parent = anchor.parentElement; parent && parent !== section; parent = parent.parentElement) {
        const personLinks = [...parent.querySelectorAll('a[href]')].filter(a => visible(a) && isPersonProfileLink(a));
        const buttons = [...parent.querySelectorAll('button')].filter(visible);
        const paragraphs = [...parent.querySelectorAll('p')].filter(visible).map(clean).filter(Boolean);
        if (personLinks.length !== 1 || buttons.length !== 1 || !paragraphs.length) continue;
        row = {element: parent, identity: anchor.getAttribute('href') || anchor.href, text: paragraphs.join(' ')};
        break;
      }
      if (!row || seenURLs.has(row.identity)) continue;
      seenURLs.add(row.identity);
      rows.push(row);
    }
    return rows;
  };
  const entries = [];
  const seen = new Set();
  const collect = () => {
    section = findSection();
    if (!section) return;
    let rows;
    if (sectionName === 'interests') {
      rows = findInterestRows();
    } else {
      // A parent collection item can contain multiple child roles. Emit its
      // leaf rows instead of aggregate parent text to avoid mixing entries.
      rows = [...section.querySelectorAll('[componentkey^="entity-collection-item-"]')]
        .filter(visible)
        .filter(el => ![...el.querySelectorAll('[componentkey^="entity-collection-item-"]')].some(visible))
        .map(row => ({
          element: row,
          identity: row.getAttribute('componentkey') || clean(row),
          text: clean(row),
        }));
    }
    for (const item of rows) {
      const {element: row, text} = item;
      if (!text) continue;
      const identity = item.identity || text;
      if (seen.has(identity)) continue;
      seen.add(identity);
      entries.push(extractEntry(row, text));
      if (entries.length >= 200) return;
    }
  };
  const extractEntry = (row, text) => {
    const links = [...row.querySelectorAll('a[href]')].filter(visible).map(anchor => {
      const linkText = truncate(clean(anchor), 500);
      if (!linkText) return null;
      let url = '';
      try {
        const parsed = new URL(anchor.getAttribute('href') || anchor.href || '', location.origin);
        if (['http:', 'https:'].includes(parsed.protocol) && !parsed.username && !parsed.password) {
          // Tracking query strings and fragments are not needed for public
          // entity links and may contain identifiers or credentials.
          url = truncate(`${parsed.origin}${parsed.pathname}`, 2048);
        }
      } catch {}
      return {text: linkText, ...(url ? {url} : {})};
    }).filter(Boolean).slice(0, 30);
    return {text: truncate(text, 8000), ...(links.length ? {links} : {})};
  };

  const scrollables = [];
  const addScrollable = el => {
    if (el && el.scrollHeight > el.clientHeight + 4 && !scrollables.includes(el)) scrollables.push(el);
  };
  addScrollable(main);
  for (let ancestor = main.parentElement; ancestor; ancestor = ancestor.parentElement) addScrollable(ancestor);
  const canScrollFurther = el => el.scrollHeight - el.clientHeight - (el.scrollTop || 0) > 4;
  const dispatchScroll = el => {
    if (typeof Event === 'function' && typeof el.dispatchEvent === 'function') {
      el.dispatchEvent(new Event('scroll', {bubbles: true}));
    }
  };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

  // Scroll the observed workspace/ancestor containers in bounded increments.
  // Re-query main and section after every await because SDUI hydration can
  // replace React roots; retain extracted rows to survive virtualized unmounts.
  collect();
  const startedAt = Date.now();
  const maxScrollSteps = 14;
  const maxScrollMs = 5500;
  let steps = 0;
  for (; steps < maxScrollSteps && Date.now() - startedAt < maxScrollMs; steps++) {
    main = getMain();
    if (!main) break;
    collect();
    const scroller = scrollables.find(canScrollFurther);
    if (!scroller) break;
    const before = scroller.scrollTop || 0;
    const delta = Math.max(240, Math.floor((scroller.clientHeight || 600) * 0.8));
    if (typeof scroller.scrollBy === 'function') scroller.scrollBy({top: delta, behavior: 'instant'});
    else scroller.scrollTop = before + delta;
    if ((scroller.scrollTop || 0) === before) {
      scroller.scrollTop = Math.min(scroller.scrollHeight - scroller.clientHeight, before + delta);
    }
    dispatchScroll(scroller);
    await sleep(250);
    main = getMain();
    if (!main) break;
    // React may replace the workspace: refresh the scroll target set.
    scrollables.length = 0;
    addScrollable(main);
    for (let ancestor = main.parentElement; ancestor; ancestor = ancestor.parentElement) addScrollable(ancestor);
    collect();
  }
  main = getMain();
  if (main) collect();
  if (!section) return null;
  const scrollBudgetReached = steps >= maxScrollSteps || Date.now() - startedAt >= maxScrollMs;
  const remainingContent = scrollables.some(canScrollFurther);
  const hitEntryLimit = entries.length >= 200;

  return {
    profile_details: {
      slug,
      section: sectionName,
      entries: entries.slice(0, 200),
      partial: true,
      completeness: 'unknown',
      ...(!entries.length || (scrollBudgetReached && remainingContent) || hitEntryLimit ? {load_incomplete: true} : {}),
    },
  };
}
