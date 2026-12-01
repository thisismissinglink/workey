const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');
const script = loadScript('people_search.js');
const origin = 'https://www.linkedin.com';
const plain = value => JSON.parse(JSON.stringify(value));

function el(tag, text = '', attrs = {}, children = []) {
  const value = {
    tagName: tag.toUpperCase(), innerText: text, textContent: text, attrs, children,
    href: attrs.href || '', disabled: Boolean(attrs.disabled),
    getClientRects: () => [{}],
    getAttribute: key => attrs[key] ?? null,
    querySelectorAll(selector) {
      const all = children.flatMap(child => [child, ...child.querySelectorAll('*')]);
      if (selector === '*') return all;
      if (selector === '[role="list"] [role="listitem"]') {
        return children.filter(list => list.attrs.role === 'list').flatMap(list =>
          list.children.flatMap(child => [child, ...child.querySelectorAll('*')]).filter(item => item.attrs.role === 'listitem'));
      }
      if (selector === 'li') return all.filter(child => child.tagName === 'LI');
      if (selector === 'a[href*="/in/"]') return all.filter(child => child.tagName === 'A' && child.href.includes('/in/'));
      if (selector === 'h1, h2') return all.filter(child => ['H1','H2'].includes(child.tagName));
      if (selector === 'button[aria-current]') return all.filter(child => child.tagName === 'BUTTON' && child.attrs['aria-current'] !== undefined);
      if (selector === 'button') return all.filter(child => child.tagName === 'BUTTON');
      return [];
    },
  };
  return value;
}
function makeMain({keyword='test query', page=1, emptyHeading='', people=[], next=null}={}) {
  const items = people.map(({name='Fixture Person', slug='fixture-person', extraLinks=[]}) => el('div', '', {role:'listitem'}, [
    el('a', name, {href: `${origin}/in/${slug}/`}),
    ...extraLinks.map((href,i)=>el('a',`auxiliary ${i}`,{href})),
  ]));
  const current = el('button', `Página ${page}`, {'aria-label': `Página ${page}`, 'aria-current': 'true'});
  const heading = emptyHeading ? el('h2', emptyHeading) : null;
  const results = el('div','',{role:'list'},items);
  const incidental = el('div','',{role:'listitem'},[el('a','Incidental',{href:`${origin}/in/incidental/`})]);
  return el('main', '', {}, [...(heading ? [heading] : []), results, incidental, current, ...(next ? [next] : [])]);
}
function run(main, {keyword='test query', page=1, actualKeyword=keyword, actualPage=page, actualCompanyID='', actualGeoID=''}={}) {
  const url = new URL('/search/results/people/', origin);
  url.searchParams.set('keywords', actualKeyword);
  if (actualPage !== 1) url.searchParams.set('page', actualPage);
  if (actualCompanyID) url.searchParams.set('currentCompany', JSON.stringify([actualCompanyID]));
  if (actualGeoID) url.searchParams.set('geoUrn', JSON.stringify([actualGeoID]));
  return vm.runInNewContext(`(${script})("test query", ${page})`, {
    URL, location: {origin, pathname: url.pathname, href: url.href},
    document: {querySelector: () => main},
  });
}

test('extracts only name and canonical identity from a real-card-shaped item', () => {
  const next = el('button', 'Siguiente', {'aria-label':'Siguiente'});
  const result = run(makeMain({people:[{name:'Fixture Person',slug:'fixture-person',extraLinks:[`${origin}/in/secondary/`]}], next}));
  assert.deepEqual(plain(result), {
    query:'test query', people:[{name:'Fixture Person',slug:'fixture-person',url:`${origin}/in/fixture-person/`}],
    empty:false,page:1,has_next:true,
  });
});
test('loading skeleton is unknown, not an empty result', () => {
  assert.equal(run(makeMain()), null);
});
test('empty only follows an explicit localized heading', () => {
  assert.deepEqual(plain(run(makeMain({emptyHeading:'No se han encontrado resultados'}))),
    {query:'test query',people:[],empty:true,page:1,has_next:false});
});
test('rejects an unexpected final keyword or aria-current page', () => {
  assert.equal(run(makeMain({people:[{}]}), {actualKeyword:'different query'}), null);
  assert.equal(run(makeMain({page:2,people:[{}]}), {page:1}), null);
  assert.equal(run(makeMain({page:2,emptyHeading:'No results found'}), {page:1}), null);
});
test('disabled Next does not claim another page', () => {
  const next = el('button','Siguiente',{'aria-label':'Siguiente','aria-disabled':'true'});
  assert.equal(run(makeMain({people:[{}],next})).has_next, false);
});
test('hidden Next does not claim another page', () => {
  const next = el('button','Siguiente',{'aria-label':'Siguiente'});
  next.getClientRects = () => [];
  assert.equal(run(makeMain({people:[{}],next})).has_next, false);
});
test('page 100 never advertises a next page', () => {
  const next = el('button','Siguiente',{'aria-label':'Siguiente'});
  assert.equal(run(makeMain({page:100,people:[{}],next}),{page:100}).has_next,false);
});
test('reports numeric current-company filter evidence from the final URL', () => {
  const result = run(makeMain({page:2,people:[{}]}), {page:2,actualCompanyID:'12345'});
  assert.equal(result.current_company_id, '12345');
});
test('reports location and current-company evidence together from the final URL', () => {
  const result = run(makeMain({page:2,people:[{}]}), {page:2,actualCompanyID:'12345',actualGeoID:'90009870'});
  assert.equal(result.current_company_id, '12345');
  assert.equal(result.geo_id, '90009870');
});
test('rejects malformed or multi-location geoUrn values', () => {
  const main = makeMain({people:[{}]});
  for (const value of ['not-json', '["0"]', '[90009870]', '["1","2"]']) {
    const url = new URL('/search/results/people/?keywords=test+query', origin);
    url.searchParams.set('geoUrn', value);
    const result = vm.runInNewContext(`(${script})("test query", 1)`, {
      URL, location:{origin,pathname:url.pathname,href:url.href},document:{querySelector:()=>main},
    });
    assert.equal(result, null, `accepted ${value}`);
  }
});
test('rejects malformed or multi-company currentCompany values', () => {
  const main = makeMain({people:[{}]});
  for (const value of ['not-json', '["0"]', '[12345]', '["12345","67890"]']) {
    const url = new URL('/search/results/people/?keywords=test+query', origin);
    url.searchParams.set('currentCompany', value);
    const result = vm.runInNewContext(`(${script})("test query", 1)`, {
      URL, location:{origin,pathname:url.pathname,href:url.href},document:{querySelector:()=>main},
    });
    assert.equal(result, null, `accepted ${value}`);
  }
});
test('only emits slugs accepted by profile routes (100 characters maximum)', () => {
  const valid = 'a' + 'b'.repeat(99);
  assert.equal(run(makeMain({people:[{name:'Fixture',slug:valid}]})).people[0].slug.length,100);
  assert.equal(run(makeMain({people:[{name:'Fixture',slug:valid+'b'}]})),null);
});
test('ignores other routes', () => {
  const main = makeMain();
  const url = `${origin}/feed/foryou/`;
  assert.equal(vm.runInNewContext(`(${script})("test query", 1)`, {
    URL, location:{origin,pathname:'/feed/foryou/',href:url},document:{querySelector:()=>main},
  }), null);
});
