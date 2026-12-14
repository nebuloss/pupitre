package panel

import (
	"image"
	"image/color"

	"github.com/nebuloss/pupitre/tile"
)

// Ready-made keys. Each returns a *Key whose Draw you can keep, wrap or
// replace; add OnPress and OnHold as needed. Positions and sizes scale with
// the deck's key size.

func scaled(c *tile.Canvas, v int) int { return v * c.Size() / 72 }

func fs(c *tile.Canvas, v float64) float64 { return v * float64(c.Size()) / 72 }

// Label shows text on a coloured key; "\n" splits lines, long text shrinks
// and wraps.
func Label(text string, bg color.Color) *Key {
	return &Key{Draw: func(c *tile.Canvas, s State) {
		c.Fill(bg)
		m := scaled(c, 4)
		c.Text(c.Bounds().Inset(m), text, tile.TextStyle{Size: fs(c, 15), MinSize: fs(c, 8), Wrap: true})
	}}
}

// IconLabel shows an icon above a caption. A nil caption function leaves
// the icon alone and larger.
func IconLabel(icon *tile.Icon, bg color.Color, caption func() string) *Key {
	return &Key{Draw: func(c *tile.Canvas, s State) {
		c.Fill(bg)
		n := c.Size()
		if caption == nil {
			c.Icon(icon, c.Bounds().Inset(n/5), tile.White)
			return
		}
		c.Icon(icon, tile.Box(n/4, scaled(c, 7), n/2, n/2-scaled(c, 2)), tile.White)
		c.Text(tile.Box(scaled(c, 2), n-scaled(c, 26), n-scaled(c, 4), scaled(c, 22)), caption(),
			tile.TextStyle{Size: fs(c, 13), MinSize: fs(c, 8)})
	}}
}

// Value is what a stat key shows: Text in large, Detail in small, and Frac
// (0 to 1, or negative for none) as a bar or gauge, in Color (nil: Good).
type Value struct {
	Text   string
	Detail string
	Frac   float64
	Color  color.Color
}

func (v Value) color() color.Color {
	if v.Color == nil {
		return tile.Good
	}
	return v.Color
}

// Stat shows a title, a value, an optional detail line and a bar.
func Stat(title string, value func() Value) *Key {
	return &Key{Draw: func(c *tile.Canvas, s State) {
		v := value()
		n := c.Size()
		c.Fill(tile.Panel)
		c.Text(tile.Box(0, scaled(c, 2), n, scaled(c, 16)), title, tile.TextStyle{Size: fs(c, 12), MinSize: fs(c, 8), Color: tile.Muted})
		valueBox := tile.Box(scaled(c, 3), scaled(c, 18), n-scaled(c, 6), scaled(c, 24))
		if v.Detail == "" {
			valueBox = valueBox.Add(image.Pt(0, scaled(c, 4)))
		}
		c.Text(valueBox, v.Text, tile.TextStyle{Size: fs(c, 20), MinSize: fs(c, 9)})
		if v.Detail != "" {
			c.Text(tile.Box(scaled(c, 3), scaled(c, 41), n-scaled(c, 6), scaled(c, 13)), v.Detail,
				tile.TextStyle{Font: tile.Regular, Size: fs(c, 10), MinSize: fs(c, 7), Color: tile.Muted})
		}
		if v.Frac >= 0 {
			c.Bar(tile.Box(scaled(c, 7), scaled(c, 58), n-scaled(c, 14), scaled(c, 7)), v.Frac, v.color(), tile.BarStyle{})
		}
	}}
}

// Gauge shows a value inside an arc gauge, with the title below.
func Gauge(title string, value func() Value) *Key {
	return &Key{Draw: func(c *tile.Canvas, s State) {
		v := value()
		n := c.Size()
		c.Fill(tile.Panel)
		ring := tile.Box(scaled(c, 6), scaled(c, 4), n-scaled(c, 12), n-scaled(c, 12))
		c.Gauge(ring, v.Frac, v.color(), tile.GaugeStyle{})
		inner := ring.Inset(ring.Dx() / 5)
		c.Text(inner, v.Text, tile.TextStyle{Size: fs(c, 17), MinSize: fs(c, 8)})
		c.Text(tile.Box(0, n-scaled(c, 15), n, scaled(c, 14)), title, tile.TextStyle{Size: fs(c, 11), MinSize: fs(c, 7), Color: tile.Muted})
	}}
}

// Graph shows a history as a sparkline under a header such as "CPU 34%".
// header gets the newest value (ok is false while the history is empty).
func Graph(h *tile.History, header func(last float64, ok bool) string, style tile.GraphStyle) *Key {
	if style.Slots == 0 {
		style.Slots = h.Cap()
	}
	if style.Baseline == nil {
		style.Baseline = tile.Track
	}
	return &Key{Draw: func(c *tile.Canvas, s State) {
		n := c.Size()
		c.Fill(tile.Panel)
		last, ok := h.Last()
		c.Text(tile.Box(scaled(c, 2), scaled(c, 2), n-scaled(c, 4), scaled(c, 16)), header(last, ok),
			tile.TextStyle{Size: fs(c, 12), MinSize: fs(c, 7), Color: tile.Muted})
		c.Sparkline(tile.Box(scaled(c, 6), scaled(c, 20), n-scaled(c, 12), n-scaled(c, 26)), h.Values(), style)
	}}
}
