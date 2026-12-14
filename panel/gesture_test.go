package panel

import (
	"image"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/tile"
)

// recorder logs callbacks in order.
type recorder struct{ got []string }

func (r *recorder) fn(name string) func() { return func() { r.got = append(r.got, name) } }

func (r *recorder) expect(t *testing.T, want ...string) {
	t.Helper()
	if len(r.got) != len(want) {
		t.Fatalf("got %v, want %v", r.got, want)
	}
	for i := range want {
		if r.got[i] != want[i] {
			t.Fatalf("got %v, want %v", r.got, want)
		}
	}
	r.got = nil
}

// hold presses key k for d, ticking every 50ms like Run does, then releases.
func hold(p *Panel, clk *clock, k int, d time.Duration) {
	p.input(keys(k), clk.t)
	for end := clk.t.Add(d); clk.t.Before(end); {
		step := min(50*time.Millisecond, end.Sub(clk.t))
		p.tick(clk.add(step))
	}
	p.input(keys(), clk.t)
}

func TestHoldLevels(t *testing.T) {
	p, _, clk := setup(Options{})
	r := &recorder{}
	var last Press
	p.Set(0, &Key{
		OnPress: r.fn("tap"),
		Holds: []Hold{
			{After: 3 * time.Second, Label: "force", Do: r.fn("force")},
			{After: time.Second, Label: "stop", Do: r.fn("stop")}, // out of order on purpose
		},
		OnRelease: func(pr Press) { last = pr },
	})

	hold(p, clk, 0, 400*time.Millisecond)
	r.expect(t, "tap")
	if last.Level != -1 || last.Duration != 400*time.Millisecond {
		t.Errorf("tap release %+v", last)
	}

	hold(p, clk, 0, 2*time.Second)
	r.expect(t, "stop")
	if last.Level != 0 {
		t.Errorf("first level release %+v", last)
	}

	// The deepest level fires while still held, and release adds nothing.
	p.input(keys(0), clk.add(time.Second))
	for range 61 {
		p.tick(clk.add(50 * time.Millisecond))
	}
	r.expect(t, "force")
	p.input(keys(), clk.add(time.Second))
	r.expect(t)
	if last.Level != 1 {
		t.Errorf("deepest level release %+v", last)
	}
}

func TestHoldState(t *testing.T) {
	p, _, clk := setup(Options{HoldFeedback: 250 * time.Millisecond})
	p.Set(0, &Key{Holds: []Hold{
		{After: 1250 * time.Millisecond, Label: "stop", Do: func() {}},
		{After: 2250 * time.Millisecond, Label: "force", Do: func() {}},
	}})
	p.input(keys(0), clk.t)
	s := p.state(0, clk.add(200*time.Millisecond), false)
	if s.Holding || !s.Pressed || s.Taps != 1 {
		t.Errorf("before feedback: %+v", s)
	}
	s = p.state(0, clk.add(550*time.Millisecond), false) // 750ms held
	if !s.Holding || s.HoldLevel != -1 || s.HoldLabel != "stop" || s.HoldProgress != 0.25 {
		t.Errorf("going to level 0: %+v", s)
	}
	if len(s.HoldMarks) != 2 || s.HoldMarks[0] != 0.5 || s.HoldMarks[1] != 1 {
		t.Errorf("marks %v", s.HoldMarks)
	}
	s = p.state(0, clk.add(time.Second), false) // 1750ms
	if s.HoldLevel != 0 || s.HoldLabel != "stop" || s.HoldProgress != 0.75 {
		t.Errorf("at level 0: %+v", s)
	}
}

func TestDangerHold(t *testing.T) {
	p, _, clk := setup(Options{HoldFeedback: 250 * time.Millisecond})
	draw := func(*tile.Canvas, State) {}
	p.Set(0, &Key{Draw: draw, Holds: []Hold{{After: time.Second, Label: "kill", Danger: true, Do: func() {}}}})
	p.Set(1, &Key{Draw: draw, Holds: []Hold{{After: time.Second, Label: "stop", Do: func() {}}}})
	p.input(keys(0, 1), clk.t)
	now := clk.add(800 * time.Millisecond)
	for i, want := range []bool{true, false} {
		s := p.state(i, now, false)
		if !s.Holding || s.HoldDanger != want {
			t.Fatalf("key %d: %+v", i, s)
		}
		c := tile.New(72)
		p.draw(c, i, s)
		// the bar's filled end: red-ish for danger, white otherwise
		r, g, _, _ := c.Image().At(8, 72-72/7+2).RGBA()
		if danger := r>>8 > 200 && g>>8 < 200; danger != want {
			t.Errorf("key %d: bar colour r=%d g=%d", i, r>>8, g>>8)
		}
	}
}

func TestDoubleTap(t *testing.T) {
	p, _, clk := setup(Options{DoubleTapWindow: 300 * time.Millisecond})
	r := &recorder{}
	var last Press
	p.Set(5, &Key{OnPress: r.fn("tap"), OnDoubleTap: r.fn("double"), OnRelease: func(pr Press) { last = pr }})

	hold(p, clk, 5, 80*time.Millisecond)
	r.expect(t) // waiting for a possible second tap
	p.tick(clk.add(200 * time.Millisecond))
	r.expect(t)
	p.tick(clk.add(150 * time.Millisecond))
	r.expect(t, "tap")

	hold(p, clk, 5, 80*time.Millisecond)
	clk.add(150 * time.Millisecond)
	if s := func() State { p.input(keys(5), clk.t); return p.state(5, clk.t, false) }(); s.Taps != 2 {
		t.Errorf("second press Taps = %d", s.Taps)
	}
	p.input(keys(), clk.add(80*time.Millisecond))
	r.expect(t, "double")
	if last.Taps != 2 {
		t.Errorf("release %+v", last)
	}
	p.tick(clk.add(time.Second))
	r.expect(t) // no stray single tap afterwards

	// Keys without OnDoubleTap are not delayed.
	p.Set(6, &Key{OnPress: r.fn("plain")})
	hold(p, clk, 6, 80*time.Millisecond)
	r.expect(t, "plain")
}

func TestDoubleTapThenHold(t *testing.T) {
	p, _, clk := setup(Options{HoldTime: time.Second})
	r := &recorder{}
	p.Set(0, &Key{OnPress: r.fn("tap"), OnDoubleTap: r.fn("double"), OnHold: r.fn("hold")})
	hold(p, clk, 0, 80*time.Millisecond)
	clk.add(100 * time.Millisecond)
	hold(p, clk, 0, 1500*time.Millisecond) // second press turns into a hold
	p.tick(clk.add(time.Second))
	r.expect(t, "hold")
}

func TestRepeat(t *testing.T) {
	p, _, clk := setup(Options{})
	r := &recorder{}
	p.Set(1, &Key{OnPress: r.fn("step"), Repeat: 100 * time.Millisecond, RepeatDelay: 400 * time.Millisecond,
		OnHold: r.fn("hold")}) // ignored: repeating keys have no holds
	p.input(keys(1), clk.t)
	r.expect(t, "step") // immediately on down
	for range 7 {
		p.tick(clk.add(50 * time.Millisecond)) // 350ms
	}
	r.expect(t)
	for range 7 {
		p.tick(clk.add(50 * time.Millisecond)) // 700ms: repeats at 400, 500, 600, 700
	}
	r.expect(t, "step", "step", "step", "step")
	p.input(keys(), clk.t)
	p.tick(clk.add(time.Second))
	r.expect(t)
	if s := p.state(1, clk.t, false); s.Holding {
		t.Error("repeating key shows hold progress")
	}
}

func TestReleaseReportsDuration(t *testing.T) {
	p, _, clk := setup(Options{})
	var got []time.Duration
	p.Set(2, &Key{OnRelease: func(pr Press) { got = append(got, pr.Duration) }})
	hold(p, clk, 2, 120*time.Millisecond)
	hold(p, clk, 2, 5*time.Second)
	if len(got) != 2 || got[0] != 120*time.Millisecond || got[1] != 5*time.Second {
		t.Errorf("durations %v", got)
	}
}

// PANEL_GALLERY=/tmp/hold.png go test ./panel -run Gallery renders keys at
// several moments of a two-level hold and of a danger hold.
func TestHoldGallery(t *testing.T) {
	out := os.Getenv("PANEL_GALLERY")
	if out == "" {
		t.Skip("set PANEL_GALLERY to write the gallery")
	}
	p, _, clk := setup(Options{})
	p.Set(0, &Key{
		Draw: func(c *tile.Canvas, s State) {
			bg := tile.Green
			if s.Holding {
				bg = tile.Blue
			}
			c.Fill(bg)
			c.Text(tile.Box(0, 4, 72, 36), "Windows", tile.TextStyle{Size: 14})
		},
		Holds: []Hold{
			{After: time.Second, Label: "shut down", Do: func() {}},
			{After: 3 * time.Second, Label: "force stop", Do: func() {}},
		},
	})
	// a danger level fills the bar in red
	p.Set(1, &Key{
		Draw: func(c *tile.Canvas, s State) {
			c.Fill(tile.Hex("#991b1b"))
			c.Text(tile.Box(0, 4, 72, 36), "kill", tile.TextStyle{Size: 14})
		},
		Holds: []Hold{{After: 3 * time.Second, Label: "force stop", Danger: true, Do: func() {}}},
	})
	var imgs []image.Image
	p.input(keys(0, 1), clk.t)
	for _, key := range []int{0, 1} {
		for _, ms := range []int{0, 600, 1200, 2000, 2900} {
			at := clk.t.Add(time.Duration(ms) * time.Millisecond)
			imgs = append(imgs, p.Render(at)[key])
		}
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tile.Grid(imgs, 5, 8, tile.Hex("#2b2b2b"))); err != nil {
		t.Fatal(err)
	}
}

func TestSetDuringPressUsesPinnedKey(t *testing.T) {
	p, _, clk := setup(Options{HoldTime: time.Second})
	r := &recorder{}
	p.Set(0, &Key{OnDown: r.fn("down a"), OnPress: r.fn("a"), OnHold: r.fn("hold a"), OnRelease: func(Press) { r.got = append(r.got, "release a") }})
	p.input(keys(0), clk.t)
	r.expect(t, "down a")
	p.Set(0, &Key{OnPress: r.fn("b"), OnHold: r.fn("hold b"), OnRelease: func(Press) { r.got = append(r.got, "release b") }})
	p.tick(clk.add(300 * time.Millisecond))
	p.input(keys(), clk.t)
	r.expect(t, "a", "release a")
	// a hold that started on a reaches its level on a
	p.Set(0, &Key{OnHold: r.fn("hold a")})
	p.input(keys(0), clk.add(time.Second))
	p.Set(0, &Key{OnHold: r.fn("hold b")})
	p.tick(clk.add(1100 * time.Millisecond))
	p.input(keys(), clk.t)
	r.expect(t, "hold a")
}

func TestSetDropsPendingTap(t *testing.T) {
	p, _, clk := setup(Options{})
	r := &recorder{}
	p.Set(0, &Key{OnPress: r.fn("old"), OnDoubleTap: r.fn("double")})
	hold(p, clk, 0, 50*time.Millisecond)
	p.Set(0, &Key{OnPress: r.fn("new")})
	p.tick(clk.add(time.Second))
	r.expect(t)
}

func TestRepeatOnSwappedKeyDoesNotSpin(t *testing.T) {
	p, _, clk := setup(Options{})
	n := 0
	p.Set(1, &Key{OnPress: func() {}})
	p.input(keys(1), clk.t)
	p.Set(1, &Key{OnPress: func() { n++ }, Repeat: time.Nanosecond})
	p.tick(clk.add(50 * time.Millisecond))
	p.input(keys(), clk.t)
	if n != 0 {
		t.Errorf("swapped-in repeating key ran %d times", n)
	}
	// a repeating key whose schedule is lost restarts the delay
	p.Set(1, &Key{OnPress: func() { n++ }, Repeat: time.Nanosecond})
	p.input(keys(1), clk.add(time.Second))
	n = 0
	p.pressed[1].nextRepeat = time.Time{}
	p.tick(clk.add(50 * time.Millisecond))
	if n != 0 {
		t.Errorf("lost schedule caught up %d repeats", n)
	}
	p.pressed[1].nextRepeat = clk.t.Add(-time.Hour)
	p.tick(clk.add(time.Millisecond))
	if n != 0 {
		t.Errorf("stale schedule caught up %d repeats", n)
	}
}

func TestHoldsFuncChanging(t *testing.T) {
	p, _, clk := setup(Options{})
	r := &recorder{}
	calls := 0
	armed := true
	p.Set(0, &Key{
		OnPress: r.fn("tap"),
		HoldsFunc: func() []Hold {
			calls++
			if !armed {
				return nil
			}
			return []Hold{{After: time.Second, Label: "stop", Do: r.fn("stop")}, {After: 3 * time.Second, Label: "kill", Do: r.fn("kill")}}
		},
	})
	p.input(keys(0), clk.t)
	p.tick(clk.add(500 * time.Millisecond))
	before := calls
	for range 5 {
		p.state(0, clk.t, false) // drawing uses the cached levels
	}
	if calls != before {
		t.Errorf("state called HoldsFunc %d times", calls-before)
	}
	if s := p.state(0, clk.t, false); !s.Holding || s.HoldLabel != "stop" {
		t.Errorf("armed state %+v", s)
	}
	armed = false
	p.tick(clk.add(time.Second))
	if s := p.state(0, clk.t, false); s.Holding {
		t.Errorf("disarmed key still shows a hold: %+v", s)
	}
	p.input(keys(), clk.t)
	r.expect(t, "tap") // no levels any more: a tap
	if calls > 4 {
		t.Errorf("HoldsFunc called %d times for down, two ticks and a release", calls)
	}
}

func TestCallbackPanicsAreContained(t *testing.T) {
	var logged []string
	p, _, clk := setup(Options{Logf: func(f string, a ...any) { logged = append(logged, f) }})
	released := false
	p.Set(0, &Key{
		OnDown:    func() { panic("down") },
		OnPress:   func() { panic("press") },
		HoldsFunc: func() []Hold { panic("holds") },
		OnRelease: func(Press) { released = true },
	})
	hold(p, clk, 0, 100*time.Millisecond)
	if !released {
		t.Error("release skipped after a panic")
	}
	if len(logged) < 3 {
		t.Errorf("panics not logged: %v", logged)
	}
	p.Set(1, &Key{OnHold: func() { panic("hold") }})
	hold(p, clk, 1, 2*time.Second)
	p.Set(2, &Key{OnRelease: func(Press) { panic("release") }})
	hold(p, clk, 2, 100*time.Millisecond)
}

func TestOnDownNotForWakingPress(t *testing.T) {
	p, _, clk := setup(Options{DimAfter: time.Minute})
	downs := 0
	p.Set(0, &Key{OnDown: func() { downs++ }})
	clk.add(2 * time.Minute)
	hold(p, clk, 0, 50*time.Millisecond)
	if downs != 0 {
		t.Error("waking press ran OnDown")
	}
	hold(p, clk, 0, 50*time.Millisecond)
	if downs != 1 {
		t.Errorf("OnDown ran %d times", downs)
	}
}

func TestLateSecondPressKeepsFirstTap(t *testing.T) {
	p, _, clk := setup(Options{DoubleTapWindow: 300 * time.Millisecond})
	r := &recorder{}
	p.Set(0, &Key{OnPress: r.fn("tap"), OnDoubleTap: r.fn("double")})
	hold(p, clk, 0, 50*time.Millisecond)
	// the next press comes after the window, before any tick
	p.input(keys(0), clk.add(time.Second))
	r.expect(t, "tap")
	p.input(keys(), clk.add(50*time.Millisecond))
	p.tick(clk.add(time.Second))
	r.expect(t, "tap")
}
