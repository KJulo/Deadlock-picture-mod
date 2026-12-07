// Material finishes for the soul container: each preset sets the seals' (photo + ring) roughness,
// the background roughness and color_alpha (the colour texture's alpha, which the material packs
// as its "metal" channel: 1 = plain, lower = more metallic, 0 renders black in game).
//
// PROVISIONAL VALUES: picked by eye, still to be recalibrated against in-game screenshots.
// Change them here only; the Workshop and its tests read this table.
export const FINISHES = {
  glossy:   { roughness: 0.15, bgRoughness: 0.15, colorAlpha: 1.0 },
  satin:    { roughness: 0.45, bgRoughness: 0.45, colorAlpha: 1.0 },
  matte:    { roughness: 0.9,  bgRoughness: 0.9,  colorAlpha: 1.0 },
  metallic: { roughness: 0.3,  bgRoughness: 0.3,  colorAlpha: 0.5 },
};

export const FINISH_NAMES = /** @type {(keyof typeof FINISHES)[]} */ (Object.keys(FINISHES));

// The preset whose values match the sliders (within half a slider step), or 'custom'.
export function matchFinish(roughness, bgRoughness, colorAlpha, eps = 0.005) {
  const near = (a, b) => Math.abs(a - b) <= eps;
  for (const name of FINISH_NAMES) {
    const f = FINISHES[name];
    if (near(f.roughness, roughness) && near(f.bgRoughness, bgRoughness) && near(f.colorAlpha, colorAlpha)) return name;
  }
  return 'custom';
}
