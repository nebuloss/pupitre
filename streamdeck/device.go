package streamdeck

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnknownModel means the device is not a supported Stream Deck.
	ErrUnknownModel = errors.New("streamdeck: unsupported device")
	// ErrKey means a key index is out of range for the model.
	ErrKey = errors.New("streamdeck: no such key")
	// ErrUnsupported means the platform has no backend.
	ErrUnsupported = errors.New("streamdeck: not supported on this platform")
)

const reportLen = 1024

// transport is the raw HID link. Reports start with their report id.
type transport interface {
	Write(report []byte) error
	SetFeature(report []byte) error
	// GetFeature reads the feature report whose id is report[0] into report.
	GetFeature(report []byte) error
	// Read waits up to timeout for an input report; 0, nil on timeout.
	Read(buf []byte, timeout time.Duration) (int, error)
	Close() error
}

// KeyEvent is a key going down or up.
type KeyEvent struct {
	Key     int
	Pressed bool
	Time    time.Time
}

// Device is an open Stream Deck. Its methods are safe for concurrent use:
// writes are serialised, and one goroutine may read keys while others draw.
type Device struct {
	model Model
	path  string
	t     transport

	wmu  sync.Mutex // writes and feature reports
	sent [][]byte   // last image bytes sent per key

	rmu   sync.Mutex // reads
	rbuf  []byte
	state []bool
}

func newDevice(t transport, m Model, path string) *Device {
	return &Device{model: m, path: path, t: t, sent: make([][]byte, m.Keys),
		rbuf: make([]byte, reportLen), state: make([]bool, m.Keys)}
}

// Model returns what kind of Stream Deck this is.
func (d *Device) Model() Model { return d.model }

// Path returns the device node the deck was opened from.
func (d *Device) Path() string { return d.path }

// Close releases the device. The deck keeps showing its last images.
func (d *Device) Close() error { return d.t.Close() }

func (d *Device) featureLen() int {
	if d.model.proto == protoMini {
		return 17
	}
	return 32
}

func (d *Device) setFeature(payload ...byte) error {
	buf := make([]byte, d.featureLen())
	copy(buf, payload)
	d.wmu.Lock()
	defer d.wmu.Unlock()
	return d.t.SetFeature(buf)
}

func (d *Device) getFeature(id byte, length, offset int) (string, error) {
	buf := make([]byte, length)
	buf[0] = id
	d.wmu.Lock()
	err := d.t.GetFeature(buf)
	d.wmu.Unlock()
	if err != nil {
		return "", err
	}
	if offset > len(buf) {
		return "", nil
	}
	s := buf[offset:]
	if i := bytes.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(string(s)), nil
}

// Reset blanks every key (the deck shows its logo) and forgets what was sent.
func (d *Device) Reset() error {
	var err error
	if d.model.proto == protoMini {
		err = d.setFeature(0x0b, 0x63)
	} else {
		err = d.setFeature(0x03, 0x02)
	}
	d.wmu.Lock()
	for i := range d.sent {
		d.sent[i] = nil
	}
	d.wmu.Unlock()
	return err
}

// SetBrightness sets the backlight, 0 to 100 percent.
func (d *Device) SetBrightness(percent int) error {
	p := byte(max(0, min(100, percent)))
	if d.model.proto == protoMini {
		return d.setFeature(0x05, 0x55, 0xaa, 0xd1, 0x01, p)
	}
	return d.setFeature(0x03, 0x08, p)
}

// SerialNumber reads the serial number from the device.
func (d *Device) SerialNumber() (string, error) {
	if d.model.proto == protoMini {
		return d.getFeature(0x03, d.model.serialLen, 5)
	}
	return d.getFeature(0x06, 32, 2)
}

// FirmwareVersion reads the firmware version from the device.
func (d *Device) FirmwareVersion() (string, error) {
	if d.model.proto == protoMini {
		return d.getFeature(0x04, 17, 5)
	}
	return d.getFeature(0x05, 32, 6)
}

// SetImage shows img on key. The image is scaled to the key size if needed
// and drawn the right way up. Sending the same image twice in a row costs
// only the encoding: identical data is not written again.
func (d *Device) SetImage(key int, img image.Image) error {
	if key < 0 || key >= d.model.Keys {
		return fmt.Errorf("%w: %d", ErrKey, key)
	}
	data, err := d.model.Encode(img)
	if err != nil {
		return err
	}
	return d.SetEncoded(key, data)
}

// SetEncoded sends an image already in the device's format and orientation
// (see Model.Encode). Useful to encode once and show many times.
func (d *Device) SetEncoded(key int, data []byte) error {
	if key < 0 || key >= d.model.Keys {
		return fmt.Errorf("%w: %d", ErrKey, key)
	}
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if bytes.Equal(d.sent[key], data) {
		return nil
	}
	d.sent[key] = nil
	for _, report := range d.model.imageReports(key, data) {
		if err := d.t.Write(report); err != nil {
			return err
		}
	}
	d.sent[key] = data
	return nil
}

// SetColor fills key with one colour.
func (d *Device) SetColor(key int, c color.Color) error {
	img := image.NewUniform(c)
	return d.SetImage(key, &sized{img, d.model.KeySize})
}

// Clear blanks key.
func (d *Device) Clear(key int) error { return d.SetColor(key, color.Black) }

// ClearAll blanks every key.
func (d *Device) ClearAll() error {
	for k := 0; k < d.model.Keys; k++ {
		if err := d.Clear(k); err != nil {
			return err
		}
	}
	return nil
}

// ReadKeys waits up to timeout for the deck to report its keys and returns
// which are down. It returns nil, nil when nothing arrived in time.
func (d *Device) ReadKeys(timeout time.Duration) ([]bool, error) {
	d.rmu.Lock()
	defer d.rmu.Unlock()
	return d.readKeys(timeout)
}

func (d *Device) readKeys(timeout time.Duration) ([]bool, error) {
	n, err := d.t.Read(d.rbuf, timeout)
	if err != nil || n == 0 {
		return nil, err
	}
	offset := 4
	if d.model.proto == protoMini {
		offset = 1
	}
	if d.rbuf[0] != 0x01 || n < offset+d.model.Keys {
		return nil, nil
	}
	keys := make([]bool, d.model.Keys)
	for i := range keys {
		keys[i] = d.rbuf[offset+i] != 0
	}
	return keys, nil
}

// ReadEvents is ReadKeys turned into changes: it returns the keys that went
// down or up since the previous call. Do not mix it with ReadKeys.
func (d *Device) ReadEvents(timeout time.Duration) ([]KeyEvent, error) {
	d.rmu.Lock()
	defer d.rmu.Unlock()
	keys, err := d.readKeys(timeout)
	if err != nil || keys == nil {
		return nil, err
	}
	now := time.Now()
	var events []KeyEvent
	for i, down := range keys {
		if down != d.state[i] {
			events = append(events, KeyEvent{Key: i, Pressed: down, Time: now})
			d.state[i] = down
		}
	}
	return events, nil
}

// imageReports splits encoded image data into output reports.
func (m Model) imageReports(key int, data []byte) [][]byte {
	header := 8
	if m.proto == protoMini {
		header = 16
	}
	payload := reportLen - header
	var reports [][]byte
	for page, sent := 0, 0; sent < len(data) || page == 0; page++ {
		n := min(payload, len(data)-sent)
		last := byte(0)
		if sent+n >= len(data) {
			last = 1
		}
		r := make([]byte, reportLen)
		if m.proto == protoMini {
			copy(r, []byte{0x02, 0x01, byte(page), 0, last, byte(key + 1)})
		} else {
			copy(r, []byte{0x02, 0x07, byte(key), last, byte(n), byte(n >> 8), byte(page), byte(page >> 8)})
		}
		copy(r[header:], data[sent:sent+n])
		reports = append(reports, r)
		sent += n
	}
	return reports
}
