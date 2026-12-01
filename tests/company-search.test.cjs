const {test} = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {loadScript} = require('./helpers/load_script.cjs');
const script = loadScript('company_search.js');
const origin = 'https://www.linkedin.com';
const plain = value => JSON.parse(JSON.stringify(value));

function el(tag, text='', attrs={}, children=[]) {
  return {
    tagName:tag.toUpperCase(), innerText:text, textContent:text, attrs, children,
    href:attrs.href||'', disabled:Boolean(attrs.disabled),
    getClientRects:()=>[{}], getAttribute:key=>attrs[key]??null,
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; },
    querySelectorAll(selector) {
      const all=children.flatMap(child=>[child,...child.querySelectorAll('*')]);
      if(selector==='*') return all;
      if(selector==='[role="list"] [role="listitem"]')
        return children.filter(list=>list.attrs.role==='list').flatMap(list=>
          list.children.flatMap(child=>[child,...child.querySelectorAll('*')]).filter(item=>item.attrs.role==='listitem'));
      if(selector==='section') return children.filter(child=>child.tagName==='SECTION');
      if(selector==='[role="listitem"]') return children.flatMap(child=>[child,...child.querySelectorAll('*')]).filter(item=>item.attrs.role==='listitem');
      if(selector==='a[href*="/company/"]') return all.filter(x=>x.tagName==='A'&&x.href.includes('/company/'));
      if(selector==='a[href*="/company/"]') return all.filter(x=>x.tagName==='A'&&x.href.includes('/company/'));
      if(selector==='p') return all.filter(x=>x.tagName==='P');
      if(selector==='h1, h2') return all.filter(x=>['H1','H2'].includes(x.tagName));
      if(selector==='button[aria-current]') return all.filter(x=>x.tagName==='BUTTON'&&x.attrs['aria-current']!==undefined);
      if(selector==='button') return all.filter(x=>x.tagName==='BUTTON');
      return [];
    },
  };
}
function makeMain({keyword='test query',page=1,emptyHeading='',companies=[],next=null}={}) {
  const cards=companies.map(({name='Fixture Organization',slug='fixture-org',extraLinks=[]})=>
    el('div','',{role:'listitem'},[
      el('a','',{href:`${origin}/company/${slug}/`},[el('p',name)]),
      ...extraLinks.map((href,i)=>el('a',`auxiliary ${i}`,{href})),
    ]));
  const current=el('button',`Página ${page}`,{'aria-label':`Página ${page}`,'aria-current':'true'});
  const heading=emptyHeading?el('h2',emptyHeading):null;
  const results=el('div','',{role:'list'},cards);
  const incidental=el('div','',{role:'listitem'},[el('a','Incidental',{href:`${origin}/company/incidental/`})]);
  const section=el('section','',{},cards);
  return el('main','',{},[...(heading?[heading]:[]),results,section,incidental,current,...(next?[next]:[])]);
}
function run(main,{page=1,actualKeyword='test query',actualPage=page}={}) {
  const url=new URL('/search/results/companies/',origin);
  url.searchParams.set('keywords',actualKeyword);
  if(actualPage!==1) url.searchParams.set('page',actualPage);
  return vm.runInNewContext(`(${script})("test query", ${page})`,{
    URL,location:{origin,pathname:url.pathname,href:url.href},document:{querySelector:()=>main},
  });
}

test('extracts only name and canonical identity from company result links',()=>{
  const next=el('button','Next',{'aria-label':'Next'});
  assert.deepEqual(plain(run(makeMain({companies:[{name:'Fixture Organization',slug:'fixture-org',extraLinks:[`${origin}/company/secondary/`]}],next}))),{
    query:'test query',companies:[{name:'Fixture Organization',slug:'fixture-org',url:`${origin}/company/fixture-org/`}],
    empty:false,page:1,has_next:true,
  });
});
test('loading skeleton is not interpreted as empty',()=>{
  assert.equal(run(makeMain()),null);
});
test('requires explicit localized empty heading',()=>{
  assert.deepEqual(plain(run(makeMain({emptyHeading:'No se han encontrado resultados'}))),
    {query:'test query',companies:[],empty:true,page:1,has_next:false});
});
test('rejects final keyword and aria-current page mismatch',()=>{
  assert.equal(run(makeMain({companies:[{}]}),{actualKeyword:'other'}),null);
  assert.equal(run(makeMain({page:2,companies:[{}]}),{page:1}),null);
  assert.equal(run(makeMain({page:2,emptyHeading:'No results found'}),{page:1}),null);
});
test('disabled Next is not treated as more pages',()=>{
  const next=el('button','Next',{'aria-label':'Next',disabled:true});
  assert.equal(run(makeMain({companies:[{}],next})).has_next,false);
});
test('hidden Next is not treated as more pages',()=>{
  const next=el('button','Next',{'aria-label':'Next'});
  next.getClientRects=()=>[];
  assert.equal(run(makeMain({companies:[{}],next})).has_next,false);
});
test('page 100 never advertises a next page',()=>{
  const next=el('button','Next',{'aria-label':'Next'});
  assert.equal(run(makeMain({page:100,companies:[{}],next}),{page:100}).has_next,false);
});
test('only emits slugs accepted by company routes (100 characters maximum)',()=>{
  const valid='a'+'b'.repeat(99);
  assert.equal(run(makeMain({companies:[{name:'Fixture',slug:valid}]})).companies[0].slug.length,100);
  assert.equal(run(makeMain({companies:[{name:'Fixture',slug:valid+'b'}]})),null);
});
