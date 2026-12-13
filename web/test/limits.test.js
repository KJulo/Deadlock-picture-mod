// The backend's limits from GET /api/defaults (src/lib/preview/limits.js) and how they feed the
// request pacing (traffic.js) and the photo preparation (photo.js).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { FALLBACK_LIMITS, limitsFromDefaults, pacerOptions } from '../src/lib/preview/limits.js';
import { createPacer } from '../src/lib/preview/traffic.js';
import { preparePhoto } from '../src/lib/preview/photo.js';

test('the deployed API without the new fields: every limit falls back', () => {
  assert.deepEqual(limitsFromDefaults({ max_upload_bytes: 15728640, texture_size: 2048 }), FALLBACK_LIMITS);
  assert.deepEqual(limitsFromDefaults(undefined), FALLBACK_LIMITS);
  assert.deepEqual(FALLBACK_LIMITS, {
    maxUploadBytes: 15728640, maxPhotos: 6, maxPhotoPixels: 60000000, maxPhotoSide: 4096,
    textureRpm: 60, buildRpm: 10, meshRpm: 240,
  });
});

test('the new API fields are read', () => {
  const l = limitsFromDefaults({
    max_upload_bytes: 8 << 20, max_photos: 3, max_photo_pixels: 20000000, max_photo_side: 2048,
    rate_limit_rpm: 30, build_rate_limit_rpm: 4, mesh_rate_limit_rpm: 120,
  });
  assert.deepEqual(l, {
    maxUploadBytes: 8 << 20, maxPhotos: 3, maxPhotoPixels: 20000000, maxPhotoSide: 2048,
    textureRpm: 30, buildRpm: 4, meshRpm: 120,
  });
});

test('0 rate limits mean unlimited; junk falls back', () => {
  const l = limitsFromDefaults({ rate_limit_rpm: 0, build_rate_limit_rpm: -1, mesh_rate_limit_rpm: '9', max_photos: 0, max_photo_side: null });
  assert.equal(l.textureRpm, 0);
  assert.equal(l.buildRpm, 10);
  assert.equal(l.meshRpm, 240);
  assert.equal(l.maxPhotos, 6);
  assert.equal(l.maxPhotoSide, 4096);
});

test('pacer options: per-second rate, client burst capped, unlimited for 0', () => {
  assert.deepEqual(pacerOptions(60), { rate: 1, burst: 8, minGapMs: 250 });
  assert.deepEqual(pacerOptions(4, { maxBurst: 8 }), { rate: 4 / 60, burst: 4, minGapMs: 250 });
  assert.deepEqual(pacerOptions(0), { rate: 0, burst: 0, minGapMs: 250 });
});

function clock() {
  let t = 5_000_000;
  return { now: () => t, advance: (ms) => { t += ms; } };
}

test('an unlimited pacer keeps only the minimum gap and Retry-After', () => {
  const c = clock();
  const p = createPacer({ ...pacerOptions(0), now: c.now });
  for (let i = 0; i < 100; i++) { assert.equal(p.wait(2), 0); p.take(2); c.advance(250); }
  p.take();
  assert.equal(p.wait(), 250);
  p.refused(3);
  assert.equal(p.wait(), 3000);
});

test('the build pacer follows build_rate_limit_rpm (3 at once, then one per 6 s at 10/min)', () => {
  const c = clock();
  const p = createPacer({ ...pacerOptions(10, { maxBurst: 3, minGapMs: 0 }), now: c.now });
  for (let i = 0; i < 3; i++) { assert.equal(p.wait(), 0); p.take(); }
  assert.equal(p.wait(), 6000);
});

const fake = (w, h) => {
  const calls = [];
  return {
    calls,
    decode: async () => ({ width: w, height: h, close() {} }),
    encode: async (_b, width, height) => { calls.push([width, height]); return new Blob([new Uint8Array(10)]); },
  };
};

test('photos are shrunk to max_photo_side from the API', async () => {
  const f = fake(4000, 3000);
  await preparePhoto(new Blob([new Uint8Array(10)], { type: 'image/jpeg' }), { maxSide: 2048, maxBytes: 1 << 20, ...f });
  assert.deepEqual(f.calls, [[2048, 1536]]);
});

test('photos are shrunk under max_photo_pixels even when the side would fit', async () => {
  const f = fake(4000, 3000); // 12 MP
  await preparePhoto(new Blob([new Uint8Array(10)], { type: 'image/jpeg' }), { maxSide: 4096, maxPixels: 3_000_000, maxBytes: 1 << 20, ...f });
  const [[w, h]] = f.calls;
  assert.ok(w * h <= 3_000_000, `${w}x${h}`);
  assert.equal(w, 2000);
});
