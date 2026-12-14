package streamdeck

import (
	"bytes"
	"image"
	"image/color"
	"testing"
	"time"
)

type fakeTransport struct {
	writes   [][]byte
	features [][]byte
	replies  map[byte][]byte // feature id -> reply
	inputs   [][]byte
}

func (f *fakeTransport) Write(r []byte) error {
	f.writes = append(f.writes, append([]byte(nil), r...))
	return nil
}
func (f *fakeTransport) SetFeature(r []byte) error {
	f.features = append(f.features, append([]byte(nil), r...))
	return nil
}
func (f *fakeTransport) GetFeature(r []byte) error { copy(r, f.replies[r[0]]); return nil }
func (f *fakeTransport) Read(buf []byte, _ time.Duration) (int, error) {
	if len(f.inputs) == 0 {
		return 0, nil
	}
	n := copy(buf, f.inputs[0])
	f.inputs = f.inputs[1:]
	return n, nil
}
func (f *fakeTransport) Close() error { return nil }

func model(t *testing.T, pid uint16) Model {
	m, ok := LookupModel(pid)
	if !ok {
		t.Fatalf("no model %04x", pid)
	}
	return m
}

func TestGen2ImageReports(t *testing.T) {
	m := model(t, 0x0080)
	data := bytes.Repeat([]byte{0xab}, 2500)
	reports := m.imageReports(7, data)
	if len(reports) != 3 {
		t.Fatalf("got %d reports, want 3", len(reports))
	}
	want := [][]byte{
		{0x02, 0x07, 7, 0, 0xf8, 0x03, 0, 0},
		{0x02, 0x07, 7, 0, 0xf8, 0x03, 1, 0},
		{0x02, 0x07, 7, 1, 0xd4, 0x01, 2, 0}, // 2500 - 2*1016 = 468
	}
	var got []byte
	for i, r := range reports {
		if len(r) != 1024 {
			t.Errorf("report %d is %d bytes", i, len(r))
		}
		if !bytes.Equal(r[:8], want[i]) {
			t.Errorf("report %d header % x, want % x", i, r[:8], want[i])
		}
		n := int(r[4]) | int(r[5])<<8
		got = append(got, r[8:8+n]...)
	}
	if !bytes.Equal(got, data) {
		t.Error("payload does not reassemble")
	}
}

func TestMiniImageReports(t *testing.T) {
	m := model(t, 0x0063)
	reports := m.imageReports(2, bytes.Repeat([]byte{1}, 1500))
	if len(reports) != 2 {
		t.Fatalf("got %d reports", len(reports))
	}
	if h := reports[0][:6]; !bytes.Equal(h, []byte{0x02, 0x01, 0, 0, 0, 3}) {
		t.Errorf("first header % x", h)
	}
	if h := reports[1][:6]; !bytes.Equal(h, []byte{0x02, 0x01, 1, 0, 1, 3}) {
		t.Errorf("last header % x", h)
	}
}

func TestFeatures(t *testing.T) {
	ft := &fakeTransport{replies: map[byte][]byte{
		0x06: append([]byte{0x06, 0x0c}, "CL12K1A00042\x00\x00"...),
		0x05: append([]byte{0x05, 0x0c, 0, 0, 0, 0}, "1.01.000\x00"...),
	}}
	d := newDevice(ft, model(t, 0x0080), "fake")
	if err := d.SetBrightness(150); err != nil {
		t.Fatal(err)
	}
	if err := d.Reset(); err != nil {
		t.Fatal(err)
	}
	if f := ft.features[0]; len(f) != 32 || !bytes.Equal(f[:3], []byte{0x03, 0x08, 100}) {
		t.Errorf("brightness report % x", f[:4])
	}
	if f := ft.features[1]; !bytes.Equal(f[:2], []byte{0x03, 0x02}) {
		t.Errorf("reset report % x", f[:4])
	}
	if s, _ := d.SerialNumber(); s != "CL12K1A00042" {
		t.Errorf("serial %q", s)
	}
	if v, _ := d.FirmwareVersion(); v != "1.01.000" {
		t.Errorf("firmware %q", v)
	}

	ft = &fakeTransport{}
	d = newDevice(ft, model(t, 0x0063), "fake")
	d.SetBrightness(40)
	if f := ft.features[0]; len(f) != 17 || !bytes.Equal(f[:6], []byte{0x05, 0x55, 0xaa, 0xd1, 0x01, 40}) {
		t.Errorf("mini brightness % x", f)
	}
}

func TestSetImageSkipsDuplicates(t *testing.T) {
	ft := &fakeTransport{}
	d := newDevice(ft, model(t, 0x0080), "fake")
	img := image.NewUniform(color.RGBA{200, 10, 10, 255})
	for range 3 {
		if err := d.SetImage(0, &sized{img, 72}); err != nil {
			t.Fatal(err)
		}
	}
	first := len(ft.writes)
	if first == 0 {
		t.Fatal("nothing written")
	}
	d.Reset()
	d.SetImage(0, &sized{img, 72})
	if len(ft.writes) != 2*first {
		t.Errorf("after reset: %d writes, want %d", len(ft.writes), 2*first)
	}
	if err := d.SetImage(15, img); err == nil {
		t.Error("key 15 accepted on a 15-key deck")
	}
}

func TestReadEvents(t *testing.T) {
	report := func(keys ...int) []byte {
		r := make([]byte, 512)
		r[0] = 0x01
		for _, k := range keys {
			r[4+k] = 1
		}
		return r
	}
	ft := &fakeTransport{inputs: [][]byte{report(3), report(3, 9), report(9)}}
	d := newDevice(ft, model(t, 0x0080), "fake")
	var got []KeyEvent
	for range 4 {
		ev, err := d.ReadEvents(0)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ev...)
	}
	want := []struct {
		key  int
		down bool
	}{{3, true}, {9, true}, {3, false}}
	if len(got) != len(want) {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Key != w.key || got[i].Pressed != w.down {
			t.Errorf("event %d = %+v, want %+v", i, got[i], w)
		}
	}
}

// A marker pixel in the top-left corner must land where each model's panel
// shows its top-left corner.
func TestNativeOrientation(t *testing.T) {
	cases := []struct {
		pid  uint16
		x, y func(n int) int
	}{
		{0x0080, func(n int) int { return n - 1 }, func(n int) int { return n - 1 }}, // rotated 180
		// Mini: rotate 90 ccw puts top-left at bottom-left, then flip Y: top-left.
		{0x0063, func(int) int { return 0 }, func(int) int { return 0 }},
	}
	for _, c := range cases {
		m := model(t, c.pid)
		n := m.KeySize
		src := image.NewRGBA(image.Rect(0, 0, n, n))
		src.Set(0, 0, color.White)
		src.Set(1, 0, color.White) // marks the top edge too
		got := m.Native(src)
		if got.RGBAAt(c.x(n), c.y(n)).R != 255 {
			t.Errorf("%s: corner not at (%d,%d)", m.Name, c.x(n), c.y(n))
		}
	}
	// Mini: the top edge of the source becomes the left edge of the panel data.
	m := model(t, 0x0063)
	src := image.NewRGBA(image.Rect(0, 0, 80, 80))
	src.Set(1, 0, color.White)
	if m.Native(src).RGBAAt(0, 1).R != 255 {
		t.Error("mini: top edge not mapped to left edge")
	}
}

func TestBMP(t *testing.T) {
	m := model(t, 0x0063)
	img := image.NewRGBA(image.Rect(0, 0, 80, 80))
	data, err := m.Encode(img)
	if err != nil {
		t.Fatal(err)
	}
	if string(data[:2]) != "BM" || len(data) != 54+80*80*3 {
		t.Errorf("bad BMP: %q, %d bytes", data[:2], len(data))
	}
}
