const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');

function el(text = '', queries = {}) {
  return {
    innerText: text,
    disabled: false,
    getClientRects: () => [{}],
    getAttribute: name => queries.attrs?.[name] ?? null,
    querySelectorAll: selector => queries[selector] || [],
    querySelector: selector => (queries[selector] || [])[0] || null,
    closest(selector) { return selector === 'section' ? this.section || this : null; },
    click: queries.click || (() => {}),
  };
}

test('reads verified company-page card structure and retains cards without IDs', async () => {
  const card = (title, href) => {
    const link = el('', {'attrs': {}, click: () => {}});
    link.href = href;
    const root = el(`Cargo ${title} Nombre de la empresa GitHub Estados Unidos`, {
      '.job-card-square__title strong': [el(title)],
      '.artdeco-entity-lockup__subtitle': [el('Nombre de la empresa GitHub')],
      '.artdeco-entity-lockup__caption': [el('Estados Unidos')],
      'a[href]': [link],
    });
    return root;
  };
  const cards = [
    card('Staff Software Engineer', '#'),
    card('Staff Systems Engineer', 'https://www.linkedin.com/jobs/view/4453592811/'),
  ];
  const active = el('3', {'attrs': {'aria-label': 'Página 3', 'aria-current': 'true'}});
  const section = el('Página 3 de 9', {
    'button[aria-current="true"]': [active],
    'li.artdeco-carousel__item': cards,
  });
  const heading = el('Empleos publicados recientemente');
  heading.section = section;
  const document = {querySelectorAll: () => [heading]};
  const result = await vm.runInNewContext(loadScript('company_page_jobs.js'), {
    document, location: new URL('https://www.linkedin.com/company/microsoft/jobs/'), URL,
    setTimeout,
  })('microsoft');
  assert.deepEqual(JSON.parse(JSON.stringify(result)), {
    source: 'company_page', partial: true, company_scope_guaranteed: false,
    items: [
      {title: 'Staff Software Engineer', company: 'GitHub', location: 'Estados Unidos'},
      {title: 'Staff Systems Engineer', id: '4453592811', url: 'https://www.linkedin.com/jobs/view/4453592811/', company: 'GitHub', location: 'Estados Unidos'},
    ],
    cards_without_id: 1, page: 3,
  });
});

test('pagination clicks verified page control and waits for card content to change', async () => {
  let page = 1;
  const active = () => el(String(page), {'attrs': {'aria-label': `Página ${page}`, 'aria-current': 'true'}});
  const card = () => el(`Cargo Job ${page}`, {'.job-card-square__title strong': [el(`Job ${page}`)]});
  const next = el('2', {'attrs': {'aria-label': 'Página 2'}, click: () => { page = 2; }});
  const section = {
    innerText: '',
    getClientRects: () => [{}],
    querySelector(selector) { return selector === 'button[aria-current="true"]' ? active() : null; },
    querySelectorAll(selector) {
      if (selector === 'button[aria-current="true"]') return [active()];
      if (selector === 'button[aria-label]') return [next];
      if (selector === 'li.artdeco-carousel__item') return [card()];
      return [];
    },
  };
  const heading = el('Empleos publicados recientemente');
  heading.closest = () => section;
  const run = vm.runInNewContext(loadScript('company_page_jobs.js'), {
    document: {querySelectorAll: () => [heading]},
    location: new URL('https://www.linkedin.com/company/microsoft/jobs/'), URL,
    setTimeout,
  });
  const result = await run('microsoft', 2);
  assert.equal(page, 2);
  assert.equal(result.page, 2);
  assert.equal(result.items[0].title, 'Job 2');
});

test('does not click aria-disabled page controls and caps text by Unicode code points', async () => {
  const active = el('1', {attrs: {'aria-label': 'Página 1', 'aria-current': 'true'}});
  let clicked = false;
  const disabled = el('2', {attrs: {'aria-label': 'Página 2', 'aria-disabled': 'true'}, click: () => { clicked = true; }});
  const longTitle = '界'.repeat(510);
  const card = el(`Cargo ${longTitle}`, {'.job-card-square__title strong': [el(longTitle)]});
  const section = {
    innerText: '',
    getClientRects: () => [{}],
    querySelector(selector) { return selector === 'button[aria-current="true"]' ? active : null; },
    querySelectorAll(selector) {
      if (selector === 'button[aria-current="true"]') return [active];
      if (selector === 'button[aria-label]') return [disabled];
      if (selector === 'li.artdeco-carousel__item') return [card];
      return [];
    },
  };
  const heading = el('Empleos publicados recientemente');
  heading.closest = () => section;
  const run = vm.runInNewContext(loadScript('company_page_jobs.js'), {
    document: {querySelectorAll: () => [heading]},
    location: new URL('https://www.linkedin.com/company/microsoft/jobs/'), URL, setTimeout,
  });
  assert.equal(await run('microsoft', 2), null);
  assert.equal(clicked, false);
  const result = await run('microsoft', 1);
  assert.equal(Array.from(result.items[0].title).length, 500);
});

test('refuses extraction outside company jobs route or without the verified module', async () => {
  const run = vm.runInNewContext(loadScript('company_page_jobs.js'), {
    document: {querySelectorAll: () => []},
    location: new URL('https://www.linkedin.com/company/microsoft/about/'), URL,
    setTimeout,
  });
  assert.equal(await run('microsoft'), null);
});
