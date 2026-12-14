package main

import (
	"fmt"
	"image/color"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/tile"
)

func TestBadges(t *testing.T) {
	tu := newTestUI(t, 101, 102, 103, 104, 105)
	tu.e.run(102, true)
	tu.e.vm(103, "name: vm103", "lock: backup")
	tu.act.refresh()
	tu.act.mu.Lock()
	tu.act.jobs[104], tu.act.started[104] = "starting", tu.act.now().Add(-12*time.Second)
	tu.act.mu.Unlock()
	defer func() {
		tu.act.mu.Lock()
		delete(tu.act.jobs, 104)
		tu.act.mu.Unlock()
	}()
	tu.act.say(105, "start failed")
	for _, c := range []struct {
		id     int
		badge  badge
		bg     color.Color
		status string
	}{
		{101, badgeOff, colOff, "off"},
		{102, badgeOn, colOn, "on"},
		{103, badgeLock, colLocked, "backup"},
		{104, badgeBusy, colBusy, "starting 12s"},
		{105, badgeError, colError, "start failed"},
	} {
		v := tu.vmView(KeyConfig{VM: c.id}, time.Unix(0, 0))
		if v.badge != c.badge || v.bg != c.bg || v.status != c.status {
			t.Errorf("%d: badge %v bg %v status %q", c.id, v.badge, v.bg, v.status)
		}
		if busy := c.badge == badgeBusy; v.stripes != busy {
			t.Errorf("%d: stripes %v", c.id, v.stripes)
		}
	}
	// errors pulse from one frame to the next
	if v := tu.vmView(KeyConfig{VM: 105}, time.UnixMilli(500)); v.bg != colErrorLit {
		t.Errorf("error frame 1 bg %v", v.bg)
	}
	// the selection keeps the badge
	tu.selectVM(102)
	if v := tu.vmView(KeyConfig{VM: 102}, tu.clk); v.badge != badgeOn || v.bg != colSelected || v.selLeft <= 0 {
		t.Errorf("selected: %+v", v)
	}
}

func TestShutdownProgress(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.e.run(101, true)
	tu.act.refresh()
	tu.act.mu.Lock()
	tu.act.jobs[101], tu.act.started[101] = "stopping", tu.act.now().Add(-45*time.Second)
	tu.act.mu.Unlock()
	defer func() {
		tu.act.mu.Lock()
		delete(tu.act.jobs, 101)
		tu.act.mu.Unlock()
	}()
	v := tu.vmView(KeyConfig{VM: 101}, tu.clk)
	if want := 45.0 / 180; v.progress < want-0.01 || v.progress > want+0.01 {
		t.Errorf("progress %v, want %v", v.progress, want)
	}
}

func TestTapAcknowledgesError(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.act.say(101, "start failed")
	slot := tu.slotKey(0)
	tu.draw(slot, false)
	slot.OnPress()
	if tu.sel() != 0 {
		t.Error("the tap that acknowledged also selected")
	}
	if _, ok := tu.act.flashed(101); ok {
		t.Error("error still shown after the tap")
	}
	waitIdle(t, tu.act)
	if got := tu.q.got(); len(got) != 0 {
		t.Errorf("acknowledging ran %v", got)
	}
	slot.OnPress()
	if tu.sel() != 101 {
		t.Error("the next tap does not select")
	}
	// a fixed VM key behaves the same
	tu.deselect()
	tu.act.say(101, "timeout")
	k := tu.vmKey(KeyConfig{VM: 101})
	k.OnPress()
	if _, ok := tu.act.flashed(101); ok || tu.sel() != 0 {
		t.Error("VM key did not acknowledge")
	}
}

func TestStickyFlash(t *testing.T) {
	e := newEnv(t)
	a := testActions(e)
	clk := time.Unix(1000, 0)
	a.now = func() time.Time { return clk }
	a.say(200, "timeout")
	clk = clk.Add(24 * time.Hour)
	if f, ok := a.flashed(200); !ok || f.text != "timeout" {
		t.Fatalf("flash gone after a day: %+v %v", f, ok)
	}
	if !a.ack(200) || a.ack(200) {
		t.Error("ack does not clear exactly once")
	}
	// a new job on the VM clears its error too
	a.say(200, "failed")
	a.spawn(200, "starting", nil, func() {})
	waitIdle(t, a)
	if _, ok := a.flashed(200); ok {
		t.Error("error kept across a new job")
	}
}

func TestCrashDetection(t *testing.T) {
	e := newEnv(t)
	for _, id := range []int{200, 201, 202} {
		e.vm(id, fmt.Sprintf("name: vm%d", id))
		e.run(id, true)
	}
	saved := kernelKilled
	t.Cleanup(func() { kernelKilled = saved })
	kernelKilled = func(int) bool { return true }
	q := installQM(e)
	a := testActions(e)
	a.refresh()

	// 200 vanishes on its own: crashed
	e.run(200, false)
	a.refreshPIDs()
	if f, ok := a.flashed(200); !ok || len(f.text) < 8 || f.text[:8] != "crashed " {
		t.Errorf("crash not flagged: %+v %v", f, ok)
	}
	// 201 is shut down by us: no crash
	a.Shutdown(201)
	waitIdle(t, a)
	if !slices.Contains(q.got(), "shutdown 201") {
		t.Fatalf("calls %v", q.got())
	}
	if f, ok := a.flashed(201); ok {
		t.Errorf("our shutdown flagged as %q", f.text)
	}
	// 202 stopped by a Proxmox task that has just ended: no crash
	e.write(activeTasks, upid("pve2", os.Getpid(), "qmshutdown", 202)+fmt.Sprintf(" %X OK\n", time.Now().Unix()))
	e.run(202, false)
	a.refresh()
	if f, ok := a.flashed(202); ok {
		t.Errorf("task shutdown flagged as %q", f.text)
	}
	if got := q.got(); len(got) != 1 {
		t.Errorf("crash detection ran %v", got)
	}
}

func TestDangerHolds(t *testing.T) {
	tu := newTestUI(t, 101, 102)
	tu.e.run(101, true)
	tu.act.refresh()
	acts := tu.actions(101)
	for i, want := range []bool{false, false, true} {
		if a := acts[i]; a == nil || a.hold[0].Danger != want {
			t.Errorf("slot %d: %+v", i, a)
		}
	}
	tu.e.vm(101, "name: Arch", "hostpci0: 0000:03:00")
	tu.e.vm(102, "name: Windows", "hostpci0: 0000:03:00")
	tu.e.run(101, false)
	tu.e.run(102, true)
	tu.act.refresh()
	if a := tu.actions(101)[0]; a.kind != "switch" || !a.hold[0].Danger || !a.hazard || a.target != "Arch" {
		t.Errorf("switch %+v", a)
	}
	tu.host.mu.Lock()
	tu.host.memTotal = 0 // no room: start becomes "start anyway"
	tu.host.mu.Unlock()
	tu.e.vm(101, "name: Arch")
	tu.act.refresh()
	if a := tu.actions(101)[0]; a.kind != "lowram" || !a.hold[0].Danger {
		t.Errorf("low RAM %+v", a)
	}
}

func TestVMDetailMode(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.e.vm(101, "name: vm101", "memory: 16384")
	tu.e.run(101, true)
	tu.act.refresh()
	cpu := tu.statKey(4, KeyConfig{Stat: "cpu"})
	net := tu.statKey(5, KeyConfig{Stat: "net"})
	bg := func(k *panel.Key) color.RGBA {
		c := tile.New(72)
		k.Draw(c, panel.State{Now: time.Unix(0, 0)})
		return c.Image().RGBAAt(1, 40)
	}
	if got := bg(cpu); got != colStat {
		t.Fatalf("host CPU background %v", got)
	}
	tu.selectVM(101)
	if got := bg(cpu); got != colDetail {
		t.Errorf("CPU key while 101 is selected: %v, want the VM detail", got)
	}
	if got := bg(net); got != colStat {
		t.Errorf("net key changed with the selection: %v", got)
	}
	// taps while it shows the VM do nothing
	cpu.OnPress()
	tu.mu.Lock()
	graph := tu.graphs[4]
	tu.mu.Unlock()
	if graph {
		t.Error("tap toggled the host graph while the key showed the VM")
	}
	tu.deselect()
	if got := bg(cpu); got != colStat {
		t.Errorf("CPU key after the selection: %v", got)
	}
}

func TestVMSamples(t *testing.T) {
	status := []byte("Name:\tkvm\nVmPeak:\t 9000 kB\nVmRSS:\t 6396 kB\nThreads:\t12\n")
	if v, ok := parseRSS(status); !ok || v != 6396*1024 {
		t.Errorf("RSS %v %v", v, ok)
	}
	if _, ok := parseRSS([]byte("Name:\tkthreadd\n")); ok {
		t.Error("RSS from a status without VmRSS")
	}
	// the sampler reads this process's own memory and CPU as VM 101's
	e := newEnv(t)
	e.vm(101, "name: vm101")
	e.run(101, true)
	h := newHost("none")
	h.sample([]int{101})
	h.sample([]int{101})
	d := h.vmDetail(101)
	if !d.rssOK || d.rss <= 0 || len(d.history) == 0 {
		t.Errorf("detail %+v", d)
	}
	h.sample(nil)
	if d := h.vmDetail(101); d.history != nil {
		t.Error("history kept for a VM no longer watched")
	}
}

func TestParseBackup(t *testing.T) {
	end := time.Unix(1_800_000_000, 0)
	line := upid("pve2", 1234, "vzdump", 105) + fmt.Sprintf(" %X OK", end.Unix())
	if id, at, ok := parseBackup(line); !ok || id != 105 || !at.Equal(end) {
		t.Errorf("%d %v %v", id, at, ok)
	}
	for _, bad := range []string{
		upid("pve2", 1234, "vzdump", 105) + fmt.Sprintf(" %X ERROR: failed", end.Unix()),
		upid("pve2", 1234, "qmstart", 105) + fmt.Sprintf(" %X OK", end.Unix()),
		upid("pve2", 1234, "vzdump", 105),
	} {
		if _, _, ok := parseBackup(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestHostAlerts(t *testing.T) {
	h := fakeHost(20, 0.3, 50)
	if a := h.alerts(); len(a) != 0 {
		t.Errorf("alerts at rest: %v", a)
	}
	h.temps[1].value = 95
	h.pools[0].health = "DEGRADED"
	if a := h.alerts(); !slices.Equal(a, []string{"temp:CCD 1", "zfs:nvme"}) {
		t.Errorf("alerts %v", a)
	}
	// the temperature key shows the critical sensor whatever was picked
	u := &UI{host: h, act: newActions(h, defaultConfig())}
	if v := u.statView(KeyConfig{Stat: "temp"}, 3, false); v.title != "CCD 1" || v.level != 2 {
		t.Errorf("temp key shows %q level %v", v.title, v.level)
	}
}

func TestGuestPowerOffIsNotACrash(t *testing.T) {
	e := newEnv(t)
	e.vm(200, "name: vm200")
	e.run(200, true)
	installQM(e)
	saved := kernelKilled
	t.Cleanup(func() { kernelKilled = saved })
	kernelKilled = func(int) bool { return false }
	a := testActions(e)
	a.refresh()
	e.run(200, false)
	a.refreshPIDs()
	if f, ok := a.flashed(200); ok {
		t.Errorf("guest power-off flagged as %q", f.text)
	}
	if n := a.note(200); !strings.HasPrefix(n, "guest off ") {
		t.Errorf("note %q", n)
	}
}

func TestKernelLogKilled(t *testing.T) {
	log := strings.Join([]string{
		"Out of memory: Killed process 4242 (kvm) total-vm:17000000kB, anon-rss:16000000kB",
		"kvm[777]: segfault at 0 ip 000055 sp 00007f error 4 in qemu-system-x86_64",
		"vfio-pci 0000:03:00.0: enabling device",
	}, "\n")
	for pid, want := range map[int]bool{4242: true, 777: true, 42: false, 424: false} {
		if got := kernelLogKilled(log, pid); got != want {
			t.Errorf("pid %d: got %v", pid, got)
		}
	}
}
