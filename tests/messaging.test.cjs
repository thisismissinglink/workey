const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');

const script = loadScript('messaging.js');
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

test('extracts conversations, detects unread, and skips occluded items without text', () => {
  const list = el('ul', {class: 'msg-conversations-container__conversations-list'}, [
    el('li', {class: 'msg-conversation-listitem'}, [
      el('div', {class: 'msg-conversation-card', id: 'ember101', 'data-entity-urn': 'urn:li:msg_conversation:101'}, [
        el('h3', {class: 'msg-conversation-listitem__participant-names'}, ['Jane Doe']),
        el('time', {class: 'msg-conversation-listitem__time-stamp'}, ['10:30 AM']),
        el('p', {class: 'msg-conversation-card__message-snippet'}, ['Sounds good, let us meet tomorrow!']),
        el('span', {class: 'msg-conversation-card__unread-count'}, ['2']),
      ]),
    ]),
    // Occluded placeholder without text must be skipped
    el('li', {class: 'msg-conversation-listitem msg-conversation-card--occluded'}, [
      el('div', {class: 'msg-conversation-card msg-conversation-card--occluded', id: 'ember102'}, []),
    ]),
    // Read conversation with id from .msg-conversation-card[id]
    el('li', {class: 'msg-conversation-listitem'}, [
      el('div', {class: 'msg-conversation-card', id: 'ember103'}, [
        el('h3', {class: 'msg-conversation-listitem__participant-names'}, ['Bob Builder']),
        el('time', {class: 'msg-conversation-listitem__time-stamp'}, ['Yesterday']),
        el('p', {class: 'msg-conversation-card__message-snippet'}, ['Thanks for the update.']),
      ]),
    ]),
    // Unread via class
    el('li', {class: 'msg-conversation-listitem'}, [
      el('div', {class: 'msg-conversation-card msg-conversation-card--unread', id: 'ember104'}, [
        el('h3', {class: 'msg-conversation-listitem__participant-names'}, ['Alice']),
        el('time', {class: 'msg-conversation-listitem__time-stamp'}, ['May 1']),
        el('p', {class: 'msg-conversation-card__message-snippet'}, ['Ping']),
      ]),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/messaging/', [el('main', {}, [list])]));
  assert.deepEqual(res, {
    items: [
      {
        id: 'urn:li:msg_conversation:101',
        participants: 'Jane Doe',
        timestamp_label: '10:30 AM',
        snippet: 'Sounds good, let us meet tomorrow!',
        unread: true,
      },
      {
        id: 'ember103',
        participants: 'Bob Builder',
        timestamp_label: 'Yesterday',
        snippet: 'Thanks for the update.',
        unread: false,
      },
      {
        id: 'ember104',
        participants: 'Alice',
        timestamp_label: 'May 1',
        snippet: 'Ping',
        unread: true,
      },
    ],
  });

  const limited = plain(run('https://www.linkedin.com/messaging/', [el('main', {}, [list])], {limit: 2}));
  assert.equal(limited.items.length, 2);
});

test('handles empty state, loading state, and off-route', () => {
  assert.equal(run('https://www.linkedin.com/messaging/', [el('main', {}, [])]), null);

  const occludedOnly = el('ul', {class: 'msg-conversations-container__conversations-list'}, [
    el('li', {class: 'msg-conversation-listitem msg-conversation-card--occluded'}, []),
  ]);
  assert.equal(run('https://www.linkedin.com/messaging/', [el('main', {}, [occludedOnly])]), null);

  const emptyMain = el('main', {}, [
    el('div', {class: 'msg-conversations-container__empty-state'}, ['No messages']),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/messaging/', [emptyMain])), {
    items: [],
    empty: true,
  });

  assert.equal(run('https://www.linkedin.com/feed/', [emptyMain]), null);
});
