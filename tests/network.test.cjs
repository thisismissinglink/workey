const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');

const script = loadScript('network.js');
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
    href: attrs.href || '',
    innerText: children.map(c => typeof c === 'string' ? c : c.innerText).filter(Boolean).join(' '),
    textContent: children.map(c => typeof c === 'string' ? c : c.textContent).filter(Boolean).join(' '),
    getClientRects: () => (attrs.hidden || attrs.display === 'contents') ? [] : [1],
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
    getComputedStyle: node => ({
      display: node?.attrs?.display || 'block',
      visibility: 'visible',
      opacity: '1',
    }),
  });
  return fn(opts);
}

test('extracts SDUI connections and respects limit', () => {
  const main = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [
      el('div', {componentkey: 'ConnectionCard_abc1'}, [
        el('a', {href: 'https://www.linkedin.com/in/ada-lovelace/?trk=conn'}, [
          el('p', {}, ['Ada Lovelace']),
        ]),
        el('p', {}, ['Mathematician & First Programmer']),
        el('p', {}, ['Connected on March 10, 2024']),
        el('button', {}, ['Message']),
      ]),
      el('div', {componentkey: 'ConnectionCard_abc2'}, [
        el('a', {href: 'https://www.linkedin.com/in/grace-hopper/'}, [
          el('p', {}, ['Grace Hopper']),
        ]),
        el('p', {}, ['Compiler Pioneer']),
        el('p', {}, ['Connected on April 2, 2024']),
      ]),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/mynetwork/invite-connect/connections/', [main], {mode: 'connections', limit: 1}));
  assert.deepEqual(res, {
    items: [
      {
        slug: 'ada-lovelace',
        name: 'Ada Lovelace',
        headline: 'Mathematician & First Programmer',
        connected_label: 'Connected on March 10, 2024',
        profile_url: 'https://www.linkedin.com/in/ada-lovelace/',
      },
    ],
  });
});

test('supports classic .mn-connection-card fallback', () => {
  const main = el('main', {id: 'workspace'}, [
    el('div', {class: 'mn-connection-card'}, [
      el('a', {href: 'https://www.linkedin.com/in/alan-turing/'}, [
        el('span', {class: 'mn-connection-card__name'}, ['Alan Turing']),
      ]),
      el('span', {class: 'mn-connection-card__occupation'}, ['Computer Scientist']),
      el('time', {class: 'time-badge'}, ['Connected 2 weeks ago']),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/mynetwork/invite-connect/connections/', [main], {mode: 'connections'}));
  assert.deepEqual(res, {
    items: [
      {
        slug: 'alan-turing',
        name: 'Alan Turing',
        headline: 'Computer Scientist',
        connected_label: 'Connected 2 weeks ago',
        profile_url: 'https://www.linkedin.com/in/alan-turing/',
      },
    ],
  });
});

test('extracts invitations and strictly excludes PYMK cards with ConnectButtonstate:invitation:', () => {
  const main = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [
      el('div', {componentkey: 'invitation_manager_row_urn:li:fsd_invitation:9001'}, [
        el('a', {href: 'https://www.linkedin.com/in/linus-torvalds/'}, [
          el('p', {}, ['Linus Torvalds']),
        ]),
        el('p', {}, ['Creator of Linux']),
        el('blockquote', {}, ['Let us collaborate on kernel tooling.']),
        el('p', {}, ['Sent 3 days ago']),
        el('button', {}, ['Accept']),
        el('button', {}, ['Ignore']),
      ]),
      // PYMK card with ConnectButtonstate:invitation: MUST be excluded!
      el('div', {componentkey: 'ConnectButtonstate:invitation:777777'}, [
        el('a', {href: 'https://www.linkedin.com/in/pymk-person/'}, [
          el('p', {}, ['PYMK Suggested Person']),
        ]),
        el('p', {}, ['Recommended based on your profile']),
        el('button', {}, ['Connect']),
      ]),
      // Even a nested invitation-like key inside ConnectButtonstate:invitation: must be excluded
      el('div', {componentkey: 'ConnectButtonstate:invitation:888888'}, [
        el('div', {componentkey: 'invitation_manager_row_nested_bad'}, [
          el('a', {href: 'https://www.linkedin.com/in/nested-pymk/'}, [
            el('p', {}, ['Nested PYMK']),
          ]),
        ]),
      ]),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/mynetwork/invitation-manager/received/', [main], {mode: 'invitations'}));
  assert.deepEqual(res, {
    items: [
      {
        id: 'urn:li:fsd_invitation:9001',
        slug: 'linus-torvalds',
        name: 'Linus Torvalds',
        headline: 'Creator of Linux',
        message: 'Let us collaborate on kernel tooling.',
        sent_label: 'Sent 3 days ago',
        profile_url: 'https://www.linkedin.com/in/linus-torvalds/',
      },
    ],
  });
});

test('handles empty state, loading state, and invalid mode/route', () => {
  const emptyConnections = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, []),
    el('h2', {}, ["You don't have any connections yet"]),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/mynetwork/invite-connect/connections/', [emptyConnections], {mode: 'connections'})), {
    items: [],
    empty: true,
  });

  const emptyInvitations = el('main', {id: 'workspace'}, [
    el('p', {}, ['No pending invitations']),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/mynetwork/invitation-manager/sent/', [emptyInvitations], {mode: 'invitations'})), {
    items: [],
    empty: true,
  });

  const loadingMain = el('main', {id: 'workspace'}, [el('div', {'data-testid': 'lazy-column'}, [])]);
  assert.equal(run('https://www.linkedin.com/mynetwork/invite-connect/connections/', [loadingMain], {mode: 'connections'}), null);
  assert.equal(run('https://www.linkedin.com/mynetwork/invitation-manager/received/', [loadingMain], {mode: 'invitations'}), null);
  assert.equal(run('https://www.linkedin.com/mynetwork/invitation-manager/received/', [emptyInvitations], {mode: 'unknown'}), null);
  assert.equal(run('https://www.linkedin.com/feed/', [emptyConnections], {mode: 'connections'}), null);
});

test('handles live SDUI invitation row with display:contents, encoded profile URL, and Spanish empty states', () => {
  const main = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [
      el('div', {componentkey: 'invitation_manager_row_urn:li:fsd_invitation:4242', display: 'contents'}, [
        el('div', {}, [
          el('div', {role: 'listitem', componentkey: 'urn:li:fsd_invitation:4242'}, [
            el('div', {}, [
              el('a', {href: 'https://www.linkedin.com/in/jos%C3%A9-garc%C3%ADa/'}, []),
            ]),
            el('div', {}, [
              el('p', {}, [
                el('a', {href: 'https://www.linkedin.com/in/jos%C3%A9-garc%C3%ADa/'}, [
                  el('span', {}, []),
                  'José García',
                ]),
              ]),
              el('p', {}, ['Staff Engineer']),
              el('span', {}, ['Recibida hace 2 días']),
            ]),
            el('button', {}, [el('span', {}, ['Ignorar'])]),
            el('button', {}, [el('span', {}, ['Aceptar'])]),
          ]),
        ]),
      ]),
      // PYMK card inside lazy-column with ConnectButtonstate:invitation: on a descendant button must be excluded
      el('div', {componentkey: 'invitation_manager_row_pymk_descendant'}, [
        el('a', {href: 'https://www.linkedin.com/in/pymk-desc/'}, [el('p', {}, ['PYMK Descendant'])]),
        el('button', {componentkey: 'ConnectButtonstate:invitation:9999'}, ['Connect']),
      ]),
    ]),
  ]);

  const res = plain(run('https://www.linkedin.com/mynetwork/invitation-manager/received/', [main], {mode: 'invitations', limit: 3}));
  assert.deepEqual(res, {
    items: [
      {
        id: 'urn:li:fsd_invitation:4242',
        name: 'José García',
        headline: 'Staff Engineer',
        sent_label: 'Recibida hace 2 días',
        profile_url: 'https://www.linkedin.com/in/jos%C3%A9-garc%C3%ADa/',
      },
    ],
  });

  const spanishEmpty = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [
      el('p', {}, ['Gestionar invitaciones']),
      el('span', {}, ['No tienes invitaciones pendientes']),
    ]),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/mynetwork/invitation-manager/received/', [spanishEmpty], {mode: 'invitations'})), {
    items: [],
    empty: true,
  });

  const sentEmpty = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [
      el('span', {}, ["You haven't sent any invitations"]),
    ]),
  ]);
  assert.deepEqual(plain(run('https://www.linkedin.com/mynetwork/invitation-manager/sent/', [sentEmpty], {mode: 'invitations'})), {
    items: [],
    empty: true,
  });
});
