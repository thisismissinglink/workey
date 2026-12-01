// Extracts tracked job cards or verified empty state from LinkedIn's SDUI
// /jobs-tracker/ workspace. Returns null while loading.
() => {
  if (location.origin !== 'https://www.linkedin.com' || !/^\/jobs-tracker\/?$/i.test(location.pathname)) {
    return null;
  }

  const params = new URLSearchParams(location.search || '');
  const validStages = new Set(['applied', 'saved', 'interview', 'archived']);
  const rawStage = (params.get('stage') || 'saved').trim().toLowerCase();
  if (params.has('stage') && !validStages.has(rawStage)) {
    return null;
  }
  const stage = validStages.has(rawStage) ? rawStage : 'saved';
  const url = `${location.origin}${location.pathname}${location.search || ''}`;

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

  const isDescendant = (root, node) => {
    for (let cur = node; cur; cur = cur.parentElement) {
      if (cur === root) return true;
    }
    return false;
  };

  const workspace = document.querySelector('main#workspace') || document.querySelector('main, [role="main"]');
  if (!workspace || !visible(workspace)) return null;

  const extractJobID = href => {
    if (!href || typeof href !== 'string') return '';
    try {
      const u = new URL(href, location.origin);
      if (u.origin !== location.origin) return '';
      return u.pathname.match(/^\/jobs\/view\/([1-9][0-9]{0,19})(?:\/|$)/)?.[1] || '';
    } catch {
      return '';
    }
  };

  const distinctJobIDs = el => {
    const ids = new Set();
    for (const a of el.querySelectorAll('a[href*="/jobs/view/"]')) {
      const jid = extractJobID(a.getAttribute('href') || a.href);
      if (jid) ids.add(jid);
    }
    return ids;
  };

  const findCardRoot = (anchor, id) => {
    const semantic = anchor.closest?.('[role="listitem"], li, article');
    if (semantic && semantic !== workspace && isDescendant(workspace, semantic)) {
      const ids = distinctJobIDs(semantic);
      if (ids.size === 1 && ids.has(id)) return semantic;
    }
    let best = anchor;
    for (let cur = anchor.parentElement; cur && cur !== workspace; cur = cur.parentElement) {
      const ids = distinctJobIDs(cur);
      if (ids.size > 1) break;
      best = cur;
    }
    return best;
  };

  const actionButtonRe = /^(?:apply|easy apply|save|unsave|archive|remove|delete|more|options|view job|manage|solicitar|solicitud sencilla|guardar|dejar de guardar|archivar|eliminar|ver empleo|más)$/i;
  const statusLineRe = /^(?:applied|saved|interview(?:ing)?|archived|application\s+viewed|resume\s+downloaded|in\s+review|no\s+longer\s+accepting|solicitud\s+enviada|guardado|entrevista|archivado|solicitud\s+vista|cv\s+descargado)\b/i;

  const readLines = root => {
    const raw = (root.innerText || root.textContent || '').replace(/\r\n/g, '\n');
    const lines = [];
    const seenLine = new Set();
    for (const part of raw.split('\n')) {
      const line = clean(part);
      if (!line || /^[·•|,/]+$/.test(line) || actionButtonRe.test(line)) continue;
      if (!seenLine.has(line)) {
        seenLine.add(line);
        lines.push(line);
      }
    }
    return lines;
  };

  const jobAnchors = [...workspace.querySelectorAll('a[href*="/jobs/view/"]')].filter(visible);
  const items = [];
  const seenIDs = new Set();

  for (const anchor of jobAnchors) {
    const id = extractJobID(anchor.getAttribute('href') || anchor.href);
    if (!id || seenIDs.has(id)) continue;

    const card = findCardRoot(anchor, id);
    const buttonTexts = new Set(
      [...card.querySelectorAll('button')].filter(visible).map(b => clean(b)).filter(t => actionButtonRe.test(t))
    );

    const explicitTitle = clean(
      [...card.querySelectorAll('[data-testid*="title"], .job-card-list__title, .job-card-container__link, h3, h4')]
        .find(el => visible(el) && clean(el))
    );
    const anchorLines = readLines(anchor);
    const linkedTitle = [...card.querySelectorAll('a[href*="/jobs/view/"]')]
      .filter(visible)
      .map(a => readLines(a)[0])
      .find(Boolean) || '';
    const strongTitle = clean([...card.querySelectorAll('strong')].find(el => visible(el) && clean(el)));
    const cardLines = readLines(card).filter(line => !buttonTexts.has(line));

    let title = explicitTitle || anchorLines[0] || linkedTitle || strongTitle || cardLines[0] || '';
    title = truncate(title, 500);
    if (!title) continue;

    let company = clean(
      [...card.querySelectorAll('[data-testid*="company"], .artdeco-entity-lockup__subtitle, .job-card-container__primary-description')]
        .find(el => visible(el) && clean(el))
    );
    let locationText = clean(
      [...card.querySelectorAll('[data-testid*="location"], .artdeco-entity-lockup__caption, .job-card-container__metadata-item')]
        .find(el => visible(el) && clean(el))
    );
    let statusLabel = clean(
      [...card.querySelectorAll('[data-testid*="status"], .job-card-container__footer-item, [class*="status"]')]
        .find(el => visible(el) && clean(el))
    );

    const used = new Set([title, company, locationText, statusLabel].filter(Boolean));
    for (const line of cardLines) {
      if (used.has(line)) continue;
      if (!statusLabel && statusLineRe.test(line)) {
        statusLabel = line;
        used.add(line);
        continue;
      }
      if (!company) {
        company = line;
        used.add(line);
        continue;
      }
      if (!locationText) {
        locationText = line;
        used.add(line);
        continue;
      }
      if (!statusLabel) {
        statusLabel = line;
        used.add(line);
      }
    }

    seenIDs.add(id);
    items.push({
      id,
      title,
      ...(company ? {company: truncate(company, 300)} : {}),
      ...(locationText ? {location: truncate(locationText, 300)} : {}),
      ...(statusLabel ? {status_label: truncate(statusLabel, 300)} : {}),
      url: `${location.origin}/jobs/view/${id}/`,
    });
    if (items.length >= 100) break;
  }

  if (items.length > 0) {
    return {
      stage,
      url,
      empty: false,
      items,
    };
  }

  const hasEmptyIllustration = Boolean(workspace.querySelector('svg#main-person-3-small')) &&
    [...workspace.querySelectorAll('a[href]')].some(a => {
      const raw = a.getAttribute('href') || a.href || '';
      if (raw === '/jobs/' || raw === '/jobs') return true;
      try {
        return new URL(raw, location.origin).pathname === '/jobs/';
      } catch {
        return false;
      }
    });

  const emptyHeadingRe = /(?:no\s+(?:saved|applied|archived|interview\w*|tracked)?\s*jobs|no\s+jobs\s+(?:saved|applied|archived|tracked|found|yet)|haven['’]t\s+(?:saved|applied|archived)|nothing\s+(?:saved|applied|here)\s+yet|start\s+(?:saving|tracking)\s+jobs|keep\s+track\s+of\s+your\s+jobs|sin\s+empleos|no\s+tienes\s+empleos|todavía\s+no\s+(?:has\s+)?(?:guardado|solicitado)|aún\s+no\s+(?:has\s+)?(?:guardado|solicitado))/i;
  const hasEmptyHeading = [...workspace.querySelectorAll('h2')].some(h => visible(h) && emptyHeadingRe.test(clean(h)));

  if (jobAnchors.length === 0 && (hasEmptyIllustration || hasEmptyHeading)) {
    return {
      stage,
      url,
      empty: true,
      items: [],
    };
  }

  return null;
}
