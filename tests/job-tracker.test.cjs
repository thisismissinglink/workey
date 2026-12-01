const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('job_tracker.js');
const origin = 'https://www.linkedin.com';

function splitSelectors(selector) {
  return selector.split(',').map(s => s.trim()).filter(Boolean);
}

function matchSimple(el, sel) {
  let rest = sel.trim();
  if (!rest) return false;
  const tagMatch = rest.match(/^[A-Za-z][A-Za-z0-9-]*/);
  if (tagMatch) {
    if (el.tagName !== tagMatch[0].toUpperCase()) return false;
    rest = rest.slice(tagMatch[0].length);
  }
  while (rest.length > 0) {
    if (rest[0] === '#') {
      const m = rest.match(/^#([A-Za-z0-9_-]+)/);
      if (!m || el.getAttribute('id') !== m[1]) return false;
      rest = rest.slice(m[0].length);
    } else if (rest[0] === '.') {
      const m = rest.match(/^\.([A-Za-z0-9_-]+)/);
      if (!m) return false;
      const cls = String(el.getAttribute('class') || '').split(/\s+/).filter(Boolean);
      if (!cls.includes(m[1])) return false;
      rest = rest.slice(m[0].length);
    } else if (rest[0] === '[') {
      const m = rest.match(/^\[([A-Za-z0-9_-]+)(?:(\^=|\*=|=)"([^"]*)")?\]/);
      if (!m) return false;
      const val = el.getAttribute(m[1]);
      if (val === null || val === undefined) return false;
      if (m[2] === '=' && val !== m[3]) return false;
      if (m[2] === '^=' && !String(val).startsWith(m[3])) return false;
      if (m[2] === '*=' && !String(val).includes(m[3])) return false;
      rest = rest.slice(m[0].length);
    } else {
      return false;
    }
  }
  return true;
}

function el(tagName, opts = {}, ...children) {
  const attrs = { ...(opts.attrs || {}) };
  if (opts.id !== undefined) attrs.id = opts.id;
  if (opts.className !== undefined) attrs.class = opts.className;
  if (opts.href !== undefined) attrs.href = opts.href;
  if (opts.role !== undefined) attrs.role = opts.role;
  const node = {
    tagName: tagName.toUpperCase(),
    attrs,
    children: [],
    parentElement: null,
    _hidden: Boolean(opts.hidden),
    get innerText() {
      if (opts.innerText !== undefined) return opts.innerText;
      return this.children.map(c => (typeof c === 'string' ? c : c.innerText)).filter(Boolean).join('\n');
    },
    get textContent() {
      if (opts.textContent !== undefined) return opts.textContent;
      return this.innerText;
    },
    getAttribute(name) {
      return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null;
    },
    getClientRects() {
      return this._hidden ? [] : [{}];
    },
    querySelectorAll(selector) {
      const parts = splitSelectors(selector);
      const found = [];
      const seen = new Set();
      const visit = cur => {
        for (const child of cur.children) {
          if (parts.some(p => matchSimple(child, p)) && !seen.has(child)) {
            seen.add(child);
            found.push(child);
          }
          visit(child);
        }
      };
      visit(this);
      return found;
    },
    querySelector(selector) {
      return this.querySelectorAll(selector)[0] || null;
    },
    closest(selector) {
      const parts = splitSelectors(selector);
      for (let cur = this; cur; cur = cur.parentElement) {
        if (parts.some(p => matchSimple(cur, p))) return cur;
      }
      return null;
    },
  };
  if (opts.href !== undefined) {
    node.href = opts.href;
  }
  for (const child of children.flat()) {
    if (!child) continue;
    if (typeof child === 'string') {
      node.children.push({
        tagName: '#TEXT',
        attrs: {},
        children: [],
        parentElement: node,
        innerText: child,
        textContent: child,
        getAttribute: () => null,
        getClientRects: () => [{}],
        querySelectorAll: () => [],
        querySelector: () => null,
        closest: () => null,
      });
    } else {
      child.parentElement = node;
      node.children.push(child);
    }
  }
  return node;
}

function runJobTracker(url, rootEl) {
  const parsed = new URL(url);
  const document = {
    querySelector(selector) {
      if (!rootEl) return null;
      const parts = splitSelectors(selector);
      if (parts.some(p => matchSimple(rootEl, p))) return rootEl;
      return rootEl.querySelector(selector);
    },
    querySelectorAll(selector) {
      if (!rootEl) return [];
      const parts = splitSelectors(selector);
      const out = parts.some(p => matchSimple(rootEl, p)) ? [rootEl] : [];
      return out.concat(rootEl.querySelectorAll(selector));
    },
  };
  const context = {
    URL,
    URLSearchParams,
    document,
    location: {
      origin: parsed.origin,
      pathname: parsed.pathname,
      search: parsed.search,
      href: parsed.href,
    },
    getComputedStyle: node => ({ display: node?._hidden ? 'none' : 'block', visibility: 'visible', opacity: '1' }),
  };
  const res = vm.runInNewContext(`(${script})`, context)();
  return res === null ? null : JSON.parse(JSON.stringify(res));
}

test('extracts tracked job cards from SDUI main#workspace and deduplicates card links', () => {
  const card1 = el('div', { role: 'listitem' },
    el('a', { href: '/jobs/view/4123456789/?refId=abc' }),
    el('a', { href: 'https://www.linkedin.com/jobs/view/4123456789/' }, el('p', { innerText: 'Staff Go Engineer' })),
    el('p', { innerText: 'Acme Corp' }),
    el('p', { innerText: 'San Francisco, CA (Hybrid)' }),
    el('p', { innerText: 'Applied 3d ago' }),
    el('button', { innerText: 'Apply' }),
  );
  const card2 = el('div', {},
    el('a', { href: '/jobs/view/4987654321/' },
      el('h3', { innerText: 'Platform Architect' }),
      el('p', { innerText: 'Beta Labs' }),
      el('p', { innerText: 'Remote' }),
      el('p', { innerText: 'Application viewed' }),
    ),
  );
  const hiddenCard = el('div', { hidden: true },
    el('a', { href: '/jobs/view/1111111111/', innerText: 'Hidden Role' }),
  );
  const workspace = el('main', { id: 'workspace' }, card1, card2, hiddenCard);

  const got = runJobTracker(`${origin}/jobs-tracker/?stage=applied&page=2`, workspace);
  assert.deepEqual(got, {
    stage: 'applied',
    url: `${origin}/jobs-tracker/?stage=applied&page=2`,
    empty: false,
    items: [
      {
        id: '4123456789',
        title: 'Staff Go Engineer',
        company: 'Acme Corp',
        location: 'San Francisco, CA (Hybrid)',
        status_label: 'Applied 3d ago',
        url: 'https://www.linkedin.com/jobs/view/4123456789/',
      },
      {
        id: '4987654321',
        title: 'Platform Architect',
        company: 'Beta Labs',
        location: 'Remote',
        status_label: 'Application viewed',
        url: 'https://www.linkedin.com/jobs/view/4987654321/',
      },
    ],
  });
});

test('detects empty state with svg#main-person-3-small + a[href="/jobs/"] or empty-state h2', () => {
  const emptyIllustration = el('main', { id: 'workspace' },
    el('svg', { id: 'main-person-3-small' }),
    el('h2', { innerText: 'Nothing here yet' }),
    el('a', { href: '/jobs/', innerText: 'Search jobs' }),
  );
  assert.deepEqual(runJobTracker(`${origin}/jobs-tracker/?stage=interview`, emptyIllustration), {
    stage: 'interview',
    url: `${origin}/jobs-tracker/?stage=interview`,
    empty: true,
    items: [],
  });

  const emptyHeading = el('main', { id: 'workspace' },
    el('h2', { innerText: 'No saved jobs yet' }),
  );
  assert.deepEqual(runJobTracker(`${origin}/jobs-tracker/`, emptyHeading), {
    stage: 'saved',
    url: `${origin}/jobs-tracker/`,
    empty: true,
    items: [],
  });
});

test('returns null while loading or outside /jobs-tracker/ or on invalid stage', () => {
  const loadingWorkspace = el('main', { id: 'workspace' }, el('div', { innerText: 'Loading...' }));
  assert.equal(runJobTracker(`${origin}/jobs-tracker/?stage=saved`, loadingWorkspace), null);
  assert.equal(runJobTracker(`${origin}/jobs-tracker/?stage=archived`, null), null);
  assert.equal(runJobTracker(`${origin}/jobs-tracker/?stage=bogus`, loadingWorkspace), null);
  assert.equal(runJobTracker(`${origin}/jobs/`, loadingWorkspace), null);
});
