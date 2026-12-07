// Median cut over RGBA pixels. The caller downsamples the image before passing it in.
export function extractPalette(data, width, height, count = 5) {
  const pixels = [], centre = [];
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) {
    const i = (y * width + x) * 4;
    if (data[i + 3] < 128) continue;
    const color = [data[i], data[i + 1], data[i + 2]];
    pixels.push(color);
    if (x >= width * 0.25 && x < width * 0.75 && y >= height * 0.25 && y < height * 0.75) centre.push(color);
  }
  if (!pixels.length) return { colors: [], centre: null };
  const average = (box) => [0, 1, 2].map(c => Math.round(box.reduce((sum, p) => sum + p[c], 0) / box.length));
  const boxes = [pixels];
  while (boxes.length < count) {
    let best = -1, channel = 0, score = 0;
    boxes.forEach((box, i) => {
      for (let c = 0; c < 3; c++) {
        const values = box.map(p => p[c]);
        const range = Math.max(...values) - Math.min(...values);
        if (box.length > 1 && range * box.length > score) { best = i; channel = c; score = range * box.length; }
      }
    });
    if (best < 0) break;
    const box = boxes.splice(best, 1)[0].sort((a, b) => a[channel] - b[channel]);
    const middle = Math.floor(box.length / 2);
    boxes.push(box.slice(0, middle), box.slice(middle));
  }
  const toHex = (rgb) => '#' + rgb.map(v => v.toString(16).padStart(2, '0')).join('');
  return { colors: [...new Set(boxes.sort((a, b) => b.length - a.length).map(box => toHex(average(box))))], centre: toHex(average(centre.length ? centre : pixels)) };
}

export function luminance(hex) {
  const rgb = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * rgb[0] + 0.7152 * rgb[1] + 0.0722 * rgb[2];
}

export function contrast(a, b) {
  const values = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (values[0] + 0.05) / (values[1] + 0.05);
}

export function autoColors(palette) {
  if (!palette.colors.length || !palette.centre) return null;
  const background = palette.colors.reduce((best, color) => contrast(color, palette.centre) > contrast(best, palette.centre) ? color : best);
  const ring = contrast(background, '#ffffff') >= contrast(background, '#000000') ? '#ffffff' : '#000000';
  return { background, ring };
}
