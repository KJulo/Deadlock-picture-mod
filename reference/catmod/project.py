"""Project the source photo back onto the front of a generated model.

Image-to-3D generators re-synthesise the texture and lose fine detail (eyes come out as dark
blobs). The photo the model was generated from has that detail, seen from one direction. This
module finds that direction (orthographic camera, yaw/pitch search maximising silhouette
overlap), then, for every texel of the model's texture whose surface point is visible from that
camera and faces it, blends in the photo's colour.

Coordinates are Source (Z up), as produced by catmod.custom.prepare.
"""
from __future__ import annotations

import numpy as np
from PIL import Image, ImageDraw

from .custom import Model, _rasterize


def _basis(yaw: float, pitch: float):
    """view (object -> camera), right and up vectors of an orthographic camera."""
    v = np.array([np.cos(pitch) * np.cos(yaw), np.cos(pitch) * np.sin(yaw), np.sin(pitch)])
    f = -v
    right = np.cross(f, [0.0, 0.0, 1.0])
    right /= np.linalg.norm(right)
    up = np.cross(right, f)
    return v, right, up


def _screen(pos, yaw, pitch, mirror=False):
    v, right, up = _basis(yaw, pitch)
    x, y, depth = pos @ right, pos @ up, pos @ v
    return (-x if mirror else x), y, depth


def _silhouette(x, y, tris, size):
    """Binary silhouette, cropped to the projected bounding box and stretched to size x size."""
    x0, x1, y0, y1 = x.min(), x.max(), y.min(), y.max()
    px = (x - x0) / (x1 - x0) * (size - 1)
    py = (y1 - y) / (y1 - y0) * (size - 1)
    img = Image.new("L", (size, size))
    draw = ImageDraw.Draw(img)
    for a, b, c in tris:
        draw.polygon([(px[a], py[a]), (px[b], py[b]), (px[c], py[c])], fill=255)
    return np.asarray(img) > 0, (x1 - x0) / (y1 - y0)


def _photo_mask(alpha: np.ndarray, size: int):
    ys, xs = np.nonzero(alpha > 127)
    crop = alpha[ys.min():ys.max() + 1, xs.min():xs.max() + 1]
    aspect = crop.shape[1] / crop.shape[0]
    return np.asarray(Image.fromarray(crop).resize((size, size), Image.BILINEAR)) > 127, aspect


def find_view(m: Model, alpha: np.ndarray, size: int = 96, pitches=(-10, 0, 10, 20, 30),
              mirrors=(False, True), top: int = 1):
    """(yaw, pitch, mirror, score) whose silhouette best matches the photo's alpha.

    With top > 1, returns the `top` best refined candidates with distinct yaws (> 30 degrees
    apart), best first: silhouettes cannot tell front from back, so callers break the tie."""
    target, t_aspect = _photo_mask(alpha, size)
    used = np.unique(m.tris)
    keep = m.tris[np.random.default_rng(0).permutation(len(m.tris))[:6000]]  # enough for a silhouette

    def score(yaw, pitch, mirror):
        x, y, _ = _screen(m.pos, yaw, pitch, mirror)
        x, y = x.copy(), y.copy()
        unused = np.setdiff1d(np.arange(len(x)), used)  # left over by drop_ground
        x[unused], y[unused] = x[used[0]], y[used[0]]
        sil, aspect = _silhouette(x, y, keep, size)
        iou = (sil & target).sum() / max((sil | target).sum(), 1)
        return iou * min(aspect, t_aspect) / max(aspect, t_aspect)

    coarse = [(score(yaw, pitch, mirror), yaw, pitch, mirror)
              for mirror in mirrors
              for yaw in np.radians(np.arange(0, 360, 15))
              for pitch in np.radians(pitches)]
    coarse.sort(key=lambda c: -c[0])
    seeds = []
    for c in coarse:  # best coarse cell per distinct yaw
        if all(abs((c[1] - o[1] + np.pi) % (2 * np.pi) - np.pi) > np.radians(30) for o in seeds):
            seeds.append(c)
        if len(seeds) == top:
            break
    refined = []
    for best in seeds:
        _, yaw0, pitch0, mirror = best
        for dyaw in np.radians(np.arange(-12, 12.1, 2)):
            for dpitch in np.radians(np.arange(-8, 8.1, 2)):
                if abs(pitch0 + dpitch) > np.radians(85):
                    continue
                sc = score(yaw0 + dyaw, pitch0 + dpitch, mirror)
                if sc > best[0]:
                    best = (sc, yaw0 + dyaw, pitch0 + dpitch, mirror)
        refined.append(best)
    refined = [(yaw, pitch, mirror, sc) for sc, yaw, pitch, mirror in refined]
    return refined[0] if top == 1 else refined


def symmetry_plane(m: Model, top: float = 0.5, step_deg: float = 1.0):
    """(yaw of the plane normal, point on the plane) of the vertical plane the top `top` of the
    model (the head: faces are what needs mirroring, and a head can be turned relative to the
    body) is most mirror-symmetric about, through that part's bounding-box centre."""
    from scipy.spatial import cKDTree

    used = np.unique(m.tris)
    p = m.pos[used]
    z = p[:, 2]
    p = p[z > z.max() - top * (z.max() - z.min())]
    p = p[np.random.default_rng(0).permutation(len(p))[:4000]]
    c = (p.min(0) + p.max(0)) / 2
    tree = cKDTree(p)
    ext = np.ptp(p, axis=0).max()

    def asym(phi, off):
        n = np.array([np.cos(phi), np.sin(phi), 0.0])
        q = p - 2 * ((p - c) @ n - off)[:, None] * n
        return tree.query(q)[0].mean()

    best = (np.inf, 0.0, 0.0)
    for phi in np.radians(np.arange(0, 180, step_deg)):
        d = asym(phi, 0.0)
        if d < best[0]:
            best = (d, phi, 0.0)
    # the bounding-box centre is off when an asymmetric part (a tilted hat brim) widens one side:
    # also search the plane's offset along its normal, and refine the angle around it
    _, phi0, _ = best
    for dphi in np.radians(np.arange(-6, 6.1, 1)):
        for off in np.linspace(-0.08, 0.08, 33) * ext:
            d = asym(phi0 + dphi, off)
            if d < best[0]:
                best = (d, phi0 + dphi, off)
    _, phi, off = best
    n = np.array([np.cos(phi), np.sin(phi), 0.0])
    return phi, c + off * n


def _project_pass(m, crop, yaw, pitch, mirror, facing, res, texels):
    """Photo colour and blend weight for every texel, seen from one orthographic camera."""
    v, _, _ = _basis(yaw, pitch)
    ch, cw = crop.shape[:2]
    used = np.unique(m.tris)
    x, y, depth = _screen(m.pos, yaw, pitch, mirror)
    x0, x1, y0, y1 = x[used].min(), x[used].max(), y[used].min(), y[used].max()

    def to_px(px, py):  # model screen coords -> photo crop pixel coords
        return (px - x0) / (x1 - x0) * (cw - 1), (y1 - py) / (y1 - y0) * (ch - 1)

    # depth buffer at the crop's resolution (scaled to at most `res` on the long side)
    k = min(1.0, res / max(ch, cw))
    zh, zw = max(int(ch * k), 1), max(int(cw * k), 1)
    zbuf = np.full((zh, zw), -np.inf)
    sx, sy = to_px(x, y)
    sx, sy = sx * k, sy * k
    for a, b, c in m.tris:
        tx, ty = np.array([sx[a], sx[b], sx[c]]), np.array([sy[a], sy[b], sy[c]])
        lo_x, hi_x = int(max(np.floor(tx.min()), 0)), int(min(np.ceil(tx.max()), zw - 1))
        lo_y, hi_y = int(max(np.floor(ty.min()), 0)), int(min(np.ceil(ty.max()), zh - 1))
        if lo_x > hi_x or lo_y > hi_y:
            continue
        gx, gy = np.meshgrid(np.arange(lo_x, hi_x + 1), np.arange(lo_y, hi_y + 1))
        d = (ty[1] - ty[2]) * (tx[0] - tx[2]) + (tx[2] - tx[1]) * (ty[0] - ty[2])
        if abs(d) < 1e-12:
            continue
        w0 = ((ty[1] - ty[2]) * (gx - tx[2]) + (tx[2] - tx[1]) * (gy - ty[2])) / d
        w1 = ((ty[2] - ty[0]) * (gx - tx[2]) + (tx[0] - tx[2]) * (gy - ty[2])) / d
        w2 = 1 - w0 - w1
        inside = (w0 >= -1e-3) & (w1 >= -1e-3) & (w2 >= -1e-3)
        z = w0 * depth[a] + w1 * depth[b] + w2 * depth[c]
        sub = zbuf[lo_y:hi_y + 1, lo_x:hi_x + 1]
        np.maximum(sub, np.where(inside, z, -np.inf), out=sub)

    p, fn = texels
    cosv = fn @ v
    px, py, pd = _screen(p, yaw, pitch, mirror)
    cx, cy = to_px(px, py)
    zx = np.clip(np.rint(cx * k).astype(int), 0, zw - 1)
    zy = np.clip(np.rint(cy * k).astype(int), 0, zh - 1)
    eps = 0.01 * (depth[used].max() - depth[used].min())
    visible = np.abs(pd - zbuf[zy, zx]) < eps  # on the visible surface, not just in front of it
    lo, hi = facing
    w = np.clip((cosv - lo) / (hi - lo), 0, 1) * visible

    # bilinear sample of the photo crop; only well inside the subject (eroded alpha edge)
    xi = np.clip(cx, 0, cw - 1.001)
    yi = np.clip(cy, 0, ch - 1.001)
    xa, ya = np.floor(xi).astype(int), np.floor(yi).astype(int)
    fx, fy = (xi - xa)[:, None], (yi - ya)[:, None]
    smp = (crop[ya, xa] * (1 - fx) * (1 - fy) + crop[ya, xa + 1] * fx * (1 - fy)
           + crop[ya + 1, xa] * (1 - fx) * fy + crop[ya + 1, xa + 1] * fx * fy)
    w = w * np.clip((smp[:, 3] / 255 - 0.5) * 2, 0, 1)
    return smp[:, :3], w


def project_front(m: Model, photo: Image.Image, facing=(0.55, 0.9), res: int = 1024,
                  symmetric: bool = True):
    """New texture for `m` with the photo blended onto the surface facing the photo's camera.

    `photo` must be RGBA with the background removed (alpha = subject). `facing` is the range of
    cos(angle between surface normal and view) over which the blend ramps from 0 to 1.
    `symmetric`: also project the horizontally flipped photo from the camera mirrored about the
    model's symmetry plane, so a 3/4 photo covers both sides of a face (both eyes).
    Returns (texture, info dict).
    """
    rgba = np.asarray(photo.convert("RGBA"))
    alpha = rgba[:, :, 3]
    yaw, pitch, mirror, score = find_view(m, alpha)
    ys, xs = np.nonzero(alpha > 127)
    crop = rgba[ys.min():ys.max() + 1, xs.min():xs.max() + 1].astype(float)

    # every texel of the model's texture -> surface point and face normal
    tex = np.asarray(m.texture.convert("RGB"), float)
    ty_, tx_, tid, bary = _rasterize(m.uv, m.tris, tex.shape[0])
    corners = m.pos[m.tris[tid]]
    p = (corners * bary[:, :, None]).sum(1)
    fn = np.cross(corners[:, 1] - corners[:, 0], corners[:, 2] - corners[:, 0])
    fn /= np.maximum(np.linalg.norm(fn, axis=1, keepdims=True), 1e-12)

    passes = [_project_pass(m, crop, yaw, pitch, mirror, facing, res, (p, fn))]
    info = {"yaw_deg": float(np.degrees(yaw)), "pitch_deg": float(np.degrees(pitch)),
            "mirror": bool(mirror), "silhouette_score": float(score)}
    if symmetric:
        # each texel's mirror image across the model's symmetry plane, looked up through the same
        # camera: the side the photo sees obliquely borrows the side it sees well. Points whose
        # mirror image is not on the visible surface (asymmetric parts) get no weight.
        phi, c = symmetry_plane(m)
        n = np.array([np.cos(phi), np.sin(phi), 0.0])
        p2 = p - 2 * ((p - c) @ n)[:, None] * n
        fn2 = fn - 2 * (fn @ n)[:, None] * n
        passes.append(_project_pass(m, crop, yaw, pitch, mirror, facing, res, (p2, fn2)))
        info["symmetry_plane_deg"] = float(np.degrees(phi))

    wsum = sum(w for _, w in passes)
    color = sum(c * w[:, None] for c, w in passes) / np.maximum(wsum, 1e-9)[:, None]
    w = np.clip(np.maximum.reduce([w for _, w in passes]), 0, 1)[:, None]
    tex[ty_, tx_] = tex[ty_, tx_] * (1 - w) + color * w
    info["texels_projected"] = int((w[:, 0] > 0.5).sum())
    out = Image.fromarray(np.clip(np.rint(tex), 0, 255).astype(np.uint8), "RGB")
    return out, info


def _texels(m: Model, size: int):
    ty_, tx_, tid, bary = _rasterize(m.uv, m.tris, size)
    corners = m.pos[m.tris[tid]]
    p = (corners * bary[:, :, None]).sum(1)
    fn = np.cross(corners[:, 1] - corners[:, 0], corners[:, 2] - corners[:, 0])
    fn /= np.maximum(np.linalg.norm(fn, axis=1, keepdims=True), 1e-12)
    return ty_, tx_, p, fn


def project_views(m: Model, photos, facing=(0.4, 0.9), res: int = 1024, candidates: int = 4):
    """Blend several RGBA views of the same object (e.g. screenshots of a reference model from
    the front, sides, back, top) onto the model's texture.

    Each view gets its own camera: the `candidates` best silhouette matches (distinct yaws, pitch
    up to 80 degrees for top views), of which the one whose projected colours agree best with the
    model's current texture wins (front and back have near-identical silhouettes). Every texel
    then takes a weighted mix of the views that face it, weight ~ facing^2, so the most frontal
    view dominates. Returns (texture, info list).
    """
    tex = np.asarray(m.texture.convert("RGB"), float)
    ty_, tx_, p, fn = _texels(m, tex.shape[0])
    base = tex[ty_, tx_]
    passes, info = [], []
    for photo in photos:
        rgba = np.asarray(photo.convert("RGBA"))
        alpha = rgba[:, :, 3]
        ys, xs = np.nonzero(alpha > 127)
        crop = rgba[ys.min():ys.max() + 1, xs.min():xs.max() + 1].astype(float)
        cands = find_view(m, alpha, pitches=(-10, 0, 15, 30, 50, 70, 80), mirrors=(False,),
                          top=candidates)
        best = None
        for yaw, pitch, mirror, sc in cands:
            color, w = _project_pass(m, crop, yaw, pitch, mirror, facing, res, (p, fn))
            sel = w > 0.5
            if sel.sum() < 100:
                continue
            err = np.abs(color[sel] - base[sel]).mean()
            if best is None or err < best[0]:
                best = (err, yaw, pitch, sc, color, w)
        if best is None:
            info.append({"skipped": True})
            continue
        err, yaw, pitch, sc, color, w = best
        passes.append((color, w ** 2))
        info.append({"yaw_deg": round(float(np.degrees(yaw)) % 360, 1),
                     "pitch_deg": round(float(np.degrees(pitch)), 1),
                     "silhouette": round(float(sc), 3), "color_err": round(float(err), 1),
                     "texels": int((w > 0.5).sum())})
    if not passes:
        return m.texture, info
    wsum = sum(w for _, w in passes)
    color = sum(c * w[:, None] for c, w in passes) / np.maximum(wsum, 1e-9)[:, None]
    wmax = np.clip(np.sqrt(np.maximum.reduce([w for _, w in passes])), 0, 1)[:, None]
    tex[ty_, tx_] = base * (1 - wmax) + color * wmax
    return Image.fromarray(np.clip(np.rint(tex), 0, 255).astype(np.uint8), "RGB"), info


def render_view(m: Model, yaw: float, pitch: float, mirror: bool, cw: int, ch: int):
    """Colour render of `m` in the photo-crop frame of _project_pass (same orthographic camera and
    bounding-box fit), nearest-texel sampling. Returns (rgb float array, coverage mask)."""
    tex = np.asarray(m.texture.convert("RGB"), float)
    th, tw = tex.shape[:2]
    used = np.unique(m.tris)
    x, y, depth = _screen(m.pos, yaw, pitch, mirror)
    x0, x1, y0, y1 = x[used].min(), x[used].max(), y[used].min(), y[used].max()
    sx = (x - x0) / (x1 - x0) * (cw - 1)
    sy = (y1 - y) / (y1 - y0) * (ch - 1)
    img = np.zeros((ch, cw, 3))
    zbuf = np.full((ch, cw), -np.inf)
    for a, b, c in m.tris:
        tx, ty = np.array([sx[a], sx[b], sx[c]]), np.array([sy[a], sy[b], sy[c]])
        lo_x, hi_x = int(max(np.floor(tx.min()), 0)), int(min(np.ceil(tx.max()), cw - 1))
        lo_y, hi_y = int(max(np.floor(ty.min()), 0)), int(min(np.ceil(ty.max()), ch - 1))
        if lo_x > hi_x or lo_y > hi_y:
            continue
        gx, gy = np.meshgrid(np.arange(lo_x, hi_x + 1), np.arange(lo_y, hi_y + 1))
        d = (ty[1] - ty[2]) * (tx[0] - tx[2]) + (tx[2] - tx[1]) * (ty[0] - ty[2])
        if abs(d) < 1e-12:
            continue
        w0 = ((ty[1] - ty[2]) * (gx - tx[2]) + (tx[2] - tx[1]) * (gy - ty[2])) / d
        w1 = ((ty[2] - ty[0]) * (gx - tx[2]) + (tx[0] - tx[2]) * (gy - ty[2])) / d
        w2 = 1 - w0 - w1
        inside = (w0 >= -1e-3) & (w1 >= -1e-3) & (w2 >= -1e-3)
        z = w0 * depth[a] + w1 * depth[b] + w2 * depth[c]
        sub = zbuf[lo_y:hi_y + 1, lo_x:hi_x + 1]
        win = inside & (z > sub)
        if not win.any():
            continue
        sub[win] = z[win]
        u = w0 * m.uv[a, 0] + w1 * m.uv[b, 0] + w2 * m.uv[c, 0]
        v = w0 * m.uv[a, 1] + w1 * m.uv[b, 1] + w2 * m.uv[c, 1]
        col = tex[np.clip((v * th).astype(int), 0, th - 1), np.clip((u * tw).astype(int), 0, tw - 1)]
        img[lo_y:hi_y + 1, lo_x:hi_x + 1][win] = col[win]
    return img, np.isfinite(zbuf)


def project_face(m: Model, photo: Image.Image, roi=(0.10, 0.27, 0.85, 0.52), yaws=None,
                 pitches=(-5, 5, 15), feather: float = 0.04, facing=(0.0, 0.4),
                 quality=(0.2, 0.9), keep_eyes: bool = True, iris_rgb=(150, 140, 70)):
    """Project only the face region of `photo` onto `m`, aligned on the face itself.

    Generated models often keep the body pose but straighten a turned head, so a camera fitted to
    the whole silhouette puts the face in the wrong place. Here the camera is searched for the
    head: for each candidate yaw/pitch the model is rendered in the photo-crop frame and the photo
    is registered to it inside `roi` (crop fractions x0, y0, x1, y1) with ECC (affine); the
    candidate with the best correlation wins. The registered photo is then projected through that
    camera, only inside the (feathered) roi. Returns (texture, info).
    """
    import cv2

    rgba = np.asarray(photo.convert("RGBA"))
    ys, xs = np.nonzero(rgba[:, :, 3] > 127)
    crop = rgba[ys.min():ys.max() + 1, xs.min():xs.max() + 1]
    ch, cw = crop.shape[:2]
    gray_p = cv2.cvtColor(np.ascontiguousarray(crop[:, :, :3]), cv2.COLOR_RGB2GRAY).astype(np.float32)
    x0, y0, x1, y1 = roi
    mask = np.zeros((ch, cw), np.uint8)
    mask[int(y0 * ch):int(y1 * ch), int(x0 * cw):int(x1 * cw)] = 1
    if yaws is None:  # around the whole-silhouette camera
        yaw_s, _, _, _ = find_view(m, rgba[:, :, 3], mirrors=(False,))
        yaws = np.degrees(yaw_s) + np.arange(-40, 41, 10)
    crit = (cv2.TERM_CRITERIA_EPS | cv2.TERM_CRITERIA_COUNT, 200, 1e-5)
    best = None
    for yd in yaws:
        for pd in pitches:
            img, _ = render_view(m, np.radians(yd), np.radians(pd), False, cw, ch)
            gray_r = cv2.cvtColor(np.clip(img, 0, 255).astype(np.uint8), cv2.COLOR_RGB2GRAY).astype(np.float32)
            try:
                cc, warp = cv2.findTransformECC(gray_r, gray_p, np.eye(2, 3, dtype=np.float32),
                                                cv2.MOTION_AFFINE, crit, mask, 5)
            except cv2.error:
                continue
            if best is None or cc > best[0]:
                best = (cc, yd, pd, warp)
    if best is None:
        raise ValueError("could not register the face")
    cc, yd, pd, warp = best
    # photo (and its face mask, feathered) moved into the render frame
    aligned = cv2.warpAffine(np.ascontiguousarray(crop), warp, (cw, ch),
                             flags=cv2.INTER_LINEAR + cv2.WARP_INVERSE_MAP).astype(float)
    soft = cv2.GaussianBlur(mask.astype(np.float32), (0, 0), feather * max(cw, ch))
    soft = cv2.warpAffine(soft, warp, (cw, ch), flags=cv2.INTER_LINEAR + cv2.WARP_INVERSE_MAP)
    aligned[:, :, 3] = aligned[:, :, 3] * np.clip(soft * 2, 0, 1)  # _project_pass ramps alpha 0.5..1

    tex = np.asarray(m.texture.convert("RGB"), float)
    ty_, tx_, p, fn = _texels(m, tex.shape[0])
    yaw, pitch = np.radians(yd), np.radians(pd)
    # direct pass, plus the mirror image of every texel across the head's symmetry plane: a turned
    # head shows one eye frontally and the other obliquely (stretched, washed out); each texel
    # takes the two weighted by how squarely the camera sees them, so the good eye fills in for
    # the bad one
    c1, w1 = _project_pass(m, aligned, yaw, pitch, False, quality, 1024, (p, fn))
    phi, centre = symmetry_plane(m)
    n = np.array([np.cos(phi), np.sin(phi), 0.0])
    p2 = p - 2 * ((p - centre) @ n)[:, None] * n
    fn2 = fn - 2 * (fn @ n)[:, None] * n
    c2, w2 = _project_pass(m, aligned, yaw, pitch, False, quality, 1024, (p2, fn2))
    color = (c1 * w1[:, None] + c2 * w2[:, None]) / np.maximum(w1 + w2, 1e-9)[:, None]
    # coverage: generous, so the whole face region is replaced (facing=(lo, hi) of either pass)
    _, cov1 = _project_pass(m, aligned, yaw, pitch, False, facing, 1024, (p, fn))
    _, cov2 = _project_pass(m, aligned, yaw, pitch, False, facing, 1024, (p2, fn2))
    w = np.maximum(cov1, cov2) * ((w1 + w2) > 0)
    eye_info = None
    if keep_eyes:
        # keep the model's own (round, clean) eyes: a photo of a turned head painted onto a
        # straight one gives narrow, crooked eyes at game distance. They only take the photo's
        # iris colour. Found head-on: the side of the symmetry plane's normal facing the photo.
        front = phi + np.pi / 2
        if np.cos(front - yaw) < np.cos(front + np.pi - yaw):
            front += np.pi
        ew, areas = eye_weights(m, front, np.radians(5), (p, fn))
        w = w * (1 - ew)
        base = tex[ty_, tx_]
        tex[ty_, tx_] = recolor_eyes(base, ew, iris_rgb)
        eye_info = {"front_yaw_deg": round(float(np.degrees(front)) % 360, 1), "eye_circles": areas,
                    "eye_texels": int((ew > 0.5).sum())}
    w = w[:, None]
    tex[ty_, tx_] = tex[ty_, tx_] * (1 - w) + color * w
    info = {"yaw_deg": float(yd) % 360, "pitch_deg": float(pd), "ecc": round(float(cc), 3),
            "symmetry_plane_deg": round(float(np.degrees(phi)), 1),
            "texels": int((w[:, 0] > 0.5).sum()), "eyes": eye_info}
    return Image.fromarray(np.clip(np.rint(tex), 0, 255).astype(np.uint8), "RGB"), info


def eye_weights(m: Model, yaw: float, pitch: float, texels, size: int = 600, grow: int = 2):
    """Per-texel weight (0..1) of the model's own eyes, found head-on.

    The model is rendered from (yaw, pitch); in the face band the eyes are the pair of Hough
    circles side by side (the hat brim's shadow is as dark as a pupil but not round). They are
    grown by `grow` pixels (the iris rim) and pulled back onto the texels through the camera."""
    import cv2

    img, cov = render_view(m, yaw, pitch, False, size, size)
    gray = cv2.GaussianBlur(img.mean(2).astype(np.uint8), (5, 5), 1.5)
    y0, y1, x0, x1 = int(0.15 * size), int(0.55 * size), int(0.12 * size), int(0.88 * size)
    circles = cv2.HoughCircles(gray[y0:y1, x0:x1], cv2.HOUGH_GRADIENT, dp=1.2, minDist=0.12 * size,
                               param1=80, param2=22, minRadius=int(0.02 * size),
                               maxRadius=int(0.06 * size))
    circles = [] if circles is None else [(x + x0, y + y0, r) for x, y, r in circles[0][:8]]
    # the eyes: the pair of circles side by side (same height, similar size, apart in x) and
    # centred on the head (an ear's edge can also read as a circle)
    rows = cov[y0:y1]
    head_cx = np.nonzero(rows)[1].mean() if rows.any() else size / 2
    pair, best = None, np.inf
    for i in range(len(circles)):
        for j in range(i + 1, len(circles)):
            (xa, ya, ra), (xb, yb, rb) = circles[i], circles[j]
            if abs(ya - yb) < 0.05 * size and 0.12 * size < abs(xa - xb) < 0.5 * size:
                cost = (abs(ra - rb) + abs(ya - yb) + abs((xa + xb) / 2 - head_cx)
                        + 0.1 * (i + j))  # Hough lists stronger circles first
                if cost < best:
                    pair, best = (circles[i], circles[j]), cost
    if pair is None:
        return np.zeros(len(texels[0])), []
    mask = np.zeros((size, size), np.uint8)
    for x, y, r in pair:
        cv2.circle(mask, (int(round(x)), int(round(y))), int(round(r)) + grow, 1, -1)
    blobs = [(round(float(x)), round(float(y)), round(float(r))) for x, y, r in pair]
    soft = cv2.GaussianBlur(mask.astype(np.float32), (0, 0), 2.0)
    rgba = np.zeros((size, size, 4))
    rgba[:, :, 3] = np.clip(soft * 2, 0, 1) * 255  # _project_pass ramps alpha 0.5..1
    _, w = _project_pass(m, rgba, yaw, pitch, False, (-0.2, 0.1), 1024, texels)
    return w, blobs


def recolor_eyes(color: np.ndarray, w: np.ndarray, iris_rgb, highlight: float = 0.55) -> np.ndarray:
    """Tint eye texels with `iris_rgb`, keeping their light structure: the pupil stays dark,
    the light rim and highlights stay as they are, mid tones take the iris colour scaled by
    their brightness."""
    lum = color.mean(1) / 255
    iris = np.asarray(iris_rgb, float)
    tinted = np.clip(iris[None] * np.clip(lum * 1.3, 0, 1.0)[:, None], 0, 255)
    keep = np.clip((lum - highlight) / (1 - highlight) * 2, 0, 1)[:, None]  # light parts untouched
    new = tinted * (1 - keep) + color * keep
    return color * (1 - w[:, None]) + new * w[:, None]
