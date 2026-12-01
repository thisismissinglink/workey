const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('post_detail.js');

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
    src: attrs.src || '',
    currentSrc: attrs.currentSrc || attrs.src || '',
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

test('extracts SDUI post detail, counts, safe media, and comments', () => {
  const workspace = el('main', {id: 'workspace'}, [
    el('div', {componentkey: 'update-card-focusAbCd1234FeedType_DETAIL', 'data-urn': 'urn:li:activity:7123456789'}, [
      el('div', {}, [
        el('a', {href: 'https://www.linkedin.com/in/jane-doe/?trk=post'}, [
          el('p', {}, ['Jane Doe • 1st']),
          el('img', {src: 'https://media.licdn.com/dms/image/avatar.jpg', alt: 'View profile'}),
        ]),
        el('p', {}, ['Staff Engineer at Workey']),
        el('p', {}, ['3h • Edited']),
      ]),
      el('span', {'data-testid': 'expandable-text-box'}, [
        'Shipping a clean LinkedIn post extractor today.\nSecond paragraph here.',
        el('button', {'data-testid': 'expandable-text-button'}, ['... more']),
      ]),
      el('img', {src: 'https://media.licdn.com/dms/image/post-diagram.png', alt: 'Architecture diagram'}),
      el('img', {src: 'http://insecure.example.com/bad.png', alt: 'Insecure'}),
      el('video', {src: 'https://dms.licdn.com/playlist/video.mp4'}),
      el('div', {}, [
        el('button', {}, [el('svg', {id: 'thumbs-up-outline-feed-compact'}), el('span', {}, ['1,234'])]),
        el('button', {}, [el('svg', {id: 'comment-outline-feed-compact'}), el('span', {}, ['18'])]),
        el('button', {}, [el('svg', {id: 'arrows-swap-outline-feed-compact'}), el('span', {}, ['7'])]),
      ]),
      el('div', {id: 'replaceableComment_c101'}, [
        el('div', {}, [
          el('a', {href: 'https://www.linkedin.com/in/alex-smith/'}, [el('p', {}, ['Alex Smith'])]),
          el('p', {}, ['Principal Architect']),
          el('p', {}, ['2h']),
        ]),
        el('span', {'data-testid': 'expandable-text-box'}, ['Great writeup!']),
      ]),
      el('div', {componentkey: 'CommentComponentReference_c102'}, [
        el('div', {}, [
          el('a', {href: 'https://www.linkedin.com/company/workey-ai/'}, [el('p', {}, ['Workey AI'])]),
          el('p', {}, ['1h']),
        ]),
        el('span', {'data-testid': 'expandable-text-box'}, ['Thanks for sharing!']),
      ]),
    ]),
  ]);

  const result = JSON.parse(JSON.stringify(
    run('https://www.linkedin.com/feed/update/urn:li:activity:7123456789/', [workspace], {maxComments: 20})
  ));

  assert.equal(result.found, true);
  assert.equal(result.id, '7123456789');
  assert.equal(result.urn, 'urn:li:activity:7123456789');
  assert.equal(result.url, 'https://www.linkedin.com/feed/update/urn:li:activity:7123456789/');
  assert.deepEqual(result.author, {
    name: 'Jane Doe',
    headline: 'Staff Engineer at Workey',
    url: 'https://www.linkedin.com/in/jane-doe/',
    entity_type: 'person',
  });
  assert.equal(result.text, 'Shipping a clean LinkedIn post extractor today.\nSecond paragraph here.');
  assert.equal(result.published_label, '3h');
  assert.equal(result.reactions_count, 1234);
  assert.equal(result.comments_count, 18);
  assert.equal(result.reposts_count, 7);
  assert.deepEqual(result.media_urls, [
    'https://media.licdn.com/dms/image/post-diagram.png',
    'https://dms.licdn.com/playlist/video.mp4',
  ]);
  assert.deepEqual(result.comments, [
    {
      id: 'c101',
      author_name: 'Alex Smith',
      author_headline: 'Principal Architect',
      author_url: 'https://www.linkedin.com/in/alex-smith/',
      text: 'Great writeup!',
      published_label: '2h',
    },
    {
      id: 'c102',
      author_name: 'Workey AI',
      author_url: 'https://www.linkedin.com/company/workey-ai/',
      text: 'Thanks for sharing!',
      published_label: '1h',
    },
  ]);
});

test('extracts classic feed-shared-update-v2 /posts/ page with company author and maxComments cap', () => {
  const main = el('main', {}, [
    el('div', {class: 'feed-shared-update-v2', 'data-urn': 'urn:li:ugcPost:7987654321'}, [
      el('div', {class: 'update-components-actor__container'}, [
        el('a', {href: 'https://www.linkedin.com/company/acme-corp/?lipi=123'}, [
          el('span', {class: 'update-components-actor__name'}, ['Acme Corp']),
        ]),
        el('span', {class: 'update-components-actor__description'}, ['120,000 followers']),
        el('span', {class: 'update-components-actor__sub-description'}, ['2d •']),
      ]),
      el('div', {class: 'feed-shared-update-v2__description'}, ['We just released v2.0!']),
      el('a', {href: 'https://media.licdn.com/dms/document/release-notes.pdf', class: 'feed-shared-document'}, ['Release Notes']),
      el('div', {}, [
        el('span', {class: 'social-details-social-counts__reactions-count'}, ['42']),
        el('button', {class: 'social-details-social-counts__comments'}, ['2 comments']),
        el('button', {'aria-label': '5 reposts'}, ['5 reposts']),
      ]),
      el('article', {class: 'comments-comment-item', 'data-id': 'urn:li:comment:1'}, [
        el('a', {href: 'https://www.linkedin.com/in/dev-one/'}, [
          el('span', {class: 'comments-post-meta__name-text'}, ['Dev One']),
        ]),
        el('span', {class: 'comments-post-meta__headline'}, ['Backend Developer']),
        el('time', {class: 'comments-comment-item__timestamp'}, ['1d']),
        el('div', {class: 'comments-comment-item__main-content'}, ['Congrats on the release!']),
      ]),
      el('article', {class: 'comments-comment-entity', 'data-id': 'urn:li:comment:2'}, [
        el('a', {href: 'https://www.linkedin.com/in/dev-two/'}, [
          el('span', {class: 'comments-comment-meta__description-title'}, ['Dev Two']),
        ]),
        el('div', {class: 'comments-comment-entity__content'}, ['Awesome!']),
      ]),
    ]),
  ]);

  const result = JSON.parse(JSON.stringify(
    run('https://www.linkedin.com/posts/acme-corp_launch-activity-7987654321-abcd/', [main], {maxComments: 1})
  ));

  assert.equal(result.found, true);
  assert.equal(result.id, '7987654321');
  assert.equal(result.urn, 'urn:li:ugcPost:7987654321');
  assert.equal(result.author.entity_type, 'company');
  assert.equal(result.author.url, 'https://www.linkedin.com/company/acme-corp/');
  assert.equal(result.reactions_count, 42);
  assert.equal(result.comments_count, 2);
  assert.equal(result.reposts_count, 5);
  assert.deepEqual(result.media_urls, ['https://media.licdn.com/dms/document/release-notes.pdf']);
  assert.equal(result.comments.length, 1);
  assert.equal(result.comments[0].id, 'urn:li:comment:1');
  assert.equal(result.comments[0].text, 'Congrats on the release!');
});

test('returns null while loading and {found: false} on unavailable/404 pages', () => {
  const loadingMain = el('main', {id: 'workspace'}, [el('div', {}, [])]);
  assert.equal(run('https://www.linkedin.com/feed/update/urn:li:activity:7123456789/', [loadingMain]), null);

  assert.deepEqual(run('https://www.linkedin.com/404', []), {found: false});

  const unavailable = el('main', {}, [el('h1', {}, ['This post is not available'])]);
  assert.deepEqual(run('https://www.linkedin.com/feed/update/urn:li:activity:999/', [unavailable]), {found: false});
});
