package main

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeQM stands in for qm: it records the commands and makes them happen to
// the pid files. Shutdowns block until released, if hold is set.
type fakeQM struct {
	e     *env
	mu    sync.Mutex
	calls []string
	hold  chan struct{} // nil: shutdowns finish at once
}

func installQM(e *env) *fakeQM {
	f := &fakeQM{e: e}
	runQM = func(_ time.Duration, args ...any) error {
		cmd, id := args[0].(string), args[1].(int)
		f.mu.Lock()
		f.calls = append(f.calls, fmt.Sprint(cmd, " ", id))
		hold := f.hold
		f.mu.Unlock()
		switch cmd {
		case "start":
			e.run(id, true)
		case "shutdown":
			if hold != nil {
				<-hold
			}
			e.run(id, false)
		case "stop":
			e.run(id, false)
		}
		return nil
	}
	return f
}

func (f *fakeQM) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// waitIdle waits for every job and force stop to end.
func waitIdle(t *testing.T, a *Actions) {
	t.Helper()
	waitFor(t, "jobs to end", func() bool { return !a.busy() })
	a.kills.Wait()
}

// waitFor waits until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func testActions(e *env) *Actions {
	a := newActions(newHost("none"), defaultConfig())
	a.setWatch([]int{200, 201, 202})
	return a
}

func TestSpawnBusyGuard(t *testing.T) {
	e := newEnv(t)
	a := testActions(e)
	release := make(chan struct{})
	if !a.spawn(200, "starting", nil, func() { <-release }) {
		t.Fatal("first job refused")
	}
	if a.spawn(200, "stopping", nil, func() { t.Error("second job ran") }) {
		t.Error("second job accepted while the first runs")
	}
	if s := a.state(200); s != "starting" {
		t.Errorf("state %q", s)
	}
	close(release)
	waitIdle(t, a)
	// a crashing job is cleared too, and says so
	a.spawn(200, "starting", nil, func() { panic("boom") })
	waitIdle(t, a)
	if f, ok := a.flashed(200); !ok || f.text != "failed" {
		t.Errorf("crash flash %+v %v", f, ok)
	}
	a.mu.Lock()
	if len(a.jobs)+len(a.targets)+len(a.forced) != 0 {
		t.Errorf("leftovers %v %v %v", a.jobs, a.targets, a.forced)
	}
	a.mu.Unlock()
}

func TestShutdownThenKill(t *testing.T) {
	e := newEnv(t)
	e.vm(200, "name: Arch")
	e.run(200, true)
	q := installQM(e)
	q.hold = make(chan struct{})
	a := testActions(e)
	a.Shutdown(200)
	waitFor(t, "shutdown", func() bool { return slices.Contains(q.got(), "shutdown 200") })
	if s := a.state(200); s != "stopping" {
		t.Errorf("state %q", s)
	}
	a.Kill(200)
	if s := a.state(200); s != "killing" {
		t.Errorf("state after kill %q", s)
	}
	waitFor(t, "stop", func() bool { return slices.Contains(q.got(), "stop 200") })
	close(q.hold)
	waitIdle(t, a)
	if a.snapshot().isRunning(200) {
		t.Error("snapshot not refreshed after the job")
	}
}

func TestSwitch(t *testing.T) {
	e := newEnv(t)
	e.vm(200, "name: Arch", "hostpci0: 0000:03:00")
	e.vm(201, "name: Windows", "hostpci0: 0000:03:00.0")
	e.vm(202, "name: Organ", "hostpci0: 0000:03:00.1")
	e.run(201, true)
	q := installQM(e)
	a := testActions(e)

	// the deck showed only Windows, but Organ took a function since: abort
	e.run(202, true)
	a.Start(200, []int{201})
	waitIdle(t, a)
	if f, ok := a.flashed(200); !ok || f.text != "changed" {
		t.Errorf("flash %+v %v", f, ok)
	}
	if got := q.got(); len(got) != 0 {
		t.Errorf("qm ran: %v", got)
	}

	// the list still matches: both shut down, then the VM starts
	a.Start(200, []int{201, 202})
	waitIdle(t, a)
	got := strings.Join(q.got(), ",")
	if !strings.Contains(got, "shutdown 201") || !strings.Contains(got, "shutdown 202") || !strings.HasSuffix(got, "start 200") {
		t.Errorf("calls %s", got)
	}
}

func TestKillDuringSwitch(t *testing.T) {
	e := newEnv(t)
	e.vm(200, "name: Arch", "hostpci0: 0000:03:00")
	e.vm(201, "name: Windows", "hostpci0: 0000:03:00")
	e.run(201, true)
	q := installQM(e)
	q.hold = make(chan struct{})
	a := testActions(e)
	a.Start(200, []int{201})
	waitFor(t, "shutdown", func() bool { return slices.Contains(q.got(), "shutdown 201") })
	if s := a.state(200); s != "switching" {
		t.Errorf("state %q", s)
	}
	if got := a.killTargets(200, a.snapshot()); !slices.Equal(got, []int{201}) {
		t.Errorf("kill targets %v", got)
	}
	a.Kill(200)
	if s := a.state(200); s != "killing" {
		t.Errorf("state after kill %q", s)
	}
	waitFor(t, "stop", func() bool { return slices.Contains(q.got(), "stop 201") })
	close(q.hold)
	waitIdle(t, a)
	if got := q.got(); got[len(got)-1] != "start 200" {
		t.Errorf("calls %v", got)
	}
}
