package main

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/tile"
)

// hostID selects the host itself instead of a VM: tapping the running-VMs
// key selects it, and the action column then offers to power off, reboot,
// or reboot into the firmware setup.
const hostID = -1

// hostHoldMin is the shortest hold for a host action: they stop every VM.
const hostHoldMin = 3 * time.Second

// runHost runs systemctl with args; a variable so tests and the simulator
// never touch the real host.
var runHost = func(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// efiVars is where the UEFI variables are exposed.
var efiVars = "/sys/firmware/efi/efivars"

// firmwareSetupSupported says whether the firmware accepts a request to
// open its setup on the next boot (bit 0 of OsIndicationsSupported).
func firmwareSetupSupported() bool {
	paths, _ := filepath.Glob(filepath.Join(efiVars, "OsIndicationsSupported-*"))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		// 4 bytes of attributes, then the 64-bit value
		if err == nil && len(data) >= 5 && data[4]&1 != 0 {
			return true
		}
	}
	return false
}

// hostPower runs a host power action in the background and logs failures
// on the host's key.
func (u *UI) hostPower(what string, args ...string) {
	logf("host %s requested from the deck", what)
	go func() {
		if err := runHost(args...); err != nil {
			logf("host %s: %v", what, err)
			u.act.say(hostID, what+" failed")
		}
	}()
	u.deselect()
}

// hostActions is what the action column offers while the host is selected.
func (u *UI) hostActions() [3]*action {
	var out [3]*action
	cfg := u.config()
	if !cfg.HostPower {
		out[0] = &action{note: "host power off in config"}
		return out
	}
	hold := max(hostHoldMin, 2*time.Duration(cfg.HoldSeconds*float64(time.Second)))
	vms := ""
	if n := len(u.act.snapshot().running); n > 0 {
		vms = fmt.Sprintf(", %d VM", n)
		if n > 1 {
			vms += "s"
		}
	}
	mk := func(kind, label, icon, holdLabel string, bg color.Color, args ...string) *action {
		return &action{kind: kind, label: label, target: nodeName, icon: icon, bg: bg, hazard: true,
			hold: []panel.Hold{{After: hold, Label: holdLabel + vms, Danger: true, Do: func() { u.hostPower(kind, args...) }}}}
	}
	out[0] = mk("poweroff", "power off", "power", "power off", colShutdown, "poweroff")
	out[1] = mk("reboot", "reboot", "restart", "reboot", colRestart, "reboot")
	if u.firmware {
		out[2] = mk("firmware", "BIOS setup", "gear", "reboot to BIOS", colKill, "reboot", "--firmware-setup")
	} else {
		out[2] = &action{note: "no UEFI setup reboot"}
	}
	return out
}

// hostKey is the host's own key, first in the VM list.
func hostKey() KeyConfig {
	return KeyConfig{VM: hostID, Label: nodeName, Icon: "proxmox"}
}

// hostView draws the host like a running VM: its CPU and uptime, and the
// error of a failed power action until it is tapped.
func (u *UI) hostView(k KeyConfig, now time.Time) vmView {
	h := u.host.snap()
	v := vmView{label: k.Label, icon: tile.Icons[k.Icon], bg: colOn, badge: badgeOn, cpu: -1, progress: -1, frame: frameOf(now)}
	if v.icon == nil {
		v.icon = tile.Icons["server"]
	}
	if h.cpu == h.cpu {
		v.cpu = h.cpu / 100
		v.status = fmt.Sprintf("%.0f%% · %s", h.cpu, fmtDuration(h.uptime))
	} else {
		v.status = fmtDuration(h.uptime)
	}
	if f, ok := u.act.flashed(hostID); ok {
		v.bg, v.badge, v.status = colError, badgeError, f.text
		if v.frame%2 == 1 {
			v.bg = colErrorLit
		}
	}
	if sel, left := u.selection(now); sel == hostID {
		v.bg, v.selLeft = colSelected, left
	}
	return v
}
