const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { loadScript } = require('./helpers/load_script.cjs');

const script = loadScript('auth_session.js');
const origin = 'https://www.linkedin.com';
const plain = value => JSON.parse(JSON.stringify(value));

function assertNoSecretLeakage(result, secrets) {
  const serialized = JSON.stringify(result);
  for (const secret of secrets) {
    assert.equal(serialized.includes(secret), false, `output must not leak ${secret}`);
  }
  const keys = Object.keys(result).map(k => k.toLowerCase());
  for (const forbidden of ['cookie', 'cookies', 'csrf', 'csrf_token', 'authorization', 'jsessionid']) {
    assert.equal(keys.includes(forbidden), false, `output must not include key ${forbidden}`);
  }
}

async function run({
  pathname = '/in/me/',
  href = `${origin}${pathname}`,
  hostname = 'www.linkedin.com',
  cookie = 'li_at=secret-li-at-cookie; JSESSIONID="ajax:secret-csrf-token"; lang=v=2',
  h1Text = '',
  hasLoginForm = false,
  fetchFn,
} = {}) {
  const doc = {
    cookie,
    querySelector(selector) {
      if (selector.includes('login-submit')) {
        return hasLoginForm ? {} : null;
      }
      if (selector.includes('h1') && h1Text) {
        return { innerText: h1Text, textContent: h1Text };
      }
      return null;
    },
  };
  return await vm.runInNewContext(`(${script})()`, {
    location: { origin, hostname, pathname, href },
    document: doc,
    fetch: fetchFn,
  });
}

test('extracts viewer session from /voyager/api/me without leaking cookies or csrf token', async () => {
  let seenURL = '';
  let seenInit = null;

  const result = plain(await run({
    pathname: '/in/me/',
    fetchFn: async (url, init) => {
      seenURL = url;
      seenInit = init;
      return {
        ok: true,
        status: 200,
        async json() {
          return {
            plainId: 123456789,
            premiumSubscriber: true,
            miniProfile: {
              publicIdentifier: 'ada-lovelace',
              firstName: 'Ada',
              lastName: 'Lovelace',
              occupation: 'Mathematician & Writer',
            },
          };
        },
      };
    },
  }));

  assert.equal(seenURL, '/voyager/api/me');
  assert.equal(seenInit.credentials, 'include');
  assert.equal(seenInit.headers['csrf-token'], 'ajax:secret-csrf-token');
  assert.equal(seenInit.headers['x-restli-protocol-version'], '2.0.0');
  assert.equal(seenInit.headers['accept'], 'application/json');

  assert.deepEqual(result, {
    authenticated: true,
    url: `${origin}/in/me/`,
    member_id: '123456789',
    slug: 'ada-lovelace',
    profile_url: `${origin}/in/ada-lovelace/`,
    name: 'Ada Lovelace',
    headline: 'Mathematician & Writer',
    premium: true,
  });

  assertNoSecretLeakage(result, ['secret-li-at-cookie', 'ajax:secret-csrf-token', 'JSESSIONID', 'li_at']);
});

test('falls back to profile URL and h1 when /voyager/api/me returns 403', async () => {
  const result = plain(await run({
    pathname: '/in/grace-hopper/',
    h1Text: '  Grace   Hopper ',
    fetchFn: async () => ({
      ok: false,
      status: 403,
      async json() {
        throw new Error('forbidden');
      },
    }),
  }));

  assert.deepEqual(result, {
    authenticated: true,
    url: `${origin}/in/grace-hopper/`,
    slug: 'grace-hopper',
    profile_url: `${origin}/in/grace-hopper/`,
    name: 'Grace Hopper',
  });

  assertNoSecretLeakage(result, ['secret-li-at-cookie', 'ajax:secret-csrf-token', 'JSESSIONID', 'li_at']);
});

test('falls back to basic authenticated state on non-profile routes when /voyager/api/me fails', async () => {
  const result = plain(await run({
    pathname: '/feed/',
    fetchFn: async () => {
      throw new Error('network error');
    },
  }));

  assert.deepEqual(result, {
    authenticated: true,
    url: `${origin}/feed/`,
  });
  assertNoSecretLeakage(result, ['secret-li-at-cookie', 'ajax:secret-csrf-token', 'JSESSIONID', 'li_at']);
});

test('reports unauthenticated on authwall or login paths without leaking secrets', async () => {
  for (const pathname of ['/login', '/uas/login', '/checkpoint/challenge', '/authwall']) {
    let fetched = false;
    const result = plain(await run({
      pathname,
      fetchFn: async () => {
        fetched = true;
        return { ok: true, status: 200, async json() { return {}; } };
      },
    }));

    assert.equal(fetched, false);
    assert.deepEqual(result, {
      authenticated: false,
      url: `${origin}${pathname}`,
    });
    assertNoSecretLeakage(result, ['secret-li-at-cookie', 'ajax:secret-csrf-token', 'JSESSIONID', 'li_at']);
  }
});
