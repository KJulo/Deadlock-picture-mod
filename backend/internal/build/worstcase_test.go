package build

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KJulo/Deadlock-picture-mod/backend/internal/mesh"
	"github.com/KJulo/Deadlock-picture-mod/backend/internal/photo"
)

// peakHeap runs fn while sampling HeapInuse every 200µs and returns the highest value seen above
// the level before fn (live data plus not yet collected garbage, i.e. what the process must hold).
func peakHeap(fn func()) (uint64, time.Duration) {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapInuse
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapInuse > base && m.HeapInuse-base > peak.Load() {
				peak.Store(m.HeapInuse - base)
			}
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	start := time.Now()
	fn()
	took := time.Since(start)
	close(stop)
	<-done
	return peak.Load(), took
}

// TestWorstCaseBuild measures the heaviest request the limits allow: six 25 MP JPEGs (150 MP in
// all = photo.MaxRequestPixels), rotated 45°, 32 seals, full relief and split roughness, for each
// kind of geometry. Needs the game files and BUILD_WORST_CASE=1 (slow, machine-specific numbers).
//
//	BUILD_WORST_CASE=1 go test ./internal/build -run TestWorstCaseBuild -v
func TestWorstCaseBuild(t *testing.T) {
	if os.Getenv("BUILD_WORST_CASE") == "" {
		t.Skip("BUILD_WORST_CASE not set")
	}
	tpl := loadTemplates(t)
	img := image.NewYCbCr(image.Rect(0, 0, 5000, 5000), image.YCbCrSubsampleRatio420)
	for i := range img.Y {
		img.Y[i] = uint8(i/5000/20 + i%5000/20) // smooth: six of them fit the 15 MB upload
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	photos := make([][]byte, 6)
	for i := range photos {
		photos[i] = buf.Bytes()
	}
	t.Logf("photo: 5000x5000 JPEG, %d KB, x6", buf.Len()>>10)
	if f := os.Getenv("BUILD_WORST_PHOTO"); f != "" { // e.g. a 60 MP 4:4:4 JPEG, alone
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		photos = [][]byte{data}
		t.Logf("photo: %s, %d KB, x1", f, len(data)>>10)
	}

	for _, shape := range []string{"sphere", "cube", mesh.MedallionsShape, mesh.OrnamentShape} {
		p := photo.DefaultParams()
		p.Shape, p.RotationDeg, p.Relief, p.RingDeg = shape, 45, 1, 30
		bg := 0.1
		p.BgRoughness = &bg
		if shape == mesh.MedallionsShape {
			p.Seals = make([]photo.Seal, 6)
			for i, d := range [][3]float64{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}} {
				p.Seals[i] = photo.Seal{Photo: i % len(photos), Dir: d, Center: [2]float64{0.5, 0.5}, Radius: 0.5}
			}
		} else {
			p.Seals = make([]photo.Seal, 32)
			for i := range p.Seals {
				p.Seals[i] = photo.Seal{Photo: i % len(photos), Dir: [3]float64{float64(i%3) - 1, float64(i%5) - 2, float64(i%7) - 3}, Center: [2]float64{0.5, 0.5}, Radius: 0.05}
			}
		}
		var res *Result
		var pak []byte
		var err error
		peak, took := peakHeap(func() {
			res, err = ModPhotos(tpl, photos, p)
			if err == nil {
				pak, err = res.VPK()
			}
		})
		if err != nil {
			t.Fatalf("%s: %v", shape, err)
		}
		t.Logf("%-10s peak heap %4d MB  %v  vpk %d KB (GOMAXPROCS %d)", shape, peak>>20, took.Round(time.Millisecond), len(pak)>>10, runtime.GOMAXPROCS(0))
	}
}
