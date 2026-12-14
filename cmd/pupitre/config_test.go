package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testConfigDir(t *testing.T) string {
	dir := t.TempDir()
	savedDir, savedLegacy := configDir, legacyConfig
	t.Cleanup(func() { configDir, legacyConfig = savedDir, savedLegacy })
	configDir, legacyConfig = filepath.Join(dir, "pupitre"), filepath.Join(dir, "pupitre.json")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "home"))
	return dir
}

func TestConfigFiles(t *testing.T) {
	dir := testConfigDir(t)
	main := filepath.Join(configDir, "config.json")
	if got := configFiles(""); !slices.Equal(got, []string{main}) {
		t.Errorf("nothing: %v", got)
	}
	if got := configFiles("/x.json"); !slices.Equal(got, []string{"/x.json"}) {
		t.Errorf("flag: %v", got)
	}
	writeFile(t, legacyConfig, "{}")
	if got := configFiles(""); !slices.Equal(got, []string{legacyConfig}) {
		t.Errorf("legacy: %v", got)
	}
	writeFile(t, main, "{}")
	b := filepath.Join(configDir, "conf.d", "20-b.json")
	a := filepath.Join(configDir, "conf.d", "10-a.json")
	writeFile(t, b, "{}")
	writeFile(t, a, "{}")
	writeFile(t, filepath.Join(configDir, "conf.d", "notes.txt"), "")
	if got := configFiles(""); !slices.Equal(got, []string{main, a, b}) {
		t.Errorf("system: %v", got)
	}
	user := filepath.Join(dir, "home", "pupitre", "config.json")
	writeFile(t, user, "{}")
	want := []string{user}
	if os.Geteuid() == 0 {
		want = []string{main, a, b} // the service never reads root's own config
	}
	if got := configFiles(""); !slices.Equal(got, want) {
		t.Errorf("user: %v", got)
	}
}

func TestConfigLayers(t *testing.T) {
	testConfigDir(t)
	main := filepath.Join(configDir, "config.json")
	writeFile(t, main, `{"brightness": 50, "net_iface": "eth0", "vm_slots": [0, 1, 2],
		"vms": [{"vm": 100, "label": "A"}],
		"keys": {"4": {"stat": "cpu"}, "9": {"stat": "ram"}}}`)
	writeFile(t, filepath.Join(configDir, "conf.d", "10-vms.json"), `{"vms": [{"vm": 101, "label": "B"}]}`)
	writeFile(t, filepath.Join(configDir, "conf.d", "20-keys.json"), `{"brightness": 90, "net_iface": null, "keys": {"9": {"stat": "temp"}, "14": {"stat": "net"}}}`)
	var warnings []string
	cfg, err := loadConfigFiles(configFiles(""), 15, func(f string, a ...any) { warnings = append(warnings, f) })
	if err != nil || len(warnings) > 0 {
		t.Fatalf("%v %v", err, warnings)
	}
	if cfg.Brightness != 90 || cfg.NetIface != defaultConfig().NetIface {
		t.Errorf("scalars: %d %q", cfg.Brightness, cfg.NetIface)
	}
	if len(cfg.VMs) != 1 || cfg.VMs[0].VM != 101 {
		t.Errorf("lists are replaced, not appended: %+v", cfg.VMs)
	}
	if cfg.Keys[4].Stat != "cpu" || cfg.Keys[9].Stat != "temp" || cfg.Keys[14].Stat != "net" {
		t.Errorf("objects merge key by key: %+v", cfg.Keys)
	}
	if !slices.Equal(cfg.VMSlots, []int{0, 1, 2}) {
		t.Errorf("untouched values kept: %v", cfg.VMSlots)
	}

	stamp := configStamp(configFiles(""))
	writeFile(t, filepath.Join(configDir, "conf.d", "30-new.json"), `{}`)
	if configStamp(configFiles("")) == stamp {
		t.Error("a new drop-in does not change the stamp")
	}

	writeFile(t, filepath.Join(configDir, "conf.d", "40-bad.json"), `{"brightness": `)
	if _, err := loadConfigFiles(configFiles(""), 15, logf); err == nil {
		t.Error("broken drop-in accepted")
	}
}

func TestConfigCommand(t *testing.T) {
	testConfigDir(t)
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"vm_slots": [0, 1], "actions": [3, 8, 13]}`)
	if code := configCommand(path, "mk2", false); code != 0 {
		t.Errorf("good config: %d", code)
	}
	writeFile(t, path, `{"vm_slots": [0, 99]}`)
	if code := configCommand(path, "mk2", false); code != 1 {
		t.Errorf("warning not reported: %d", code)
	}
	writeFile(t, path, `{`)
	if code := configCommand(path, "mk2", true); code != 1 {
		t.Errorf("broken config: %d", code)
	}
}
