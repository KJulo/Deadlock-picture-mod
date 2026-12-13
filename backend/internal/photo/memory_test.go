package photo

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// peakHeap runs fn while sampling the heap and returns the highest HeapInuse seen above the
// level before fn, and how long fn took. It is coarse (sampled every 200µs) but good enough to
// size the server's memory.
func peakHeap(fn func()) (peak uint64, took time.Duration) {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapInuse
	var max atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapInuse > base && m.HeapInuse-base > max.Load() {
				max.Store(m.HeapInuse - base)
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
	took = time.Since(start)
	close(stop)
	<-done
	return max.Load(), took
}

// TestDecodeMemory measures Load on the worst-case files in $PHOTO_MEM_FIXTURES (generated with
// vips/magick: 60 MP progressive / baseline / CMYK JPEG, 8- and 16-bit PNG, WebP, GIF). Skipped
// when the variable is unset, since the files are large and machine-specific.
//
//	PHOTO_MEM_FIXTURES=/path/to/fx go test ./internal/photo -run TestDecodeMemory -v
func TestDecodeMemory(t *testing.T) {
	dir := os.Getenv("PHOTO_MEM_FIXTURES")
	if dir == "" {
		t.Skip("PHOTO_MEM_FIXTURES not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.*"))
	p := DefaultParams()
	p.RotationDeg = 45 // worst case: the canvas grows ~2x
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var loadErr error
		peak, took := peakHeap(func() { _, loadErr = Load(data, p) })
		t.Logf("%-16s %6d KB file  peak heap %5d MB  %v  err=%v", filepath.Base(f), len(data)>>10, peak>>20, took.Round(time.Millisecond), loadErr)
	}
}
