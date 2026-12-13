// Request pacing and Retry-After handling (src/lib/preview/traffic.js).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseRetryAfter, createPacer, isThrottled } from '../src/lib/preview/traffic.js';

test('Retry-After: seconds, HTTP dates, junk and clamping', () => {
  assert.equal(parseRetryAfter('7'), 7);
  assert.equal(parseRetryAfter(' 0 '), 1); // never retry immediately
  assert.equal(parseRetryAfter('99999'), 300); // a hostile or broken header cannot park the UI forever
  const now = Date.parse('2026-01-01T00:00:00Z');
  assert.equal(parseRetryAfter('Thu, 01 Jan 2026 00:00:30 GMT', now), 30);
  assert.equal(parseRetryAfter(null), null);
  assert.equal(parseRetryAfter('soon'), null);
  assert.equal(parseRetryAfter('-5'), null);
});

function clock() {
  let t = 1_000_000;
  return { now: () => t, advance: (ms) => { t += ms; } };
}

test('a burst goes through, then requests are paced to the rate', () => {
  const c = clock();
  const p = createPacer({ rate: 1, burst: 3, minGapMs: 0, now: c.now });
  for (let i = 0; i < 3; i++) { assert.equal(p.wait(), 0); p.take(); }
  assert.equal(p.wait(), 1000);
  c.advance(500);
  assert.equal(p.wait(), 500);
  c.advance(500);
  assert.equal(p.wait(), 0);
});

test('a slider dragged for 30 s sends no more than the server allows', () => {
  const c = clock();
  const p = createPacer({ rate: 1, burst: 8, minGapMs: 250, now: c.now });
  let sent = 0;
  for (let ms = 0; ms < 30_000; ms += 16) { // an input event every frame
    if (p.wait(2) === 0) { p.take(2); sent += 2; } // colour + normal map
    c.advance(16);
  }
  assert.ok(sent <= 8 + 30, `sent ${sent}`);
});

test('the minimum gap holds even with tokens to spare', () => {
  const c = clock();
  const p = createPacer({ rate: 100, burst: 100, minGapMs: 250, now: c.now });
  p.take();
  c.advance(100);
  assert.equal(p.wait(), 150);
});

test('a refusal blocks for Retry-After, backs off, and gives up after a few', () => {
  const c = clock();
  const p = createPacer({ rate: 1, burst: 8, minGapMs: 0, now: c.now });
  assert.equal(p.refused(5), 5000);
  assert.equal(p.wait(), 5000);
  c.advance(5000);
  assert.equal(p.refused(1), 2000); // the server's 1 s is shorter than the 2 s backoff
  assert.equal(p.refused(null), 4000);
  assert.equal(p.refused(1), null); // 4th in a row: stop retrying on our own
  p.ok();
  assert.equal(p.refused(1), 1000);
});

test('isThrottled knows 429 and 503', () => {
  assert.ok(isThrottled({ status: 429 }));
  assert.ok(isThrottled({ status: 503, code: 'busy' }));
  assert.ok(!isThrottled({ status: 400, code: 'bad_photo' }));
  assert.ok(!isThrottled(undefined));
});
