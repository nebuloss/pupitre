package tile

import (
	"image"
	"image/color"
	"math"
	"sync"
)

// Segment is one coloured part of a stacked bar; Value is a fraction of the
// whole bar.
type Segment struct {
	Value float64
	Color color.Color
}

// BarStyle says how bars look. The zero value is a rounded bar on the
// default track.
type BarStyle struct {
	Track  color.Color // background; nil: Track
	Radius float64     // corner radius; 0: half the bar's thickness; <0: square
}

func (s BarStyle) radius(r image.Rectangle) float64 {
	if s.Radius < 0 {
		return 0
	}
	if s.Radius == 0 {
		return float64(min(r.Dx(), r.Dy())) / 2
	}
	return s.Radius
}

func (s BarStyle) track() color.Color {
	if s.Track == nil {
		return Track
	}
	return s.Track
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(0, math.Min(1, v))
}

// Bar draws a horizontal bar filled to frac (0 to 1) from the left.
func (c *Canvas) Bar(r image.Rectangle, frac float64, col color.Color, st BarStyle) {
	c.StackedBar(r, []Segment{{frac, col}}, st)
}

// StackedBar draws segments one after another from the left.
func (c *Canvas) StackedBar(r image.Rectangle, segs []Segment, st BarStyle) {
	rad := st.radius(r)
	x0, y0, x1, y1 := float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)
	c.FillPath(NewPath().RoundRect(x0, y0, x1, y1, rad), st.track())
	// Clip the segments to the rounded track by drawing each as the track
	// shape intersected with its span: a rounded track, cut on the sides.
	x := x0
	for _, s := range segs {
		w := clamp01(s.Value) * (x1 - x0)
		w = math.Min(w, x1-x)
		if w <= 0 {
			continue
		}
		c.fillClipped(NewPath().RoundRect(x0, y0, x1, y1, rad), x, x+w, s.Color)
		x += w
	}
}

// VBar draws a vertical bar filled to frac from the bottom.
func (c *Canvas) VBar(r image.Rectangle, frac float64, col color.Color, st BarStyle) {
	rad := st.radius(r)
	x0, y0, x1, y1 := float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)
	track := NewPath().RoundRect(x0, y0, x1, y1, rad)
	c.FillPath(track, st.track())
	h := clamp01(frac) * (y1 - y0)
	if h > 0 {
		c.fillClippedY(track, y1-h, y1, col)
	}
}

// fillClipped fills p only between x = from and x = to.
func (c *Canvas) fillClipped(p *Path, from, to float64, col color.Color) {
	var polys [][]Point
	for _, l := range p.flatten(identity) {
		if poly := clipX(l.pts, from, to); len(poly) > 2 {
			polys = append(polys, poly)
		}
	}
	c.fillPolys(polys, col)
}

func (c *Canvas) fillClippedY(p *Path, from, to float64, col color.Color) {
	var polys [][]Point
	for _, l := range p.flatten(identity) {
		swapped := make([]Point, len(l.pts))
		for i, pt := range l.pts {
			swapped[i] = Point{pt.Y, pt.X}
		}
		poly := clipX(swapped, from, to)
		for i, pt := range poly {
			poly[i] = Point{pt.Y, pt.X}
		}
		if len(poly) > 2 {
			polys = append(polys, poly)
		}
	}
	c.fillPolys(polys, col)
}

// clipX clips a polygon to from <= x <= to (Sutherland-Hodgman).
func clipX(poly []Point, from, to float64) []Point {
	edge := func(in []Point, inside func(Point) bool, cross func(a, b Point) Point) []Point {
		var out []Point
		for i := range in {
			a, b := in[i], in[(i+1)%len(in)]
			ia, ib := inside(a), inside(b)
			if ia {
				out = append(out, a)
			}
			if ia != ib {
				out = append(out, cross(a, b))
			}
		}
		return out
	}
	at := func(x float64) func(a, b Point) Point {
		return func(a, b Point) Point {
			t := (x - a.X) / (b.X - a.X)
			return Point{x, a.Y + t*(b.Y-a.Y)}
		}
	}
	poly = edge(poly, func(p Point) bool { return p.X >= from }, at(from))
	if len(poly) == 0 {
		return nil
	}
	return edge(poly, func(p Point) bool { return p.X <= to }, at(to))
}

// GraphStyle says how Sparkline and Columns draw. The zero value autoscales
// and draws a Good line over a translucent fill.
type GraphStyle struct {
	// Min and Max are the values at the bottom and top. When equal, the
	// graph scales to its data (from 0 when no value is negative).
	Min, Max  float64
	Color     color.Color // line or columns; nil: Good
	Fill      color.Color // area under the line; nil: Color at 35%; use Alpha(c, 0) for none
	LineWidth float64     // 0: 1.5
	Baseline  color.Color // line along the bottom; nil: none
	// Slots is the number of samples the width holds; fewer values are drawn
	// against the right edge, so a filling history scrolls in. 0: len(values).
	Slots int
}

func (g GraphStyle) scale(values []float64) (lo, hi float64) {
	lo, hi = g.Min, g.Max
	if lo != hi {
		return lo, hi
	}
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, v := range values {
		if finite(v) {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	if math.IsInf(lo, 1) {
		return 0, 1 // nothing to scale to
	}
	if lo >= 0 {
		lo = 0
	}
	if hi <= lo {
		hi = lo + 1
	}
	return lo, hi
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func (g GraphStyle) color() color.Color {
	if g.Color == nil {
		return Good
	}
	return g.Color
}

// Sparkline draws values as a line over a filled area, oldest on the left.
// NaN and infinite values are left out.
func (c *Canvas) Sparkline(r image.Rectangle, values []float64, g GraphStyle) {
	x0, y0, x1, y1 := float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)
	if g.Baseline != nil {
		c.Line(x0, y1-0.5, x1, y1-0.5, 1, g.Baseline)
	}
	if len(values) == 0 {
		return
	}
	slots := max(g.Slots, len(values))
	lo, hi := g.scale(values)
	lw := g.LineWidth
	if lw <= 0 {
		lw = 1.5
	}
	step := (x1 - x0) / float64(max(1, slots-1))
	start := x1 - float64(len(values)-1)*step
	pts := make([]Point, 0, len(values))
	for i, v := range values {
		if !finite(v) {
			continue
		}
		f := clamp01((v - lo) / (hi - lo))
		pts = append(pts, Point{start + float64(i)*step, y1 - lw/2 - f*(y1-y0-lw)})
	}
	if len(pts) == 0 {
		return
	}
	if len(pts) == 1 {
		pts = append([]Point{{pts[0].X - 1, pts[0].Y}}, pts...)
	}
	fill := g.Fill
	if fill == nil {
		fill = Alpha(g.color(), 0.35)
	}
	area := append([]Point{{pts[0].X, y1}}, pts...)
	area = append(area, Point{pts[len(pts)-1].X, y1})
	c.Polygon(area, fill)
	c.Polyline(pts, lw, g.color())
}

// Columns draws values as a bar chart, oldest on the left. NaN and infinite
// values leave a gap.
func (c *Canvas) Columns(r image.Rectangle, values []float64, g GraphStyle) {
	x0, y0, x1, y1 := float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)
	if g.Baseline != nil {
		c.Line(x0, y1-0.5, x1, y1-0.5, 1, g.Baseline)
	}
	if len(values) == 0 {
		return
	}
	slots := max(g.Slots, len(values))
	lo, hi := g.scale(values)
	w := (x1 - x0) / float64(slots)
	gap := math.Min(1, w/4)
	start := x1 - float64(len(values))*w
	var polys [][]Point
	for i, v := range values {
		h := clamp01((v-lo)/(hi-lo)) * (y1 - y0)
		if h <= 0 || !finite(v) {
			continue
		}
		a := start + float64(i)*w
		polys = append(polys, []Point{{a, y1 - h}, {a + w - gap, y1 - h}, {a + w - gap, y1}, {a, y1}})
	}
	c.fillPolys(polys, g.color())
}

// GaugeStyle says how Gauge draws. The zero value is a 270° arc open at the
// bottom on the default track.
type GaugeStyle struct {
	Width float64     // ring thickness; 0: a sixth of the radius plus one
	Track color.Color // nil: Track
	Sweep float64     // degrees covered by a full gauge; 0: 270
}

// Gauge draws an arc gauge filled to frac, inside r.
func (c *Canvas) Gauge(r image.Rectangle, frac float64, col color.Color, st GaugeStyle) {
	sweep := st.Sweep
	if sweep <= 0 || sweep > 360 {
		sweep = 270
	}
	rad := float64(min(r.Dx(), r.Dy())) / 2
	w := st.Width
	if w <= 0 {
		w = rad/6 + 1
	}
	cx, cy := float64(r.Min.X+r.Max.X)/2, float64(r.Min.Y+r.Max.Y)/2
	ring := rad - w/2
	start := math.Pi/2 + (2*math.Pi-sweep*math.Pi/180)/2 // the gap is centred at the bottom
	if sweep == 360 {
		start = -math.Pi / 2 // a full ring fills clockwise from the top
	}
	full := sweep * math.Pi / 180
	track := st.Track
	if track == nil {
		track = Track
	}
	c.StrokePath(NewPath().Arc(cx, cy, ring, start, start+full), w, track)
	if f := clamp01(frac); f > 0 {
		c.StrokePath(NewPath().Arc(cx, cy, ring, start, start+full*f), w, col)
	}
}

// History is a fixed-size series of samples for graphs, safe for concurrent
// use: one goroutine can Push while another draws.
type History struct {
	mu   sync.Mutex
	vals []float64
	next int
	full bool
}

// NewHistory holds the last n samples.
func NewHistory(n int) *History { return &History{vals: make([]float64, max(1, n))} }

// Push adds a sample, dropping the oldest when full.
func (h *History) Push(v float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.vals[h.next] = v
	h.next = (h.next + 1) % len(h.vals)
	if h.next == 0 {
		h.full = true
	}
}

// Values returns the samples, oldest first.
func (h *History) Values() []float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.full {
		return append([]float64(nil), h.vals[:h.next]...)
	}
	return append(append([]float64(nil), h.vals[h.next:]...), h.vals[:h.next]...)
}

// Last returns the newest sample.
func (h *History) Last() (float64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.full && h.next == 0 {
		return 0, false
	}
	return h.vals[(h.next-1+len(h.vals))%len(h.vals)], true
}

// Cap returns how many samples the history holds when full.
func (h *History) Cap() int { return len(h.vals) }
