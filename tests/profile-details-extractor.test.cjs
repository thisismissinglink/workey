const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('profile_details.js');

function el(tagName, attrs = {}, children = []) {
  const node = {
    tagName: tagName.toUpperCase(),
    attrs,
    children: [],
    parentElement: null,
    closest(selector) {
      for (let node = this; node; node = node.parentElement) {
        if (selector === '[componentkey^="entity-collection-item-"]' &&
            (node.getAttribute('componentkey') || '').startsWith('entity-collection-item-')) return node;
      }
      return null;
    },
    innerText: children.map(x => typeof x === 'string' ? x : x.innerText).filter(Boolean).join(' '),
    textContent: children.map(x => typeof x === 'string' ? x : x.textContent).filter(Boolean).join(' '),
    getClientRects: () => [1],
    styleVisibility: attrs.visibility || '',
    styleDisplay: attrs.display || '',
    styleOpacity: attrs.opacity ?? '',
    scrollHeight: attrs.scrollHeight || 0,
    clientHeight: attrs.clientHeight || 0,
    scrollTop: attrs.scrollTop || 0,
    onScroll: null,
    scrollBy({top}) {
      this.scrollTop = Math.min(this.scrollHeight - this.clientHeight, this.scrollTop + top);
    },
    dispatchEvent() { this.onScroll?.(); return true; },
    getAttribute(name) { return this.attrs[name] ?? null; },
    querySelectorAll(selector) {
      const found = [];
      const visit = parent => parent.children.forEach(child => {
        if (selector === '[componentkey]' && child.getAttribute('componentkey') !== null) found.push(child);
        if (selector === '[componentkey^="entity-collection-item-"]' &&
            (child.getAttribute('componentkey') || '').startsWith('entity-collection-item-')) found.push(child);
        if (selector === '[data-component-type="LazyColumn"]' &&
            child.getAttribute('data-component-type') === 'LazyColumn') found.push(child);
        if (selector === 'a[href]' && child.tagName === 'A' && child.getAttribute('href')) found.push(child);
        if (selector === 'button' && child.tagName === 'BUTTON') found.push(child);
        if (selector === 'p' && child.tagName === 'P') found.push(child);
        visit(child);
      });
      visit(this);
      return found;
    },
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; },
  };
  for (const child of children) if (typeof child !== 'string') {
    child.parentElement = node;
    node.children.push(child);
  }
  return node;
}

function run(url, main) {
  const location = new URL(url);
  const document = {
    querySelector: selector => /^(?:main#workspace, main, \[role="main"\]|main, \[role="main"\])$/.test(selector) ? main : null,
  };
  const fn = vm.runInNewContext(`(${script})`, {
    URL, location, document,
    Event: class { constructor(type) { this.type = type; } },
    getComputedStyle: node => ({
      visibility: node.styleVisibility,
      display: node.styleDisplay,
      opacity: node.styleOpacity,
    }),
    setTimeout: fn => fn(),
  });
  return fn();
}

test('extracts only rendered detail rows and marks the list partial', async () => {
  const row = el('div', {componentkey: 'entity-collection-item-sanitized'}, [
    'Sanitized title',
    el('a', {href: '/company/example-co/'}, ['Sanitized company']),
  ]);
  const section = el('div', {componentkey: 'refExampleExperienceDetailsSection'}, [row]);
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', el('main', {}, [section]));
  assert.deepEqual(JSON.parse(JSON.stringify(result)), {
    profile_details: {
      slug: 'example-person',
      section: 'experience',
      entries: [{
        text: 'Sanitized title Sanitized company',
        links: [{text: 'Sanitized company', url: 'https://www.linkedin.com/company/example-co/'}],
      }],
      partial: true,
      completeness: 'unknown',
    },
  });
});

test('does not treat an empty hydrated shell as an empty or complete list', async () => {
  const section = el('div', {componentkey: 'refExampleSkillDetails'}, []);
  const result = await run('https://www.linkedin.com/in/example-person/details/skills/', el('main', {}, [section]));
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
  assert.equal(result.profile_details.load_incomplete, true);
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), []);
});

test('recognizes only the observed recommendations component and keeps unhydrated output partial', async () => {
  const section = el('div', {componentkey: 'refExampleRecommendationsDetails'}, [
    el('div', {'data-component-type': 'LazyColumn'}, []),
  ]);
  const result = await run('https://www.linkedin.com/in/example-person/details/recommendations/', el('main', {}, [section]));
  assert.equal(result.profile_details.section, 'recommendations');
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), []);
  assert.equal(result.profile_details.load_incomplete, true);
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
});

test('extracts populated ProjectsDetails rows using the verified component suffix', async () => {
  const section = el('div', {componentkey: 'refSanitizedProjectsDetails'}, [
    el('div', {'data-component-type': 'LazyColumn'}, [
      el('div', {componentkey: 'entity-collection-item-project-1'}, [
        'Sanitized project one',
        el('a', {href: '/company/example/'}, ['Public organization']),
      ]),
      el('div', {componentkey: 'entity-collection-item-project-2'}, ['Sanitized project two']),
    ]),
  ]);
  const result = await run('https://www.linkedin.com/in/example-person/details/projects/', el('main', {}, [section]));
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [
    {
      text: 'Sanitized project one Public organization',
      links: [{text: 'Public organization', url: 'https://www.linkedin.com/company/example/'}],
    },
    {text: 'Sanitized project two'},
  ]);
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
});

test('extracts observed person cards from interests LazyColumn without clicking buttons', async () => {
  const personCard = (slug, name, headline) => el('div', {}, [
    el('a', {href: `/in/${slug}/`}, [
      el('p', {}, [name]),
      el('p', {}, [headline]),
    ]),
    el('button', {}, ['Follow']),
  ]);
  const companyCard = el('div', {}, [
    el('a', {href: '/company/example-company/'}, [el('p', {}, ['Sanitized company'])]),
    el('button', {}, ['Follow']),
  ]);
  const lazy = el('div', {'data-component-type': 'LazyColumn'}, [
    el('div', {}, [
      personCard('interest-person-1', 'Sanitized person one', 'Sanitized headline'),
      personCard('interest-person-2', 'Sanitized person two', 'Sanitized headline'),
      companyCard,
    ]),
  ]);
  const result = await run('https://www.linkedin.com/in/example-person/details/interests/', el('main', {}, [lazy]));

  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [
    {
      text: 'Sanitized person one Sanitized headline',
      links: [{text: 'Sanitized person one Sanitized headline', url: 'https://www.linkedin.com/in/interest-person-1/'}],
    },
    {
      text: 'Sanitized person two Sanitized headline',
      links: [{text: 'Sanitized person two Sanitized headline', url: 'https://www.linkedin.com/in/interest-person-2/'}],
    },
  ]);
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
});

test('interests LazyColumn shell without observed person cards remains incomplete', async () => {
  const lazy = el('div', {'data-component-type': 'LazyColumn'}, []);
  const result = await run('https://www.linkedin.com/in/example-person/details/interests/', el('main', {}, [lazy]));
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), []);
  assert.equal(result.profile_details.load_incomplete, true);
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
});

test('emits nested collection leaves separately and strips query and fragment tracking', async () => {
  const child = el('div', {componentkey: 'entity-collection-item-child'}, [
    'Child role',
    el('a', {href: 'https://www.linkedin.com/company/example/?trk=private#section'}, ['Public company']),
  ]);
  const parent = el('div', {componentkey: 'entity-collection-item-parent'}, [
    'Parent company heading',
    child,
  ]);
  const section = el('div', {componentkey: 'refExampleExperienceDetailsSection'}, [parent]);
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', el('main', {}, [section]));
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [{
    text: 'Child role Public company',
    links: [{text: 'Public company', url: 'https://www.linkedin.com/company/example/'}],
  }]);
});

test('omits invisible rows and refuses credential-bearing links', async () => {
  const hidden = el('div', {componentkey: 'entity-collection-item-hidden', visibility: 'hidden'}, ['Hidden row']);
  const visible = el('div', {componentkey: 'entity-collection-item-visible'}, [
    'Visible row',
    el('a', {href: 'https://user:secret@example.com/path?token=secret#fragment'}, ['Unsafe URL']),
  ]);
  const section = el('div', {componentkey: 'refExampleSkillDetails'}, [hidden, visible]);
  const result = await run('https://www.linkedin.com/in/example-person/details/skills/', el('main', {}, [section]));
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [{text: 'Visible row Unsafe URL', links: [{text: 'Unsafe URL'}]}]);
});

test('returns null for unsupported routes or unrecognized section structure', async () => {
  const main = el('main', {}, []);
  assert.equal(await run('https://www.linkedin.com/in/example-person/details/interests/', main), null);
  assert.equal(await run('https://www.linkedin.com/in/example-person/details/skills/', main), null);
});

test('omits opacity-zero rows and rows under opacity-zero ancestors', async () => {
  const transparent = el('div', {componentkey: 'entity-collection-item-transparent'}, ['Transparent row']);
  const ancestorHiddenRow = el('div', {componentkey: 'entity-collection-item-ancestor-hidden'}, ['Hidden ancestor row']);
  const transparentAncestor = el('div', {opacity: '0'}, [ancestorHiddenRow]);
  const visible = el('div', {componentkey: 'entity-collection-item-visible'}, ['Visible row']);
  const section = el('div', {componentkey: 'refExampleExperienceDetailsSection'}, [
    el('div', {opacity: '0'}, [transparent]),
    transparentAncestor,
    visible,
  ]);
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', el('main', {}, [section]));
  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [{text: 'Visible row'}]);
});

test('keeps a visible parent row when its only nested collection row is hidden', async () => {
  const hiddenChild = el('div', {componentkey: 'entity-collection-item-hidden-child', visibility: 'hidden'}, [
    'Hidden child row',
    el('a', {href: '/company/hidden/'}, ['Hidden link']),
  ]);
  const parent = el('div', {componentkey: 'entity-collection-item-visible-parent'}, [
    'Visible parent row',
    hiddenChild,
  ]);
  // Model innerText as rendered text: hidden descendants do not contribute.
  parent.innerText = 'Visible parent row';
  const section = el('div', {componentkey: 'refExampleExperienceDetailsSection'}, [parent]);
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', el('main', {}, [section]));

  assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [
    {text: 'Visible parent row'},
  ]);
});

test('scrolls the workspace and retains rows unmounted by virtualization without duplicates', async () => {
  const first = el('div', {componentkey: 'entity-collection-item-0'}, ['Row 0']);
  const main = el('main', {id: 'workspace', scrollHeight: 1400, clientHeight: 400}, [
    el('div', {componentkey: 'refExampleExperienceDetailsSection'}, [first]),
  ]);
  const section = main.children[0];
  let next = 1;
  main.onScroll = () => {
    section.children = [el('div', {componentkey: `entity-collection-item-${next}`}, [`Row ${next}`])];
    section.children[0].parentElement = section;
    next++;
  };
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', main);
  const entries = result.profile_details.entries;
  assert.deepEqual(JSON.parse(JSON.stringify(entries.map(entry => entry.text))), ['Row 0', 'Row 1', 'Row 2', 'Row 3', 'Row 4']);
  assert.equal(new Set(entries.map(entry => entry.text)).size, entries.length);
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
});

test('bounds scroll passes and marks remaining content as load-incomplete', async () => {
  const main = el('main', {id: 'workspace', scrollHeight: 100000, clientHeight: 400}, [
    el('div', {componentkey: 'refExampleExperienceDetailsSection'}, []),
  ]);
  let scrollEvents = 0;
  main.onScroll = () => {
    scrollEvents++;
    main.children[0].children = [el('div', {
      componentkey: `entity-collection-item-${scrollEvents}`,
    }, [`Loaded ${scrollEvents}`])];
    main.children[0].children[0].parentElement = main.children[0];
  };
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', main);
  assert.equal(scrollEvents, 14);
  assert.equal(result.profile_details.entries.length, 14);
  assert.equal(result.profile_details.load_incomplete, true);
  assert.equal(result.profile_details.partial, true);
  assert.equal(result.profile_details.completeness, 'unknown');
});

test('caps entries and links, truncates Unicode by code point, and omits blank links', async () => {
  const links = Array.from({length: 35}, (_, i) =>
    el('a', {href: `/company/${i}/`}, [i === 0 ? '' : 'Link']));
  const rows = Array.from({length: 205}, (_, i) =>
    el('div', {componentkey: `entity-collection-item-${i}`}, [
      '界'.repeat(8001), ...links,
    ]));
  const section = el('div', {componentkey: 'refExampleExperienceDetailsSection'}, rows);
  const result = await run('https://www.linkedin.com/in/example-person/details/experience/', el('main', {}, [section]));
  assert.equal(result.profile_details.entries.length, 200);
  assert.equal(Array.from(result.profile_details.entries[0].text).length, 8000);
  assert.equal(result.profile_details.entries[0].links.length, 30);
  assert.ok(result.profile_details.entries[0].links.every(link => link.text));
  assert.equal(result.profile_details.load_incomplete, true);
});

test('extracts rows from newly added detail routes including volunteering-experiences', async () => {
  for (const section of ['languages', 'volunteering-experiences', 'publications', 'honors', 'courses', 'organizations', 'patents', 'test-scores', 'causes']) {
    const lazy = el('div', {'data-component-type': 'LazyColumn'}, [
      el('div', {componentkey: `entity-collection-item-${section}-1`}, [`Entry for ${section}`]),
    ]);
    const result = await run(`https://www.linkedin.com/in/example-person/details/${section}/`, el('main', {}, [lazy]));
    assert.equal(result.profile_details.section, section);
    assert.deepEqual(JSON.parse(JSON.stringify(result.profile_details.entries)), [{text: `Entry for ${section}`}]);
    assert.equal(result.profile_details.partial, true);
    assert.equal(result.profile_details.completeness, 'unknown');
  }
});
