package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/streamdeck"
	"github.com/nebuloss/pupitre/tile"
	"github.com/nebuloss/pupitre/tile/brands"
)

// newPanelUI is a full 15-key MK.2 layout: VM slots in the first three
// columns, actions in the fourth and the host's CPU, RAM and temperature
// in the last, with eight VMs: 102 and 106 running, 107 locked, the rest off.
func newPanelUI(t *testing.T) *testUI {
	e := newEnv(t)
	q := installQM(e)
	brands.Register()
	m, _ := streamdeck.LookupModel(0x0080)
	host := fakeHost(23, 0.43, 52)
	cfg := defaultConfig()
	cfg.VMSlots, cfg.Actions = []int{0, 1, 2, 5, 6, 7, 10, 11, 12}, []int{3, 8, 13}
	cfg.Keys = map[int]KeyConfig{4: {Stat: "cpu"}, 9: {Stat: "ram"}, 14: {Stat: "temp"}}
	for _, v := range []struct {
		id         int
		name, icon string
		extra      string
	}{
		{101, "Arch", "arch", ""}, {102, "Windows", "windows", "cores: 12"}, {103, "Organ", "organ", ""},
		{104, "ZeeOS build", "zeetim", ""}, {105, "ZeeOS test", "zeetim", ""}, {106, "Router build", "server", ""},
		{107, "Android build", "android", "lock: backup"}, {108, "Organ dev", "organ", ""},
	} {
		cfg.VMs = append(cfg.VMs, KeyConfig{VM: v.id, Label: v.name, Icon: v.icon})
		e.vm(v.id, "name: "+v.name, "memory: 16384", v.extra)
	}
	act := newActions(host, cfg)
	tu := &testUI{e: e, q: q, clk: time.Unix(1_800_000_000, 0)}
	act.now = func() time.Time { return tu.clk }
	tu.UI = newUI(panel.New(previewDevice{m}, cfg.panelOptions(m.Keys)), host, act)
	tu.UI.now = act.now
	tu.apply(cfg)
	t.Cleanup(func() { waitIdle(t, act) })

	e.run(102, true)
	e.run(106, true)
	act.refresh()
	host.mu.Lock()
	host.vmCPU[102], host.vmCPU[106] = 34, 6
	host.vmStart[102], host.vmStart[106] = host.uptime-3*3600, host.uptime-3600
	host.vmRSS[102] = 6.1 * (1 << 30)
	host.vmHist[102] = tile.NewHistory(graphSamples)
	for i := range graphSamples {
		host.vmHist[102].Push(34 + 15*math.Sin(float64(i)/5))
	}
	host.backups[102] = tu.clk.Add(-50 * time.Hour)
	host.mu.Unlock()
	return tu
}

// job pretends one of our jobs has run on id for d; the cleanup clears it.
func (tu *testUI) job(t *testing.T, id int, state string, d time.Duration) {
	tu.act.mu.Lock()
	tu.act.jobs[id], tu.act.started[id] = state, tu.clk.Add(-d)
	tu.act.mu.Unlock()
	t.Cleanup(func() {
		tu.act.mu.Lock()
		delete(tu.act.jobs, id)
		delete(tu.act.started, id)
		tu.act.mu.Unlock()
	})
}

// PUPITRE_PANELS=/tmp/pupitre-gallery go test ./cmd/pupitre -run PanelGallery
// renders the whole panel in its main states, one PNG each.
func TestPanelGallery(t *testing.T) {
	dir := os.Getenv("PUPITRE_PANELS")
	if dir == "" {
		t.Skip("set PUPITRE_PANELS to a directory to write the panels")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tu := newPanelUI(t)
	tu.job(t, 104, "starting", 12*time.Second)
	tu.act.say(108, "start failed")
	save := func(name string) {
		img := tile.Grid(tu.p.Render(tu.clk), 5, 8, tile.Hex("#1a1a1a"))
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, scale2(img)); err != nil {
			t.Fatal(err)
		}
	}
	save("idle")
	tu.add(500 * time.Millisecond)
	save("idle-frame1")

	tu.selectVM(102)
	tu.add(2400 * time.Millisecond)
	save("selected-running")
	tu.deselect()
	tu.selectVM(101)
	tu.add(2400 * time.Millisecond)
	save("selected-stopped")
	tu.deselect()

	tu.job(t, 102, "stopping", time.Minute)
	save("busy")
	tu.selectVM(102)
	tu.add(time.Second)
	save("busy-selected")
	tu.deselect()

	// 106 is killed by the kernel: a crash
	savedKill := kernelKilled
	defer func() { kernelKilled = savedKill }()
	kernelKilled = func(int) bool { return true }
	tu.e.run(106, false)
	tu.act.refresh()
	save("crash")
	tu.add(500 * time.Millisecond)
	save("crash-frame1")

	tu.host.mu.Lock()
	tu.host.temps[1].value = 93
	tu.host.memUsed = 0.95 * tu.host.memTotal
	tu.host.mu.Unlock()
	save("alert")
	tu.add(500 * time.Millisecond)
	save("alert-frame1")

	// the four animation frames of a busy key
	var frames []image.Image
	k := tu.vmKey(KeyConfig{VM: 104, Label: "ZeeOS build", Icon: "zeetim"})
	for range 4 {
		c := tile.New(72)
		k.Draw(c, panel.State{Now: tu.clk})
		frames = append(frames, c.Image())
		tu.add(500 * time.Millisecond)
	}
	f, err := os.Create(filepath.Join(dir, "anim.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, scale2(tile.Grid(frames, 4, 8, tile.Hex("#1a1a1a")))); err != nil {
		t.Fatal(err)
	}
	t.Log("panels in " + dir + ": " + strconv.Itoa(12) + " files")
}

func scale2(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()*2, b.Dy()*2))
	for y := range b.Dy() * 2 {
		for x := range b.Dx() * 2 {
			out.Set(x, y, src.At(x/2, y/2))
		}
	}
	return out
}
