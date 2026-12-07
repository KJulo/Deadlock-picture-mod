# Browser Segmentation Model

- **File:** `u2netp.onnx` (U²-Netp salient object segmentation, 320×320 input)
- **Original project & license:** [U-2-Net](https://github.com/xuebinqin/U-2-Net) by Xuebin Qin et al. — **Apache-2.0**
- **ONNX conversion source:** [danielgatis/rembg](https://github.com/danielgatis/rembg) (MIT) release asset:
  `https://github.com/danielgatis/rembg/releases/download/v0.0.0/u2netp.onnx`
- **Size:** 4,574,861 bytes (~4.4 MiB)
- **SHA-256:** `309c8469258dda742793dce0ebea8e6dd393174f89934733ecc8b14c76f4ddd8`

Verify locally:

```sh
echo "309c8469258dda742793dce0ebea8e6dd393174f89934733ecc8b14c76f4ddd8  u2netp.onnx" | sha256sum -c
```

## Runtime WASM

`onnxruntime-web` (MIT) loads its WASM runtime from `/ort/ort-wasm-simd-threaded.wasm` on our own origin.
That file is copied from `node_modules/onnxruntime-web/dist/` into `web/public/ort/` (gitignored) automatically by `pnpm predev` / `pnpm prebuild` (`scripts/copy-ort-wasm.mjs`).
