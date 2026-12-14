package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/tile"
)

func fakeHost(cpu, used, temp float64) *Host {
	h := newHost("none")
	h.cpu, h.load, h.uptime = cpu, cpu/10, 3*86400
	h.memTotal, h.memUsed, h.arc = 92<<30, used*(92<<30), 7<<30
	h.temps = nil
	for i, s := range []struct {
		name       string
		v          float64
		warn, crit float64
	}{{"CPU", temp, 80, 90}, {"CCD 1", temp - 4, 80, 90}, {"NVMe 0", 43, 60, 70}, {"NVMe 1", 42, 60, 70}, {"DIMM 1", 41, 55, 70}, {"NIC", 41, 75, 95}} {
		se := &sensor{name: s.name, value: s.v, warn: s.warn, crit: s.crit, order: i, hist: tile.NewHistory(graphSamples)}
		for j := range graphSamples {
			se.hist.Push(s.v - 5 + 5*math.Sin(float64(j)/8))
		}
		h.temps = append(h.temps, se)
	}
	h.rx, h.tx = 12<<20, 900<<10
	h.pools = []pool{{"nvme", 4 << 40, 600 << 30, "ONLINE"}}
	h.running, h.allocated = []int{101, 105}, 48<<30
	for i := range graphSamples {
		x := float64(i)
		h.history["cpu"].Push(cpu * (0.6 + 0.4*math.Sin(x/5)))
		h.history["ram"].Push(100 * used * (0.9 + 0.1*math.Sin(x/9)))
		h.history["net"].Push(float64(12<<20) * (1 + math.Sin(x/4)))
	}
	return h
}

func statUI(cpu, used, temp float64) *UI {
	h := fakeHost(cpu, used, temp)
	return &UI{host: h, act: newActions(h, defaultConfig())}
}

func TestStatViews(t *testing.T) {
	u := statUI(42, 0.3, 61)
	for _, stat := range []string{"cpu", "ram", "temp", "net", "zfs", "vms", "uptime"} {
		v := u.statView(KeyConfig{Stat: stat}, 0, false)
		if v.value == "" || v.title == "" || tile.Icons[v.icon] == nil {
			t.Errorf("%s: incomplete view %+v", stat, v)
		}
	}
	if v := u.statView(KeyConfig{Stat: "ram"}, 0, false); v.value != "28" || v.unit != "/92G" {
		t.Errorf("ram shows %q %q", v.value, v.unit)
	}
	if v := u.statView(KeyConfig{Stat: "ram"}, 0, true); len(v.series) == 0 {
		t.Error("ram graph has no series")
	}
	hot := statUI(95, 0.95, 93)
	for _, stat := range []string{"cpu", "ram", "temp"} {
		if v := hot.statView(KeyConfig{Stat: stat}, 0, false); v.level != 2 {
			t.Errorf("%s at critical values has level %v", stat, v.level)
		}
	}
}

// PUPITRE_GALLERY=/tmp/stats.png go test ./cmd/pupitre -run Gallery
func TestStatGallery(t *testing.T) {
	out := os.Getenv("PUPITRE_GALLERY")
	if out == "" {
		t.Skip("set PUPITRE_GALLERY to write the gallery")
	}
	var imgs []image.Image
	add := func(u *UI, stat string, graph bool, sensor ...int) {
		c := tile.New(72)
		u.drawStat(c, KeyConfig{Stat: stat}, graph, append(sensor, 0)[0], time.Unix(0, 0))
		imgs = append(imgs, c.Image())
	}
	normal, warm, hot := statUI(23, 0.24, 52), statUI(72, 0.8, 84), statUI(96, 0.94, 93)
	for _, u := range []*UI{normal, warm, hot} {
		for _, s := range []string{"cpu", "ram", "temp"} {
			add(u, s, false)
		}
		add(u, "cpu", true)
		add(u, "ram", true)
	}
	for i := range 5 {
		add(normal, "temp", false, i)
	}
	for _, s := range []string{"net", "zfs", "vms", "uptime"} {
		add(normal, s, false)
	}
	add(normal, "net", true)
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tile.Grid(imgs, 5, 8, tile.Hex("#2b2b2b"))); err != nil {
		t.Fatal(err)
	}
}
