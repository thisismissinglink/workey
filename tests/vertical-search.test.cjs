const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');

const script = loadScript('vertical_search.js');
const origin = 'https://www.linkedin.com';
const plain = value => JSON.parse(JSON.stringify(value));

function splitSelectorList(selector) {
  return selector.split(',').map(s => s.trim()).filter(Boolean);
}

function matchesSingleSelector(node, sel) {
  if (sel === '*') return true;
  if (sel === '[role="list"] [role="listitem"]') return node.attrs.role === 'listitem';
  const parts = [];
  let rest = sel;
  const tagMatch = rest.match(/^[a-zA-Z0-9_-]+/);
  if (tagMatch) {
    parts.push({type: 'tag', value: tagMatch[0].toUpperCase()});
    rest = rest.slice(tagMatch[0].length);
  }
  while (rest.length > 0) {
    if (rest.startsWith('#')) {
      const m = rest.match(/^#([a-zA-Z0-9_-]+)/);
      if (!m) return false;
      parts.push({type: 'id', value: m[1]});
      rest = rest.slice(m[0].length);
    } else if (rest.startsWith('.')) {
      const m = rest.match(/^\.([a-zA-Z0-9_-]+)/);
      if (!m) return false;
      parts.push({type: 'class', value: m[1]});
      rest = rest.slice(m[0].length);
    } else if (rest.startsWith('[')) {
      const m = rest.match(/^\[([a-zA-Z0-9_-]+)(?:(\^=|\*=|=)"([^"]*)")?\]/);
      if (!m) return false;
      parts.push({type: 'attr', name: m[1], op: m[2] || '', value: m[3] ?? ''});
      rest = rest.slice(m[0].length);
    } else {
      return false;
    }
  }
  if (!parts.length) return false;
  return parts.every(part => {
    if (part.type === 'tag') return node.tagName === part.value;
    if (part.type === 'id') return node.attrs.id === part.value;
    if (part.type === 'class') {
      const classes = String(node.attrs.class || '').split(/\s+/).filter(Boolean);
      return classes.includes(part.value);
    }
    if (part.type === 'attr') {
      const actual = node.getAttribute(part.name);
      if (actual === null || actual === undefined) return false;
      if (!part.op) return true;
      if (part.op === '=') return String(actual) === part.value;
      if (part.op === '^=') return String(actual).startsWith(part.value);
      if (part.op === '*=') return String(actual).includes(part.value);
      return false;
    }
    return false;
  });
}

function el(tag, text = '', attrs = {}, children = []) {
  const node = {
    tagName: tag.toUpperCase(),
    innerText: text,
    textContent: text,
    attrs,
    children,
    href: attrs.href || '',
    disabled: Boolean(attrs.disabled),
    parentElement: null,
    getClientRects: () => (attrs.hidden ? [] : [{}]),
    getAttribute: key => (key in attrs ? attrs[key] : null),
    contains(other) {
      return children.some(child => child === other || child.contains(other));
    },
    querySelector(selector) {
      return this.querySelectorAll(selector)[0] || null;
    },
    querySelectorAll(selector) {
      const selectors = splitSelectorList(selector);
      const all = [];
      const walk = parent => {
        for (const child of parent.children) {
          all.push(child);
          walk(child);
        }
      };
      walk(this);

      const results = [];
      for (const candidate of all) {
        const matched = selectors.some(sel => {
          if (sel === '[role="list"] [role="listitem"]') {
            if (candidate.attrs.role !== 'listitem') return false;
            for (let p = candidate.parentElement; p; p = p.parentElement) {
              if (p.attrs.role === 'list') return true;
            }
            return false;
          }
          return matchesSingleSelector(candidate, sel);
        });
        if (matched) results.push(candidate);
      }
      return results;
    },
  };
  for (const child of children) {
    child.parentElement = node;
  }
  return node;
}

function runExtractor(main, pathname, queryObj, opts) {
  const url = new URL(pathname, origin);
  for (const [k, v] of Object.entries(queryObj || {})) {
    url.searchParams.set(k, String(v));
  }
  const encodedOpts = JSON.stringify(opts);
  return vm.runInNewContext(`(${script})(${encodedOpts})`, {
    URL,
    location: {origin, pathname: url.pathname, href: url.href},
    document: {
      querySelector: selector => {
        const parts = splitSelectorList(selector);
        if (!main) return null;
        return parts.some(p => matchesSingleSelector(main, p)) ? main : main.querySelector(selector);
      },
    },
  });
}

test('extracts posts vertical in SDUI layout with pagination', () => {
  const card1 = el('div', '', {role: 'listitem', componentkey: 'update-card-focus1234567890FeedType_MAIN'}, [
    el('a', '', {href: `${origin}/in/jane-doe/`}, [el('p', 'Jane Doe')]),
    el('p', '2h · Edited'),
    el('span', 'Building distributed systems in Go. See more', {'data-testid': 'expandable-text-box'}, [
      el('button', 'See more', {'data-testid': 'expandable-text-button'}),
    ]),
    el('a', 'View post', {href: `${origin}/feed/update/urn:li:activity:71001/?utm_source=share`}),
  ]);
  const card2 = el('div', '', {role: 'listitem', componentkey: 'update-card-focus9876543210FeedType_MAIN'}, [
    el('a', '', {href: `${origin}/company/acme-corp/`}, [el('p', 'Acme Corp')]),
    el('p', '1d'),
    el('span', 'Hiring backend engineers.', {'data-testid': 'expandable-text-box'}),
    el('a', 'View post', {href: `${origin}/posts/acme-corp_hiring-activity-71002-abcd`}),
  ]);
  const lazyCol = el('div', '', {'data-testid': 'lazy-column'}, [card1, card2]);
  const prevBtn = el('button', 'Previous', {'aria-label': 'Previous'});
  const currentBtn = el('button', '2', {'aria-label': 'Page 2', 'aria-current': 'true'});
  const nextBtn = el('button', 'Next', {'aria-label': 'Next'});
  const main = el('main', '', {id: 'workspace'}, [lazyCol, prevBtn, currentBtn, nextBtn]);

  const got = plain(runExtractor(main, '/search/results/content/', {keywords: 'golang', page: 2}, {vertical: 'posts'}));
  assert.deepEqual(got, {
    vertical: 'posts',
    query: 'golang',
    page: 2,
    url: `${origin}/search/results/content/?keywords=golang&page=2`,
    empty: false,
    has_next: true,
    has_previous: true,
    items: [
      {
        entity_type: 'post',
        id: '1234567890',
        author_name: 'Jane Doe',
        author_url: `${origin}/in/jane-doe/`,
        text: 'Building distributed systems in Go.',
        published_label: '2h',
        url: `${origin}/feed/update/urn:li:activity:71001/`,
      },
      {
        entity_type: 'post',
        id: '9876543210',
        author_name: 'Acme Corp',
        author_url: `${origin}/company/acme-corp/`,
        text: 'Hiring backend engineers.',
        published_label: '1d',
        url: `${origin}/posts/acme-corp_hiring-activity-71002-abcd`,
      },
    ],
  });
});

test('extracts posts vertical in classic layout fallback', () => {
  const card = el('div', '', {class: 'reusable-search__result-container'}, [
    el('div', '', {class: 'feed-shared-update-v2', 'data-urn': 'urn:li:activity:88001'}, [
      el('a', 'Alex Rivera', {href: `${origin}/in/alex-rivera/`}),
      el('time', '3d'),
      el('div', 'Classic layout post body.', {class: 'feed-shared-update-v2__description'}),
      el('a', 'Open', {href: `${origin}/feed/update/urn:li:activity:88001/`}),
    ]),
  ]);
  const main = el('main', '', {}, [card]);
  const got = plain(runExtractor(main, '/search/results/content/', {keywords: 'classic'}, {vertical: 'posts'}));
  assert.equal(got.items.length, 1);
  assert.deepEqual(got.items[0], {
    entity_type: 'post',
    id: 'urn:li:activity:88001',
    author_name: 'Alex Rivera',
    author_url: `${origin}/in/alex-rivera/`,
    text: 'Classic layout post body.',
    published_label: '3d',
    url: `${origin}/feed/update/urn:li:activity:88001/`,
  });
});

test('extracts schools vertical', () => {
  const card = el('div', '', {role: 'listitem'}, [
    el('a', '', {href: `${origin}/school/stanford-university/`}, [el('p', 'Stanford University')]),
    el('p', 'Higher Education · Stanford, CA'),
    el('p', '500K alumni on LinkedIn'),
    el('button', 'Follow'),
  ]);
  const lazyCol = el('div', '', {'data-testid': 'lazy-column'}, [card]);
  const currentBtn = el('button', '1', {'aria-label': 'Page 1', 'aria-current': 'true'});
  const main = el('main', '', {id: 'workspace'}, [lazyCol, currentBtn]);

  const got = plain(runExtractor(main, '/search/results/schools/', {keywords: 'stanford'}, {vertical: 'schools'}));
  assert.deepEqual(got, {
    vertical: 'schools',
    query: 'stanford',
    page: 1,
    url: `${origin}/search/results/schools/?keywords=stanford`,
    empty: false,
    has_next: false,
    has_previous: false,
    items: [
      {
        entity_type: 'school',
        slug: 'stanford-university',
        title: 'Stanford University',
        subtitle: 'Higher Education · Stanford, CA',
        summary: '500K alumni on LinkedIn',
        url: `${origin}/school/stanford-university/`,
      },
    ],
  });
});

test('extracts groups vertical in classic search layout', () => {
  const card = el('div', '', {class: 'reusable-search__result-container'}, [
    el('span', '', {class: 'entity-result__title-text'}, [
      el('a', '', {href: `${origin}/groups/123456/`}, [
        el('span', 'Go Developers Network', {'aria-hidden': 'true'}),
      ]),
    ]),
    el('div', 'Technology · 45,000 members', {class: 'entity-result__primary-subtitle'}),
    el('p', 'Community for Go engineers.', {class: 'entity-result__summary'}),
  ]);
  const main = el('main', '', {}, [card]);
  const got = plain(runExtractor(main, '/search/results/groups/', {keywords: 'golang'}, {vertical: 'groups'}));
  assert.deepEqual(got.items, [
    {
      entity_type: 'group',
      id: '123456',
      title: 'Go Developers Network',
      subtitle: 'Technology · 45,000 members',
      summary: 'Community for Go engineers.',
      url: `${origin}/groups/123456/`,
    },
  ]);
});

test('extracts events vertical', () => {
  const card = el('div', '', {role: 'listitem'}, [
    el('a', '', {href: `${origin}/events/99887766/`}, [el('p', 'GopherCon 2026')]),
    el('p', 'Thu, Nov 12 · Online'),
    el('p', 'Annual Go conference.'),
  ]);
  const lazyCol = el('div', '', {'data-testid': 'lazy-column'}, [card]);
  const main = el('main', '', {id: 'workspace'}, [lazyCol]);
  const got = plain(runExtractor(main, '/search/results/events/', {keywords: 'gophercon'}, {vertical: 'events'}));
  assert.deepEqual(got.items, [
    {
      entity_type: 'event',
      id: '99887766',
      title: 'GopherCon 2026',
      subtitle: 'Thu, Nov 12 · Online',
      summary: 'Annual Go conference.',
      url: `${origin}/events/99887766/`,
    },
  ]);
});

test('extracts all vertical with mixed entity types', () => {
  const cards = [
    el('div', '', {role: 'listitem'}, [
      el('a', '', {href: `${origin}/in/ada-lovelace/`}, [el('p', 'Ada Lovelace')]),
      el('p', 'Principal Engineer'),
    ]),
    el('div', '', {role: 'listitem'}, [
      el('a', '', {href: `${origin}/company/analytical-engines/`}, [el('p', 'Analytical Engines')]),
      el('p', 'Software Development'),
    ]),
    el('div', '', {role: 'listitem'}, [
      el('a', '', {href: `${origin}/school/cambridge-university/`}, [el('p', 'Cambridge')]),
      el('p', 'University'),
    ]),
    el('div', '', {role: 'listitem'}, [
      el('a', '', {href: `${origin}/groups/4455/`}, [el('p', 'Systems Group')]),
      el('p', '10K members'),
    ]),
    el('div', '', {role: 'listitem'}, [
      el('a', '', {href: `${origin}/events/7788/`}, [el('p', 'Systems Summit')]),
      el('p', 'Tomorrow'),
    ]),
    el('div', '', {role: 'listitem'}, [
      el('a', '', {href: `${origin}/jobs/view/3900123456/`}, [el('p', 'Staff Go Engineer')]),
      el('p', 'Remote'),
    ]),
    el('div', '', {role: 'listitem', componentkey: 'update-card-focus11223344FeedType_MAIN'}, [
      el('a', '', {href: `${origin}/in/ada-lovelace/`}, [el('p', 'Ada Lovelace')]),
      el('span', 'Post update in all search.', {'data-testid': 'expandable-text-box'}),
      el('a', 'View post', {href: `${origin}/feed/update/urn:li:activity:5566/`}),
    ]),
  ];
  const lazyCol = el('div', '', {'data-testid': 'lazy-column'}, cards);
  const main = el('main', '', {id: 'workspace'}, [lazyCol]);
  const got = plain(runExtractor(main, '/search/results/all/', {keywords: 'systems'}, {vertical: 'all'}));

  assert.equal(got.vertical, 'all');
  assert.equal(got.items.length, 7);
  assert.deepEqual(got.items.map(i => i.entity_type), [
    'person',
    'company',
    'school',
    'group',
    'event',
    'job',
    'post',
  ]);
  assert.equal(got.items[0].slug, 'ada-lovelace');
  assert.equal(got.items[5].id, '3900123456');
  assert.equal(got.items[6].url, `${origin}/feed/update/urn:li:activity:5566/`);
});

test('returns explicit empty state when no-results heading is visible', () => {
  const main = el('main', '', {id: 'workspace'}, [
    el('h2', 'No results found'),
  ]);
  const got = plain(runExtractor(main, '/search/results/schools/', {keywords: 'nonexistent'}, {vertical: 'schools'}));
  assert.deepEqual(got, {
    vertical: 'schools',
    query: 'nonexistent',
    page: 1,
    url: `${origin}/search/results/schools/?keywords=nonexistent`,
    empty: true,
    has_next: false,
    has_previous: false,
    items: [],
  });

  const esMain = el('main', '', {id: 'workspace'}, [
    el('h1', 'No se han encontrado resultados.'),
  ]);
  const esGot = plain(runExtractor(esMain, '/search/results/events/', {keywords: 'nada'}, {vertical: 'events'}));
  assert.equal(esGot.empty, true);
  assert.deepEqual(esGot.items, []);
});

test('returns null while loading when neither items nor empty state are visible', () => {
  const lazyCol = el('div', '', {'data-testid': 'lazy-column'}, []);
  const main = el('main', '', {id: 'workspace'}, [lazyCol]);
  assert.equal(runExtractor(main, '/search/results/content/', {keywords: 'go'}, {vertical: 'posts'}), null);
  assert.equal(runExtractor(null, '/search/results/content/', {keywords: 'go'}, {vertical: 'posts'}), null);
});

test('returns null on route mismatch and caps pagination at page 100', () => {
  const card = el('div', '', {role: 'listitem'}, [
    el('a', '', {href: `${origin}/school/mit/`}, [el('p', 'MIT')]),
  ]);
  const nextBtn = el('button', 'Next', {'aria-label': 'Next'});
  const currentBtn = el('button', '100', {'aria-label': 'Page 100', 'aria-current': 'true'});
  const main = el('main', '', {id: 'workspace'}, [el('div', '', {'data-testid': 'lazy-column'}, [card]), currentBtn, nextBtn]);

  assert.equal(runExtractor(main, '/search/results/people/', {keywords: 'mit'}, {vertical: 'schools'}), null);
  const got = plain(runExtractor(main, '/search/results/schools/', {keywords: 'mit', page: 100}, {vertical: 'schools'}));
  assert.equal(got.page, 100);
  assert.equal(got.has_next, false);
});
