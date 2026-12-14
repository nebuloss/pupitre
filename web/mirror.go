package web

import (
	"image"
	"slices"
	"sync"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/streamdeck"
)

// mirrored runs a real deck and a simulated one as one device.
type mirrored struct {
	real panel.Device
	sim  *Deck

	in   chan []bool   // key states read from the real deck
	dead chan struct{} // closed when reading the real deck failed
	err  error         // why, set before dead is closed
	stop chan struct{}
	wg   sync.WaitGroup
	once sync.Once

	// owned by ReadKeys
	realKeys, simKeys, merged []bool
}

// realPoll is how long the reader waits on the real deck before checking
// whether the mirror was closed.
const realPoll = 100 * time.Millisecond

// Mirror returns a device that shows every image on both real and sim, and
// reads keys from both: a key counts as down while it is down on either,
// and ReadKeys reports each change of that merged state. An error reading
// the real deck is returned by ReadKeys, so callers can reopen it as usual.
// sim takes the real deck's model if it had another, and forgets presses
// queued before.
//
// The real deck is read by a goroutine; the returned device is an
// io.Closer, and Close (before closing the real deck) stops it.
func Mirror(real panel.Device, sim *Deck) panel.Device {
	m := real.Model()
	if sim.Model() != m {
		sim.SetModel(m)
	}
	sim.Flush()
	d := &mirrored{real: real, sim: sim, in: make(chan []bool), dead: make(chan struct{}), stop: make(chan struct{}),
		realKeys: make([]bool, m.Keys), simKeys: sim.Pressed(), merged: make([]bool, m.Keys)}
	d.merge()
	d.wg.Add(1)
	go d.read()
	return d
}

func (d *mirrored) read() {
	defer d.wg.Done()
	for {
		select {
		case <-d.stop:
			return
		default:
		}
		s, err := d.real.ReadKeys(realPoll)
		if err != nil {
			d.err = err
			close(d.dead)
			return
		}
		if s == nil {
			continue
		}
		select {
		case d.in <- s:
		case <-d.stop:
			return
		}
	}
}

// Close stops reading the real deck; it does not close either deck.
func (d *mirrored) Close() error {
	d.once.Do(func() { close(d.stop) })
	d.wg.Wait()
	return nil
}

func (d *mirrored) Model() streamdeck.Model { return d.real.Model() }

func (d *mirrored) SetImage(key int, img image.Image) error {
	d.sim.SetImage(key, img)
	return d.real.SetImage(key, img)
}

func (d *mirrored) SetBrightness(percent int) error {
	d.sim.SetBrightness(percent)
	return d.real.SetBrightness(percent)
}

// merge recomputes the merged state and says whether it changed.
func (d *mirrored) merge() bool {
	changed := false
	for i := range d.merged {
		v := (i < len(d.realKeys) && d.realKeys[i]) || (i < len(d.simKeys) && d.simKeys[i])
		if v != d.merged[i] {
			d.merged[i], changed = v, true
		}
	}
	return changed
}

func (d *mirrored) ReadKeys(timeout time.Duration) ([]bool, error) {
	var expired <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		expired = t.C
	}
	for {
		// a closed simulator just stops contributing presses
		if s, ok, _ := d.sim.pop(); ok {
			d.simKeys = s
			if d.merge() {
				return slices.Clone(d.merged), nil
			}
			continue
		}
		var wait <-chan time.Time
		if timeout > 0 {
			wait = expired
		} else {
			closed := make(chan time.Time)
			close(closed)
			wait = closed
		}
		select {
		case s := <-d.in:
			d.realKeys = s
			if d.merge() {
				return slices.Clone(d.merged), nil
			}
		case <-d.dead:
			return nil, d.err
		case <-d.sim.ready:
		case <-wait:
			return nil, nil
		}
	}
}
