package main

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Actions runs qm in the background and remembers what each VM is doing. It
// lives as long as the process, so jobs survive the deck being unplugged.
type Actions struct {
	host *Host
	now  func() time.Time

	mu              sync.Mutex
	shutdownTimeout time.Duration
	ramReserve      float64
	jobs            map[int]string    // vmid -> state shown while our own qm commands run
	started         map[int]time.Time // vmid -> when its job (or its current step) began
	targets         map[int][]int     // vmid -> VMs that job shuts down
	forced          map[int]bool
	flashes         map[int]flash // errors shown on a VM key until it is tapped
	notes           map[int]flash // informational status on a stopped VM ("guest off")
	tasks           map[int]string
	taskSeen        map[int]time.Time // vmid -> when its Proxmox task was first seen
	snap            *vmSnapshot
	watch           []int // VMs the deck shows

	refreshing sync.Mutex     // one snapshot built at a time
	kills      sync.WaitGroup // force stops running beside a job
}

// flash is an error on a VM key. It stays until the key is tapped, so an
// error that happened while nobody watched is still there to be seen.
type flash struct {
	text string
	at   time.Time
}

func newActions(h *Host, cfg Config) *Actions {
	a := &Actions{host: h, now: time.Now, jobs: map[int]string{}, started: map[int]time.Time{},
		targets: map[int][]int{}, forced: map[int]bool{}, flashes: map[int]flash{}, notes: map[int]flash{}, tasks: map[int]string{},
		taskSeen: map[int]time.Time{}, snap: &vmSnapshot{}}
	a.configure(cfg)
	return a
}

func (a *Actions) configure(cfg Config) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.shutdownTimeout = time.Duration(cfg.ShutdownTimeout) * time.Second
	a.ramReserve = cfg.RAMReserveGiB * (1 << 30)
}

// setWatch says which VMs the deck shows; a change refreshes the snapshot.
func (a *Actions) setWatch(ids []int) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	a.mu.Lock()
	same := slices.Equal(ids, a.watch)
	a.watch = ids
	a.mu.Unlock()
	if !same {
		a.refresh()
	}
}

func (a *Actions) watched() []int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.watch)
}

// refresh re-reads tasks and VM configs: every couple of seconds, and when
// a job ends.
func (a *Actions) refresh() { a.rebuild(true) }

// refreshPIDs only re-reads which VMs run, for quick feedback during jobs.
func (a *Actions) refreshPIDs() { a.rebuild(false) }

func (a *Actions) rebuild(full bool) {
	a.refreshing.Lock()
	defer a.refreshing.Unlock()
	a.mu.Lock()
	watch, prev := a.watch, a.snap
	a.mu.Unlock()
	var t map[int]string
	if full {
		t = tasks()
	}
	s := buildSnapshot(watch, prev, full)
	// VMs that stopped since the last snapshot: those nobody asked to stop
	// either crashed or were powered off from inside the guest. Proxmox logs
	// both the same way; only a kernel kill (OOM, segfault) proves a crash.
	var gone []int
	for id := range prev.pids {
		if !s.isRunning(id) && slices.Contains(watch, id) {
			gone = append(gone, id)
		}
	}
	var ended map[int]bool
	killed := map[int]bool{}
	if len(gone) > 0 {
		ended = endedTasks(a.now().Add(-crashGrace))
		for _, id := range gone {
			killed[id] = kernelKilled(prev.pids[id])
		}
	}
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snap = s
	if full {
		for id := range t {
			if _, ok := a.taskSeen[id]; !ok || a.tasks[id] != t[id] {
				a.taskSeen[id] = now
			}
		}
		for id := range a.taskSeen {
			if _, ok := t[id]; !ok {
				delete(a.taskSeen, id)
			}
		}
	}
	for _, id := range gone {
		_, job := a.jobs[id]
		_, task := a.tasks[id]
		_, newTask := t[id]
		_, flashed := a.flashes[id]
		if job || task || newTask || ended[id] || flashed || a.targetedLocked(id) {
			continue
		}
		if !killed[id] {
			logf("VM %d stopped without a job or task: powered off by the guest", id)
			a.notes[id] = flash{"guest off " + now.Format("15:04"), now}
			continue
		}
		logf("VM %d was killed by the kernel: crashed", id)
		a.flashes[id] = flash{"crashed " + now.Format("15:04"), now}
	}
	if full {
		a.tasks = t
	}
}

// crashGrace is how recently a Proxmox task on a VM must have ended to
// explain the VM stopping.
const crashGrace = 30 * time.Second

// noteFor is how long a "guest off" note stays on a stopped VM.
const noteFor = 30 * time.Minute

// note returns the informational status for a stopped VM ("guest off 19:02"),
// if one is recent.
func (a *Actions) note(id int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, ok := a.notes[id]
	if !ok || a.now().Sub(n.at) > noteFor {
		return ""
	}
	return n.text
}

// kernelKilled says whether the kernel log shows process pid being killed
// (OOM killer) or crashing (segfault, trap) in the last few minutes.
var kernelKilled = func(pid int) bool {
	if pid <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "-k", "--since", "-5min", "-o", "cat", "--no-pager").Output()
	if err != nil {
		return false
	}
	return kernelLogKilled(string(out), pid)
}

func kernelLogKilled(log string, pid int) bool {
	p := strconv.Itoa(pid)
	for _, line := range strings.Split(log, "\n") {
		switch {
		case strings.Contains(line, "Killed process "+p+" "):
			return true
		case strings.Contains(line, "["+p+"]") && (strings.Contains(line, "segfault") || strings.Contains(line, "trap")):
			return true
		}
	}
	return false
}

// targetedLocked says whether one of our jobs is stopping id (a switch or
// a force stop on behalf of another VM).
func (a *Actions) targetedLocked(id int) bool {
	for _, ts := range a.targets {
		if slices.Contains(ts, id) {
			return true
		}
	}
	return false
}

// endedTasks lists the VMs with a Proxmox task (of the kinds in taskStates)
// that ended after since. Finished tasks stay in the active file for a
// while as "UPID endtime status" lines.
func endedTasks(since time.Time) map[int]bool {
	out := map[int]bool{}
	data, err := os.ReadFile(activeTasks)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		words := strings.Fields(line)
		if len(words) < 3 {
			continue
		}
		parts := strings.Split(words[0], ":")
		if len(parts) < 8 || parts[0] != "UPID" || parts[1] != nodeName || !isDigits(parts[6]) {
			continue
		}
		if _, known := taskStates[parts[5]]; !known {
			continue
		}
		end, err := strconv.ParseInt(words[1], 16, 64)
		if err != nil || time.Unix(end, 0).Before(since) {
			continue
		}
		id, _ := strconv.Atoi(parts[6])
		out[id] = true
	}
	return out
}

// snapshot is the latest VM state; it must not be modified.
func (a *Actions) snapshot() *vmSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snap
}

// busy says whether any of our jobs runs.
func (a *Actions) busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.jobs) > 0
}

// state is what the VM is busy with ("starting", "stopping", "backup"...), or "".
func (a *Actions) state(id int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.jobs[id]; ok {
		return s
	}
	return taskStates[a.tasks[id]]
}

// elapsed is how long VM id has been busy with its current job or task.
func (a *Actions) elapsed(id int) (time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.started[id]
	if _, job := a.jobs[id]; !job {
		t, ok = a.taskSeen[id]
	}
	if !ok {
		return 0, false
	}
	return max(0, a.now().Sub(t)), true
}

// progress is how far our own shutdown of VM id has got towards
// shutdown_timeout (0 to 1), while one runs.
func (a *Actions) progress(id int) (float64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch a.jobs[id] {
	case "stopping", "switching", "rebooting":
	default:
		return 0, false
	}
	if a.shutdownTimeout <= 0 {
		return 0, false
	}
	return min(1, float64(a.now().Sub(a.started[id]))/float64(a.shutdownTimeout)), true
}

// killTargets lists the running VMs a force stop on id would stop: those its
// job is shutting down, or id itself.
func (a *Actions) killTargets(id int, snap *vmSnapshot) []int {
	a.mu.Lock()
	targets := a.targets[id]
	a.mu.Unlock()
	if len(targets) == 0 {
		targets = []int{id}
	}
	var out []int
	for _, t := range targets {
		if snap.isRunning(t) {
			out = append(out, t)
		}
	}
	return out
}

// say puts an error on VM id's key, until it is acknowledged.
func (a *Actions) say(id int, text string) {
	a.mu.Lock()
	a.flashes[id] = flash{text, a.now()}
	a.mu.Unlock()
}

func (a *Actions) flashed(id int) (flash, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, ok := a.flashes[id]
	return f, ok
}

// ack clears VM id's error, and says whether there was one.
func (a *Actions) ack(id int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.flashes[id]
	delete(a.flashes, id)
	return ok
}

// flashIDs lists the VMs whose keys show an error.
func (a *Actions) flashIDs() []int {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]int, 0, len(a.flashes))
	for id := range a.flashes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// conflicts lists running VMs holding a passthrough device that id needs,
// read afresh (for jobs; drawing uses the snapshot).
func (a *Actions) conflicts(id int) []int {
	return conflictsWith(id, devices(vmConf(id)), runningVMs(), func(o int) map[string]bool { return devices(vmConf(o)) })
}

// ramShort says whether starting id would not fit, counting what freed VMs give back.
func (a *Actions) ramShort(id int, freed []int, snap *vmSnapshot) bool {
	a.mu.Lock()
	reserve := a.ramReserve
	a.mu.Unlock()
	need := float64(snap.conf(id).memoryMiB)*(1<<20) + reserve
	have := a.host.headroom()
	for _, o := range freed {
		have += float64(snap.conf(o).memoryMiB) * (1 << 20)
	}
	return need > have
}

// spawn runs fn as the job of VM id, showing state, unless a job already
// runs for it. targets are the VMs the job may shut down.
func (a *Actions) spawn(id int, state string, targets []int, fn func()) bool {
	a.mu.Lock()
	if _, busy := a.jobs[id]; busy {
		a.mu.Unlock()
		return false
	}
	a.jobs[id] = state
	a.started[id] = a.now()
	a.targets[id] = targets
	delete(a.flashes, id)
	delete(a.notes, id)
	delete(a.forced, id)
	a.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logf("job for %d crashed: %v", id, r)
				a.say(id, "failed")
			}
			// refresh first, so the key does not show the old state
			// between the job ending and the next sample
			a.refresh()
			a.mu.Lock()
			delete(a.jobs, id)
			delete(a.started, id)
			delete(a.targets, id)
			delete(a.forced, id)
			a.mu.Unlock()
		}()
		fn()
	}()
	return true
}

func (a *Actions) setJob(id int, state string) {
	a.mu.Lock()
	if old, ok := a.jobs[id]; ok && old != state {
		a.jobs[id] = state
		a.started[id] = a.now()
	}
	a.mu.Unlock()
}

func waitStopped(ids []int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		stopped := true
		for _, id := range ids {
			if vmPID(id) != 0 {
				stopped = false
			}
		}
		if stopped {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (a *Actions) doStart(id int) {
	if err := runQM(5*time.Minute, "start", id); err != nil && vmPID(id) == 0 {
		a.say(id, shortError(err))
	}
}

// Start boots a stopped VM. With others (the conflicts the deck showed) it
// first shuts those down; if the VMs holding its devices are no longer
// exactly those, it does nothing and says "changed".
func (a *Actions) Start(id int, others []int) {
	state := "starting"
	if len(others) > 0 {
		state = "switching"
	}
	a.spawn(id, state, others, func() {
		if len(others) > 0 {
			if now := a.conflicts(id); !slices.Equal(now, others) {
				logf("switch to %d: holders changed from %v to %v", id, others, now)
				a.say(id, "changed")
				return
			}
			if len(a.shutdownAll(others, id)) > 0 {
				a.say(id, "blocked")
				return
			}
			a.setJob(id, "starting")
		}
		a.doStart(id)
	})
}

// shutdownAll shuts VMs down in parallel and returns those still running.
func (a *Actions) shutdownAll(ids []int, owner int) []int {
	a.mu.Lock()
	timeout := a.shutdownTimeout
	a.mu.Unlock()
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = runQM(timeout+time.Minute, "shutdown", id, "--timeout", int(timeout.Seconds()))
		}()
	}
	wg.Wait()
	a.mu.Lock()
	forced := a.forced[owner]
	a.mu.Unlock()
	grace := 3 * time.Second
	if forced {
		grace = 30 * time.Second
	}
	waitStopped(ids, grace)
	var stuck []int
	for i, id := range ids {
		if vmPID(id) != 0 {
			stuck = append(stuck, id)
			text := "timeout"
			if errs[i] != nil {
				text = shortError(errs[i])
			}
			a.say(id, text)
		}
	}
	return stuck
}

// Shutdown asks the guest to power off (ACPI), waiting shutdown_timeout.
func (a *Actions) Shutdown(id int) {
	a.spawn(id, "stopping", []int{id}, func() { a.shutdownAll([]int{id}, id) })
}

// Reboot asks the guest to restart.
func (a *Actions) Reboot(id int) {
	a.spawn(id, "rebooting", []int{id}, func() {
		a.mu.Lock()
		timeout := a.shutdownTimeout
		a.mu.Unlock()
		if err := runQM(timeout+time.Minute, "reboot", id, "--timeout", int(timeout.Seconds())); err != nil {
			a.say(id, shortError(err))
		}
	})
}

// Kill stops at once the VMs id's job is shutting down (id itself, or the
// VMs a switch to id makes room from), cutting that shutdown short.
func (a *Actions) Kill(id int) {
	a.mu.Lock()
	_, ours := a.jobs[id]
	var targets []int
	if ours {
		a.forced[id] = true
		a.jobs[id] = "killing"
		a.started[id] = a.now()
		targets = a.targets[id]
	}
	a.mu.Unlock()
	if !ours {
		a.spawn(id, "killing", []int{id}, func() { a.forceStop([]int{id}, id) })
		return
	}
	if len(targets) == 0 {
		targets = []int{id}
	}
	a.kills.Add(1)
	go func() {
		defer a.kills.Done()
		a.forceStop(targets, id)
		a.refreshPIDs()
	}()
}

func (a *Actions) forceStop(ids []int, owner int) {
	for _, id := range ids {
		if vmPID(id) == 0 {
			continue
		}
		if err := runQM(2*time.Minute, "stop", id, "--overrule-shutdown", 1); err != nil && vmPID(id) != 0 {
			a.say(owner, shortError(err))
		}
	}
}
