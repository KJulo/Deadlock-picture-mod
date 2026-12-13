// Client-side pacing for the API's expensive endpoints (POST /api/texture, /api/build), so that
// moving a slider or dragging a seal never sends more than the backend's per-IP rate limit allows
// (backend/internal/api/middleware.go: a token bucket, 60 texture requests a minute by default),
// and a 429 or 503 is answered by waiting the Retry-After it carries instead of retrying at once.

// Retry-After is either delay-seconds or an HTTP date. Returns whole seconds (1..maxSeconds), or
// null when the header is missing or unreadable.
export function parseRetryAfter(value, now = Date.now(), maxSeconds = 300) {
  if (value == null || value === '') return null;
  const text = String(value).trim();
  let seconds;
  if (/^\d+$/.test(text)) seconds = Number(text);
  else if (/[a-z]/i.test(text)) { // an HTTP date always names a day and a month
    const at = Date.parse(text);
    if (Number.isNaN(at)) return null;
    seconds = Math.ceil((at - now) / 1000);
  } else return null;
  return Math.min(maxSeconds, Math.max(1, seconds));
}

// A token bucket mirroring the backend's: `rate` requests a second on average, `burst` at once,
// plus a minimum gap between two starts and a hard stop until a Retry-After has passed.
// wait(cost) says how many ms to hold off; take(cost) spends the tokens when the request starts.
// rate 0 (or less) means no rate limit: only the minimum gap and a Retry-After block apply.
export function createPacer({ rate = 1, burst = 8, minGapMs = 250, now = () => Date.now() } = {}) {
  const unlimited = !(rate > 0);
  let tokens = burst;
  let last = now();
  let lastStart = -Infinity;
  let blockedUntil = 0;
  let failures = 0;
  const refill = () => {
    const t = now();
    if (unlimited) return t;
    tokens = Math.min(burst, tokens + ((t - last) / 1000) * rate);
    last = t;
    return t;
  };
  return {
    wait(cost = 1) {
      const t = refill();
      const need = unlimited ? 0 : Math.min(cost, burst) - tokens;
      return Math.max(0, blockedUntil - t, lastStart + minGapMs - t, need > 0 ? Math.ceil((need / rate) * 1000) : 0);
    },
    take(cost = 1) {
      lastStart = refill();
      if (!unlimited) tokens -= Math.min(cost, burst);
    },
    blocked() { return Math.max(0, blockedUntil - now()); },
    // The server said no (429 rate_limited or 503 busy). Back off for Retry-After, doubling with
    // each refusal in a row (1, 2, 4… s, at most 60 s) when the server's own delay is shorter.
    // Returns the delay in ms, or null once `maxRetries` refusals in a row have happened: then the
    // caller stops retrying by itself and waits for the user's next change.
    refused(retryAfterSeconds, maxRetries = 3) {
      failures++;
      const backoff = Math.min(60, 2 ** (failures - 1));
      const delay = Math.max(retryAfterSeconds ?? 0, backoff) * 1000;
      blockedUntil = Math.max(blockedUntil, now() + delay);
      tokens = 0;
      return failures > maxRetries ? null : delay;
    },
    ok() { failures = 0; },
  };
}

// Whether an API error means "slow down" (and carries a delay worth waiting for).
export const isThrottled = (e) => e?.status === 429 || e?.status === 503 || e?.code === 'rate_limited' || e?.code === 'busy';
