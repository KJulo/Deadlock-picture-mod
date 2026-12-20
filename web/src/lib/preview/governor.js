// Adaptive resolution for the 3D preview. The loop already runs at the display's refresh rate, so
// the only thing that lowers the framerate is a GPU that cannot finish a frame in time. When that
// happens we draw fewer pixels.
//
// Feed it every frame's timestamp; it returns the pixel ratio to switch to, or null for no change.
const SLOW_MS = 22;       // slower than ~45 fps
const WINDOW_MS = 1000;   // each decision looks at the median frame of about a second...
const MIN_FRAMES = 5;     // ...and at least this many frames
const SLOW_WINDOWS = 2;   // consecutive slow windows needed, so a brief hiccup changes nothing
const STEP = 0.75;
const MIN_RATIO = 0.75;

export function createGovernor(baseRatio) {
  let ratio = baseRatio, last = null, deltas = [], elapsed = 0, slow = 0, firstMs = 0;
  let settled = baseRatio <= MIN_RATIO;

  function clearWindow() { deltas = []; elapsed = 0; }

  return {
    // the loop was paused: the gap until the next frame is not a slow frame
    reset() { last = null; slow = 0; clearWindow(); },
    frame(timestamp) {
      if (settled) return null;
      if (last === null) { last = timestamp; return null; }
      const delta = timestamp - last;
      last = timestamp;
      deltas.push(delta);
      elapsed += delta;
      if (elapsed < WINDOW_MS || deltas.length < MIN_FRAMES) return null;
      const median = deltas.sort((a, b) => a - b)[deltas.length >> 1];
      clearWindow();

      if (median <= SLOW_MS) { slow = 0; return null; }
      if (++slow < SLOW_WINDOWS) return null;
      slow = 0;
      if (ratio === baseRatio) firstMs = median;
      if (ratio > MIN_RATIO) return (ratio = Math.max(MIN_RATIO, ratio * STEP));
      // Still slow at the lowest resolution. If that bought nothing, pixels are not the problem
      // (a 30 Hz screen, battery saver, a busy CPU): give the sharpness back.
      settled = true;
      return median > firstMs * 0.9 ? (ratio = baseRatio) : null;
    },
  };
}
