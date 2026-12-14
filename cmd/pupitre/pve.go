package main

import (
	"bufio"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Paths, variables so tests and previews can point elsewhere.
var (
	qemuConf    = "/etc/pve/qemu-server"
	qemuRun     = "/var/run/qemu-server"
	mappingPCI  = "/etc/pve/mapping/pci.cfg"
	mappingUSB  = "/etc/pve/mapping/usb.cfg"
	activeTasks = "/var/log/pve/tasks/active"
	nodeName, _ = os.Hostname()
)

// cached re-parses a file when its mtime or size changes, or after ttl
// (pmxcfs mtimes are coarse).
type cached[T any] struct {
	parse func(path string, data []byte) T // data is nil when the file is missing
	ttl   time.Duration
	mu    sync.Mutex
	seen  map[string]cacheEntry[T]
}

type cacheEntry[T any] struct {
	stamp string
	at    time.Time
	value T
}

func newCached[T any](parse func(string, []byte) T) *cached[T] {
	return &cached[T]{parse: parse, ttl: 30 * time.Second, seen: map[string]cacheEntry[T]{}}
}

func (c *cached[T]) get(path string) T {
	stamp := ""
	if st, err := os.Stat(path); err == nil {
		stamp = fmt.Sprint(st.ModTime().UnixNano(), st.Size())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.seen[path]
	if ok && e.stamp == stamp && time.Since(e.at) < c.ttl {
		return e.value
	}
	var data []byte
	if stamp != "" {
		data, _ = os.ReadFile(path)
	}
	e = cacheEntry[T]{stamp: stamp, at: time.Now(), value: c.parse(path, data)}
	c.seen[path] = e
	return e.value
}

// options parses a Proxmox property string: "a,b=1" -> {"_": "a", "b": "1"}.
func options(s string) map[string]string {
	opts := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			opts[k] = v
		} else if k != "" {
			if _, set := opts["_"]; !set {
				opts["_"] = k
			}
		}
	}
	return opts
}

// pciKey: "0000:03:00.1" names one function, "03:00" every function of a device.
func pciKey(addr string) string {
	return "pci:" + strings.TrimPrefix(strings.ToLower(strings.TrimSpace(addr)), "0000:")
}

func usbKey(dev string) string { return "usb:" + strings.ToLower(strings.TrimSpace(dev)) }

var mappings = map[string]*cached[map[string][]string]{
	"pci": newCached(func(_ string, data []byte) map[string][]string { return parseMapping("pci", data) }),
	"usb": newCached(func(_ string, data []byte) map[string][]string { return parseMapping("usb", data) }),
}

func parseMapping(kind string, data []byte) map[string][]string {
	maps := map[string][]string{}
	name := ""
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			name = strings.TrimSpace(line)
			continue
		}
		word, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name == "" || word != "map" {
			continue
		}
		opts := options(rest)
		if n, ok := opts["node"]; ok && n != nodeName {
			continue
		}
		switch {
		case kind == "pci" && opts["path"] != "":
			for _, p := range strings.Split(opts["path"], ";") {
				maps[name] = append(maps[name], pciKey(p))
			}
		case kind == "usb" && (opts["path"] != "" || opts["id"] != ""):
			dev := opts["path"]
			if dev == "" {
				dev = opts["id"]
			}
			maps[name] = append(maps[name], usbKey(dev))
		}
	}
	return maps
}

type passthrough struct {
	kind string // pci or usb
	opts map[string]string
}

type vmConfig struct {
	missing     bool
	name        string
	cores       int
	sockets     int
	vcpus       int
	memoryMiB   int
	lock        string
	template    bool
	tags        string
	passthrough []passthrough
}

func (c vmConfig) cpus() int {
	if c.vcpus > 0 {
		return c.vcpus
	}
	return max(1, c.cores*max(1, c.sockets))
}

var vmCache = newCached(parseVM)

func parseVM(_ string, data []byte) vmConfig {
	c := vmConfig{cores: 1, sockets: 1, memoryMiB: 512, missing: data == nil}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "[") {
			break // snapshot sections follow
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		num := func() int { n, _ := strconv.Atoi(value); return n }
		switch {
		case key == "name":
			c.name = value
		case key == "cores":
			c.cores = num()
		case key == "sockets":
			c.sockets = num()
		case key == "vcpus":
			c.vcpus = num()
		case key == "memory":
			opts := options(value)
			v := opts["current"]
			if v == "" {
				v = opts["_"]
			}
			if n, err := strconv.Atoi(v); err == nil {
				c.memoryMiB = n
			}
		case key == "lock":
			c.lock = value
		case key == "template":
			c.template = value == "1"
		case key == "tags":
			c.tags = value
		case strings.HasPrefix(key, "hostpci") && isDigits(key[7:]):
			c.passthrough = append(c.passthrough, passthrough{"pci", options(value)})
		case strings.HasPrefix(key, "usb") && isDigits(key[3:]):
			c.passthrough = append(c.passthrough, passthrough{"usb", options(value)})
		}
	}
	return c
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func vmConf(id int) vmConfig { return vmCache.get(fmt.Sprintf("%s/%d.conf", qemuConf, id)) }

// devices returns a VM's passthrough devices: key -> shareable. mdev (vGPU)
// instances share a device with each other, not with full passthrough.
func devices(c vmConfig) map[string]bool {
	out := map[string]bool{}
	for _, pt := range c.passthrough {
		var keys []string
		if m := pt.opts["mapping"]; m != "" {
			file := mappingPCI
			if pt.kind == "usb" {
				file = mappingUSB
			}
			keys = mappings[pt.kind].get(file)[m]
			if len(keys) == 0 {
				keys = []string{pt.kind + "-mapping:" + m}
			}
		} else {
			host := pt.opts["host"]
			if host == "" {
				host = pt.opts["_"]
			}
			if host == "" || host == "spice" {
				continue
			}
			if pt.kind == "pci" {
				for _, h := range strings.Split(host, ";") {
					keys = append(keys, pciKey(h))
				}
			} else {
				keys = []string{usbKey(host)}
			}
		}
		_, shared := pt.opts["mdev"]
		for _, k := range keys {
			prev, seen := out[k]
			out[k] = (!seen || prev) && shared
		}
	}
	return out
}

func sameDevice(x, y string) bool {
	if x == y {
		return true
	}
	if !strings.HasPrefix(x, "pci:") || !strings.HasPrefix(y, "pci:") {
		return false
	}
	xs, _, xf := strings.Cut(x, ".")
	ys, _, yf := strings.Cut(y, ".")
	return xs == ys && (!xf || !yf) // a whole device covers its functions
}

func clash(a, b map[string]bool) bool {
	for x, xs := range a {
		for y, ys := range b {
			if sameDevice(x, y) && !(xs && ys) {
				return true
			}
		}
	}
	return false
}

func vmPID(id int) int {
	data, err := os.ReadFile(fmt.Sprintf("%s/%d.pid", qemuRun, id))
	if err != nil {
		return 0
	}
	f := strings.Fields(string(data))
	if len(f) == 0 {
		return 0
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil || syscall.Kill(pid, 0) != nil {
		return 0
	}
	return pid
}

// runningPIDs returns the pid of each running VM. It reads only
// /var/run (tmpfs), so it is cheap enough to call often.
func runningPIDs() map[int]int {
	out := map[int]int{}
	entries, err := os.ReadDir(qemuRun)
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".pid")
		if name == e.Name() || !isDigits(name) {
			continue
		}
		id, _ := strconv.Atoi(name)
		if pid := vmPID(id); pid != 0 {
			out[id] = pid
		}
	}
	return out
}

// runningVMs returns the ids of the running VMs, in order.
func runningVMs() []int {
	ids := slices.Collect(maps.Keys(runningPIDs()))
	slices.Sort(ids)
	return ids
}

// conflictsWith lists the VMs among running (in order) other than id whose
// devices clash with mine.
func conflictsWith(id int, mine map[string]bool, running []int, devs func(int) map[string]bool) []int {
	if len(mine) == 0 {
		return nil
	}
	var out []int
	for _, o := range running {
		if o != id && clash(mine, devs(o)) {
			out = append(out, o)
		}
	}
	return out
}

// tasks returns vmid -> type of each Proxmox task still running, whoever
// started it (web UI, qm, vzdump). Running tasks are "UPID saved" lines.
// Only types in taskStates count: consoles (vncproxy, qmtermproxy...) run
// for as long as someone watches and do not make the VM busy.
func tasks() map[int]string {
	out := map[int]string{}
	data, err := os.ReadFile(activeTasks)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		words := strings.Fields(line)
		if len(words) == 0 || len(words) >= 3 {
			continue
		}
		parts := strings.Split(words[0], ":")
		if len(parts) < 8 || parts[0] != "UPID" || parts[1] != nodeName || !isDigits(parts[6]) {
			continue
		}
		if _, known := taskStates[parts[5]]; !known {
			continue
		}
		pid, err := strconv.ParseInt(parts[2], 16, 64)
		if err != nil || syscall.Kill(int(pid), 0) != nil {
			continue
		}
		id, _ := strconv.Atoi(parts[6])
		out[id] = parts[5]
	}
	return out
}

var taskStates = map[string]string{
	"qmstart": "starting", "qmshutdown": "stopping", "qmstop": "killing",
	"qmreboot": "rebooting", "qmreset": "resetting", "qmsuspend": "suspending",
	"qmresume": "resuming", "qmpause": "pausing", "vzdump": "backup",
	"qmigrate": "migrating", "qmsnapshot": "snapshot", "qmdelsnapshot": "snapshot",
	"qmrollback": "rollback", "qmclone": "cloning", "qmrestore": "restoring",
	"qmmove": "moving", "qmresize": "resizing", "qmdestroy": "destroying",
}

// procStat returns a process's CPU ticks (utime+stime) and start time in ticks.
func procStat(pid int) (ticks, start uint64, ok bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, false
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 {
		return 0, 0, false
	}
	u, _ := strconv.ParseUint(f[11], 10, 64)
	st, _ := strconv.ParseUint(f[12], 10, 64)
	start, _ = strconv.ParseUint(f[19], 10, 64)
	return u + st, start, true
}

// runQM is qm, replaced in tests.
var runQM = qm

// qm runs a qm command and returns its last stderr line on failure.
func qm(timeout time.Duration, args ...any) error {
	strs := make([]string, len(args))
	for i, a := range args {
		strs[i] = fmt.Sprint(a)
	}
	logf("run: qm %s", strings.Join(strs, " "))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "qm", strs...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		logf("timed out: qm %s", strings.Join(strs, " "))
		return fmt.Errorf("timeout")
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	msg := lines[len(lines)-1]
	if msg == "" {
		msg = err.Error()
	}
	logf("failed: qm %s: %s", strings.Join(strs, " "), msg)
	return fmt.Errorf("%s", msg)
}

// shortError turns a qm error into a few words for a key.
func shortError(err error) string {
	if err == nil {
		return ""
	}
	e := strings.ToLower(err.Error())
	for _, m := range []struct{ needle, text string }{
		{"can't lock", "busy"}, {"refusing", "refused"}, {"timeout", "timeout"},
		{"timed out", "timeout"}, {"locked", "locked"}, {"cannot allocate", "no memory"},
		{"out of memory", "no memory"}, {"vfio", "vfio error"}, {"iommu", "vfio error"},
		{"does not exist", "no such VM"}, {"already running", "running"},
	} {
		if strings.Contains(e, m.needle) {
			return m.text
		}
	}
	return "failed"
}
