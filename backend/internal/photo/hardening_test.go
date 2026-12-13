package photo

import (
	"errors"
	"math"
	"testing"
)

func TestParallelRowsPanicReachesCaller(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("panic in a worker was swallowed")
		}
	}()
	parallelRows(64, func(y0, y1 int) {
		if y0 == 0 {
			panic("boom")
		}
	})
}

func TestSampleBilinearNaN(t *testing.T) {
	m := &RGB{2, 2, []uint8{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}
	got := sampleBilinear(m, math.NaN(), math.Inf(-1))
	if got != [3]float64{1, 2, 3} {
		t.Fatalf("got %v", got)
	}
}

func TestValidateRejectsHugeSealDirection(t *testing.T) {
	p := DefaultParams()
	p.Seals = []Seal{{Dir: [3]float64{1e200, 0, 0}, Center: [2]float64{0.5, 0.5}, Radius: 0.5}}
	if err := p.Validate(); !errors.Is(err, ErrBadParams) {
		t.Fatalf("got %v", err)
	}
	p.Seals[0].Dir = [3]float64{3, 4, 0}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}
