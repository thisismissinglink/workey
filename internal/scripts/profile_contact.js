// Extracts contact information from a LinkedIn profile's /in/{slug}/overlay/contact-info/
// modal or standalone page. Returns null while loading and {found: false} on 404/unavailable.
() => {
  const clean = el => (typeof el === 'string' ? el : el?.innerText || el?.textContent || '')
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

  const unavailableHeading = el =>
    /^(?:this profile is not available|this profile is unavailable|este perfil no está disponible|page not found|página no encontrada|profile not found)[.!]?$/i
      .test(clean(el));

  if (/^\/(?:404|error\/404|in\/unavailable)\/?$/i.test(location.pathname)) {
    return {found: false};
  }
  if ([...document.querySelectorAll('h1, h2')].some(el => visible(el) && unavailableHeading(el))) {
    return {found: false};
  }

  const match = location.pathname.match(/^\/in\/([A-Za-z0-9][A-Za-z0-9-]{0,99})\/overlay\/contact-info\/?$/i);
  if (!match) return null;
  const slug = match[1];

  const hasRenderedContent = el => {
    if (!el || !visible(el)) return false;
    if (el.querySelector('.pv-contact-info, .pv-contact-info__contact-type, section, h2, h3, a[href]')) {
      return true;
    }
    return clean(el).length > 0;
  };

  const pickRoot = () => {
    const contactEl = [...document.querySelectorAll('.pv-contact-info')].find(hasRenderedContent);
    if (contactEl) return contactEl;
    const dialog = [...document.querySelectorAll('[role="dialog"]')].find(hasRenderedContent);
    if (dialog) return dialog;
    const main = [...document.querySelectorAll('main#workspace, main, [role="main"]')].find(hasRenderedContent);
    if (main) return main;
    return null;
  };

  const root = pickRoot();
  if (!root) return null;

  const safeURL = (raw, stripQueryForLinkedIn = true) => {
    if (!raw || typeof raw !== 'string') return '';
    const trimmed = raw.trim();
    if (!trimmed || trimmed.startsWith('#')) return '';
    try {
      const parsed = new URL(trimmed, location.origin);
      if (!['http:', 'https:'].includes(parsed.protocol) || parsed.username || parsed.password) return '';
      if (stripQueryForLinkedIn && /(^|\.)linkedin\.com$/i.test(parsed.hostname)) {
        return truncate(`${parsed.origin}${parsed.pathname}`, 2048);
      }
      return truncate(parsed.href, 2048);
    } catch {
      return '';
    }
  };

  const getAttr = (el, name) => el?.getAttribute?.(name) ?? el?.[name] ?? '';

  // Collect section blocks from classic .pv-contact-info__contact-type / <section> or heading blocks.
  let sectionNodes = [...root.querySelectorAll('section, .pv-contact-info__contact-type, [class*="contact-type"]')]
    .filter(el => visible(el) && el !== root)
    .filter(el => {
      for (let p = el.parentElement; p && p !== root; p = p.parentElement) {
        const tag = (p.tagName || '').toUpperCase();
        const cls = String(getAttr(p, 'class') || '');
        if (tag === 'SECTION' || cls.includes('contact-type')) return false;
      }
      return true;
    });

  if (!sectionNodes.length) {
    const seenContainers = new Set();
    for (const h of [...root.querySelectorAll('h2, h3, h4')].filter(visible)) {
      const container = h.parentElement && h.parentElement !== root ? h.parentElement : null;
      if (container && !seenContainers.has(container)) {
        seenContainers.add(container);
        sectionNodes.push(container);
      }
    }
  }

  const detectKind = (sectionEl, heading) => {
    const cls = String(getAttr(sectionEl, 'class') || '').toLowerCase();
    if (/\bci-vanity-url\b/.test(cls)) return 'profile_url';
    if (/\bci-websites\b/.test(cls)) return 'websites';
    if (/\bci-email\b/.test(cls)) return 'email';
    if (/\bci-phone\b/.test(cls)) return 'phone';
    if (/\bci-twitter\b/.test(cls)) return 'twitter';
    if (/\bci-ims\b/.test(cls)) return 'im';
    if (/\bci-address\b/.test(cls)) return 'address';
    if (/\bci-birthday\b/.test(cls)) return 'birthday';
    if (/\bci-connected\b/.test(cls)) return 'connected';

    const h = heading.toLowerCase();
    if (/^(?:.*profile|perfil|linkedin)$/.test(h)) return 'profile_url';
    if (/^(?:websites?|sitios?\s*web)$/.test(h)) return 'websites';
    if (/^(?:email|correo(?:\s+electr[oó]nico)?)$/.test(h)) return 'email';
    if (/^(?:phone|tel[eé]fono)$/.test(h)) return 'phone';
    if (/^(?:twitter|x|twitter\s*\/\s*x)$/.test(h)) return 'twitter';
    if (/^(?:im|instant\s*messag(?:e|ing)|mensajer[ií]a(?:\s+instant[aá]nea)?)$/.test(h)) return 'im';
    if (/^(?:address|direcci[oó]n)$/.test(h)) return 'address';
    if (/^(?:birthday|cumplea[nñ]os)$/.test(h)) return 'birthday';
    if (/^(?:connected(?:\s+since)?|conectado(?:\s+desde)?)$/.test(h)) return 'connected';
    return 'other';
  };

  const extractSectionItems = (sectionEl, headingEl) => {
    const itemEls = [];
    const liNodes = [...sectionEl.querySelectorAll('li')].filter(visible);
    if (liNodes.length) {
      itemEls.push(...liNodes);
    } else {
      const containers = [...sectionEl.querySelectorAll('.pv-contact-info__ci-container')].filter(visible);
      if (containers.length) {
        itemEls.push(...containers);
      } else {
        const directContent = [...(sectionEl.children || [])].filter(child =>
          visible(child) &&
          child !== headingEl &&
          (child.tagName || '').toUpperCase() !== 'BUTTON' &&
          !['H1', 'H2', 'H3', 'H4'].includes((child.tagName || '').toUpperCase())
        );
        if (directContent.length) {
          itemEls.push(...directContent);
        }
      }
    }

    const items = [];
    const seenItems = new Set();
    const pushItem = (el) => {
      const anchors = (el.tagName || '').toUpperCase() === 'A'
        ? [el]
        : [...el.querySelectorAll('a[href]')].filter(visible);
      const primaryAnchor = anchors[0] || null;
      const rawHref = primaryAnchor ? String(getAttr(primaryAnchor, 'href') || '') : '';
      const url = safeURL(rawHref, /(^|\.)linkedin\.com$/i.test((() => {
        try { return new URL(rawHref, location.origin).hostname; } catch { return ''; }
      })()));
      const text = truncate(clean(el), 1000);
      if (!text && !url) return;
      const key = `${text}\u0000${url}`;
      if (seenItems.has(key)) return;
      seenItems.add(key);
      items.push({
        el,
        rawHref,
        anchorText: primaryAnchor ? clean(primaryAnchor) : '',
        item: {
          ...(text ? {text} : {}),
          ...(url ? {url} : {}),
        },
      });
    };

    if (itemEls.length) {
      for (const itemEl of itemEls) pushItem(itemEl);
    } else {
      const anchors = [...sectionEl.querySelectorAll('a[href]')].filter(visible);
      if (anchors.length) {
        for (const a of anchors) pushItem(a);
      } else {
        const fullText = clean(sectionEl);
        const hText = headingEl ? clean(headingEl) : '';
        const bodyText = hText && fullText.startsWith(hText)
          ? fullText.slice(hText.length).trim()
          : fullText;
        if (bodyText) {
          items.push({
            el: sectionEl,
            rawHref: '',
            anchorText: '',
            item: {text: truncate(bodyText, 1000)},
          });
        }
      }
    }
    return items;
  };

  let profileUrl = '';
  const websites = [];
  const seenWebsites = new Set();
  let email = '';
  let phone = '';
  const handles = [];
  const seenHandles = new Set();
  const imValues = [];
  let address = '';
  let birthday = '';
  let connectedSince = '';
  const sections = [];

  for (const sectionEl of sectionNodes) {
    const headingEl = [...sectionEl.querySelectorAll('h2, h3, h4, .pv-contact-info__header')].find(visible) || null;
    const heading = truncate(clean(headingEl), 200);
    const extracted = extractSectionItems(sectionEl, headingEl);
    if (!heading && !extracted.length) continue;

    const kind = detectKind(sectionEl, heading);
    const sectionItems = extracted.map(entry => entry.item).filter(item => item.text || item.url).slice(0, 50);
    if (heading && sectionItems.length) {
      sections.push({heading, items: sectionItems});
    }

    for (const entry of extracted) {
      const {rawHref, anchorText, item} = entry;
      if (kind === 'profile_url') {
        if (!profileUrl && item.url) profileUrl = item.url;
        else if (!profileUrl && item.text && /^(?:https?:\/\/)?(?:www\.)?linkedin\.com\/in\//i.test(item.text)) {
          profileUrl = safeURL(item.text.startsWith('http') ? item.text : `https://${item.text}`, true);
        }
      } else if (kind === 'websites') {
        const siteUrl = item.url || (item.text && /^https?:\/\//i.test(item.text) ? safeURL(item.text, false) : '');
        if (!siteUrl || seenWebsites.has(siteUrl)) continue;
        seenWebsites.add(siteUrl);
        let label = '';
        if (item.text && anchorText && item.text !== anchorText) {
          const remainder = item.text.replace(anchorText, '').trim();
          const paren = remainder.match(/^\(([^)]+)\)$/);
          label = paren ? paren[1].trim() : remainder;
        }
        if (!label && anchorText && anchorText !== siteUrl && anchorText.replace(/\/$/, '') !== siteUrl.replace(/\/$/, '')) {
          label = anchorText;
        }
        websites.push({
          url: siteUrl,
          ...(label ? {label: truncate(label, 300)} : {}),
        });
      } else if (kind === 'email') {
        if (!email) {
          if (/^mailto:/i.test(rawHref)) {
            email = truncate(rawHref.replace(/^mailto:/i, '').split('?')[0].trim(), 500);
          }
          if (!email && item.text) email = truncate(item.text, 500);
        }
      } else if (kind === 'phone') {
        if (!phone) {
          if (item.text) phone = truncate(item.text, 500);
          else if (/^tel:/i.test(rawHref)) phone = truncate(rawHref.replace(/^tel:/i, '').trim(), 500);
        }
      } else if (kind === 'twitter') {
        let handle = item.text || '';
        if (!handle && item.url) {
          const hm = item.url.match(/^https?:\/\/(?:www\.)?(?:twitter|x)\.com\/([^/?#]+)/i);
          if (hm) handle = hm[1];
        }
        handle = truncate(handle.trim(), 200);
        if (handle && !seenHandles.has(handle)) {
          seenHandles.add(handle);
          handles.push(handle);
        }
      } else if (kind === 'im') {
        if (item.text && !imValues.includes(item.text)) {
          imValues.push(item.text);
        }
      } else if (kind === 'address') {
        if (!address && item.text) address = truncate(item.text, 500);
      } else if (kind === 'birthday') {
        if (!birthday && item.text) birthday = truncate(item.text, 500);
      } else if (kind === 'connected') {
        if (!connectedSince && item.text) connectedSince = truncate(item.text, 500);
      }
    }
  }

  const im = imValues.length ? truncate(imValues.join(', '), 500) : '';

  if (!profileUrl && !websites.length && !email && !phone && !handles.length && !im && !address && !birthday && !connectedSince && !sections.length) {
    return null;
  }

  return {
    found: true,
    slug,
    ...(profileUrl ? {profile_url: profileUrl} : {}),
    ...(websites.length ? {websites: websites.slice(0, 30)} : {}),
    ...(email ? {email} : {}),
    ...(phone ? {phone} : {}),
    ...(handles.length ? {handles: handles.slice(0, 20)} : {}),
    ...(im ? {im} : {}),
    ...(address ? {address} : {}),
    ...(birthday ? {birthday} : {}),
    ...(connectedSince ? {connected_since: connectedSince} : {}),
    ...(sections.length ? {sections: sections.slice(0, 30)} : {}),
  };
}
