package clipboard

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
)

// CanonicalImageSHA returns the pixel identity used by persisted clipboard images.
func CanonicalImageSHA(data []byte) (string, error) {
	img, err := decodeBoundedImage(data)
	if err != nil {
		return "", err
	}
	return canonicalImageSHA(img), nil
}

func decodeBoundedImage(data []byte) (image.Image, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > MaxImagePixels/config.Height {
		return nil, ErrItemTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// canonicalImageSHA hashes the visible RGB pixels plus dimensions instead of
// the encoded file bytes. Windows clipboard providers can alternate PNG alpha
// representations for the same screenshot; hashing raw bytes then creates a
// new history row every poll. Alpha values are intentionally ignored.
func canonicalImageSHA(img image.Image) string {
	bounds := img.Bounds()
	hasher := sha256.New()
	_, _ = hasher.Write([]byte("aih-image-rgb-v1\x00"))
	var header [8]byte
	binary.BigEndian.PutUint32(header[0:4], uint32(bounds.Dx()))
	binary.BigEndian.PutUint32(header[4:8], uint32(bounds.Dy()))
	_, _ = hasher.Write(header[:])
	// Feed the same byte stream in bounded spans instead of allocating a
	// color interface and calling hash.Write for each individual pixel.
	row := make([]byte, 3*min(bounds.Dx(), 4096))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x += len(row) / 3 {
			span := row[:3*min(bounds.Max.X-x, len(row)/3)]
			imageRGB(span, img, x, y)
			_, _ = hasher.Write(span)
		}
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func imageRGB(dst []byte, img image.Image, x, y int) {
	switch src := img.(type) {
	case *image.NRGBA:
		copyRGB(dst, src.Pix[src.PixOffset(x, y):], false)
	case *image.RGBA:
		copyRGB(dst, src.Pix[src.PixOffset(x, y):], true)
	case *image.YCbCr:
		for i := 0; i < len(dst); i += 3 {
			c := src.YCbCrAt(x, y)
			dst[i], dst[i+1], dst[i+2] = color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
			x++
		}
	default:
		for i := 0; i < len(dst); i += 3 {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			dst[i], dst[i+1], dst[i+2] = c.R, c.G, c.B
			x++
		}
	}
}

func copyRGB(dst, src []byte, premultiplied bool) {
	for i := 0; i < len(dst); i += 3 {
		r, g, b, a := src[0], src[1], src[2], src[3]
		if premultiplied && a != 255 {
			c := color.NRGBAModel.Convert(color.RGBA{R: r, G: g, B: b, A: a}).(color.NRGBA)
			r, g, b = c.R, c.G, c.B
		}
		dst[i], dst[i+1], dst[i+2] = r, g, b
		src = src[4:]
	}
}

// perceptualHash is a 64-bit dHash over a 9x8 grayscale thumbnail. Equal-size
// screenshot frames that differ only by a cursor or tiny visual changes stay
// within a small Hamming distance.
func perceptualHash(img image.Image) string {
	bounds := img.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return ""
	}
	var bits uint64
	var previous int
	index := 0
	for y := 0; y < 8; y++ {
		for x := 0; x < 9; x++ {
			sx := bounds.Min.X + x*bounds.Dx()/9
			sy := bounds.Min.Y + y*bounds.Dy()/8
			if sx >= bounds.Max.X {
				sx = bounds.Max.X - 1
			}
			if sy >= bounds.Max.Y {
				sy = bounds.Max.Y - 1
			}
			gray := color.GrayModel.Convert(img.At(sx, sy)).(color.Gray).Y
			if x > 0 && int(gray) > previous {
				bits |= 1 << uint(63-index)
			}
			if x > 0 {
				index++
			}
			previous = int(gray)
		}
	}
	if index == 0 {
		return ""
	}
	var out [16]byte
	const digits = "0123456789abcdef"
	for i := 0; i < 16; i++ {
		shift := uint(60 - (i%16)*4)
		nibble := (bits >> shift) & 0xf
		out[i] = digits[nibble]
	}
	return string(out[:])
}

// PerceptualDistance counts differing bits between two 16-hex dHash values.
func PerceptualDistance(left, right string) int {
	if len(left) != 16 || len(right) != 16 {
		return 64
	}
	var result int
	for i := 0; i < 16; i++ {
		a := hexNibble(left[i])
		b := hexNibble(right[i])
		if a < 0 || b < 0 {
			return 64
		}
		xor := a ^ b
		for xor != 0 {
			result += int(xor & 1)
			xor >>= 1
		}
	}
	return result
}

func hexNibble(value byte) int {
	switch {
	case value >= '0' && value <= '9':
		return int(value - '0')
	case value >= 'a' && value <= 'f':
		return int(value-'a') + 10
	case value >= 'A' && value <= 'F':
		return int(value-'A') + 10
	default:
		return -1
	}
}
