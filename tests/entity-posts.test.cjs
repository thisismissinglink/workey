const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('entity_posts.js');

function matchesSimple(node, sel) {
  const tag = node.tagName.toLowerCase();
  const cls = String(node.attrs.class || '').split(/\s+/).filter(Boolean);
  const parts = sel.match(/(?:^[a-z0-9-]+|\.[A-Za-z0-9_-]+|#[A-Za-z0-9_-]+|\[[^\]]+\])/gi) || [];
  if (!parts.length || parts.join('') !== sel) return false;
  for (const part of parts) {
    if (part.startsWith('.')) {
      if (!cls.includes(part.slice(1))) return false;
    } else if (part.startsWith('#')) {
      if (node.getAttribute('id') !== part.slice(1)) return false;
    } else if (part.startsWith('[')) {
      const m = part.match(/^\[([A-Za-z0-9_-]+)(?:(\^=|\*=|=)"([^"]*)"(?:\s+(i))?)?\]$/);
      if (!m) return false;
      const val = node.getAttribute(m[1]);
      if (val === null) return false;
      if (m[2]) {
        const hay = m[4] ? String(val).toLowerCase() : String(val);
        const needle = m[4] ? m[3].toLowerCase() : m[3];
        if (m[2] === '=' && hay !== needle) return false;
        if (m[2] === '^=' && !hay.startsWith(needle)) return false;
        if (m[2] === '*=' && !hay.includes(needle)) return false;
      }
    } else if (tag !== part.toLowerCase()) {
      return false;
    }
  }
  return true;
}

function el(tagName, attrs = {}, children = []) {
  const node = {
    tagName: tagName.toUpperCase(),
    attrs,
    children: [],
    parentElement: null,
    href: attrs.href || '',
    innerText: children.map(x => typeof x === 'string' ? x : x.innerText).filter(Boolean).join('\n'),
    textContent: children.map(x => typeof x === 'string' ? x : x.textContent).filter(Boolean).join('\n'),
    getClientRects: () => attrs.hiddenRect ? [] : [1],
    styleVisibility: attrs.visibility || '',
    styleDisplay: attrs.display || '',
    styleOpacity: attrs.opacity ?? '',
    getAttribute(name) { return this.attrs[name] ?? null; },
    querySelectorAll(selector) {
      const selectors = selector.split(',').map(s => s.trim()).filter(Boolean);
      const found = [];
      const visit = parent => parent.children.forEach(child => {
        if (selectors.some(sel => matchesSimple(child, sel))) found.push(child);
        visit(child);
      });
      visit(this);
      return found;
    },
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; },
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
    querySelectorAll: selector => rootDoc.querySelectorAll(selector),
    querySelector: selector => rootDoc.querySelector(selector),
  };
  const fn = vm.runInNewContext(`(${script})`, {
    URL,
    location,
    document,
    getComputedStyle: node => ({
      visibility: node.styleVisibility,
      display: node.styleDisplay,
      opacity: node.styleOpacity,
    }),
  });
  const out = fn(opts);
  return out === null ? null : JSON.parse(JSON.stringify(out));
}

test('extracts SDUI profile posts from lazy-column bounded by limit', () => {
  const card1 = el('div', {role: 'listitem', componentkey: 'update-card-focusPostOneFeedType_PROFILE', 'data-urn': 'urn:li:activity:111111'}, [
    el('a', {href: 'https://www.linkedin.com/in/jane-doe/?trk=activity'}, [el('p', {}, ['Jane Doe'])]),
    el('p', {}, ['4h']),
    el('span', {'data-testid': 'expandable-text-box'}, [
      'First profile update text.',
      el('button', {'data-testid': 'expandable-text-button'}, ['... more']),
    ]),
    el('a', {href: 'https://www.linkedin.com/feed/update/urn:li:activity:111111/?ref=1'}, ['View post']),
    el('button', {}, [el('svg', {id: 'thumbs-up-outline-feed-compact'}), el('span', {}, ['25'])]),
    el('button', {}, [el('svg', {id: 'comment-outline-feed-compact'}), el('span', {}, ['4'])]),
  ]);
  const card2 = el('div', {role: 'listitem', componentkey: 'update-card-focusPostTwoFeedType_PROFILE', 'data-urn': 'urn:li:activity:222222'}, [
    el('a', {href: 'https://www.linkedin.com/in/jane-doe/'}, [el('p', {}, ['Jane Doe'])]),
    el('p', {}, ['2d']),
    el('span', {'data-testid': 'expandable-text-box'}, ['Second profile update text.']),
  ]);
  const workspace = el('main', {id: 'workspace'}, [
    el('div', {'data-testid': 'lazy-column'}, [card1, card2]),
  ]);

  const result = run('https://www.linkedin.com/in/jane-doe/recent-activity/all/', [workspace], {limit: 1});
  assert.equal(result.found, true);
  assert.equal(result.url, 'https://www.linkedin.com/in/jane-doe/recent-activity/all/');
  assert.equal(result.items.length, 1);
  assert.deepEqual(result.items[0], {
    id: '111111',
    urn: 'urn:li:activity:111111',
    url: 'https://www.linkedin.com/feed/update/urn:li:activity:111111/',
    author_name: 'Jane Doe',
    author_url: 'https://www.linkedin.com/in/jane-doe/',
    text: 'First profile update text.',
    published_label: '4h',
    reactions_label: '25',
    comments_label: '4',
  });
});

test('extracts classic company posts from .feed-shared-update-v2 and [data-urn]', () => {
  const main = el('main', {}, [
    el('div', {class: 'feed-shared-update-v2', 'data-urn': 'urn:li:ugcPost:333333'}, [
      el('div', {class: 'update-components-actor__container'}, [
        el('a', {href: 'https://www.linkedin.com/company/acme-corp/'}, [
          el('span', {class: 'update-components-actor__name'}, ['Acme Corp']),
        ]),
        el('span', {class: 'update-components-actor__sub-description'}, ['1w •']),
      ]),
      el('div', {class: 'feed-shared-update-v2__description'}, ['Hiring engineers across Europe!']),
      el('span', {class: 'social-details-social-counts__reactions-count'}, ['140']),
      el('button', {class: 'social-details-social-counts__comments'}, ['19 comments']),
    ]),
  ]);

  const result = run('https://www.linkedin.com/company/acme-corp/posts/', [main], {limit: 10});
  assert.equal(result.found, true);
  assert.equal(result.items.length, 1);
  assert.deepEqual(result.items[0], {
    id: '333333',
    urn: 'urn:li:ugcPost:333333',
    url: 'https://www.linkedin.com/feed/update/urn:li:ugcPost:333333/',
    author_name: 'Acme Corp',
    author_url: 'https://www.linkedin.com/company/acme-corp/',
    text: 'Hiring engineers across Europe!',
    published_label: '1w',
    reactions_label: '140',
    comments_label: '19 comments',
  });
});

test('handles empty state, loading state, and 404', () => {
  const emptyMain = el('main', {id: 'workspace'}, [
    el('div', {class: 'artdeco-empty-state'}, [
      el('p', {}, ['Nothing to see for now']),
    ]),
  ]);
  assert.deepEqual(
    run('https://www.linkedin.com/in/quiet-user/recent-activity/all/', [emptyMain], {limit: 10}),
    {
      found: true,
      empty: true,
      url: 'https://www.linkedin.com/in/quiet-user/recent-activity/all/',
      items: [],
    }
  );

  const loadingMain = el('main', {id: 'workspace'}, [el('div', {}, [])]);
  assert.equal(run('https://www.linkedin.com/company/acme-corp/posts/', [loadingMain]), null);

  assert.deepEqual(run('https://www.linkedin.com/404', []), {found: false});
  const missingCompany = el('main', {}, [el('h1', {}, ['This page is not available'])]);
  assert.deepEqual(run('https://www.linkedin.com/company/missing-co/posts/', [missingCompany]), {found: false});
});
