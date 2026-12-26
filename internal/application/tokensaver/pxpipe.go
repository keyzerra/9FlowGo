package tokensaver

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"
)

// TextImager is the driven port that draws monospace text as PNG.
type TextImager interface {
	// CanDraw reports whether the font has a glyph for r.
	CanDraw(r rune) bool
	// RenderPNG draws lines (each at most cols characters) on one page.
	RenderPNG(lines []string, cols int) (data []byte, width, height int, err error)
}

// Pxpipe is a Go reimplementation of the pxpipe idea: bulky text context in
// a Claude-format body (tool results and earlier user text) is rendered as
// dense monospace PNG pages. Images are billed by pixels (~pixels/750
// tokens), so a page of text costs far fewer tokens than the text itself.
//
// Only text the model is shown as context is imaged: tool_result contents
// and text blocks of user turns other than the last one. The latest user
// instruction, system prompt and assistant turns stay text. A block is
// left alone when much of it cannot be drawn with the bitmap font
// (non-Latin scripts), so meaning is never lost to "?" glyphs.

const (
	pxCols = 160 // maximum characters per line
	// Page limits: Claude downscales images above ~1.15 megapixels or 1568
	// px on a side, which would blur the text, so pages stay below both.
	pxMaxPixels     = 1_150_000
	pxMaxSide       = 1568
	pxGlyphW        = 7 // TextImager cell size (7x13 bitmap font) and margin
	pxGlyphH        = 13
	pxMargin        = 8
	pxBlockMinChars = 2000 // smaller blocks are not worth an image
	pxMaxImages     = 40   // per request
	pxMaxUndrawable = 0.02 // share of runes the font cannot draw
)

// PxpipeInfo describes what was imaged.
type PxpipeInfo struct {
	ImageCount  int
	ImagedChars int
	ImagePixels int
	ImageBytes  int
}

// ApplyPxpipe images bulky text in body (Claude Messages format) in place. It
// reports what changed; a zero ImageCount means the body was not modified.
func ApplyPxpipe(body map[string]any, im TextImager) PxpipeInfo {
	var info PxpipeInfo
	px := pxCtx{im: im, info: &info}
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return info
	}
	lastUser := -1
	for i, m := range msgs {
		if mm, _ := m.(map[string]any); mm != nil && mm["role"] == "user" {
			lastUser = i
		}
	}
	for i, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm == nil || mm["role"] != "user" {
			continue
		}
		// A string content is plain user text.
		if txt, ok := mm["content"].(string); ok {
			if i != lastUser {
				if blocks := px.render(txt, nil); blocks != nil {
					mm["content"] = blocks
				}
			}
			continue
		}
		blocks, _ := mm["content"].([]any)
		var out []any
		changed := false
		for _, b := range blocks {
			bm, _ := b.(map[string]any)
			switch {
			case bm == nil:
			case bm["type"] == "tool_result":
				if px.toolResult(bm) {
					changed = true
				}
			case bm["type"] == "text" && i != lastUser:
				if txt, _ := bm["text"].(string); txt != "" {
					if imgs := px.render(txt, bm["cache_control"]); imgs != nil {
						out = append(out, imgs...)
						changed = true
						continue
					}
				}
			}
			out = append(out, b)
		}
		if changed {
			mm["content"] = out
		}
	}
	return info
}

type pxCtx struct {
	im   TextImager
	info *PxpipeInfo
}

// toolResult images the text of a tool_result (string or text blocks).
func (px pxCtx) toolResult(tr map[string]any) bool {
	if tr["is_error"] == true {
		return false // keep errors readable as text
	}
	switch c := tr["content"].(type) {
	case string:
		if imgs := px.render(c, nil); imgs != nil {
			tr["content"] = imgs
			return true
		}
	case []any:
		var out []any
		changed := false
		for _, b := range c {
			bm, _ := b.(map[string]any)
			if bm != nil && bm["type"] == "text" {
				if txt, _ := bm["text"].(string); txt != "" {
					if imgs := px.render(txt, bm["cache_control"]); imgs != nil {
						out = append(out, imgs...)
						changed = true
						continue
					}
				}
			}
			out = append(out, b)
		}
		if changed {
			tr["content"] = out
			return true
		}
	}
	return false
}

// pxWrap expands tabs, drops control characters and hard-wraps to pxCols.
// It reports the share of runes the font cannot draw.
func (px pxCtx) wrap(text string) ([]string, float64) {
	var lines []string
	total, bad := 0, 0
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		var b strings.Builder
		col := 0
		flush := func() { lines = append(lines, b.String()); b.Reset(); col = 0 }
		for _, r := range raw {
			total++
			switch {
			case r == '\t':
				n := 4 - col%4
				for k := 0; k < n; k++ {
					if col == pxCols {
						flush()
					}
					b.WriteByte(' ')
					col++
				}
				continue
			case r < 0x20 || r == 0x7f:
				continue
			}
			if !px.im.CanDraw(r) {
				bad++
				r = '?'
			}
			if col == pxCols {
				flush()
			}
			b.WriteRune(r)
			col++
		}
		flush()
	}
	if total == 0 {
		return lines, 0
	}
	return lines, float64(bad) / float64(total)
}

type page struct{ from, to, cols int }

// paginate packs lines into pages as tall as the pixel budget allows; each
// page is as wide as its longest line (short code lines waste no pixels).
func paginate(lines []string) []page {
	var out []page
	for i := 0; i < len(lines); {
		p := page{from: i, cols: 1}
		for i < len(lines) {
			cols := max(p.cols, utf8.RuneCountInString(lines[i]))
			w := cols*pxGlyphW + pxMargin
			h := (i-p.from+1)*pxGlyphH + pxMargin
			if i > p.from && (w*h > pxMaxPixels || h > pxMaxSide) {
				break
			}
			p.cols = cols
			i++
		}
		p.to = i
		out = append(out, p)
	}
	return out
}

// render turns text into image blocks, or nil when it should stay text.
func (px pxCtx) render(text string, cacheControl any) []any {
	info := px.info
	if utf8.RuneCountInString(text) < pxBlockMinChars || info.ImageCount >= pxMaxImages {
		return nil
	}
	lines, undrawable := px.wrap(text)
	if undrawable > pxMaxUndrawable {
		return nil
	}
	pages := paginate(lines)
	if info.ImageCount+len(pages) > pxMaxImages {
		return nil
	}
	var blocks []any
	pixels, bytesN := 0, 0
	for _, pg := range pages {
		data, w, h, err := px.im.RenderPNG(lines[pg.from:pg.to], pg.cols)
		if err != nil {
			return nil
		}
		pixels += w * h
		bytesN += len(data)
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(data)}})
	}
	// Images must cost fewer tokens than the text, or there is no point.
	if pixels/750 >= jsLen(text)/4 {
		return nil
	}
	note := map[string]any{"type": "text", "text": fmt.Sprintf(
		"[pxpipe: the %d characters of text above were rendered as %d image(s), %d columns per line; read them as text]",
		jsLen(text), len(blocks), pxCols)}
	if cacheControl != nil {
		note["cache_control"] = cacheControl
	}
	info.ImageCount += len(blocks)
	info.ImagedChars += jsLen(text)
	info.ImagePixels += pixels
	info.ImageBytes += bytesN
	return append(blocks, note)
}
