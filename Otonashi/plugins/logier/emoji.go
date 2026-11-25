package logier

import (
	"bytes"
	"context"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// defaultEmojiProvider is the offline placeholder used when the application
// has not injected a real emoji source. It draws a deterministic 96x96 face,
// encodes it as a OneBot base64 image segment, and never performs network IO.
type defaultEmojiProvider struct{}

var placeholderCache sync.Map // category -> []byte (PNG data)

func (defaultEmojiProvider) Emoji(_ context.Context, category string) (sdk.Segment, error) {
	if cached, ok := placeholderCache.Load(category); ok {
		return sdk.ImagePNG(cached.([]byte)), nil
	}
	data, err := placeholderPNG(category)
	if err != nil {
		return sdk.Segment{}, err
	}
	placeholderCache.Store(category, data)
	return sdk.ImagePNG(data), nil
}

func placeholderPNG(category string) ([]byte, error) {
	const size = 96
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	background := color.RGBA{R: 0xEE, G: 0xF2, B: 0xF7, A: 0xFF}
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: background}, image.Point{}, draw.Src)

	palette := []color.RGBA{
		{R: 0xF7, G: 0xC9, B: 0x4A, A: 0xFF},
		{R: 0xF2, G: 0x9E, B: 0x5C, A: 0xFF},
		{R: 0x83, G: 0xC9, B: 0x9B, A: 0xFF},
		{R: 0x8B, G: 0xB8, B: 0xF0, A: 0xFF},
		{R: 0xD0, G: 0x9A, B: 0xE8, A: 0xFF},
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(category))
	face := palette[int(hash.Sum32())%len(palette)]
	ink := color.RGBA{R: 0x2B, G: 0x2D, B: 0x34, A: 0xFF}

	fillCircle(canvas, 48, 46, 28, face)
	fillCircle(canvas, 37, 42, 4, ink)
	fillCircle(canvas, 59, 42, 4, ink)
	for x := 36; x <= 60; x++ {
		offset := (x - 48) * (x - 48)
		y := 61 - offset/48
		for dy := 0; dy <= 1; dy++ {
			setPixel(canvas, x, y+dy, ink)
		}
	}

	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func fillCircle(canvas *image.RGBA, centerX, centerY, radius int, fill color.RGBA) {
	for y := centerY - radius; y <= centerY+radius; y++ {
		for x := centerX - radius; x <= centerX+radius; x++ {
			dx, dy := x-centerX, y-centerY
			if dx*dx+dy*dy <= radius*radius {
				setPixel(canvas, x, y, fill)
			}
		}
	}
}

func setPixel(canvas *image.RGBA, x, y int, fill color.RGBA) {
	if x < 0 || y < 0 || x >= canvas.Bounds().Dx() || y >= canvas.Bounds().Dy() {
		return
	}
	canvas.SetRGBA(x, y, fill)
}
