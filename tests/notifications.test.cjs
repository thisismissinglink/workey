const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');

const script = loadScript('notifications.js');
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
  let s = selector.trim();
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
  if (!rest) return false;
  if (rest === ':scope') return false;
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
      const m = rest.match(/^\[([A-Za-z0-9_-]+)(?:(\^=|\*=|=)"([^"]*)"(\s+i)?)?\]/);
      if (!m) return false;
      const val = el.getAttribute(m[1]);
      if (val === null || val === undefined) return false;
      if (m[2]) {
        const hay = m[4] ? String(val).toLowerCase() : String(val);
        const needle = m[4] ? m[3].toLowerCase() : m[3];
        if (m[2] === '=' && hay !== needle) return false;
        if (m[2] === '^=' && !hay.startsWith(needle)) return false;
        if (m[2] === '*=' && !hay.includes(needle)) return false;
      }
      rest = rest.slice(m[0].length);
    } else {
      return false;
    }
  }
  return true;
}

function matchTokensFromEnd(node, tokens, idx, scopeRoot) {
  if (tokens[idx] === ':scope') {
    return idx === 0 && node === scopeRoot;
  }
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
    href: attrs.href || '',
    innerText: children.map(c => typeof c === 'string' ? c : c.innerText).filter(Boolean).join(' '),
    textContent: children.map(c => typeof c === 'string' ? c : c.textContent).filter(Boolean).join(' '),
    getClientRects: () => attrs.hidden ? [] : [1],
    getAttribute(name) { return this.attrs[name] ?? null; },
    closest(selector) {
      const parts = splitTopLevel(selector, ',');
      for (let cur = this; cur; cur = cur.parentElement) {
        if (parts.some(p => {
          const tokens = tokenizeChain(p);
          return matchTokensFromEnd(cur, tokens, tokens.length - 1, this);
        })) return cur;
      }
      return null;
    },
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
  for (const child of children) {
    if (typeof child !== 'string') {
      child.parentElement = node;
      node.children.push(child);
    }
  }
  return node;
}

function run(url, rootNodes = [], opts = {}) {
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
  return fn(opts);
}

test('extracts SDUI notifications, skips dividers and promo games/premium cards', () => {
  const main = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [
      // Real unread notification
      el('div', {}, [
        el('div', {'data-display-contents': ''}, [
          el('div', {componentkey: 'nt_card_1', 'data-unread': 'true'}, [
            el('a', {href: 'https://www.linkedin.com/feed/update/urn:li:activity:111/?trk=notif'}, [
              'Jane Doe commented on your post',
            ]),
            el('p', {}, ['2h']),
          ]),
        ]),
      ]),
      // Divider wrapper
      el('div', {}, [
        el('div', {'data-display-contents': ''}, [
          el('div', {componentkey: 'divider_1', role: 'separator'}, []),
        ]),
      ]),
      // Empty wrapper
      el('div', {}, [
        el('div', {'data-display-contents': ''}, [
          el('div', {componentkey: 'nt_empty_wrapper'}, []),
        ]),
      ]),
      // Promotional games card
      el('div', {}, [
        el('div', {'data-display-contents': ''}, [
          el('div', {componentkey: 'nt_games_card'}, [
            el('a', {href: 'https://www.linkedin.com/games/queens/'}, ['Play Queens today!']),
            el('span', {}, ['1h']),
          ]),
        ]),
      ]),
      // Promotional premium upsell card
      el('div', {}, [
        el('div', {'data-display-contents': ''}, [
          el('div', {componentkey: 'nt_upsell_card'}, [
            el('a', {href: 'https://www.linkedin.com/premium/products/'}, ['Try Premium for free']),
            el('span', {}, ['Promoted']),
          ]),
        ]),
      ]),
      // Read notification
      el('div', {}, [
        el('div', {'data-display-contents': ''}, [
          el('div', {componentkey: 'nt_card_2'}, [
            el('a', {href: 'https://www.linkedin.com/in/john-smith/?lipi=abc'}, ['John Smith viewed your profile']),
            el('time', {}, ['1d']),
          ]),
        ]),
      ]),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/notifications/', [main]));
  assert.deepEqual(res, {
    items: [
      {
        id: 'nt_card_1',
        text: 'Jane Doe commented on your post 2h',
        url: 'https://www.linkedin.com/feed/update/urn:li:activity:111/',
        time_label: '2h',
        unread: true,
      },
      {
        id: 'nt_card_2',
        text: 'John Smith viewed your profile 1d',
        url: 'https://www.linkedin.com/in/john-smith/',
        time_label: '1d',
      },
    ],
  });
});

test('supports classic .nt-card fallback and respects limit', () => {
  const cards = [1, 2, 3].map(i =>
    el('div', {class: `nt-card${i === 1 ? ' nt-card--unread' : ''}`, id: `classic-${i}`}, [
      el('a', {href: `https://www.linkedin.com/posts/post-${i}`}, [`Notification ${i}`]),
      el('span', {class: 'nt-card__time-ago'}, [`${i}h`]),
    ])
  );
  const main = el('main', {id: 'workspace'}, cards);
  const res = plain(run('https://www.linkedin.com/notifications/', [main], {limit: 2}));
  assert.equal(res.items.length, 2);
  assert.equal(res.items[0].id, 'classic-1');
  assert.equal(res.items[0].unread, true);
  assert.equal(res.items[1].id, 'classic-2');
  assert.equal(res.items[1].unread, undefined);
});

test('handles empty state, loading state, and off-route', () => {
  const loadingMain = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, []),
  ]);
  assert.equal(run('https://www.linkedin.com/notifications/', [loadingMain]), null);

  const emptyMain = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, []),
    el('h2', {}, ["You're all caught up"]),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/notifications/', [emptyMain])), {
    items: [],
    empty: true,
  });

  assert.equal(run('https://www.linkedin.com/feed/', [emptyMain]), null);
});
