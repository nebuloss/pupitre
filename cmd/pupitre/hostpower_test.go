package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebuloss/pupitre/panel"
)

// hostCalls records systemctl calls instead of running them.
func hostCalls(t *testing.T) func() [][]string {
	var mu sync.Mutex
	var calls [][]string
	runHost = func(args ...string) error {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, args)
		return nil
	}
	return func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

func waitCalls(t *testing.T, got func() [][]string, n int) [][]string {
	t.Helper()
	for range 200 {
		if c := got(); len(c) >= n {
			return c
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("calls %v, want %d", got(), n)
	return nil
}

func TestHostPowerMenu(t *testing.T) {
	tu := newTestUI(t, 101)
	tu.firmware = true
	tu.e.run(101, true)
	tu.act.refresh()
	calls := hostCalls(t)
	cfg := tu.config()
	cfg.HostKey = true
	tu.apply(cfg)
	if k, ok := tu.vmAt(0); !ok || k.VM != hostID || k.Icon != "proxmox" {
		t.Fatalf("first VM slot holds %+v", k)
	}

	// the running-VMs key does nothing
	page := tu.actionKey(1)
	page.OnDown()
	page.OnPress()
	page.OnRelease(panel.Press{})
	if tu.sel() != 0 {
		t.Fatalf("the running-VMs key selected %d", tu.sel())
	}

	// a tap on the host key selects the host; the column offers its power actions
	slot := tu.slotKey(0)
	tu.draw(slot, false)
	slot.OnPress()
	if v := tu.vmView(hostKey(), tu.clk); v.bg != colSelected || v.badge != badgeOn {
		t.Errorf("selected host drawn %+v", v)
	}
	if tu.sel() != hostID {
		t.Fatalf("selected %d", tu.sel())
	}
	acts := tu.actions(hostID)
	kinds := []string{acts[0].kind, acts[1].kind, acts[2].kind}
	if !slices.Equal(kinds, []string{"poweroff", "reboot", "firmware"}) {
		t.Fatalf("host actions %v", kinds)
	}
	for _, a := range acts {
		if a.press != nil || len(a.hold) != 1 || a.hold[0].After < hostHoldMin || !a.hold[0].Danger {
			t.Errorf("%s is not a long danger hold: %+v", a.kind, a.hold)
		}
		if !strings.HasSuffix(a.hold[0].Label, ", 1 VM") {
			t.Errorf("%s does not say a VM will stop: %q", a.kind, a.hold[0].Label)
		}
	}

	// taps never act
	tu.add(time.Second)
	for slot := range 3 {
		k := tu.actionKey(slot)
		k.OnDown()
		k.OnPress()
		k.OnRelease(panel.Press{})
	}
	time.Sleep(20 * time.Millisecond)
	if c := calls(); len(c) != 0 {
		t.Fatalf("a tap ran %v", c)
	}

	// the stat keys keep showing the host
	if id, _ := tu.selection(tu.clk); id > 0 {
		t.Error("host selection treated as a VM")
	}

	// a completed hold on the third key reboots into the firmware setup
	if tu.sel() != hostID {
		tu.selectVM(hostID)
		tu.add(time.Second)
	}
	k := tu.actionKey(2)
	k.OnDown()
	holds := k.HoldsFunc()
	if len(holds) != 1 {
		t.Fatalf("holds %v", holds)
	}
	holds[0].Do()
	k.OnRelease(panel.Press{})
	got := waitCalls(t, calls, 1)
	if !slices.Equal(got[0], []string{"reboot", "--firmware-setup"}) {
		t.Errorf("ran %v", got)
	}
	if tu.sel() != 0 {
		t.Error("host still selected after acting")
	}
}

func TestHostPowerDisabledAndNoUEFI(t *testing.T) {
	tu := newTestUI(t)
	tu.firmware = false
	if a := tu.actions(hostID); a[2] == nil || a[2].note == "" || a[0].kind != "poweroff" {
		t.Errorf("without UEFI: %+v %+v", a[0], a[2])
	}
	cfg := tu.config()
	cfg.HostPower = false
	tu.apply(cfg)
	if a := tu.actions(hostID); a[0] == nil || a[0].note == "" || a[1] != nil || a[2] != nil {
		t.Errorf("host_power false still offers %+v %+v %+v", a[0], a[1], a[2])
	}
}

func TestFirmwareSetupSupported(t *testing.T) {
	dir := t.TempDir()
	saved := efiVars
	t.Cleanup(func() { efiVars = saved })
	efiVars = dir
	if firmwareSetupSupported() {
		t.Error("supported with no variable")
	}
	path := filepath.Join(dir, "OsIndicationsSupported-8be4df61-93ca-11d2-aa0d-00e098032b8c")
	for value, want := range map[byte]bool{0x06: false, 0x07: true} {
		if err := os.WriteFile(path, []byte{6, 0, 0, 0, value, 0, 0, 0, 0, 0, 0, 0}, 0o644); err != nil {
			t.Fatal(err)
		}
		if got := firmwareSetupSupported(); got != want {
			t.Errorf("value %#x: %v", value, got)
		}
	}
}

// memoryDevice builds an SMBIOS type 17 structure (SMBIOS 3.3 layout).
func memoryDevice(sizeMB uint16, kind byte, speed, configured uint16) []byte {
	s := make([]byte, 0x5c)
	s[0], s[1] = 17, byte(len(s))
	binary.LittleEndian.PutUint16(s[0x0c:], sizeMB)
	s[0x12] = kind
	binary.LittleEndian.PutUint16(s[0x15:], speed)
	binary.LittleEndian.PutUint16(s[0x20:], configured)
	return append(s, 'D', 'I', 'M', 'M', 0, 0) // a string, then the end of the strings
}

func TestParseRAMInfo(t *testing.T) {
	var table []byte
	table = append(table, 0, 4, 0, 0, 0, 0)                          // a type 0 structure, no strings
	table = append(table, memoryDevice(0, 0x02, 0, 0)...)            // empty slot
	table = append(table, memoryDevice(0x7fff, 0x22, 4800, 6000)...) // DDR5, EXPO on
	table = append(table, memoryDevice(0x7fff, 0x22, 4800, 0)...)
	table = append(table, 127, 4, 0, 0, 0, 0)
	got := parseRAMInfo(table)
	if got.kind != "DDR5" || got.speed != 6000 {
		t.Errorf("got %+v", got)
	}
	if got := parseRAMInfo(nil); got.speed != 0 {
		t.Errorf("empty: %+v", got)
	}
	if got := parseRAMInfo([]byte{17, 200, 0}); got.speed != 0 {
		t.Errorf("truncated: %+v", got)
	}
}

func TestHostPowerFailureShowsOnHostKey(t *testing.T) {
	tu := newTestUI(t)
	runHost = func(args ...string) error { return os.ErrPermission }
	tu.hostPower("reboot", "reboot")
	for range 200 {
		if _, ok := tu.act.flashed(hostID); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if v := tu.vmView(hostKey(), tu.clk); v.badge != badgeError || v.status != "reboot failed" {
		t.Fatalf("host key %+v", v)
	}
	tu.tapVM(hostID) // acknowledges, does not select
	if _, ok := tu.act.flashed(hostID); ok || tu.sel() != 0 {
		t.Errorf("tap did not just acknowledge: selected %d", tu.sel())
	}
}
