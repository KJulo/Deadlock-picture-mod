// Photos are shrunk in the browser before they are uploaded, so the backend decodes and the
// network carries no more pixels than the backend would keep anyway (backend/internal/photo:
// photos are cut to MaxSide = 4096 right after decoding, and over MaxPixels = 60 MP refused).

export const MAX_SIDE = 4096; // the backend's working resolution (photo.MaxSide)
export const MAX_PIXELS = 60_000_000; // the backend refuses larger photos (photo.MaxPixels)

// The size to draw a w×h photo at so its longest side is at most maxSide, or null to keep it.
export function fitSize(w, h, maxSide = MAX_SIDE) {
  if (!(w > 0 && h > 0)) return null;
  const longest = Math.max(w, h);
  if (longest <= maxSide) return null;
  const k = maxSide / longest;
  return { width: Math.max(1, Math.round(w * k)), height: Math.max(1, Math.round(h * k)) };
}

// maxSide and maxPixels come from GET /api/defaults (max_photo_side, max_photo_pixels).
// Prepares a photo for upload. Returns { blob } (the original, or a JPEG re-encode when it was
// larger than maxSide or maxBytes) or { error: 'bad_photo' | 'photo_too_large' }.
// `decode` and `encode` are injectable for tests; in the browser they are createImageBitmap and
// an OffscreenCanvas/canvas encode. The EXIF orientation is applied by createImageBitmap, so the
// re-encoded photo looks the same as the original does on the backend (which also reads EXIF).
export async function preparePhoto(blob, { maxSide = MAX_SIDE, maxPixels = MAX_PIXELS, maxBytes, decode = defaultDecode, encode = defaultEncode, quality = 0.9 } = {}) {
  if (!blob || (blob.type && !blob.type.startsWith('image/'))) return { error: 'bad_photo' };
  let bmp;
  try {
    bmp = await decode(blob);
  } catch {
    return { error: 'bad_photo' };
  }
  try {
    const { width: w, height: h } = bmp;
    // fit the side limit, and the pixel limit too should the server allow big sides but few pixels
    const pxScale = w * h > maxPixels ? Math.sqrt(maxPixels / (w * h)) : 1;
    const size = fitSize(w, h, Math.min(maxSide, Math.floor(Math.max(w, h) * pxScale)));
    const tooHeavy = maxBytes != null && blob.size > maxBytes;
    if (!size && !tooHeavy) return { blob };
    const target = size ?? { width: w, height: h };
    let out = await encode(bmp, target.width, target.height, quality);
    // still over the byte limit (a noisy 4096² photo): one more try, smaller and lighter
    if (out && maxBytes != null && out.size > maxBytes) {
      const k = Math.sqrt(maxBytes / out.size) * 0.9;
      out = await encode(bmp, Math.max(1, Math.round(target.width * k)), Math.max(1, Math.round(target.height * k)), 0.85);
    }
    if (!out) return tooHeavy || w * h > maxPixels ? { error: 'photo_too_large' } : { blob };
    if (maxBytes != null && out.size > maxBytes) return { error: 'photo_too_large' };
    return { blob: out };
  } finally {
    bmp?.close?.();
  }
}

function defaultDecode(blob) {
  return createImageBitmap(blob);
}

async function defaultEncode(bmp, width, height, quality) {
  if (typeof OffscreenCanvas !== 'undefined') {
    const canvas = new OffscreenCanvas(width, height);
    const ctx = canvas.getContext('2d');
    if (!ctx) return null;
    ctx.drawImage(bmp, 0, 0, width, height);
    return canvas.convertToBlob({ type: 'image/jpeg', quality });
  }
  const canvas = Object.assign(document.createElement('canvas'), { width, height });
  const ctx = canvas.getContext('2d');
  if (!ctx) return null;
  ctx.drawImage(bmp, 0, 0, width, height);
  return new Promise((ok) => canvas.toBlob(ok, 'image/jpeg', quality));
}
