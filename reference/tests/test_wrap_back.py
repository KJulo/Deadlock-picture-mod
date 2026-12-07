import numpy as np
from PIL import Image
from catmod import photo


def test_wrap_back_geometry(monkeypatch):
    angles = np.radians([30, 90, 105, 120, 150, 180])
    directions = np.stack([np.cos(angles), np.sin(angles), np.zeros_like(angles)], axis=-1)[None, ...]
    monkeypatch.setattr(photo, "directions", lambda size: directions)
    pixels = np.zeros((16, 16, 3), dtype=np.uint8)
    pixels[..., 0] = np.arange(16) * 15
    img = Image.fromarray(pixels)
    def render(mode, projection="equidistant"):
        p = photo.PhotoParams(layout="wrap", back=mode, projection=projection, contrast=1, saturation=1, bg_color=(10, 20, 30))
        return np.asarray(photo.sphere_texture(img, p, size=6))[0, :, :3]
    for projection in ("equidistant", "ortho"):
        reflected = render("reflect", projection)
        # Equal lateral direction and complementary angles sample the same place.
        np.testing.assert_array_equal(reflected[0], reflected[4])
        assert reflected[5, 0] < reflected[4, 0]
        assert render("reflect-flip", projection)[4, 0] < reflected[4, 0]
        fade = render("fade", projection)
        np.testing.assert_array_equal(fade[:2], reflected[:2])
        np.testing.assert_allclose(fade[2], (reflected[2].astype(float) + [10, 20, 30]) / 2, atol=1)
        np.testing.assert_array_equal(fade[3:], np.tile([10, 20, 30], (3, 1)))
        np.testing.assert_array_equal(render("mirror", projection), render("extend", projection))
