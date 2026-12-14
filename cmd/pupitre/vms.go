package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// vmSnapshot is what drawing needs to know about the VMs. The sampler builds
// it every couple of seconds and after each job, so that keys, which are
// drawn many times a second, never read /etc/pve (a FUSE file system).
type vmSnapshot struct {
	pids      map[int]int             // running VMs
	running   []int                   // their ids, in order
	confs     map[int]vmConfig        // watched and running VMs
	devs      map[int]map[string]bool // their passthrough devices
	conflicts map[int][]int           // watched VM -> running VMs holding its devices
	count     int                     // VMs on the host
}

func (s *vmSnapshot) isRunning(id int) bool { return s.pids[id] != 0 }

// conf is a VM's config; one the sampler has not read yet counts as missing.
func (s *vmSnapshot) conf(id int) vmConfig {
	if c, ok := s.confs[id]; ok {
		return c
	}
	return vmConfig{missing: true, cores: 1, sockets: 1}
}

// name is how labels refer to a VM.
func (s *vmSnapshot) name(id int) string {
	if n := s.conf(id).name; n != "" {
		return n
	}
	return strconv.Itoa(id)
}

// names lists VMs by name: "A" or "A, B".
func (s *vmSnapshot) names(ids []int) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = s.name(id)
	}
	return strings.Join(out, ", ")
}

// vmCount is how many VMs the host has (running or not).
func vmCount() int {
	confs, _ := filepath.Glob(qemuConf + "/*.conf")
	return len(confs)
}

// buildSnapshot gathers the state of the watched VMs and of every running
// one. With full false it only re-reads which VMs run (cheap) and reuses
// prev for the configs it already has.
func buildSnapshot(watch []int, prev *vmSnapshot, full bool) *vmSnapshot {
	s := &vmSnapshot{pids: runningPIDs(), confs: map[int]vmConfig{}, devs: map[int]map[string]bool{},
		conflicts: map[int][]int{}}
	for id := range s.pids {
		s.running = append(s.running, id)
	}
	slices.Sort(s.running)
	for _, id := range append(slices.Clone(watch), s.running...) {
		if _, done := s.confs[id]; done {
			continue
		}
		if !full && prev != nil {
			if c, ok := prev.confs[id]; ok {
				s.confs[id], s.devs[id] = c, prev.devs[id]
				continue
			}
		}
		c := vmConf(id)
		s.confs[id], s.devs[id] = c, devices(c)
	}
	if full || prev == nil {
		s.count = vmCount()
	} else {
		s.count = prev.count
	}
	for _, id := range watch {
		s.conflicts[id] = conflictsWith(id, s.devs[id], s.running, func(o int) map[string]bool { return s.devs[o] })
	}
	return s
}

// name is what the deck calls VM id: its configured label (on one line),
// or else its Proxmox name.
func (u *UI) name(snap *vmSnapshot, id int) string {
	u.mu.Lock()
	cfg, vms := u.cfg, u.vms
	u.mu.Unlock()
	label := ""
	for _, k := range cfg.Keys {
		if k.VM == id && k.Label != "" {
			label = k.Label
		}
	}
	for _, k := range append(cfg.VMs, vms...) {
		if label == "" && k.VM == id && k.Label != "" {
			label = k.Label
		}
	}
	if label == "" {
		return snap.name(id)
	}
	return strings.Join(strings.Fields(label), " ")
}

// names lists VMs as the deck calls them: "A" or "A, B".
func (u *UI) names(snap *vmSnapshot, ids []int) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = u.name(snap, id)
	}
	return strings.Join(out, ", ")
}
