"""High-level API: photo in -> mod files / VPK bytes out. This is what a web backend would call."""
from __future__ import annotations

import io
import tempfile
from dataclasses import dataclass
from pathlib import Path

import vpk
from PIL import Image

from . import templates, vtex
from .photo import PhotoParams, sphere_texture
from .vmdl import build_sphere_model, decode_lod

# compiled NormalRoughness layout (raw texels): R,G = normal XY (128 = flat), B = roughness, A = 255.
# (Source2Viewer displays it re-arranged as RGB normal + A roughness.)
def normal_rough_rgba(roughness: float):
    return (128, 128, round(roughness * 255), 255)


def _normal_rough(size: int, params: PhotoParams, roughness_map: Image.Image | None) -> Image.Image:
    img = Image.new("RGBA", (size, size), normal_rough_rgba(params.roughness))
    if roughness_map is not None:
        r, g, _, a = img.split()
        img = Image.merge("RGBA", (r, g, roughness_map.convert("L").resize((size, size)), a))
    return img


@dataclass
class ModResult:
    files: dict[str, bytes]       # game path -> compiled file
    texture: Image.Image          # the composed color texture (for previews)
    grids: list                   # sphere resolution per LOD
    uv_encoding: str = "auto"

    def vpk_bytes(self) -> bytes:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "root"
            for path, data in self.files.items():
                p = root / path
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_bytes(data)
            out = Path(tmp) / "pak01_dir.vpk"
            vpk.new(str(root)).save(str(out))
            return out.read_bytes()

    def preview_mesh(self, lod: int = 0):
        enc = "auto" if self.uv_encoding == "split" else self.uv_encoding
        return decode_lod(self.files[templates.MODEL.game_path], lod, enc)


def build_mod(photo, params: PhotoParams | None = None, shape: str = "sphere",
              texture: Image.Image | None = None, roughness_map: Image.Image | None = None,
              uv_encoding: str = "auto") -> ModResult:
    """shape='sphere': sphere geometry + photo wrapped around it.

    `photo` is a path, file-like object or PIL image. `texture` (RGBA equirect) and
    `roughness_map` (L, 0..255) override the generated ones (used by the calibration build).
    """
    if shape != "sphere":
        raise NotImplementedError(shape)
    if photo is not None and not isinstance(photo, (str, Path, Image.Image)):
        photo = Image.open(io.BytesIO(photo.read() if hasattr(photo, "read") else photo))
    params = (params or PhotoParams()).validate()
    if texture is None:
        texture = sphere_texture(photo, params)  # RGBA, alpha = params.color_alpha

    model, grids = build_sphere_model(templates.load(templates.MODEL), uv_encoding=uv_encoding)
    return _assemble(model, grids, texture, params, roughness_map, uv_encoding)


def build_custom_mod(glb, color_alpha: float = 1.0, roughness: float = 0.69, yaw_deg: float = 0.0,
                     uv_encoding: str = "auto", drop_ground: bool = False,
                     front_photo=None, tex_size: int = 4096, views=None, shape_glb=None,
                     face_photo=None) -> ModResult:
    """A custom .glb model (its own UVs and base colour texture) as the soul container.

    `tex_size`: the colour texture's resolution; every LOD gets a quarter of it (4096 -> 2048 per
    LOD; the original container texture is 2048)."""
    from .custom import build_custom_model, prepare

    params = PhotoParams(color_alpha=color_alpha, roughness=roughness).validate()
    m = prepare(glb, yaw_deg=yaw_deg, ground=drop_ground, shape_path=shape_glb)
    if front_photo is not None:  # RGBA photo the model was generated from (background removed)
        from .project import project_front
        m.texture, info = project_front(m, Image.open(front_photo))
        print("front photo:", info)
    if face_photo is not None:  # RGBA photo whose face is projected, aligned on the face itself
        from .project import project_face
        m.texture, info = project_face(m, Image.open(face_photo))
        print("face photo:", info)
    if views:  # several RGBA views of the same object, projected onto the texture
        from .project import project_views
        m.texture, info = project_views(m, [Image.open(v) for v in views])
        for v, i in zip(views, info):
            print("view", v, i)
    model, stats, texture = build_custom_model(templates.load(templates.MODEL), m, uv_encoding=uv_encoding,
                                               size=tex_size)
    texture = texture.convert("RGBA")
    texture.putalpha(round(color_alpha * 255))
    return _assemble(model, stats, texture, params, None, uv_encoding, color_size=tex_size)


def _assemble(model: bytes, grids, texture: Image.Image, params: PhotoParams,
              roughness_map: Image.Image | None, uv_encoding: str,
              color_size: int | None = None) -> ModResult:
    color_tpl = templates.load(templates.COLOR)
    nr_tpl = templates.load(templates.NORMAL_ROUGH)
    ao_tpl = templates.load(templates.AO)

    size = vtex.info(color_tpl)["width"]
    csize = color_size or size
    files = {
        templates.MODEL.game_path: model,
        templates.COLOR.game_path: vtex.rebuild(color_tpl, texture.resize((csize, csize), Image.LANCZOS),
                                                size=color_size),
        templates.NORMAL_ROUGH.game_path: vtex.rebuild(nr_tpl, _normal_rough(size, params, roughness_map)),
        templates.AO.game_path: vtex.rebuild(ao_tpl, constant=255),  # no baked occlusion
    }
    return ModResult(files, texture, grids, uv_encoding)
