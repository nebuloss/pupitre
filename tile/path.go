package tile

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Point is a position in drawing units (pixels on a canvas, view units in an icon).
type Point struct{ X, Y float64 }

type segKind uint8

const (
	segMove segKind = iota
	segLine
	segQuad
	segCubic
	segClose
)

type seg struct {
	kind segKind
	p    [3]Point
}

// Path is a vector outline made of straight and curved subpaths. Filled
// paths use the nonzero rule: a subpath drawn in the opposite direction
// cuts a hole.
type Path struct {
	segs   []seg
	start  Point // first point of the current subpath
	cur    Point
	hasCur bool
}

// NewPath returns an empty path.
func NewPath() *Path { return &Path{} }

func (p *Path) add(k segKind, pts ...Point) {
	s := seg{kind: k}
	copy(s.p[:], pts)
	p.segs = append(p.segs, s)
}

// MoveTo starts a new subpath.
func (p *Path) MoveTo(x, y float64) *Path {
	p.add(segMove, Point{x, y})
	p.start, p.cur, p.hasCur = Point{x, y}, Point{x, y}, true
	return p
}

// LineTo draws a straight line (starting a subpath if there is none).
func (p *Path) LineTo(x, y float64) *Path {
	if !p.hasCur {
		return p.MoveTo(x, y)
	}
	p.add(segLine, Point{x, y})
	p.cur = Point{x, y}
	return p
}

// QuadTo draws a quadratic Bézier curve.
func (p *Path) QuadTo(cx, cy, x, y float64) *Path {
	if !p.hasCur {
		p.MoveTo(cx, cy)
	}
	p.add(segQuad, Point{cx, cy}, Point{x, y})
	p.cur = Point{x, y}
	return p
}

// CubicTo draws a cubic Bézier curve.
func (p *Path) CubicTo(c1x, c1y, c2x, c2y, x, y float64) *Path {
	if !p.hasCur {
		p.MoveTo(c1x, c1y)
	}
	p.add(segCubic, Point{c1x, c1y}, Point{c2x, c2y}, Point{x, y})
	p.cur = Point{x, y}
	return p
}

// Close closes the current subpath.
func (p *Path) Close() *Path {
	if p.hasCur {
		p.add(segClose)
		p.cur = p.start
	}
	return p
}

// Arc draws a circular arc around (cx, cy) from angle start to end, in
// radians, 0 pointing right and positive angles turning clockwise on screen.
// end < start draws counter-clockwise. The arc is joined to the current
// point by a line; with no current point it starts a subpath.
func (p *Path) Arc(cx, cy, r, start, end float64) *Path {
	return p.ellipticArc(cx, cy, r, r, 0, start, end-start)
}

// Circle adds a closed clockwise circle as a new subpath.
func (p *Path) Circle(cx, cy, r float64) *Path {
	p.MoveTo(cx+r, cy)
	p.ellipticArc(cx, cy, r, r, 0, 0, 2*math.Pi)
	return p.Close()
}

// Rect adds a closed clockwise rectangle as a new subpath.
func (p *Path) Rect(x0, y0, x1, y1 float64) *Path {
	return p.MoveTo(x0, y0).LineTo(x1, y0).LineTo(x1, y1).LineTo(x0, y1).Close()
}

// RoundRect adds a closed clockwise rectangle with rounded corners.
func (p *Path) RoundRect(x0, y0, x1, y1, r float64) *Path {
	r = math.Max(0, math.Min(r, math.Min(x1-x0, y1-y0)/2))
	if r == 0 {
		return p.Rect(x0, y0, x1, y1)
	}
	p.MoveTo(x0+r, y0).LineTo(x1-r, y0)
	p.Arc(x1-r, y0+r, r, -math.Pi/2, 0)
	p.LineTo(x1, y1-r)
	p.Arc(x1-r, y1-r, r, 0, math.Pi/2)
	p.LineTo(x0+r, y1)
	p.Arc(x0+r, y1-r, r, math.Pi/2, math.Pi)
	p.LineTo(x0, y0+r)
	p.Arc(x0+r, y0+r, r, math.Pi, 3*math.Pi/2)
	return p.Close()
}

// Polygon adds a closed polygon as a new subpath.
func (p *Path) Polygon(pts ...Point) *Path {
	for i, pt := range pts {
		if i == 0 {
			p.MoveTo(pt.X, pt.Y)
		} else {
			p.LineTo(pt.X, pt.Y)
		}
	}
	return p.Close()
}

// Polyline adds an open polyline as a new subpath (for stroking).
func (p *Path) Polyline(pts ...Point) *Path {
	for i, pt := range pts {
		if i == 0 {
			p.MoveTo(pt.X, pt.Y)
		} else {
			p.LineTo(pt.X, pt.Y)
		}
	}
	return p
}

// ellipticArc appends an arc of an ellipse centred on (cx, cy), radii rx and
// ry, rotated by phi, from angle theta through dtheta, as cubic curves.
func (p *Path) ellipticArc(cx, cy, rx, ry, phi, theta, dtheta float64) *Path {
	cosPhi, sinPhi := math.Cos(phi), math.Sin(phi)
	at := func(t float64) Point {
		x, y := rx*math.Cos(t), ry*math.Sin(t)
		return Point{cx + x*cosPhi - y*sinPhi, cy + x*sinPhi + y*cosPhi}
	}
	deriv := func(t float64) Point {
		x, y := -rx*math.Sin(t), ry*math.Cos(t)
		return Point{x*cosPhi - y*sinPhi, x*sinPhi + y*cosPhi}
	}
	first := at(theta)
	if p.hasCur {
		p.LineTo(first.X, first.Y)
	} else {
		p.MoveTo(first.X, first.Y)
	}
	n := int(math.Ceil(math.Abs(dtheta) / (math.Pi / 2)))
	if n == 0 {
		return p
	}
	step := dtheta / float64(n)
	k := 4.0 / 3.0 * math.Tan(step/4)
	for i := 0; i < n; i++ {
		t0, t1 := theta+float64(i)*step, theta+float64(i+1)*step
		a, b := at(t0), at(t1)
		da, db := deriv(t0), deriv(t1)
		p.CubicTo(a.X+k*da.X, a.Y+k*da.Y, b.X-k*db.X, b.Y-k*db.Y, b.X, b.Y)
	}
	return p
}

// transform maps path units to pixels: scale, then offset.
type transform struct{ scale, dx, dy float64 }

func (t transform) apply(pt Point) Point { return Point{pt.X*t.scale + t.dx, pt.Y*t.scale + t.dy} }

var identity = transform{scale: 1}

type polyline struct {
	pts    []Point
	closed bool
}

// flatten turns the path into polylines in pixel space.
func (p *Path) flatten(t transform) []polyline {
	var out []polyline
	var cur *polyline
	var last Point
	begin := func(pt Point) {
		out = append(out, polyline{pts: []Point{pt}})
		cur = &out[len(out)-1]
		last = pt
	}
	for _, s := range p.segs {
		switch s.kind {
		case segMove:
			begin(t.apply(s.p[0]))
		case segLine:
			pt := t.apply(s.p[0])
			cur.pts = append(cur.pts, pt)
			last = pt
		case segQuad:
			c, end := t.apply(s.p[0]), t.apply(s.p[1])
			n := curveSteps(last, c, end)
			for i := 1; i <= n; i++ {
				u := float64(i) / float64(n)
				v := 1 - u
				cur.pts = append(cur.pts, Point{
					v*v*last.X + 2*v*u*c.X + u*u*end.X,
					v*v*last.Y + 2*v*u*c.Y + u*u*end.Y,
				})
			}
			last = end
		case segCubic:
			c1, c2, end := t.apply(s.p[0]), t.apply(s.p[1]), t.apply(s.p[2])
			n := curveSteps(last, c1, c2, end)
			for i := 1; i <= n; i++ {
				u := float64(i) / float64(n)
				v := 1 - u
				cur.pts = append(cur.pts, Point{
					v*v*v*last.X + 3*v*v*u*c1.X + 3*v*u*u*c2.X + u*u*u*end.X,
					v*v*v*last.Y + 3*v*v*u*c1.Y + 3*v*u*u*c2.Y + u*u*u*end.Y,
				})
			}
			last = end
		case segClose:
			if cur != nil {
				cur.closed = true
				last = cur.pts[0]
				// Drawing after a close continues from the subpath start.
				begin(last)
			}
		}
	}
	// Drop the empty subpaths a trailing close leaves behind.
	kept := out[:0]
	for _, pl := range out {
		if len(pl.pts) > 1 {
			kept = append(kept, pl)
		}
	}
	return kept
}

// curveSteps picks enough line segments for a curve to look smooth at its
// size in pixels.
func curveSteps(pts ...Point) int {
	length := 0.0
	for i := 1; i < len(pts); i++ {
		length += math.Hypot(pts[i].X-pts[i-1].X, pts[i].Y-pts[i-1].Y)
	}
	return max(2, min(64, int(length/1.5)))
}

// strokeOutline returns filled polygons covering a stroke of width w along
// the polylines, with round joins and caps. Every polygon has the same
// orientation, so overlaps add up instead of cancelling.
func strokeOutline(lines []polyline, w float64) [][]Point {
	r := w / 2
	var polys [][]Point
	for _, pl := range lines {
		pts := pl.pts
		if pl.closed {
			pts = append(append([]Point(nil), pts...), pts[0])
		}
		for i := 1; i < len(pts); i++ {
			a, b := pts[i-1], pts[i]
			dx, dy := b.X-a.X, b.Y-a.Y
			l := math.Hypot(dx, dy)
			if l == 0 {
				continue
			}
			nx, ny := -dy/l*r, dx/l*r
			polys = append(polys, orient([]Point{{a.X + nx, a.Y + ny}, {b.X + nx, b.Y + ny}, {b.X - nx, b.Y - ny}, {a.X - nx, a.Y - ny}}))
		}
		if r >= 0.75 {
			for _, pt := range pts {
				polys = append(polys, circlePoly(pt, r))
			}
		}
	}
	return polys
}

func orient(poly []Point) []Point {
	area := 0.0
	for i := range poly {
		j := (i + 1) % len(poly)
		area += poly[i].X*poly[j].Y - poly[j].X*poly[i].Y
	}
	if area < 0 {
		for i, j := 0, len(poly)-1; i < j; i, j = i+1, j-1 {
			poly[i], poly[j] = poly[j], poly[i]
		}
	}
	return poly
}

func circlePoly(c Point, r float64) []Point {
	n := max(8, min(48, int(r*4)))
	poly := make([]Point, n)
	for i := range poly {
		a := 2 * math.Pi * float64(i) / float64(n)
		poly[i] = Point{c.X + r*math.Cos(a), c.Y + r*math.Sin(a)}
	}
	return poly
}

// ParseSVGPath reads SVG path data (the "d" attribute), so any icon from an
// SVG set (Material, Lucide, Feather...) can be drawn.
func ParseSVGPath(d string) (*Path, error) {
	sc := &svgScanner{s: d}
	p := NewPath()
	var cmd byte
	var lastCtrl Point
	var lastKind byte
	for {
		sc.skipSep()
		if sc.done() {
			break
		}
		if c := sc.s[sc.i]; isCommand(c) {
			cmd = c
			sc.i++
		} else if cmd == 0 {
			return nil, fmt.Errorf("tile: svg path: expected a command at %d", sc.i)
		}
		rel := cmd >= 'a'
		cur := p.cur
		off := func(x, y float64) (float64, float64) {
			if rel {
				return cur.X + x, cur.Y + y
			}
			return x, y
		}
		nums := func(n int) ([]float64, error) {
			v := make([]float64, n)
			for i := range v {
				f, err := sc.number()
				if err != nil {
					return nil, err
				}
				v[i] = f
			}
			return v, nil
		}
		upper := cmd &^ 0x20
		switch upper {
		case 'Z':
			p.Close()
			lastKind = 'Z'
			// Z takes no numbers, so a number after it is an error rather
			// than an implicit repeat (which would loop forever).
			cmd = 0
			continue
		case 'M', 'L', 'T':
			v, err := nums(2)
			if err != nil {
				return nil, err
			}
			x, y := off(v[0], v[1])
			switch upper {
			case 'M':
				p.MoveTo(x, y)
				if rel {
					cmd = 'l'
				} else {
					cmd = 'L'
				}
			case 'L':
				p.LineTo(x, y)
			case 'T':
				c := cur
				if lastKind == 'Q' || lastKind == 'T' {
					c = Point{2*cur.X - lastCtrl.X, 2*cur.Y - lastCtrl.Y}
				}
				p.QuadTo(c.X, c.Y, x, y)
				lastCtrl = c
			}
		case 'H', 'V':
			v, err := nums(1)
			if err != nil {
				return nil, err
			}
			x, y := cur.X, cur.Y
			if upper == 'H' {
				x = v[0]
				if rel {
					x += cur.X
				}
			} else {
				y = v[0]
				if rel {
					y += cur.Y
				}
			}
			p.LineTo(x, y)
		case 'C':
			v, err := nums(6)
			if err != nil {
				return nil, err
			}
			x1, y1 := off(v[0], v[1])
			x2, y2 := off(v[2], v[3])
			x, y := off(v[4], v[5])
			p.CubicTo(x1, y1, x2, y2, x, y)
			lastCtrl = Point{x2, y2}
		case 'S':
			v, err := nums(4)
			if err != nil {
				return nil, err
			}
			c1 := cur
			if lastKind == 'C' || lastKind == 'S' {
				c1 = Point{2*cur.X - lastCtrl.X, 2*cur.Y - lastCtrl.Y}
			}
			x2, y2 := off(v[0], v[1])
			x, y := off(v[2], v[3])
			p.CubicTo(c1.X, c1.Y, x2, y2, x, y)
			lastCtrl = Point{x2, y2}
		case 'Q':
			v, err := nums(4)
			if err != nil {
				return nil, err
			}
			cx, cy := off(v[0], v[1])
			x, y := off(v[2], v[3])
			p.QuadTo(cx, cy, x, y)
			lastCtrl = Point{cx, cy}
		case 'A':
			v, err := nums(3)
			if err != nil {
				return nil, err
			}
			large, err := sc.flag()
			if err != nil {
				return nil, err
			}
			sweep, err := sc.flag()
			if err != nil {
				return nil, err
			}
			end, err := nums(2)
			if err != nil {
				return nil, err
			}
			x, y := off(end[0], end[1])
			p.svgArc(cur, v[0], v[1], v[2]*math.Pi/180, large, sweep, Point{x, y})
		default:
			return nil, fmt.Errorf("tile: svg path: unknown command %q", cmd)
		}
		lastKind = upper
	}
	return p, nil
}

// MustSVGPath is ParseSVGPath for constant data; it panics on errors.
func MustSVGPath(d string) *Path {
	p, err := ParseSVGPath(d)
	if err != nil {
		panic(err)
	}
	return p
}

// svgArc converts an SVG endpoint arc to centre form (SVG 1.1, F.6.5).
func (p *Path) svgArc(from Point, rx, ry, phi float64, large, sweep bool, to Point) {
	if from == to {
		return
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx == 0 || ry == 0 {
		p.LineTo(to.X, to.Y)
		return
	}
	cosPhi, sinPhi := math.Cos(phi), math.Sin(phi)
	dx, dy := (from.X-to.X)/2, (from.Y-to.Y)/2
	x1 := cosPhi*dx + sinPhi*dy
	y1 := -sinPhi*dx + cosPhi*dy
	if l := x1*x1/(rx*rx) + y1*y1/(ry*ry); l > 1 {
		s := math.Sqrt(l)
		rx, ry = rx*s, ry*s
	}
	num := rx*rx*ry*ry - rx*rx*y1*y1 - ry*ry*x1*x1
	den := rx*rx*y1*y1 + ry*ry*x1*x1
	coef := math.Sqrt(math.Max(0, num/den))
	if large == sweep {
		coef = -coef
	}
	cx1, cy1 := coef*rx*y1/ry, -coef*ry*x1/rx
	cx := cosPhi*cx1 - sinPhi*cy1 + (from.X+to.X)/2
	cy := sinPhi*cx1 + cosPhi*cy1 + (from.Y+to.Y)/2
	angle := func(ux, uy, vx, vy float64) float64 {
		a := math.Atan2(ux*vy-uy*vx, ux*vx+uy*vy)
		return a
	}
	theta := angle(1, 0, (x1-cx1)/rx, (y1-cy1)/ry)
	dtheta := angle((x1-cx1)/rx, (y1-cy1)/ry, (-x1-cx1)/rx, (-y1-cy1)/ry)
	if !sweep && dtheta > 0 {
		dtheta -= 2 * math.Pi
	} else if sweep && dtheta < 0 {
		dtheta += 2 * math.Pi
	}
	p.ellipticArc(cx, cy, rx, ry, phi, theta, dtheta)
	p.cur = to
}

func isCommand(c byte) bool { return strings.IndexByte("MmLlHhVvCcSsQqTtAaZz", c) >= 0 }

type svgScanner struct {
	s string
	i int
}

func (sc *svgScanner) done() bool { return sc.i >= len(sc.s) }

func (sc *svgScanner) skipSep() {
	for sc.i < len(sc.s) && (unicode.IsSpace(rune(sc.s[sc.i])) || sc.s[sc.i] == ',') {
		sc.i++
	}
}

func (sc *svgScanner) flag() (bool, error) {
	sc.skipSep()
	if sc.done() || (sc.s[sc.i] != '0' && sc.s[sc.i] != '1') {
		return false, fmt.Errorf("tile: svg path: expected an arc flag at %d", sc.i)
	}
	sc.i++
	return sc.s[sc.i-1] == '1', nil
}

func (sc *svgScanner) number() (float64, error) {
	sc.skipSep()
	start := sc.i
	if sc.i < len(sc.s) && (sc.s[sc.i] == '-' || sc.s[sc.i] == '+') {
		sc.i++
	}
	dot, digits := false, false
	for sc.i < len(sc.s) {
		c := sc.s[sc.i]
		switch {
		case c >= '0' && c <= '9':
			digits = true
		case c == '.' && !dot:
			dot = true
		case (c == 'e' || c == 'E') && digits:
			sc.i++
			if sc.i < len(sc.s) && (sc.s[sc.i] == '-' || sc.s[sc.i] == '+') {
				sc.i++
			}
			for sc.i < len(sc.s) && sc.s[sc.i] >= '0' && sc.s[sc.i] <= '9' {
				sc.i++
			}
			return strconv.ParseFloat(sc.s[start:sc.i], 64)
		default:
			goto end
		}
		sc.i++
	}
end:
	if !digits {
		return 0, fmt.Errorf("tile: svg path: expected a number at %d", start)
	}
	return strconv.ParseFloat(sc.s[start:sc.i], 64)
}
