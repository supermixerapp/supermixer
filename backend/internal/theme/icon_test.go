package theme

import (
	"bytes"
	"image/png"
	"testing"
)

func TestAppIconPNG(t *testing.T) {
	p, err := Derive("#0019A8")
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{180, 192, 512} {
		img, err := png.Decode(bytes.NewReader(p.AppIconPNG(size)))
		if err != nil {
			t.Fatalf("%d: %v", size, err)
		}
		if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
			t.Fatalf("%d: bounds %v", size, b)
		}
		hex := func(x, y int) string {
			r, g, b, _ := img.At(x, y).RGBA()
			return RGB{float64(r) / 0xffff, float64(g) / 0xffff, float64(b) / 0xffff}.Hex()
		}
		// The corners are the brand colour; the middle of the tallest bar
		// (x 11–13 of 24, so the icon's centre) is the brand's text colour.
		if got := hex(0, 0); got != "#0019a8" {
			t.Errorf("%d: corner %s", size, got)
		}
		if got, want := hex(size/2, size/2), p.BrandForeground.Hex(); got != want {
			t.Errorf("%d: centre %s, want %s", size, got, want)
		}
		// Between the bars (x 10 of 24) is background again.
		if got := hex(int(0.2*float64(size)+10*0.6*float64(size)/24), size/2); got != "#0019a8" {
			t.Errorf("%d: gap %s", size, got)
		}
	}
}
