package main

import (
	"encoding/binary"
	"os"
)

// dmiTable is the raw SMBIOS table (readable by root only).
var dmiTable = "/sys/firmware/dmi/tables/DMI"

// ramInfo is what the firmware reports about the installed memory: its type
// ("DDR5") and the speed it runs at in MT/s (the configured speed, so an
// enabled XMP/EXPO profile shows), 0 if unknown.
type ramInfo struct {
	kind  string
	speed int
}

var memoryTypes = map[byte]string{
	0x12: "DDR", 0x13: "DDR2", 0x18: "DDR3", 0x1a: "DDR4", 0x1b: "LPDDR",
	0x1c: "LPDDR2", 0x1d: "LPDDR3", 0x1e: "LPDDR4", 0x22: "DDR5", 0x23: "LPDDR5",
}

func readRAMInfo() ramInfo {
	data, err := os.ReadFile(dmiTable)
	if err != nil {
		return ramInfo{}
	}
	return parseRAMInfo(data)
}

// parseRAMInfo walks the SMBIOS structures for Memory Device (type 17)
// entries with a module installed and returns the fastest one.
func parseRAMInfo(data []byte) ramInfo {
	var best ramInfo
	for len(data) >= 4 {
		typ, length := data[0], int(data[1])
		if length < 4 || length > len(data) {
			break
		}
		formatted := data[:length]
		// the strings follow the formatted area and end with two NULs
		end := length
		for end+1 < len(data) && (data[end] != 0 || data[end+1] != 0) {
			end++
		}
		next := end + 2
		if typ == 127 { // end of table
			break
		}
		if typ == 17 && length >= 0x17 {
			size := binary.LittleEndian.Uint16(formatted[0x0c:])
			if size != 0 && size != 0xffff {
				speed := int(binary.LittleEndian.Uint16(formatted[0x15:]))
				if length >= 0x22 {
					if cs := int(binary.LittleEndian.Uint16(formatted[0x20:])); cs != 0 {
						speed = cs
						if cs == 0xffff && length >= 0x5c {
							speed = int(binary.LittleEndian.Uint32(formatted[0x58:]))
						}
					}
				}
				if speed == 0xffff && length >= 0x58 {
					speed = int(binary.LittleEndian.Uint32(formatted[0x54:]))
				}
				if speed > best.speed {
					best = ramInfo{kind: memoryTypes[formatted[0x12]], speed: speed}
				}
			}
		}
		if next > len(data) {
			break
		}
		data = data[next:]
	}
	return best
}
