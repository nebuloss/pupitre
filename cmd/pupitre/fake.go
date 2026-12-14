package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// fakeVMs are the VMs -fake shows: Proxmox configs as qm would write them.
// 100 and 101 share the GPU mapping, so starting one while the other runs
// is a switch.
var fakeVMs = []struct {
	id    int
	lines []string
}{
	{100, []string{"name: arch", "ostype: l26", "cores: 8", "memory: 16384", "hostpci0: mapping=rx7600,pcie=1,x-vga=1", "tags: desktop;linux"}},
	{101, []string{"name: win-gaming", "ostype: win11", "cores: 12", "memory: 24576", "hostpci0: mapping=rx7600,pcie=1,x-vga=1", "usb0: host=046d:c52b", "tags: gaming;windows"}},
	{103, []string{"name: zeeos-build", "ostype: l26", "cores: 16", "memory: 16384", "tags: build"}},
	{104, []string{"name: zeeos-test", "ostype: l26", "cores: 4", "memory: 4096"}},
	{105, []string{"name: router-build", "ostype: l26", "cores: 8", "memory: 8192", "tags: build"}},
	{106, []string{"name: dl-test", "ostype: l26", "cores: 2", "memory: 2048"}},
	{107, []string{"name: organ-dev", "ostype: l26", "cores: 4", "memory: 4096"}},
	{108, []string{"name: android-build", "ostype: l26", "cores: 12", "memory: 16384", "tags: android;build"}},
	{109, []string{"name: bourdon-os", "ostype: l26", "cores: 4", "memory: 2048"}},
}

// fakeRunning are the VMs running when -fake starts.
var fakeRunning = []int{101, 105}

// fakePVE stands in for Proxmox with -fake: configs, pid files and the
// task list live in a temporary directory, and qm commands change them
// after plausible delays. The pid files hold pupitre's own pid, so the VMs
// look alive (and their CPU is pupitre's).
type fakePVE struct {
	startDelay, shutdownDelay, rebootDelay time.Duration
	// fail makes "start" fail or "shutdown" time out (PUPITRE_FAKE_FAIL).
	fail string
	// finishedTTL is how long ended tasks stay in the active file.
	finishedTTL time.Duration

	mu     sync.Mutex
	tasks  []fakeTask
	cancel map[int]chan struct{} // pending shutdown or reboot -> closed by stop
	seq    int
}

type fakeTask struct {
	upid   string
	end    time.Time // zero while running
	status string
}

// startFake points pupitre at a fake Proxmox in a new temporary directory;
// cleanup removes it.
func startFake() (cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "pupitre-fake-")
	if err != nil {
		return nil, err
	}
	f := &fakePVE{startDelay: 2 * time.Second, shutdownDelay: 4 * time.Second, rebootDelay: 5 * time.Second,
		fail: os.Getenv("PUPITRE_FAKE_FAIL")}
	if err := f.install(dir); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	for _, id := range fakeRunning {
		if err := f.setRunning(id, true); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}
	logf("fake Proxmox in %s (PUPITRE_FAKE_FAIL=%q)", dir, f.fail)
	return func() { os.RemoveAll(dir) }, nil
}

// install writes the fake VMs under dir and points the Proxmox paths and
// runQM at them.
func (f *fakePVE) install(dir string) error {
	if f.finishedTTL == 0 {
		f.finishedTTL = time.Minute
	}
	f.cancel = map[int]chan struct{}{}
	if nodeName == "" {
		nodeName = "pve-fake"
	}
	qemuConf, qemuRun = filepath.Join(dir, "qemu-server"), filepath.Join(dir, "run")
	mappingPCI, mappingUSB = filepath.Join(dir, "pci.cfg"), filepath.Join(dir, "usb.cfg")
	activeTasks = filepath.Join(dir, "active")
	for _, d := range []string{qemuConf, qemuRun} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	files := map[string]string{
		mappingPCI:  fmt.Sprintf("rx7600\n\tmap id=1002:7480,iommugroup=14,node=%s,path=0000:03:00,subsystem-id=1da2:e471\n", nodeName),
		mappingUSB:  "",
		activeTasks: "",
	}
	for _, vm := range fakeVMs {
		files[fmt.Sprintf("%s/%d.conf", qemuConf, vm.id)] = strings.Join(vm.lines, "\n") + "\n"
	}
	for path, text := range files {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
	}
	runQM = f.qm
	runHost = func(args ...string) error {
		logf("fake: systemctl %s (not run)", strings.Join(args, " "))
		return nil
	}
	return nil
}

func (f *fakePVE) setRunning(id int, on bool) error {
	path := fmt.Sprintf("%s/%d.pid", qemuRun, id)
	if !on {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
}

// begin adds a running task of type typ on VM id to the active file.
func (f *fakePVE) begin(typ string, id int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	upid := fmt.Sprintf("UPID:%s:%08X:%08X:%08X:%s:%d:root@pam:", nodeName, os.Getpid(), f.seq, time.Now().Unix(), typ, id)
	f.tasks = append(f.tasks, fakeTask{upid: upid})
	f.writeTasks()
	return upid
}

// end marks a task finished with status ("OK" or an error).
func (f *fakePVE) end(upid, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.tasks {
		if f.tasks[i].upid == upid {
			f.tasks[i].end, f.tasks[i].status = time.Now(), status
		}
	}
	f.writeTasks()
}

// writeTasks rewrites the active file as Proxmox keeps it: running tasks
// as a bare UPID, finished ones with their end time and status. f.mu is held.
func (f *fakePVE) writeTasks() {
	var b strings.Builder
	kept := f.tasks[:0]
	for _, t := range f.tasks {
		switch {
		case t.end.IsZero():
			fmt.Fprintln(&b, t.upid)
		case time.Since(t.end) < f.finishedTTL:
			fmt.Fprintf(&b, "%s %08X %s\n", t.upid, t.end.Unix(), t.status)
		default:
			continue
		}
		kept = append(kept, t)
	}
	f.tasks = kept
	tmp := activeTasks + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err == nil {
		os.Rename(tmp, activeTasks)
	}
}

// interruptible registers a shutdown or reboot of id that stop can cut short.
func (f *fakePVE) interruptible(id int) (<-chan struct{}, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan struct{})
	f.cancel[id] = ch
	return ch, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.cancel[id] == ch {
			delete(f.cancel, id)
		}
	}
}

// interrupt cuts short a pending shutdown or reboot of id.
func (f *fakePVE) interrupt(id int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ch, ok := f.cancel[id]; ok {
		close(ch)
		delete(f.cancel, id)
	}
}

// qm behaves like runQM: it returns once the command is done, with a
// Proxmox-like error message on failure.
func (f *fakePVE) qm(timeout time.Duration, args ...any) error {
	strs := make([]string, len(args))
	for i, a := range args {
		strs[i] = fmt.Sprint(a)
	}
	logf("fake: qm %s", strings.Join(strs, " "))
	if len(strs) < 2 {
		return fmt.Errorf("400 not enough arguments")
	}
	cmd := strs[0]
	id, err := strconv.Atoi(strs[1])
	if err != nil {
		return fmt.Errorf("400 Parameter verification failed: vmid: invalid format")
	}
	if _, err := os.Stat(fmt.Sprintf("%s/%d.conf", qemuConf, id)); err != nil {
		return fmt.Errorf("Configuration file 'nodes/%s/qemu-server/%d.conf' does not exist", nodeName, id)
	}
	limit := timeout
	for i := 2; i+1 < len(strs); i++ {
		if strs[i] == "--timeout" {
			if s, err := strconv.Atoi(strs[i+1]); err == nil && time.Duration(s)*time.Second < limit {
				limit = time.Duration(s) * time.Second
			}
		}
	}
	running := vmPID(id) != 0
	switch cmd {
	case "start":
		if running {
			return fmt.Errorf("VM %d already running", id)
		}
		upid := f.begin("qmstart", id)
		time.Sleep(f.startDelay)
		if f.fail == "start" {
			msg := "start failed: QEMU exited with code 1"
			f.end(upid, msg)
			return fmt.Errorf("%s", msg)
		}
		f.setRunning(id, true)
		f.end(upid, "OK")
		return nil
	case "shutdown", "reboot":
		if !running {
			return fmt.Errorf("VM %d not running", id)
		}
		typ, delay := "qmshutdown", f.shutdownDelay
		if cmd == "reboot" {
			typ, delay = "qmreboot", f.rebootDelay
		}
		upid := f.begin(typ, id)
		stopped, done := f.interruptible(id)
		defer done()
		var finish <-chan time.Time
		if cmd == "reboot" || f.fail != "shutdown" {
			finish = time.After(delay)
		}
		select {
		case <-finish:
			if cmd == "shutdown" {
				f.setRunning(id, false)
			}
			f.end(upid, "OK")
			return nil
		case <-stopped:
			f.end(upid, "interrupted by signal")
			return fmt.Errorf("interrupted by signal")
		case <-time.After(limit):
			msg := "VM quit/powerdown failed - got timeout"
			f.end(upid, msg)
			return fmt.Errorf("%s", msg)
		}
	case "stop":
		upid := f.begin("qmstop", id)
		f.interrupt(id)
		f.setRunning(id, false)
		f.end(upid, "OK")
		return nil
	}
	return fmt.Errorf("400 unknown command 'qm %s'", cmd)
}
