package tile

import (
	"image"
	"image/color"
	"math"
	"os"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Font is a TrueType or OpenType font, with faces cached per size. Text,
// MeasureText and Metrics may be used from several goroutines at once.
type Font struct {
	f     *opentype.Font
	mu    sync.Mutex // guards faces
	faces map[float64]font.Face
	// use serialises work with the faces, which keep scratch buffers and
	// are not safe for concurrent use.
	use sync.Mutex
}

// The Go fonts, built in.
var (
	Regular = mustFont(goregular.TTF)
	Medium  = mustFont(gomedium.TTF)
	Bold    = mustFont(gobold.TTF)
	Mono    = mustFont(gomono.TTF)
)

func mustFont(ttf []byte) *Font {
	f, err := ParseFont(ttf)
	if err != nil {
		panic(err)
	}
	return f
}

// ParseFont reads a TTF or OTF font.
func ParseFont(data []byte) (*Font, error) {
	f, err := opentype.Parse(data)
	if err != nil {
		return nil, err
	}
	return &Font{f: f, faces: map[float64]font.Face{}}, nil
}

// LoadFont reads a font file, such as a system DejaVu or an icon font.
func LoadFont(path string) (*Font, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseFont(data)
}

// Face returns the font at size pixels. The face is shared and not safe for
// concurrent use; prefer Text, MeasureText and Metrics, which take care of
// that.
func (f *Font) Face(size float64) font.Face {
	size = math.Round(size*2) / 2
	f.mu.Lock()
	defer f.mu.Unlock()
	if face, ok := f.faces[size]; ok {
		return face
	}
	face, err := opentype.NewFace(f.f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err) // only fails for invalid sizes
	}
	f.faces[size] = face
	return face
}

// Align is horizontal text alignment.
type Align int

const (
	Center Align = iota
	Left
	Right
)

// VAlign is vertical text alignment.
type VAlign int

const (
	Middle VAlign = iota
	Top
	Bottom
)

// TextStyle says how Text draws. The zero value is centred white bold 14 px.
type TextStyle struct {
	Font  *Font       // nil: Bold
	Size  float64     // pixels; 0: 14
	Color color.Color // nil: White
	// MinSize enables shrinking: the size drops, down to MinSize, until the
	// text fits the box. Lines still too wide are cut with an ellipsis.
	MinSize    float64
	Align      Align
	VAlign     VAlign
	LineHeight float64 // multiple of the size; 0: 1.15
	// Wrap breaks lines between words to fit the box width; with MinSize the
	// largest size whose wrapped lines fit is used.
	Wrap bool
}

func (s TextStyle) font() *Font {
	if s.Font == nil {
		return Bold
	}
	return s.Font
}

// MeasureText returns the width in pixels of one line of text.
func MeasureText(f *Font, size float64, text string) float64 {
	face := f.Face(size)
	f.use.Lock()
	defer f.use.Unlock()
	return fixedToFloat(font.MeasureString(face, text))
}

// Metrics returns the font's metrics at size pixels.
func (f *Font) Metrics(size float64) font.Metrics {
	face := f.Face(size)
	f.use.Lock()
	defer f.use.Unlock()
	return face.Metrics()
}

func fixedToFloat(v fixed.Int26_6) float64 { return float64(v) / 64 }

// Text draws text inside box; "\n" separates lines. It returns the size used.
func (c *Canvas) Text(box image.Rectangle, text string, st TextStyle) float64 {
	f := st.font()
	f.use.Lock()
	defer f.use.Unlock()
	size := st.Size
	if size <= 0 {
		size = 14
	}
	lh := st.LineHeight
	if lh <= 0 {
		lh = 1.15
	}
	var col color.Color = White
	if st.Color != nil {
		col = st.Color
	}
	w, h := float64(box.Dx()), float64(box.Dy())
	layout := func(face font.Face) []string {
		if st.Wrap {
			return wrap(face, text, w)
		}
		return strings.Split(text, "\n")
	}
	fits := func(sz float64) bool {
		face := f.Face(sz)
		lines := layout(face)
		m := face.Metrics()
		height := fixedToFloat(m.Ascent+m.Descent) + float64(len(lines)-1)*sz*lh
		if height > h {
			return false
		}
		for _, l := range lines {
			if fixedToFloat(font.MeasureString(face, l)) > w {
				return false
			}
		}
		return true
	}
	if st.MinSize > 0 {
		for size > st.MinSize && !fits(size) {
			size = math.Max(st.MinSize, size-0.5)
		}
	}
	face := f.Face(size)
	lines := layout(face)
	if st.Wrap {
		fm := face.Metrics()
		room := max(1, int((h-fixedToFloat(fm.Ascent+fm.Descent))/(size*lh))+1)
		if len(lines) > room {
			lines = lines[:room]
			lines[room-1] += "…"
		}
	}
	for i, l := range lines {
		lines[i] = ellipsize(face, l, w)
	}
	m := face.Metrics()
	asc, desc := fixedToFloat(m.Ascent), fixedToFloat(m.Descent)
	total := asc + desc + float64(len(lines)-1)*size*lh
	top := float64(box.Min.Y)
	switch st.VAlign {
	case Middle:
		top += (h - total) / 2
	case Bottom:
		top += h - total
	}
	d := font.Drawer{Dst: c.img, Src: image.NewUniform(col), Face: face}
	for i, l := range lines {
		lw := fixedToFloat(font.MeasureString(face, l))
		x := float64(box.Min.X)
		switch st.Align {
		case Center:
			x += (w - lw) / 2
		case Right:
			x += w - lw
		}
		y := top + asc + float64(i)*size*lh
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(math.Round(x * 64)), Y: fixed.Int26_6(math.Round(y * 64))}
		d.DrawString(l)
	}
	return size
}

// wrap breaks text into lines no wider than width, between words where it
// can. Explicit "\n" still break.
func wrap(face font.Face, text string, width float64) []string {
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		cur := words[0]
		for _, word := range words[1:] {
			if fixedToFloat(font.MeasureString(face, cur+" "+word)) <= width {
				cur += " " + word
			} else {
				lines = append(lines, cur)
				cur = word
			}
		}
		lines = append(lines, cur)
	}
	return lines
}

// ellipsize cuts s to fit width, ending it with "…".
func ellipsize(face font.Face, s string, width float64) string {
	if fixedToFloat(font.MeasureString(face, s)) <= width {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		r = r[:len(r)-1]
		t := strings.TrimRight(string(r), " ") + "…"
		if fixedToFloat(font.MeasureString(face, t)) <= width {
			return t
		}
	}
	return ""
}
