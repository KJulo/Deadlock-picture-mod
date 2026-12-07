import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  MODEL_URL,
  WASM_PATH,
  MODEL_INPUT_SIZE,
  MAX_INPUT_SIDE,
  normalizeHex,
  fitDimensions,
  isSupported,
  classifyBgError,
  rgbaToU2NetTensor,
  normalizeMask,
  featherMask,
  fetchModelBytes,
  createBgRemover,
} from '../src/lib/bgremove.js';

test('normalizeHex keeps valid 6-digit hex colors and falls back otherwise', () => {
  assert.equal(normalizeHex('#18788C'), '#18788c');
  assert.equal(normalizeHex('#00ff99'), '#00ff99');
  assert.equal(normalizeHex('18788c'), '#18788c');
  assert.equal(normalizeHex('#fff', '#000000'), '#000000');
  assert.equal(normalizeHex(null), '#18788c');
});

test('fitDimensions preserves aspect ratio and leaves small images unscaled', () => {
  assert.deepEqual(fitDimensions(800, 600, MAX_INPUT_SIDE), { width: 800, height: 600, scaled: false });
  assert.deepEqual(fitDimensions(4096, 2048, 2048), { width: 2048, height: 1024, scaled: true });
  assert.deepEqual(fitDimensions(1000, 4000, 2000), { width: 500, height: 2000, scaled: true });
});

test('rgbaToU2NetTensor produces NCHW ImageNet-normalized floats without NaNs', () => {
  // 2x2 image: pure white, pure red, pure green, pure black
  const rgba = new Uint8ClampedArray([
    255, 255, 255, 255,
    255,   0,   0, 255,
      0, 255,   0, 255,
      0,   0,   0, 255,
  ]);
  const t = rgbaToU2NetTensor(rgba, 2);
  assert.equal(t.length, 3 * 4);
  // White pixel (i=0): (1 - mean) / std
  assert.ok(Math.abs(t[0] - (1 - 0.485) / 0.229) < 1e-5);
  assert.ok(Math.abs(t[4] - (1 - 0.456) / 0.224) < 1e-5);
  assert.ok(Math.abs(t[8] - (1 - 0.406) / 0.225) < 1e-5);
  // Black pixel (i=3): (0 - mean) / std
  assert.ok(Math.abs(t[3] - -0.485 / 0.229) < 1e-5);
  // All-black image must not divide by zero
  const zeros = rgbaToU2NetTensor(new Uint8ClampedArray(16), 2);
  assert.ok(zeros.every(Number.isFinite));
});

test('normalizeMask rescales saliency values and trims low/high haze cleanly', () => {
  const raw = new Float32Array([0.1, 0.12, 0.55, 0.99, 1.0]);
  const norm = normalizeMask(raw);
  assert.equal(norm[0], 0);
  assert.equal(norm[1], 0); // within low cutoff (< 0.04 of span)
  assert.ok(norm[2] > 0.4 && norm[2] < 0.6);
  assert.equal(norm[3], 1); // within high cutoff (> 0.96 of span)
  assert.equal(norm[4], 1);

  // Constant mask does not produce NaN
  const flat = normalizeMask(new Float32Array([0.5, 0.5, 0.5, 0.5]));
  assert.ok(flat.every(Number.isFinite));
});

test('featherMask smooths sharp edges while keeping uniform regions intact', () => {
  // 4x4 mask: left half 0, right half 1
  const mask = new Float32Array([
    0, 0, 1, 1,
    0, 0, 1, 1,
    0, 0, 1, 1,
    0, 0, 1, 1,
  ]);
  const alpha = featherMask(mask, 4, 4);
  assert.equal(alpha.length, 16);
  assert.equal(alpha[0], 0);      // far left stays fully transparent
  assert.equal(alpha[3], 255);    // far right stays fully opaque
  assert.ok(alpha[1] > 0 && alpha[1] < 128, `expected feathered left edge, got ${alpha[1]}`);
  assert.ok(alpha[2] > 128 && alpha[2] < 255, `expected feathered right edge, got ${alpha[2]}`);
});

test('fetchModelBytes streams chunks with progress percentages and rejects HTTP errors', async () => {
  const chunks = [new Uint8Array([1, 2]), new Uint8Array([3, 4])];
  const progress = [];
  const fakeFetch = async () => ({
    ok: true,
    status: 200,
    headers: { get: (k) => (k.toLowerCase() === 'content-length' ? '4' : null) },
    body: {
      getReader() {
        let i = 0;
        return {
          async read() {
            return i < chunks.length ? { done: false, value: chunks[i++] } : { done: true, value: undefined };
          },
        };
      },
    },
  });
  const bytes = await fetchModelBytes(MODEL_URL, (p) => progress.push(p), fakeFetch);
  assert.deepEqual([...bytes], [1, 2, 3, 4]);
  assert.deepEqual(progress, [
    { phase: 'download', percent: 50 },
    { phase: 'download', percent: 100 },
  ]);

  await assert.rejects(
    () => fetchModelBytes(MODEL_URL, null, async () => ({ ok: false, status: 404 })),
    (err) => classifyBgError(err) === 'bgErrorDownload',
  );
});

test('isSupported checks for WebAssembly and fetch', () => {
  assert.equal(isSupported({ WebAssembly: {}, fetch: () => {} }), true);
  assert.equal(isSupported({ WebAssembly: null, fetch: () => {} }), false);
  assert.equal(isSupported({ WebAssembly: {} }), false);
});

test('classifyBgError maps unsupported, download and generic failures to i18n keys', () => {
  assert.equal(classifyBgError(Object.assign(new Error('no wasm'), { code: 'bg_unsupported' })), 'bgErrorUnsupported');
  assert.equal(classifyBgError(new TypeError('Failed to fetch')), 'bgErrorDownload');
  assert.equal(classifyBgError(new Error('HTTP 503 loading model')), 'bgErrorDownload');
  assert.equal(classifyBgError(new Error('ONNX session crashed')), 'bgErrorFailed');
});

test('createBgRemover lazy-loads ort once, sets local wasmPaths, caches cutouts and composites per color', async () => {
  let loadCalls = 0;
  let fetchCalls = 0;
  let sessionCalls = 0;
  let segmentCalls = 0;
  let compositeCalls = 0;
  const events = [];
  const wasmEnv = {};

  const remover = createBgRemover({
    env: { WebAssembly: {}, fetch: () => {} },
    loadOrt: async () => {
      loadCalls++;
      return {
        env: { wasm: wasmEnv },
        InferenceSession: {
          create: async (bytes, opts) => {
            sessionCalls++;
            assert.ok(bytes instanceof Uint8Array);
            assert.deepEqual(opts.executionProviders, ['wasm']);
            return { inputNames: ['input.1'], outputNames: ['1959'] };
          },
        },
      };
    },
    fetchModel: async (url, onProgress) => {
      fetchCalls++;
      assert.equal(url, MODEL_URL);
      onProgress?.({ phase: 'download', percent: 50 });
      onProgress?.({ phase: 'download', percent: 100 });
      return new Uint8Array([0, 1, 2, 3]);
    },
    segmentBlob: async (blob) => {
      segmentCalls++;
      return new Blob(['rgba:', blob], { type: 'image/png' });
    },
    compositeBlob: async (cutout, hex) => {
      compositeCalls++;
      return new Blob([hex], { type: 'image/png' });
    },
  });

  const photoA = new Blob(['cat'], { type: 'image/jpeg' });
  const photoB = new Blob(['dog'], { type: 'image/jpeg' });

  // Neither ort nor the model is loaded until getCutout is called.
  assert.equal(loadCalls, 0);
  assert.equal(fetchCalls, 0);
  assert.equal(remover.getCachedCutout(photoA), null);

  const cutA = await remover.getCutout(photoA, { onProgress: (e) => events.push(e) });
  assert.equal(loadCalls, 1);
  assert.equal(fetchCalls, 1);
  assert.equal(sessionCalls, 1);
  assert.equal(segmentCalls, 1);
  assert.equal(wasmEnv.numThreads, 1);
  assert.deepEqual(wasmEnv.wasmPaths, { wasm: WASM_PATH });
  assert.equal(remover.getCachedCutout(photoA), cutA);
  assert.deepEqual(events, [
    { phase: 'download', percent: null },
    { phase: 'download', percent: 50 },
    { phase: 'download', percent: 100 },
    { phase: 'download', percent: null },
    { phase: 'process', percent: null },
  ]);

  // Second call for the same photo hits the cache without re-running inference.
  assert.equal(await remover.getCutout(photoA), cutA);
  assert.equal(segmentCalls, 1);

  // Compositing caches per (cutout, bgHex) and re-composites when bg_color changes.
  const compSoul1 = await remover.composite(photoA, '#18788C');
  const compSoul2 = await remover.composite(photoA, '#18788c');
  assert.equal(compSoul1, compSoul2);
  assert.equal(compositeCalls, 1);

  const compBlood = await remover.composite(photoA, '#6e1f1f');
  assert.notEqual(compBlood, compSoul1);
  assert.equal(compositeCalls, 2);

  // Multi-photo: a second photo runs inference independently while reusing the cached session.
  const cutB = await remover.getCutout(photoB);
  assert.notEqual(cutB, cutA);
  assert.equal(loadCalls, 1);
  assert.equal(fetchCalls, 1);
  assert.equal(sessionCalls, 1);
  assert.equal(segmentCalls, 2);
});

test('createBgRemover clears failed attempts so retry works and rejects unsupported browsers', async () => {
  const unsupported = createBgRemover({ env: { WebAssembly: undefined, fetch: () => {} } });
  await assert.rejects(
    () => unsupported.getCutout(new Blob(['x'])),
    (err) => classifyBgError(err) === 'bgErrorUnsupported',
  );

  let attempts = 0;
  const flaky = createBgRemover({
    env: { WebAssembly: {}, fetch: () => {} },
    loadOrt: async () => ({
      env: { wasm: {} },
      InferenceSession: { create: async () => ({ inputNames: ['input.1'], outputNames: ['1959'] }) },
    }),
    fetchModel: async () => {
      attempts++;
      if (attempts === 1) throw new TypeError('Failed to fetch');
      return new Uint8Array([1]);
    },
    segmentBlob: async () => new Blob(['ok'], { type: 'image/png' }),
  });

  const photo = new Blob(['cat'], { type: 'image/jpeg' });
  await assert.rejects(() => flaky.getCutout(photo), (err) => classifyBgError(err) === 'bgErrorDownload');
  assert.equal(flaky.getCachedCutout(photo), null);

  // Retry succeeds after the transient download error.
  const cut = await flaky.getCutout(photo);
  assert.equal(flaky.getCachedCutout(photo), cut);
  assert.equal(attempts, 2);
});

test('MODEL_INPUT_SIZE matches U2-Netp 320x320 input', () => {
  assert.equal(MODEL_INPUT_SIZE, 320);
});
