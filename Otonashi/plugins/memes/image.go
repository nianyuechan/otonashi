package memes

// image.go validates every byte stream that comes back from the remote
// generator before it is turned into an outbound image segment. The generator
// is an external service, so its answer is treated as untrusted input: bounded
// bytes, bounded dimensions, bounded GIF frames and a full decode.

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
)

const (
	memeImageMaxBytes     = 8 << 20
	memeImageMaxSide      = 4096
	memeImageMaxPixels    = 8 << 20
	memeImageMaxGIFFrames = 64
)

func validateMemeImage(data []byte) error {
	if len(data) == 0 || len(data) > memeImageMaxBytes {
		return fmt.Errorf("%w: %d bytes exceed the %d-byte budget", errMemeInvalidImage, len(data), memeImageMaxBytes)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: unreadable header", errMemeInvalidImage)
	}
	if config.Width <= 0 || config.Height <= 0 {
		return fmt.Errorf("%w: invalid dimensions", errMemeInvalidImage)
	}
	if config.Width > memeImageMaxSide || config.Height > memeImageMaxSide {
		return fmt.Errorf("%w: side exceeds %d", errMemeInvalidImage, memeImageMaxSide)
	}
	if int64(config.Width)*int64(config.Height) > memeImageMaxPixels {
		return fmt.Errorf("%w: pixels exceed %d", errMemeInvalidImage, memeImageMaxPixels)
	}
	switch format {
	case "gif":
		if err := validateMemeGIFStructure(data); err != nil {
			return err
		}
		frames, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%w: corrupt gif", errMemeInvalidImage)
		}
		if len(frames.Image) == 0 {
			return fmt.Errorf("%w: gif has no frames", errMemeInvalidImage)
		}
		return nil
	case "png", "jpeg":
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("%w: corrupt %s", errMemeInvalidImage, format)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported format %q", errMemeInvalidImage, format)
	}
}

// validateMemeGIFStructure walks the GIF block layout without decompressing
// frames, bounding the frame count and aggregate pixels before gif.DecodeAll
// is allowed to allocate them.
func validateMemeGIFStructure(data []byte) error {
	const headerLength = 13
	if len(data) < headerLength {
		return fmt.Errorf("%w: truncated gif header", errMemeInvalidImage)
	}
	if signature := string(data[:6]); signature != "GIF87a" && signature != "GIF89a" {
		return fmt.Errorf("%w: invalid gif signature", errMemeInvalidImage)
	}
	pos := headerLength
	if packed := data[10]; packed&0x80 != 0 {
		pos += 3 * (1 << ((packed & 0x07) + 1))
		if pos > len(data) {
			return fmt.Errorf("%w: truncated gif color table", errMemeInvalidImage)
		}
	}
	frames := 0
	totalPixels := 0
	for {
		if pos >= len(data) {
			return fmt.Errorf("%w: gif has no trailer", errMemeInvalidImage)
		}
		switch data[pos] {
		case 0x3B: // trailer
			if frames == 0 {
				return fmt.Errorf("%w: gif has no frames", errMemeInvalidImage)
			}
			return nil
		case 0x21: // extension: label + sub-block chain
			pos += 2
			next, ok := skipMemeGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif extension", errMemeInvalidImage)
			}
			pos = next
		case 0x2C: // image descriptor
			if pos+10 > len(data) {
				return fmt.Errorf("%w: truncated gif image descriptor", errMemeInvalidImage)
			}
			width := int(data[pos+5]) | int(data[pos+6])<<8
			height := int(data[pos+7]) | int(data[pos+8])<<8
			packed := data[pos+9]
			pos += 10
			if packed&0x80 != 0 {
				pos += 3 * (1 << ((packed & 0x07) + 1))
				if pos > len(data) {
					return fmt.Errorf("%w: truncated gif local color table", errMemeInvalidImage)
				}
			}
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif image data", errMemeInvalidImage)
			}
			pos++ // LZW minimum code size
			next, ok := skipMemeGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif image data", errMemeInvalidImage)
			}
			pos = next
			frames++
			if frames > memeImageMaxGIFFrames {
				return fmt.Errorf("%w: gif exceeds %d frames", errMemeInvalidImage, memeImageMaxGIFFrames)
			}
			if width > memeImageMaxSide || height > memeImageMaxSide {
				return fmt.Errorf("%w: gif frame side exceeds %d", errMemeInvalidImage, memeImageMaxSide)
			}
			totalPixels += width * height
			if totalPixels > memeImageMaxPixels {
				return fmt.Errorf("%w: gif frames exceed %d pixels", errMemeInvalidImage, memeImageMaxPixels)
			}
		default:
			return fmt.Errorf("%w: unknown gif block 0x%02x", errMemeInvalidImage, data[pos])
		}
	}
}

func skipMemeGIFSubBlocks(data []byte, pos int) (int, bool) {
	for {
		if pos >= len(data) {
			return 0, false
		}
		size := int(data[pos])
		pos++
		if size == 0 {
			return pos, true
		}
		if pos+size > len(data) {
			return 0, false
		}
		pos += size
	}
}
