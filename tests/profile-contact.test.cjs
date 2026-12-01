const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('profile_contact.js');

function el(tagName, attrs = {}, children = []) {
  const node = {
    tagName: tagName.toUpperCase(),
    attrs,
    children: [],
    parentElement: null,
    innerText: children.map(x => typeof x === 'string' ? x : x.innerText).filter(Boolean).join(' '),
    textContent: children.map(x => typeof x === 'string' ? x : x.textContent).filter(Boolean).join(' '),
    getClientRects: () => attrs.hiddenRect ? [] : [1],
    styleVisibility: attrs.visibility || '',
    styleDisplay: attrs.display || '',
    styleOpacity: attrs.opacity ?? '',
    getAttribute(name) { return this.attrs[name] ?? null; },
    querySelectorAll(selector) {
      const selectors = selector.split(',').map(s => s.trim()).filter(Boolean);
      const found = [];
      const matchesOne = (child, sel) => {
        const tag = child.tagName.toLowerCase();
        const cls = String(child.attrs.class || '').split(/\s+/).filter(Boolean);
        if (sel === 'a[href]') return tag === 'a' && Boolean(child.getAttribute('href'));
        if (sel === '[role="dialog"]') return child.getAttribute('role') === 'dialog';
        if (sel === '[role="main"]') return child.getAttribute('role') === 'main';
        if (sel === 'main#workspace') return tag === 'main' && child.getAttribute('id') === 'workspace';
        if (sel === '[class*="contact-type"]') return cls.some(c => c.includes('contact-type'));
        if (sel.startsWith('.')) {
          const want = sel.slice(1);
          return cls.includes(want);
        }
        if (sel.includes('.')) {
          const [t, c] = sel.split('.');
          return tag === t && cls.includes(c);
        }
        return tag === sel;
      };
      const visit = parent => parent.children.forEach(child => {
        if (selectors.some(sel => matchesOne(child, sel))) found.push(child);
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

function run(url, rootNodes = []) {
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
  return fn();
}

test('extracts classic pv-contact-info modal fields and generic sections', () => {
  const modal = el('div', {role: 'dialog'}, [
    el('div', {class: 'pv-contact-info'}, [
      el('section', {class: 'pv-contact-info__contact-type ci-vanity-url'}, [
        el('h3', {class: 'pv-contact-info__header'}, ["Jane's Profile"]),
        el('div', {class: 'pv-contact-info__ci-container'}, [
          el('a', {href: 'https://www.linkedin.com/in/jane-doe/?trk=contact'}, ['linkedin.com/in/jane-doe']),
        ]),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-websites'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Websites']),
        el('ul', {}, [
          el('li', {class: 'pv-contact-info__contact-link'}, [
            el('a', {href: 'https://janedoe.dev'}, ['janedoe.dev']),
            el('span', {}, ['(Personal)']),
          ]),
          el('li', {class: 'pv-contact-info__contact-link'}, [
            el('a', {href: 'https://acme.example.com/team'}, ['Acme Corp']),
          ]),
        ]),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-phone'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Phone']),
        el('ul', {}, [
          el('li', {}, [el('span', {}, ['+1 555-0142']), el('span', {}, ['(Work)'])]),
        ]),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-email'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Email']),
        el('div', {class: 'pv-contact-info__ci-container'}, [
          el('a', {href: 'mailto:jane@example.com?subject=Hi'}, ['jane@example.com']),
        ]),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-twitter'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Twitter']),
        el('ul', {}, [
          el('li', {}, [el('a', {href: 'https://x.com/janedoe'}, ['@janedoe'])]),
        ]),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-ims'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['IM']),
        el('ul', {}, [
          el('li', {}, ['janedoe (Signal)']),
        ]),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-address'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Address']),
        el('div', {class: 'pv-contact-info__ci-container'}, ['123 Market St, San Francisco, CA']),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-birthday'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Birthday']),
        el('div', {class: 'pv-contact-info__ci-container'}, ['March 15']),
      ]),
      el('section', {class: 'pv-contact-info__contact-type ci-connected'}, [
        el('h3', {class: 'pv-contact-info__header'}, ['Connected']),
        el('div', {class: 'pv-contact-info__ci-container'}, ['January 12, 2022']),
      ]),
    ]),
  ]);

  const result = JSON.parse(JSON.stringify(
    run('https://www.linkedin.com/in/jane-doe/overlay/contact-info/', [modal])
  ));

  assert.equal(result.found, true);
  assert.equal(result.slug, 'jane-doe');
  assert.equal(result.profile_url, 'https://www.linkedin.com/in/jane-doe/');
  assert.deepEqual(result.websites, [
    {url: 'https://janedoe.dev/', label: 'Personal'},
    {url: 'https://acme.example.com/team', label: 'Acme Corp'},
  ]);
  assert.equal(result.phone, '+1 555-0142 (Work)');
  assert.equal(result.email, 'jane@example.com');
  assert.deepEqual(result.handles, ['@janedoe']);
  assert.equal(result.im, 'janedoe (Signal)');
  assert.equal(result.address, '123 Market St, San Francisco, CA');
  assert.equal(result.birthday, 'March 15');
  assert.equal(result.connected_since, 'January 12, 2022');
  assert.equal(result.sections.length, 9);
  assert.deepEqual(result.sections[1], {
    heading: 'Websites',
    items: [
      {text: 'janedoe.dev (Personal)', url: 'https://janedoe.dev/'},
      {text: 'Acme Corp', url: 'https://acme.example.com/team'},
    ],
  });
});

test('extracts contact info from standalone main layout without pv-contact-info classes', () => {
  const main = el('main', {id: 'workspace'}, [
    el('h1', {}, ['Contact Info']),
    el('div', {}, [
      el('h2', {}, ['Email']),
      el('p', {}, ['public@example.org']),
    ]),
    el('div', {}, [
      el('h2', {}, ['Website']),
      el('a', {href: 'https://example.org/bio'}, ['Portfolio']),
    ]),
    el('div', {}, [
      el('h2', {}, ['X']),
      el('p', {}, ['@examplehandle']),
    ]),
  ]);

  const result = JSON.parse(JSON.stringify(
    run('https://www.linkedin.com/in/example-user/overlay/contact-info/', [main])
  ));

  assert.equal(result.found, true);
  assert.equal(result.email, 'public@example.org');
  assert.deepEqual(result.websites, [{url: 'https://example.org/bio', label: 'Portfolio'}]);
  assert.deepEqual(result.handles, ['@examplehandle']);
  assert.equal(result.sections.length, 3);
});

test('returns null while loading when no container has rendered content', () => {
  assert.equal(run('https://www.linkedin.com/in/jane-doe/overlay/contact-info/', []), null);
  assert.equal(
    run('https://www.linkedin.com/in/jane-doe/overlay/contact-info/', [el('div', {role: 'dialog'}, [])]),
    null
  );
  assert.equal(
    run('https://www.linkedin.com/in/jane-doe/overlay/contact-info/', [el('main', {}, [])]),
    null
  );
  assert.equal(
    run('https://www.linkedin.com/in/jane-doe/overlay/contact-info/', [
      el('div', {class: 'pv-contact-info', display: 'none'}, [
        el('section', {}, [el('h3', {}, ['Email']), el('p', {}, ['hidden@example.com'])]),
      ]),
    ]),
    null
  );
});

test('handles 404 and unavailable profile cleanly', () => {
  assert.deepEqual(
    JSON.parse(JSON.stringify(run('https://www.linkedin.com/404', []))),
    {found: false}
  );
  assert.deepEqual(
    JSON.parse(JSON.stringify(
      run('https://www.linkedin.com/in/missing-person/overlay/contact-info/', [
        el('main', {}, [el('h1', {}, ['This profile is not available'])]),
      ])
    )),
    {found: false}
  );
});

test('ignores hidden sections and strips credential-bearing URLs', () => {
  const dialog = el('div', {role: 'dialog'}, [
    el('div', {class: 'pv-contact-info'}, [
      el('section', {class: 'ci-email', visibility: 'hidden'}, [
        el('h3', {}, ['Email']),
        el('p', {}, ['secret@example.com']),
      ]),
      el('section', {class: 'ci-websites'}, [
        el('h3', {}, ['Websites']),
        el('ul', {}, [
          el('li', {}, [el('a', {href: 'https://user:pass@evil.example.com/path'}, ['Unsafe'])]),
          el('li', {}, [el('a', {href: 'https://safe.example.com/'}, ['Safe'])]),
        ]),
      ]),
    ]),
  ]);

  const result = JSON.parse(JSON.stringify(
    run('https://www.linkedin.com/in/jane-doe/overlay/contact-info/', [dialog])
  ));
  assert.equal(result.email, undefined);
  assert.deepEqual(result.websites, [{url: 'https://safe.example.com/', label: 'Safe'}]);
});
