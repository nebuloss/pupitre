package streamdeck

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"

	xdraw "golang.org/x/image/draw"
)

// JPEGQuality is the quality used for JPEG key images.
var JPEGQuality = 95

// Encode turns img into the bytes the model expects for one key: scaled to
// KeySize, rotated and mirrored for the panel, and encoded as JPEG or BMP.
func (m Model) Encode(img image.Image) ([]byte, error) {
	native := m.Native(img)
	var out bytes.Buffer
	if m.Format == BMP {
		writeBMP(&out, native)
		return out.Bytes(), nil
	}
	if err := jpeg.Encode(&out, native, &jpeg.Options{Quality: JPEGQuality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Native returns img scaled to the key size and transformed to the panel's
// orientation, before encoding.
func (m Model) Native(img image.Image) *image.RGBA {
	n := m.KeySize
	src := toRGBA(img, n)
	dst := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			sx, sy := x, y
			// dst = flip(rotate(src)): walk the transforms backwards.
			if m.FlipX {
				sx = n - 1 - sx
			}
			if m.FlipY {
				sy = n - 1 - sy
			}
			switch m.Rotation {
			case 90: // counter-clockwise: dst(x, y) = src(n-1-y, x)
				sx, sy = n-1-sy, sx
			case 180:
				sx, sy = n-1-sx, n-1-sy
			case 270:
				sx, sy = sy, n-1-sx
			}
			i, j := dst.PixOffset(x, y), src.PixOffset(sx, sy)
			copy(dst.Pix[i:i+4], src.Pix[j:j+4])
		}
	}
	return dst
}

// toRGBA returns img as an n x n RGBA image at the origin, scaling it if its
// size differs and flattening transparency onto black.
func toRGBA(img image.Image, n int) *image.RGBA {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, n, n))
	xdraw.Draw(dst, dst.Bounds(), image.NewUniform(color.Black), image.Point{}, xdraw.Src)
	if b.Dx() == n && b.Dy() == n {
		xdraw.Draw(dst, dst.Bounds(), img, b.Min, xdraw.Over)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	}
	return dst
}

// sized gives an unbounded image (like image.Uniform) a square size.
type sized struct {
	image.Image
	n int
}

func (s *sized) Bounds() image.Rectangle { return image.Rect(0, 0, s.n, s.n) }

// writeBMP writes a 24-bit bottom-up BMP, the format the Mini family takes.
func writeBMP(out *bytes.Buffer, img *image.RGBA) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	stride := (w*3 + 3) &^ 3
	size := 54 + stride*h
	le := binary.LittleEndian
	hdr := make([]byte, 54)
	copy(hdr, "BM")
	le.PutUint32(hdr[2:], uint32(size))
	le.PutUint32(hdr[10:], 54)
	le.PutUint32(hdr[14:], 40)
	le.PutUint32(hdr[18:], uint32(w))
	le.PutUint32(hdr[22:], uint32(h))
	le.PutUint16(hdr[26:], 1)
	le.PutUint16(hdr[28:], 24)
	le.PutUint32(hdr[34:], uint32(stride*h))
	le.PutUint32(hdr[38:], 2835) // 72 dpi
	le.PutUint32(hdr[42:], 2835)
	out.Write(hdr)
	row := make([]byte, stride)
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			row[x*3], row[x*3+1], row[x*3+2] = img.Pix[i+2], img.Pix[i+1], img.Pix[i]
		}
		out.Write(row)
	}
}
