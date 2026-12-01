const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('company_people.js');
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
  if (opts.href !== undefined) node.href = opts.href;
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

function runCompanyPeople(url, rootEl) {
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

test('extracts associated members count, insights, and visible people cards', () => {
  const insight1 = el('div', { className: 'insight-container' },
    el('h3', { innerText: 'Where they live' }),
    el('button', { className: 'org-people-bar-graph-element' },
      el('strong', { innerText: '1,234' }),
      el('span', { innerText: 'United States' }),
    ),
    el('button', { className: 'org-people-bar-graph-element', innerText: '450 United Kingdom' }),
  );
  const insight2 = el('div', { className: 'insight-container' },
    el('h3', { innerText: 'What they do' }),
    el('button', { className: 'org-people-bar-graph-element' },
      el('strong', { innerText: '890' }),
      el('span', { innerText: 'Engineering' }),
    ),
  );

  const person1 = el('li', { className: 'org-people-profile-card__profile-card-spacing' },
    el('a', { href: '/in/ada-lovelace/' }),
    el('a', { href: 'https://www.linkedin.com/in/ada-lovelace/', className: 'artdeco-entity-lockup__title', innerText: 'Ada Lovelace · 2nd' }),
    el('div', { className: 'artdeco-entity-lockup__subtitle', innerText: 'Principal Systems Engineer at Acme' }),
    el('div', { className: 'artdeco-entity-lockup__caption', innerText: 'London, United Kingdom' }),
    el('button', { innerText: 'Connect' }),
  );
  const person2 = el('div', { role: 'listitem' },
    el('a', { href: '/in/grace-hopper/' },
      el('p', { innerText: 'Grace Hopper' }),
      el('p', { innerText: 'Distinguished Compiler Architect' }),
      el('p', { innerText: 'New York, NY' }),
    ),
  );
  const hiddenPerson = el('li', { hidden: true },
    el('a', { href: '/in/hidden-person/', innerText: 'Hidden Person' }),
  );

  const main = el('main', {},
    el('h2', { innerText: '12,345 associated members' }),
    insight1,
    insight2,
    el('ul', {}, person1, person2, hiddenPerson),
  );

  const got = runCompanyPeople(`${origin}/company/acme/people/?keywords=engineer`, main);
  assert.deepEqual(got, {
    found: true,
    slug: 'acme',
    url: `${origin}/company/acme/people/?keywords=engineer`,
    query: 'engineer',
    associated_members_count: 12345,
    associated_members_label: '12,345 associated members',
    insights: [
      {
        category: 'Where they live',
        entries: [
          { label: 'United States', count: 1234 },
          { label: 'United Kingdom', count: 450 },
        ],
      },
      {
        category: 'What they do',
        entries: [
          { label: 'Engineering', count: 890 },
        ],
      },
    ],
    people: [
      {
        name: 'Ada Lovelace',
        headline: 'Principal Systems Engineer at Acme',
        slug: 'ada-lovelace',
        profile_url: 'https://www.linkedin.com/in/ada-lovelace/',
        location: 'London, United Kingdom',
      },
      {
        name: 'Grace Hopper',
        headline: 'Distinguished Compiler Architect',
        slug: 'grace-hopper',
        profile_url: 'https://www.linkedin.com/in/grace-hopper/',
        location: 'New York, NY',
      },
    ],
  });
});

test('handles 404/unavailable, empty rendered state, and loading state', () => {
  assert.deepEqual(runCompanyPeople(`${origin}/404`, null), { found: false });
  assert.deepEqual(
    runCompanyPeople(`${origin}/company/missing/people/`, el('main', {}, el('h1', { innerText: 'This page is not available' }))),
    { found: false },
  );

  assert.equal(runCompanyPeople(`${origin}/company/acme/people/`, el('main', {}, el('div', { innerText: 'Loading...' }))), null);
  assert.equal(runCompanyPeople(`${origin}/company/acme/about/`, el('main', {}, el('h2', { innerText: '10 associated members' }))), null);

  assert.deepEqual(
    runCompanyPeople(`${origin}/company/acme/people/`, el('main', {}, el('h2', { innerText: '0 associated members' }))),
    {
      found: true,
      slug: 'acme',
      url: `${origin}/company/acme/people/`,
      associated_members_count: 0,
      associated_members_label: '0 associated members',
      insights: [],
      people: [],
    },
  );
});
