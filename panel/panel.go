// Package panel runs a Stream Deck as a set of live keys: each key draws
// itself with tile, and the panel handles everything else. It sends only
// keys whose image changed, recognises taps, double taps, holds of several
// lengths and auto-repeat, shows a hold's progress, dims the deck when idle,
// and shows an exit screen.
//
//	p := panel.New(dev, panel.Options{DimAfter: 10 * time.Minute})
//	p.Set(0, &panel.Key{
//		Draw:    func(c *tile.Canvas, s panel.State) { ... },
//		OnPress: func() { fmt.Println("tap") },
//		Holds: []panel.Hold{
//			{After: time.Second, Label: "shut down", Do: shutdown},
//			{After: 4 * time.Second, Label: "force stop", Do: kill},
//		},
//	})
//	err := p.Run(ctx)
//
// # Presses
//
// A key with only OnPress runs it on release, however long the press. With
// hold levels (Holds, or OnHold for a single level), releasing before the
// first level is a tap; releasing later runs the deepest level reached; the
// deepest level of all runs as soon as it is reached. With OnDoubleTap, a
// tap waits DoubleTapWindow for a second one before running OnPress, so set
// it only on keys that need it. With Repeat, OnPress runs when the key goes
// down and again every Repeat while it stays down (after RepeatDelay); such
// keys have no holds. OnDown, when set, runs as the key goes down, before
// anything else; OnRelease hears about every finished press with its
// duration. A press that wakes a dimmed deck runs neither.
//
// A press belongs to the key that was set when it went down: if Set replaces
// the key meanwhile, the release, holds and repeats still go to the old one.
//
// Callbacks run on the panel's goroutine: start a goroutine for anything
// slow. A callback that panics is logged and the panel carries on.
package panel

import (
	"context"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"sync"
	"time"

	"github.com/nebuloss/pupitre/streamdeck"
	"github.com/nebuloss/pupitre/tile"
)

// Device is what a panel needs from a deck; *streamdeck.Device has it.
type Device interface {
	Model() streamdeck.Model
	SetImage(key int, img image.Image) error
	SetBrightness(percent int) error
	ReadKeys(timeout time.Duration) ([]bool, error)
}

// State is what a key's Draw gets to know about it.
type State struct {
	Key     int
	Now     time.Time
	Dimmed  bool
	Pressed bool // down, and the press is not just waking the deck
	Taps    int  // while pressed: 1, or 2 on the second press of a double tap
	// Holding is true once a key with hold levels has been down for
	// Options.HoldFeedback, until its deepest level runs.
	Holding bool
	// HoldProgress goes from 0 to 1 towards the deepest level; HoldMarks
	// are where each level sits on that scale (the last is 1).
	HoldProgress float64
	HoldMarks    []float64
	// HoldLevel is the deepest level reached so far (-1 for none: a release
	// now would be a tap). HoldLabel is that level's label, or the first
	// level's while none is reached.
	HoldLevel int
	HoldLabel string
	// HoldDanger is that level's Hold.Danger.
	HoldDanger bool
}

// Key is one live key. Every field is optional; see the package
// documentation for how presses are told apart.
type Key struct {
	// Draw paints the key. It is called often (every Options.Interval, and
	// continuously while the key is held); the panel only sends the result
	// when it differs from what the deck already shows.
	Draw func(c *tile.Canvas, s State)

	OnPress     func() // a tap (or each repeat, with Repeat)
	OnDoubleTap func() // two taps within DoubleTapWindow
	OnRelease   func(Press)
	// OnDown runs when the key goes down (not for a press that only wakes
	// the deck), before any other callback of that press. Use it to note
	// what the key showed at that moment, so the release acts on that.
	OnDown func()

	// Holds are the long-press levels. OnHold is shorthand for a single
	// level at HoldTime, used when Holds is empty. A level with After 0
	// gets HoldTime times its position (1, 2, 3...).
	Holds  []Hold
	OnHold func()
	// HoldsFunc, when set, replaces Holds with levels that depend on the
	// moment (for example "start" for a stopped VM, "shut down" then "force
	// stop" for a running one). It is called from the panel's goroutine
	// when the key goes down, once per tick while it is held, and at the
	// release; returning none makes presses taps.
	HoldsFunc func() []Hold
	// CanHold says whether the hold levels apply right now (nil: always).
	// When it returns false, presses of any length are taps.
	CanHold func() bool

	HoldTime        time.Duration // 0: Options.HoldTime
	DoubleTapWindow time.Duration // 0: Options.DoubleTapWindow
	Repeat          time.Duration // > 0 makes OnPress auto-repeat at this interval
	RepeatDelay     time.Duration // 0: Options.RepeatDelay
}

// Options tune a panel. Zero values pick the defaults shown.
type Options struct {
	Interval        time.Duration // how often keys are redrawn; 500ms
	HoldTime        time.Duration // press length that counts as a hold; 1.5s
	HoldFeedback    time.Duration // how soon a held key shows hold progress; 250ms
	DoubleTapWindow time.Duration // longest gap between the taps of a double tap; 300ms
	RepeatDelay     time.Duration // first auto-repeat after the key goes down; 400ms
	Brightness      int           // percent; 70
	DimBrightness   int           // percent once idle; 10
	DimAfter        time.Duration // idle time before dimming; 0 never dims
	// NoHoldBar turns off what the panel draws over a key being held: a
	// progress bar with a mark per level, and the armed level's label. The
	// key's Draw can then show the State's hold fields its own way.
	NoHoldBar bool
	Blank     color.Color // keys with nothing set; black
	// OnExit, if set, draws every key once more when Run returns because its
	// context ended, so the deck does not keep showing stale state.
	OnExit func(c *tile.Canvas, key int)
	Logf   func(format string, args ...any) // nil: silent
}

func (o Options) withDefaults() Options {
	def := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.Interval, 500*time.Millisecond)
	def(&o.HoldTime, 1500*time.Millisecond)
	def(&o.HoldFeedback, 250*time.Millisecond)
	def(&o.DoubleTapWindow, 300*time.Millisecond)
	def(&o.RepeatDelay, 400*time.Millisecond)
	if o.Brightness <= 0 {
		o.Brightness = 70
	}
	if o.DimBrightness <= 0 {
		o.DimBrightness = 10
	}
	if o.Blank == nil {
		o.Blank = tile.Black
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	return o
}

// Panel drives one deck. Set, Clear, Refresh, Wake and SetOptions may be
// called from any goroutine; Run owns the device.
type Panel struct {
	dev   Device
	model streamdeck.Model
	now   func() time.Time

	mu        sync.Mutex
	keys      []*Key
	lastInput time.Time
	dirty     chan struct{}
	newOpts   *Options // from SetOptions, picked up by Run

	// owned by Run
	opts       Options
	hashes     []uint64
	pressed    map[int]*press
	pending    map[int]pendingTap // key -> its lone tap, waiting for a second
	brightness int
}

// New prepares a panel for dev; nothing is sent until Run.
func New(dev Device, opts Options) *Panel {
	m := dev.Model()
	return &Panel{
		dev: dev, model: m, opts: opts.withDefaults(), now: time.Now,
		keys: make([]*Key, m.Keys), lastInput: time.Now(), dirty: make(chan struct{}, 1),
		hashes: make([]uint64, m.Keys), pressed: map[int]*press{}, pending: map[int]pendingTap{},
	}
}

// SetOptions replaces the panel's options, for example after a config
// reload; Run applies them before its next redraw.
func (p *Panel) SetOptions(opts Options) {
	o := opts.withDefaults()
	p.mu.Lock()
	p.newOpts = &o
	p.mu.Unlock()
	p.Refresh()
}

// syncOptions applies options from SetOptions.
func (p *Panel) syncOptions() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.newOpts != nil {
		p.opts, p.newOpts = *p.newOpts, nil
	}
}

// Model returns the deck's model.
func (p *Panel) Model() streamdeck.Model { return p.model }

// Set puts k on key i (nil clears it) and redraws soon.
func (p *Panel) Set(i int, k *Key) {
	if i < 0 || i >= len(p.keys) {
		return
	}
	p.mu.Lock()
	p.keys[i] = k
	p.mu.Unlock()
	p.Refresh()
}

// Clear removes every key.
func (p *Panel) Clear() {
	p.mu.Lock()
	for i := range p.keys {
		p.keys[i] = nil
	}
	p.mu.Unlock()
	p.Refresh()
}

// Refresh asks Run to redraw now rather than at the next interval, for
// example when the state a key shows has just changed.
func (p *Panel) Refresh() {
	select {
	case p.dirty <- struct{}{}:
	default:
	}
}

// Wake restores full brightness as if a key had been pressed, without
// swallowing the next press. Use it to draw attention to a change.
func (p *Panel) Wake() {
	p.mu.Lock()
	p.lastInput = p.now()
	p.mu.Unlock()
	p.Refresh()
}

func (p *Panel) key(i int) *Key {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keys[i]
}

func (p *Panel) dimmed(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opts.DimAfter > 0 && now.Sub(p.lastInput) > p.opts.DimAfter
}

// draw renders key i, recovering from a Draw that panics.
func (p *Panel) draw(c *tile.Canvas, i int, s State) {
	k := p.key(i)
	c.Fill(p.opts.Blank)
	if k == nil || k.Draw == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			p.opts.Logf("panel: key %d: draw panicked: %v", i, r)
			c.Fill(tile.Red)
			c.Text(c.Bounds(), "error", tile.TextStyle{Size: 12})
		}
	}()
	k.Draw(c, s)
	if s.Holding && !p.opts.NoHoldBar {
		drawHold(c, s)
	}
}

// dangerFill is the hold bar of a level marked Danger.
var dangerFill = tile.Hex("#fca5a5")

// drawHold overlays a held key: the armed level's label on a dark strip and
// a progress bar with a notch for each level before the last.
func drawHold(c *tile.Canvas, s State) {
	n := c.Size()
	m := n / 12
	bar := tile.Box(m, n-n/7, n-2*m, max(4, n/12))
	if s.HoldLabel != "" {
		strip := tile.Box(0, bar.Min.Y-n/4-1, n, n/4)
		c.FillRect(strip, tile.Alpha(tile.Black, 0.65))
		// grey while on the way to the first level, white once a release would run it
		var col color.Color = tile.White
		if s.HoldLevel < 0 {
			col = tile.Muted
		}
		c.Text(strip.Inset(1), s.HoldLabel, tile.TextStyle{Font: tile.Medium, Size: float64(n) / 6, MinSize: 7, Color: col})
	}
	var fill color.Color = tile.White
	if s.HoldDanger {
		fill = dangerFill
	}
	c.Bar(bar, s.HoldProgress, fill, tile.BarStyle{Track: tile.Alpha(tile.Black, 0.6)})
	for _, mark := range s.HoldMarks[:max(0, len(s.HoldMarks)-1)] {
		x := float64(bar.Min.X) + mark*float64(bar.Dx())
		col := tile.Alpha(tile.White, 0.8)
		if mark <= s.HoldProgress {
			col = tile.Black
		}
		c.Line(x, float64(bar.Min.Y), x, float64(bar.Max.Y), 1.5, col)
	}
}

// Render draws every key as it would look now, without a device: for
// previews and tests.
func (p *Panel) Render(now time.Time) []image.Image {
	p.syncOptions()
	out := make([]image.Image, p.model.Keys)
	dim := p.dimmed(now)
	for i := range out {
		c := tile.New(p.model.KeySize)
		p.draw(c, i, p.state(i, now, dim))
		out[i] = c.Image()
	}
	return out
}

// paint redraws every key, or with onlyPressed just the keys held down,
// and sends those that changed.
func (p *Panel) paint(now time.Time, onlyPressed bool) error {
	dim := p.dimmed(now)
	c := tile.New(p.model.KeySize)
	for i := 0; i < p.model.Keys; i++ {
		if onlyPressed && p.pressed[i] == nil {
			continue
		}
		p.draw(c, i, p.state(i, now, dim))
		h := fnv.New64a()
		h.Write(c.Image().Pix)
		sum := h.Sum64()
		if sum == p.hashes[i] {
			continue
		}
		if err := p.dev.SetImage(i, c.Image()); err != nil {
			return err
		}
		p.hashes[i] = sum
	}
	want := p.opts.Brightness
	if dim {
		want = p.opts.DimBrightness
	}
	if want != p.brightness {
		if err := p.dev.SetBrightness(want); err != nil {
			return err
		}
		p.brightness = want
	}
	return nil
}

// Run draws and handles keys until ctx ends (then it returns nil, after
// OnExit) or the device fails (then it returns the error; the caller can
// reopen the deck and Run again).
func (p *Panel) Run(ctx context.Context) error {
	for i := range p.hashes {
		p.hashes[i] = 0
	}
	p.brightness = -1
	clear(p.pressed)
	clear(p.pending)
	var next time.Time
	for {
		if ctx.Err() != nil {
			p.exit()
			return nil
		}
		p.syncOptions()
		now := p.now()
		force := false
		select {
		case <-p.dirty:
			force = true
		default:
		}
		switch {
		case force || !now.Before(next):
			if err := p.paint(now, false); err != nil {
				return fmt.Errorf("panel: %w", err)
			}
			next = now.Add(p.opts.Interval)
		case len(p.pressed) > 0:
			// keys being held animate; the others wait for their turn
			if err := p.paint(now, true); err != nil {
				return fmt.Errorf("panel: %w", err)
			}
		}
		wait := 20 * time.Millisecond
		if !p.busy() {
			wait = min(100*time.Millisecond, max(time.Millisecond, next.Sub(p.now())))
		}
		states, err := p.dev.ReadKeys(wait)
		if err != nil {
			return fmt.Errorf("panel: %w", err)
		}
		now = p.now()
		if states != nil {
			p.input(states, now)
			p.Refresh()
		}
		p.tick(now)
	}
}

func (p *Panel) exit() {
	if p.opts.OnExit == nil {
		return
	}
	c := tile.New(p.model.KeySize)
	for i := 0; i < p.model.Keys; i++ {
		c.Fill(tile.Black)
		p.opts.OnExit(c, i)
		if err := p.dev.SetImage(i, c.Image()); err != nil {
			p.opts.Logf("panel: exit screen: %v", err)
			return
		}
	}
}
