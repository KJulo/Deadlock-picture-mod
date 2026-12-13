// The backend's limits, as GET /api/defaults reports them (backend/internal/api: defaults).
// Older deployments do not send them yet: each missing or unreadable field falls back to the
// value the backend has used so far.
export const FALLBACK_LIMITS = Object.freeze({
  maxUploadBytes: 15 << 20, // total for all photos of one request
  maxPhotos: 6,
  maxPhotoPixels: 60_000_000,
  maxPhotoSide: 4096,
  textureRpm: 60, // POST /api/texture per IP per minute (0 = unlimited)
  buildRpm: 10, // POST /api/build
  meshRpm: 240, // GET /api/mesh
});

const positive = (v, fallback) => (Number.isFinite(v) && v > 0 ? v : fallback);
// a rate limit may be 0 (unlimited), never negative
const rpm = (v, fallback) => (Number.isFinite(v) && v >= 0 ? v : fallback);

export function limitsFromDefaults(d) {
  const f = FALLBACK_LIMITS;
  const o = d && typeof d === 'object' ? d : {};
  return {
    maxUploadBytes: positive(o.max_upload_bytes, f.maxUploadBytes),
    maxPhotos: Math.floor(positive(o.max_photos, f.maxPhotos)),
    maxPhotoPixels: positive(o.max_photo_pixels, f.maxPhotoPixels),
    maxPhotoSide: Math.floor(positive(o.max_photo_side, f.maxPhotoSide)),
    textureRpm: rpm(o.rate_limit_rpm, f.textureRpm),
    buildRpm: rpm(o.build_rate_limit_rpm, f.buildRpm),
    meshRpm: rpm(o.mesh_rate_limit_rpm, f.meshRpm),
  };
}

// Pacer settings for a per-minute limit. The server's bucket holds a full minute (burst = rpm);
// the client keeps a smaller burst of its own so a flurry of clicks is spread out anyway.
// rpm 0 means the server does not limit: only the minimum gap and Retry-After remain.
export function pacerOptions(perMinute, { maxBurst = 8, minGapMs = 250 } = {}) {
  if (!(perMinute > 0)) return { rate: 0, burst: 0, minGapMs };
  return { rate: perMinute / 60, burst: Math.max(1, Math.min(maxBurst, perMinute)), minGapMs };
}
