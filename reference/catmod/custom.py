"""Custom 3D model (a .glb, e.g. from an image-to-3D generator) as the soul container.

The compiled model keeps its per-LOD vertex/index counts (see catmod.vmdl), so the custom mesh is
simplified with meshoptimizer until each LOD fits its budget, then padded like the sphere. The
model's own UVs are kept and its base colour texture becomes the container's colour texture.

Coordinates: glTF is Y up, Source is Z up -> (x, y, z) -> (x, -z, y), a rotation, so the winding
(counter-clockwise = outward in both) is preserved. The model is centred on its bounding box and
scaled to fit the original container's bounds.
"""
from __future__ import annotations

import io
import json
import struct
from dataclasses import dataclass
from pathlib import Path

import meshoptimizer as mo
import numpy as np
from PIL import Image

from . import templates, vtex
from .mesh import VERTEX_SIZE, encode_uv, pack_tangent_frame
from .resource import Resource
from .vmdl import _encode_indices, _encode_vertices, lod_uv_encoding

# half-extent of the largest axis; the original cage fits in +-6.34 (see docs/lessons/11-formas.md)
FIT_EXTENT = 6.3

_COMPONENTS = {5120: np.int8, 5121: np.uint8, 5122: np.int16, 5123: np.uint16, 5125: np.uint32,
               5126: np.float32}
_WIDTH = {"SCALAR": 1, "VEC2": 2, "VEC3": 3, "VEC4": 4}


@dataclass
class Model:
    pos: np.ndarray        # (n, 3) float64, Source coordinates
    normal: np.ndarray     # (n, 3)
    uv: np.ndarray         # (n, 2), v = 0 at the top of the texture (glTF and Source agree)
    tris: np.ndarray       # (m, 3) uint32
    texture: Image.Image   # base colour
    shape: "list[Model] | None" = None  # optional cleaner surfaces to simplify (texture still from this one)


def load_glb(path) -> Model:
    """First mesh primitive of a binary glTF (no node transforms: generators export identity)."""
    data = Path(path).read_bytes()
    magic, version, _ = struct.unpack_from("<4sII", data, 0)
    if magic != b"glTF" or version != 2:
        raise ValueError("not a binary glTF 2.0 file")
    jlen, jtype = struct.unpack_from("<I4s", data, 12)
    gltf = json.loads(data[20:20 + jlen])
    blen, btype = struct.unpack_from("<I4s", data, 20 + jlen)
    if jtype != b"JSON" or btype != b"BIN\0":
        raise ValueError("unexpected glb chunk layout")
    binary = data[28 + jlen:28 + jlen + blen]

    def view(i: int) -> bytes:
        bv = gltf["bufferViews"][i]
        off = bv.get("byteOffset", 0)
        return binary[off:off + bv["byteLength"]]

    def accessor(i: int) -> np.ndarray:
        acc = gltf["accessors"][i]
        dt, width = np.dtype(_COMPONENTS[acc["componentType"]]), _WIDTH[acc["type"]]
        bv = gltf["bufferViews"][acc["bufferView"]]
        stride = bv.get("byteStride") or dt.itemsize * width
        raw = np.frombuffer(view(acc["bufferView"]), np.uint8)[acc.get("byteOffset", 0):]
        rows = np.lib.stride_tricks.as_strided(raw, (acc["count"], dt.itemsize * width), (stride, 1))
        return rows.copy().view(dt).reshape(acc["count"], width)

    if len(gltf["meshes"]) != 1 or len(gltf["meshes"][0]["primitives"]) != 1:
        raise ValueError("expected a single mesh with a single primitive")
    prim = gltf["meshes"][0]["primitives"][0]
    attr = prim["attributes"]
    pos = accessor(attr["POSITION"]).astype(float)
    uv = accessor(attr["TEXCOORD_0"]).astype(float)
    tris = accessor(prim["indices"]).astype(np.uint32).reshape(-1, 3)

    material = gltf["materials"][prim["material"]]
    tex_index = material["pbrMetallicRoughness"]["baseColorTexture"]["index"]
    image = gltf["images"][gltf["textures"][tex_index]["source"]]
    texture = Image.open(io.BytesIO(view(image["bufferView"]))).convert("RGB")

    to_source = np.array([[1, 0, 0], [0, 0, -1], [0, 1, 0]], float)  # Y up -> Z up
    pos = pos @ to_source.T
    if "NORMAL" in attr:
        normal = accessor(attr["NORMAL"]).astype(float) @ to_source.T
    else:
        normal = vertex_normals(pos, tris)
    return Model(pos, normal, uv, tris, texture)


def weld(m: Model) -> Model:
    """Merge vertices with the same position and UV (generators often emit one per corner).

    Unwelded corners look like open borders to the simplifier, which then cannot collapse them.
    Normals are averaged over the merged corners.
    """
    key = np.round(np.concatenate([m.pos / np.abs(m.pos).max(), m.uv], 1) * 2 ** 20).astype(np.int64)
    _, first, inverse = np.unique(key, axis=0, return_index=True, return_inverse=True)
    inverse = inverse.ravel()
    normal = np.zeros((len(first), 3))
    np.add.at(normal, inverse, m.normal)
    normal /= np.maximum(np.linalg.norm(normal, axis=1, keepdims=True), 1e-12)
    tris = inverse[m.tris].astype(np.uint32)
    tris = tris[(tris[:, 0] != tris[:, 1]) & (tris[:, 1] != tris[:, 2]) & (tris[:, 0] != tris[:, 2])]
    return Model(m.pos[first], normal, m.uv[first], tris, m.texture)


def fit(pos: np.ndarray, extent: float = FIT_EXTENT) -> np.ndarray:
    """Centre on the bounding box and scale the largest half-axis to `extent`."""
    lo, hi = pos.min(0), pos.max(0)
    return (pos - (lo + hi) / 2) * (2 * extent / (hi - lo).max())


def vertex_normals(pos: np.ndarray, tris: np.ndarray) -> np.ndarray:
    fn = np.cross(pos[tris[:, 1]] - pos[tris[:, 0]], pos[tris[:, 2]] - pos[tris[:, 0]])
    n = np.zeros_like(pos)
    for k in range(3):
        np.add.at(n, tris[:, k], fn)  # area weighted
    length = np.linalg.norm(n, axis=1, keepdims=True)
    return np.where(length > 0, n / np.maximum(length, 1e-12), [0.0, 0.0, 1.0])


def smooth_normals(pos: np.ndarray, tris: np.ndarray) -> np.ndarray:
    """Vertex normals averaged across UV seams (split vertices at the same position), so the
    seams of the atlas do not show up as shading creases."""
    key = np.round(pos / np.abs(pos).max() * 2 ** 20).astype(np.int64)
    _, first, inverse = np.unique(key, axis=0, return_index=True, return_inverse=True)
    inverse = inverse.ravel()
    return vertex_normals(pos[first], inverse[tris])[inverse]


def vertex_tangents(pos, normal, uv, tris):
    """Per-vertex tangent (dP/du) and bitangent sign, accumulated over the faces (Lengyel)."""
    p0, p1, p2 = pos[tris[:, 0]], pos[tris[:, 1]], pos[tris[:, 2]]
    w0, w1, w2 = uv[tris[:, 0]], uv[tris[:, 1]], uv[tris[:, 2]]
    e1, e2 = p1 - p0, p2 - p0
    d1, d2 = w1 - w0, w2 - w0
    det = d1[:, 0] * d2[:, 1] - d2[:, 0] * d1[:, 1]
    r = np.where(np.abs(det) > 1e-12, 1 / np.where(det == 0, 1, det), 0)[:, None]
    sdir = (e1 * d2[:, 1:2] - e2 * d1[:, 1:2]) * r
    tdir = (e2 * d1[:, 0:1] - e1 * d2[:, 0:1]) * r
    t = np.zeros_like(pos)
    b = np.zeros_like(pos)
    for k in range(3):
        np.add.at(t, tris[:, k], sdir)
        np.add.at(b, tris[:, k], tdir)
    t -= (t * normal).sum(1, keepdims=True) * normal
    bad = np.linalg.norm(t, axis=1) < 1e-9
    if bad.any():  # no UV gradient: any vector perpendicular to the normal
        helper = np.where(np.abs(normal[bad, 2:3]) < 0.9, [[0.0, 0.0, 1.0]], [[1.0, 0.0, 0.0]])
        t[bad] = np.cross(helper, normal[bad])
    t /= np.linalg.norm(t, axis=1, keepdims=True)
    sign = np.where((np.cross(normal, t) * b).sum(1) < 0, -1.0, 1.0)
    return t, sign


def _simplify_with_attributes(indices, pos32, attrs, weights, target_index_count: int) -> np.ndarray:
    """meshopt_simplifyWithAttributes via ctypes.

    The python binding (0.2.30a0) never declares argtypes for this function, so its own wrapper
    fails converting the float target_error; declare them here and call the C function directly.
    """
    import ctypes as c
    from meshoptimizer._loader import lib

    fn = lib.meshopt_simplifyWithAttributes
    P = c.POINTER
    fn.argtypes = [P(c.c_uint), P(c.c_uint), c.c_size_t, P(c.c_float), c.c_size_t, c.c_size_t,
                   P(c.c_float), c.c_size_t, P(c.c_float), c.c_size_t, P(c.c_ubyte), c.c_size_t,
                   c.c_float, c.c_uint, P(c.c_float)]
    fn.restype = c.c_size_t
    out = np.zeros(len(indices), np.uint32)
    n = fn(out.ctypes.data_as(P(c.c_uint)), indices.ctypes.data_as(P(c.c_uint)), len(indices),
           pos32.ctypes.data_as(P(c.c_float)), len(pos32), 12,
           attrs.ctypes.data_as(P(c.c_float)), attrs.shape[1] * 4,
           weights.ctypes.data_as(P(c.c_float)), len(weights), None,
           target_index_count, 1.0, 0, None)  # error 1.0 = "reach the target count"
    return out[:n]


def simplify_lod(model: Model, max_vertices: int, max_triangles: int):
    """Simplify to fit both budgets; returns compacted (pos, normal, uv, tris).

    meshopt keeps UV seams (split vertices), so after compaction the vertex count can exceed
    the target; the triangle target is lowered until the vertex budget fits too.
    """
    pos32 = np.ascontiguousarray(model.pos, np.float32)
    attrs = np.ascontiguousarray(np.concatenate([model.normal, model.uv], 1), np.float32)
    weights = np.array([0.5, 0.5, 0.5, 1.0, 1.0], np.float32)
    indices = model.tris.ravel().astype(np.uint32)
    target = min(max_triangles, len(model.tris)) * 3
    for _ in range(40):
        tris = _simplify_with_attributes(indices, pos32, attrs, weights, target).reshape(-1, 3)
        used, inverse = np.unique(tris, return_inverse=True)
        if len(tris) <= max_triangles and len(used) <= max_vertices:
            tris = inverse.reshape(-1, 3).astype(np.uint32)
            return model.pos[used], model.normal[used], model.uv[used], tris
        scale = min(max_triangles / max(len(tris), 1), max_vertices / max(len(used), 1))
        target = max(3, int(target * min(scale, 0.98)) // 3 * 3)
    raise ValueError(f"could not fit {max_vertices} vertices / {max_triangles} triangles")


# ---------------------------------------------------------------------------------------------
# Re-UV + bake. Generator UV atlases are split into hundreds of islands; every island border is
# a seam the simplifier must keep, so such meshes cannot get anywhere near the game's budgets
# (~1000 triangles for LOD3). Instead: simplify the bare surface, unwrap it again with xatlas
# and bake the original colour onto the new atlas by closest-point lookup on the full mesh.

def _closest_on_triangles(p, a, b, c):
    """Closest point to p on triangles abc (all (n, 3)); returns barycentrics (n, 3)."""
    ab, ac, ap = b - a, c - a, p - a
    d1, d2 = (ab * ap).sum(1), (ac * ap).sum(1)
    bp = p - b
    d3, d4 = (ab * bp).sum(1), (ac * bp).sum(1)
    cp = p - c
    d5, d6 = (ab * cp).sum(1), (ac * cp).sum(1)
    va, vb, vc = d3 * d6 - d5 * d4, d5 * d2 - d1 * d6, d1 * d4 - d3 * d2
    with np.errstate(divide="ignore", invalid="ignore"):
        denom = va + vb + vc
        v_in, w_in = vb / denom, vc / denom
        v_ab = d1 / (d1 - d3)
        w_ac = d2 / (d2 - d6)
        w_bc = (d4 - d3) / ((d4 - d3) + (d5 - d6))
    bary = np.stack([1 - v_in - w_in, v_in, w_in], 1)
    cases = [  # Ericson, Real-Time Collision Detection 5.1.5; later cases take priority
        ((vc <= 0) & (d1 >= 0) & (d3 <= 0), np.stack([1 - v_ab, v_ab, 0 * v_ab], 1)),
        ((vb <= 0) & (d2 >= 0) & (d6 <= 0), np.stack([1 - w_ac, 0 * w_ac, w_ac], 1)),
        ((va <= 0) & (d4 - d3 >= 0) & (d5 - d6 >= 0), np.stack([0 * w_bc, 1 - w_bc, w_bc], 1)),
        ((d6 >= 0) & (d5 <= d6), np.tile([0.0, 0.0, 1.0], (len(p), 1))),
        ((d3 >= 0) & (d4 <= d3), np.tile([0.0, 1.0, 0.0], (len(p), 1))),
        ((d1 <= 0) & (d2 <= 0), np.tile([1.0, 0.0, 0.0], (len(p), 1))),
    ]
    for mask, value in cases:
        bary = np.where(mask[:, None], value, bary)
    return np.nan_to_num(bary, nan=1 / 3)


def _rasterize(uv: np.ndarray, tris: np.ndarray, size: int):
    """Texels covered by each atlas triangle: (texel y, texel x, triangle, barycentrics)."""
    ys, xs, ids, bs = [], [], [], []
    px = uv * size - 0.5  # texel centres sit at integer coordinates
    for t, (i, j, k) in enumerate(tris):
        a, b, c = px[i], px[j], px[k]
        lo = np.floor(np.minimum(np.minimum(a, b), c)).astype(int)
        hi = np.ceil(np.maximum(np.maximum(a, b), c)).astype(int)
        lo, hi = np.clip(lo, 0, size - 1), np.clip(hi, 0, size - 1)
        gy, gx = np.mgrid[lo[1]:hi[1] + 1, lo[0]:hi[0] + 1]
        q = np.stack([gx.ravel(), gy.ravel()], 1).astype(float)
        m = np.array([b - a, c - a]).T
        det = np.linalg.det(m)
        if abs(det) < 1e-12:
            continue
        vw = np.linalg.solve(m, (q - a).T).T
        bary = np.column_stack([1 - vw.sum(1), vw])
        inside = (bary >= -1e-4).all(1)
        ys.append(gy.ravel()[inside]); xs.append(gx.ravel()[inside])
        ids.append(np.full(inside.sum(), t)); bs.append(bary[inside])
    return np.concatenate(ys), np.concatenate(xs), np.concatenate(ids), np.concatenate(bs)


def bake(high: Model, low_pos, low_uv, low_tris, size: int = 2048, nearest: bool = True) -> Image.Image:
    """Colour of the closest point on `high` for every texel of the low mesh's atlas.

    Candidates facing away from the low surface (dot of face normals < 0.3) only win when no
    candidate faces the same way: generated meshes can carry hidden inner shells (a coat's
    lining under the fur) whose colour would otherwise stain the visible surface."""
    from scipy import ndimage
    from scipy.spatial import cKDTree

    ty, tx, tid, bary = _rasterize(low_uv, low_tris, size)
    corners = low_pos[low_tris[tid]]                              # (n, 3, 3)
    p = (corners * bary[:, :, None]).sum(1)
    ln = np.cross(corners[:, 1] - corners[:, 0], corners[:, 2] - corners[:, 0])
    ln /= np.maximum(np.linalg.norm(ln, axis=1, keepdims=True), 1e-12)
    h = high.pos[high.tris]                                       # (m, 3, 3)
    hn = np.cross(h[:, 1] - h[:, 0], h[:, 2] - h[:, 0])
    hn /= np.maximum(np.linalg.norm(hn, axis=1, keepdims=True), 1e-12)
    tree = cKDTree(h.mean(1))
    k = 24
    penalty = 1e6 * np.ptp(high.pos, axis=0).max() ** 2
    best_d = np.full(len(p), np.inf)
    best_uv = np.zeros((len(p), 2))
    _, cand = tree.query(p, k=k)
    huv = high.uv[high.tris]
    for j in range(k):
        f = cand[:, j]
        bc = _closest_on_triangles(p, h[f, 0], h[f, 1], h[f, 2])
        q = (h[f] * bc[:, :, None]).sum(1)
        d = ((q - p) ** 2).sum(1) + penalty * ((hn[f] * ln).sum(1) < 0.3)
        better = d < best_d
        best_d[better] = d[better]
        best_uv[better] = (huv[f] * bc[:, :, None]).sum(1)[better]

    src = np.asarray(high.texture.convert("RGB"), np.float64)
    sh, sw = src.shape[:2]
    x = np.clip(best_uv[:, 0] * sw - 0.5, 0, sw - 1)
    y = np.clip(best_uv[:, 1] * sh - 0.5, 0, sh - 1)
    x0, y0 = np.floor(x).astype(int), np.floor(y).astype(int)
    x1, y1 = np.minimum(x0 + 1, sw - 1), np.minimum(y0 + 1, sh - 1)
    fx, fy = (x - x0)[:, None], (y - y0)[:, None]
    color = (src[y0, x0] * (1 - fx) * (1 - fy) + src[y0, x1] * fx * (1 - fy)
             + src[y1, x0] * (1 - fx) * fy + src[y1, x1] * fx * fy)
    if nearest:  # atlases of many tiny charts with no gutter: bilinear mixes in the neighbours
        color = src[np.clip(np.rint(y).astype(int), 0, sh - 1), np.clip(np.rint(x).astype(int), 0, sw - 1)]

    out = np.zeros((size, size, 3))
    filled = np.zeros((size, size), bool)
    out[ty, tx] = color
    filled[ty, tx] = True
    # dilate into the gutters so mip-mapping and bilinear filtering never pick up black
    _, (iy, ix) = ndimage.distance_transform_edt(~filled, return_indices=True)
    out = out[iy, ix]
    return Image.fromarray(np.clip(np.rint(out), 0, 255).astype(np.uint8), "RGB")


def unwrap(pos, tris, size: int = 2048, padding: int = 4):
    """xatlas atlas for a mesh; returns (pos, uv, tris) with seam vertices split."""
    import xatlas

    atlas = xatlas.Atlas()
    atlas.add_mesh(np.ascontiguousarray(pos, np.float32), np.ascontiguousarray(tris, np.uint32))
    pack = xatlas.PackOptions()
    pack.resolution = size
    pack.padding = padding
    pack.bilinear = True
    atlas.generate(xatlas.ChartOptions(), pack)
    vmap, new_tris, uv = atlas[0]
    return pos[vmap], uv.astype(float), new_tris.astype(np.uint32)


def remesh(high: Model, max_vertices: int, max_triangles: int, size: int = 2048) -> Model:
    """Simplified surface (positions only), new atlas, colour baked from `high`.

    The surface simplified is `high.shape` when given (e.g. the generator's own decimated mesh,
    for generators whose full mesh has overlapping shells that defeat the simplifier); the colour
    is always baked from `high` by closest point."""
    src = high
    if high.shape:  # the smallest given surface with (nearly) enough triangles for the budget
        fit = [s for s in sorted(high.shape, key=lambda s: len(s.tris)) if len(s.tris) >= 0.8 * max_triangles]
        src = fit[0] if fit else max(high.shape, key=lambda s: len(s.tris))
    key = np.round(src.pos / np.abs(src.pos).max() * 2 ** 20).astype(np.int64)
    _, first, inverse = np.unique(key, axis=0, return_index=True, return_inverse=True)
    pos = src.pos[first]
    tris = inverse.ravel()[src.tris].astype(np.uint32)
    tris = tris[(tris[:, 0] != tris[:, 1]) & (tris[:, 1] != tris[:, 2]) & (tris[:, 0] != tris[:, 2])]
    shape = Model(pos, vertex_normals(pos, tris), np.zeros((len(pos), 2)), tris, high.texture)
    target = max_triangles
    for _ in range(20):
        p, _, _, t = simplify_lod(shape, len(pos), target)
        p, uv, t = unwrap(p, t, size)
        if len(p) <= max_vertices:
            break
        target = int(target * 0.95)
    else:
        raise ValueError("unwrapped mesh does not fit the vertex budget")
    texture = bake(high, p, uv, t, size)
    return Model(p, vertex_normals(p, t), uv, t, texture)


def lod_buffers(model: Model, vertex_count: int, index_count: int, uv_encoding: str):
    pos, uv, tris = model.pos, model.uv, model.tris
    assert len(pos) <= vertex_count and tris.size <= index_count
    normal = smooth_normals(pos, tris)
    tangent, sign = vertex_tangents(pos, normal, uv, tris)
    nvert = len(pos)
    rec = np.zeros((nvert, VERTEX_SIZE), np.uint8)
    rec[:, 0:12] = pos.astype(np.float32).view(np.uint8).reshape(nvert, 12)
    rec[:, 12:16] = encode_uv(uv, uv_encoding)
    rec[:, 16:20] = pack_tangent_frame(normal, tangent, sign).astype(np.uint32).view(np.uint8).reshape(nvert, 4)
    vb = np.empty((vertex_count, VERTEX_SIZE), np.uint8)
    vb[:nvert] = rec
    vb[nvert:] = rec[0]  # padding: duplicates of vertex 0, referenced only by degenerate triangles
    idx = np.zeros(index_count, np.uint32)
    idx[:tris.size] = tris.ravel()
    return vb, idx, (nvert, len(tris))


# Each LOD gets its own atlas in one quadrant of the shared colour texture: a single atlas for
# all LODs would force LODs 1-3 to keep LOD0's UV seams, and with them they cannot reach their
# budgets. (x, y) offsets of the quadrants, in units of half the texture.
LOD_QUADRANTS = [(0, 0), (1, 0), (0, 1), (1, 1)]


def build_custom_model(template: bytes, high: Model, uv_encoding: str = "auto",
                       size: int = 2048) -> tuple[bytes, list, Image.Image]:
    """Remesh + bake every LOD into its quadrant. Returns (model bytes, per-LOD stats, texture)."""
    res = Resource.parse(template)
    half = size // 2
    texture = Image.new("RGB", (size, size))
    stats = []
    for lod, (vblock, iblock, vcount, icount) in enumerate(templates.MODEL_LODS):
        assert res.blocks[vblock][0] == "MVTX" and res.blocks[iblock][0] == "MIDX"
        part = remesh(high, vcount, icount // 3, half)
        qx, qy = LOD_QUADRANTS[lod]
        texture.paste(part.texture, (qx * half, qy * half))
        part.uv = (part.uv + [qx, qy]) / 2
        vb, idx, stat = lod_buffers(part, vcount, icount, lod_uv_encoding(lod, uv_encoding))
        res.blocks[vblock] = ("MVTX", _encode_vertices(vb))
        res.blocks[iblock] = ("MIDX", _encode_indices(idx, vcount))
        stats.append(stat)
    return res.serialize(), stats, texture


def drop_ground(m: Model, slab: float = 0.04, min_part: float = 0.02) -> Model:
    """Remove a generated ground plane and loose debris.

    Some generators (TRELLIS) add a thin floor/shadow sheet under the model, not always at its
    very bottom (a scarf can hang below it). The floor height is where near-horizontal faces
    have the most area, searched in the lower half; faces within `slab` (fraction of the height)
    of it whose normal is nearly vertical are dropped. Then any connected piece with fewer than
    `min_part` of the largest piece's faces goes too.
    """
    from scipy.sparse import coo_matrix
    from scipy.sparse.csgraph import connected_components

    z = m.pos[:, 2]
    h = z.max() - z.min()
    p = m.pos[m.tris]
    fn = np.cross(p[:, 1] - p[:, 0], p[:, 2] - p[:, 0])
    fn /= np.maximum(np.linalg.norm(fn, axis=1, keepdims=True), 1e-12)
    area = 0.5 * np.linalg.norm(np.cross(p[:, 1] - p[:, 0], p[:, 2] - p[:, 0]), axis=1)
    fz = p[:, :, 2].mean(1)
    horizontal = np.abs(fn[:, 2]) > 0.85
    lower = horizontal & (fz < z.min() + 0.5 * h)
    if lower.any():
        bins = np.linspace(z.min(), z.min() + 0.5 * h, 51)
        hist, _ = np.histogram(fz[lower], bins=bins, weights=area[lower])
        floor = (bins[hist.argmax()] + bins[hist.argmax() + 1]) / 2
        flat_low = horizontal & (np.abs(fz - floor) < slab * h)
    else:
        flat_low = np.zeros(len(m.tris), bool)
    tris = m.tris[~flat_low]

    # connectivity by position (UV seams split vertices but not the surface)
    key = np.round(m.pos / np.abs(m.pos).max() * 2 ** 20).astype(np.int64)
    _, group = np.unique(key, axis=0, return_inverse=True)
    group = group.ravel()
    g = group[tris]
    n = group.max() + 1
    rows = np.concatenate([g[:, 0], g[:, 1], g[:, 2]])
    cols = np.concatenate([g[:, 1], g[:, 2], g[:, 0]])
    _, label = connected_components(coo_matrix((np.ones(len(rows)), (rows, cols)), shape=(n, n)), directed=False)
    face_label = label[g[:, 0]]
    counts = np.bincount(face_label)
    tris = tris[counts[face_label] >= min_part * counts.max()]
    return Model(m.pos, m.normal, m.uv, tris, m.texture)


def prepare(path, extent: float = FIT_EXTENT, yaw_deg: float = 0.0, ground: bool = False,
            shape_path=None) -> Model:
    """Load, orient, clean and fit a model. `shape_path`: other .glb(s) of the same object (same
    coordinates, e.g. the generator's decimated exports) whose surface is simplified instead;
    each LOD uses the smallest one with enough triangles. They get the same transform."""
    m = weld(load_glb(path))
    if isinstance(shape_path, (str, bytes)) or hasattr(shape_path, "__fspath__"):
        shape_path = [shape_path]
    shapes = [weld(load_glb(sp)) for sp in shape_path] if shape_path else []
    if yaw_deg:
        a = np.radians(yaw_deg)
        rz = np.array([[np.cos(a), -np.sin(a), 0], [np.sin(a), np.cos(a), 0], [0, 0, 1]])
        m.pos, m.normal = m.pos @ rz.T, m.normal @ rz.T
        for sh in shapes:
            sh.pos, sh.normal = sh.pos @ rz.T, sh.normal @ rz.T
    if ground:
        m = drop_ground(m)
        shapes = [drop_ground(sh) for sh in shapes]
    used = np.unique(m.tris)  # refit to what is left
    centre = (m.pos[used].min(0) + m.pos[used].max(0)) / 2
    scale = 2 * extent / np.ptp(m.pos[used], axis=0).max()
    m.pos = (m.pos - centre) * scale
    for sh in shapes:
        sh.pos = (sh.pos - centre) * scale
    m.shape = shapes or None
    if (m.uv[used] < -1e-3).any() or (m.uv[used] > 1 + 1e-3).any():
        raise ValueError("UVs outside 0..1 (tiling textures are not supported)")
    return m
