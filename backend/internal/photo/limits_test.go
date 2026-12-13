package photo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

// tinyJPEG encodes an 8x8 JPEG and rewrites its SOF segment: marker (0xC0 baseline, 0xC2
// progressive), dimensions and every component's sampling factors (0x11 = 4:4:4). The header then
// claims a huge photo while the file stays a few hundred bytes: what a decompression bomb does.
func tinyJPEG(t *testing.T, marker byte, w, h int, sampling byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	i := bytes.Index(data, []byte{0xFF, 0xC0})
	if i < 0 {
		t.Fatal("no SOF0")
	}
	data[i+1] = marker
	binary.BigEndian.PutUint16(data[i+5:], uint16(h))
	binary.BigEndian.PutUint16(data[i+7:], uint16(w))
	for c := 0; c < int(data[i+9]); c++ {
		data[i+10+3*c+1] = sampling
	}
	return data
}

// tinyPNG encodes a 1x1 PNG of img's type and rewrites the IHDR dimensions (with a valid CRC).
func tinyPNG(t *testing.T, img image.Image, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	binary.BigEndian.PutUint32(data[16:], uint32(w))
	binary.BigEndian.PutUint32(data[20:], uint32(h))
	binary.BigEndian.PutUint32(data[29:], crc32.ChecksumIEEE(data[12:29]))
	return data
}

func TestProbeRejectsDecodeBombs(t *testing.T) {
	gray16 := image.NewGray16(image.Rect(0, 0, 1, 1))
	rgba64 := image.NewNRGBA64(image.Rect(0, 0, 1, 1))
	rgba64.Set(0, 0, color.NRGBA64{1, 2, 3, 4})
	for _, c := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"baseline gray JPEG, 48 MP", tinyJPEG(t, 0xC0, 8000, 6000, 0x11), true},
		{"progressive gray JPEG, 48 MP", tinyJPEG(t, 0xC2, 8000, 6000, 0x11), false},
		{"progressive gray JPEG, 16 MP", tinyJPEG(t, 0xC2, 4000, 4000, 0x11), true},
		{"16-bit gray PNG, 48 MP", tinyPNG(t, gray16, 8000, 6000), true},
		{"16-bit RGBA PNG, 48 MP", tinyPNG(t, rgba64, 8000, 6000), false},
		{"PNG over MaxPixels", tinyPNG(t, image.NewGray(image.Rect(0, 0, 1, 1)), 8000, 8000), false},
		{"PNG side over 65536", tinyPNG(t, image.NewGray(image.Rect(0, 0, 1, 1)), 70000, 1), false},
	} {
		_, err := probe(c.data)
		if c.ok && err != nil {
			t.Errorf("%s: rejected: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrPhotoTooLarge) {
			t.Errorf("%s: got %v, want ErrPhotoTooLarge", c.name, err)
		}
	}
}

func TestLoadRejectsBombBeforeDecoding(t *testing.T) {
	// 60 MP of progressive coefficients would be ~1 GB; the 600-byte file must be refused at once
	data := tinyJPEG(t, 0xC2, 7745, 7745, 0x11)
	if _, err := Load(data, DefaultParams()); !errors.Is(err, ErrPhotoTooLarge) {
		t.Fatalf("got %v, want ErrPhotoTooLarge", err)
	}
}

func TestLoadAllLimits(t *testing.T) {
	gray := image.NewGray(image.Rect(0, 0, 1, 1))
	big := tinyPNG(t, gray, 7000, 7000) // 49 MP each: header only, never decoded here
	_, err := LoadAll([][]byte{big, big, big, big}, DefaultParams())
	if !errors.Is(err, ErrPhotoTooLarge) || !strings.Contains(err.Error(), "in all") {
		t.Fatalf("4 x 49 MP: got %v, want the per-request limit", err)
	}
	bomb := tinyJPEG(t, 0xC2, 7745, 7745, 0x11)
	if _, err := LoadAll([][]byte{big, bomb}, DefaultParams()); !errors.Is(err, ErrPhotoTooLarge) {
		t.Fatalf("bomb as second photo: got %v", err)
	}
}

func TestWorkingSide(t *testing.T) {
	if s := workingSide([]header{{4096, 4096, "png"}}); s != MaxSide {
		t.Errorf("one photo: side %d, want MaxSide", s)
	}
	if s := workingSide([]header{{4000, 3000, "jpeg"}, {4000, 3000, "jpeg"}}); s != MaxSide {
		t.Errorf("two 12 MP photos: side %d, want MaxSide", s)
	}
	six := make([]header, 6)
	for i := range six {
		six[i] = header{8000, 6000, "jpeg"}
	}
	s := workingSide(six)
	sum := 0
	for _, h := range six {
		w, hh := shrunk(h.w, h.h, s)
		sum += w * hh
	}
	if s >= MaxSide || sum > MaxWorkingPixels {
		t.Errorf("six 48 MP photos: side %d keeps %d pixels (max %d)", s, sum, MaxWorkingPixels)
	}
}

func TestLoadAllMatchesLoad(t *testing.T) {
	data := jpegWithOrientation(t, 64, 48, 6)
	p := DefaultParams()
	p.RotationDeg = 30
	one, err := Load(data, p)
	if err != nil {
		t.Fatal(err)
	}
	all, err := LoadAll([][]byte{data, data}, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range all {
		if m.W != one.W || m.H != one.H || !bytes.Equal(m.Pix, one.Pix) {
			t.Fatal("LoadAll differs from Load")
		}
	}
}

// The RGBA64At fast path must give exactly what the generic color.NRGBAModel conversion gives.
func TestRGBA64FastPath(t *testing.T) {
	r := image.Rect(0, 0, 5, 3)
	pal := image.NewPaletted(r, color.Palette{color.NRGBA{10, 200, 30, 128}, color.RGBA{0, 0, 0, 0}, color.Gray{77}})
	cmyk := image.NewCMYK(r)
	n64 := image.NewNRGBA64(r)
	for i := range pal.Pix {
		pal.Pix[i] = uint8(i % 3)
	}
	for i := range cmyk.Pix {
		cmyk.Pix[i] = uint8(i * 37)
	}
	for i := range n64.Pix {
		n64.Pix[i] = uint8(i * 53)
	}
	for _, img := range []image.Image{pal, cmyk, n64} {
		read := pixelReader(img)
		for y := 0; y < 3; y++ {
			for x := 0; x < 5; x++ {
				want := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				if r, g, b := read(x, y); r != want.R || g != want.G || b != want.B {
					t.Fatalf("%T at %d,%d: %d,%d,%d want %v", img, x, y, r, g, b, want)
				}
			}
		}
	}
}
