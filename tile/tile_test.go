package tile

import (
	"image"
	"image/png"
	"math"
	"os"
	"testing"
)

func TestParseSVGPath(t *testing.T) {
	cases := []string{
		"M0 0L10 10Z",
		"m1,2 3,4 h5v-6 z",
		"M2.5-1.5.5.5l1e1-2E-1",
		"M10 10 C 20 20, 40 20, 50 10 S 80 0 90 10",
		"M10 80 Q 52.5 10, 95 80 T 180 80",
		"M20 14.5A8.5 8.5 0 1 1 9.5 4A7 7 0 0 0 20 14.5Z",
		"M12 2a10 10 0 100 20 10 10 0 100-20z",
	}
	for _, d := range cases {
		if _, err := ParseSVGPath(d); err != nil {
			t.Errorf("%q: %v", d, err)
		}
	}
	for _, d := range []string{"10 10", "M10", "M1 1 X3", "M0 0L1 1Z 5 5"} {
		if _, err := ParseSVGPath(d); err == nil {
			t.Errorf("%q: no error", d)
		}
	}
	// Implicit lineto after moveto, relative coordinates, closing.
	p := MustSVGPath("m1 1 2 0 0 2z")
	lines := p.flatten(identity)
	want := []Point{{1, 1}, {3, 1}, {3, 3}}
	if len(lines) != 1 || !lines[0].closed || len(lines[0].pts) != 3 {
		t.Fatalf("got %+v", lines)
	}
	for i, pt := range want {
		if lines[0].pts[i] != pt {
			t.Errorf("point %d = %v, want %v", i, lines[0].pts[i], pt)
		}
	}
}

func TestArcEndsWhereAsked(t *testing.T) {
	p := MustSVGPath("M0 0A5 5 0 0 1 10 0")
	pts := p.flatten(identity)[0].pts
	end := pts[len(pts)-1]
	if math.Abs(end.X-10) > 1e-6 || math.Abs(end.Y) > 1e-6 {
		t.Errorf("arc ends at %v", end)
	}
	// sweep=1 on screen goes clockwise, through y < 0 here.
	mid := pts[len(pts)/2]
	if mid.Y > -4.9 {
		t.Errorf("arc mid point %v, want y near -5", mid)
	}
}

func coverage(img *image.RGBA, r image.Rectangle) float64 {
	lit := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if img.RGBAAt(x, y).R > 128 {
				lit++
			}
		}
	}
	return float64(lit) / float64(r.Dx()*r.Dy())
}

func TestHoleCutByOppositeWinding(t *testing.T) {
	c := New(72)
	c.Icon(Icons["gear"], c.Bounds(), White)
	centre := image.Rect(33, 33, 39, 39)
	if got := coverage(c.Image(), centre); got > 0.05 {
		t.Errorf("gear hole is %.0f%% filled", got*100)
	}
	if got := coverage(c.Image(), image.Rect(36+14, 34, 36+17, 38)); got < 0.9 {
		t.Errorf("gear body is %.0f%% filled", got*100)
	}
}

func TestTextShrinksToFit(t *testing.T) {
	c := New(72)
	used := c.Text(Box(0, 0, 72, 20), "Android build", TextStyle{Size: 16, MinSize: 6})
	if used >= 16 || used < 6 {
		t.Errorf("used size %v", used)
	}
	if w := MeasureText(Bold, used, "Android build"); w > 72 {
		t.Errorf("text %vpx wide in a 72px box", w)
	}
	if got := ellipsize(Bold.Face(14), "a very long label indeed", 40); []rune(got)[len([]rune(got))-1] != '…' {
		t.Errorf("not ellipsized: %q", got)
	}
}

func TestBarFillsFraction(t *testing.T) {
	c := New(100)
	c.Bar(image.Rect(0, 40, 100, 60), 0.5, White, BarStyle{Radius: -1, Track: Black})
	if got := coverage(c.Image(), image.Rect(0, 40, 100, 60)); math.Abs(got-0.5) > 0.03 {
		t.Errorf("half bar covers %.2f", got)
	}
}

func TestGraphsSkipNaN(t *testing.T) {
	vals := []float64{10, math.NaN(), 20, math.Inf(1), 40}
	if lo, hi := (GraphStyle{}).scale(vals); lo != 0 || hi != 40 {
		t.Errorf("scale %v..%v, want 0..40", lo, hi)
	}
	if lo, hi := (GraphStyle{}).scale([]float64{math.NaN()}); lo != 0 || hi != 1 {
		t.Errorf("scale of no values %v..%v", lo, hi)
	}
	c := New(72)
	c.Fill(Black)
	c.Sparkline(image.Rect(0, 0, 72, 72), vals, GraphStyle{Color: White, Fill: Alpha(Black, 0)})
	if coverage(c.Image(), image.Rect(0, 0, 72, 72)) == 0 {
		t.Error("sparkline with a NaN draws nothing")
	}
	// the top value still reaches the top: the scale was not spoiled
	if coverage(c.Image(), image.Rect(66, 0, 72, 6)) == 0 {
		t.Error("last value not at the top")
	}
	c.Columns(image.Rect(0, 0, 72, 72), []float64{math.NaN(), math.Inf(-1)}, GraphStyle{})
}

func TestHistory(t *testing.T) {
	h := NewHistory(3)
	if _, ok := h.Last(); ok {
		t.Error("empty history has a last value")
	}
	for _, v := range []float64{1, 2, 3, 4} {
		h.Push(v)
	}
	got := h.Values()
	if len(got) != 3 || got[0] != 2 || got[2] != 4 {
		t.Errorf("values %v", got)
	}
	if v, _ := h.Last(); v != 4 {
		t.Errorf("last %v", v)
	}
}

func TestHex(t *testing.T) {
	if c := Hex("#1d6b35"); c.R != 0x1d || c.G != 0x6b || c.B != 0x35 || c.A != 255 {
		t.Errorf("got %v", c)
	}
	if c := Hex("#fff"); c != White {
		t.Errorf("short form: %v", c)
	}
	if _, err := ParseHex("#12345"); err == nil {
		t.Error("bad colour accepted")
	}
}

// TILE_GALLERY=/tmp/gallery.png go test ./tile -run Gallery writes every icon
// and widget to a PNG, for looking at.
func TestGallery(t *testing.T) {
	out := os.Getenv("TILE_GALLERY")
	if out == "" {
		t.Skip("set TILE_GALLERY to write the gallery")
	}
	var imgs []image.Image
	for _, name := range IconNames() {
		c := New(72)
		c.Fill(Panel)
		c.Icon(Icons[name], Box(16, 6, 40, 40), White)
		c.Text(Box(2, 50, 68, 18), name, TextStyle{Font: Regular, Size: 11, MinSize: 7, Color: Muted})
		imgs = append(imgs, c.Image())
	}
	wave := make([]float64, 58)
	for i := range wave {
		wave[i] = 50 + 40*math.Sin(float64(i)/6)
	}
	widgets := []func(c *Canvas){
		func(c *Canvas) {
			c.Fill(Green)
			c.Icon(Icons["monitor"], Box(22, 6, 28, 28), White)
			c.Text(Box(0, 36, 72, 16), "Windows", TextStyle{Size: 14, MinSize: 8})
			c.Text(Box(0, 52, 72, 14), "12%  3h", TextStyle{Font: Regular, Size: 11, Color: Dim})
		},
		func(c *Canvas) {
			c.Fill(Panel)
			c.Text(Box(0, 2, 72, 16), "CPU 34%", TextStyle{Size: 12, Color: Muted})
			c.Sparkline(Box(6, 20, 60, 46), wave, GraphStyle{Min: 0, Max: 100, Baseline: Track, Slots: 58})
		},
		func(c *Canvas) {
			c.Fill(Panel)
			c.Gauge(Box(6, 6, 60, 60), 0.62, Warn, GaugeStyle{})
			c.Text(Box(0, 24, 72, 24), "62°", TextStyle{Size: 18})
		},
		func(c *Canvas) {
			c.Fill(Panel)
			c.Text(Box(0, 4, 72, 16), "RAM", TextStyle{Size: 12, Color: Muted})
			c.Text(Box(0, 20, 72, 22), "20/92G", TextStyle{Size: 18, MinSize: 10})
			c.StackedBar(Box(6, 52, 60, 8), []Segment{{0.22, Good}, {0.05, Hex("#456")}}, BarStyle{})
		},
		func(c *Canvas) {
			c.Fill(Panel)
			c.Columns(Box(6, 8, 60, 56), wave[:20], GraphStyle{Color: Hex("#5b8def")})
		},
		func(c *Canvas) {
			c.Fill(Blue)
			c.Text(Box(0, 10, 72, 30), "Router\nbuild", TextStyle{Size: 14, MinSize: 8})
			c.Text(Box(0, 46, 72, 14), "shut down", TextStyle{Font: Regular, Size: 11})
			c.Bar(Box(6, 62, 60, 6), 0.6, White, BarStyle{Track: Hex("#0d2240")})
		},
		func(c *Canvas) {
			c.Fill(Black)
			for i, col := range []string{"#d04040", "#c98a1a", "#33aa99", "#5b8def"} {
				c.VBar(Box(8+i*15, 8, 10, 56), float64(i+1)/4.5, Hex(col), BarStyle{})
			}
		},
		func(c *Canvas) {
			c.Fill(Purple)
			c.Text(Box(4, 4, 64, 64), "A label far too long to fit", TextStyle{Font: Regular, Size: 12, MinSize: 9, Wrap: true})
		},
	}
	for _, draw := range widgets {
		c := New(72)
		draw(c)
		imgs = append(imgs, c.Image())
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, Grid(imgs, 8, 8, Hex("#2b2b2b"))); err != nil {
		t.Fatal(err)
	}
}
