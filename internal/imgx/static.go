package imgx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
)

// ValidateStatic checks the original container before a decoder can silently
// discard later frames. It does not allocate or decode an entire animation.
// Unsupported or incomplete images must remain unknown to editorial analysis.
func ValidateStatic(b []byte) error {
	if err := Validate(b); err != nil {
		return err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 40_000_000 {
		return errors.New("invalid image dimensions")
	}
	switch format {
	case "jpeg":
		if !bytes.HasSuffix(b, []byte{0xff, 0xd9}) {
			return errors.New("incomplete JPEG")
		}
	case "png":
		if !staticPNG(b) {
			return errors.New("animated or incomplete PNG")
		}
	case "gif":
		if !staticGIF(b) {
			return errors.New("animated or incomplete GIF")
		}
	case "webp":
		if !staticWebP(b) {
			return errors.New("animated or incomplete WebP")
		}
	case "bmp":
	default:
		return errors.New("unsupported static image")
	}
	_, err = Decode(b)
	return err
}

func staticPNG(b []byte) bool {
	for off := 8; off+12 <= len(b); {
		size := uint64(binary.BigEndian.Uint32(b[off:]))
		if size > uint64(len(b)-off-12) {
			return false
		}
		kind := string(b[off+4 : off+8])
		off += int(size) + 12
		switch kind {
		case "acTL", "fcTL", "fdAT":
			return false
		case "IEND":
			return size == 0 && off == len(b)
		}
	}
	return false
}

func staticWebP(b []byte) bool {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" ||
		uint64(binary.LittleEndian.Uint32(b[4:]))+8 != uint64(len(b)) {
		return false
	}
	off := 12
	for off+8 <= len(b) {
		kind := string(b[off : off+4])
		size := uint64(binary.LittleEndian.Uint32(b[off+4:]))
		padded := size + size%2
		off += 8
		if padded > uint64(len(b)-off) {
			return false
		}
		switch kind {
		case "ANIM", "ANMF":
			return false
		case "VP8X":
			if size != 10 || b[off]&0x02 != 0 {
				return false
			}
		}
		off += int(padded)
	}
	return off == len(b)
}

func staticGIF(b []byte) bool {
	if len(b) < 13 {
		return false
	}
	off := 13
	colorTable := func(flags byte) {
		if flags&0x80 != 0 {
			off += 3 * (1 << (uint(flags&7) + 1))
		}
	}
	skipBlocks := func() bool {
		for off < len(b) {
			size := int(b[off])
			off++
			if size == 0 {
				return true
			}
			if size > len(b)-off {
				return false
			}
			off += size
		}
		return false
	}
	colorTable(b[10])
	frames := 0
	for off < len(b) {
		switch b[off] {
		case 0x2c:
			if frames != 0 || len(b)-off < 10 {
				return false
			}
			frames++
			flags := b[off+9]
			off += 10
			colorTable(flags)
			if off >= len(b) {
				return false
			}
			off++ // LZW minimum code size
			if !skipBlocks() {
				return false
			}
		case 0x21:
			// Plain-text extensions can render additional visible content.
			if len(b)-off < 2 || b[off+1] == 0x01 {
				return false
			}
			off += 2
			if !skipBlocks() {
				return false
			}
		case 0x3b:
			return frames == 1 && off+1 == len(b)
		default:
			return false
		}
	}
	return false
}
