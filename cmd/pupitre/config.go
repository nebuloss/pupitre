package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nebuloss/pupitre/streamdeck"
)

// System config locations. The package ships configDir/config.json; drop-ins
// in configDir/conf.d are merged over it in name order, so a small file can
// change one setting (or the VM list) without editing the main one.
// legacyConfig is where versions before the conf.d layout kept the config.
var (
	configDir    = "/etc/pupitre"
	legacyConfig = "/etc/pupitre.json"
)

// userConfig is the config of a user running pupitre by hand (previews, the
// web simulator): $XDG_CONFIG_HOME/pupitre/config.json, by default
// ~/.config/pupitre/config.json. The service runs as root and never reads it.
func userConfig() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "pupitre", "config.json")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// configFiles lists the files making up the config, lowest priority first:
// just the -config file when given; else, for a non-root user who has one,
// their own config; else the system config and its drop-ins. It is called
// again on every reload, so adding or removing a file takes effect at once.
func configFiles(flagPath string) []string {
	if flagPath != "" {
		return []string{flagPath}
	}
	if os.Geteuid() != 0 {
		if p := userConfig(); p != "" && exists(p) {
			return []string{p}
		}
	}
	main := filepath.Join(configDir, "config.json")
	var files []string
	switch {
	case exists(main):
		files = append(files, main)
	case exists(legacyConfig):
		files = append(files, legacyConfig)
	}
	dropins, _ := filepath.Glob(filepath.Join(configDir, "conf.d", "*.json"))
	sort.Strings(dropins)
	files = append(files, dropins...)
	if len(files) == 0 {
		return []string{main} // so that the error names the file to create
	}
	return files
}

// configStamp changes when any of files is edited, added or removed.
func configStamp(files []string) string {
	var b strings.Builder
	for _, path := range files {
		b.WriteString(path)
		if st, err := os.Stat(path); err == nil {
			fmt.Fprint(&b, " ", st.ModTime().UnixNano(), " ", st.Size())
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// mergeFiles reads files and merges them with mergeJSON, later files
// winning, into one JSON object.
func mergeFiles(files []string) ([]byte, error) {
	merged := map[string]any{}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var obj map[string]any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		mergeJSON(merged, obj)
	}
	return json.Marshal(merged)
}

// mergeJSON merges src into dst: objects merge key by key (so a drop-in can
// set one entry of "keys"), anything else, lists included, is replaced, and
// null removes a key.
func mergeJSON(dst, src map[string]any) {
	for k, v := range src {
		if v == nil {
			delete(dst, k)
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			if cur, ok := dst[k].(map[string]any); ok {
				mergeJSON(cur, sub)
				continue
			}
			cp := map[string]any{}
			mergeJSON(cp, sub)
			dst[k] = cp
			continue
		}
		dst[k] = v
	}
}

// printConfig writes the effective config, defaults included, as JSON.
func printConfig(cfg Config) ([]byte, error) {
	return json.MarshalIndent(cfg, "", "  ")
}

// configCommand runs -print-config and -check for a deck of the named
// model and returns the exit status.
func configCommand(flagPath, model string, print bool) int {
	pid, ok := simModels[strings.ToLower(model)]
	if !ok {
		fmt.Fprintf(os.Stderr, "-model: no model %q (have mk2, xl, mini, neo)\n", model)
		return 2
	}
	m, _ := streamdeck.LookupModel(pid)
	files := configFiles(flagPath)
	var problems []string
	cfg, err := loadConfigFiles(files, m.Keys, func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	})
	for _, f := range files {
		fmt.Fprintln(os.Stderr, "read", f)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 1
	}
	if print {
		out, err := printConfig(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(string(out))
	}
	if len(problems) > 0 {
		return 1
	}
	if !print {
		fmt.Fprintf(os.Stderr, "ok: %d VM slots, %d action keys, %d other keys (%s)\n", len(cfg.VMSlots), len(cfg.Actions), len(cfg.Keys), m.Name)
	}
	return 0
}
