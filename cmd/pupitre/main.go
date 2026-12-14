// Command pupitre turns a Stream Deck into a front panel for the VMs of a
// Proxmox host.
//
// Layout (from /etc/pupitre/config.json and /etc/pupitre/conf.d/*.json): VM
// keys, coloured by state (red off,
// orange striped while starting or stopping, green running, purple while
// locked, bright red pulsing on an error until tapped) with a badge that
// says the same without relying on colour, paged through the VM slots.
// A VM killed by the kernel shows "crashed"; one powered off from inside
// the guest just goes off with a "guest off" note. While nothing is
// selected the action column shows up, the number of running VMs, and
// down; the arrows wrap around. Tapping a VM selects it (blue) for a few
// seconds: the action keys then offer what can be done to it (start, a
// tap; shut down and restart, short holds; force stop and switch, holds of
// hold_seconds), each naming the VM, and the stat keys show that VM's CPU,
// memory and uptime. An action key acts on what it showed when it went
// down, and a tap within 400 ms of the selection is ignored, as it was
// most likely meant for the page keys. Stat keys otherwise show the host's
// CPU, RAM, temperature, network, ZFS and VMs; tapping cpu, ram or net
// toggles a history graph, tapping temp steps through the sensors.
// The host has its own key, first among the VMs: selected, it offers power off, reboot, or
// reboot into the firmware setup, each a hold of at least 3 s.
//
// The config is re-read when it changes; if it cannot be loaded, key 0
// says so until it can. Jobs keep running, and are shown again, when the
// deck is unplugged and plugged back.
//
//	pupitre                                 run on the first deck found
//	pupitre -preview out.png [-select 101]  render the panel without a deck
//	pupitre -web 127.0.0.1:8080             also show (and press) the deck in a browser
//	pupitre -web :8080 -fake                simulated deck and VMs, nothing real touched
//	pupitre -check                          check the config files
//	pupitre -print-config                   show the merged config
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/streamdeck"
	"github.com/nebuloss/pupitre/tile"
	"github.com/nebuloss/pupitre/tile/brands"
	"github.com/nebuloss/pupitre/web"
)

func logf(format string, args ...any) { log.Printf(format, args...) }

// KeyConfig is one key in the config file.
type KeyConfig struct {
	VM    int    `json:"vm,omitempty"`
	Label string `json:"label,omitempty"`
	Icon  string `json:"icon,omitempty"`
	Stat  string `json:"stat,omitempty"`
	Pool  string `json:"pool,omitempty"`
}

// Config is the JSON config file (see configFile).
type Config struct {
	Brightness      int     `json:"brightness"`
	DimBrightness   int     `json:"dim_brightness"`
	DimAfterMinutes float64 `json:"dim_after_minutes"`
	HoldSeconds     float64 `json:"hold_seconds"`
	SelectSeconds   float64 `json:"select_seconds"`
	ShutdownTimeout int     `json:"shutdown_timeout"`
	RAMReserveGiB   float64 `json:"ram_reserve_gib"`
	NetIface        string  `json:"net_iface"`
	// HostKey puts the host first in the VM list; tapping it selects it.
	HostKey bool `json:"host_key"`
	// HostPower lets the selected host be powered off or rebooted (long holds).
	HostPower bool  `json:"host_power"`
	Actions   []int `json:"actions"` // keys of the action column, top to bottom
	// ActionsIdle is what the action keys show while no VM is selected: a
	// stat, or "up", "page" and "down" to page through the VMs.
	ActionsIdle []string `json:"actions_idle"`
	// VMs fill VMSlots page by page, in order; with AutoVMs, the host's
	// other VMs (not templates) follow, named and iconed from their config.
	VMs     []KeyConfig          `json:"vms"`
	VMSlots []int                `json:"vm_slots"`
	AutoVMs bool                 `json:"vms_auto"`
	RawKeys map[string]KeyConfig `json:"keys"`
	Keys    map[int]KeyConfig    `json:"-"`
}

var stats = map[string]bool{"cpu": true, "ram": true, "temp": true, "net": true, "zfs": true, "vms": true, "uptime": true, "clock": true}

func defaultConfig() Config {
	return Config{Brightness: 70, DimBrightness: 15, DimAfterMinutes: 15, HoldSeconds: 1.5,
		SelectSeconds: 6, ShutdownTimeout: 180, RAMReserveGiB: 2, NetIface: "vmbr0", HostKey: true, HostPower: true, ActionsIdle: []string{"up", "page", "down"}}
}

// Lower bounds for the timings, so a typo cannot make force stop a tap or
// the selection vanish before it can be used.
const (
	minHoldSeconds     = 0.5
	minSelectSeconds   = 2
	minShutdownTimeout = 10
)

func loadConfig(path string, keys int) (Config, error) {
	return loadConfigFiles([]string{path}, keys, logf)
}

// loadConfigFiles merges files in order (see mergeJSON) over the defaults
// and checks the result; problems it can work around go to warn.
func loadConfigFiles(files []string, keys int, warn func(string, ...any)) (Config, error) {
	logf := warn
	cfg := defaultConfig()
	data, err := mergeFiles(files)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", strings.Join(files, " + "), err)
	}
	if cfg.HoldSeconds < minHoldSeconds {
		logf("config: hold_seconds %g is below %g, using %g", cfg.HoldSeconds, minHoldSeconds, minHoldSeconds)
		cfg.HoldSeconds = minHoldSeconds
	}
	if cfg.SelectSeconds < minSelectSeconds {
		logf("config: select_seconds %g is below %d, using %d", cfg.SelectSeconds, minSelectSeconds, minSelectSeconds)
		cfg.SelectSeconds = minSelectSeconds
	}
	if cfg.ShutdownTimeout < minShutdownTimeout {
		logf("config: shutdown_timeout %d is below %d, using %d", cfg.ShutdownTimeout, minShutdownTimeout, minShutdownTimeout)
		cfg.ShutdownTimeout = minShutdownTimeout
	}
	cfg.Keys = map[int]KeyConfig{}
	for s, k := range cfg.RawKeys {
		idx, err := strconv.Atoi(s)
		switch {
		case err != nil || idx < 0 || idx >= keys:
			logf("config: key %q is not 0 to %d, ignored", s, keys-1)
		case k.VM == 0 && !stats[k.Stat]:
			logf("config: key %s needs \"vm\" or a \"stat\" (cpu, ram, temp, net, zfs, vms, uptime, clock)", s)
		default:
			if k.Icon != "" && tile.Icons[k.Icon] == nil {
				logf("config: key %s: no icon %q (have: %s)", s, k.Icon, strings.Join(tile.IconNames(), ", "))
			}
			cfg.Keys[idx] = k
		}
	}
	valid := cfg.Actions[:0]
	for _, idx := range cfg.Actions {
		if _, taken := cfg.Keys[idx]; idx < 0 || idx >= keys || taken || slices.Contains(valid, idx) {
			logf("config: action key %d is out of range or used, ignored", idx)
			continue
		}
		valid = append(valid, idx)
	}
	cfg.Actions = valid
	slots := cfg.VMSlots[:0]
	for _, idx := range cfg.VMSlots {
		_, taken := cfg.Keys[idx]
		if idx < 0 || idx >= keys || taken || slices.Contains(cfg.Actions, idx) || slices.Contains(slots, idx) {
			logf("config: vm slot %d is out of range or used, ignored", idx)
			continue
		}
		slots = append(slots, idx)
	}
	cfg.VMSlots = slots
	for i, k := range cfg.VMs {
		if k.VM == 0 {
			logf("config: vms[%d] has no \"vm\", ignored", i)
		}
		if k.Icon != "" && tile.Icons[k.Icon] == nil {
			logf("config: vm %d: no icon %q (have: %s)", k.VM, k.Icon, strings.Join(tile.IconNames(), ", "))
		}
	}
	for i, s := range cfg.ActionsIdle {
		if s != "" && !stats[s] && s != "up" && s != "down" && s != "page" {
			logf("config: actions_idle: no stat %q", s)
			cfg.ActionsIdle[i] = ""
		}
	}
	return cfg, nil
}

func (c Config) vmids() []int {
	var ids []int
	for _, k := range c.VMs {
		if k.VM != 0 {
			ids = append(ids, k.VM)
		}
	}
	for _, k := range c.Keys {
		if k.VM != 0 {
			ids = append(ids, k.VM)
		}
	}
	return ids
}

// panelOptions are the panel settings for a deck with keys keys.
func (c Config) panelOptions(keys int) panel.Options {
	return panel.Options{
		Brightness:    c.Brightness,
		DimBrightness: c.DimBrightness,
		DimAfter:      time.Duration(c.DimAfterMinutes * float64(time.Minute)),
		HoldTime:      time.Duration(c.HoldSeconds * float64(time.Second)),
		Blank:         colBlank,
		OnExit: func(cv *tile.Canvas, key int) {
			if key == keys/2 {
				cv.Text(cv.Bounds().Inset(4), exitText(), tile.TextStyle{Size: 13, MinSize: 8, Color: tile.Muted})
			}
		},
		Logf: logf,
	}
}

func exitText() string {
	out, _ := exec.Command("systemctl", "is-system-running").Output()
	if strings.TrimSpace(string(out)) == "stopping" {
		return nodeName + "\nshutting\ndown"
	}
	return "pupitre\nstopped"
}

// previewDevice renders previews without a deck.
type previewDevice struct{ m streamdeck.Model }

func (d previewDevice) Model() streamdeck.Model              { return d.m }
func (previewDevice) SetImage(int, image.Image) error        { return nil }
func (previewDevice) SetBrightness(int) error                { return nil }
func (previewDevice) ReadKeys(time.Duration) ([]bool, error) { return nil, nil }

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	log.SetFlags(0)
	configPath := flag.String("config", "", "use only this config file (default: /etc/pupitre/config.json and /etc/pupitre/conf.d/*.json; for a non-root user, ~/.config/pupitre/config.json if it exists)")
	devicePath := flag.String("device", "", "hidraw node of the deck (default: first found)")
	preview := flag.String("preview", "", "render the panel to this PNG and exit")
	selectVM := flag.Int("select", 0, "preview: show this VM selected")
	previewPage := flag.Int("page", 1, "preview: show this page of VMs")
	webAddr := flag.String("web", "", "serve a simulated deck in the browser at this address (e.g. 127.0.0.1:8080); it mirrors the deck, or replaces it when there is none")
	modelName := flag.String("model", "mk2", "-web without a deck: the model to simulate (mk2, xl, mini, neo)")
	fake := flag.Bool("fake", false, "simulate Proxmox VMs in a temporary directory instead of using the host's")
	showVersion := flag.Bool("version", false, "print the version and exit")
	printCfg := flag.Bool("print-config", false, "print the files read and the effective config, then exit")
	checkCfg := flag.Bool("check", false, "check the config and exit (status 1 on any problem)")
	flag.Parse()
	if *showVersion {
		fmt.Println("pupitre", version)
		return
	}
	brands.Register()
	if *printCfg || *checkCfg {
		os.Exit(configCommand(*configPath, *modelName, *printCfg))
	}

	cleanup := func() {}
	fatal := func(err error) {
		cleanup()
		log.Fatal(err)
	}
	if *fake {
		var err error
		if cleanup, err = startFake(); err != nil {
			log.Fatal(err)
		}
		defer cleanup()
	}

	if *preview != "" {
		if err := renderPreview(*configPath, *preview, *selectVM, *previewPage); err != nil {
			fatal(err)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var sim *web.Deck
	if *webAddr != "" {
		pid, ok := simModels[strings.ToLower(*modelName)]
		if !ok {
			fatal(fmt.Errorf("-model: no model %q (have mk2, xl, mini, neo)", *modelName))
		}
		m, _ := streamdeck.LookupModel(pid)
		sim = web.NewDeck(m)
		stopWeb, err := serveWeb(*webAddr, sim)
		if err != nil {
			fatal(err)
		}
		defer stopWeb()
	}
	// The host state and the jobs outlive any one deck connection, so an
	// unplugged deck comes back showing the shutdown it left running.
	def := defaultConfig()
	host := newHost(def.NetIface)
	act := newActions(host, def)
	go sample(ctx, host, act)
	waiting := ""
	for ctx.Err() == nil {
		err := serve(ctx, *configPath, *devicePath, host, act, sim)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errDeckFound) {
			waiting = ""
			continue
		}
		if msg := err.Error(); msg != waiting {
			logf("%s; retrying", msg)
			waiting = msg
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

// simModels are the models -model offers, by USB product id.
var simModels = map[string]uint16{"mk2": 0x0080, "xl": 0x006c, "mini": 0x0090, "neo": 0x009a}

// serveWeb serves the simulated deck at addr until the returned stop is called.
func serveWeb(addr string, sim *web.Deck) (stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("-web: %w", err)
	}
	srv := &http.Server{Handler: sim, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("web preview: %v", err)
		}
	}()
	logf("web preview on http://%s", ln.Addr())
	if a, ok := ln.Addr().(*net.TCPAddr); ok && !a.IP.IsLoopback() {
		logf("web preview: anyone who can reach %s can start and stop the VMs", ln.Addr())
	}
	return func() {
		sim.Close() // ends the event streams, which Shutdown would wait for
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}, nil
}

// sample keeps the host and VM state fresh: everything every 2 s, and which
// VMs run every 500 ms while a job is under way.
func sample(ctx context.Context, host *Host, act *Actions) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var last time.Time
	for {
		if time.Since(last) >= 2*time.Second {
			host.sample(act.watched())
			act.refresh()
			last = time.Now()
		} else if act.busy() {
			act.refreshPIDs()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func openDeck(path string) (*streamdeck.Device, error) {
	if path != "" {
		return streamdeck.Open(path)
	}
	return streamdeck.OpenFirst()
}

// errDeckFound ends a run on the simulated deck alone when a real deck
// shows up, so the next run mirrors it.
var errDeckFound = errors.New("deck found")

// serve runs the panel on one deck until ctx ends or the deck goes away.
// The config is re-read when it changes; until one loads, key 0 says so.
// With sim, the panel also shows in the browser; when no deck can be
// opened it runs there alone until one can.
func serve(ctx context.Context, configPath, devicePath string, host *Host, act *Actions, sim *web.Deck) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var dev panel.Device
	where := "web preview"
	var found atomic.Bool
	real, err := openDeck(devicePath)
	switch {
	case err == nil:
		defer real.Close()
		if err := real.Reset(); err != nil {
			return err
		}
		dev, where = real, real.Path()
		if sim != nil {
			mirror := web.Mirror(real, sim)
			defer mirror.(io.Closer).Close() // before real.Close: stops reading it
			dev = mirror
		}
	case sim == nil:
		return err
	default:
		logf("no deck (%v): running on the web preview only", err)
		sim.Flush()
		dev = sim
		go func() {
			tick := time.NewTicker(3 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-tick.C:
				}
				if d, err := openDeck(devicePath); err == nil {
					d.Close()
					found.Store(true)
					cancel()
					return
				}
			}
		}()
	}
	m := dev.Model()
	p := panel.New(dev, defaultConfig().panelOptions(m.Keys))
	ui := newUI(p, host, act)

	cfgDone := make(chan struct{})
	defer func() { cancel(); <-cfgDone }()
	go func() {
		defer close(cfgDone)
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		stamp, loaded, failed := "", false, ""
		for {
			files := configFiles(configPath)
			if s := configStamp(files); !loaded || s != stamp {
				stamp = s
				if c, err := loadConfigFiles(files, m.Keys, logf); err != nil {
					if msg := err.Error(); msg != failed {
						logf("config not loaded: %v", err)
						failed = msg
						if !loaded {
							ui.showError(err)
						}
					}
				} else {
					act.configure(c)
					host.setIface(c.NetIface)
					p.SetOptions(c.panelOptions(m.Keys))
					ui.apply(c)
					logf("%s on %s: config %s loaded, %d VM slots, %d other keys", m, where, strings.Join(files, " + "), len(c.VMSlots), len(c.Keys))
					loaded, failed = true, ""
				}
			}
			if loaded {
				ui.refreshVMs()
			}
			p.Refresh()
			select {
			case <-runCtx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	err = p.Run(runCtx)
	if ctx.Err() != nil {
		dev.SetBrightness(20)
		return nil
	}
	if err == nil && found.Load() {
		return errDeckFound
	}
	return err
}

func renderPreview(configPath, out string, sel, page int) error {
	m, _ := streamdeck.LookupModel(0x0080)
	cfg, err := loadConfigFiles(configFiles(configPath), m.Keys, logf)
	if err != nil {
		return err
	}
	host := newHost(cfg.NetIface)
	act := newActions(host, cfg)
	p := panel.New(previewDevice{m}, cfg.panelOptions(m.Keys))
	ui := newUI(p, host, act)
	ui.apply(cfg)
	for i := 0; i < 3; i++ {
		if i > 0 {
			time.Sleep(time.Second)
		}
		host.sample(act.watched())
	}
	act.refresh()
	ui.turn(page - 1)
	if sel != 0 {
		ui.selectVM(sel)
	}
	img := tile.Grid(p.Render(time.Now()), m.Cols, 10, tile.Hex("#2b2b2b"))
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
