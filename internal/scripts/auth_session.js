async () => {
  const isAuthPath = path => /^\/(login|uas|checkpoint|authwall)(\/|$)/.test(path || '');
  const hasLoginForm = () => Boolean(document.querySelector('form[action*="login-submit"]'));
  const currentURL = () => String(location.href || '');
  const isAuthenticatedPage = () =>
    location.hostname === 'www.linkedin.com' &&
    !isAuthPath(location.pathname) &&
    !hasLoginForm();

  if (!isAuthenticatedPage()) {
    return { authenticated: false, url: currentURL() };
  }

  const readCsrfToken = () => {
    const raw = typeof document.cookie === 'string' ? document.cookie : '';
    for (const part of raw.split(';')) {
      const eq = part.indexOf('=');
      if (eq === -1) continue;
      if (part.slice(0, eq).trim() !== 'JSESSIONID') continue;
      let value = part.slice(eq + 1).trim();
      if (value.startsWith('"') && value.endsWith('"') && value.length >= 2) {
        value = value.slice(1, -1);
      }
      return value;
    }
    return '';
  };

  const csrf = readCsrfToken();
  if (typeof fetch === 'function') {
    try {
      const res = await fetch('/voyager/api/me', {
        credentials: 'include',
        headers: {
          'csrf-token': csrf,
          'x-restli-protocol-version': '2.0.0',
          'accept': 'application/json',
        },
      });
      if (res && res.ok) {
        const data = await res.json();
        if (data && typeof data === 'object') {
          const mini = data.miniProfile && typeof data.miniProfile === 'object' ? data.miniProfile : {};
          const memberId = data.plainId != null ? String(data.plainId).trim() : '';
          const slug = typeof mini.publicIdentifier === 'string' ? mini.publicIdentifier.trim() : '';
          const firstName = typeof mini.firstName === 'string' ? mini.firstName.trim() : '';
          const lastName = typeof mini.lastName === 'string' ? mini.lastName.trim() : '';
          const name = [firstName, lastName].filter(Boolean).join(' ').trim();
          const headline = typeof mini.occupation === 'string' ? mini.occupation.trim() : '';
          const premium = Boolean(data.premiumSubscriber);

          const out = {
            authenticated: true,
            url: currentURL(),
          };
          if (memberId) out.member_id = memberId;
          if (slug) {
            out.slug = slug;
            out.profile_url = `https://www.linkedin.com/in/${slug}/`;
          }
          if (name) out.name = name;
          if (headline) out.headline = headline;
          if (premium) out.premium = true;
          return out;
        }
      }
    } catch {
      // Fall through to DOM/URL inspection when Voyager API is unavailable.
    }
  }

  if (!isAuthenticatedPage()) {
    return { authenticated: false, url: currentURL() };
  }

  const fallback = {
    authenticated: true,
    url: currentURL(),
  };
  const match = String(location.pathname || '').match(/^\/in\/([^/?#]+)/);
  if (match && match[1]) {
    let slug = match[1];
    try {
      slug = decodeURIComponent(slug);
    } catch {
      // Keep raw segment if percent-decoding fails.
    }
    slug = slug.trim();
    if (slug && slug !== 'me') {
      fallback.slug = slug;
      fallback.profile_url = `https://www.linkedin.com/in/${slug}/`;
    }
    const h1 = document.querySelector('main h1, [role="main"] h1, h1');
    const heading = (h1?.innerText || h1?.textContent || '').replace(/\s+/g, ' ').trim();
    if (heading) {
      fallback.name = heading;
    }
  }

  return fallback;
}