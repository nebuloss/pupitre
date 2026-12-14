// Package tile draws key faces: text that fits its box, vector icons,
// graphs, bars and gauges, and images, antialiased, in pure Go.
//
//	c := tile.New(72)
//	c.Fill(tile.Green)
//	c.Icon(tile.Icons["power"], tile.Box(20, 6, 32, 32), tile.White)
//	c.Text(tile.Box(0, 44, 72, 24), "Windows", tile.TextStyle{Size: 14, MinSize: 8})
//	img := c.Image()
package tile

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/vector"
)

// Colours used by default and handy for status keys.
var (
	Black  = color.RGBA{0, 0, 0, 255}
	White  = color.RGBA{255, 255, 255, 255}
	Grey   = Hex("#202020")
	Muted  = Hex("#99aabb")
	Dim    = Hex("#e8e8e8")
	Green  = Hex("#1d6b35")
	Amber  = Hex("#9a5a00")
	Red    = Hex("#8b1a1a")
	Blue   = Hex("#1b3f73")
	Purple = Hex("#4b2a6b")
	Panel  = Hex("#101418")
	Good   = Hex("#33aa99")
	Warn   = Hex("#c98a1a")
	Bad    = Hex("#d04040")
	Track  = Hex("#2a3138")
)

// ParseHex reads "#rgb", "#rrggbb" or "#rrggbbaa".
func ParseHex(s string) (color.RGBA, error) {
	h := strings.TrimPrefix(s, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) == 6 {
		h += "ff"
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if len(h) != 8 || err != nil {
		return color.RGBA{}, fmt.Errorf("tile: bad colour %q", s)
	}
	// Alpha is premultiplied in color.RGBA.
	r, g, b, a := uint8(v>>24), uint8(v>>16), uint8(v>>8), uint8(v)
	return color.RGBA{premul(r, a), premul(g, a), premul(b, a), a}, nil
}

func premul(c, a uint8) uint8 { return uint8(uint16(c) * uint16(a) / 255) }

// Hex is ParseHex for constants; bad input gives magenta.
func Hex(s string) color.RGBA {
	c, err := ParseHex(s)
	if err != nil {
		return color.RGBA{255, 0, 255, 255}
	}
	return c
}

// Mix blends a towards b by t (0 gives a, 1 gives b).
func Mix(a, b color.Color, t float64) color.RGBA {
	t = math.Max(0, math.Min(1, t))
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	mix := func(x, y uint32) uint8 { return uint8((float64(x)*(1-t) + float64(y)*t) / 257) }
	return color.RGBA{mix(ar, br), mix(ag, bg), mix(ab, bb), mix(aa, ba)}
}

// Alpha returns c at opacity a (0 to 1).
func Alpha(c color.Color, a float64) color.RGBA {
	r, g, b, ca := c.RGBA()
	a = math.Max(0, math.Min(1, a))
	f := func(x uint32) uint8 { return uint8(float64(x) * a / 257) }
	return color.RGBA{f(r), f(g), f(b), f(ca)}
}

// Level picks Good, Warn or Bad for a value against two thresholds.
func Level(v, warn, crit float64) color.RGBA {
	switch {
	case v > crit:
		return Bad
	case v > warn:
		return Warn
	}
	return Good
}

// Box is image.Rect from a position and a size.
func Box(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

// Canvas is an image being drawn.
type Canvas struct {
	img *image.RGBA
	z   *vector.Rasterizer
}

// New returns a square canvas, filled black.
func New(size int) *Canvas { return NewRect(size, size) }

// NewRect returns a w x h canvas, filled black.
func NewRect(w, h int) *Canvas {
	c := &Canvas{img: image.NewRGBA(image.Rect(0, 0, w, h)), z: vector.NewRasterizer(w, h)}
	c.Fill(Black)
	return c
}

// Image returns the canvas's image (not a copy).
func (c *Canvas) Image() *image.RGBA { return c.img }

// Bounds returns the canvas rectangle, from (0, 0).
func (c *Canvas) Bounds() image.Rectangle { return c.img.Rect }

// Size returns the canvas width.
func (c *Canvas) Size() int { return c.img.Rect.Dx() }

// Fill paints the whole canvas.
func (c *Canvas) Fill(col color.Color) {
	draw.Draw(c.img, c.img.Rect, image.NewUniform(col), image.Point{}, draw.Src)
}

// FillRect paints a rectangle (pixel-aligned, no antialiasing).
func (c *Canvas) FillRect(r image.Rectangle, col color.Color) {
	draw.Draw(c.img, r.Intersect(c.img.Rect), image.NewUniform(col), image.Point{}, draw.Over)
}

func (c *Canvas) fillPolys(polys [][]Point, col color.Color) {
	if len(polys) == 0 {
		return
	}
	b := c.img.Rect
	c.z.Reset(b.Dx(), b.Dy())
	c.z.DrawOp = draw.Over
	for _, poly := range polys {
		for i, pt := range poly {
			if i == 0 {
				c.z.MoveTo(float32(pt.X), float32(pt.Y))
			} else {
				c.z.LineTo(float32(pt.X), float32(pt.Y))
			}
		}
		c.z.ClosePath()
	}
	c.z.Draw(c.img, b, image.NewUniform(col), image.Point{})
}

func (c *Canvas) fillPath(p *Path, t transform, col color.Color) {
	lines := p.flatten(t)
	polys := make([][]Point, len(lines))
	for i, l := range lines {
		polys[i] = l.pts
	}
	c.fillPolys(polys, col)
}

func (c *Canvas) strokePath(p *Path, t transform, width float64, col color.Color) {
	c.fillPolys(strokeOutline(p.flatten(t), width), col)
}

// FillPath fills p (in pixels).
func (c *Canvas) FillPath(p *Path, col color.Color) { c.fillPath(p, identity, col) }

// StrokePath draws p's outline width pixels wide, with round joins and caps.
func (c *Canvas) StrokePath(p *Path, width float64, col color.Color) {
	c.strokePath(p, identity, width, col)
}

// RoundRect fills a rectangle with rounded corners.
func (c *Canvas) RoundRect(r image.Rectangle, radius float64, col color.Color) {
	c.FillPath(NewPath().RoundRect(float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y), radius), col)
}

// StrokeRoundRect outlines a rectangle with rounded corners, inside r.
func (c *Canvas) StrokeRoundRect(r image.Rectangle, radius, width float64, col color.Color) {
	h := width / 2
	c.StrokePath(NewPath().RoundRect(float64(r.Min.X)+h, float64(r.Min.Y)+h, float64(r.Max.X)-h, float64(r.Max.Y)-h, radius), width, col)
}

// Circle fills a disc.
func (c *Canvas) Circle(cx, cy, r float64, col color.Color) {
	c.FillPath(NewPath().Circle(cx, cy, r), col)
}

// StrokeCircle draws a ring.
func (c *Canvas) StrokeCircle(cx, cy, r, width float64, col color.Color) {
	c.StrokePath(NewPath().Circle(cx, cy, r), width, col)
}

// Line draws a straight line with round caps.
func (c *Canvas) Line(x0, y0, x1, y1, width float64, col color.Color) {
	c.StrokePath(NewPath().MoveTo(x0, y0).LineTo(x1, y1), width, col)
}

// Polyline draws connected lines through pts.
func (c *Canvas) Polyline(pts []Point, width float64, col color.Color) {
	c.StrokePath(NewPath().Polyline(pts...), width, col)
}

// Polygon fills a polygon.
func (c *Canvas) Polygon(pts []Point, col color.Color) { c.FillPath(NewPath().Polygon(pts...), col) }

// DrawImage draws img scaled to fit inside r, keeping its aspect ratio, centred.
func (c *Canvas) DrawImage(img image.Image, r image.Rectangle) {
	b := img.Bounds()
	if b.Empty() || r.Empty() {
		return
	}
	s := math.Min(float64(r.Dx())/float64(b.Dx()), float64(r.Dy())/float64(b.Dy()))
	w, h := int(math.Round(float64(b.Dx())*s)), int(math.Round(float64(b.Dy())*s))
	dst := image.Rect(0, 0, w, h).Add(r.Min).Add(image.Pt((r.Dx()-w)/2, (r.Dy()-h)/2))
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(c.img, dst, img, b.Min, draw.Over)
		return
	}
	xdraw.CatmullRom.Scale(c.img, dst, img, b, xdraw.Over, nil)
}

// Grid lays images out in rows of cols, gap pixels apart, for previews.
func Grid(imgs []image.Image, cols, gap int, bg color.Color) *image.RGBA {
	if len(imgs) == 0 || cols <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	cw, ch := 0, 0
	for _, img := range imgs {
		if img != nil {
			cw, ch = max(cw, img.Bounds().Dx()), max(ch, img.Bounds().Dy())
		}
	}
	rows := (len(imgs) + cols - 1) / cols
	out := image.NewRGBA(image.Rect(0, 0, cols*cw+(cols+1)*gap, rows*ch+(rows+1)*gap))
	draw.Draw(out, out.Rect, image.NewUniform(bg), image.Point{}, draw.Src)
	for i, img := range imgs {
		if img == nil {
			continue
		}
		x, y := gap+(i%cols)*(cw+gap), gap+(i/cols)*(ch+gap)
		draw.Draw(out, img.Bounds().Sub(img.Bounds().Min).Add(image.Pt(x, y)), img, img.Bounds().Min, draw.Src)
	}
	return out
}
