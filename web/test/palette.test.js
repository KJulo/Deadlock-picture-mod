import { test } from 'node:test';
import assert from 'node:assert/strict';
import { extractPalette, luminance, contrast, autoColors } from '../src/lib/palette.js';

test('extracts dominant colors, ignores transparent pixels, and samples the centre', () => {
  const data = new Uint8ClampedArray(4 * 4 * 4);
  for (let i = 0; i < 16; i++) data.set(i === 0 ? [0, 255, 0, 0] : i === 5 || i === 6 || i === 9 || i === 10 ? [255, 255, 255, 255] : [0, 0, 0, 255], i * 4);
  const palette = extractPalette(data, 4, 4);
  assert.deepEqual(new Set(palette.colors), new Set(['#000000', '#ffffff']));
  assert.equal(palette.centre, '#ffffff');
  assert.deepEqual(autoColors(palette), { background: '#000000', ring: '#ffffff' });
});

test('handles transparent and single-color images', () => {
  assert.deepEqual(extractPalette(new Uint8Array([255, 0, 0, 0]), 1, 1), { colors: [], centre: null });
  assert.equal(autoColors({ colors: [], centre: null }), null);
  assert.deepEqual(extractPalette(new Uint8Array([25, 50, 75, 255]), 1, 1).colors, ['#19324b']);
});

test('uses WCAG luminance and picks a high contrast ring', () => {
  assert.equal(luminance('#000000'), 0);
  assert.equal(luminance('#ffffff'), 1);
  assert.equal(contrast('#000000', '#ffffff'), 21);
  for (const background of ['#777777', '#ffffff', '#000000', '#ff0000']) {
    const pair = autoColors({ colors: [background], centre: '#808080' });
    assert.ok(contrast(pair.background, pair.ring) >= 4.5);
  }
});
