package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// newFake installs a fake Proxmox with short delays in a test's directory.
func newFake(t *testing.T) *fakePVE {
	e := newEnv(t)
	f := &fakePVE{startDelay: 30 * time.Millisecond, shutdownDelay: 30 * time.Millisecond, rebootDelay: 30 * time.Millisecond}
	if err := f.install(filepath.Join(e.dir, "fake")); err != nil {
		t.Fatal(err)
	}
	return f
}

// async runs a qm command in the background; the channel gets its result.
func async(args ...any) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- runQM(time.Minute, args...) }()
	return ch
}

func activeFile(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(activeTasks)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStartFake(t *testing.T) {
	newEnv(t)
	cleanup, err := startFake()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(qemuConf)
	if vmCount() != 9 || !slices.Equal(runningVMs(), fakeRunning) {
		t.Errorf("%d VMs, running %v", vmCount(), runningVMs())
	}
	c := vmConf(101)
	if c.name != "win-gaming" || c.tags == "" || c.memoryMiB == 0 {
		t.Errorf("101: %+v", c)
	}
	// both GPU VMs map the same card: starting arch means stopping Windows
	running := runningVMs()
	devs := func(o int) map[string]bool { return devices(vmConf(o)) }
	if got := conflictsWith(100, devices(vmConf(100)), running, devs); !slices.Equal(got, []int{101}) {
		t.Errorf("100 conflicts with %v", got)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s left behind: %v", dir, err)
	}
}

func TestFakeStart(t *testing.T) {
	f := newFake(t)
	f.startDelay = 200 * time.Millisecond
	done := async("start", 104)
	waitFor(t, "start task", func() bool { return tasks()[104] == "qmstart" })
	if vmPID(104) != 0 {
		t.Error("running before the start finished")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if vmPID(104) != os.Getpid() || len(tasks()) != 0 || !strings.Contains(activeFile(t), ":qmstart:104:root@pam: ") {
		t.Errorf("after start: pid %d tasks %v active %q", vmPID(104), tasks(), activeFile(t))
	}
	if err := runQM(time.Minute, "start", 104); err == nil || shortError(err) != "running" {
		t.Errorf("second start: %v", err)
	}
	if err := runQM(time.Minute, "start", 999); err == nil || shortError(err) != "no such VM" {
		t.Errorf("missing VM: %v", err)
	}
}

func TestFakeShutdownAndReboot(t *testing.T) {
	f := newFake(t)
	f.setRunning(105, true)
	if err := runQM(time.Minute, "reboot", 105, "--timeout", 180); err != nil || vmPID(105) == 0 {
		t.Errorf("reboot: %v, pid %d", err, vmPID(105))
	}
	if err := runQM(time.Minute, "shutdown", 105, "--timeout", 180); err != nil || vmPID(105) != 0 {
		t.Errorf("shutdown: %v, pid %d", err, vmPID(105))
	}
	if err := runQM(time.Minute, "shutdown", 105, "--timeout", 180); err == nil {
		t.Error("shutdown of a stopped VM succeeded")
	}
}

func TestFakeStopInterruptsShutdown(t *testing.T) {
	f := newFake(t)
	f.shutdownDelay = time.Hour
	f.setRunning(101, true)
	done := async("shutdown", 101, "--timeout", 180)
	waitFor(t, "shutdown task", func() bool { return tasks()[101] == "qmshutdown" })
	t0 := time.Now()
	if err := runQM(time.Minute, "stop", 101, "--overrule-shutdown", 1); err != nil {
		t.Fatal(err)
	}
	if time.Since(t0) > time.Second || vmPID(101) != 0 {
		t.Errorf("stop took %v, pid %d", time.Since(t0), vmPID(101))
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Errorf("interrupted shutdown returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown not interrupted")
	}
	if len(tasks()) != 0 {
		t.Errorf("tasks left %v", tasks())
	}
}

func TestFakeFailures(t *testing.T) {
	f := newFake(t)
	f.fail = "start"
	if err := runQM(time.Minute, "start", 103); err == nil || shortError(err) != "failed" || vmPID(103) != 0 {
		t.Errorf("failing start: %v, pid %d", err, vmPID(103))
	}
	if !strings.Contains(activeFile(t), "start failed") {
		t.Errorf("task status not recorded: %q", activeFile(t))
	}

	f.fail = "shutdown"
	f.setRunning(103, true)
	// --timeout bounds the wait; so does qm's own timeout, used here to keep the test short
	if err := runQM(50*time.Millisecond, "shutdown", 103, "--timeout", 180); err == nil || shortError(err) != "timeout" || vmPID(103) == 0 {
		t.Errorf("stuck shutdown: %v, pid %d", err, vmPID(103))
	}
	if err := runQM(time.Minute, "shutdown", 103, "--timeout", 0); err == nil || shortError(err) != "timeout" {
		t.Errorf("--timeout 0: %v", err)
	}
}
