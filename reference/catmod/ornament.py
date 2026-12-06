"""A Christmas bauble: the photo sphere plus a gold cap and hanging loop, as a .glb.

The sphere and its texture are the photo mod's own (catmod.mesh / catmod.photo, same UV
convention), so the photo, stickers and ring look exactly like `catmod_cli.py build`. The cap and
the loop map onto the texture's top rows, painted as a gold gradient: on the sphere those rows
sit right at the top pole, under the cap, where nothing else is visible. The result is built
like any custom model (catmod.custom), so it fits the container's per-LOD budgets.
"""
from __future__ import annotations

import io
import json
import struct

import numpy as np
from PIL import Image

from .mesh import uv_sphere
from .photo import PhotoParams, sphere_texture

GOLD_ROWS = 0.024  # texture rows (fraction of the height) reserved for the gold parts
SPHERE_R = 1.0


def _cylinder(radius, z0, z1, segments=64):
    """Side + top disk; v runs down the gold gradient with height (lit top, darker base)."""
    a = np.linspace(0, 2 * np.pi, segments + 1)
    ring = np.stack([np.cos(a) * radius, np.sin(a) * radius], 1)
    bot = np.column_stack([ring, np.full(len(a), z0)])
    top = np.column_stack([ring, np.full(len(a), z1)])
    pos = np.concatenate([bot, top, [[0, 0, z1]]])
    u = a / (2 * np.pi)
    v_bot, v_top = 0.85 * GOLD_ROWS, 0.15 * GOLD_ROWS
    uv = np.concatenate([np.column_stack([u, np.full(len(a), v_bot)]),
                         np.column_stack([u, np.full(len(a), v_top)]), [[0.5, 0.1 * GOLD_ROWS]]])
    n = len(a)
    i = np.arange(segments)
    side = np.concatenate([np.stack([i, i + 1, n + i], 1), np.stack([i + 1, n + i + 1, n + i], 1)])
    cap = np.stack([np.full(segments, 2 * n), n + i, n + i + 1], 1)
    return pos, uv, np.concatenate([side, cap])


def _torus(center, major, minor, nu=48, nv=16):
    """Loop standing in the XZ plane (axis +Y) above the cap."""
    u = np.linspace(0, 2 * np.pi, nu + 1)
    v = np.linspace(0, 2 * np.pi, nv + 1)
    U, V = np.meshgrid(u, v, indexing="ij")
    r = major + minor * np.cos(V)
    pos = np.stack([r * np.cos(U), minor * np.sin(V), r * np.sin(U)], -1).reshape(-1, 3) + center
    uv = np.stack([U / (2 * np.pi), (0.2 + 0.6 * (0.5 - 0.5 * np.cos(V))) * GOLD_ROWS], -1).reshape(-1, 2)
    i, j = np.meshgrid(np.arange(nu), np.arange(nv), indexing="ij")
    a = (i * (nv + 1) + j).ravel()
    b, c = a + nv + 1, a + 1
    d = b + 1
    return pos, uv, np.concatenate([np.stack([a, b, c], 1), np.stack([c, b, d], 1)])


def _outward(pos, tris, inside_point_fn):
    """Flip the triangles whose normal points towards the part's inside."""
    p = pos[tris]
    fn = np.cross(p[:, 1] - p[:, 0], p[:, 2] - p[:, 0])
    c = p.mean(1)
    flip = (fn * (c - inside_point_fn(c))).sum(1) < 0
    tris = tris.copy()
    tris[flip] = tris[flip][:, ::-1]
    return tris


def gold_band(rows: int, width: int) -> np.ndarray:
    """Vertical gold gradient with a highlight, `rows` x `width` x 3."""
    t = np.linspace(0, 1, rows)[:, None]
    dark, mid, light = np.array([120, 84, 22]), np.array([196, 150, 52]), np.array([250, 222, 130])
    col = np.where(t < 0.3, light + (mid - light) * (t / 0.3), mid + (dark - mid) * ((t - 0.3) / 0.7))
    return np.repeat(col[:, None, :], width, 1)


def ornament_parts(sphere_segments=(256, 128)):
    """(pos, uv, tris) of sphere + cap + loop, Source coordinates (Z up), sphere radius 1."""
    nu, nv = sphere_segments
    sp, suv, _, _, stris = uv_sphere(SPHERE_R, nu, nv)
    # the cap: a short collar sunk into the top of the sphere, a little wider at its rim
    cp, cuv, ctris = _cylinder(0.24, 0.93, 1.10)
    cp2, cuv2, ctris2 = _cylinder(0.27, 1.06, 1.12)  # rim
    lp, luv, ltris = _torus(np.array([0.0, 0.0, 1.21]), 0.10, 0.026)
    ctris = _outward(cp, ctris, lambda c: np.column_stack([np.zeros(len(c)), np.zeros(len(c)), np.minimum(c[:, 2], 1.0)]))
    ctris2 = _outward(cp2, ctris2, lambda c: np.column_stack([np.zeros(len(c)), np.zeros(len(c)), np.minimum(c[:, 2], 1.08)]))
    tube = lambda c: np.array([0.0, 0.0, 1.21]) + 0.10 * np.column_stack(  # noqa: E731
        [c[:, 0], np.zeros(len(c)), c[:, 2] - 1.21]) / np.maximum(
        np.linalg.norm(np.column_stack([c[:, 0], c[:, 2] - 1.21]), axis=1, keepdims=True), 1e-9)
    ltris = _outward(lp, ltris, tube)
    parts = [(sp, suv, stris), (cp, cuv, ctris), (cp2, cuv2, ctris2), (lp, luv, ltris)]
    pos, uv, tris, off = [], [], [], 0
    for p, u, t in parts:
        pos.append(p); uv.append(u); tris.append(t + off); off += len(p)
    return np.concatenate(pos), np.concatenate(uv), np.concatenate(tris).astype(np.uint32)


def ornament_texture(photo, params: PhotoParams, size: int = 2048) -> Image.Image:
    tex = np.asarray(sphere_texture(photo, params, size).convert("RGB")).copy()
    rows = max(int(round(GOLD_ROWS * size)), 4)
    tex[:rows] = gold_band(rows, size).astype(np.uint8)
    return Image.fromarray(tex, "RGB")


def write_glb(path, pos, uv, tris, texture: Image.Image):
    """Minimal binary glTF: one mesh, one base colour texture. Source (Z up) -> glTF (Y up)."""
    gpos = np.column_stack([pos[:, 0], pos[:, 2], -pos[:, 1]]).astype(np.float32)
    guv = uv.astype(np.float32)
    idx = tris.astype(np.uint32).ravel()
    png = io.BytesIO()
    texture.save(png, "PNG")
    chunks = [gpos.tobytes(), guv.tobytes(), idx.tobytes(), png.getvalue()]
    views, binary = [], b""
    for c in chunks:
        views.append({"buffer": 0, "byteOffset": len(binary), "byteLength": len(c)})
        binary += c + b"\0" * (-len(c) % 4)
    gltf = {
        "asset": {"version": "2.0", "generator": "catmod.ornament"},
        "scene": 0, "scenes": [{"nodes": [0]}], "nodes": [{"mesh": 0}],
        "meshes": [{"primitives": [{"attributes": {"POSITION": 0, "TEXCOORD_0": 1}, "indices": 2,
                                    "material": 0}]}],
        "materials": [{"pbrMetallicRoughness": {"baseColorTexture": {"index": 0}}}],
        "textures": [{"source": 0}], "images": [{"bufferView": 3, "mimeType": "image/png"}],
        "accessors": [
            {"bufferView": 0, "componentType": 5126, "count": len(gpos), "type": "VEC3",
             "min": gpos.min(0).tolist(), "max": gpos.max(0).tolist()},
            {"bufferView": 1, "componentType": 5126, "count": len(guv), "type": "VEC2"},
            {"bufferView": 2, "componentType": 5125, "count": len(idx), "type": "SCALAR"},
        ],
        "bufferViews": views, "buffers": [{"byteLength": len(binary)}],
    }
    js = json.dumps(gltf).encode()
    js += b" " * (-len(js) % 4)
    out = struct.pack("<4sII", b"glTF", 2, 12 + 8 + len(js) + 8 + len(binary))
    out += struct.pack("<I4s", len(js), b"JSON") + js + struct.pack("<I4s", len(binary), b"BIN\0") + binary
    with open(path, "wb") as f:
        f.write(out)


def build_ornament_glb(photo, path, params: PhotoParams | None = None, size: int = 2048):
    params = params or PhotoParams(layout="twice", sticker_deg=62, ring_deg=4,
                                   ring_color=(212, 175, 55), bg_color=(150, 16, 28))
    pos, uv, tris = ornament_parts()
    write_glb(path, pos, uv, tris, ornament_texture(photo, params, size))
    return path
