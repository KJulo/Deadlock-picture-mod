import { test } from 'node:test';
import assert from 'node:assert/strict';
import { FINISHES, FINISH_NAMES, matchFinish } from '../src/lib/finishes.js';

test('every preset is within the API ranges and never fully black', () => {
  for (const name of FINISH_NAMES) {
    const f = FINISHES[name];
    for (const v of [f.roughness, f.bgRoughness, f.colorAlpha]) assert.ok(v >= 0 && v <= 1, name);
    assert.ok(f.colorAlpha > 0, `${name}: color_alpha 0 renders black in game`);
  }
});

test('matchFinish finds each preset and falls back to custom', () => {
  for (const name of FINISH_NAMES) {
    const f = FINISHES[name];
    assert.equal(matchFinish(f.roughness, f.bgRoughness, f.colorAlpha), name);
  }
  assert.equal(matchFinish(0.69, 0.69, 1), 'custom');
  const g = FINISHES.glossy;
  assert.equal(matchFinish(g.roughness, g.bgRoughness + 0.1, g.colorAlpha), 'custom');
});
