package tools

import (
	"math"
	"testing"
)

// regioncap640: a model-supplied region width of math.MaxInt wrapped
// reg.X+reg.Width negative, so the sensitive-window disjoint proof
// returned true for a window overlapping the region.
func TestRegionCap640DisjointOverflow(t *testing.T) {
	huge := &region{X: 0, Y: 0, Width: math.MaxInt, Height: 100}
	if boxDisjointRegion(0, 0, 100, 100, huge) {
		t.Fatal("window inside huge region reported disjoint (overflow)")
	}
	hugeY := &region{X: 0, Y: 0, Width: 100, Height: math.MaxInt}
	if boxDisjointRegion(0, 0, 100, 100, hugeY) {
		t.Fatal("window inside huge-height region reported disjoint (overflow)")
	}
	// Helper-supplied box coords can wrap too.
	if boxDisjointRegion(math.MaxInt-10, 0, 100, 100, &region{X: 0, Y: 0, Width: 50, Height: 50}) == false {
		// box far right of region: genuinely disjoint, must stay true
		t.Fatal("far-away box should be disjoint")
	}
}

func TestRegionCap640ValidRegion(t *testing.T) {
	bad := []region{
		{X: 0, Y: 0, Width: math.MaxInt, Height: 100},
		{X: math.MaxInt, Y: 0, Width: 100, Height: 100},
		{X: 0, Y: 0, Width: 0, Height: 100},
		{X: -1, Y: 0, Width: 100, Height: 100},
		{X: 0, Y: 0, Width: maxRegionCoord640 + 1, Height: 100},
	}
	for _, r := range bad {
		if validRegion640(&r) {
			t.Fatalf("region %+v accepted, want rejected", r)
		}
	}
	// Innocents: normal crop and a wide multi-monitor span stay valid.
	good := []region{
		{X: 0, Y: 0, Width: 1920, Height: 1080},
		{X: 7680, Y: 0, Width: 7680, Height: 4320},
		{X: 100, Y: 50, Width: 1, Height: 1},
	}
	for _, r := range good {
		if !validRegion640(&r) {
			t.Fatalf("region %+v rejected, want accepted", r)
		}
	}
	// Innocent disjoint behaviour unchanged: touching edges disjoint,
	// overlap not disjoint.
	reg := &region{X: 100, Y: 100, Width: 200, Height: 200}
	if !boxDisjointRegion(0, 0, 100, 100, reg) {
		t.Fatal("touching-edge box should be disjoint")
	}
	if boxDisjointRegion(150, 150, 100, 100, reg) {
		t.Fatal("overlapping box reported disjoint")
	}
}
