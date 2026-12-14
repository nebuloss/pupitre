package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebuloss/pupitre/panel"
	"github.com/nebuloss/pupitre/tile"
)

// Paging: the VMs fill the VM slots page by page. While no VM is selected
// the action column shows up, page and down keys to move through pages.

// guessIcon picks an icon for a VM from its name and tags.
func guessIcon(name, tags string) string {
	s := strings.ToLower(name + " " + tags)
	for _, m := range []struct{ needle, icon string }{
		{"arch", "arch"}, {"win", "windows"}, {"android", "android"}, {"zeeos", "zeetim"},
		{"organ", "organ"}, {"bourdon", "organ"}, {"router", "server"}, {"build", "server"},
	} {
		if strings.Contains(s, m.needle) {
			return m.icon
		}
	}
	return "monitor"
}

// listVMs returns the VMs to page through: the configured ones, then (with
// vms_auto) the host's other VMs by id, templates left out.
func listVMs(cfg Config) []KeyConfig {
	var out []KeyConfig
	if cfg.HostKey {
		out = append(out, hostKey())
	}
	seen := map[int]bool{}
	for _, k := range cfg.Keys {
		if k.VM != 0 {
			seen[k.VM] = true // already on a fixed key
		}
	}
	for _, k := range cfg.VMs {
		if k.VM != 0 && !seen[k.VM] {
			out = append(out, k)
			seen[k.VM] = true
		}
	}
	if !cfg.AutoVMs {
		return out
	}
	confs, _ := filepath.Glob(qemuConf + "/*.conf")
	var ids []int
	for _, p := range confs {
		id, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(p), ".conf"))
		if err == nil && !seen[id] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		c := vmConf(id)
		if c.template || c.missing {
			continue
		}
		out = append(out, KeyConfig{VM: id, Label: c.name, Icon: guessIcon(c.name, c.tags)})
	}
	return out
}

// refreshVMs re-reads the VM list (VMs come and go) and redraws if it
// changed. A change drops the selection, since the keys moved under it.
// It runs every couple of seconds, so it also looks for new alerts.
func (u *UI) refreshVMs() {
	defer u.checkAlerts()
	cfg := u.config()
	list := listVMs(cfg)
	u.mu.Lock()
	changed := !slices.Equal(list, u.vms)
	if changed {
		u.vms = list
		u.selected = 0
		if pages := u.pagesLocked(); u.page >= pages {
			u.page = pages - 1
		}
	}
	u.mu.Unlock()
	watch := cfg.vmids()
	for _, k := range list {
		if k.VM > 0 {
			watch = append(watch, k.VM)
		}
	}
	u.act.setWatch(watch)
	if changed {
		u.p.Refresh()
	}
}

func (u *UI) pagesLocked() int {
	per := len(u.cfg.VMSlots)
	if per == 0 || len(u.vms) == 0 {
		return 1
	}
	return (len(u.vms) + per - 1) / per
}

func (u *UI) pages() (page, pages int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.page, u.pagesLocked()
}

// turn moves by delta pages, wrapping around, and drops any selection.
func (u *UI) turn(delta int) {
	u.mu.Lock()
	pages := u.pagesLocked()
	u.page = ((u.page+delta)%pages + pages) % pages
	u.selected = 0
	until := u.now().Add(300 * time.Millisecond)
	if delta < 0 {
		u.flashUp = until
	} else if delta > 0 {
		u.flashDown = until
	}
	u.mu.Unlock()
	u.p.Refresh()
	// redraw when the flash ends
	time.AfterFunc(320*time.Millisecond, u.p.Refresh)
}

// vmAt is the VM in VM slot i on the current page.
func (u *UI) vmAt(i int) (KeyConfig, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	j := u.page*len(u.cfg.VMSlots) + i
	if j < 0 || j >= len(u.vms) {
		return KeyConfig{}, false
	}
	return u.vms[j], true
}

// slotKey is VM slot i. A tap selects the VM the key showed, even if the
// page or the list changed while it was down.
func (u *UI) slotKey(i int) *panel.Key {
	return &panel.Key{
		Draw: func(c *tile.Canvas, s panel.State) {
			k, ok := u.vmAt(i)
			if !s.Pressed {
				u.mu.Lock()
				u.slotVM[i] = k.VM
				u.mu.Unlock()
			}
			if !ok {
				// a free place on a part-filled page: a greyed VM outline
				n := c.Size()
				f := float64(n) / 72
				c.Fill(colGhost)
				c.StrokeRoundRect(tile.Box(n*8/72, n*8/72, n*56/72, n*56/72), 8*f, 2*f, tile.Alpha(tile.White, 0.22))
				c.Icon(tile.Icons["monitor"], tile.Box(n*22/72, n*20/72, n*28/72, n*28/72), tile.Alpha(tile.White, 0.30))
				return
			}
			drawVM(c, u.vmView(k, s.Now))
		},
		OnPress: func() {
			u.mu.Lock()
			id := u.slotVM[i]
			u.mu.Unlock()
			if id != 0 {
				u.tapVM(id)
			}
		},
	}
}

// drawNav draws the idle "up", "down" and "page" keys.
func (u *UI) drawNav(c *tile.Canvas, what string, s panel.State) {
	page, pages := u.pages()
	n := c.Size()
	px := func(v int) int { return v * n / 72 }
	switch what {
	case "page":
		// How many VMs are running, out of how many there are.
		h := u.host.snap()
		vms := u.act.snapshot()
		c.Fill(colStat)
		on := colStatLine
		if len(vms.running) == 0 {
			on = tile.Alpha(tile.White, 0.5)
		}
		c.Icon(tile.Icons["play"], tile.Box(px(4), px(3), px(14), px(14)), on)
		c.Text(tile.Box(px(21), px(2), n-px(23), px(16)), "running",
			tile.TextStyle{Size: float64(n) * 13 / 72, MinSize: 7, Align: tile.Left, Color: tile.Alpha(tile.White, 0.9)})
		unit := ""
		if vms.count > 0 {
			unit = fmt.Sprintf("/%d", vms.count)
		}
		valueUnit(c, px(17), px(30), strconv.Itoa(len(vms.running)), unit, float64(px(32)))
		c.Text(tile.Box(px(2), px(46), n-px(4), px(12)), fmt.Sprintf("%.0fG · %s", h.allocated/(1<<30), s.Now.Format("15:04")),
			tile.TextStyle{Font: tile.Medium, Size: float64(n) * 11 / 72, MinSize: 7, Color: tile.Alpha(tile.White, 0.85)})
		// with several pages, a dot per page, the current one lit
		if pages > 1 {
			dot, gap := float64(px(5)), float64(px(4))
			shown := min(pages, 8)
			x := (float64(n) - float64(shown)*dot - float64(shown-1)*gap) / 2
			for i := range shown {
				col := tile.Alpha(tile.White, 0.3)
				if i == page {
					col = tile.White
				}
				c.Circle(x+dot/2+float64(i)*(dot+gap), float64(px(64)), dot/2, col)
			}
		}
	case "up", "down":
		// A bold white chevron on blue. Pages wrap around (past the last
		// comes the first), so the arrows always work.
		col := tile.White
		u.mu.Lock()
		flash := u.flashUp
		if what == "down" {
			flash = u.flashDown
		}
		u.mu.Unlock()
		if s.Pressed || s.Now.Before(flash) {
			c.Fill(colNavLit)
		} else {
			c.Fill(colNav)
		}
		f := float64(n) / 72
		dir := -1.0 // up
		if what == "down" {
			dir = 1
		}
		cx, cy := float64(n)/2, float64(n)/2
		tip := cy + dir*10*f
		c.Polyline([]tile.Point{{X: cx - 18*f, Y: tip - dir*18*f}, {X: cx, Y: tip}, {X: cx + 18*f, Y: tip - dir*18*f}}, 7*f, col)
		if what == "up" && pages > 1 {
			c.Text(tile.Box(0, px(56), n, px(12)), fmt.Sprintf("page %d/%d", page+1, pages),
				tile.TextStyle{Font: tile.Medium, Size: 10 * f, MinSize: 7, Color: tile.Alpha(tile.White, 0.8)})
		}
	}
}
