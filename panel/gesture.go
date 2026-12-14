package panel

import (
	"sort"
	"time"
)

// Hold is one level of a long press: holding the key for After selects it,
// and releasing runs the deepest level reached. The deepest level of all
// runs as soon as it is reached, without waiting for the release, since
// holding longer cannot change anything.
type Hold struct {
	After time.Duration // press length that reaches this level
	Label string        // shown while this level is the one a release would run
	Do    func()
	// Danger marks a level that is hard to undo (a force stop, say): the
	// panel's hold bar fills in red rather than white while it is armed.
	Danger bool
}

// Press is what OnRelease learns about a finished press.
type Press struct {
	Duration time.Duration
	Level    int // index of the hold level that ran, or -1 for a tap
	Taps     int // 1, or 2 when this press completed a double tap
}

// press tracks one key that is down. The key is pinned when it goes down:
// if Set replaces it meanwhile, the press still finishes on the key that
// saw it start.
type press struct {
	key        *Key
	t0         time.Time
	fired      bool      // the deepest hold level already ran
	swallowed  bool      // the press woke the deck and does nothing else
	second     bool      // second press of a possible double tap
	nextRepeat time.Time // for repeating keys
	levels     []Hold    // hold levels as of the last tick, for drawing
}

// pendingTap is a lone tap waiting to see whether a second one follows.
type pendingTap struct {
	key      *Key
	deadline time.Time
}

// call runs a key callback, logging instead of crashing if it panics.
func (p *Panel) call(i int, what string, fn func()) {
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			p.opts.Logf("panel: key %d: %s panicked: %v", i, what, r)
		}
	}()
	fn()
}

// levels returns the hold levels a key has right now, sorted, or nil.
func (p *Panel) levels(i int, k *Key) []Hold {
	if k == nil || k.Repeat > 0 {
		return nil
	}
	var holds []Hold
	ok := true
	p.call(i, "hold check", func() {
		if k.CanHold != nil && !k.CanHold() {
			ok = false
			return
		}
		holds = k.Holds
		if k.HoldsFunc != nil {
			holds = k.HoldsFunc()
		}
	})
	if !ok {
		return nil
	}
	if len(holds) == 0 {
		if k.OnHold == nil {
			return nil
		}
		return []Hold{{After: p.holdTime(k), Do: k.OnHold}}
	}
	levels := make([]Hold, 0, len(holds))
	for i, h := range holds {
		if h.After <= 0 {
			h.After = p.holdTime(k) * time.Duration(i+1)
		}
		levels = append(levels, h)
	}
	sort.SliceStable(levels, func(a, b int) bool { return levels[a].After < levels[b].After })
	return levels
}

func (p *Panel) holdTime(k *Key) time.Duration {
	if k != nil && k.HoldTime > 0 {
		return k.HoldTime
	}
	return p.opts.HoldTime
}

func (p *Panel) repeatDelay(k *Key) time.Duration {
	if k.RepeatDelay > 0 {
		return k.RepeatDelay
	}
	return p.opts.RepeatDelay
}

func (p *Panel) doubleTapWindow(k *Key) time.Duration {
	if k.DoubleTapWindow > 0 {
		return k.DoubleTapWindow
	}
	return p.opts.DoubleTapWindow
}

// reached is the index of the deepest level a press of length d reaches, or -1.
func reached(levels []Hold, d time.Duration) int {
	lvl := -1
	for i, h := range levels {
		if d >= h.After {
			lvl = i
		}
	}
	return lvl
}

// state uses the hold levels cached on the press, so drawing never calls
// HoldsFunc.
func (p *Panel) state(i int, now time.Time, dim bool) State {
	s := State{Key: i, Now: now, Dimmed: dim, HoldLevel: -1}
	pr := p.pressed[i]
	if pr == nil || pr.swallowed {
		return s
	}
	s.Pressed = true
	if pr.second {
		s.Taps = 2
	} else {
		s.Taps = 1
	}
	held := now.Sub(pr.t0)
	levels := pr.levels
	if pr.fired || len(levels) == 0 || held <= p.opts.HoldFeedback {
		return s
	}
	s.Holding = true
	s.HoldLevel = reached(levels, held)
	s.HoldLabel = levels[max(0, s.HoldLevel)].Label
	s.HoldDanger = levels[max(0, s.HoldLevel)].Danger
	s.HoldMarks = make([]float64, len(levels))
	span := levels[len(levels)-1].After - p.opts.HoldFeedback
	for j, h := range levels {
		s.HoldMarks[j] = 1
		if span > 0 {
			s.HoldMarks[j] = clamp(float64(h.After-p.opts.HoldFeedback) / float64(span))
		}
	}
	s.HoldProgress = 1
	if span > 0 {
		s.HoldProgress = clamp(float64(held-p.opts.HoldFeedback) / float64(span))
	}
	return s
}

func clamp(v float64) float64 { return max(0, min(1, v)) }

// input turns a key report into presses, releases and gestures.
func (p *Panel) input(states []bool, now time.Time) {
	wasDim := p.dimmed(now)
	for i, down := range states {
		if i >= p.model.Keys {
			break
		}
		pr := p.pressed[i]
		switch {
		case down && pr == nil:
			p.mu.Lock()
			p.lastInput = now
			p.mu.Unlock()
			k := p.key(i)
			pr = &press{key: k, t0: now, swallowed: wasDim}
			p.pressed[i] = pr
			if pr.swallowed || k == nil {
				continue
			}
			if pt, ok := p.pending[i]; ok {
				switch {
				case pt.key != k:
					delete(p.pending, i) // the key was replaced
				case now.Before(pt.deadline):
					pr.second = true
					delete(p.pending, i)
				default:
					// the window closed before tick saw it: that tap was single
					delete(p.pending, i)
					p.call(i, "OnPress", k.OnPress)
				}
			}
			p.call(i, "OnDown", k.OnDown)
			if k.Repeat > 0 && k.OnPress != nil {
				p.call(i, "OnPress", k.OnPress)
				pr.nextRepeat = now.Add(p.repeatDelay(k))
			}
			pr.levels = p.levels(i, k)
		case !down && pr != nil:
			delete(p.pressed, i)
			if pr.swallowed {
				continue
			}
			p.release(i, pr, now)
		}
	}
}

func (p *Panel) release(i int, pr *press, now time.Time) {
	k := pr.key
	if k == nil {
		return
	}
	info := Press{Duration: now.Sub(pr.t0), Level: -1, Taps: 1}
	switch {
	case k.Repeat > 0:
		// the presses already ran while the key was down
	case pr.fired:
		info.Level = len(pr.levels) - 1
	default:
		levels := p.levels(i, k)
		if lvl := reached(levels, info.Duration); lvl >= 0 {
			info.Level = lvl
			p.call(i, "hold", levels[lvl].Do)
		} else if k.OnDoubleTap == nil {
			p.call(i, "OnPress", k.OnPress)
		} else if pr.second {
			info.Taps = 2
			p.call(i, "OnDoubleTap", k.OnDoubleTap)
		} else {
			// Wait to see whether a second tap follows.
			p.pending[i] = pendingTap{key: k, deadline: now.Add(p.doubleTapWindow(k))}
		}
	}
	if k.OnRelease != nil {
		p.call(i, "OnRelease", func() { k.OnRelease(info) })
	}
}

// tick runs what depends on time alone: deepest hold levels, repeats, and
// single taps whose double-tap window closed. It asks each pressed key for
// its hold levels once.
func (p *Panel) tick(now time.Time) {
	for i, pr := range p.pressed {
		k := pr.key
		if pr.swallowed || k == nil {
			continue
		}
		if k.Repeat > 0 {
			if k.OnPress == nil {
				continue
			}
			// A missing or stale schedule (the deck stalled, the clock
			// jumped) restarts the delay rather than catching up.
			if pr.nextRepeat.IsZero() || now.Sub(pr.nextRepeat) > max(time.Second, 10*k.Repeat) {
				pr.nextRepeat = now.Add(p.repeatDelay(k))
			}
			for !now.Before(pr.nextRepeat) {
				p.call(i, "OnPress", k.OnPress)
				pr.nextRepeat = pr.nextRepeat.Add(k.Repeat)
			}
			continue
		}
		if pr.fired {
			continue
		}
		pr.levels = p.levels(i, k)
		if levels := pr.levels; len(levels) > 0 && now.Sub(pr.t0) >= levels[len(levels)-1].After {
			pr.fired = true
			p.call(i, "hold", levels[len(levels)-1].Do)
		}
	}
	for i, pt := range p.pending {
		if now.Before(pt.deadline) {
			continue
		}
		delete(p.pending, i)
		// a key replaced since the tap does not get it
		if k := p.key(i); k == pt.key {
			p.call(i, "OnPress", k.OnPress)
		}
	}
}

// busy says whether timing matters right now, so Run polls quickly.
func (p *Panel) busy() bool { return len(p.pressed) > 0 || len(p.pending) > 0 }
