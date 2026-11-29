package posta

import (
	"encoding/hex"
	"image"
	"math/bits"

	xdraw "golang.org/x/image/draw"

	"posta/internal/config"
	"posta/internal/imgx"
)

// ---- Повторы: отпечаток картинки (dHash 256 бит) ----

// ImagePhash — отпечаток (64 hex-символа): одинаков у пережатой, уменьшенной копии. "" — не картинка.
func ImagePhash(data []byte) string {
	src, err := imgx.Decode(data)
	if err != nil {
		return ""
	}
	small := image.NewRGBA(image.Rect(0, 0, 17, 16))
	xdraw.BiLinear.Scale(small, small.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	lum := func(x, y int) float64 {
		c := small.RGBAAt(x, y)
		return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
	}
	var out [32]byte
	bit := 0
	for row := 0; row < 16; row++ {
		left := lum(0, row)
		for col := 0; col < 16; col++ {
			right := lum(col+1, row)
			if left > right {
				out[bit/8] |= 1 << (7 - bit%8)
			}
			left = right
			bit++
		}
	}
	return hex.EncodeToString(out[:])
}

// Decode once per input rather than allocating a byte slice per comparison.
func decodePhash(raw string, dst *[32]byte) bool {
	if len(raw) != hex.EncodedLen(len(dst)) {
		return false
	}
	_, err := hex.Decode(dst[:], []byte(raw))
	return err == nil
}

func phashDistanceBounded(a, b *[32]byte, limit int) int {
	distance := 0
	for i, value := range a {
		distance += bits.OnesCount8(value ^ b[i])
		if distance > limit {
			break
		}
	}
	return distance
}

// PhashDistance — сколько бит из 256 различаются.
func PhashDistance(a, b string) int {
	var x, y [32]byte
	if !decodePhash(a, &x) || !decodePhash(b, &y) {
		return 256
	}
	return phashDistanceBounded(&x, &y, 256)
}

// PhashFind — первый известный отпечаток ближе PhashSameDistance или "".
func PhashFind[V any](hash string, known map[string]V) (string, bool) {
	var query, candidate [32]byte
	if !decodePhash(hash, &query) {
		return "", false
	}
	for key := range known {
		if decodePhash(key, &candidate) && phashDistanceBounded(&query, &candidate, config.PhashSameDistance) <= config.PhashSameDistance {
			return key, true
		}
	}
	return "", false
}
