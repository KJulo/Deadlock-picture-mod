// Shrinking photos before upload (src/lib/preview/photo.js), with a fake decoder and encoder.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fitSize, preparePhoto, MAX_SIDE } from '../src/lib/preview/photo.js';

test('fitSize keeps small photos and scales the longest side to the max', () => {
  assert.equal(fitSize(4096, 3000), null);
  assert.deepEqual(fitSize(8000, 6000), { width: 4096, height: 3072 });
  assert.deepEqual(fitSize(1000, 20000, 4096), { width: 205, height: 4096 });
  assert.equal(fitSize(0, 10), null);
});

const fake = (w, h) => {
  const calls = [];
  let closed = false;
  return {
    calls, closed: () => closed,
    decode: async () => ({ width: w, height: h, close: () => { closed = true; } }),
    encode: async (_bmp, width, height) => { calls.push([width, height]); return new Blob([new Uint8Array(Math.round(width * height / 100))], { type: 'image/jpeg' }); },
  };
};

test('a small photo is uploaded as is', async () => {
  const f = fake(1200, 900);
  const blob = new Blob([new Uint8Array(1000)], { type: 'image/jpeg' });
  const r = await preparePhoto(blob, { maxBytes: 15 << 20, ...f });
  assert.equal(r.blob, blob);
  assert.equal(f.calls.length, 0);
  assert.ok(f.closed());
});

test('a 48 MP phone photo is shrunk to the backend working size', async () => {
  const f = fake(8000, 6000);
  const r = await preparePhoto(new Blob([new Uint8Array(9 << 20)], { type: 'image/jpeg' }), { maxBytes: 15 << 20, ...f });
  assert.deepEqual(f.calls, [[MAX_SIDE, 3072]]);
  assert.equal(r.blob.type, 'image/jpeg');
});

test('a photo over the byte limit is re-encoded rather than refused', async () => {
  const f = fake(3000, 2000);
  const r = await preparePhoto(new Blob([new Uint8Array(20 << 20)], { type: 'image/png' }), { maxBytes: 15 << 20, ...f });
  assert.ok(r.blob && r.blob.size <= 15 << 20);
});

test('a re-encode still over the limit is tried smaller, then refused', async () => {
  const f = fake(4000, 4000);
  f.encode = async (_bmp, width, height) => { f.calls.push([width, height]); return new Blob([new Uint8Array(1000)]); }; // incompressible
  const r = await preparePhoto(new Blob([new Uint8Array(100)], { type: 'image/jpeg' }), { maxBytes: 50, decode: f.decode, encode: f.encode });
  assert.equal(f.calls.length, 2);
  assert.ok(f.calls[1][0] < f.calls[0][0]);
  assert.deepEqual(r, { error: 'photo_too_large' });
});

test('files that are not images, or do not decode, never reach the server', async () => {
  assert.deepEqual(await preparePhoto(new Blob(['x'], { type: 'application/zip' }), { ...fake(10, 10) }), { error: 'bad_photo' });
  const broken = { decode: async () => { throw new Error('nope'); }, encode: async () => null };
  assert.deepEqual(await preparePhoto(new Blob(['x'], { type: 'image/jpeg' }), broken), { error: 'bad_photo' });
});
