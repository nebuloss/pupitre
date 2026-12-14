package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/streamdeck"
	"github.com/nebuloss/pupitre/tile"
)

// testUI is a UI on a fake deck with a settable clock: VM slots 0, 1, 2 and
// action keys 3, 8, 13 (up, page, down while nothing is selected).
type testUI struct {
	*UI
	e   *env
	q   *fakeQM
	clk time.Time
}

func newTestUI(t *testing.T, vms ...int) *testUI {
	e := newEnv(t)
	q := installQM(e)
	m, _ := streamdeck.LookupModel(0x0080)
	host := newHost("none")
	host.memTotal = 64 << 30 // room for any VM
	cfg := defaultConfig()
	cfg.VMSlots, cfg.Actions = []int{0, 1, 2}, []int{3, 8, 13}
	for _, id := range vms {
		cfg.VMs = append(cfg.VMs, KeyConfig{VM: id})
		e.vm(id, "name: vm"+strconv.Itoa(id), "memory: 1024")
	}
	act := newActions(host, cfg)
	tu := &testUI{e: e, q: q, clk: time.Unix(10000, 0)}
	tu.UI = newUI(panel.New(previewDevice{m}, cfg.panelOptions(m.Keys)), host, act)
	tu.UI.now = func() time.Time { return tu.clk }
	tu.apply(cfg)
	t.Cleanup(func() { waitIdle(t, act) })
	return tu
}

func (tu *testUI) add(d time.Duration) { tu.clk = tu.clk.Add(d) }

func (tu *testUI) sel() int { id, _ := tu.selection(tu.clk); return id }

// draw draws key k as the panel would.
func (tu *testUI) draw(k *panel.Key, pressed bool) {
	k.Draw(tile.New(72), panel.State{Now: tu.clk, Pressed: pressed})
}

// tap presses and releases an action key the way the panel does.
func tap(k *panel.Key) {
	k.OnDown()
	k.OnPress()
	k.OnRelease(panel.Press{Level: -1, Taps: 1})
}

func TestPaging(t *testing.T) {
	tu := newTestUI(t, 101, 102, 103, 104, 105, 106, 107)
	if page, pages := tu.pages(); page != 0 || pages != 3 {
		t.Fatalf("page %d of %d", page, pages)
	}
	if k, ok := tu.vmAt(2); !ok || k.VM != 103 {
		t.Errorf("slot 2 on page 1: %v %v", k, ok)
	}
	tu.turn(-1) // wraps to the last page
	if page, _ := tu.pages(); page != 2 {
		t.Errorf("up from the first page went to %d", page)
	}
	if k, ok := tu.vmAt(0); !ok || k.VM != 107 {
		t.Errorf("slot 0 on page 3: %v", k)
	}
	if _, ok := tu.vmAt(1); ok {
		t.Error("slot 1 on the last page is not free")
	}
	tu.turn(1)
	if page, _ := tu.pages(); page != 0 {
		t.Errorf("down from the last page went to %d", page)
	}

	// fewer VMs: the page is clamped and the selection dropped
	tu.turn(-1)
	tu.selectVM(101)
	tu.mu.Lock()
	tu.cfg.VMs = tu.cfg.VMs[:4]
	tu.mu.Unlock()
	tu.refreshVMs()
	if page, pages := tu.pages(); page != 1 || pages != 2 {
		t.Errorf("after shrinking: page %d of %d", page, pages)
	}
	if tu.sel() != 0 {
		t.Error("selection kept across a list change")
	}
	// an unchanged list keeps it
	tu.selectVM(101)
	tu.refreshVMs()
	if tu.sel() != 101 {
		t.Error("selection dropped without a change")
	}
}

func TestSlotSelectsWhatItShowed(t *testing.T) {
	tu := newTestUI(t, 101, 102, 103, 104)
	slot := tu.slotKey(0)
	tu.draw(slot, false) // shows 101
	tu.turn(1)           // the page turns while the key goes down
	tu.draw(slot, true)  // pressed: what it showed is kept
	slot.OnPress()
	if tu.sel() != 101 {
		t.Errorf("selected %d, want the 101 the key showed", tu.sel())
	}
}

func TestSelectionExpires(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.selectVM(101)
	tu.add(5 * time.Second)
	if tu.sel() != 101 {
		t.Fatal("selection gone early")
	}
	// held action keys keep it alive
	k := tu.actionKey(0)
	k.OnDown()
	tu.add(10 * time.Second)
	if tu.sel() != 101 {
		t.Error("selection ran out while an action key was held")
	}
	k.OnRelease(panel.Press{})
	tu.add(time.Second)
	if tu.sel() != 101 {
		t.Error("no grace after the release")
	}
	tu.add(2 * time.Second)
	if tu.sel() != 0 {
		t.Error("selection never expires")
	}
	tu.selectVM(101)
	tu.selectVM(101)
	if tu.sel() != 0 {
		t.Error("tapping the VM again does not cancel")
	}
}

func TestQuickTapAfterSelectionIgnored(t *testing.T) {
	tu := newTestUI(t, 101)
	start := tu.actionKey(0)
	tu.selectVM(101)
	tu.add(200 * time.Millisecond)
	tap(start)
	waitIdle(t, tu.act)
	if got := tu.q.got(); len(got) != 0 {
		t.Fatalf("tap 200 ms after the selection ran %v", got)
	}
	tu.add(300 * time.Millisecond)
	tap(start)
	waitIdle(t, tu.act)
	if got := tu.q.got(); !slices.Equal(got, []string{"start 101"}) {
		t.Errorf("deliberate tap ran %v", got)
	}
	if tu.sel() != 0 {
		t.Error("still selected after the action")
	}
}

func TestPressBeforeSelectionIgnored(t *testing.T) {
	tu := newTestUI(t, 101, 102, 103, 104)
	down := tu.actionKey(2)
	down.OnDown() // the key is "page down" now
	tu.add(time.Second)
	tu.selectVM(101)
	tu.add(time.Second)
	down.OnPress()
	down.OnRelease(panel.Press{})
	waitIdle(t, tu.act)
	if page, _ := tu.pages(); page != 0 || len(tu.q.got()) != 0 {
		t.Errorf("press that began before the selection acted: page %d, qm %v", page, tu.q.got())
	}
	if tu.sel() != 101 {
		t.Error("selection lost")
	}
}

func TestActionPinnedAtKeyDown(t *testing.T) {
	tu := newTestUI(t, 101)
	k := tu.actionKey(0)
	tu.selectVM(101)
	tu.add(time.Second)
	k.OnDown() // shows "start"
	tu.e.run(101, true)
	tu.act.refresh() // now it would show "shut down"
	if a := tu.actions(101)[0]; a.kind != "shutdown" {
		t.Fatalf("slot 0 offers %q", a.kind)
	}
	if h := k.HoldsFunc(); h != nil {
		t.Errorf("holds offered for a changed action: %v", h)
	}
	k.OnPress()
	k.OnRelease(panel.Press{})
	waitIdle(t, tu.act)
	if got := tu.q.got(); len(got) != 0 {
		t.Errorf("ran %v", got)
	}

	// the other way: "shut down" pinned, state flips to stopped meanwhile
	tu.add(time.Second)
	k.OnDown()
	holds := k.HoldsFunc()
	if len(holds) != 1 || holds[0].After != shortHold || holds[0].Label != "shut down" {
		t.Fatalf("shut down holds %+v", holds)
	}
	tu.e.run(101, false)
	tu.act.refresh()
	holds[0].Do()
	k.OnRelease(panel.Press{})
	waitIdle(t, tu.act)
	if got := tu.q.got(); len(got) != 0 {
		t.Errorf("ran %v", got)
	}
}

func TestShutDownAndRestartNeedHolds(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.e.run(101, true)
	tu.act.refresh()
	acts := tu.actions(101)
	for i, want := range []string{"shut down", "restart"} {
		a := acts[i]
		if a.press != nil || len(a.hold) != 1 || a.hold[0].After != shortHold || a.hold[0].Label != want {
			t.Errorf("%s: %+v", want, a)
		}
	}
	if a := acts[2]; a.kind != "kill" || a.label != "force stop" || a.hold[0].After != 1500*time.Millisecond {
		t.Errorf("force stop %+v", a)
	}
	// a tap on shut down does nothing
	tu.selectVM(101)
	tu.add(time.Second)
	tap(tu.actionKey(0))
	waitIdle(t, tu.act)
	if got := tu.q.got(); len(got) != 0 {
		t.Errorf("tap ran %v", got)
	}
	// a hold does
	k := tu.actionKey(0)
	k.OnDown()
	k.HoldsFunc()[0].Do()
	k.OnRelease(panel.Press{Level: 0})
	waitIdle(t, tu.act)
	if got := tu.q.got(); !slices.Equal(got, []string{"shutdown 101"}) {
		t.Errorf("hold ran %v", got)
	}
}

func TestLockedVM(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.e.vm(101, "name: vm101", "lock: backup")
	tu.e.run(101, true)
	tu.act.refresh()
	acts := tu.actions(101)
	if acts[0] == nil || acts[0].note != "lock: backup" || acts[1] != nil || acts[2] == nil || acts[2].kind != "kill" {
		t.Errorf("running locked VM offers %+v %+v %+v", acts[0], acts[1], acts[2])
	}
	if v := tu.vmView(KeyConfig{VM: 101}, tu.clk); v.bg != colLocked || v.status != "backup" {
		t.Errorf("view %+v", v)
	}
	tu.e.run(101, false)
	tu.act.refresh()
	if acts := tu.actions(101); acts[2] != nil {
		t.Error("force stop offered for a stopped locked VM")
	}
}

func TestSwitchLabels(t *testing.T) {
	tu := newTestUI(t, 101, 102, 103)
	tu.e.vm(101, "name: Arch", "hostpci0: 0000:03:00")
	tu.e.vm(102, "name: Windows", "hostpci0: 0000:03:00.0")
	tu.e.vm(103, "name: Organ", "hostpci0: 0000:03:00.1")
	tu.e.run(102, true)
	tu.e.run(103, true)
	tu.act.refresh()
	a := tu.actions(101)[0]
	if a.kind != "switch" || a.hold[0].Label != "stop Windows, Organ" {
		t.Fatalf("switch %+v %+v", a, a.hold)
	}
	// while switching, force stop names what it kills, and only while it runs
	tu.q.hold = make(chan struct{})
	a.hold[0].Do()
	waitFor(t, "switching", func() bool { return len(tu.q.got()) == 2 })
	kill := tu.actions(101)[2]
	if kill == nil || kill.hold[0].Label != "force stop Windows, Organ" || kill.target != "Windows, Organ" || !kill.hold[0].Danger {
		t.Fatalf("force stop during the switch: %+v", kill)
	}
	tu.e.run(102, false)
	tu.act.refreshPIDs()
	if kill := tu.actions(101)[2]; kill == nil || kill.hold[0].Label != "force stop Organ" {
		t.Errorf("after one stopped: %+v", kill)
	}
	tu.e.run(103, false)
	tu.act.refreshPIDs()
	if kill := tu.actions(101)[2]; kill != nil {
		t.Errorf("force stop with nothing left to stop: %+v", kill)
	}
	close(tu.q.hold)
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pupitre.json")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"hold_seconds": 0.1, "select_seconds": 0, "shutdown_timeout": 1,
		"actions": [3, 99, 4, 3], "vm_slots": [0, 1, 3, 4, 1, -1],
		"keys": {"4": {"stat": "cpu"}, "20": {"stat": "ram"}, "5": {"stat": "nope"}, "x": {"vm": 1}, "6": {"vm": 101}},
		"vms": [{"vm": 0}, {"vm": 102}],
		"actions_idle": ["up", "bogus", "temp"]}`)
	cfg, err := loadConfig(path, 15)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HoldSeconds != minHoldSeconds || cfg.SelectSeconds != minSelectSeconds || cfg.ShutdownTimeout != minShutdownTimeout {
		t.Errorf("not clamped: %g %g %d", cfg.HoldSeconds, cfg.SelectSeconds, cfg.ShutdownTimeout)
	}
	if len(cfg.Keys) != 2 || cfg.Keys[4].Stat != "cpu" || cfg.Keys[6].VM != 101 {
		t.Errorf("keys %v", cfg.Keys)
	}
	if !slices.Equal(cfg.Actions, []int{3}) || !slices.Equal(cfg.VMSlots, []int{0, 1}) {
		t.Errorf("actions %v slots %v", cfg.Actions, cfg.VMSlots)
	}
	if !slices.Equal(cfg.ActionsIdle, []string{"up", "", "temp"}) {
		t.Errorf("actions_idle %v", cfg.ActionsIdle)
	}
	if ids := cfg.vmids(); !slices.Contains(ids, 101) || !slices.Contains(ids, 102) || slices.Contains(ids, 0) {
		t.Errorf("vmids %v", ids)
	}

	write(`{"hold_seconds": 3, "select_seconds": 10, "shutdown_timeout": 60}`)
	cfg, err = loadConfig(path, 15)
	if err != nil || cfg.HoldSeconds != 3 || cfg.SelectSeconds != 10 || cfg.ShutdownTimeout != 60 || cfg.Brightness != 70 {
		t.Errorf("sane values changed: %+v %v", cfg, err)
	}
	write(`{"brightness": "high"}`)
	if _, err := loadConfig(path, 15); err == nil {
		t.Error("bad JSON accepted")
	}
	if _, err := loadConfig(filepath.Join(dir, "none.json"), 15); err == nil {
		t.Error("missing file accepted")
	}
}

func TestRenderAllStates(t *testing.T) {
	tu := newTestUI(t, 101, 102, 103, 104)
	tu.e.vm(102, "name: Locked", "lock: snapshot")
	tu.e.vm(103, "name: Tmpl", "template: 1")
	tu.e.run(101, true)
	tu.act.refresh()
	opts := tu.config().panelOptions(15)
	opts.Logf = func(f string, a ...any) { t.Errorf(f, a...) }
	tu.p.SetOptions(opts)
	for _, sel := range []int{0, 101, 102, 103, 104} {
		if sel != 0 {
			tu.selectVM(sel)
		}
		if imgs := tu.p.Render(tu.clk); len(imgs) != 15 {
			t.Fatalf("%d images", len(imgs))
		}
		tu.deselect()
	}
	tu.act.say(104, "timeout")
	tu.p.Render(tu.clk)
}

func TestConfigFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if got := configFile("/x.json"); got != "/x.json" {
		t.Errorf("flag: %s", got)
	}
	if got := configFile(""); got != systemConfig {
		t.Errorf("no user config: %s", got)
	}
	user := filepath.Join(dir, "pupitre", "config.json")
	if err := os.MkdirAll(filepath.Dir(user), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(user, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := configFile(""); got != user {
		t.Errorf("user config: %s", got)
	}
}
