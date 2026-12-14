package main

import (
	"fmt"
	"image/color"
	"math"
	"strconv"
	"time"

	"github.com/nebuloss/pupitre/tile"
)

// statView is what a stat key shows. Value and Unit are drawn side by side,
// the unit smaller ("56" "°C", "20" "/92G").
type statView struct {
	icon        string
	title       string
	value, unit string
	detail      string
	level       float64     // 0 normal, 1 warning, 2 critical: colours the key
	col         color.Color // icon, graph and first bar segment
	// bottom of the key: a live history, or else bar segments
	series     []float64
	smin, smax float64 // series scale; equal means autoscale
	segs       []tile.Segment
	// page and pages show which of several readings this is (temperature
	// sensors); pages <= 1 shows nothing
	page, pages int
	// tag is a short note at the top right when there are no pages ("6000")
	tag string
}

// levelOf is how bad v is against two thresholds: 0, 1 or 2.
func levelOf(v, warn, crit float64) float64 {
	switch tile.Level(v, warn, crit) {
	case tile.Bad:
		return 2
	case tile.Warn:
		return 1
	default:
		return 0
	}
}

// statColours are a stat key's background, its line colour (icon, graph,
// bar) and a second bar colour, by level. Critical keys pulse.
func statColours(level float64, frame int) (bg, line, second color.Color) {
	switch {
	case level >= 2:
		bg = colStatBad
		if frame%2 == 1 {
			bg = colStatBadLit
		}
		return bg, tile.White, tile.Hex("#fecaca")
	case level >= 1:
		return colStatWarn, tile.White, tile.Hex("#fde68a")
	}
	return colStat, colStatLine, colDetailLine
}

// statView describes stat k; graph asks for its history where it has one
// shown only as a graph (RAM).
func (u *UI) statView(k KeyConfig, sensor int, graph bool) statView {
	h := u.host.snap()
	const gib = 1 << 30
	v := statView{}
	switch k.Stat {
	case "cpu":
		v.icon, v.title = "cpu", "CPU"
		v.value, v.unit = fmt.Sprintf("%.0f", h.cpu), "%"
		v.detail = fmt.Sprintf("load %.1f", h.load)
		v.level = levelOf(h.cpu, 60, 85)
		v.series, v.smin, v.smax = u.host.history["cpu"].Values(), 0, 100
	case "ram":
		f := 0.0
		if h.memTotal > 0 {
			f = h.memUsed / h.memTotal
		}
		v.icon, v.title = "memory", "RAM"
		v.value, v.unit = fmt.Sprintf("%.0f", h.memUsed/gib), fmt.Sprintf("/%.0fG", h.memTotal/gib)
		v.detail = fmt.Sprintf("ARC %.0fG", h.arc/gib)
		if r := u.host.ram; r.speed > 0 {
			v.title, v.tag = "RAM", strconv.Itoa(r.speed)
			if r.kind != "" {
				v.title = r.kind
			}
		}
		v.level = levelOf(f, 0.75, 0.9)
		if h.memTotal > 0 {
			v.segs = []tile.Segment{{Value: f}, {Value: h.arc / h.memTotal}}
		}
		if graph {
			v.series, v.smin, v.smax = u.host.history["ram"].Values(), 0, 100
		}
	case "temp":
		v.icon, v.title, v.value = "thermometer", "TEMP", "?"
		// a sensor above its critical temperature shows instead of the one
		// picked, so the alert is seen
		if r, ok := u.host.sensorAt(sensor); ok && !(r.value > r.crit) {
			for i := range u.host.sensorCount() {
				if o, _ := u.host.sensorAt(i); o.value > o.crit {
					sensor = i
					break
				}
			}
		}
		if r, ok := u.host.sensorAt(sensor); ok {
			v.pages = u.host.sensorCount()
			v.page = ((sensor % v.pages) + v.pages) % v.pages
			v.title = r.name
			if r.value == r.value {
				v.value, v.unit = fmt.Sprintf("%.0f", r.value), "°C"
				v.level = levelOf(r.value, r.warn, r.crit)
			}
			if len(r.history) > 1 {
				v.detail = fmt.Sprintf("max %.0f", maxOf(r.history))
			}
			v.series, v.smin, v.smax = r.history, 20, r.crit+5
		}
	case "net":
		v.icon, v.title = "network", "NET"
		v.value, v.unit = fmtSize(h.rx+h.tx), "B/s"
		v.detail = "↓" + fmtSize(h.rx) + " ↑" + fmtSize(h.tx)
		v.series = u.host.history["net"].Values()
	case "zfs":
		v.icon, v.title, v.value = "disk", "ZFS", "?"
		var best *pool
		for i := range h.pools {
			p := &h.pools[i]
			if (k.Pool == "" || p.name == k.Pool) && (best == nil || p.size > best.size) {
				best = p
			}
		}
		if best != nil && best.size > 0 {
			f := float64(best.alloc) / float64(best.size)
			v.title = best.name
			v.value, v.unit = fmt.Sprintf("%.0f", f*100), "%"
			v.detail = fmtSize(float64(best.alloc)) + "/" + fmtSize(float64(best.size))
			v.level = levelOf(f, 0.8, 0.9)
			if best.health != "ONLINE" {
				v.value, v.unit, v.level = best.health, "", 2
			}
			v.segs = []tile.Segment{{Value: f}}
		}
	case "vms":
		f := 0.0
		if h.memTotal > 0 {
			f = h.allocated / h.memTotal
		}
		v.icon, v.title = "server", "VMs on"
		v.value = fmt.Sprint(h.running)
		if total := u.act.snapshot().count; total > 0 {
			v.unit = fmt.Sprintf("/%d", total)
		}
		v.detail = fmt.Sprintf("%.0fG given", h.allocated/gib)
		v.level = levelOf(f, 0.75, 0.9)
		v.segs = []tile.Segment{{Value: f}}
	case "clock":
		now := time.Now()
		v.icon, v.title = "clock", nodeName
		v.value = now.Format("15:04")
		v.detail = now.Format("Mon 2 Jan")
		v.segs = []tile.Segment{{Value: float64(now.Second()) / 60}}
	case "uptime":
		v.icon, v.title = "clock", "UPTIME"
		v.value = fmtDuration(h.uptime)
		v.detail = fmt.Sprintf("load %.1f", h.load)
	}
	_, line, second := statColours(v.level, 0)
	v.col = line
	for i := range v.segs {
		v.segs[i].Color = v.col
		if i > 0 {
			v.segs[i].Color = second
		}
	}
	return v
}

// valueUnit draws a big value followed by a smaller unit, centred, on a
// shared baseline, shrinking both if they do not fit.
func valueUnit(c *tile.Canvas, top, height int, value, unit string, size float64) {
	n := c.Size()
	width := float64(n - 8)
	us := size * 0.45
	for size > 9 {
		us = math.Max(8, size*0.45)
		if tile.MeasureText(tile.Bold, size, value)+tile.MeasureText(tile.Medium, us, unit) <= width {
			break
		}
		size -= 0.5
	}
	vw := tile.MeasureText(tile.Bold, size, value)
	uw := tile.MeasureText(tile.Medium, us, unit)
	x := (float64(n) - vw - uw) / 2
	bigDesc := float64(tile.Bold.Metrics(size).Descent) / 64
	smallDesc := float64(tile.Medium.Metrics(us).Descent) / 64
	c.Text(tile.Box(int(x), top, int(math.Ceil(vw))+1, height), value, tile.TextStyle{Size: size, VAlign: tile.Bottom, Align: tile.Left})
	if unit != "" {
		lift := int(math.Round(bigDesc - smallDesc))
		c.Text(tile.Box(int(x+vw)+1, top, int(math.Ceil(uw))+2, height-lift), unit,
			tile.TextStyle{Font: tile.Medium, Size: us, VAlign: tile.Bottom, Align: tile.Left, Color: tile.Alpha(tile.White, 0.85)})
	}
}

func (u *UI) drawStat(c *tile.Canvas, k KeyConfig, graph bool, sensor int, now time.Time) {
	v := u.statView(k, sensor, graph)
	n := c.Size()
	f := float64(n) / 72
	s := func(px int) int { return int(math.Round(float64(px) * f)) }
	bg, line, _ := statColours(v.level, frameOf(now))
	c.Fill(bg)

	// Header: icon and title; with several readings (sensors), which one
	// this is ("2/8") on the right. In graph mode the value takes the
	// title's place.
	c.Icon(tile.Icons[v.icon], tile.Box(s(4), s(3), s(14), s(14)), line)
	titleW := n - s(23)
	pos := v.tag
	if v.pages > 1 {
		pos = fmt.Sprintf("%d/%d", v.page+1, v.pages)
	}
	if pos != "" {
		c.Text(tile.Box(s(21), s(2), n-s(24), s(16)), pos,
			tile.TextStyle{Font: tile.Medium, Size: 10 * f, MinSize: 6, Align: tile.Right, Color: tile.Alpha(tile.White, 0.8)})
		titleW -= int(tile.MeasureText(tile.Medium, 10*f, pos)) + s(3)
	}
	if graph && v.series != nil {
		c.Text(tile.Box(s(21), s(2), titleW, s(16)), v.value+v.unit,
			tile.TextStyle{Size: 13 * f, MinSize: 7, Align: tile.Left})
	} else {
		c.Text(tile.Box(s(21), s(2), titleW, s(16)), v.title,
			tile.TextStyle{Size: 13 * f, MinSize: 7, Align: tile.Left, Color: tile.Alpha(tile.White, 0.9)})
	}

	gs := tile.GraphStyle{Min: v.smin, Max: v.smax, Color: line, Fill: tile.Alpha(line, 0.3), Slots: graphSamples, LineWidth: 1.5 * f}
	if graph && v.series != nil {
		gs.Baseline = tile.Alpha(tile.Black, 0.35)
		if len(v.series) > 1 {
			c.Text(tile.Box(s(5), s(18), n-s(10), s(11)), "max "+fmtStat(k.Stat, maxOf(v.series)),
				tile.TextStyle{Font: tile.Medium, Size: 9 * f, MinSize: 6, Align: tile.Left, Color: tile.Alpha(tile.White, 0.85)})
		}
		c.Sparkline(tile.Box(s(4), s(30), n-s(8), n-s(34)), v.series, gs)
		return
	}

	valueUnit(c, s(17), s(30), v.value, v.unit, 32*f)
	if v.detail != "" {
		c.Text(tile.Box(s(2), s(46), n-s(4), s(12)), v.detail,
			tile.TextStyle{Font: tile.Medium, Size: 11 * f, MinSize: 7, Color: tile.Alpha(tile.White, 0.85)})
	}
	switch {
	case v.series != nil:
		c.Sparkline(tile.Box(s(3), s(58), n-s(6), s(12)), v.series, gs)
	case v.segs != nil:
		c.StackedBar(tile.Box(s(5), s(60), n-s(10), s(8)), v.segs, tile.BarStyle{Track: tile.Alpha(tile.Black, 0.35)})
	}
}

// drawVMStat draws stat key stat ("cpu", "ram" or "temp") for VM id while
// it is selected: its CPU with a history, its resident memory against what
// it was given, and its uptime or lock with its last backup.
func (u *UI) drawVMStat(c *tile.Canvas, id int, stat string, now time.Time) {
	n := c.Size()
	f := float64(n) / 72
	s := func(px int) int { return int(math.Round(float64(px) * f)) }
	snap := u.act.snapshot()
	conf := snap.conf(id)
	d := u.host.vmDetail(id)
	running := snap.isRunning(id)
	const gib = 1 << 30
	var icon, title, value, unit, detail string
	var series []float64
	bar := -1.0
	switch stat {
	case "cpu":
		icon, title, value = "cpu", fmt.Sprintf("CPU %dc", conf.cpus()), "off"
		if running {
			value = "…"
			if d.cpuOK {
				value, unit = fmt.Sprintf("%.0f", d.cpu), "%"
			}
		}
		detail = fmt.Sprintf("host %.0f%%", d.hostCPU)
		series = d.history
	case "ram":
		mem := float64(conf.memoryMiB) * (1 << 20)
		icon, title, bar = "memory", "RAM", 0
		value, detail = "off", fmt.Sprintf("%.0fG given", mem/gib)
		if running && d.rssOK && mem > 0 {
			bar = min(1, d.rss/mem)
			value, unit = fmt.Sprintf("%.1f", d.rss/gib), fmt.Sprintf("/%.0fG", mem/gib)
			detail = fmt.Sprintf("%.0f%% resident", bar*100)
		}
	default:
		icon, title, value = "clock", "UPTIME", "off"
		if running && d.upOK {
			value = fmtDuration(d.uptime)
		}
		if st := u.act.state(id); lockedStates[st] {
			icon, title, value = "lock", "BUSY", st
		} else if conf.lock != "" {
			icon, title, value = "lock", "LOCK", conf.lock
		}
		detail = fmt.Sprintf("VM %d", id)
		if !d.backup.IsZero() {
			detail = "backup " + fmtDuration(now.Sub(d.backup).Seconds()) + " ago"
		}
	}
	c.Fill(colDetail)
	c.FillRect(tile.Box(0, 0, n, s(13)), tile.Alpha(tile.Black, 0.35))
	c.Text(tile.Box(2, 0, n-4, s(13)), u.name(snap, id), tile.TextStyle{Font: tile.Medium, Size: 10 * f, MinSize: 7})
	c.Icon(tile.Icons[icon], tile.Box(s(4), s(15), s(12), s(12)), colDetailLine)
	c.Text(tile.Box(s(19), s(14), n-s(21), s(14)), title, tile.TextStyle{Size: 11 * f, MinSize: 7, Align: tile.Left, Color: tile.Alpha(tile.White, 0.85)})
	valueUnit(c, s(27), s(21), value, unit, 22*f)
	c.Text(tile.Box(s(2), s(48), n-s(4), s(11)), detail, tile.TextStyle{Font: tile.Medium, Size: 10 * f, MinSize: 7, Color: tile.Alpha(tile.White, 0.85)})
	switch {
	case series != nil:
		c.Sparkline(tile.Box(s(3), s(59), n-s(6), s(11)), series,
			tile.GraphStyle{Min: 0, Max: 100, Color: colDetailLine, Fill: tile.Alpha(colDetailLine, 0.3), Slots: graphSamples, LineWidth: 1.5 * f})
	case bar >= 0:
		c.Bar(tile.Box(s(5), s(61), n-s(10), s(7)), bar, colDetailLine, tile.BarStyle{Track: tile.Alpha(tile.Black, 0.35)})
	}
}

func maxOf(vals []float64) float64 {
	m := math.Inf(-1)
	for _, v := range vals {
		m = math.Max(m, v)
	}
	return m
}

func fmtStat(stat string, v float64) string {
	switch stat {
	case "cpu", "ram":
		return fmt.Sprintf("%.0f%%", v)
	case "temp":
		return fmt.Sprintf("%.0f°C", v)
	case "net":
		return fmtSize(v) + "/s"
	}
	return fmt.Sprintf("%.0f", v)
}
