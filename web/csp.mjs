// Content-Security-Policy for the static site. Astro adds script-src and style-src (with hashes
// of its inline scripts and styles); these are the other directives. Shared with test/csp.test.js.
//
// - connect-src: the site itself (sample photos), the Go API (PUBLIC_API_BASE) and the Cloudflare
//   Web Analytics endpoint, nothing else.
// - img-src blob: the seal thumbnails, the preview textures and the download links are object URLs.
// - worker-src blob: three.js/WebGL needs no worker today; blob: keeps createImageBitmap paths safe.
// - frame-ancestors, X-Frame-Options and the other headers cannot be set by a <meta> tag: they
//   are in public/_headers (Cloudflare Pages / Netlify).

// Cloudflare Web Analytics: Pages injects its beacon script at deploy time (it is not in dist/).
// The script loads from one origin and reports to the other.
export const ANALYTICS_SCRIPT = 'https://static.cloudflareinsights.com';
export const ANALYTICS_REPORT = 'https://cloudflareinsights.com';

// Setting script-src resources replaces Astro's default 'self', so it is listed here too.
export const scriptResources = ["'self'", ANALYTICS_SCRIPT];

export function apiOrigin(base) {
  try {
    const u = new URL(base || 'http://localhost:8080');
    if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error('bad protocol');
    return u.origin;
  } catch {
    throw new Error(`PUBLIC_API_BASE must be an http(s) URL, got ${JSON.stringify(base)}`);
  }
}

export function cspDirectives(apiBase) {
  return [
    "default-src 'none'",
    `connect-src 'self' ${apiOrigin(apiBase)} ${ANALYTICS_REPORT}`,
    "img-src 'self' blob: data:",
    "font-src 'self'",
    "manifest-src 'self'",
    "worker-src 'self' blob:",
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'none'",
  ];
}
