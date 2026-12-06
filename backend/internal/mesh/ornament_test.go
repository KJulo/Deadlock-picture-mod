package mesh

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestOrnamentGeometryFitsEveryLOD(t *testing.T) {
	budgets := [][2]int{{6084, 17997}, {3196, 9000}, {1531, 3576}, {1444, 3264}} // vmdl.LODs
	const radius = 6.3
	scale, dz := OrnamentFit(radius)
	for _, b := range budgets {
		buf, err := OrnamentGeometry(radius)(b[0], b[1], UVSnorm, nil)
		if err != nil {
			t.Fatal(err)
		}
		if buf.Verts > b[0] || 3*buf.Tris > b[1] || len(buf.Vertices) != b[0]*VertexSize || len(buf.Indices) != b[1] {
			t.Fatalf("budget %v: %d verts, %d tris", b, buf.Verts, buf.Tris)
		}
		// most of the budget goes to the sphere, which carries the photo
		if g := buf.Grid; g.Triangles() < buf.Tris*3/4 {
			t.Errorf("budget %v: sphere has only %d of %d triangles", b, g.Triangles(), buf.Tris)
		}
		le := binary.LittleEndian
		pos := func(i uint32) Vec3 {
			v := buf.Vertices[int(i)*VertexSize:]
			var p Vec3
			for c := 0; c < 3; c++ {
				p[c] = float64(math.Float32frombits(le.Uint32(v[4*c:])))
			}
			return p
		}
		uvAt := func(i uint32) (float64, float64) {
			v := buf.Vertices[int(i)*VertexSize:]
			return float64(int16(le.Uint16(v[12:]))) / 32767, float64(int16(le.Uint16(v[14:]))) / 32767
		}
		// inside the original container's bounds (+-6.34)
		for i := 0; i < buf.Verts; i++ {
			for c, x := range pos(uint32(i)) {
				if math.Abs(x) > radius+1e-4 {
					t.Fatalf("budget %v: vertex %d axis %d at %g, outside +-%g", b, i, c, x, radius)
				}
			}
		}
		// every triangle faces outward: away from the sphere centre on the sphere, away from the
		// axis on the cap and rim sides, up on their top disks, away from the tube on the loop
		sphereC := Vec3{0, 0, dz * scale}
		loopC := Vec3{0, 0, (ornLoopZ + dz) * scale}
		sphereTris := buf.Grid.Triangles()
		for n := 0; n < buf.Tris; n++ {
			ia, ib, ic := buf.Indices[3*n], buf.Indices[3*n+1], buf.Indices[3*n+2]
			a, bb, c := pos(ia), pos(ib), pos(ic)
			cr := bb.Sub(a).Cross(c.Sub(a))
			if cr.Dot(cr) < 1e-12 {
				continue // the UV sphere's pole rows are degenerate by design
			}
			m := a.Add(bb).Add(c).Scale(1.0 / 3)
			var out Vec3
			switch {
			case n < sphereTris:
				out = m.Sub(sphereC)
			case onLoop(m, loopC, scale):
				// loop: away from the tube centre (the ring point nearest m)
				r := Vec3{m[0], 0, m[2] - loopC[2]}.Normalize().Scale(ornLoopMajor * scale)
				out = m.Sub(loopC.Add(r))
			default: // cap or rim
				if math.Abs(cr.Normalize()[2]) > 0.9 {
					out = Vec3{0, 0, 1}
				} else {
					out = Vec3{m[0], m[1], 0}
				}
			}
			if cr.Dot(out) <= 0 {
				t.Fatalf("budget %v: triangle %d faces inward", b, n)
			}
			// the gold parts sample only the gold band
			if n >= sphereTris {
				for _, i := range []uint32{ia, ib, ic} {
					if _, v := uvAt(i); v < 0 || v > OrnamentGoldRows+1e-4 {
						t.Fatalf("budget %v: gold triangle %d has v=%g outside the band", b, n, v)
					}
				}
			}
		}
	}
}

// onLoop: m lies on the loop's tube surface (its distance to the ring circle is the tube radius).
func onLoop(m, loopC Vec3, scale float64) bool {
	ring := math.Hypot(m[0], m[2]-loopC[2]) - ornLoopMajor*scale // radial offset from the ring
	d := math.Hypot(ring, m[1])
	return math.Abs(d-ornLoopMinor*scale) < 0.35*ornLoopMinor*scale
}
