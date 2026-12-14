// Package streamdeck drives Elgato Stream Deck devices over USB HID, in pure
// Go (no cgo, no hidapi). On Linux it talks to the kernel's hidraw nodes.
//
// Supported: the 15-key family (Original V2, MK.2 and its variants), the
// XL family, the Mini family and the Neo's eight keys. The Plus (dials,
// touch strip), Pedal, Studio and the first-generation Original (0x0060) are
// not.
package streamdeck

import "fmt"

// VendorID is Elgato's USB vendor id.
const VendorID = 0x0fd9

// ImageFormat is the encoding a model expects for key images.
type ImageFormat int

const (
	JPEG ImageFormat = iota
	BMP
)

func (f ImageFormat) String() string {
	if f == BMP {
		return "BMP"
	}
	return "JPEG"
}

type protocol int

const (
	protoGen2 protocol = iota // 1024-byte reports, 8-byte image header, 32-byte features
	protoMini                 // 1024-byte reports, 16-byte image header, 17-byte features
)

// Model describes one kind of Stream Deck.
type Model struct {
	Name      string
	ProductID uint16
	Keys      int
	Cols      int
	Rows      int
	KeySize   int // key images are KeySize x KeySize pixels
	Format    ImageFormat
	// The device shows images rotated and mirrored: Rotation degrees
	// counter-clockwise first, then the flips. SetImage undoes this, so
	// callers draw images the right way up.
	Rotation int
	FlipX    bool
	FlipY    bool

	proto     protocol
	serialLen int
}

func (m Model) String() string { return fmt.Sprintf("%s (%04x:%04x)", m.Name, VendorID, m.ProductID) }

// KeyAt returns the index of the key at a column and row, or -1.
func (m Model) KeyAt(col, row int) int {
	if col < 0 || row < 0 || col >= m.Cols || row >= m.Rows {
		return -1
	}
	return row*m.Cols + col
}

// Position returns the column and row of key.
func (m Model) Position(key int) (col, row int) { return key % m.Cols, key / m.Cols }

func gen2(name string, pid uint16, keys, cols, rows, size int) Model {
	return Model{Name: name, ProductID: pid, Keys: keys, Cols: cols, Rows: rows, KeySize: size,
		Format: JPEG, FlipX: true, FlipY: true, proto: protoGen2, serialLen: 32}
}

func mini(name string, pid uint16, serialLen int) Model {
	return Model{Name: name, ProductID: pid, Keys: 6, Cols: 3, Rows: 2, KeySize: 80,
		Format: BMP, Rotation: 90, FlipY: true, proto: protoMini, serialLen: serialLen}
}

var models = []Model{
	gen2("Stream Deck Original V2", 0x006d, 15, 5, 3, 72),
	gen2("Stream Deck MK.2", 0x0080, 15, 5, 3, 72),
	gen2("Stream Deck MK.2 (scissor keys)", 0x00a5, 15, 5, 3, 72),
	gen2("Stream Deck MK.2 V2", 0x00b9, 15, 5, 3, 72),
	gen2("Stream Deck XL", 0x006c, 32, 8, 4, 96),
	gen2("Stream Deck XL V2", 0x008f, 32, 8, 4, 96),
	gen2("Stream Deck XL V2 Module", 0x00ba, 32, 8, 4, 96),
	gen2("Stream Deck Neo", 0x009a, 8, 4, 2, 96),
	mini("Stream Deck Mini", 0x0063, 17),
	mini("Stream Deck Mini MK.2", 0x0090, 32),
	mini("Stream Deck Mini Discord", 0x00b3, 32),
	mini("Stream Deck Mini MK.2 Module", 0x00b8, 32),
}

// Models lists every supported model.
func Models() []Model { return append([]Model(nil), models...) }

// LookupModel finds a model by USB product id.
func LookupModel(productID uint16) (Model, bool) {
	for _, m := range models {
		if m.ProductID == productID {
			return m, true
		}
	}
	return Model{}, false
}
