package main

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/tile"
)

const graphSamples = 58

// Colours of a VM key, by state. Each state also has its own badge shape,
// so none depends on telling red from green.
var (
	colOff      = tile.Hex("#7f1d1d") // stopped
	colBusy     = tile.Hex("#c2410c") // starting, stopping, rebooting...
	colOn       = tile.Hex("#15803d") // running
	colSelected = tile.Hex("#2563eb") // tapped, its actions showing
	colError    = tile.Hex("#dc2626")
	colErrorLit = tile.Hex("#ef4444") // the other half of an error's pulse
	colLocked   = tile.Hex("#6d28d9") // backup, snapshot, migrate...
	colMissing  = tile.Hex("#334155")
	colCPUBar   = tile.Hex("#86efac")
)

// Colours of the other keys.
var (
	colGhost      = tile.Hex("#2b3544") // free VM places, actions that do not apply
	colStat       = tile.Hex("#1e3a5f") // stat keys and the page key
	colStatWarn   = tile.Hex("#b45309")
	colStatBad    = tile.Hex("#b91c1c")
	colStatBadLit = tile.Hex("#dc2626") // the other half of a critical pulse
	colStatLine   = tile.Hex("#5eead4") // icons, graphs and bars of a normal stat
	colDetail     = tile.Hex("#1e40af") // stat keys showing the selected VM
	colDetailLine = tile.Hex("#93c5fd")
	colNav        = tile.Hex("#2563eb") // up and down page keys
	colNavLit     = tile.Hex("#60a5fa") // a page key while tapped
	colBlank      = tile.Hex("#161b22") // keys with nothing assigned
	colStart      = tile.Hex("#15803d")
	colShutdown   = tile.Hex("#b45309")
	colRestart    = tile.Hex("#2563eb")
	colKill       = tile.Hex("#991b1b")
	colPillText   = tile.Hex("#111827")
)

// frameOf numbers the panel's 500 ms redraws, for animations: busy keys
// spin and stripe, errors and critical stats pulse.
func frameOf(t time.Time) int { return int(t.UnixMilli() / 500) }

const (
	// shortHold is how long shut down and restart are held: long enough
	// that brushing the key does nothing, short enough not to annoy.
	shortHold = 600 * time.Millisecond
	// tapGuard is how soon after a selection an action tap counts. The
	// action column shows page keys until a VM is selected, so a tap that
	// quick was most likely meant for them.
	tapGuard = 400 * time.Millisecond
)

// UI builds the panel's keys from the config and handles selection: a tap
// on a VM selects it for a few seconds, and the action keys show what can
// be done to it.
type UI struct {
	p    *panel.Panel
	host *Host
	act  *Actions
	now  func() time.Time

	mu                 sync.Mutex
	cfg                Config
	selected           int          // vmid, 0 for none
	selectedAt, until  time.Time    // when it was selected, when that ends
	graphs             map[int]bool // stat keys showing their history
	sensors            map[int]int  // temperature keys: which sensor is shown
	vms                []KeyConfig  // VMs paged through the VM slots
	page               int
	slotVM             map[int]int     // VM slot -> vmid last drawn there while not pressed
	pins               map[int]pin     // action slot -> the press under way
	flashUp, flashDown time.Time       // page keys stay lit briefly after a tap
	alerting           map[string]bool // alerts already seen, so each wakes the deck once
	firmware           bool            // the host can reboot into its firmware setup
}

// pin is what an action key offered when it went down; the release or hold
// acts on that, and only if the key still offers the same thing.
type pin struct {
	at   time.Time
	idle bool    // no VM was selected: the key was a page or stat key
	id   int     // the selected VM
	act  *action // what the key offered for it, nil for nothing
}

func newUI(p *panel.Panel, h *Host, a *Actions) *UI {
	return &UI{p: p, host: h, act: a, now: time.Now, graphs: map[int]bool{}, sensors: map[int]int{},
		slotVM: map[int]int{}, pins: map[int]pin{}, alerting: map[string]bool{}, firmware: firmwareSetupSupported()}
}

// tapVM selects VM id; but if its key shows an error, the tap only
// acknowledges it (and the next tap selects). VM keys never act on a VM.
func (u *UI) tapVM(id int) {
	if u.act.state(id) == "" && u.act.ack(id) {
		u.p.Refresh()
		return
	}
	u.selectVM(id)
}

// checkAlerts wakes the deck once for each new alert: a host sensor above
// its critical temperature, a ZFS pool not ONLINE, or a VM key showing an
// error (a crash). It only draws attention; it never acts.
func (u *UI) checkAlerts() {
	cur := map[string]bool{}
	for _, a := range u.host.alerts() {
		cur[a] = true
	}
	for _, id := range u.act.flashIDs() {
		cur["vm:"+strconv.Itoa(id)] = true
	}
	u.mu.Lock()
	wake := false
	for a := range cur {
		if !u.alerting[a] {
			wake = true
		}
	}
	u.alerting = cur
	u.mu.Unlock()
	if wake {
		u.p.Wake()
	}
}

func (u *UI) config() Config {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.cfg
}

// selection returns the selected VM and how much of its time is left (0
// to 1). It does not run out while an action key is held for it.
func (u *UI) selection(now time.Time) (int, float64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.selected == 0 {
		return 0, 0
	}
	left := u.until.Sub(now)
	if left <= 0 {
		if !u.heldLocked() {
			u.selected = 0
			return 0, 0
		}
		left = 0
	}
	return u.selected, min(1, left.Seconds()/u.cfg.SelectSeconds)
}

// heldLocked says whether an action key is down for the selected VM.
func (u *UI) heldLocked() bool {
	for _, p := range u.pins {
		if !p.idle && p.id == u.selected {
			return true
		}
	}
	return false
}

func (u *UI) selectVM(id int) {
	now := u.now()
	u.mu.Lock()
	if u.selected == id {
		u.selected = 0
	} else {
		u.selected = id
		u.selectedAt = now
		u.until = now.Add(time.Duration(u.cfg.SelectSeconds * float64(time.Second)))
	}
	u.mu.Unlock()
	u.p.Refresh()
}

func (u *UI) deselect() {
	u.mu.Lock()
	u.selected = 0
	u.mu.Unlock()
	u.p.Refresh()
}

// showError replaces the panel with a config error on key 0, until a config
// loads.
func (u *UI) showError(err error) {
	u.p.Clear()
	u.p.Set(0, &panel.Key{Draw: func(c *tile.Canvas, s panel.State) {
		c.Fill(colError)
		drawBadge(c, badgeError, 0)
		c.Text(c.Bounds().Inset(4), "config\nerror", tile.TextStyle{Size: float64(c.Size()) * 14 / 72, MinSize: 7})
	}})
}

// apply lays the keys out for cfg.
func (u *UI) apply(cfg Config) {
	u.mu.Lock()
	u.cfg = cfg
	u.selected = 0
	u.graphs = map[int]bool{}
	u.sensors = map[int]int{}
	u.slotVM = map[int]int{}
	u.pins = map[int]pin{}
	u.vms, u.page = nil, 0
	u.mu.Unlock()
	u.p.Clear()
	for idx, k := range cfg.Keys {
		switch {
		case k.VM != 0:
			u.p.Set(idx, u.vmKey(k))
		case k.Stat != "":
			u.p.Set(idx, u.statKey(idx, k))
		}
	}
	for slot, idx := range cfg.Actions {
		u.p.Set(idx, u.actionKey(slot))
	}
	for i, idx := range cfg.VMSlots {
		u.p.Set(idx, u.slotKey(i))
	}
	u.refreshVMs()
}

func fmtDuration(s float64) string {
	switch {
	case s < 3600:
		return fmt.Sprintf("%dm", int(s/60))
	case s < 48*3600:
		return fmt.Sprintf("%dh", int(s/3600))
	}
	return fmt.Sprintf("%dd", int(s/86400))
}

// fmtElapsed is how long a job has run: "12s", "3m", "1h".
func fmtElapsed(d time.Duration) string {
	switch s := d.Seconds(); {
	case s < 60:
		return fmt.Sprintf("%ds", int(s))
	case s < 3600:
		return fmt.Sprintf("%dm", int(s/60))
	default:
		return fmt.Sprintf("%dh", int(s/3600))
	}
}

func fmtSize(n float64) string {
	unit := ""
	for _, u := range []string{"K", "M", "G", "T", "P"} {
		if n < 1000 {
			break
		}
		n, unit = n/1024, u
	}
	if n < 10 && unit != "" {
		return fmt.Sprintf("%.1f%s", n, unit)
	}
	return fmt.Sprintf("%.0f%s", n, unit)
}

// badge is the shape in a VM key's corner that says its state.
type badge int

const (
	badgeNone  badge = iota
	badgeOn          // a play triangle
	badgeOff         // a square
	badgeBusy        // a spinning arc
	badgeLock        // a padlock
	badgeError       // "!"
)

// vmView is everything a VM key shows.
type vmView struct {
	label, status string
	icon          *tile.Icon
	bg            color.Color
	badge         badge
	stripes       bool    // busy: moving diagonal stripes
	cpu           float64 // 0..1, or -1 for no bar
	progress      float64 // our shutdown against shutdown_timeout, 0..1, or -1
	selLeft       float64 // remaining selection, 0..1, or 0
	frame         int
}

// lockedStates are the busy states that lock the VM rather than run a job
// on it.
var lockedStates = map[string]bool{"backup": true, "snapshot": true, "migrating": true}

func (u *UI) vmView(k KeyConfig, now time.Time) vmView {
	if k.VM == hostID {
		return u.hostView(k, now)
	}
	id := k.VM
	snap := u.act.snapshot()
	conf := snap.conf(id)
	v := vmView{label: k.Label, icon: tile.Icons[k.Icon], cpu: -1, progress: -1, frame: frameOf(now)}
	if v.label == "" {
		v.label = conf.name
	}
	if v.label == "" {
		v.label = fmt.Sprint(id)
	}
	if v.icon == nil {
		v.icon = tile.Icons["monitor"]
	}
	state := u.act.state(id)
	f, flashing := u.act.flashed(id)
	switch {
	case state != "":
		v.bg, v.badge, v.stripes, v.status = colBusy, badgeBusy, true, state
		if lockedStates[state] {
			v.bg, v.badge, v.stripes = colLocked, badgeLock, false
		}
		if d, ok := u.act.elapsed(id); ok {
			v.status += " " + fmtElapsed(d)
		}
		if p, ok := u.act.progress(id); ok {
			v.progress = p
		}
	case flashing:
		v.bg, v.badge, v.status = colError, badgeError, f.text
		if v.frame%2 == 1 {
			v.bg = colErrorLit
		}
	case conf.missing:
		v.bg, v.status = colMissing, "missing"
	case conf.lock != "":
		// locked (backup, snapshot...), running or not
		v.bg, v.badge, v.status = colLocked, badgeLock, conf.lock
	case snap.isRunning(id):
		v.bg, v.badge, v.status = colOn, badgeOn, "on"
		cpu, cpuOK, up, upOK := u.host.vm(id)
		if cpuOK {
			v.status = fmt.Sprintf("%.0f%%", cpu)
			v.cpu = cpu / 100
		}
		if upOK {
			if cpuOK {
				v.status += " · "
			} else {
				v.status = ""
			}
			v.status += fmtDuration(up)
		}
	default:
		v.bg, v.badge, v.status = colOff, badgeOff, "off"
		if n := u.act.note(id); n != "" {
			v.status = n
		}
	}
	if sel, left := u.selection(now); sel == id {
		v.bg, v.selLeft, v.stripes = colSelected, left, false
	}
	return v
}

func drawVM(c *tile.Canvas, v vmView) {
	n := c.Size()
	f := float64(n) / 72
	px := func(v float64) int { return int(math.Round(v * f)) }
	c.Fill(v.bg)
	if v.stripes {
		stripes(c, tile.Alpha(tile.White, 0.10), 5, float64(v.frame*5))
	}
	c.Icon(v.icon, tile.Box(px(20), px(4), px(32), px(30)), tile.White)
	drawBadge(c, v.badge, v.frame)
	label := strings.ReplaceAll(v.label, "\n", " ")
	c.Text(tile.Box(2, px(34), n-4, px(17)), label, tile.TextStyle{Size: 14 * f, MinSize: 8})
	c.Text(tile.Box(2, px(50), n-4, px(14)), v.status, tile.TextStyle{Font: tile.Medium, Size: 12 * f, MinSize: 8, Color: tile.White})
	bar := px(5)
	switch {
	case v.selLeft > 0:
		c.StrokeRoundRect(c.Bounds(), 6*f, 3*f, tile.White)
		c.FillRect(tile.Box(0, n-bar, int(float64(n)*v.selLeft), bar), tile.White)
	case v.progress >= 0:
		c.FillRect(tile.Box(0, n-bar, n, bar), tile.Alpha(tile.Black, 0.35))
		c.FillRect(tile.Box(0, n-bar, max(2, int(float64(n)*v.progress)), bar), tile.Alpha(tile.White, 0.85))
	case v.cpu >= 0:
		c.FillRect(tile.Box(0, n-bar, n, bar), tile.Alpha(tile.Black, 0.35))
		c.FillRect(tile.Box(0, n-bar, max(2, int(float64(n)*v.cpu)), bar), colCPUBar)
	}
}

// drawBadge draws a VM key's state badge in its top right corner.
func drawBadge(c *tile.Canvas, b badge, frame int) {
	if b == badgeNone {
		return
	}
	f := float64(c.Size()) / 72
	cx, cy := 62*f, 10*f
	c.Circle(cx, cy, 7.5*f, tile.Alpha(tile.Black, 0.35))
	switch b {
	case badgeOn:
		c.Polygon([]tile.Point{{X: cx - 2.5*f, Y: cy - 4*f}, {X: cx + 4*f, Y: cy}, {X: cx - 2.5*f, Y: cy + 4*f}}, tile.White)
	case badgeOff:
		c.FillPath(tile.NewPath().Rect(cx-3.5*f, cy-3.5*f, cx+3.5*f, cy+3.5*f), tile.White)
	case badgeBusy:
		a := float64(frame%4) * math.Pi / 2
		c.StrokePath(tile.NewPath().Arc(cx, cy, 4*f, a, a+4.2), 2*f, tile.White)
	case badgeLock:
		c.Icon(tile.Icons["lock"], tile.Box(int(cx-5*f), int(cy-5*f), int(10*f), int(10*f)), tile.White)
	case badgeError:
		c.Text(tile.Box(int(cx-6*f), int(cy-7*f), int(12*f), int(14*f)), "!", tile.TextStyle{Size: 12 * f})
	}
}

// stripes covers the key with diagonal stripes of width w (at 72 px),
// shifted right by off: moving off a little each frame makes them crawl.
func stripes(c *tile.Canvas, col color.Color, w, off float64) {
	f := float64(c.Size()) / 72
	step := 2 * w * math.Sqrt2
	off = math.Mod(off, step)
	for x := -80.0; x < 160; x += step {
		c.Line((x+off)*f, 80*f, (x+off+80)*f, -8*f, w*f, col)
	}
}

func (u *UI) vmKey(k KeyConfig) *panel.Key {
	return &panel.Key{
		Draw:    func(c *tile.Canvas, s panel.State) { drawVM(c, u.vmView(k, s.Now)) },
		OnPress: func() { u.tapVM(k.VM) },
	}
}

// action is one thing the action column offers for the selected VM.
type action struct {
	kind   string // what it does, to tell whether a key still offers the same
	label  string
	target string // the VMs it acts on, named on the key for safety
	icon   string
	bg     color.Color
	hazard bool         // hard to undo: hazard stripes
	press  func()       // one press runs it
	hold   []panel.Hold // or it needs a hold
	note   string       // shown instead when the action is not possible
}

// actions returns what the three action slots offer for VM id: slot 0
// start or shut down, slot 1 restart, slot 2 force stop. It reads only the
// snapshot, so it is cheap enough to call on every frame.
func (u *UI) actions(id int) [3]*action {
	if id == hostID {
		return u.hostActions()
	}
	var out [3]*action
	snap := u.act.snapshot()
	conf := snap.conf(id)
	state := u.act.state(id)
	running := snap.isRunning(id)
	hold := time.Duration(u.config().HoldSeconds * float64(time.Second))
	name := u.name(snap, id)
	kill := func(targets []int) *action {
		label := "force stop"
		if len(targets) != 1 || targets[0] != id {
			label += " " + u.names(snap, targets) // say whom it stops when that is not id
		}
		return &action{kind: "kill", label: "force stop", target: u.names(snap, targets), icon: "bolt", bg: colKill, hazard: true,
			hold: []panel.Hold{{After: hold, Label: label, Danger: true, Do: func() { u.act.Kill(id); u.deselect() }}}}
	}
	switch {
	case conf.missing:
		out[0] = &action{note: "no such VM"}
	case state == "stopping" || state == "switching" || state == "rebooting" || state == "killing":
		if targets := u.act.killTargets(id, snap); len(targets) > 0 {
			out[2] = kill(targets)
		}
	case conf.lock != "":
		out[0] = &action{note: "lock: " + conf.lock}
		if running {
			out[2] = kill([]int{id})
		}
	case state != "":
		out[0] = &action{note: state}
	case running:
		out[0] = &action{kind: "shutdown", label: "shut down", target: name, icon: "power", bg: colShutdown,
			hold: []panel.Hold{{After: shortHold, Label: "shut down", Do: func() { u.act.Shutdown(id); u.deselect() }}}}
		out[1] = &action{kind: "restart", label: "restart", target: name, icon: "restart", bg: colRestart,
			hold: []panel.Hold{{After: shortHold, Label: "restart", Do: func() { u.act.Reboot(id); u.deselect() }}}}
		out[2] = kill([]int{id})
	case conf.template:
		out[0] = &action{note: "template"}
	default:
		start := &action{kind: "start", label: "start", target: name, icon: "play", bg: colStart}
		run := func(others []int) func() { return func() { u.act.Start(id, others); u.deselect() } }
		if others := snap.conflicts[id]; len(others) > 0 {
			start.kind, start.label, start.hazard = "switch", "switch", true
			start.hold = []panel.Hold{{After: hold, Label: "stop " + u.names(snap, others), Danger: true, Do: run(others)}}
		} else if u.act.ramShort(id, nil, snap) {
			start.kind, start.label, start.icon = "lowram", "low RAM", "warning"
			start.bg = colShutdown
			start.hold = []panel.Hold{{After: hold, Label: "start anyway", Danger: true, Do: run(nil)}}
		} else {
			start.press = run(nil)
		}
		out[0] = start
	}
	return out
}

// ghosts are drawn, greyed, in action slots with nothing to offer, so the
// column keeps its shape: start or shut down, restart, force stop.
var ghosts = [3]struct{ label, icon string }{{"start", "play"}, {"restart", "restart"}, {"force stop", "bolt"}}

// idleStat is the stat an action key shows while no VM is selected.
func (u *UI) idleStat(slot int) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if slot < len(u.cfg.ActionsIdle) {
		return u.cfg.ActionsIdle[slot]
	}
	return ""
}

// pinAction notes what action slot offers as its key goes down.
func (u *UI) pinAction(slot int) {
	now := u.now()
	id, _ := u.selection(now)
	p := pin{at: now, idle: id == 0 || slot > 2, id: id}
	if !p.idle {
		p.act = u.actions(id)[slot]
	}
	u.mu.Lock()
	u.pins[slot] = p
	u.mu.Unlock()
}

// unpin ends the press on action slot. A selection kept alive by the press
// gets a couple of seconds more.
func (u *UI) unpin(slot int) {
	now := u.now()
	u.mu.Lock()
	defer u.mu.Unlock()
	p, ok := u.pins[slot]
	delete(u.pins, slot)
	if ok && !p.idle && u.selected == p.id && u.until.Sub(now) < 2*time.Second {
		u.until = now.Add(2 * time.Second)
	}
}

// pinned returns the action pinned on slot if it may run now: the same VM
// is still selected, the press began after it was selected (for a tap, at
// least tapGuard after), and the slot still offers the same kind of action.
func (u *UI) pinned(slot int, tap bool) *action {
	now := u.now()
	u.mu.Lock()
	p, ok := u.pins[slot]
	selectedAt := u.selectedAt
	u.mu.Unlock()
	if !ok || p.idle || p.act == nil || p.act.kind == "" {
		return nil
	}
	if id, _ := u.selection(now); id != p.id {
		return nil
	}
	if p.at.Before(selectedAt) || (tap && p.at.Sub(selectedAt) < tapGuard) {
		return nil
	}
	if cur := u.actions(p.id)[slot]; cur == nil || cur.kind != p.act.kind {
		return nil
	}
	return p.act
}

func (u *UI) actionKey(slot int) *panel.Key {
	graphID := -1 - slot // graph and sensor toggles of the idle stats, apart from real keys
	return &panel.Key{
		Draw: func(c *tile.Canvas, s panel.State) {
			id, left := u.selection(s.Now)
			if id == 0 || slot > 2 {
				if stat := u.idleStat(slot); stat == "up" || stat == "down" || stat == "page" {
					u.drawNav(c, stat, s)
				} else if stat != "" {
					u.mu.Lock()
					graph, sensor := u.graphs[graphID], u.sensors[graphID]
					u.mu.Unlock()
					u.drawStat(c, KeyConfig{Stat: stat}, graph, sensor, s.Now)
				}
				return
			}
			name := nodeName
			if id != hostID {
				name = u.name(u.act.snapshot(), id)
			}
			drawAction(c, u.actions(id)[slot], slot, name, left, s)
		},
		OnDown:    func() { u.pinAction(slot) },
		OnRelease: func(panel.Press) { u.unpin(slot) },
		OnPress: func() {
			u.mu.Lock()
			p, ok := u.pins[slot]
			u.mu.Unlock()
			if !ok {
				return
			}
			if !p.idle {
				if a := u.pinned(slot, true); a != nil && a.press != nil {
					a.press()
				}
				return
			}
			if id, _ := u.selection(u.now()); id != 0 && slot <= 2 {
				return // a VM was selected during the press: the key changed under the finger
			}
			// idle: page keys turn pages; a stat behaves like a stat key
			switch st := u.idleStat(slot); st {
			case "up":
				u.turn(-1)
			case "down":
				u.turn(1)
			case "temp":
				u.mu.Lock()
				u.sensors[graphID] = (u.sensors[graphID] + 1) % max(1, u.host.sensorCount())
				u.mu.Unlock()
				u.p.Refresh()
			case "cpu", "ram", "net":
				u.mu.Lock()
				u.graphs[graphID] = !u.graphs[graphID]
				u.mu.Unlock()
				u.p.Refresh()
			}
		},
		HoldsFunc: func() []panel.Hold {
			a := u.pinned(slot, false)
			if a == nil {
				return nil
			}
			// check again when the hold completes: the state may have moved on
			holds := slices.Clone(a.hold)
			for i := range holds {
				do := holds[i].Do
				holds[i].Do = func() {
					if u.pinned(slot, false) == a {
						do()
					}
				}
			}
			return holds
		},
	}
}

// drawAction draws action slot's key for the selected VM (named name):
// a full colour key with the VM it acts on at the top, or a greyed ghost.
func drawAction(c *tile.Canvas, a *action, slot int, name string, left float64, s panel.State) {
	n := c.Size()
	f := float64(n) / 72
	px := func(v float64) int { return int(math.Round(v * f)) }
	countdown := func(alpha float64) {
		c.FillRect(tile.Box(0, n-px(4), int(float64(n)*left), px(4)), tile.Alpha(tile.White, alpha))
	}
	strip := func(text string) {
		c.FillRect(tile.Box(0, 0, n, px(13)), tile.Alpha(tile.Black, 0.35))
		c.Text(tile.Box(2, 0, n-4, px(13)), text, tile.TextStyle{Font: tile.Medium, Size: 10 * f, MinSize: 7})
	}
	if a == nil {
		g := ghosts[slot]
		c.Fill(colGhost)
		c.Icon(tile.Icons[g.icon], tile.Box(px(22), px(14), px(28), px(28)), tile.Alpha(tile.White, 0.22))
		c.Text(tile.Box(2, px(44), n-4, px(14)), g.label, tile.TextStyle{Size: 12 * f, MinSize: 7, Color: tile.Alpha(tile.White, 0.28)})
		countdown(0.3)
		return
	}
	if a.note != "" {
		c.Fill(colGhost)
		strip(name)
		c.Text(tile.Box(px(4), px(15), n-px(8), n-px(21)), a.note,
			tile.TextStyle{Font: tile.Medium, Size: 12 * f, MinSize: 7, Color: tile.Alpha(tile.White, 0.7), Wrap: true})
		countdown(0.3)
		return
	}
	bg := a.bg
	if s.Pressed {
		bg = tile.Mix(bg, tile.White, 0.2)
	}
	c.Fill(bg)
	if a.hazard {
		stripes(c, tile.Alpha(tile.Black, 0.22), 4, 0)
	}
	strip(a.target)
	c.Icon(tile.Icons[a.icon], tile.Box(px(23), px(15), px(26), px(26)), tile.White)
	c.Text(tile.Box(2, px(41), n-4, px(15)), a.label, tile.TextStyle{Size: 13 * f, MinSize: 8})
	if a.hold != nil && !s.Holding {
		pill := tile.Box(px(8), px(55), px(56), px(12))
		c.RoundRect(pill, 6*f, tile.White)
		c.Text(pill, fmt.Sprintf("HOLD %.1f s", a.hold[0].After.Seconds()), tile.TextStyle{Size: 9 * f, MinSize: 6, Color: colPillText})
	}
	countdown(0.7)
}

// detailStats are the stat keys that show the selected VM instead of the
// host while a VM is selected.
var detailStats = map[string]bool{"cpu": true, "ram": true, "temp": true}

func (u *UI) statKey(idx int, k KeyConfig) *panel.Key {
	key := &panel.Key{Draw: func(c *tile.Canvas, s panel.State) {
		if id, _ := u.selection(s.Now); id > 0 && detailStats[k.Stat] {
			u.drawVMStat(c, id, k.Stat, s.Now)
			return
		}
		u.mu.Lock()
		graph, sensor := u.graphs[idx], u.sensors[idx]
		u.mu.Unlock()
		u.drawStat(c, k, graph, sensor, s.Now)
	}}
	// taps change what the key shows of the host; while it shows the
	// selected VM they do nothing
	showsVM := func() bool {
		id, _ := u.selection(u.now())
		return id > 0 && detailStats[k.Stat]
	}
	switch k.Stat {
	case "temp":
		// one sensor at a time; a tap moves to the next
		key.OnPress = func() {
			if showsVM() {
				return
			}
			u.mu.Lock()
			u.sensors[idx] = (u.sensors[idx] + 1) % max(1, u.host.sensorCount())
			u.mu.Unlock()
			u.p.Refresh()
		}
	case "cpu", "ram", "net":
		key.OnPress = func() {
			if showsVM() {
				return
			}
			u.mu.Lock()
			u.graphs[idx] = !u.graphs[idx]
			u.mu.Unlock()
			u.p.Refresh()
		}
	}
	return key
}
