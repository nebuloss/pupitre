// Command sdtool lists, configures and demos Stream Decks.
//
//	sdtool list                      decks attached, with serial and firmware
//	sdtool brightness 40             set the backlight
//	sdtool reset                     blank the keys (logo)
//	sdtool image 3 cat.png           show an image on key 3
//	sdtool text 3 "Hello" [#1b3f73]  show text on key 3
//	sdtool demo                      live panel: clock, CPU graph, gauges, icons, press/hold
//	sdtool demo -preview demo.png -model xl   render the demo without a deck
//
// -device /dev/hidrawN picks a deck; the default is the first one found.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/streamdeck"
	"github.com/nebuloss/pupitre/tile"
)

var device = flag.String("device", "", "hidraw node of the deck (default: first found)")

func usage() {
	fmt.Fprintln(os.Stderr, `usage: sdtool [-device /dev/hidrawN] command [args]

commands:
  list                         list attached decks
  brightness PERCENT           set the backlight
  reset                        blank every key
  image KEY FILE               show a PNG, JPEG or GIF on a key
  text KEY TEXT [COLOUR]       show text on a key (colour like #1b3f73)
  icons                        show the built-in icons, a page at a time
  demo [-preview PNG] [-model NAME]  live demo panel, or render it to a PNG`)
	os.Exit(2)
}

func main() {
	flag.Usage = usage
	flag.Parse()
	if flag.NArg() == 0 {
		usage()
	}
	args := flag.Args()[1:]
	var err error
	switch flag.Arg(0) {
	case "list":
		err = list()
	case "brightness":
		err = withDeck(func(d *streamdeck.Device) error {
			if len(args) != 1 {
				usage()
			}
			n, err := strconv.Atoi(args[0])
			if err != nil {
				return err
			}
			return d.SetBrightness(n)
		})
	case "reset":
		err = withDeck(func(d *streamdeck.Device) error { return d.Reset() })
	case "image":
		err = withDeck(func(d *streamdeck.Device) error {
			if len(args) != 2 {
				usage()
			}
			key, err := keyArg(d, args[0])
			if err != nil {
				return err
			}
			img, err := loadImage(args[1])
			if err != nil {
				return err
			}
			c := tile.New(d.Model().KeySize)
			c.DrawImage(img, c.Bounds())
			return d.SetImage(key, c.Image())
		})
	case "text":
		err = withDeck(func(d *streamdeck.Device) error {
			if len(args) < 2 || len(args) > 3 {
				usage()
			}
			key, err := keyArg(d, args[0])
			if err != nil {
				return err
			}
			bg := tile.Grey
			if len(args) == 3 {
				if bg, err = tile.ParseHex(args[2]); err != nil {
					return err
				}
			}
			c := tile.New(d.Model().KeySize)
			panel.Label(strings.ReplaceAll(args[1], `\n`, "\n"), bg).Draw(c, panel.State{})
			return d.SetImage(key, c.Image())
		})
	case "icons":
		err = withDeck(icons)
	case "demo":
		err = demo(args)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sdtool:", err)
		os.Exit(1)
	}
}

func open() (*streamdeck.Device, error) {
	if *device != "" {
		return streamdeck.Open(*device)
	}
	return streamdeck.OpenFirst()
}

func withDeck(fn func(*streamdeck.Device) error) error {
	d, err := open()
	if err != nil {
		return err
	}
	defer d.Close()
	return fn(d)
}

func keyArg(d *streamdeck.Device, s string) (int, error) {
	k, err := strconv.Atoi(s)
	if err != nil || k < 0 || k >= d.Model().Keys {
		return 0, fmt.Errorf("key must be 0 to %d", d.Model().Keys-1)
	}
	return k, nil
}

func loadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}

func list() error {
	decks, err := streamdeck.Enumerate()
	if err != nil {
		return err
	}
	if len(decks) == 0 {
		fmt.Println("no Stream Deck found")
		return nil
	}
	for _, info := range decks {
		line := fmt.Sprintf("%s  %s  %d keys (%dx%d, %dpx %s)", info.Path, info.Model, info.Model.Keys,
			info.Model.Cols, info.Model.Rows, info.Model.KeySize, info.Model.Format)
		if d, err := streamdeck.Open(info.Path); err != nil {
			line += "  (" + err.Error() + ")"
		} else {
			serial, err1 := d.SerialNumber()
			fw, err2 := d.FirmwareVersion()
			d.Close()
			if err := errors.Join(err1, err2); err != nil {
				line += "  (" + err.Error() + ")"
			} else {
				line += fmt.Sprintf("  serial %s  firmware %s", serial, fw)
			}
		}
		fmt.Println(line)
	}
	return nil
}

// icons shows every built-in icon, one page at a time; Enter turns pages.
func icons(d *streamdeck.Device) error {
	names := tile.IconNames()
	m := d.Model()
	in := bufio.NewReader(os.Stdin)
	for start := 0; start < len(names); start += m.Keys {
		for k := 0; k < m.Keys; k++ {
			c := tile.New(m.KeySize)
			c.Fill(tile.Panel)
			if i := start + k; i < len(names) {
				n := m.KeySize
				c.Icon(tile.Icons[names[i]], tile.Box(n/4, n/12, n/2, n/2), tile.White)
				c.Text(tile.Box(2, n*2/3, n-4, n/4), names[i], tile.TextStyle{Font: tile.Regular, Size: float64(n) / 6, MinSize: 7, Color: tile.Muted})
			}
			if err := d.SetImage(k, c.Image()); err != nil {
				return err
			}
		}
		if start+m.Keys < len(names) {
			fmt.Printf("icons %d-%d of %d; Enter for more ", start+1, min(start+m.Keys, len(names)), len(names))
			in.ReadString('\n')
		}
	}
	return nil
}

// nullDevice lets the demo render previews without a deck.
type nullDevice struct{ m streamdeck.Model }

func (n nullDevice) Model() streamdeck.Model              { return n.m }
func (nullDevice) SetImage(int, image.Image) error        { return nil }
func (nullDevice) SetBrightness(int) error                { return nil }
func (nullDevice) ReadKeys(time.Duration) ([]bool, error) { return nil, nil }

func findModel(name string) (streamdeck.Model, error) {
	name = strings.ToLower(strings.NewReplacer(".", "", " ", "").Replace(name))
	for _, m := range streamdeck.Models() {
		if strings.Contains(strings.ToLower(strings.NewReplacer(".", "", " ", "").Replace(m.Name)), name) {
			return m, nil
		}
	}
	return streamdeck.Model{}, fmt.Errorf("no model matches %q", name)
}

func demo(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ExitOnError)
	preview := fs.String("preview", "", "render to this PNG instead of running on a deck")
	modelName := fs.String("model", "mk2", "model for -preview (mk2, xl, mini, neo...)")
	fs.Parse(args)

	var dev panel.Device
	if *preview != "" {
		m, err := findModel(*modelName)
		if err != nil {
			return err
		}
		dev = nullDevice{m}
	} else {
		d, err := open()
		if err != nil {
			return err
		}
		defer d.Close()
		dev = d
		fmt.Printf("%s on %s; Ctrl-C to stop\n", d.Model(), d.Path())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	p := panel.New(dev, panel.Options{
		DimAfter: 5 * time.Minute,
		OnExit: func(c *tile.Canvas, k int) {
			if k == dev.Model().Keys/2 {
				c.Text(c.Bounds(), "bye", tile.TextStyle{Color: tile.Muted})
			}
		},
		Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) },
	})
	cpu := tile.NewHistory(dev.Model().KeySize - 12)
	go sampleCPU(ctx, cpu, p, *preview != "")
	for i, k := range demoKeys(p, cpu) {
		if i < dev.Model().Keys {
			p.Set(i, k)
		}
	}

	if *preview != "" {
		img := tile.Grid(p.Render(time.Now()), dev.Model().Cols, 10, tile.Hex("#2b2b2b"))
		f, err := os.Create(*preview)
		if err != nil {
			return err
		}
		defer f.Close()
		return png.Encode(f, img)
	}
	return p.Run(ctx)
}

func demoKeys(p *panel.Panel, cpu *tile.History) []*panel.Key {
	var presses, level atomic.Int64
	var on atomic.Bool
	var lastPress atomic.Int64 // milliseconds
	level.Store(50)
	icon := 0
	names := tile.IconNames()

	clock := &panel.Key{Draw: func(c *tile.Canvas, s panel.State) {
		n := c.Size()
		c.Fill(tile.Panel)
		c.Text(tile.Box(0, n/8, n, n/2), s.Now.Format("15:04"), tile.TextStyle{Size: float64(n) / 3.6, MinSize: 8})
		c.Text(tile.Box(0, n*9/16, n, n/4), s.Now.Format("Mon 2"), tile.TextStyle{Font: tile.Regular, Size: float64(n) / 6.5, Color: tile.Muted})
		// seconds ring
		c.Gauge(c.Bounds().Inset(2), float64(s.Now.Second())/60, tile.Hex("#5b8def"), tile.GaugeStyle{Sweep: 360, Width: 2, Track: tile.Panel})
	}}
	counter := panel.Label("", tile.Blue)
	counter.Draw = func(c *tile.Canvas, s panel.State) {
		bg := tile.Blue
		if s.Pressed {
			bg = tile.Mix(tile.Blue, tile.White, 0.25)
		}
		c.Fill(bg)
		n := c.Size()
		c.Text(tile.Box(0, n/10, n, n/2), strconv.FormatInt(presses.Load(), 10), tile.TextStyle{Size: float64(n) / 3, MinSize: 8})
		caption := "tap 2tap hold"
		if ms := lastPress.Load(); ms > 0 {
			caption = fmt.Sprintf("last %dms", ms)
		}
		c.Text(tile.Box(2, n*3/5, n-4, n/4), caption, tile.TextStyle{Font: tile.Regular, Size: float64(n) / 6.5, MinSize: 7, Color: tile.Dim})
	}
	// tap: +1, double tap: +10, hold: back to 0; shows how long the last press was
	counter.OnPress = func() { presses.Add(1) }
	counter.OnDoubleTap = func() { presses.Add(10) }
	counter.Holds = []panel.Hold{{After: 1500 * time.Millisecond, Label: "reset", Do: func() { presses.Store(0) }}}
	counter.OnRelease = func(pr panel.Press) { lastPress.Store(pr.Duration.Milliseconds()) }

	graph := panel.Graph(cpu, func(v float64, ok bool) string {
		if !ok {
			return "CPU"
		}
		return fmt.Sprintf("CPU %.0f%%", v)
	}, tile.GraphStyle{Min: 0, Max: 100})
	gauge := panel.Gauge("CPU", func() panel.Value {
		v, _ := cpu.Last()
		return panel.Value{Text: fmt.Sprintf("%.0f%%", v), Frac: v / 100, Color: tile.Level(v, 60, 85)}
	})
	ram := panel.Stat("RAM", func() panel.Value {
		used, total := memory()
		if total == 0 {
			return panel.Value{Text: "?", Frac: -1}
		}
		f := used / total
		return panel.Value{Text: fmt.Sprintf("%.0f/%.0fG", used/(1<<30), total/(1<<30)), Detail: fmt.Sprintf("%.0f%% used", f*100), Frac: f, Color: tile.Level(f, 0.75, 0.9)}
	})
	power := panel.IconLabel(tile.Icons["power"], tile.Grey, nil)
	power.Draw = func(c *tile.Canvas, s panel.State) {
		bg, label := tile.Grey, "off"
		if on.Load() {
			bg, label = tile.Green, "on"
		}
		if s.Holding {
			bg = tile.Blue
		}
		panel.IconLabel(tile.Icons["power"], bg, func() string { return label }).Draw(c, s)
	}
	// two hold levels: release after 1 s toggles, keep holding 3 s to force off
	power.Holds = []panel.Hold{
		{After: time.Second, Label: "toggle", Do: func() { on.Store(!on.Load()) }},
		{After: 3 * time.Second, Label: "force off", Do: func() { on.Store(false) }},
	}
	// auto-repeat: hold to keep stepping, like a volume key
	step := func(icon string, delta int64) *panel.Key {
		return &panel.Key{
			Draw: func(c *tile.Canvas, s panel.State) {
				n := c.Size()
				bg := tile.Grey
				if s.Pressed {
					bg = tile.Mix(tile.Grey, tile.White, 0.2)
				}
				c.Fill(bg)
				c.Icon(tile.Icons[icon], tile.Box(n/4, n/12, n/2, n/2), tile.White)
				v := level.Load()
				c.Text(tile.Box(0, n*7/12, n, n/5), strconv.FormatInt(v, 10), tile.TextStyle{Size: float64(n) / 6})
				c.Bar(tile.Box(n/8, n-n/7, n-n/4, n/14+1), float64(v)/100, tile.Good, tile.BarStyle{})
			},
			OnPress: func() { level.Store(max(0, min(100, level.Load()+delta))) },
			Repeat:  80 * time.Millisecond,
		}
	}
	browse := &panel.Key{
		Draw: func(c *tile.Canvas, s panel.State) {
			panel.IconLabel(tile.Icons[names[icon]], tile.Purple, func() string { return names[icon] }).Draw(c, s)
		},
		OnPress: func() { icon = (icon + 1) % len(names); p.Refresh() },
	}
	wave := &panel.Key{Draw: func(c *tile.Canvas, s panel.State) {
		c.Fill(tile.Panel)
		vals := make([]float64, 24)
		t := float64(s.Now.UnixMilli()) / 1000
		for i := range vals {
			vals[i] = 50 + 45*math.Sin(t+float64(i)/3)
		}
		n := c.Size()
		c.Columns(tile.Box(n/12, n/12, n-n/6, n-n/6), vals, tile.GraphStyle{Min: 0, Max: 100, Color: tile.Hex("#5b8def")})
	}}

	keys := []*panel.Key{clock, counter, graph, gauge, ram, power, browse, wave, step("minus", -1), step("plus", 1)}
	for _, name := range []string{"play", "pause", "restart", "sun", "gear"} {
		keys = append(keys, panel.IconLabel(tile.Icons[name], tile.Grey, nil))
	}
	return keys
}

// sampleCPU pushes the host's CPU use once a second (a fake wave when
// preview is set or /proc is missing).
func sampleCPU(ctx context.Context, h *tile.History, p *panel.Panel, preview bool) {
	if preview {
		for i := range h.Cap() {
			h.Push(35 + 25*math.Sin(float64(i)/5) + 10*math.Sin(float64(i)/1.7))
		}
		return
	}
	var prevIdle, prevTotal uint64
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if idle, total, ok := procStat(); ok {
			if prevTotal != 0 && total > prevTotal {
				h.Push(100 * (1 - float64(idle-prevIdle)/float64(total-prevTotal)))
				p.Refresh()
			}
			prevIdle, prevTotal = idle, total
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func procStat() (idle, total uint64, ok bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(line)
	if len(fields) < 8 {
		return 0, 0, false
	}
	for i, f := range fields[1:8] {
		v, _ := strconv.ParseUint(f, 10, 64)
		total += v
		if i == 3 || i == 4 {
			idle += v
		}
	}
	return idle, total, true
}

func memory() (used, total float64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	vals := map[string]float64{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) > 0 {
			n, _ := strconv.ParseFloat(f[0], 64)
			vals[k] = n * 1024
		}
	}
	return vals["MemTotal"] - vals["MemAvailable"], vals["MemTotal"]
}
