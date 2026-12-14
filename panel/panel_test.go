package panel

import (
	"context"
	"fmt"
	"image"
	"sync"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/streamdeck"
	"github.com/nebuloss/pupitre/tile"
)

type fakeDev struct {
	mu         sync.Mutex
	model      streamdeck.Model
	sets       map[int]int // key -> images sent
	brightness []int
	inputs     [][]bool
}

func newFake() *fakeDev {
	m, _ := streamdeck.LookupModel(0x0080)
	return &fakeDev{model: m, sets: map[int]int{}}
}

func (f *fakeDev) Model() streamdeck.Model { return f.model }
func (f *fakeDev) SetImage(k int, _ image.Image) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets[k]++
	return nil
}
func (f *fakeDev) SetBrightness(b int) error {
	f.brightness = append(f.brightness, b)
	return nil
}
func (f *fakeDev) ReadKeys(time.Duration) ([]bool, error) { return nil, nil }

// clock is a settable time source for driving the panel step by step.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }
func (c *clock) add(d time.Duration) time.Time {
	c.t = c.t.Add(d)
	return c.t
}

func keys(down ...int) []bool {
	s := make([]bool, 15)
	for _, k := range down {
		s[k] = true
	}
	return s
}

func setup(opts Options) (*Panel, *fakeDev, *clock) {
	dev := newFake()
	clk := &clock{t: time.Unix(1000, 0)}
	p := New(dev, opts)
	p.now = clk.now
	p.lastInput = clk.t
	return p, dev, clk
}

func TestPressAndHold(t *testing.T) {
	p, _, clk := setup(Options{HoldTime: time.Second})
	var presses, holds int
	p.Set(3, &Key{OnPress: func() { presses++ }, OnHold: func() { holds++ }})

	p.input(keys(3), clk.t)
	p.tick(clk.add(300 * time.Millisecond))
	p.input(keys(), clk.t)
	if presses != 1 || holds != 0 {
		t.Fatalf("short press: presses=%d holds=%d", presses, holds)
	}

	p.input(keys(3), clk.add(time.Second))
	s := p.state(3, clk.add(625*time.Millisecond), false)
	if !s.Holding || s.HoldProgress < 0.45 || s.HoldProgress > 0.55 {
		t.Errorf("half-way state %+v", s)
	}
	p.tick(clk.add(400 * time.Millisecond))
	p.tick(clk.add(400 * time.Millisecond))
	p.input(keys(), clk.t)
	if presses != 1 || holds != 1 {
		t.Fatalf("hold: presses=%d holds=%d", presses, holds)
	}
}

func TestCannotHoldMeansPress(t *testing.T) {
	p, _, clk := setup(Options{HoldTime: time.Second})
	var presses, holds int
	p.Set(0, &Key{OnPress: func() { presses++ }, OnHold: func() { holds++ }, CanHold: func() bool { return false }})
	p.input(keys(0), clk.t)
	if s := p.state(0, clk.add(500*time.Millisecond), false); s.Holding {
		t.Error("shows hold progress though it cannot hold")
	}
	p.tick(clk.add(2 * time.Second))
	p.input(keys(), clk.t)
	if presses != 1 || holds != 0 {
		t.Errorf("presses=%d holds=%d", presses, holds)
	}
}

func TestWakingPressIsSwallowed(t *testing.T) {
	p, dev, clk := setup(Options{DimAfter: time.Minute, Brightness: 80, DimBrightness: 5})
	var presses int
	p.Set(1, &Key{OnPress: func() { presses++ }})
	p.paint(clk.t, false)
	clk.add(2 * time.Minute)
	p.paint(clk.t, false)
	p.input(keys(1), clk.t)
	p.input(keys(), clk.add(100*time.Millisecond))
	if presses != 0 {
		t.Error("the press that woke the deck also pressed the key")
	}
	p.paint(clk.t, false)
	p.input(keys(1), clk.add(time.Second))
	p.input(keys(), clk.add(100*time.Millisecond))
	if presses != 1 {
		t.Error("press after waking ignored")
	}
	want := []int{80, 5, 80}
	if len(dev.brightness) != len(want) {
		t.Fatalf("brightness changes %v, want %v", dev.brightness, want)
	}
	for i := range want {
		if dev.brightness[i] != want[i] {
			t.Fatalf("brightness changes %v, want %v", dev.brightness, want)
		}
	}
}

func TestOnlyChangedKeysAreSent(t *testing.T) {
	p, dev, clk := setup(Options{})
	text := "a"
	p.Set(2, &Key{Draw: func(c *tile.Canvas, s State) { c.Text(c.Bounds(), text, tile.TextStyle{}) }})
	p.paint(clk.t, false)
	if dev.sets[2] != 1 || dev.sets[0] != 1 {
		t.Fatalf("first paint: %v", dev.sets)
	}
	p.paint(clk.t, false)
	if dev.sets[2] != 1 || dev.sets[0] != 1 {
		t.Errorf("unchanged keys resent: %v", dev.sets)
	}
	text = "b"
	p.paint(clk.t, false)
	if dev.sets[2] != 2 || dev.sets[0] != 1 {
		t.Errorf("after a change: %v", dev.sets)
	}
}

func TestDrawPanicIsContained(t *testing.T) {
	p, dev, clk := setup(Options{})
	p.Set(4, &Key{Draw: func(*tile.Canvas, State) { panic("boom") }})
	if err := p.paint(clk.t, false); err != nil {
		t.Fatal(err)
	}
	if dev.sets[4] != 1 {
		t.Error("panicking key not drawn as an error")
	}
}

func TestRunStopsWithExitScreen(t *testing.T) {
	dev := newFake()
	exits := 0
	p := New(dev, Options{OnExit: func(c *tile.Canvas, k int) { exits++ }})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := p.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if exits != 15 {
		t.Errorf("exit screen drawn on %d keys", exits)
	}
}

func TestPaintOnlyPressed(t *testing.T) {
	p, dev, clk := setup(Options{})
	frame := 0
	for i := range 15 {
		p.Set(i, &Key{Draw: func(c *tile.Canvas, s State) { c.Text(c.Bounds(), fmt.Sprint(frame), tile.TextStyle{}) }})
	}
	p.paint(clk.t, false)
	p.input(keys(3), clk.t)
	frame++
	p.paint(clk.t, true)
	if dev.sets[3] != 2 || dev.sets[4] != 1 {
		t.Errorf("sets %v", dev.sets)
	}
}

func TestSetOptions(t *testing.T) {
	p, dev, clk := setup(Options{Brightness: 50})
	p.syncOptions()
	p.paint(clk.t, false)
	p.SetOptions(Options{Brightness: 90, HoldTime: 2 * time.Second})
	p.syncOptions()
	p.paint(clk.t, false)
	if len(dev.brightness) != 2 || dev.brightness[1] != 90 {
		t.Errorf("brightness %v", dev.brightness)
	}
	if p.opts.HoldTime != 2*time.Second || p.opts.Interval == 0 {
		t.Errorf("options %+v", p.opts)
	}
}
