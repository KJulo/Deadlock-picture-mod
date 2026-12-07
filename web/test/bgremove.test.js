import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  DEFAULT_MODEL,
  MAX_INPUT_SIDE,
  normalizeHex,
  fitDimensions,
  parseProgress,
  isSupported,
  classifyBgError,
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

test('parseProgress separates fetch download steps from compute steps', () => {
  assert.deepEqual(parseProgress('fetch:/models/isnet_quint8', 50, 200), { phase: 'download', percent: 25 });
  assert.deepEqual(parseProgress('fetch:/onnxruntime-web/ort.wasm', 0, 0), { phase: 'download', percent: null });
  assert.deepEqual(parseProgress('compute:inference', 1, 4), { phase: 'process', percent: 25 });
  assert.deepEqual(parseProgress('fetch:over', 300, 100), { phase: 'download', percent: 100 });
});

test('isSupported checks for WebAssembly and fetch', () => {
  assert.equal(isSupported({ WebAssembly: {}, fetch: () => {} }), true);
  assert.equal(isSupported({ WebAssembly: null, fetch: () => {} }), false);
  assert.equal(isSupported({ WebAssembly: {} }), false);
});

test('classifyBgError maps unsupported, download and generic failures to i18n keys', () => {
  assert.equal(classifyBgError(Object.assign(new Error('no wasm'), { code: 'bg_unsupported' })), 'bgErrorUnsupported');
  assert.equal(classifyBgError(new TypeError('Failed to fetch')), 'bgErrorDownload');
  assert.equal(classifyBgError(new Error('HTTP 503 downloading model')), 'bgErrorDownload');
  assert.equal(classifyBgError(new Error('ONNX session crashed')), 'bgErrorFailed');
});

test('createBgRemover lazy-loads once, caches cutouts per photo and composites per color', async () => {
  let loadCalls = 0;
  let inferCalls = 0;
  let compositeCalls = 0;
  const events = [];

  const remover = createBgRemover({
    env: { WebAssembly: {}, fetch: () => {} },
    loadLibrary: async () => {
      loadCalls++;
      return {
        removeBackground: async (blob, cfg) => {
          inferCalls++;
          assert.equal(cfg.model, DEFAULT_MODEL);
          assert.equal(cfg.output.format, 'image/png');
          cfg.progress('fetch:/models/isnet', 5, 10);
          cfg.progress('compute:inference', 1, 4);
          return new Blob(['rgba:', blob], { type: 'image/png' });
        },
      };
    },
    prepareInput: async (b) => b,
    compositeBlob: async (cutout, hex) => {
      compositeCalls++;
      return new Blob([hex], { type: 'image/png' });
    },
  });

  const photoA = new Blob(['cat'], { type: 'image/jpeg' });
  const photoB = new Blob(['dog'], { type: 'image/jpeg' });

  // Library is never loaded until getCutout is called.
  assert.equal(loadCalls, 0);
  assert.equal(remover.getCachedCutout(photoA), null);

  const cutA = await remover.getCutout(photoA, { onProgress: (e) => events.push(e) });
  assert.equal(loadCalls, 1);
  assert.equal(inferCalls, 1);
  assert.equal(remover.getCachedCutout(photoA), cutA);
  assert.deepEqual(events, [
    { phase: 'download', percent: null },
    { phase: 'download', percent: 50 },
    { phase: 'process', percent: 25 },
  ]);

  // Second call for the same photo hits the cache without re-running inference.
  assert.equal(await remover.getCutout(photoA), cutA);
  assert.equal(inferCalls, 1);

  // Compositing caches per (cutout, bgHex) and re-composites when bg_color changes.
  const compSoul1 = await remover.composite(photoA, '#18788C');
  const compSoul2 = await remover.composite(photoA, '#18788c');
  assert.equal(compSoul1, compSoul2);
  assert.equal(compositeCalls, 1);

  const compBlood = await remover.composite(photoA, '#6e1f1f');
  assert.notEqual(compBlood, compSoul1);
  assert.equal(compositeCalls, 2);

  // Multi-photo: a second photo runs inference independently while reusing the loaded library.
  const cutB = await remover.getCutout(photoB);
  assert.notEqual(cutB, cutA);
  assert.equal(loadCalls, 1);
  assert.equal(inferCalls, 2);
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
    prepareInput: async (b) => b,
    loadLibrary: async () => {
      attempts++;
      if (attempts === 1) throw new TypeError('Failed to fetch');
      return { removeBackground: async () => new Blob(['ok'], { type: 'image/png' }) };
    },
  });

  const photo = new Blob(['cat'], { type: 'image/jpeg' });
  await assert.rejects(() => flaky.getCutout(photo), (err) => classifyBgError(err) === 'bgErrorDownload');
  assert.equal(flaky.getCachedCutout(photo), null);

  // Retry succeeds after the transient download error.
  const cut = await flaky.getCutout(photo);
  assert.equal(flaky.getCachedCutout(photo), cut);
  assert.equal(attempts, 2);
});
