package tile

import (
	"image"
	"image/color"
	"math"
	"sort"
)

// Icon is a vector drawing in a square view box (usually 24 units), drawn
// at any size. Parts are filled or stroked paths.
type Icon struct {
	Name  string
	View  float64
	parts []iconPart
}

type iconPart struct {
	path   *Path
	stroke float64 // 0 fills
}

// NewIcon starts an empty icon with a view box of view x view units.
func NewIcon(name string, view float64) *Icon { return &Icon{Name: name, View: view} }

// Fill adds a filled part.
func (ic *Icon) Fill(p *Path) *Icon {
	ic.parts = append(ic.parts, iconPart{path: p})
	return ic
}

// Stroke adds an outlined part, width in view units.
func (ic *Icon) Stroke(width float64, p *Path) *Icon {
	ic.parts = append(ic.parts, iconPart{path: p, stroke: width})
	return ic
}

// SVGIcon builds a filled icon from SVG path data, for example a Material
// Symbols icon (view 24, or 960 for the newer sets) or any other SVG path.
func SVGIcon(name string, view float64, d ...string) (*Icon, error) {
	ic := NewIcon(name, view)
	for _, s := range d {
		p, err := ParseSVGPath(s)
		if err != nil {
			return nil, err
		}
		ic.Fill(p)
	}
	return ic, nil
}

// SVGStrokeIcon builds an outlined icon from SVG path data, for sets drawn
// with strokes such as Lucide or Feather (view 24, width 2).
func SVGStrokeIcon(name string, view, width float64, d ...string) (*Icon, error) {
	ic := NewIcon(name, view)
	for _, s := range d {
		p, err := ParseSVGPath(s)
		if err != nil {
			return nil, err
		}
		ic.Stroke(width, p)
	}
	return ic, nil
}

// Icon draws ic as large as fits in r, centred.
func (c *Canvas) Icon(ic *Icon, r image.Rectangle, col color.Color) {
	if ic == nil || r.Empty() {
		return
	}
	s := float64(min(r.Dx(), r.Dy())) / ic.View
	t := transform{
		scale: s,
		dx:    float64(r.Min.X) + (float64(r.Dx())-ic.View*s)/2,
		dy:    float64(r.Min.Y) + (float64(r.Dy())-ic.View*s)/2,
	}
	for _, part := range ic.parts {
		if part.stroke > 0 {
			c.strokePath(part.path, t, part.stroke*s, col)
		} else {
			c.fillPath(part.path, t, col)
		}
	}
}

// Icons holds the built-in icons by name; add your own to it if you like.
var Icons = map[string]*Icon{}

// IconNames lists the names in Icons, sorted.
func IconNames() []string {
	names := make([]string, 0, len(Icons))
	for n := range Icons {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func register(ic *Icon) { Icons[ic.Name] = ic }

func line(x0, y0, x1, y1 float64) *Path { return NewPath().MoveTo(x0, y0).LineTo(x1, y1) }

func poly(pts ...float64) []Point {
	out := make([]Point, len(pts)/2)
	for i := range out {
		out[i] = Point{pts[2*i], pts[2*i+1]}
	}
	return out
}

func init() {
	const w = 2.0 // stroke width of the built-in set
	pi := math.Pi

	register(NewIcon("power", 24).
		Stroke(w, NewPath().Arc(12, 13, 8, -pi/2+0.7, 3*pi/2-0.7)).
		Stroke(w, line(12, 3, 12, 11)))
	play := NewPath().Polygon(poly(8, 5, 19, 12, 8, 19)...)
	register(NewIcon("play", 24).Fill(play).Stroke(1.5, play))
	register(NewIcon("pause", 24).
		Fill(NewPath().RoundRect(6, 5, 10, 19, 1)).
		Fill(NewPath().RoundRect(14, 5, 18, 19, 1)))
	register(NewIcon("stop", 24).Fill(NewPath().RoundRect(6, 6, 18, 18, 2)))
	register(NewIcon("restart", 24).
		Stroke(w, NewPath().Arc(12, 12, 8, -0.15*pi, 1.5*pi)).
		Stroke(w, NewPath().Polyline(poly(8.5, 0.5, 12, 4, 8.5, 7.5)...)))
	register(NewIcon("check", 24).Stroke(w+0.5, NewPath().Polyline(poly(5, 12.5, 10, 17.5, 19, 6.5)...)))
	register(NewIcon("cross", 24).Stroke(w+0.5, line(6, 6, 18, 18)).Stroke(w+0.5, line(18, 6, 6, 18)))
	register(NewIcon("plus", 24).Stroke(w+0.5, line(12, 5, 12, 19)).Stroke(w+0.5, line(5, 12, 19, 12)))
	register(NewIcon("minus", 24).Stroke(w+0.5, line(5, 12, 19, 12)))
	register(NewIcon("warning", 24).
		Stroke(w, NewPath().Polygon(poly(12, 3, 22, 20.5, 2, 20.5)...)).
		Stroke(w, line(12, 9, 12, 14)).
		Fill(NewPath().Circle(12, 17.3, 1.2)))
	register(NewIcon("info", 24).
		Stroke(w, NewPath().Circle(12, 12, 9)).
		Stroke(w, line(12, 11, 12, 16.5)).
		Fill(NewPath().Circle(12, 7.8, 1.2)))
	register(NewIcon("lock", 24).
		Fill(NewPath().RoundRect(5, 11, 19, 21, 2)).
		Stroke(w, NewPath().MoveTo(8, 11).LineTo(8, 7.5).Arc(12, 7.5, 4, pi, 2*pi).LineTo(16, 11)))
	register(NewIcon("unlock", 24).
		Fill(NewPath().RoundRect(5, 11, 19, 21, 2)).
		Stroke(w, NewPath().MoveTo(8, 11).LineTo(8, 7).Arc(12, 7, 4, pi, 2*pi).LineTo(16, 8)))

	cpu := NewIcon("cpu", 24).
		Stroke(w, NewPath().RoundRect(7, 7, 17, 17, 1.5)).
		Fill(NewPath().Rect(10, 10, 14, 14))
	for _, v := range []float64{10, 14} {
		cpu.Stroke(1.6, line(v, 3, v, 7)).Stroke(1.6, line(v, 17, v, 21)).
			Stroke(1.6, line(3, v, 7, v)).Stroke(1.6, line(17, v, 21, v))
	}
	register(cpu)
	mem := NewIcon("memory", 24).Stroke(w, NewPath().RoundRect(3, 6, 21, 15, 1.5))
	for _, x := range []float64{7, 10.33, 13.67, 17} {
		mem.Stroke(1.6, line(x, 15, x, 19))
	}
	register(mem.Fill(NewPath().Rect(6.5, 9, 10, 12)).Fill(NewPath().Rect(14, 9, 17.5, 12)))
	register(NewIcon("thermometer", 24).
		Stroke(w, NewPath().RoundRect(9.5, 2.5, 14.5, 15, 2.5)).
		Fill(NewPath().Circle(12, 17.5, 4)).
		Stroke(w, line(12, 7, 12, 16)))

	register(NewIcon("arrow-up", 24).Stroke(w, line(12, 19, 12, 5)).Stroke(w, NewPath().Polyline(poly(6, 11, 12, 5, 18, 11)...)))
	register(NewIcon("arrow-down", 24).Stroke(w, line(12, 5, 12, 19)).Stroke(w, NewPath().Polyline(poly(6, 13, 12, 19, 18, 13)...)))
	register(NewIcon("arrow-left", 24).Stroke(w, line(19, 12, 5, 12)).Stroke(w, NewPath().Polyline(poly(11, 6, 5, 12, 11, 18)...)))
	register(NewIcon("arrow-right", 24).Stroke(w, line(5, 12, 19, 12)).Stroke(w, NewPath().Polyline(poly(13, 6, 19, 12, 13, 18)...)))
	register(NewIcon("network", 24).
		Stroke(w, line(8, 19, 8, 5)).Stroke(w, NewPath().Polyline(poly(4, 9, 8, 5, 12, 9)...)).
		Stroke(w, line(16, 5, 16, 19)).Stroke(w, NewPath().Polyline(poly(12, 15, 16, 19, 20, 15)...)))
	register(NewIcon("disk", 24).
		Stroke(w, NewPath().RoundRect(3, 6, 21, 18, 2)).
		Stroke(1.5, line(3, 12.5, 21, 12.5)).
		Fill(NewPath().Circle(17, 15.3, 1.1)))
	register(NewIcon("monitor", 24).
		Stroke(w, NewPath().RoundRect(3, 4, 21, 16, 2)).
		Stroke(w, line(12, 16, 12, 20)).
		Stroke(w, line(8, 20, 16, 20)))
	register(NewIcon("server", 24).
		Stroke(w, NewPath().RoundRect(3, 4, 21, 11, 1.5)).
		Stroke(w, NewPath().RoundRect(3, 13, 21, 20, 1.5)).
		Fill(NewPath().Circle(7, 7.5, 1.1)).
		Fill(NewPath().Circle(7, 16.5, 1.1)))
	bolt := NewPath().Polygon(poly(13, 2, 4, 14, 11, 14, 10, 22, 20, 9.5, 13, 9.5)...)
	register(NewIcon("bolt", 24).Fill(bolt).Stroke(1, bolt))
	register(NewIcon("clock", 24).
		Stroke(w, NewPath().Circle(12, 12, 9)).
		Stroke(w, NewPath().Polyline(poly(12, 7, 12, 12, 15.5, 14)...)))
	sun := NewIcon("sun", 24).Stroke(w, NewPath().Circle(12, 12, 4))
	for i := range 8 {
		a := float64(i) * pi / 4
		sun.Stroke(w, line(12+7*math.Cos(a), 12+7*math.Sin(a), 12+9.5*math.Cos(a), 12+9.5*math.Sin(a)))
	}
	register(sun)
	register(NewIcon("moon", 24).Fill(MustSVGPath("M20 14.5A8.5 8.5 0 1 1 9.5 4A7 7 0 0 0 20 14.5Z")))
	speaker := NewPath().Polygon(poly(3, 9, 7, 9, 12, 4.5, 12, 19.5, 7, 15, 3, 15)...)
	register(NewIcon("volume", 24).Fill(speaker).
		Stroke(w, NewPath().Arc(12, 12, 4, -pi/4, pi/4)).
		Stroke(w, NewPath().Arc(12, 12, 8, -pi/4, pi/4)))
	register(NewIcon("mute", 24).Fill(speaker).
		Stroke(w, line(15.5, 9, 21, 15)).Stroke(w, line(21, 9, 15.5, 15)))

	gear := NewPath()
	for i := range 8 {
		a := float64(i) * pi / 4
		for j, d := range []struct{ da, r float64 }{{-0.36, 7.2}, {-0.2, 10}, {0.2, 10}, {0.36, 7.2}} {
			x, y := 12+d.r*math.Cos(a+d.da), 12+d.r*math.Sin(a+d.da)
			if i == 0 && j == 0 {
				gear.MoveTo(x, y)
			} else {
				gear.LineTo(x, y)
			}
		}
	}
	gear.Close()
	// The hole runs the other way round, so the nonzero rule leaves it empty.
	gear.MoveTo(15.2, 12).Arc(12, 12, 3.2, 0, -2*pi).Close()
	register(NewIcon("gear", 24).Fill(gear))
	register(NewIcon("home", 24).
		Stroke(w, NewPath().Polyline(poly(3, 11, 12, 3.5, 21, 11)...)).
		Stroke(w, NewPath().Polyline(poly(5.5, 9.5, 5.5, 20, 18.5, 20, 18.5, 9.5)...)).
		Stroke(w, NewPath().Polyline(poly(10, 20, 10, 14, 14, 14, 14, 20)...)))

	// Pipe organ: a facade of pipes, tallest in the middle, each with its
	// mouth cut out (holes wind the other way), on a console with a keyboard slot.
	organ := NewPath()
	for i, top := range []float64{9, 6.5, 4, 2, 4, 6.5, 9} {
		x := 1.8 + float64(i)*3
		organ.RoundRect(x, top, x+2.4, 16, 0.6)
		organ.Polygon(poly(x+0.6, 12.2, x+0.6, 13.8, x+1.8, 13.8, x+1.8, 12.2)...)
	}
	organ.RoundRect(1, 17, 23, 22, 1)
	organ.Polygon(poly(3, 18.6, 3, 19.8, 21, 19.8, 21, 18.6)...)
	register(NewIcon("organ", 24).Fill(organ))
}
