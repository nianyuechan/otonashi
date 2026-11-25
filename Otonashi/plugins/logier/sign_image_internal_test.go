package logier

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"strings"
	"testing"
)

func TestSignImageSegmentCompressesLargePNGToJPEG(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 1000, 750))
	random := rand.New(rand.NewSource(1))
	for y := 0; y < 750; y++ {
		for x := 0; x < 1000; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(random.Intn(256)),
				G: uint8(random.Intn(256)),
				B: uint8(random.Intn(256)),
				A: 255,
			})
		}
	}
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	if source.Len() <= signImageTargetBytes {
		t.Fatalf("test PNG is only %d bytes; make it larger", source.Len())
	}
	segment, err := signImageSegment(source.Bytes())
	if err != nil {
		t.Fatalf("signImageSegment() error = %v", err)
	}
	if segment.Type != "image" {
		t.Fatalf("segment type = %q", segment.Type)
	}
	file, _ := segment.Data["file"].(string)
	payload, ok := strings.CutPrefix(file, "base64://")
	if !ok {
		t.Fatalf("segment file = %q", file)
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) > signImageMaxBytes {
		t.Fatalf("compressed card = %d bytes, want <= %d", len(decoded), signImageMaxBytes)
	}
	if len(decoded) >= source.Len() {
		t.Fatalf("compressed card = %d bytes, source = %d", len(decoded), source.Len())
	}
	if len(decoded) < 2 || decoded[0] != 0xff || decoded[1] != 0xd8 {
		t.Fatalf("compressed card is not JPEG: first bytes %x", decoded[:2])
	}
}

func TestSignImageSegmentKeepsSmallPNG(t *testing.T) {
	small := []byte{0x89, 'P', 'N', 'G'}
	segment, err := signImageSegment(small)
	if err != nil {
		t.Fatal(err)
	}
	file, _ := segment.Data["file"].(string)
	payload, _ := strings.CutPrefix(file, "base64://")
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, small) {
		t.Fatal("small PNG was unexpectedly recompressed")
	}
}

func TestSignImageSegmentHitsPreferredTargetForCompressibleCard(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 1200, 1080))
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1200; x++ {
			picture.SetRGBA(x, y, color.RGBA{R: 246, G: 242, B: 233, A: 255})
		}
	}
	random := rand.New(rand.NewSource(2))
	for y := 290; y < 790; y++ {
		for x := 350; x < 850; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(random.Intn(256)),
				G: uint8(random.Intn(256)),
				B: uint8(random.Intn(256)),
				A: 255,
			})
		}
	}
	var source bytes.Buffer
	if err := png.Encode(&source, picture); err != nil {
		t.Fatal(err)
	}
	if source.Len() <= signImageTargetBytes {
		t.Fatalf("test PNG is only %d bytes; need a source above the target", source.Len())
	}
	segment, err := signImageSegment(source.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	file, _ := segment.Data["file"].(string)
	payload, _ := strings.CutPrefix(file, "base64://")
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) > signImageTargetBytes {
		t.Fatalf("compressed card = %d bytes, want <= preferred target %d", len(decoded), signImageTargetBytes)
	}
	if len(decoded) < 2 || decoded[0] != 0xff || decoded[1] != 0xd8 {
		t.Fatalf("compressed card is not JPEG: first bytes %x", decoded[:2])
	}
}
