//go:build !linux

package streamdeck

// Open is only implemented on Linux.
func Open(path string) (*Device, error) { return nil, ErrUnsupported }

// Info describes a Stream Deck found by Enumerate.
type Info struct {
	Path   string
	Model  Model
	Serial string
}

// Enumerate is only implemented on Linux.
func Enumerate() ([]Info, error) { return nil, ErrUnsupported }

// OpenFirst is only implemented on Linux.
func OpenFirst() (*Device, error) { return nil, ErrUnsupported }
