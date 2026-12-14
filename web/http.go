package web

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed page.html
var page []byte

// heartbeat keeps idle event streams from being cut by proxies, and lets a
// stream notice a client that went away.
var heartbeat = 15 * time.Second

// ModelInfo is what GET /model returns.
type ModelInfo struct {
	Name    string `json:"name"`
	Keys    int    `json:"keys"`
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
	KeySize int    `json:"keySize"`
}

// event is one Server-Sent Event: what changed since the client's version.
// Keys maps a key index to its PNG in base64 ("" for a black key).
type event struct {
	Version    string            `json:"version"`
	Model      *ModelInfo        `json:"model,omitempty"`
	Brightness *int              `json:"brightness,omitempty"`
	Pressed    []bool            `json:"pressed,omitempty"`
	Keys       map[string]string `json:"keys,omitempty"`
}

func (d *Deck) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(page)
	})
	mux.HandleFunc("GET /model", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, d.info())
	})
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		st := struct {
			Version    uint64 `json:"version"`
			Brightness int    `json:"brightness"`
			Pressed    []bool `json:"pressed"`
		}{d.version, d.brightness, append([]bool(nil), d.down...)}
		d.mu.Unlock()
		writeJSON(w, st)
	})
	mux.HandleFunc("GET /snapshot.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		png.Encode(w, d.Snapshot())
	})
	mux.HandleFunc("POST /press", func(w http.ResponseWriter, r *http.Request) {
		key, err := strconv.Atoi(r.FormValue("key"))
		down := r.FormValue("down")
		if err != nil || (down != "1" && down != "0") {
			http.Error(w, "want key=N and down=1 or down=0", http.StatusBadRequest)
			return
		}
		if err := d.Press(key, down == "1"); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /release", func(w http.ResponseWriter, r *http.Request) {
		d.ReleaseAll()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /events", d.events)
	return mux
}

// ServeHTTP serves the page and its endpoints:
//
//	GET  /              the simulator page
//	GET  /events        Server-Sent Events: changed keys, brightness, presses
//	GET  /model         the model as JSON (ModelInfo)
//	GET  /state         version, brightness and keys down, as JSON
//	GET  /snapshot.png  every key in the model's grid
//	POST /press         key=N&down=1|0 puts a key down or up
//	POST /release       lets go of every key
func (d *Deck) ServeHTTP(w http.ResponseWriter, r *http.Request) { d.mux.ServeHTTP(w, r) }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (d *Deck) info() ModelInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.infoLocked()
}

func (d *Deck) infoLocked() ModelInfo {
	m := d.model
	return ModelInfo{Name: m.Name, Keys: m.Keys, Cols: m.Cols, Rows: m.Rows, KeySize: m.KeySize}
}

// parseVersion reads "epoch-version" as sent in event ids; anything from
// another deck or process counts as 0 (send everything).
func (d *Deck) parseVersion(s string) uint64 {
	epoch, v, ok := strings.Cut(s, "-")
	if !ok || epoch != d.epoch {
		return 0
	}
	n, _ := strconv.ParseUint(v, 10, 64)
	return n
}

// since gathers what changed after version v; nil when nothing did. It also
// returns the current version and the channel closed at the next change.
func (d *Deck) since(v uint64) (*event, uint64, <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if v > d.version {
		v = 0
	}
	if v == d.version {
		return nil, v, d.changed
	}
	ev := &event{Version: fmt.Sprintf("%s-%d", d.epoch, d.version)}
	if d.modelVer > v {
		info := d.infoLocked()
		ev.Model = &info
	}
	if d.brightVer > v {
		b := d.brightness
		ev.Brightness = &b
	}
	if d.pressVer > v {
		ev.Pressed = append([]bool{}, d.down...)
	}
	for i, kv := range d.keyVer {
		if kv > v {
			if ev.Keys == nil {
				ev.Keys = map[string]string{}
			}
			ev.Keys[strconv.Itoa(i)] = base64.StdEncoding.EncodeToString(d.pngs[i])
		}
	}
	return ev, d.version, d.changed
}

// events streams changes. A client resumes from the version in
// Last-Event-ID (sent by EventSource when it reconnects) or ?since=, and
// gets everything when that is missing or stale.
func (d *Deck) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	last := r.Header.Get("Last-Event-ID")
	if last == "" {
		last = r.URL.Query().Get("since")
	}
	v := d.parseVersion(last)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	d.mu.Lock()
	d.clients++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.clients--
		last := d.clients == 0
		d.mu.Unlock()
		// The last page went away: let go of whatever it was holding,
		// since its release can no longer arrive.
		if last {
			d.ReleaseAll()
		}
	}()

	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		ev, cur, changed := d.since(v)
		if ev != nil {
			data, err := json.Marshal(ev)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %s\ndata: %s\n\n", ev.Version, data); err != nil {
				return
			}
			flusher.Flush()
		}
		v = cur
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-d.done:
			return
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
