package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// env points the Proxmox paths at a temporary directory for one test.
type env struct {
	t   *testing.T
	dir string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	saved := []string{qemuConf, qemuRun, mappingPCI, mappingUSB, activeTasks, nodeName}
	savedHost := runHost
	t.Cleanup(func() {
		qemuConf, qemuRun, mappingPCI, mappingUSB, activeTasks, nodeName = saved[0], saved[1], saved[2], saved[3], saved[4], saved[5]
		runQM = qm
		runHost = savedHost
	})
	runHost = func(args ...string) error {
		t.Errorf("systemctl %v run by a test", args)
		return nil
	}
	qemuConf, qemuRun = filepath.Join(dir, "qemu-server"), filepath.Join(dir, "run")
	mappingPCI, mappingUSB = filepath.Join(dir, "pci.cfg"), filepath.Join(dir, "usb.cfg")
	activeTasks, nodeName = filepath.Join(dir, "active"), "pve2"
	for _, d := range []string{qemuConf, qemuRun} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vmCache = newCached(parseVM)
	for k := range mappings {
		kind := k
		mappings[k] = newCached(func(_ string, data []byte) map[string][]string { return parseMapping(kind, data) })
	}
	return &env{t, dir}
}

// writeClock gives each write its own mtime: on filesystems with coarse
// timestamps two same-sized writes in a row would otherwise look unchanged
// to the config cache.
var writeClock = time.Now()

func (e *env) write(path, text string) {
	e.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
	writeClock = writeClock.Add(time.Second)
	if err := os.Chtimes(path, writeClock, writeClock); err != nil {
		e.t.Fatal(err)
	}
}

// vm writes VM id's config.
func (e *env) vm(id int, lines ...string) {
	e.write(fmt.Sprintf("%s/%d.conf", qemuConf, id), strings.Join(lines, "\n")+"\n")
}

// run marks VM id running (with this test's own pid, which is alive) or stopped.
func (e *env) run(id int, on bool) {
	path := fmt.Sprintf("%s/%d.pid", qemuRun, id)
	if on {
		e.write(path, fmt.Sprint(os.Getpid()))
	} else {
		os.Remove(path)
	}
}

func TestOptions(t *testing.T) {
	got := options("0000:03:00,pcie=1, x-vga=1,mdev=nvidia-1,legacy")
	want := map[string]string{"_": "0000:03:00", "pcie": "1", "x-vga": "1", "mdev": "nvidia-1"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := options(""); len(got) != 0 {
		t.Errorf("empty: %v", got)
	}
}

func TestParseVM(t *testing.T) {
	c := parseVM("", []byte(strings.Join([]string{
		"name: Windows",
		"cores: 8",
		"sockets: 2",
		"memory: current=16384,max=32768",
		"hostpci0: 0000:03:00,pcie=1,x-vga=1",
		"hostpci1: mapping=gpu",
		"usb0: host=046d:c52b",
		"usb1: spice",
		"usbx: host=1:2",
		"lock: backup",
		"tags: games;win",
		"",
		"[before-update]",
		"name: Old",
		"memory: 4096",
		"hostpci2: 0000:05:00",
	}, "\n")))
	if c.missing || c.name != "Windows" || c.cpus() != 16 || c.memoryMiB != 16384 || c.lock != "backup" || c.tags != "games;win" {
		t.Errorf("parsed %+v", c)
	}
	if len(c.passthrough) != 4 {
		t.Fatalf("passthrough %+v", c.passthrough)
	}
	if c.passthrough[0].kind != "pci" || c.passthrough[1].opts["mapping"] != "gpu" || c.passthrough[2].kind != "usb" {
		t.Errorf("passthrough %+v", c.passthrough)
	}
	if c := parseVM("", []byte("memory: 2048\nvcpus: 3\ntemplate: 1\n")); c.memoryMiB != 2048 || c.cpus() != 3 || !c.template {
		t.Errorf("plain memory: %+v", c)
	}
	if c := parseVM("", nil); !c.missing {
		t.Error("no file is not missing")
	}
}

func TestParseMapping(t *testing.T) {
	nodeName = "pve2"
	defer func() { nodeName, _ = os.Hostname() }()
	pci := parseMapping("pci", []byte(strings.Join([]string{
		"gpu",
		"\tmap id=10de:2684,node=pve1,path=0000:01:00",
		"\tmap id=10de:2684,node=pve2,path=0000:03:00;0000:03:00.1",
		"\tdescription x",
		"nic",
		"\tmap node=pve2,path=0000:07:00.0",
	}, "\n")))
	if !slices.Equal(pci["gpu"], []string{"pci:03:00", "pci:03:00.1"}) || !slices.Equal(pci["nic"], []string{"pci:07:00.0"}) {
		t.Errorf("pci %v", pci)
	}
	usb := parseMapping("usb", []byte("key\n map id=046D:C52B,node=pve2\nstick\n map node=pve2,path=1-2\n"))
	if !slices.Equal(usb["key"], []string{"usb:046d:c52b"}) || !slices.Equal(usb["stick"], []string{"usb:1-2"}) {
		t.Errorf("usb %v", usb)
	}
}

func TestDevicesAndClash(t *testing.T) {
	e := newEnv(t)
	e.write(mappingPCI, "gpu\n\tmap node=pve2,path=0000:03:00\n")
	whole := devices(parseVM("", []byte("hostpci0: mapping=gpu\n")))
	fn := devices(parseVM("", []byte("hostpci0: 0000:03:00.1\n")))
	other := devices(parseVM("", []byte("hostpci0: 0000:04:00.0\nusb0: spice\n")))
	unknown := devices(parseVM("", []byte("hostpci0: mapping=nope\n")))
	vgpuA := devices(parseVM("", []byte("hostpci0: 0000:03:00,mdev=nvidia-1\n")))
	vgpuB := devices(parseVM("", []byte("hostpci0: 0000:03:00,mdev=nvidia-2\n")))
	if !maps.Equal(whole, map[string]bool{"pci:03:00": false}) || !maps.Equal(unknown, map[string]bool{"pci-mapping:nope": false}) {
		t.Errorf("whole %v unknown %v", whole, unknown)
	}
	if len(other) != 1 {
		t.Errorf("spice counted as a device: %v", other)
	}
	for _, c := range []struct {
		name string
		a, b map[string]bool
		want bool
	}{
		{"whole device and one of its functions", whole, fn, true},
		{"different devices", fn, other, false},
		{"two mdev instances share", vgpuA, vgpuB, false},
		{"mdev and full passthrough", vgpuA, whole, true},
		{"nothing", nil, whole, false},
	} {
		if got := clash(c.a, c.b); got != c.want {
			t.Errorf("%s: clash = %v", c.name, got)
		}
	}
	for _, c := range []struct {
		x, y string
		want bool
	}{
		{"pci:03:00", "pci:03:00.1", true}, {"pci:03:00.0", "pci:03:00.1", false},
		{"pci:03:00.1", "pci:03:00.1", true}, {"usb:1-2", "usb:1-2", true}, {"usb:1", "pci:1", false},
	} {
		if got := sameDevice(c.x, c.y); got != c.want {
			t.Errorf("sameDevice(%s, %s) = %v", c.x, c.y, got)
		}
	}
}

func upid(node string, pid int, typ string, id int) string {
	return fmt.Sprintf("UPID:%s:%08X:00000001:6750A000:%s:%d:root@pam:", node, pid, typ, id)
}

func TestTasks(t *testing.T) {
	e := newEnv(t)
	me := os.Getpid()
	e.write(activeTasks, strings.Join([]string{
		upid("pve2", me, "qmshutdown", 101) + " saved",
		upid("pve2", me, "vncproxy", 102) + " saved",
		upid("pve2", me, "qmtermproxy", 104),
		upid("pve2", me, "qmstart", 103) + " 1 6750A010 OK", // finished
		upid("pve1", me, "vzdump", 105) + " saved",          // another node
		"garbage",
	}, "\n"))
	got := tasks()
	if !maps.Equal(got, map[int]string{101: "qmshutdown"}) {
		t.Errorf("tasks %v", got)
	}
	a := newActions(newHost("none"), defaultConfig())
	a.refresh()
	if a.state(101) != "stopping" || a.state(102) != "" || a.state(104) != "" || a.state(103) != "" {
		t.Errorf("states %q %q %q %q", a.state(101), a.state(102), a.state(104), a.state(103))
	}
	// an unknown type that slipped in still does not make a VM busy
	a.mu.Lock()
	a.tasks[106] = "spiceproxy"
	a.mu.Unlock()
	if s := a.state(106); s != "" {
		t.Errorf("spiceproxy shows %q", s)
	}
}

func TestSnapshot(t *testing.T) {
	e := newEnv(t)
	e.vm(200, "name: Arch", "hostpci0: 0000:03:00")
	e.vm(201, "name: Windows", "hostpci0: 0000:03:00.0")
	e.vm(202, "name: Router")
	e.run(201, true)
	e.run(202, true)
	s := buildSnapshot([]int{200}, nil, true)
	if !slices.Equal(s.running, []int{201, 202}) || s.count != 3 || !slices.Equal(s.conflicts[200], []int{201}) {
		t.Errorf("snapshot %+v", s)
	}
	if s.conf(201).name != "Windows" || s.name(999) != "999" || !s.conf(999).missing {
		t.Error("confs")
	}
	e.run(201, false)
	s = buildSnapshot([]int{200}, s, false)
	if s.isRunning(201) || len(s.conflicts[200]) != 0 || s.count != 3 {
		t.Errorf("pid refresh %+v", s)
	}
}
