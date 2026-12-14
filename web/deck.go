// Package web simulates a Stream Deck in a browser. A Deck is a
// panel.Device that keeps the images it is sent and serves them over HTTP:
// a page showing the keys in the model's grid, live updates through
// Server-Sent Events, and key presses sent back by the page (or by scripts,
// with POST /press). Mirror runs a real deck and a simulated one together.
//
//	sim := web.NewDeck(model)
//	go http.ListenAndServe("127.0.0.1:8080", sim)
//	p := panel.New(sim, panel.Options{})
//	p.Run(ctx)
//
// Anyone who can reach the page can press the keys: bind it to localhost
// or reach it through an SSH tunnel.
package web

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/nebuloss/pupitre/streamdeck"
)

// ErrClosed is returned by ReadKeys once the deck is closed.
var ErrClosed = errors.New("web: deck closed")

// maxQueue bounds the key states waiting for ReadKeys, so a deck nobody
// reads from does not grow without end; the oldest are dropped.
const maxQueue = 256

// Deck is a simulated Stream Deck. Its methods are safe for concurrent use.
type Deck struct {
	epoch string // tells versions of this deck from those of an earlier process
	mux   *http.ServeMux
	enc   png.Encoder

	mu         sync.Mutex
	model      streamdeck.Model
	imgs       []*image.RGBA // nil: nothing sent yet (black)
	pngs       [][]byte
	keyVer     []uint64 // version at which each key last changed
	version    uint64
	modelVer   uint64
	brightVer  uint64
	pressVer   uint64
	brightness int
	down       []bool
	queue      [][]bool
	clients    int
	changed    chan struct{} // closed and replaced on every change
	closed     bool

	ready chan struct{} // signalled when the queue has something
	done  chan struct{}
}

// NewDeck returns a simulated deck of model m, all keys black and up.
func NewDeck(m streamdeck.Model) *Deck {
	d := &Deck{
		epoch:   fmt.Sprintf("%x", time.Now().UnixNano()),
		enc:     png.Encoder{CompressionLevel: png.BestSpeed},
		changed: make(chan struct{}),
		ready:   make(chan struct{}, 1),
		done:    make(chan struct{}),
		version: 1, brightness: 100,
	}
	d.reset(m)
	d.mux = d.routes()
	return d
}

// reset puts the deck in its initial state for model m; d.mu is held (or
// the deck is not shared yet).
func (d *Deck) reset(m streamdeck.Model) {
	d.model = m
	d.imgs = make([]*image.RGBA, m.Keys)
	d.pngs = make([][]byte, m.Keys)
	d.keyVer = make([]uint64, m.Keys)
	d.down = make([]bool, m.Keys)
	d.queue = nil
	d.version++
	d.modelVer, d.brightVer, d.pressVer = d.version, d.version, d.version
	for i := range d.keyVer {
		d.keyVer[i] = d.version
	}
}

// notify wakes the event streams; d.mu is held.
func (d *Deck) notify() {
	close(d.changed)
	d.changed = make(chan struct{})
}

// Model returns the simulated model.
func (d *Deck) Model() streamdeck.Model {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.model
}

// SetModel turns the deck into another model: keys go black and up, and
// pending key states are dropped. Pages showing the deck lay themselves out
// again.
func (d *Deck) SetModel(m streamdeck.Model) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reset(m)
	d.notify()
}

// SetImage shows img on key. Only an image that differs from the key's
// current one is pushed to the pages.
func (d *Deck) SetImage(key int, img image.Image) error {
	d.mu.Lock()
	size, n := d.model.KeySize, d.model.Keys
	d.mu.Unlock()
	if key < 0 || key >= n {
		return fmt.Errorf("%w: %d", streamdeck.ErrKey, key)
	}
	rgba := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(rgba, rgba.Rect, img, img.Bounds().Min, draw.Src)
	var buf bytes.Buffer
	if err := d.enc.Encode(&buf, rgba); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if key >= len(d.pngs) || d.model.KeySize != size {
		return nil // the model changed meanwhile
	}
	if bytes.Equal(d.pngs[key], buf.Bytes()) {
		return nil
	}
	d.version++
	d.imgs[key], d.pngs[key], d.keyVer[key] = rgba, buf.Bytes(), d.version
	d.notify()
	return nil
}

// SetBrightness sets how bright the page shows the keys.
func (d *Deck) SetBrightness(percent int) error {
	percent = min(100, max(0, percent))
	d.mu.Lock()
	defer d.mu.Unlock()
	if percent != d.brightness {
		d.version++
		d.brightness, d.brightVer = percent, d.version
		d.notify()
	}
	return nil
}

// Brightness is the last brightness set, in percent.
func (d *Deck) Brightness() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.brightness
}

// ReadKeys behaves like a deck: it waits up to timeout for the keys to
// change and returns which are down, one full state per change, or nil, nil
// when nothing happened in time.
func (d *Deck) ReadKeys(timeout time.Duration) ([]bool, error) {
	var expired <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		expired = t.C
	}
	for {
		if s, ok, err := d.pop(); ok || err != nil {
			return s, err
		}
		if timeout <= 0 {
			return nil, nil
		}
		select {
		case <-d.ready:
		case <-d.done:
			return nil, ErrClosed
		case <-expired:
			return nil, nil
		}
	}
}

// pop takes the oldest pending key state.
func (d *Deck) pop() ([]bool, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, false, ErrClosed
	}
	if len(d.queue) == 0 {
		return nil, false, nil
	}
	s := d.queue[0]
	d.queue = d.queue[1:]
	if len(d.queue) > 0 {
		d.signal()
	}
	return s, true, nil
}

// signal tells ReadKeys the queue has something.
func (d *Deck) signal() {
	select {
	case d.ready <- struct{}{}:
	default:
	}
}

// push queues the current key state; d.mu is held.
func (d *Deck) push() {
	if len(d.queue) >= maxQueue {
		d.queue = d.queue[1:]
	}
	d.queue = append(d.queue, slices.Clone(d.down))
	d.version++
	d.pressVer = d.version
	d.notify()
	d.signal()
}

// Press puts key down or up, as a finger on the deck would. Pressing a key
// that is already down (or releasing one that is up) does nothing.
func (d *Deck) Press(key int, down bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if key < 0 || key >= len(d.down) {
		return fmt.Errorf("%w: %d", streamdeck.ErrKey, key)
	}
	if d.down[key] != down {
		d.down[key] = down
		d.push()
	}
	return nil
}

// ReleaseAll lets go of every key, in one state change.
func (d *Deck) ReleaseAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if slices.Contains(d.down, true) {
		clear(d.down)
		d.push()
	}
}

// Pressed returns which keys are down.
func (d *Deck) Pressed() []bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.down)
}

// Flush drops the key states ReadKeys has not returned yet, so a new
// reader does not act on presses made before it started.
func (d *Deck) Flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queue = nil
}

// Close ends the event streams and makes ReadKeys fail with ErrClosed.
func (d *Deck) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.closed = true
		close(d.done)
	}
	return nil
}

// Snapshot draws every key in the model's grid, as the deck shows them
// (ignoring brightness).
func (d *Deck) Snapshot() *image.RGBA {
	d.mu.Lock()
	defer d.mu.Unlock()
	m := d.model
	gap := max(4, m.KeySize/6)
	out := image.NewRGBA(image.Rect(0, 0, m.Cols*m.KeySize+(m.Cols+1)*gap, m.Rows*m.KeySize+(m.Rows+1)*gap))
	draw.Draw(out, out.Rect, image.NewUniform(color.RGBA{0x1b, 0x1b, 0x1e, 0xff}), image.Point{}, draw.Src)
	for i := 0; i < m.Keys; i++ {
		col, row := m.Position(i)
		r := image.Rect(0, 0, m.KeySize, m.KeySize).Add(image.Pt(gap+col*(m.KeySize+gap), gap+row*(m.KeySize+gap)))
		if d.imgs[i] == nil {
			draw.Draw(out, r, image.NewUniform(color.Black), image.Point{}, draw.Src)
			continue
		}
		draw.Draw(out, r, d.imgs[i], image.Point{}, draw.Src)
	}
	return out
}
