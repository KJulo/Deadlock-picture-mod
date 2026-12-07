// Client-side photo background removal (runs locally in the browser via WebAssembly/ONNX;
// user photos never leave the device for this step).
//
// Why we composite over bg_color in the browser before uploading to the API:
// backend/internal/photo/load.go decodes PNGs into 8-bit RGB (`toRGB`) and drops the alpha
// channel without compositing (like Pillow's convert("RGB")), so sending a transparent PNG
// would turn transparent pixels black or expose garbage RGB behind alpha=0. Compositing the
// cached RGBA cutout onto the active bg_color on a canvas keeps the backend untouched,
// lets bg_color changes re-composite instantaneously without re-running the model, and keeps
// toggling back to the original photo instant and lossless.

export const MAX_INPUT_SIDE = 2048;
export const MAX_PNG_BYTES = 2 << 20;
export const DEFAULT_MODEL = 'isnet_quint8';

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

// Maps @imgly/background-removal progress callbacks (`fetch:*` vs `compute:*`) to UI phases.
export function parseProgress(key, current, total) {
  const phase = typeof key === 'string' && key.startsWith('fetch:') ? 'download' : 'process';
  const percent =
    typeof total === 'number' && total > 0 && typeof current === 'number' && Number.isFinite(current)
      ? Math.min(100, Math.max(0, Math.round((current / total) * 100)))
      : null;
  return { phase, percent };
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

function canvasToBlob(canvas, type, quality) {
  return new Promise((resolve) => canvas.toBlob(resolve, type, quality));
}

async function shrinkInput(blob, maxSide = MAX_INPUT_SIDE) {
  if (typeof createImageBitmap !== 'function' || typeof document === 'undefined') return blob;
  let bmp = null;
  try {
    bmp = await createImageBitmap(blob);
    const { width, height, scaled } = fitDimensions(bmp.width, bmp.height, maxSide);
    if (!scaled) return blob;
    const canvas = Object.assign(document.createElement('canvas'), { width, height });
    const ctx = canvas.getContext('2d');
    if (!ctx) return blob;
    ctx.drawImage(bmp, 0, 0, width, height);
    return (await canvasToBlob(canvas, 'image/png')) ?? blob;
  } catch {
    return blob;
  } finally {
    bmp?.close();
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
    // Dynamic import keeps @imgly/background-removal and onnxruntime-web out of the initial bundle.
    loadLibrary = () => import('@imgly/background-removal'),
    prepareInput = (blob) => shrinkInput(blob, MAX_INPUT_SIDE),
    compositeBlob = (cutout, hex) => compositeCutout(cutout, hex),
    model = DEFAULT_MODEL,
    env = globalThis,
  } = deps;

  let libPromise = null;
  const cutouts = new WeakMap();
  const pendingCutouts = new WeakMap();
  const composites = new WeakMap();

  async function getRemoveFn() {
    if (!libPromise) {
      libPromise = Promise.resolve().then(() => loadLibrary()).then((mod) => {
        const fn = mod?.removeBackground ?? mod?.default;
        if (typeof fn !== 'function') throw new Error('Background removal module missing removeBackground');
        return fn;
      });
      libPromise.catch(() => { libPromise = null; });
    }
    return libPromise;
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
      onProgress?.({ phase: 'download', percent: null });
      const removeBackground = await getRemoveFn();
      const input = await prepareInput(originalBlob);
      const rgba = await removeBackground(input, {
        model,
        output: { format: 'image/png' },
        progress: (key, current, total) => onProgress?.(parseProgress(key, current, total)),
      });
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
