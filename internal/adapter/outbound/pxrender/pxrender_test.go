package pxrender

import (
	"bytes"
	"image/png"
	"os"
	"testing"
)

func TestRenderPNG(t *testing.T) {
	r := Renderer{}
	if !r.CanDraw('a') || !r.CanDraw('~') || r.CanDraw('日') {
		t.Fatal("glyph coverage")
	}
	lines := []string{"func main() {", "    fmt.Println(\"hello, pxpipe\") // 0123456789", "}"}
	data, w, h, err := r.RenderPNG(lines, 160)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != w || img.Bounds().Dy() != h || w != 160*7+8 || h != 3*13+8 {
		t.Fatalf("%v %dx%d", err, w, h)
	}
	if out := os.Getenv("PXRENDER_SAMPLE"); out != "" {
		os.WriteFile(out, data, 0o644)
	}
}
