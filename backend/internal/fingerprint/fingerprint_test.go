package fingerprint

import (
	"image"
	"image/color"
	"testing"
)

// quadrants paints four distinct fields. The pattern is scale invariant, so
// the same picture at two sizes must give the same hash.
func quadrants(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var c color.RGBA
			switch {
			case x < w/2 && y < h/2:
				c = color.RGBA{R: 20, G: 20, B: 20, A: 255}
			case x >= w/2 && y < h/2:
				c = color.RGBA{R: 230, G: 230, B: 230, A: 255}
			case x < w/2:
				c = color.RGBA{R: 90, G: 90, B: 90, A: 255}
			default:
				c = color.RGBA{R: 170, G: 170, B: 170, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func TestOfIsStableAndScaleInvariant(t *testing.T) {
	small := Of(quadrants(32, 24))
	large := Of(quadrants(320, 240))
	if small == "" {
		t.Fatal("a decoded image must have a fingerprint")
	}
	if small != large {
		t.Fatalf("the same picture at two sizes = %s and %s", small, large)
	}
	if got := Of(quadrants(32, 24)); got != small {
		t.Fatalf("fingerprint is not deterministic: %s != %s", got, small)
	}
}

func TestOfEmptyImage(t *testing.T) {
	if got := Of(nil); got != "" {
		t.Fatalf("nil image = %q, want empty", got)
	}
	if got := Of(image.NewRGBA(image.Rect(0, 0, 0, 0))); got != "" {
		t.Fatalf("empty image = %q, want empty", got)
	}
}

func TestDistance(t *testing.T) {
	a := Of(quadrants(32, 24))
	b := Of(quadrants(64, 48))
	if d := Distance(a, b); d != 0 {
		t.Fatalf("distance of a hash to itself = %d", d)
	}
	// One flipped bit is exactly one step away.
	one := "0000000000000001"
	if d := Distance("0000000000000000", one); d != 1 {
		t.Fatalf("distance of one flipped bit = %d", d)
	}
	if d := Distance("", ""); d != Size {
		t.Fatalf("missing hashes must be maximally distant, got %d", d)
	}
	if d := Distance("not-a-hash", a); d != Size {
		t.Fatalf("unreadable hash must be maximally distant, got %d", d)
	}
}
