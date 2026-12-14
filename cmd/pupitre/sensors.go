package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nebuloss/pupitre/tile"
)

// sensor is one temperature reading from /sys/class/hwmon, with a name fit
// for a key ("CPU", "NVMe 1", "DIMM 2") and its own thresholds and history.
type sensor struct {
	name       string
	path       string
	warn, crit float64
	order      int // CPU first, then CCDs, drives, memory, network, the rest
	value      float64
	hist       *tile.History
}

// findTempSensors lists the useful temperature sensors: CPU package and
// dies, NVMe drives (their composite reading), DIMMs, NICs, and anything
// else that is labelled.
func findTempSensors() []*sensor {
	dirs, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	sort.Slice(dirs, func(i, j int) bool { return hwmonNumber(dirs[i]) < hwmonNumber(dirs[j]) })
	var out []*sensor
	counts := map[string]int{}
	add := func(name, path string, warn, crit float64, order int) {
		out = append(out, &sensor{name: name, path: path, warn: warn, crit: crit, order: order,
			value: nan(), hist: tile.NewHistory(graphSamples)})
	}
	for _, d := range dirs {
		raw, err := os.ReadFile(filepath.Join(d, "name"))
		if err != nil {
			continue
		}
		chip := strings.TrimSpace(string(raw))
		inputs, _ := filepath.Glob(filepath.Join(d, "temp*_input"))
		sort.Strings(inputs)
		for _, in := range inputs {
			label := ""
			if b, err := os.ReadFile(strings.TrimSuffix(in, "_input") + "_label"); err == nil {
				label = strings.TrimSpace(string(b))
			}
			switch {
			case chip == "k10temp" || chip == "coretemp":
				switch {
				case label == "Tctl" || label == "Package id 0" || (label == "" && strings.HasSuffix(in, "temp1_input")):
					add("CPU", in, 80, 90, 0)
				case strings.HasPrefix(label, "Tccd"):
					add("CCD "+strings.TrimPrefix(label, "Tccd"), in, 80, 90, 1)
				}
			case chip == "nvme":
				if label == "Composite" || (label == "" && strings.HasSuffix(in, "temp1_input")) {
					add("NVMe "+nvmeIndex(d), in, 60, 70, 2)
				}
			case chip == "spd5118" || chip == "jc42":
				counts["dimm"]++
				add(fmt.Sprintf("DIMM %d", counts["dimm"]), in, 55, 70, 3)
			case strings.HasPrefix(chip, "r8169") || strings.Contains(chip, "phy") || chip == "igc" || chip == "ixgbe":
				counts["nic"]++
				name := "NIC"
				if counts["nic"] > 1 {
					name = fmt.Sprintf("NIC %d", counts["nic"])
				}
				add(name, in, 75, 95, 4)
			case label != "":
				add(label, in, 75, 90, 5)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}

func hwmonNumber(p string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(p), "hwmon"))
	return n
}

// nvmeIndex finds which nvmeN controller a hwmon directory belongs to.
func nvmeIndex(hwmon string) string {
	dev, err := filepath.EvalSymlinks(filepath.Join(hwmon, "device"))
	if err == nil {
		if base := filepath.Base(dev); strings.HasPrefix(base, "nvme") {
			return strings.TrimPrefix(base, "nvme")
		}
	}
	return strings.TrimPrefix(filepath.Base(hwmon), "hwmon")
}

// sensorReading is a sensor's state for drawing.
type sensorReading struct {
	name       string
	value      float64
	warn, crit float64
	history    []float64
}

func (h *Host) sensorCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.temps)
}

func (h *Host) sensorAt(i int) (sensorReading, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.temps) == 0 {
		return sensorReading{}, false
	}
	s := h.temps[((i%len(h.temps))+len(h.temps))%len(h.temps)]
	return sensorReading{s.name, s.value, s.warn, s.crit, s.hist.Values()}, true
}
