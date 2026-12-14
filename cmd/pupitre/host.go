package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebuloss/pupitre/tile"
)

const hz = 100 // USER_HZ, fixed at 100 on Linux

type pool struct {
	name        string
	size, alloc uint64
	health      string
}

// Host samples pve2 every couple of seconds; draws read it concurrently.
type Host struct {
	mu                     sync.Mutex
	netIface               string
	cpu, load, uptime      float64
	memTotal, memUsed, arc float64
	rx, tx                 float64
	pools                  []pool
	running                []int
	allocated              float64
	vmCPU                  map[int]float64
	vmStart                map[int]float64       // seconds since boot
	vmRSS                  map[int]float64       // resident memory, bytes
	vmHist                 map[int]*tile.History // CPU % of the watched VMs
	backups                map[int]time.Time     // last successful single-VM vzdump
	history                map[string]*tile.History

	prevIdle, prevTotal uint64
	prevNet             [2]uint64
	prevNetAt           time.Time
	prevVM              map[int][3]float64 // pid, ticks, time
	poolsAt             time.Time
	backupsAt           time.Time
	temps               []*sensor
	ram                 ramInfo // read once at start; never written after
}

func newHost(netIface string) *Host {
	h := &Host{
		netIface: netIface, vmCPU: map[int]float64{}, vmStart: map[int]float64{},
		vmRSS: map[int]float64{}, vmHist: map[int]*tile.History{}, backups: map[int]time.Time{},
		prevVM: map[int][3]float64{}, history: map[string]*tile.History{},
	}
	for _, k := range []string{"cpu", "ram", "net"} {
		h.history[k] = tile.NewHistory(graphSamples)
	}
	h.temps = findTempSensors()
	h.ram = readRAMInfo()
	return h
}

func nan() float64 { return math.NaN() }

// setIface picks the network interface the net stat shows.
func (h *Host) setIface(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if name != h.netIface {
		h.netIface, h.prevNetAt, h.rx, h.tx = name, time.Time{}, 0, 0
	}
}

func readFloat(path string) (float64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	return v, err == nil
}

func firstField(path string) float64 {
	data, _ := os.ReadFile(path)
	f := strings.Fields(string(data))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	return v
}

// headroom is the RAM a new VM can take: available plus what the ARC gives back.
func (h *Host) headroom() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.memTotal - h.memUsed
}

func (h *Host) sample(vmids []int) {
	now := time.Now()
	var idle, total uint64
	if data, err := os.ReadFile("/proc/stat"); err == nil {
		line, _, _ := strings.Cut(string(data), "\n")
		for i, f := range strings.Fields(line)[1:min(9, len(strings.Fields(line)))] {
			v, _ := strconv.ParseUint(f, 10, 64)
			total += v
			if i == 3 || i == 4 {
				idle += v
			}
		}
	}
	mem := map[string]float64{}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			k, v, ok := strings.Cut(line, ":")
			if f := strings.Fields(v); ok && len(f) > 0 {
				n, _ := strconv.ParseFloat(f[0], 64)
				mem[k] = n * 1024
			}
		}
	}
	arc := 0.0
	if data, err := os.ReadFile("/proc/spl/kstat/zfs/arcstats"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if f := strings.Fields(line); len(f) == 3 && f[0] == "size" {
				arc, _ = strconv.ParseFloat(f[2], 64)
			}
		}
	}
	readings := make([]float64, len(h.temps))
	for i, s := range h.temps {
		readings[i] = nan()
		if v, ok := readFloat(s.path); ok {
			readings[i] = v / 1000
		}
	}
	h.mu.Lock()
	iface := h.netIface
	h.mu.Unlock()
	rx, okR := readFloat("/sys/class/net/" + iface + "/statistics/rx_bytes")
	tx, okT := readFloat("/sys/class/net/" + iface + "/statistics/tx_bytes")
	load := firstField("/proc/loadavg")
	uptime := firstField("/proc/uptime")
	var pools []pool
	refreshPools := now.Sub(h.poolsAt) > time.Minute
	if refreshPools {
		pools = zpools()
	}
	running := runningVMs()
	allocated := 0.0
	for _, id := range running {
		allocated += float64(vmConf(id).memoryMiB) * (1 << 20)
	}
	var backups map[int]time.Time
	refreshBackups := now.Sub(h.backupsAt) > time.Minute
	if refreshBackups {
		backups = lastBackups()
	}
	type vmSample struct {
		pid          int
		ticks, start uint64
		ok           bool
		rss          float64
		rssOK        bool
	}
	ids := map[int]bool{}
	for _, id := range append(append([]int(nil), vmids...), running...) {
		ids[id] = true
	}
	samples := map[int]vmSample{}
	for id := range ids {
		s := vmSample{pid: vmPID(id)}
		if s.pid != 0 {
			s.ticks, s.start, s.ok = procStat(s.pid)
			if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", s.pid)); err == nil {
				s.rss, s.rssOK = parseRSS(data)
			}
		}
		samples[id] = s
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prevTotal != 0 && total > h.prevTotal {
		h.cpu = 100 * (1 - float64(idle-h.prevIdle)/float64(total-h.prevTotal))
	}
	h.prevIdle, h.prevTotal = idle, total
	h.load, h.uptime = load, uptime
	h.arc = arc
	h.memTotal = mem["MemTotal"]
	h.memUsed = max(0, mem["MemTotal"]-mem["MemAvailable"]-arc)
	for i, s := range h.temps {
		s.value = readings[i]
		if readings[i] == readings[i] {
			s.hist.Push(readings[i])
		}
	}
	if okR && okT {
		if !h.prevNetAt.IsZero() {
			dt := now.Sub(h.prevNetAt).Seconds()
			h.rx = max(0, rx-float64(h.prevNet[0])) / dt
			h.tx = max(0, tx-float64(h.prevNet[1])) / dt
		}
		h.prevNet, h.prevNetAt = [2]uint64{uint64(rx), uint64(tx)}, now
	} else {
		// the interface went away: no traffic, and start over when it is back
		h.rx, h.tx, h.prevNetAt = 0, 0, time.Time{}
	}
	if refreshPools {
		h.pools, h.poolsAt = pools, now
	}
	if refreshBackups {
		h.backups, h.backupsAt = backups, now
	}
	h.running, h.allocated = running, allocated
	t := float64(now.UnixNano()) / 1e9
	for id, s := range samples {
		if s.rssOK {
			h.vmRSS[id] = s.rss
		} else {
			delete(h.vmRSS, id)
		}
		if !s.ok {
			delete(h.vmCPU, id)
			delete(h.vmStart, id)
			delete(h.prevVM, id)
			continue
		}
		h.vmStart[id] = float64(s.start) / hz
		if prev, ok := h.prevVM[id]; ok && int(prev[0]) == s.pid && t > prev[2] {
			pct := 100 * (float64(s.ticks) - prev[1]) / hz / (t - prev[2]) / float64(vmConf(id).cpus())
			h.vmCPU[id] = min(100, max(0, pct))
		}
		h.prevVM[id] = [3]float64{float64(s.pid), float64(s.ticks), t}
	}
	// a CPU history per watched VM; a stopped one draws as flat zero
	watched := map[int]bool{}
	for _, id := range vmids {
		watched[id] = true
		if h.vmHist[id] == nil {
			h.vmHist[id] = tile.NewHistory(graphSamples)
		}
		h.vmHist[id].Push(h.vmCPU[id])
	}
	for id := range h.vmHist {
		if !watched[id] {
			delete(h.vmHist, id)
		}
	}
	// forget VMs that are no longer watched or running
	for _, m := range []map[int]float64{h.vmCPU, h.vmStart, h.vmRSS} {
		for id := range m {
			if _, ok := samples[id]; !ok {
				delete(m, id)
			}
		}
	}
	for id := range h.prevVM {
		if _, ok := samples[id]; !ok {
			delete(h.prevVM, id)
		}
	}
	h.history["cpu"].Push(h.cpu)
	if h.memTotal > 0 {
		h.history["ram"].Push(100 * h.memUsed / h.memTotal)
	}
	h.history["net"].Push(h.rx + h.tx)
}

// parseRSS reads VmRSS (resident memory) from a /proc/<pid>/status, in bytes.
func parseRSS(status []byte) (float64, bool) {
	for _, line := range bytes.Split(status, []byte("\n")) {
		rest, ok := bytes.CutPrefix(line, []byte("VmRSS:"))
		if !ok {
			continue
		}
		f := strings.Fields(string(rest))
		if len(f) == 0 {
			return 0, false
		}
		kb, err := strconv.ParseFloat(f[0], 64)
		return kb * 1024, err == nil
	}
	return 0, false
}

// taskIndex is Proxmox's list of finished tasks.
var taskIndex = "/var/log/pve/tasks/index"

// lastBackups returns, per VM, when its last successful vzdump ended. Only
// tasks that name the VM count: a backup job covering several VMs has an
// empty vmid in its UPID, and finding which VMs it saved would mean
// reading each task's log.
func lastBackups() map[int]time.Time {
	out := map[int]time.Time{}
	for _, path := range []string{taskIndex, activeTasks} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			id, end, ok := parseBackup(sc.Text())
			if ok && end.After(out[id]) {
				out[id] = end
			}
		}
		f.Close()
	}
	return out
}

// parseBackup reads a finished task line, "UPID:... endtime status", and
// returns the VM and end of a vzdump that succeeded.
func parseBackup(line string) (int, time.Time, bool) {
	words := strings.Fields(line)
	if len(words) < 3 || (words[2] != "OK" && !strings.HasPrefix(words[2], "WARNINGS")) {
		return 0, time.Time{}, false
	}
	parts := strings.Split(words[0], ":")
	if len(parts) < 8 || parts[0] != "UPID" || parts[5] != "vzdump" || !isDigits(parts[6]) {
		return 0, time.Time{}, false
	}
	end, err := strconv.ParseInt(words[1], 16, 64)
	if err != nil {
		return 0, time.Time{}, false
	}
	id, _ := strconv.Atoi(parts[6])
	return id, time.Unix(end, 0), true
}

func zpools() []pool {
	if _, err := exec.LookPath("zpool"); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "zpool", "list", "-Hp", "-o", "name,size,alloc,health").Output()
	if err != nil {
		return nil
	}
	var pools []pool
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			continue
		}
		size, _ := strconv.ParseUint(f[1], 10, 64)
		alloc, _ := strconv.ParseUint(f[2], 10, 64)
		pools = append(pools, pool{f[0], size, alloc, f[3]})
	}
	return pools
}

// snapshot is a consistent copy of the host state for drawing.
type snapshot struct {
	cpu, load, uptime      float64
	memTotal, memUsed, arc float64
	rx, tx                 float64
	pools                  []pool
	running                int
	allocated              float64
}

func (h *Host) snap() snapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return snapshot{h.cpu, h.load, h.uptime, h.memTotal, h.memUsed, h.arc,
		h.rx, h.tx, h.pools, len(h.running), h.allocated}
}

// vmDetail is what the stat keys show about the selected VM.
type vmDetail struct {
	cpu     float64
	cpuOK   bool
	history []float64
	rss     float64
	rssOK   bool
	uptime  float64
	upOK    bool
	backup  time.Time // zero if unknown
	hostCPU float64
}

func (h *Host) vmDetail(id int) vmDetail {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := vmDetail{backup: h.backups[id], hostCPU: h.cpu}
	d.cpu, d.cpuOK = h.vmCPU[id]
	d.rss, d.rssOK = h.vmRSS[id]
	if start, ok := h.vmStart[id]; ok {
		d.uptime, d.upOK = max(0, h.uptime-start), true
	}
	if hist := h.vmHist[id]; hist != nil {
		d.history = hist.Values()
	}
	return d
}

// alerts lists what is critical on the host right now: sensors above their
// critical temperature ("temp:CPU") and ZFS pools not ONLINE ("zfs:tank").
func (h *Host) alerts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, s := range h.temps {
		if s.value == s.value && s.crit > 0 && s.value > s.crit {
			out = append(out, "temp:"+s.name)
		}
	}
	for _, p := range h.pools {
		if p.health != "ONLINE" {
			out = append(out, "zfs:"+p.name)
		}
	}
	return out
}

func (h *Host) vm(id int) (cpu float64, cpuOK bool, uptime float64, upOK bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cpu, cpuOK = h.vmCPU[id]
	if start, ok := h.vmStart[id]; ok {
		uptime, upOK = max(0, h.uptime-start), true
	}
	return
}
