package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"golang.org/x/image/draw"
)

// fetchRemote walks the configured sources with the per-policy backoff and
// returns the first validated picture. It never leaks a URL into an error.
func (p *illustrationProvider) fetchRemote(ctx context.Context, settings illustrationSettings) (Illustration, error) {
	for _, source := range p.sourceOrder(settings.RemoteSources) {
		if err := ctx.Err(); err != nil {
			return Illustration{}, err
		}
		// Backoff and probe records are scoped by the network policy: a
		// public-only account's blocked dial must not delay an account that
		// explicitly allowed the same private source.
		policy := p.fetchPolicyKey(source, settings.AllowPrivate, settings.usesPluginRemote(source))
		if !p.backoff.available(policy) {
			continue
		}
		p.probes.mark(policy)
		image, err := p.fetchOne(ctx, source, settings.AllowPrivate, settings.usesPluginRemote(source))
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return Illustration{}, ctxErr
			}
			p.backoff.fail(policy)
			p.logFailure(source, err)
			continue
		}
		p.backoff.success(policy)
		p.cache.add(image, illustrationSourceKey(source))
		return image, nil
	}
	return Illustration{}, errIllustrationUnavailable
}

// fetchOne merges callers that want the same source under the same network
// policy. The key includes allowPrivate: two accounts with the same URL but
// different policies must never share one download, because the permissive
// account's bytes may come from a private peer.
func (p *illustrationProvider) fetchOne(ctx context.Context, source string, allowPrivate, viaPluginkit bool) (Illustration, error) {
	key := p.fetchPolicyKey(source, allowPrivate, viaPluginkit)
	return p.flights.do(ctx, key, func(fetchCtx context.Context) (Illustration, error) {
		if viaPluginkit {
			return p.fetchWithPluginkit(fetchCtx, source, allowPrivate)
		}
		return p.fetch(fetchCtx, source, allowPrivate)
	})
}

func (p *illustrationProvider) fetchPolicyKey(source string, allowPrivate, viaPluginkit bool) string {
	key := illustrationFlightKey(illustrationSourceKey(source), allowPrivate)
	if viaPluginkit {
		key += "|pluginkit"
	}
	return key
}

// fetch validates the source again and delegates to the hardened client. The
// caller has already established that the entry is an http(s) URL.
func (p *illustrationProvider) fetch(ctx context.Context, source string, allowPrivate bool) (Illustration, error) {
	if !isIllustrationRemoteSource(source) {
		return Illustration{}, errIllustrationUnsupportedSource
	}
	return p.client.get(ctx, source, allowPrivate)
}

// fetchWithPluginkit handles illustration_urls: the shared pluginkit header
// policy and the caller's hardened client download the original picture once,
// under the same private-address policy and redirect limit as the legacy
// sources path. The card receives a 700 px JPEG; the unscaled bytes stay on the
// same Illustration for the #查看原图 receipt, so a random-image URL is never
// requested a second time.
func (p *illustrationProvider) fetchWithPluginkit(ctx context.Context, source string, allowPrivate bool) (Illustration, error) {
	if !isIllustrationRemoteSource(source) {
		return Illustration{}, errIllustrationUnsupportedSource
	}
	// download owns the allow-private context value and the connection trace.
	raw, privateOnly, err := p.client.download(ctx, source, allowPrivate, illustrationOriginalMaxBytes, true, false)
	if err != nil {
		return Illustration{}, err
	}
	validated, err := illustrationValidate(raw)
	if err != nil {
		return Illustration{}, err
	}
	original, originalMIME, err := illustrationOriginalBytes(validated)
	if err != nil {
		return Illustration{}, err
	}
	uri, err := pluginkit.ImageDataURI(original, illustrationRemoteMaxWidth)
	if err != nil {
		return Illustration{}, err
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return Illustration{}, errIllustrationUnsupportedType
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil || len(data) == 0 || len(data) > illustrationMaxInlineBytes {
		return Illustration{}, errIllustrationInvalid
	}
	return Illustration{
		Data:         data,
		MIME:         "image/jpeg",
		Width:        validated.Width,
		Height:       validated.Height,
		Original:     original,
		OriginalMIME: originalMIME,
		ID:           illustrationKey(original),
		Source:       illustrationSourceLabel(source),
		privateOnly:  privateOnly,
	}, nil
}

// illustrationOriginalBytes returns the unscaled payload accepted by the image
// message path. JPEG, PNG and GIF bytes are kept verbatim when they fit the SDK
// budget. WebP is decoded and re-encoded because OneBot displays it
// inconsistently; anything over the budget follows the same safe JPEG path.
func illustrationOriginalBytes(validated Illustration) ([]byte, string, error) {
	if len(validated.Data) == 0 {
		return nil, "", errIllustrationInvalid
	}
	if validated.MIME != "image/webp" && len(validated.Data) <= illustrationOriginalMaxBytes {
		return validated.Data, validated.MIME, nil
	}
	source, _, err := image.Decode(bytes.NewReader(validated.Data))
	if err != nil {
		return nil, "", fmt.Errorf("%w: unreadable original", errIllustrationInvalid)
	}
	return encodeIllustrationJPEGWithin(source, illustrationOriginalMaxBytes)
}

// encodeIllustrationJPEGWithin preserves the full frame while stepping quality
// and, only if necessary, proportional dimensions until the payload fits. The
// white flattening keeps transparent WebP/PNG material from turning black in
// JPEG.
func encodeIllustrationJPEGWithin(source image.Image, maxBytes int) ([]byte, string, error) {
	current := flattenIllustrationOnWhite(source)
	for {
		for _, quality := range []int{92, 88, 84, 78, 72, 64, 56} {
			var buffer bytes.Buffer
			if err := jpeg.Encode(&buffer, current, &jpeg.Options{Quality: quality}); err != nil {
				return nil, "", fmt.Errorf("%w: encode original", errIllustrationInvalid)
			}
			if buffer.Len() <= maxBytes {
				return buffer.Bytes(), "image/jpeg", nil
			}
		}
		if current.Bounds().Dx() <= 64 || current.Bounds().Dy() <= 64 {
			break
		}
		current = scaleIllustration(current, 0.8)
	}
	return nil, "", errIllustrationTooLarge
}

func flattenIllustrationOnWhite(source image.Image) *image.NRGBA {
	bounds := source.Bounds()
	target := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(target, target.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(target, target.Bounds(), source, bounds.Min, draw.Over)
	return target
}

func scaleIllustration(source image.Image, factor float64) *image.NRGBA {
	bounds := source.Bounds()
	width := max(1, int(math.Round(float64(bounds.Dx())*factor)))
	height := max(1, int(math.Round(float64(bounds.Dy())*factor)))
	target := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(target, target.Bounds(), source, bounds, draw.Src, nil)
	return target
}

// loadIllustrationPath reads one configured file or directory. Symlinks are
// skipped, traversal is depth-bounded, and every image goes through the
// illustration validator with the stricter inline byte budget applied.
func loadIllustrationPath(path string) ([]Illustration, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, errIllustrationUnsupportedSource
		}
		image, err := loadIllustrationFile(path)
		if err != nil {
			return nil, err
		}
		return []Illustration{image}, nil
	}
	var files []string
	baseDepth := strings.Count(filepath.Clean(path), string(os.PathSeparator))
	walkErr := filepath.WalkDir(path, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			// Hidden subdirectories are reserved for policy-scoped remote batches.
			// They are merged only through localPool for the matching settings
			// view; letting the generic scan descend here would hand one account's
			// private-source batch to every other account sharing the gallery.
			if current != path && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			if strings.Count(filepath.Clean(current), string(os.PathSeparator))-baseDepth > illustrationMaxLocalDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if !illustrationLocalImageExtension(current) {
			return nil
		}
		if len(files) >= illustrationMaxLocalImages {
			return filepath.SkipAll
		}
		files = append(files, current)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	var images []Illustration
	var total int64
	for _, file := range files {
		image, err := loadIllustrationFile(file)
		if err != nil {
			continue
		}
		if total+int64(len(image.Data)) > illustrationMaxLocalBytes {
			break
		}
		total += int64(len(image.Data))
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, errors.New("logier.illustration: local path has no usable image")
	}
	return images, nil
}

func illustrationLocalImageExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".webp":
		return true
	default:
		return false
	}
}

func loadIllustrationFile(path string) (Illustration, error) {
	file, err := os.Open(path)
	if err != nil {
		return Illustration{}, err
	}
	defer file.Close()
	// Read one extra byte to distinguish "exactly at budget" from "over".
	data, err := io.ReadAll(io.LimitReader(file, illustrationMaxInlineBytes+1))
	if err != nil {
		return Illustration{}, err
	}
	if len(data) == 0 || len(data) > illustrationMaxInlineBytes {
		return Illustration{}, errIllustrationTooLarge
	}
	image, err := illustrationValidate(data)
	if err != nil {
		return Illustration{}, err
	}
	image.Source = "local"
	return image, nil
}

// illustrationValidate is the single validation point for local files, cached
// downloads and fresh downloads. It uses the illustration-specific side/pixel
// budget and still performs a full decode; emojiImageValidateBytes keeps its
// stricter 4096/8Mi contract for emoji output and is intentionally not called
// here.
func illustrationValidate(data []byte) (Illustration, error) {
	if err := illustrationImageValidateBytes(data); err != nil {
		return Illustration{}, err
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Illustration{}, fmt.Errorf("%w: unreadable image header", errIllustrationInvalid)
	}
	mime, ok := illustrationMIME(format)
	if !ok {
		return Illustration{}, errIllustrationUnsupportedType
	}
	return Illustration{Data: data, MIME: mime, Width: config.Width, Height: config.Height, ID: illustrationKey(data)}, nil
}

// illustrationImageValidateBytes is the illustration counterpart of the emoji
// validator. The byte, redirect and MIME policies are unchanged; only the
// dimension budget differs (8192 side / 16M pixels). It still decodes every
// accepted image fully, and walks GIF blocks before gif.DecodeAll allocates
// frames.
func illustrationImageValidateBytes(data []byte) error {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: unreadable image header", errIllustrationInvalid)
	}
	if config.Width <= 0 || config.Height <= 0 {
		return fmt.Errorf("%w: invalid image dimensions", errIllustrationInvalid)
	}
	if config.Width > illustrationMaxSide || config.Height > illustrationMaxSide {
		return fmt.Errorf("%w: image side exceeds %d", errIllustrationDimensions, illustrationMaxSide)
	}
	if int64(config.Width)*int64(config.Height) > illustrationMaxPixels {
		return fmt.Errorf("%w: image pixels exceed %d", errIllustrationDimensions, illustrationMaxPixels)
	}
	switch format {
	case "gif":
		if err := illustrationValidateGIFStructure(data); err != nil {
			return err
		}
		frames, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%w: corrupt gif", errIllustrationInvalid)
		}
		if len(frames.Image) == 0 {
			return fmt.Errorf("%w: gif has no frames", errIllustrationInvalid)
		}
		return nil
	case "png", "jpeg", "webp":
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("%w: corrupt %s", errIllustrationInvalid, format)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported format %q", errIllustrationInvalid, format)
	}
}

// illustrationValidateGIFStructure mirrors the emoji block walk with the
// illustration budget. Structure damage is an invalid body; frame count, frame
// side and aggregate pixels are dimension-budget failures so logs can tell them
// apart.
func illustrationValidateGIFStructure(data []byte) error {
	const headerLength = 13 // 6-byte signature + 7-byte logical screen descriptor
	if len(data) < headerLength {
		return fmt.Errorf("%w: truncated gif header", errIllustrationInvalid)
	}
	if signature := string(data[:6]); signature != "GIF87a" && signature != "GIF89a" {
		return fmt.Errorf("%w: invalid gif signature", errIllustrationInvalid)
	}
	packed := data[10] // logical screen descriptor flags
	pos := headerLength
	if packed&0x80 != 0 {
		pos += 3 * (1 << ((packed & 0x07) + 1))
		if pos > len(data) {
			return fmt.Errorf("%w: truncated gif color table", errIllustrationInvalid)
		}
	}
	frames := 0
	totalPixels := 0
	for {
		if pos >= len(data) {
			return fmt.Errorf("%w: gif has no trailer", errIllustrationInvalid)
		}
		switch data[pos] {
		case 0x3B: // trailer
			if frames == 0 {
				return fmt.Errorf("%w: gif has no frames", errIllustrationInvalid)
			}
			return nil
		case 0x21: // extension introducer: label + sub-block chain
			pos++
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif extension", errIllustrationInvalid)
			}
			pos++ // extension label
			next, ok := emojiImageSkipGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif extension data", errIllustrationInvalid)
			}
			pos = next
		case 0x2C: // image descriptor: 9 bytes + optional table + LZW data
			if pos+10 > len(data) {
				return fmt.Errorf("%w: truncated gif image descriptor", errIllustrationInvalid)
			}
			width := int(binary.LittleEndian.Uint16(data[pos+5 : pos+7]))
			height := int(binary.LittleEndian.Uint16(data[pos+7 : pos+9]))
			imagePacked := data[pos+9]
			pos += 10
			if imagePacked&0x80 != 0 {
				pos += 3 * (1 << ((imagePacked & 0x07) + 1))
				if pos > len(data) {
					return fmt.Errorf("%w: truncated gif local color table", errIllustrationInvalid)
				}
			}
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif image data", errIllustrationInvalid)
			}
			pos++ // LZW minimum code size
			next, ok := emojiImageSkipGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif image data", errIllustrationInvalid)
			}
			pos = next
			frames++
			if frames > illustrationMaxFrames {
				return fmt.Errorf("%w: gif exceeds %d frames", errIllustrationDimensions, illustrationMaxFrames)
			}
			if width > illustrationMaxSide || height > illustrationMaxSide {
				return fmt.Errorf("%w: gif frame side exceeds %d", errIllustrationDimensions, illustrationMaxSide)
			}
			totalPixels += width * height
			if totalPixels > illustrationMaxPixels {
				return fmt.Errorf("%w: gif frames exceed %d pixels", errIllustrationDimensions, illustrationMaxPixels)
			}
		default:
			return fmt.Errorf("%w: unknown gif block 0x%02x", errIllustrationInvalid, data[pos])
		}
	}
}

func illustrationMIME(format string) (string, bool) {
	switch format {
	case "jpeg":
		return "image/jpeg", true
	case "png":
		return "image/png", true
	case "gif":
		return "image/gif", true
	case "webp":
		return "image/webp", true
	default:
		return "", false
	}
}
