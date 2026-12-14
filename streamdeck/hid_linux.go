//go:build linux

package streamdeck

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// hidraw ioctls, from <linux/hidraw.h>.
func ioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 'H'<<8 | nr }

const (
	iocWrite = 1
	iocRead  = 2
)

func hidiocgrawinfo() uintptr      { return ioc(iocRead, 0x03, 8) }
func hidiocsfeature(n int) uintptr { return ioc(iocWrite|iocRead, 0x06, uintptr(n)) }
func hidiocgfeature(n int) uintptr { return ioc(iocWrite|iocRead, 0x07, uintptr(n)) }

type hidraw struct {
	fd int
}

func openHidraw(path string) (*hidraw, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return &hidraw{fd: fd}, nil
}

func (h *hidraw) ioctl(req uintptr, buf []byte) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(h.fd), req, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return errno
	}
	return nil
}

func (h *hidraw) info() (vendor, product uint16, err error) {
	buf := make([]byte, 8) // struct hidraw_devinfo { u32 bustype; s16 vendor; s16 product; }
	if err := h.ioctl(hidiocgrawinfo(), buf); err != nil {
		return 0, 0, err
	}
	return uint16(buf[4]) | uint16(buf[5])<<8, uint16(buf[6]) | uint16(buf[7])<<8, nil
}

func (h *hidraw) Write(report []byte) error {
	for len(report) > 0 {
		n, err := unix.Write(h.fd, report)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return fmt.Errorf("streamdeck: write: %w", err)
		}
		report = report[n:]
	}
	return nil
}

func (h *hidraw) SetFeature(report []byte) error {
	if err := h.ioctl(hidiocsfeature(len(report)), report); err != nil {
		return fmt.Errorf("streamdeck: set feature: %w", err)
	}
	return nil
}

func (h *hidraw) GetFeature(report []byte) error {
	if err := h.ioctl(hidiocgfeature(len(report)), report); err != nil {
		return fmt.Errorf("streamdeck: get feature: %w", err)
	}
	return nil
}

func (h *hidraw) Read(buf []byte, timeout time.Duration) (int, error) {
	ms := int(timeout / time.Millisecond)
	if timeout < 0 {
		ms = -1
	}
	fds := []unix.PollFd{{Fd: int32(h.fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("streamdeck: poll: %w", err)
		}
		if n == 0 {
			return 0, nil
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return 0, fmt.Errorf("streamdeck: device gone")
		}
		break
	}
	n, err := unix.Read(h.fd, buf)
	if err == unix.EAGAIN || err == unix.EINTR {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("streamdeck: read: %w", err)
	}
	return n, nil
}

func (h *hidraw) Close() error { return unix.Close(h.fd) }

// Open opens the Stream Deck at a hidraw node, such as /dev/hidraw3 or a udev
// symlink to one.
func Open(path string) (*Device, error) {
	h, err := openHidraw(path)
	if err != nil {
		return nil, err
	}
	vendor, product, err := h.info()
	if err != nil {
		h.Close()
		return nil, fmt.Errorf("streamdeck: %s: %w", path, err)
	}
	m, ok := LookupModel(product)
	if vendor != VendorID || !ok {
		h.Close()
		return nil, fmt.Errorf("%w: %s is %04x:%04x", ErrUnknownModel, path, vendor, product)
	}
	return newDevice(h, m, path), nil
}

// Info describes a Stream Deck found by Enumerate.
type Info struct {
	Path   string // hidraw node to pass to Open
	Model  Model
	Serial string // from the USB descriptor; may be empty
}

// Enumerate lists the Stream Decks attached to the system.
func Enumerate() ([]Info, error) {
	nodes, err := filepath.Glob("/sys/class/hidraw/hidraw*")
	if err != nil {
		return nil, err
	}
	sort.Slice(nodes, func(i, j int) bool { return nodeNumber(nodes[i]) < nodeNumber(nodes[j]) })
	var found []Info
	for _, node := range nodes {
		vendor, product, serial, err := readUevent(filepath.Join(node, "device", "uevent"))
		if err != nil || vendor != VendorID {
			continue
		}
		if m, ok := LookupModel(product); ok {
			found = append(found, Info{Path: "/dev/" + filepath.Base(node), Model: m, Serial: serial})
		}
	}
	return found, nil
}

// OpenFirst opens the first Stream Deck found.
func OpenFirst() (*Device, error) {
	decks, err := Enumerate()
	if err != nil {
		return nil, err
	}
	if len(decks) == 0 {
		return nil, errors.New("streamdeck: no device found")
	}
	return Open(decks[0].Path)
}

func nodeNumber(path string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(path), "hidraw"))
	return n
}

// readUevent parses HID_ID=0003:00000FD9:00000080 and HID_UNIQ=<serial>.
func readUevent(path string) (vendor, product uint16, serial string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, value, _ := strings.Cut(sc.Text(), "=")
		switch key {
		case "HID_ID":
			parts := strings.Split(value, ":")
			if len(parts) == 3 {
				v, _ := strconv.ParseUint(parts[1], 16, 32)
				p, _ := strconv.ParseUint(parts[2], 16, 32)
				vendor, product = uint16(v), uint16(p)
			}
		case "HID_UNIQ":
			serial = value
		}
	}
	return vendor, product, serial, sc.Err()
}
