// Copies onnxruntime-web's WASM binary into public/ort/ so it is served from our own origin
// (no third-party CDN) in both `pnpm dev` and `pnpm build` without committing a 15 MB npm binary.
import { copyFileSync, mkdirSync, statSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const srcDir = resolve(root, 'node_modules/onnxruntime-web/dist');
const dstDir = resolve(root, 'public/ort');
const files = ['ort-wasm-simd-threaded.wasm'];

mkdirSync(dstDir, { recursive: true });
for (const name of files) {
  const src = resolve(srcDir, name);
  const dst = resolve(dstDir, name);
  const srcStat = statSync(src);
  let same = false;
  try {
    const dstStat = statSync(dst);
    same = dstStat.size === srcStat.size && dstStat.mtimeMs >= srcStat.mtimeMs;
  } catch { /* destination does not exist yet */ }
  if (!same) copyFileSync(src, dst);
}
