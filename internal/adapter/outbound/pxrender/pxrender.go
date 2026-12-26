// Package pxrender draws text lines as grayscale PNG pages with the 7x13
// bitmap font of golang.org/x/image (tokensaver.TextImager).
package pxrender

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
)

// Renderer implements tokensaver.TextImager.
type Renderer struct{}

var _ tokensaver.TextImager = Renderer{}

var face = basicfont.Face7x13

func (Renderer) CanDraw(r rune) bool {
	_, ok := face.GlyphAdvance(r)
	return ok
}

func (Renderer) RenderPNG(lines []string, cols int) ([]byte, int, int, error) {
	w := cols*face.Advance + 8
	h := len(lines)*face.Height + 8
	img := image.NewGray(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.NewUniform(color.Black), Face: face}
	for i, l := range lines {
		d.Dot = fixed.P(4, 4+i*face.Height+face.Ascent)
		d.DrawString(l)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), w, h, nil
}
