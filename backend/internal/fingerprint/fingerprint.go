// Package fingerprint derives a small perceptual hash from an image and
// compares hashes by Hamming distance. It is the shared vocabulary of the
// media importer, which computes the hash, and the visual index, which groups
// and ranks by it. It holds no pixels and no database.
package fingerprint

import (
	"fmt"
	"image"
	"math/bits"
	"strconv"
)

// Size is the number of bits of a fingerprint: a 9x8 gray sample yields 8x8
// horizontal comparisons.
const Size = 64

// Of returns the 64-bit difference hash of img as 16 lowercase hex characters.
// Neighboring samples of a 9x8 grid are compared, so the hash ignores absolute
// brightness and survives scaling and mild re-encoding. A nil or empty image
// returns "".
func Of(img image.Image) string {
	if img == nil {
		return ""
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return ""
	}
	const cols, rows = 9, 8
	var gray [rows][cols]uint32
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			// Sample the center of each cell so the grid covers the whole
			// image regardless of its pixel size.
			px := b.Min.X + (2*x+1)*b.Dx()/(2*cols)
			py := b.Min.Y + (2*y+1)*b.Dy()/(2*rows)
			r, g, bl, _ := img.At(px, py).RGBA()
			gray[y][x] = (299*r + 587*g + 114*bl) / 1000
		}
	}
	var h uint64
	bit := 0
	for y := 0; y < rows; y++ {
		for x := 0; x < cols-1; x++ {
			if gray[y][x] > gray[y][x+1] {
				h |= uint64(1) << uint(bit)
			}
			bit++
		}
	}
	return fmt.Sprintf("%016x", h)
}

// Distance is the Hamming distance of two fingerprints: the number of bits
// that differ. Empty or unreadable fingerprints are maximally distant, so a
// missing hash never looks like a duplicate.
func Distance(a, b string) int {
	x, ok := parse(a)
	if !ok {
		return Size
	}
	y, ok := parse(b)
	if !ok {
		return Size
	}
	return bits.OnesCount64(x ^ y)
}

func parse(s string) (uint64, bool) {
	if len(s) != 16 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 64)
	return v, err == nil
}
