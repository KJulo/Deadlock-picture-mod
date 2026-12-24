// The Content-Security-Policy: the directive builder (csp.mjs) and the <meta> tag in the built
// pages (run `pnpm build` before `pnpm test`).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, existsSync } from 'node:fs';
import { apiOrigin, cspDirectives, ANALYTICS_SCRIPT } from '../csp.mjs';
import { ANALYTICS_TOKEN } from '../src/site.js';

test('the API origin drops path, query and credentials', () => {
  assert.equal(apiOrigin('https://api.example.run.app/some/path?x=1'), 'https://api.example.run.app');
  assert.equal(apiOrigin('https://user:pw@api.example.com:8443/'), 'https://api.example.com:8443');
  assert.equal(apiOrigin(undefined), 'http://localhost:8080');
});

test('a non-http API base fails the build instead of widening connect-src', () => {
  for (const bad of ['javascript:alert(1)', 'not a url', 'data:text/plain,x', '*']) {
    assert.throws(() => apiOrigin(bad), /PUBLIC_API_BASE/);
  }
});

test('directives deny by default and allow only the site, the API and Web Analytics', () => {
  const d = cspDirectives('https://api.example.com');
  assert.ok(d.includes("default-src 'none'"));
  assert.ok(d.includes("connect-src 'self' https://api.example.com https://cloudflareinsights.com"));
  assert.ok(d.includes("object-src 'none'"));
  assert.ok(d.includes("base-uri 'none'"));
  assert.ok(!d.some((x) => x.includes("'unsafe-eval'") || x.includes("'unsafe-inline'") || / \*( |$)/.test(x)));
});

for (const file of ['dist/index.html', 'dist/en/index.html']) {
  test(`${file}: a strict CSP meta tag comes before any script or stylesheet`, () => {
    const url = new URL(`../${file}`, import.meta.url);
    assert.ok(existsSync(url), `${file} not found: run \`pnpm build\` before \`pnpm test\``);
    const html = readFileSync(url, 'utf8');
    const m = html.match(/<meta http-equiv="content-security-policy" content="([^"]+)"/i);
    assert.ok(m, 'no CSP meta tag');
    const csp = m[1];
    assert.match(csp, /default-src 'none'/);
    assert.match(csp, /script-src 'self' https:\/\/static\.cloudflareinsights\.com( 'sha256-[A-Za-z0-9+/=]+')*;/);
    assert.doesNotMatch(csp, /unsafe-(inline|eval)/);
    const at = html.indexOf(m[0]);
    assert.ok(at < html.indexOf('<script'), 'CSP after a script');
    assert.ok(at < html.indexOf('<link rel="stylesheet"'), 'CSP after a stylesheet');
    // style attributes would be blocked by style-src without 'unsafe-inline'
    assert.doesNotMatch(html, /\sstyle="/, 'inline style attribute in the page');
  });
}

for (const file of ['dist/index.html', 'dist/en/index.html']) {
  test(`${file}: one Web Analytics beacon, from the origin the CSP allows`, () => {
    const html = readFileSync(new URL(`../${file}`, import.meta.url), 'utf8');
    const tags = html.match(/<script[^>]*data-cf-beacon[^>]*>/g) ?? [];
    assert.equal(tags.length, 1);
    assert.ok(tags[0].includes(`src="${ANALYTICS_SCRIPT}/beacon.min.js"`));
    const data = tags[0].match(/data-cf-beacon=(?:"([^"]*)"|'([^']*)')/);
    const json = (data[1] ?? data[2]).replace(/&(?:quot|#34);/g, '"');
    assert.deepEqual(JSON.parse(json), { token: ANALYTICS_TOKEN });
  });
}

test('public/_headers sets the headers a meta tag cannot', () => {
  const h = readFileSync(new URL('../public/_headers', import.meta.url), 'utf8');
  assert.match(h, /frame-ancestors 'none'/);
  assert.match(h, /X-Content-Type-Options: nosniff/);
});
