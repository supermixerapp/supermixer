package theme

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// graphicEqBars are graphicEqPath's five bars, as x0, y0, x1, y1 in its
// 24-unit box. Keep them in step with the path.
var graphicEqBars = [][4]float64{
	{3, 10, 5, 14},
	{7, 6, 9, 18},
	{11, 2, 13, 22},
	{15, 6, 17, 18},
	{19, 10, 21, 14},
}

// AppIconPNG renders the app icon as a size×size PNG, for home screens and
// installed apps: the mark in the brand's text colour on a solid brand
// square. The mark's 24-unit box fills the middle 60%, inside the safe zone
// of maskable icons (Android crops them to a circle) and clear of the
// corners iOS rounds. Edges are anti-aliased by each pixel's coverage.
func (p *Palette) AppIconPNG(size int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg, fg := p.Brand, p.BrandForeground
	scale := 0.6 * float64(size) / 24
	offset := 0.2 * float64(size)
	overlap := func(a0, a1, b0, b1 float64) float64 {
		return math.Max(0, math.Min(a1, b1)-math.Max(a0, b0))
	}
	for y := range size {
		for x := range size {
			cover := 0.0
			for _, b := range graphicEqBars {
				cover += overlap(float64(x), float64(x+1), offset+b[0]*scale, offset+b[2]*scale) *
					overlap(float64(y), float64(y+1), offset+b[1]*scale, offset+b[3]*scale)
			}
			cover = math.Min(cover, 1)
			mix := func(a, b float64) uint8 { return uint8(math.Round(clamp01(a+(b-a)*cover) * 255)) }
			img.SetNRGBA(x, y, color.NRGBA{R: mix(bg.R, fg.R), G: mix(bg.G, fg.G), B: mix(bg.B, fg.B), A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img) // writing to memory can't fail
	return buf.Bytes()
}
