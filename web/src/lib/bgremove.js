// Client-side photo background removal using onnxruntime-web (MIT) and U²-Netp (Apache-2.0),
// served entirely from our own origin (/models/u2netp.onnx and /ort/ort-wasm-simd-threaded.wasm).
// User photos never leave the browser for this step.
//
// Why we composite over bg_color in the browser before uploading to the API:
// backend/internal/photo/load.go decodes PNGs into 8-bit RGB (`toRGB`) and drops the alpha
// channel without compositing (like Pillow's convert("RGB")), so sending a transparent PNG
// would turn transparent pixels black or expose garbage RGB behind alpha=0. Compositing the
// cached RGBA cutout onto the active bg_color on a canvas keeps the backend untouched,
// lets bg_color changes re-composite instantaneously without re-running the model, and keeps
// toggling back to the original photo instant and lossless.

export const MODEL_URL = '/models/u2netp.onnx';
export const WASM_PATH = '/ort/ort-wasm-simd-threaded.wasm';
export const MODEL_INPUT_SIZE = 320;
export const MAX_INPUT_SIDE = 2048;
export const MAX_PNG_BYTES = 2 << 20;

const IMAGENET_MEAN = [0.485, 0.456, 0.406];
const IMAGENET_STD = [0.229, 0.224, 0.225];
const MASK_LOW_CUTOFF = 0.04;
const MASK_HIGH_CUTOFF = 0.96;
const HEX_RE = /^#[0-9a-f]{6}$/i;

export function normalizeHex(hex, fallback = '#18788c') {
  return typeof hex === 'string' && HEX_RE.test(hex) ? hex.toLowerCase() : fallback;
}

// Preserves aspect ratio so normalized framing (x, y, zoom) stays identical after downscaling.
export function fitDimensions(width, height, maxSide = MAX_INPUT_SIDE) {
  const longest = Math.max(width, height);
  if (!longest || longest <= maxSide) return { width, height, scaled: false };
  const scale = maxSide / longest;
  return {
    width: Math.max(1, Math.round(width * scale)),
    height: Math.max(1, Math.round(height * scale)),
    scaled: true,
  };
}

export function isSupported(env = globalThis) {
  return typeof env?.WebAssembly === 'object' && env.WebAssembly !== null && typeof env?.fetch === 'function';
}

// Maps runtime errors to i18n status keys in src/i18n/ui.ts.
export function classifyBgError(err) {
  if (err?.code === 'bg_unsupported') return 'bgErrorUnsupported';
  const msg = String(err?.message || err || '');
  if (/(fetch|network|download|http\s*\d|404|502|503|504|cors|failed to load|err_)/i.test(msg)) {
    return 'bgErrorDownload';
  }
  return 'bgErrorFailed';
}

// Converts an RGBA pixel buffer (size × size × 4) into U²-Netp's NCHW float32 tensor [1, 3, size, size],
// matching rembg's normalization (scale by max RGB channel value, then ImageNet mean/std).
export function rgbaToU2NetTensor(rgba, size = MODEL_INPUT_SIZE) {
  const n = size * size;
  let maxVal = 0;
  for (let i = 0; i < n; i++) {
    const o = i * 4;
    if (rgba[o] > maxVal) maxVal = rgba[o];
    if (rgba[o + 1] > maxVal) maxVal = rgba[o + 1];
    if (rgba[o + 2] > maxVal) maxVal = rgba[o + 2];
  }
  const inv = maxVal > 0 ? 1 / maxVal : 1 / 255;
  const out = new Float32Array(3 * n);
  const [m0, m1, m2] = IMAGENET_MEAN;
  const [s0, s1, s2] = IMAGENET_STD;
  for (let i = 0; i < n; i++) {
    const o = i * 4;
    out[i] = (rgba[o] * inv - m0) / s0;
    out[n + i] = (rgba[o + 1] * inv - m1) / s1;
    out[2 * n + i] = (rgba[o + 2] * inv - m2) / s2;
  }
  return out;
}

// Min-max normalizes the raw saliency map to [0, 1] and trims tiny background haze / near-opaque fringes.
export function normalizeMask(raw) {
  const n = raw.length;
  let min = Infinity;
  let max = -Infinity;
  for (let i = 0; i < n; i++) {
    const v = raw[i];
    if (v < min) min = v;
    if (v > max) max = v;
  }
  const span = max - min;
  const out = new Float32Array(n);
  const ramp = MASK_HIGH_CUTOFF - MASK_LOW_CUTOFF;
  for (let i = 0; i < n; i++) {
    let v = span > 1e-5 ? (raw[i] - min) / span : raw[i];
    v = (v - MASK_LOW_CUTOFF) / ramp;
    out[i] = v <= 0 ? 0 : v >= 1 ? 1 : v;
  }
  return out;
}

// Applies a light 3×3 Gaussian feather ([1,2,1; 2,4,2; 1,2,1] / 16) in mask space so edges stay
// smooth when resized back to full photo resolution, returning 8-bit alpha values (0..255).
export function featherMask(mask, width, height) {
  const out = new Uint8ClampedArray(width * height);
  for (let y = 0; y < height; y++) {
    const y0 = y > 0 ? y - 1 : 0;
    const y2 = y + 1 < height ? y + 1 : height - 1;
    const r0 = y0 * width;
    const r1 = y * width;
    const r2 = y2 * width;
    for (let x = 0; x < width; x++) {
      const x0 = x > 0 ? x - 1 : 0;
      const x2 = x + 1 < width ? x + 1 : width - 1;
      const v = (
        mask[r0 + x0] + 2 * mask[r0 + x] + mask[r0 + x2] +
        2 * mask[r1 + x0] + 4 * mask[r1 + x] + 2 * mask[r1 + x2] +
        mask[r2 + x0] + 2 * mask[r2 + x] + mask[r2 + x2]
      ) * (255 / 16);
      out[r1 + x] = Math.round(v);
    }
  }
  return out;
}

export async function fetchModelBytes(url, onProgress, fetchFn = globalThis.fetch) {
  const res = await fetchFn(url);
  if (!res.ok) throw new Error(`HTTP ${res.status} loading model`);
  const total = Number(res.headers?.get?.('content-length')) || 0;
  if (!res.body || typeof res.body.getReader !== 'function') {
    const bytes = new Uint8Array(await res.arrayBuffer());
    onProgress?.({ phase: 'download', percent: 100 });
    return bytes;
  }
  const reader = res.body.getReader();
  const chunks = [];
  let loaded = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    chunks.push(value);
    loaded += value.byteLength;
    const percent = total > 0 ? Math.min(100, Math.max(0, Math.round((loaded / total) * 100))) : null;
    onProgress?.({ phase: 'download', percent });
  }
  const out = new Uint8Array(loaded);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

function canvasToBlob(canvas, type, quality) {
  return new Promise((resolve) => canvas.toBlob(resolve, type, quality));
}

async function runSegmentationInBrowser(blob, ort, session, inputSize = MODEL_INPUT_SIZE) {
  const bmp = await createImageBitmap(blob);
  try {
    // 1. Preprocess: resize to model input size and convert to normalized NCHW tensor.
    const preCanvas = Object.assign(document.createElement('canvas'), { width: inputSize, height: inputSize });
    const preCtx = preCanvas.getContext('2d', { willReadFrequently: true });
    if (!preCtx) throw new Error('Canvas 2D context unavailable');
    preCtx.imageSmoothingEnabled = true;
    preCtx.imageSmoothingQuality = 'high';
    preCtx.drawImage(bmp, 0, 0, inputSize, inputSize);
    const inputData = rgbaToU2NetTensor(preCtx.getImageData(0, 0, inputSize, inputSize).data, inputSize);

    // 2. Inference: run primary saliency output (d0 = outputNames[0]) on the WASM backend.
    const inputName = session.inputNames[0];
    const outputName = session.outputNames[0];
    const inputTensor = new ort.Tensor('float32', inputData, [1, 3, inputSize, inputSize]);
    const results = await session.run({ [inputName]: inputTensor }, [outputName]);
    const outTensor = results[outputName];
    let alpha;
    try {
      alpha = featherMask(normalizeMask(outTensor.data), inputSize, inputSize);
    } finally {
      outTensor?.dispose?.();
      inputTensor?.dispose?.();
    }

    // 3. Postprocess: upscale the feathered mask and apply it as the photo's alpha channel.
    const maskCanvas = Object.assign(document.createElement('canvas'), { width: inputSize, height: inputSize });
    const maskCtx = maskCanvas.getContext('2d');
    if (!maskCtx) throw new Error('Canvas 2D context unavailable');
    const maskImg = maskCtx.createImageData(inputSize, inputSize);
    for (let i = 0; i < alpha.length; i++) {
      const o = i * 4;
      maskImg.data[o] = 255;
      maskImg.data[o + 1] = 255;
      maskImg.data[o + 2] = 255;
      maskImg.data[o + 3] = alpha[i];
    }
    maskCtx.putImageData(maskImg, 0, 0);

    const { width, height } = fitDimensions(bmp.width, bmp.height, MAX_INPUT_SIDE);
    const outCanvas = Object.assign(document.createElement('canvas'), { width, height });
    const outCtx = outCanvas.getContext('2d');
    if (!outCtx) throw new Error('Canvas 2D context unavailable');
    outCtx.imageSmoothingEnabled = true;
    outCtx.imageSmoothingQuality = 'high';
    outCtx.drawImage(bmp, 0, 0, width, height);
    outCtx.globalCompositeOperation = 'destination-in';
    outCtx.drawImage(maskCanvas, 0, 0, width, height);
    const png = await canvasToBlob(outCanvas, 'image/png');
    if (!png) throw new Error('Could not encode cutout PNG');
    return png;
  } finally {
    bmp.close();
  }
}

// Composites an RGBA cutout over a solid background color. Uses PNG first so the solid
// background matches bg_color bit-for-bit (no seam when ring_deg=0), falling back to
// high-quality JPEG only if the PNG is large so multi-photo uploads stay well under maxBytes.
export async function compositeCutout(cutoutBlob, hexColor, { maxPngBytes = MAX_PNG_BYTES } = {}) {
  const color = normalizeHex(hexColor);
  const bmp = await createImageBitmap(cutoutBlob);
  try {
    const canvas = Object.assign(document.createElement('canvas'), { width: bmp.width, height: bmp.height });
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas 2D context unavailable');
    ctx.fillStyle = color;
    ctx.fillRect(0, 0, bmp.width, bmp.height);
    ctx.drawImage(bmp, 0, 0);
    const png = await canvasToBlob(canvas, 'image/png');
    if (png && png.size <= maxPngBytes) return png;
    const jpg = await canvasToBlob(canvas, 'image/jpeg', 0.94);
    if (jpg && (!png || jpg.size < png.size)) return jpg;
    if (png) return png;
    throw new Error('Could not encode composited photo');
  } finally {
    bmp.close();
  }
}

export function createBgRemover(deps = {}) {
  const {
    // Dynamic import keeps onnxruntime-web out of the initial page bundle until the user clicks.
    loadOrt = () => import('onnxruntime-web/wasm'),
    modelUrl = MODEL_URL,
    wasmPath = WASM_PATH,
    inputSize = MODEL_INPUT_SIZE,
    fetchModel = (url, onProgress) => fetchModelBytes(url, onProgress, env.fetch.bind(env)),
    segmentBlob = (blob, ort, session) => runSegmentationInBrowser(blob, ort, session, inputSize),
    compositeBlob = (cutout, hex) => compositeCutout(cutout, hex),
    env = globalThis,
  } = deps;

  let runtimePromise = null;
  const cutouts = new WeakMap();
  const pendingCutouts = new WeakMap();
  const composites = new WeakMap();

  async function getRuntime(onProgress) {
    if (!runtimePromise) {
      runtimePromise = (async () => {
        onProgress?.({ phase: 'download', percent: null });
        const [mod, modelBytes] = await Promise.all([
          loadOrt(),
          fetchModel(modelUrl, onProgress),
        ]);
        const ort = mod?.InferenceSession ? mod : mod?.default;
        if (!ort?.InferenceSession) throw new Error('ONNX Runtime module missing InferenceSession');
        if (ort.env?.wasm) {
          ort.env.wasm.numThreads = 1;
          ort.env.wasm.wasmPaths = { wasm: wasmPath };
        }
        onProgress?.({ phase: 'download', percent: null });
        const session = await ort.InferenceSession.create(modelBytes, { executionProviders: ['wasm'] });
        return { ort, session };
      })();
      runtimePromise.catch(() => { runtimePromise = null; });
    }
    return runtimePromise;
  }

  function getCachedCutout(originalBlob) {
    return originalBlob ? (cutouts.get(originalBlob) ?? null) : null;
  }

  function getCutout(originalBlob, { onProgress } = {}) {
    if (!isSupported(env)) {
      return Promise.reject(Object.assign(new Error('WebAssembly is not supported'), { code: 'bg_unsupported' }));
    }
    const cached = cutouts.get(originalBlob);
    if (cached) return Promise.resolve(cached);
    const inflight = pendingCutouts.get(originalBlob);
    if (inflight) return inflight;

    const job = (async () => {
      const { ort, session } = await getRuntime(onProgress);
      onProgress?.({ phase: 'process', percent: null });
      const rgba = await segmentBlob(originalBlob, ort, session);
      cutouts.set(originalBlob, rgba);
      return rgba;
    })();

    pendingCutouts.set(originalBlob, job);
    job.then(
      () => pendingCutouts.delete(originalBlob),
      () => pendingCutouts.delete(originalBlob),
    );
    return job;
  }

  async function composite(originalBlob, bgHex) {
    const cutout = cutouts.get(originalBlob) ?? await getCutout(originalBlob);
    const color = normalizeHex(bgHex);
    let byColor = composites.get(cutout);
    if (!byColor) {
      byColor = new Map();
      composites.set(cutout, byColor);
    }
    let cached = byColor.get(color);
    if (!cached) {
      cached = Promise.resolve().then(() => compositeBlob(cutout, color));
      byColor.set(color, cached);
      cached.catch(() => byColor.delete(color));
    }
    return cached;
  }

  return {
    getCachedCutout,
    getCutout,
    composite,
  };
}
