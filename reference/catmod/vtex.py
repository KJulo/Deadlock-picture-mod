"""Rebuild vtex_c textures by keeping the original resource header and replacing the pixel data.

A vtex_c is a resource (RED2 + DATA blocks) followed by the mip chain, smallest mip first,
uncompressed. Supported formats: BC7 (20) and ATI1N/BC4 (27).
"""
from __future__ import annotations

import struct

import etcpak
import numpy as np
from PIL import Image

from .resource import Resource

FMT_BC7 = 20
FMT_BC4 = 27


def info(data: bytes) -> dict:
    res = Resource.parse(data)
    d = res.blocks[res.block_index("DATA")][1]
    # u16 version, u16 flags, f32 reflectivity[4], u16 width, u16 height, u16 depth, u8 format, u8 mips
    width, height, _depth = struct.unpack_from("<HHH", d, 20)
    fmt, mips = d[26], d[27]
    return {"width": width, "height": height, "format": fmt, "mips": mips, "res": res}


def _mip_sizes(width: int, height: int, mips: int):
    return [(max(width >> i, 4), max(height >> i, 4)) for i in range(mips)]


def encode_bc7(img: Image.Image) -> bytes:
    rgba = np.ascontiguousarray(np.asarray(img.convert("RGBA")))
    return etcpak.compress_bc7(rgba.tobytes(), img.width, img.height)  # expects RGBA order


def bc4_constant(value: int, w: int, h: int) -> bytes:
    block = bytes([value, value]) + b"\x00" * 6
    return block * ((w // 4) * (h // 4))


def resize_header(template: bytes, size: int) -> bytes:
    """Template with a square power-of-two size and its full mip chain (down to 4x4) declared.

    The DATA block holds width/height (u16 at 20/22) and the mip count (u8 at 27); its only
    extra data is a 1 KB low-res streaming fallback that does not depend on the size. The pixel
    trailer is left empty, for rebuild() to fill.
    """
    if size & (size - 1) or not 4 <= size <= 16384:
        raise ValueError(f"texture size must be a power of two, got {size}")
    res = info(template)["res"]
    i = res.block_index("DATA")
    d = bytearray(res.blocks[i][1])
    struct.pack_into("<HH", d, 20, size, size)
    d[27] = size.bit_length() - 2  # 4096 -> 11 mips: 4096 ... 4
    res.blocks[i] = ("DATA", bytes(d))
    res.trailer = b""
    return res.serialize()


def rebuild(template: bytes, image: Image.Image | None = None, constant: int | None = None,
            size: int | None = None) -> bytes:
    """New vtex_c with the template's header; pixels from `image` (BC7) or `constant` (BC4).

    `size` (power of two) overrides the template's resolution; otherwise the pixel data must keep
    the template's exact size.
    """
    if size is not None and size != info(template)["width"]:
        template = resize_header(template, size)
    meta = info(template)
    res, w, h, fmt, mips = meta["res"], meta["width"], meta["height"], meta["format"], meta["mips"]
    chain = []
    for mw, mh in _mip_sizes(w, h, mips):
        if fmt == FMT_BC7:
            if image is None:
                raise ValueError("BC7 texture needs an image")
            src = image.convert("RGBA")
            mip = src if src.size == (mw, mh) else src.resize((mw, mh), Image.LANCZOS)
            chain.append(encode_bc7(mip))
        elif fmt == FMT_BC4:
            if constant is None:
                raise ValueError("BC4 texture: only constant fill is supported")
            chain.append(bc4_constant(constant, mw, mh))
        else:
            raise NotImplementedError(f"vtex format {fmt}")
    pixels = b"".join(reversed(chain))  # smallest mip first
    if size is None and len(pixels) != len(res.trailer):
        raise ValueError(f"pixel data size {len(pixels)} != original {len(res.trailer)}")
    res.trailer = pixels
    return res.serialize()
