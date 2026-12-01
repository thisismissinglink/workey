const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');

const script = loadScript('school.js');
const plain = v => JSON.parse(JSON.stringify(v));

function splitTopLevel(selector, sep) {
  const out = [];
  let cur = '';
  let bracket = 0;
  let quote = '';
  for (const ch of selector) {
    if (quote) {
      cur += ch;
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      cur += ch;
    } else if (ch === '[') {
      bracket++;
      cur += ch;
    } else if (ch === ']') {
      bracket--;
      cur += ch;
    } else if (ch === sep && bracket === 0) {
      if (cur.trim()) out.push(cur.trim());
      cur = '';
    } else {
      cur += ch;
    }
  }
  if (cur.trim()) out.push(cur.trim());
  return out;
}

function tokenizeChain(selector) {
  const tokens = [];
  let i = 0;
  const s = selector.trim();
  while (i < s.length) {
    if (s[i] === ' ' || s[i] === '>') {
      let comb = ' ';
      while (i < s.length && (s[i] === ' ' || s[i] === '>')) {
        if (s[i] === '>') comb = '>';
        i++;
      }
      tokens.push(comb);
      continue;
    }
    let part = '';
    let bracket = 0;
    let quote = '';
    while (i < s.length) {
      const ch = s[i];
      if (quote) {
        part += ch;
        if (ch === quote) quote = '';
        i++;
        continue;
      }
      if (ch === '"' || ch === "'") {
        quote = ch;
        part += ch;
        i++;
        continue;
      }
      if (ch === '[') bracket++;
      else if (ch === ']') bracket--;
      else if (bracket === 0 && (ch === ' ' || ch === '>')) break;
      part += ch;
      i++;
    }
    tokens.push(part);
  }
  return tokens;
}

function matchCompound(el, compound) {
  if (!el || !el.tagName) return false;
  let rest = compound.trim();
  if (!rest || rest === ':scope') return false;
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
      const classes = String(el.getAttribute('class') || '').split(/\s+/).filter(Boolean);
      if (!classes.includes(m[1])) return false;
      rest = rest.slice(m[0].length);
    } else if (rest[0] === '[') {
      const m = rest.match(/^\[([A-Za-z0-9_-]+)(?:(\^=|\*=|=)"([^"]*)")?\]/);
      if (!m) return false;
      const val = el.getAttribute(m[1]);
      if (val === null || val === undefined) return false;
      if (m[2] === '=' && String(val) !== m[3]) return false;
      if (m[2] === '^=' && !String(val).startsWith(m[3])) return false;
      if (m[2] === '*=' && !String(val).includes(m[3])) return false;
      rest = rest.slice(m[0].length);
    } else {
      return false;
    }
  }
  return true;
}

function matchTokensFromEnd(node, tokens, idx, scopeRoot) {
  if (tokens[idx] === ':scope') return idx === 0 && node === scopeRoot;
  if (!matchCompound(node, tokens[idx])) return false;
  if (idx === 0) return true;
  const comb = tokens[idx - 1];
  if (comb === '>') {
    return Boolean(node.parentElement) && matchTokensFromEnd(node.parentElement, tokens, idx - 2, scopeRoot);
  }
  if (comb === ' ') {
    for (let p = node.parentElement; p; p = p.parentElement) {
      if (matchTokensFromEnd(p, tokens, idx - 2, scopeRoot)) return true;
    }
    return false;
  }
  return false;
}

function el(tagName, attrs = {}, children = []) {
  const node = {
    tagName: tagName.toUpperCase(),
    attrs,
    children: [],
    parentElement: null,
    nextElementSibling: null,
    href: attrs.href || '',
    src: attrs.src || '',
    innerText: children.map(c => typeof c === 'string' ? c : c.innerText).filter(Boolean).join(' '),
    textContent: children.map(c => typeof c === 'string' ? c : c.textContent).filter(Boolean).join(' '),
    getClientRects: () => attrs.hidden ? [] : [1],
    getAttribute(name) { return this.attrs[name] ?? null; },
    querySelectorAll(selector) {
      const parts = splitTopLevel(selector, ',');
      const all = [];
      const visit = cur => {
        for (const child of cur.children) {
          all.push(child);
          visit(child);
        }
      };
      visit(this);
      const found = [];
      const seen = new Set();
      for (const candidate of all) {
        const matches = parts.some(p => {
          const tokens = tokenizeChain(p);
          return matchTokensFromEnd(candidate, tokens, tokens.length - 1, this);
        });
        if (matches && !seen.has(candidate)) {
          seen.add(candidate);
          found.push(candidate);
        }
      }
      return found;
    },
    querySelector(selector) {
      return this.querySelectorAll(selector)[0] || null;
    },
  };
  let prev = null;
  for (const child of children) {
    if (typeof child !== 'string') {
      child.parentElement = node;
      if (prev) prev.nextElementSibling = child;
      prev = child;
      node.children.push(child);
    }
  }
  return node;
}

function run(url, rootNodes = []) {
  const location = new URL(url);
  const rootDoc = el('body', {}, rootNodes);
  const document = {
    querySelectorAll: s => rootDoc.querySelectorAll(s),
    querySelector: s => rootDoc.querySelector(s),
  };
  const fn = vm.runInNewContext(`(${script})`, {
    URL,
    location,
    document,
    getComputedStyle: () => ({display: 'block', visibility: 'visible', opacity: '1'}),
  });
  return fn();
}

test('extracts school top card and <dl> overview fields', () => {
  const main = el('main', {}, [
    el('section', {class: 'org-top-card'}, [
      el('img', {class: 'org-top-card-primary-content__logo', src: 'https://media.licdn.com/dms/image/school-logo.png'}),
      el('h1', {}, ['Stanford University']),
      el('p', {class: 'org-top-card-summary__tagline'}, ['A place for learning, discovery, innovation, expression and discourse']),
      el('div', {class: 'org-top-card-summary-info-list__info-item'}, ['Higher Education']),
      el('div', {class: 'org-top-card-summary-info-list__info-item'}, ['Stanford, California']),
      el('div', {class: 'org-top-card-summary-info-list__info-item'}, ['1,500,000 followers']),
    ]),
    el('section', {}, [
      el('h2', {}, ['Overview']),
      el('p', {}, ['Stanford University is a private research university in Stanford, California.']),
      el('dl', {}, [
        el('dt', {}, ['Website']),
        el('dd', {}, [el('a', {href: 'https://www.stanford.edu'}, ['https://www.stanford.edu'])]),
        el('dt', {}, ['Industry']),
        el('dd', {}, ['Higher Education']),
        el('dt', {}, ['Company size']),
        el('dd', {}, ['10,001+ employees']),
        el('dd', {}, ['245,120 associated members']),
        el('dt', {}, ['Headquarters']),
        el('dd', {}, ['Stanford, CA']),
        el('dt', {}, ['Founded']),
        el('dd', {}, ['1885']),
        el('dt', {}, ['Specialties']),
        el('dd', {}, ['Education, Research, Medicine, Engineering']),
      ]),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/school/stanford-university/about/', [main]));
  assert.deepEqual(res, {
    found: true,
    slug: 'stanford-university',
    url: 'https://www.linkedin.com/school/stanford-university/',
    name: 'Stanford University',
    tagline: 'A place for learning, discovery, innovation, expression and discourse',
    logo_url: 'https://media.licdn.com/dms/image/school-logo.png',
    followers_label: '1,500,000 followers',
    description: 'Stanford University is a private research university in Stanford, California.',
    website: 'https://www.stanford.edu/',
    industry: 'Higher Education',
    size: '10,001+ employees',
    alumni_count: 245120,
    headquarters: 'Stanford, CA',
    founded: '1885',
    specialties: 'Education, Research, Medicine, Engineering',
  });
});

test('handles 404/unavailable and loading states', () => {
  assert.deepEqual(plain(run('https://www.linkedin.com/404', [])), {found: false});

  const unavailableMain = el('main', {}, [
    el('h1', {}, ['This page is not available']),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/school/missing-school/about/', [unavailableMain])), {
    found: false,
  });

  // Loading: only h1 rendered, no overview section yet
  const loadingMain = el('main', {}, [
    el('h1', {}, ['MIT']),
  ]);
  assert.equal(run('https://www.linkedin.com/school/mit/about/', [loadingMain]), null);

  // Off-route
  assert.equal(run('https://www.linkedin.com/company/mit/about/', [unavailableMain]), null);
});
