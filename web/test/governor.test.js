import test from 'node:test';
import assert from 'node:assert/strict';
import { createGovernor } from '../src/lib/preview/governor.js';

// Runs `seconds` of frames; frameMs(ratio) is how long a frame takes at that pixel ratio.
function simulate(gov, base, frameMs, seconds, start = 0) {
  let ratio = base, t = start;
  const changes = [];
  while (t < start + seconds * 1000) {
    const next = gov.frame(t);
    if (next !== null) changes.push(ratio = next);
    t += frameMs(ratio);
  }
  return { ratio, changes, t };
}

test('a fast device keeps full resolution', () => {
  for (const ms of [1000 / 240, 1000 / 60]) {
    assert.deepEqual(simulate(createGovernor(2), 2, () => ms, 30).changes, []);
  }
});

test('a GPU limited by pixels gets a lower resolution, only as far as needed', () => {
  const { ratio } = simulate(createGovernor(2), 2, (r) => 12 * r * r, 30); // 48 ms at 2x
  assert.equal(ratio, 1.125);
});

test('resolution comes back when lowering it does not help', () => {
  const { ratio, changes } = simulate(createGovernor(2), 2, () => 1000 / 30, 60);
  assert.ok(Math.min(...changes) === 0.75);
  assert.equal(ratio, 2);
});

test('it stays low when that helped, even if still slow', () => {
  assert.equal(simulate(createGovernor(2), 2, (r) => 20 + 40 * r, 60).ratio, 0.75);
});

test('hiccups and pauses change nothing', () => {
  const gov = createGovernor(2);
  let { t } = simulate(gov, 2, () => 16, 3);
  ({ t } = simulate(gov, 2, () => 60, 1, t)); // one bad second
  assert.deepEqual(simulate(gov, 2, () => 16, 5, t).changes, []);
  gov.reset();
  assert.deepEqual(simulate(gov, 2, () => 16, 5, t + 60000).changes, []);
});
