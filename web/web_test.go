package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/streamdeck"
)

func mk2(t *testing.T) streamdeck.Model {
	t.Helper()
	m, ok := streamdeck.LookupModel(0x0080)
	if !ok {
		t.Fatal("no MK.2")
	}
	return m
}

func solid(n int, c color.Color) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	draw.Draw(img, img.Rect, image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func TestReadKeysLikeHardware(t *testing.T) {
	d := NewDeck(mk2(t))
	if s, err := d.ReadKeys(5 * time.Millisecond); s != nil || err != nil {
		t.Fatalf("idle read: %v %v", s, err)
	}
	d.Press(3, true)
	d.Press(3, true) // already down: no change
	d.Press(7, true)
	d.Press(3, false)
	want := [][]int{{3}, {3, 7}, {7}}
	for i, w := range want {
		s, err := d.ReadKeys(time.Second)
		if err != nil || len(s) != 15 {
			t.Fatalf("read %d: %v %v", i, s, err)
		}
		var got []int
		for k, v := range s {
			if v {
				got = append(got, k)
			}
		}
		if !slices.Equal(got, w) {
			t.Errorf("read %d: down %v, want %v", i, got, w)
		}
	}
	if s, _ := d.ReadKeys(5 * time.Millisecond); s != nil {
		t.Errorf("extra state %v", s)
	}
	if err := d.Press(15, true); !errors.Is(err, streamdeck.ErrKey) {
		t.Errorf("out of range: %v", err)
	}
	// a press while a reader waits wakes it
	go func() { time.Sleep(10 * time.Millisecond); d.Press(0, true) }()
	if s, _ := d.ReadKeys(time.Second); s == nil || !s[0] {
		t.Errorf("waiting read got %v", s)
	}
	d.Press(1, true)
	d.ReleaseAll()
	d.ReadKeys(0)
	if s, _ := d.ReadKeys(0); s == nil || slices.Contains(s, true) {
		t.Errorf("release all: %v", s)
	}
	d.Press(2, true)
	d.Flush()
	if s, _ := d.ReadKeys(0); s != nil {
		t.Errorf("flushed state read: %v", s)
	}
	d.Close()
	if _, err := d.ReadKeys(time.Second); !errors.Is(err, ErrClosed) {
		t.Errorf("closed: %v", err)
	}
}

func TestChangedKeysOnly(t *testing.T) {
	d := NewDeck(mk2(t))
	ev, v, _ := d.since(0)
	if ev == nil || ev.Model == nil || len(ev.Keys) != 15 || ev.Brightness == nil {
		t.Fatalf("first event %+v", ev)
	}
	if ev, _, _ := d.since(v); ev != nil {
		t.Errorf("nothing changed, got %+v", ev)
	}
	d.SetImage(4, solid(72, color.RGBA{255, 0, 0, 255}))
	ev, v2, _ := d.since(v)
	if ev == nil || len(ev.Keys) != 1 || ev.Keys["4"] == "" || ev.Model != nil || ev.Brightness != nil || ev.Pressed != nil {
		t.Fatalf("after one image: %+v", ev)
	}
	d.SetImage(4, solid(72, color.RGBA{255, 0, 0, 255})) // same image
	d.SetBrightness(d.Brightness())
	if ev, _, _ := d.since(v2); ev != nil {
		t.Errorf("same image pushed again: %+v", ev)
	}
	d.SetBrightness(30)
	d.Press(2, true)
	ev, _, _ = d.since(v2)
	if ev == nil || ev.Brightness == nil || *ev.Brightness != 30 || len(ev.Keys) != 0 || !ev.Pressed[2] {
		t.Errorf("brightness and press: %+v", ev)
	}
	// a stale or foreign version resyncs everything
	if ev, _, _ := d.since(1 << 40); ev == nil || len(ev.Keys) != 15 {
		t.Error("future version not resynced")
	}
	if d.parseVersion("other-5") != 0 || d.parseVersion(d.epoch+"-5") != 5 {
		t.Error("parseVersion")
	}
	if err := d.SetImage(15, solid(72, color.Black)); err == nil {
		t.Error("key 15 accepted")
	}
}

// fakeDevice is a real deck stand-in: key states come from a channel.
type fakeDevice struct {
	m      streamdeck.Model
	states chan []bool
	mu     sync.Mutex
	err    error
	images int
	bright int
}

func (f *fakeDevice) Model() streamdeck.Model { return f.m }
func (f *fakeDevice) SetImage(int, image.Image) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images++
	return nil
}
func (f *fakeDevice) SetBrightness(p int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bright = p
	return nil
}
func (f *fakeDevice) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}
func (f *fakeDevice) ReadKeys(timeout time.Duration) ([]bool, error) {
	f.mu.Lock()
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case s := <-f.states:
		return s, nil
	case <-time.After(timeout):
		return nil, nil
	}
}

func keys(n int, down ...int) []bool {
	s := make([]bool, n)
	for _, k := range down {
		s[k] = true
	}
	return s
}

func TestMirror(t *testing.T) {
	xl, _ := streamdeck.LookupModel(0x006c)
	real := &fakeDevice{m: xl, states: make(chan []bool, 8)}
	sim := NewDeck(mk2(t))
	sim.Press(0, true) // queued before the mirror: dropped
	dev := Mirror(real, sim)
	defer dev.(io.Closer).Close()
	if sim.Model() != xl || dev.Model() != xl {
		t.Fatalf("sim model %v", sim.Model())
	}
	read := func(want []bool) {
		t.Helper()
		s, err := dev.ReadKeys(time.Second)
		if err != nil || !slices.Equal(s, want) {
			t.Fatalf("read %v %v, want %v", s, err, want)
		}
	}
	sim.Press(5, true)
	read(keys(32, 5))
	real.states <- keys(32, 5) // already down through the sim: no change
	real.states <- keys(32, 5, 9)
	read(keys(32, 5, 9))
	sim.Press(5, false) // still down on the real deck
	real.states <- keys(32, 9)
	read(keys(32, 9))
	sim.Press(9, true)
	sim.Press(9, false)
	if s, _ := dev.ReadKeys(20 * time.Millisecond); s != nil {
		t.Errorf("sim press under a real press reported %v", s)
	}
	real.states <- keys(32)
	read(keys(32))

	dev.SetImage(1, solid(96, color.White))
	dev.SetBrightness(40)
	if real.images != 1 || real.bright != 40 || sim.Brightness() != 40 {
		t.Errorf("images %d brightness %d/%d", real.images, real.bright, sim.Brightness())
	}
	if ev, _, _ := sim.since(0); ev.Keys["1"] == "" {
		t.Error("image not on the simulator")
	}

	gone := errors.New("device gone")
	real.fail(gone)
	if _, err := dev.ReadKeys(time.Second); !errors.Is(err, gone) {
		t.Errorf("error not passed on: %v", err)
	}
	if _, err := dev.ReadKeys(time.Millisecond); !errors.Is(err, gone) {
		t.Errorf("error forgotten: %v", err)
	}
}

func TestMirrorClose(t *testing.T) {
	real := &fakeDevice{m: mk2(t), states: make(chan []bool)}
	dev := Mirror(real, NewDeck(mk2(t)))
	done := make(chan struct{})
	go func() { dev.(io.Closer).Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not stop the reader")
	}
}

func TestEndpoints(t *testing.T) {
	d := NewDeck(mk2(t))
	srv := httptest.NewServer(d)
	defer srv.Close()
	defer d.Close()
	get := func(path string) *http.Response {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := get("/")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "EventSource") || strings.Contains(string(body), "http://") || strings.Contains(string(body), "https://") {
		t.Error("page missing or not self-contained")
	}

	var info ModelInfo
	resp = get("/model")
	json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if info.Keys != 15 || info.Cols != 5 || info.Rows != 3 || info.KeySize != 72 {
		t.Errorf("model %+v", info)
	}

	for _, c := range []struct {
		query string
		code  int
	}{{"key=3&down=1", 204}, {"key=3&down=0", 204}, {"key=99&down=1", 400}, {"key=x&down=1", 400}, {"key=1&down=2", 400}} {
		resp, err := http.Post(srv.URL+"/press?"+c.query, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.code {
			t.Errorf("press %s: %d", c.query, resp.StatusCode)
		}
	}
	for _, want := range [][]bool{keys(15, 3), keys(15)} {
		if s, _ := d.ReadKeys(time.Second); !slices.Equal(s, want) {
			t.Errorf("after /press: %v, want %v", s, want)
		}
	}
	if resp := get("/press?key=1&down=1"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /press: %d", resp.StatusCode)
	}

	d.SetImage(14, solid(72, color.RGBA{0, 255, 0, 255}))
	resp = get("/snapshot.png")
	img, err := png.Decode(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	gap := 72 / 6
	if b := img.Bounds(); b.Dx() != 5*72+6*gap || b.Dy() != 3*72+4*gap {
		t.Errorf("snapshot %v", b)
	}
	x, y := gap+4*(72+gap)+36, gap+2*(72+gap)+36
	if r, g, _, _ := img.At(x, y).RGBA(); r != 0 || g != 0xffff {
		t.Errorf("key 14 in the snapshot: %v", img.At(x, y))
	}
	if r, g, b, _ := img.At(gap+36, gap+36).RGBA(); r|g|b != 0 {
		t.Errorf("key 0 not black: %v", img.At(gap+36, gap+36))
	}
}

// readEvent reads one data line from an event stream.
func readEvent(t *testing.T, r *bufio.Reader) (id string, ev event) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "id: "); ok {
			id = v
		}
		if v, ok := strings.CutPrefix(line, "data: "); ok {
			if err := json.Unmarshal([]byte(v), &ev); err != nil {
				t.Fatal(err)
			}
			return id, ev
		}
	}
}

func TestEvents(t *testing.T) {
	d := NewDeck(mk2(t))
	srv := httptest.NewServer(d)
	defer srv.Close()
	defer d.Close()
	open := func(lastID string) (*http.Response, *bufio.Reader, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/events", nil)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, bufio.NewReader(resp.Body), cancel
	}
	resp, r, cancel := open("")
	id, ev := readEvent(t, r)
	if ev.Model == nil || len(ev.Keys) != 15 || id != ev.Version {
		t.Fatalf("first event %s %+v", id, ev)
	}
	d.SetImage(2, solid(72, color.White))
	_, ev = readEvent(t, r)
	if len(ev.Keys) != 1 || ev.Keys["2"] == "" {
		t.Errorf("change event %+v", ev)
	}
	d.Press(6, true)
	id, ev = readEvent(t, r)
	if !ev.Pressed[6] || len(ev.Keys) != 0 {
		t.Errorf("press event %+v", ev)
	}
	cancel()
	resp.Body.Close()
	// the last page went away: its key is let go
	waitUntil(t, func() bool { return !d.Pressed()[6] })

	d.SetImage(3, solid(72, color.White))
	resp, r, cancel = open(id) // resume: only what changed meanwhile
	defer resp.Body.Close()
	defer cancel()
	_, ev = readEvent(t, r)
	if ev.Model != nil || len(ev.Keys) != 1 || ev.Keys["3"] == "" {
		t.Errorf("resumed event %+v", ev)
	}
	d.SetModel(streamdeck.Model{Name: "tiny", Keys: 2, Cols: 2, Rows: 1, KeySize: 10})
	_, ev = readEvent(t, r)
	if ev.Model == nil || ev.Model.Keys != 2 || len(ev.Keys) != 2 {
		t.Errorf("model change %+v", ev)
	}
}

func TestEventsEndOnClose(t *testing.T) {
	d := NewDeck(mk2(t))
	srv := httptest.NewServer(d)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	d.Close()
	done := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream still open after Close")
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
