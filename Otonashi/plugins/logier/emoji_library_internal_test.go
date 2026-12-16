package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestEmojiLibraryLoadsRealFixtureFiles(t *testing.T) {
	root := t.TempDir()
	aquaA := emojiLibraryPNG(t, 3, 2, color.RGBA{R: 220, A: 255})
	aquaB := emojiLibraryPNG(t, 2, 3, color.RGBA{B: 220, A: 255})
	custom := emojiLibraryJPEG(t, 4, 4, color.RGBA{G: 180, A: 255})
	reaction := emojiLibraryGIF(t, 2)
	writeEmojiLibraryFile(t, root, "images/aqua-a.png", aquaA)
	writeEmojiLibraryFile(t, root, "images/aqua-b.png", aquaB)
	writeEmojiLibraryFile(t, root, "images/custom.jpg", custom)
	writeEmojiLibraryFile(t, root, "images/reaction.gif", reaction)
	writeEmojiLibraryManifest(t, root, `{
	  "version": 1,
	  "categories": {
	    "default": ["images/reaction.gif"],
	    "阿夸": ["images/aqua-a.png", "images/aqua-b.png"],
	    "自定义": ["images/custom.jpg"]
	  }
	}`)

	library, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root, Rand: func(int) int { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := library.EmojiCategories(), []string{"default", "自定义", "阿夸"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("categories = %v, want %v", got, want)
	}

	segment, err := library.Emoji(context.Background(), "阿夸")
	if err != nil {
		t.Fatal(err)
	}
	payload := emojiLibrarySegmentBytes(t, segment)
	if !bytes.Equal(payload, aquaB) {
		t.Fatalf("selection did not honour Rand: got %d bytes, want the second aqua fixture", len(payload))
	}

	// GIF bytes must survive unchanged, including every animation frame.
	gifSegment, err := library.Emoji(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	gifPayload := emojiLibrarySegmentBytes(t, gifSegment)
	if !bytes.Equal(gifPayload, reaction) {
		t.Fatal("animated GIF bytes were altered")
	}
	frames, err := gif.DecodeAll(bytes.NewReader(gifPayload))
	if err != nil {
		t.Fatal(err)
	}
	if len(frames.Image) != 2 {
		t.Fatalf("gif frames = %d, want 2", len(frames.Image))
	}

	// JPEG and PNG fixtures are accepted through full decode, not by extension.
	jpegSegment, err := library.Emoji(context.Background(), "自定义")
	if err != nil {
		t.Fatal(err)
	}
	if got := emojiLibrarySegmentBytes(t, jpegSegment); !bytes.Equal(got, custom) {
		t.Fatalf("jpeg fixture changed")
	}

	// The returned map/slice are isolated from the snapshot.
	names := library.EmojiCategories()
	names[0] = "mutated"
	segment.Data["file"] = "base64://mutated"
	segment.Data["extra"] = "leak"
	next, err := library.Emoji(context.Background(), "阿夸")
	if err != nil {
		t.Fatal(err)
	}
	if next.Data["file"] == "base64://mutated" || len(next.Data) != 1 {
		t.Fatalf("snapshot was mutated through a returned segment: %+v", next.Data)
	}
	if library.EmojiCategories()[0] == "mutated" {
		t.Fatal("category list was mutated through a copy")
	}

	if _, err := library.Emoji(context.Background(), "不存在"); !errors.Is(err, ErrEmojiCategoryEmpty) {
		t.Fatalf("missing category error = %v, want ErrEmojiCategoryEmpty", err)
	}
}

func TestEmojiLibrarySnapshotNeverRereadsDisk(t *testing.T) {
	root := t.TempDir()
	original := emojiLibraryPNG(t, 2, 2, color.RGBA{R: 255, A: 255})
	second := emojiLibraryPNG(t, 2, 2, color.RGBA{G: 255, A: 255})
	writeEmojiLibraryFile(t, root, "images/a.png", original)
	writeEmojiLibraryFile(t, root, "images/b.png", second)
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"阿夸":["images/a.png","images/b.png"]}}`)
	libraryFirst := mustLoadEmojiLibrary(t, root, func(int) int { return 0 })
	libraryLast := mustLoadEmojiLibrary(t, root, func(n int) int { return n - 1 })

	// Replace one source file and delete the other. Both snapshots must still
	// serve the bytes they validated at load time; otherwise they re-read the
	// disk after load.
	replacement := emojiLibraryPNG(t, 2, 2, color.RGBA{B: 255, A: 255})
	writeEmojiLibraryFile(t, root, "images/a.png", replacement)
	if err := os.Remove(filepath.Join(root, "images", "b.png")); err != nil {
		t.Fatalf("remove loaded source (handles still open?): %v", err)
	}
	if got := emojiLibrarySegmentBytes(t, mustEmoji(t, libraryFirst, "阿夸")); !bytes.Equal(got, original) {
		t.Fatal("snapshot returned the replacement bytes instead of the loaded snapshot")
	}
	if got := emojiLibrarySegmentBytes(t, mustEmoji(t, libraryLast, "阿夸")); !bytes.Equal(got, second) {
		t.Fatal("snapshot lost a file after it was deleted from disk")
	}
	// Removing the whole source tree succeeds only when no handle is left open.
	if err := os.RemoveAll(root); err != nil {
		t.Fatalf("remove library root: %v", err)
	}
}

func TestEmojiLibrarySelectionBoundsAndConcurrency(t *testing.T) {
	root := t.TempDir()
	first := emojiLibraryPNG(t, 1, 1, color.RGBA{R: 10, A: 255})
	second := emojiLibraryPNG(t, 1, 1, color.RGBA{R: 20, A: 255})
	writeEmojiLibraryFile(t, root, "images/a.png", first)
	writeEmojiLibraryFile(t, root, "images/b.png", second)
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"阿夸":["images/a.png","images/b.png"]}}`)

	for _, value := range []int{math.MinInt, -1, 0, 1, 2, math.MaxInt} {
		library := mustLoadEmojiLibrary(t, root, func(int) int { return value })
		segment := mustEmoji(t, library, "阿夸")
		payload := emojiLibrarySegmentBytes(t, segment)
		if !bytes.Equal(payload, first) && !bytes.Equal(payload, second) {
			t.Fatalf("rand %d selected an unknown payload", value)
		}
	}

	// A concurrency-safe injected source and many readers: every call must
	// return one of the two complete fixtures, never a partial segment.
	var counter atomic.Uint64
	library := mustLoadEmojiLibrary(t, root, func(n int) int {
		return int(counter.Add(1) % uint64(n))
	})
	var wait sync.WaitGroup
	errs := make(chan error, 16)
	for worker := 0; worker < 16; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for call := 0; call < 25; call++ {
				segment, err := library.Emoji(context.Background(), "阿夸")
				if err != nil {
					errs <- err
					return
				}
				payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(segment.Data["file"].(string), "base64://"))
				if err != nil || (!bytes.Equal(payload, first) && !bytes.Equal(payload, second)) {
					errs <- fmt.Errorf("concurrent segment is incomplete: %v", err)
					return
				}
			}
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	if got := emojiLibraryBoundedIndex(3, math.MinInt); got < 0 || got >= 3 {
		t.Fatalf("bounded index for MinInt = %d", got)
	}
	if got := emojiLibraryBoundedIndex(0, 5); got != 0 {
		t.Fatalf("bounded index for n=0 = %d", got)
	}
}

func TestEmojiLibraryCancelAndNil(t *testing.T) {
	root := t.TempDir()
	writeEmojiLibraryFile(t, root, "images/a.png", emojiLibraryPNG(t, 1, 1, color.RGBA{A: 255}))
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"default":["images/a.png"]}}`)
	library := mustLoadEmojiLibrary(t, root, rand.Intn)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	segment, err := library.Emoji(ctx, "default")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Emoji error = %v", err)
	}
	if segment.Type != "" || segment.Data != nil {
		t.Fatalf("cancelled Emoji returned a partial segment: %+v", segment)
	}

	var nilLibrary *EmojiLibrary
	if _, err := nilLibrary.Emoji(context.Background(), "default"); !errors.Is(err, ErrEmojiCategoryEmpty) {
		t.Fatalf("nil library error = %v", err)
	}
	if nilLibrary.EmojiCategories() != nil {
		t.Fatal("nil library returned categories")
	}
}

func TestEmojiLibraryRejectsManifestForms(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
		want     string
	}{
		{"empty document", "", "size 0"},
		{"not an object", `[]`, "must be one JSON object"},
		{"missing version", `{"categories":{"a":["images/a.png"]}}`, "missing version"},
		{"missing categories", `{"version":1}`, "missing categories"},
		{"empty categories", `{"version":1,"categories":{}}`, "categories is empty"},
		{"unknown field", `{"version":1,"categories":{"a":["x.png"]},"extra":1}`, `unknown field "extra"`},
		{"duplicate version", `{"version":1,"version":1,"categories":{"a":["x.png"]}}`, `duplicate field "version"`},
		{"duplicate categories", `{"version":1,"categories":{"a":["x.png"]},"categories":{"b":["y.png"]}}`, `duplicate field "categories"`},
		{"duplicate category", `{"version":1,"categories":{"a":["x.png"],"a":["y.png"]}}`, `duplicate category "a"`},
		{"version 2", `{"version":2,"categories":{"a":["x.png"]}}`, "unsupported version"},
		{"version string", `{"version":"1","categories":{"a":["x.png"]}}`, "version must be the number"},
		{"version float", `{"version":1.0,"categories":{"a":["x.png"]}}`, "unsupported version"},
		{"trailing object", `{"version":1,"categories":{"a":["x.png"]}}{"version":1}`, "trailing JSON value"},
		{"trailing garbage", `{"version":1,"categories":{"a":["x.png"]}} trailing`, "trailing content"},
		{"categories array", `{"version":1,"categories":[]}`, "categories must be a JSON object"},
		{"categories null", `{"version":1,"categories":null}`, "categories must be a JSON object"},
		{"category empty", `{"version":1,"categories":{"a":[]}}`, `category "a" lists no files`},
		{"category null", `{"version":1,"categories":{"a":null}}`, `category "a" lists no files`},
		{"category number", `{"version":1,"categories":{"a":[1]}}`, `category "a" files`},
		{"duplicate file", `{"version":1,"categories":{"a":["x.png","x.png"]}}`, `repeats file "x.png"`},
		{"blank category", `{"version":1,"categories":{" ":["x.png"]}}`, "blank or padded"},
		{"padded category", `{"version":1,"categories":{" a":["x.png"]}}`, "blank or padded"},
		{"long category", fmt.Sprintf(`{"version":1,"categories":{%q:["x.png"]}}`, strings.Repeat("长", emojiLibraryMaxCategoryRunes+1)), "exceeds"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			writeEmojiLibraryManifest(t, root, testCase.manifest)
			_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
			if !errors.Is(err, ErrEmojiLibraryInvalid) {
				t.Fatalf("error = %v, want ErrEmojiLibraryInvalid", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not contain %q", err, testCase.want)
			}
		})
	}
}

func TestEmojiLibraryRejectsPaths(t *testing.T) {
	paths := []string{
		"../outside.png",
		"/absolute.png",
		`C:/images/a.png`,
		`C:\images\a.png`,
		`\\server\share\a.png`,
		"file:///C:/a.png",
		"https://example.com/a.png",
		"images/a.png:stream",
		"images/../a.png",
		"images//a.png",
		"images/a.png/",
		"./images/a.png",
		"images/CON.png",
		"~/a.png",
		"",
	}
	for _, imagePath := range paths {
		t.Run(strings.ReplaceAll(imagePath, "/", "_"), func(t *testing.T) {
			root := t.TempDir()
			writeEmojiLibraryFile(t, root, "images/a.png", emojiLibraryPNG(t, 1, 1, color.RGBA{A: 255}))
			writeEmojiLibraryManifest(t, root, fmt.Sprintf(`{"version":1,"categories":{"a":[%q]}}`, imagePath))
			_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
			if !errors.Is(err, ErrEmojiLibraryInvalid) {
				t.Fatalf("path %q error = %v, want ErrEmojiLibraryInvalid", imagePath, err)
			}
		})
	}
}

func TestEmojiLibraryRejectsBudgets(t *testing.T) {
	t.Run("manifest over one MiB", func(t *testing.T) {
		root := emojiTempDir(t)
		writeEmojiLibraryManifest(t, root, strings.Repeat("x", emojiLibraryMaxManifestBytes+1))
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "outside (0, 1048576]") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("more than 256 unique files", func(t *testing.T) {
		root := emojiTempDir(t)
		// 129 + 129 = 258 unique names spread over two categories: the global
		// unique-file budget, not a single category's list, must reject it.
		first := make([]string, 0, 129)
		second := make([]string, 0, 129)
		for index := 0; index < 129; index++ {
			first = append(first, fmt.Sprintf("images/a-%03d.png", index))
			second = append(second, fmt.Sprintf("images/b-%03d.png", index))
		}
		writeEmojiLibraryManifest(t, root, fmt.Sprintf(`{"version":1,"categories":{"a":%s,"b":%s}}`,
			emojiLibraryJSONList(first), emojiLibraryJSONList(second)))
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "more than 256 unique image files") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("single file over 8 MiB", func(t *testing.T) {
		root := emojiTempDir(t)
		writeEmojiLibraryTruncatedFile(t, root, "images/big.png", emojiImageMaxBytes+1)
		writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"a":["images/big.png"]}}`)
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "8388608-byte image budget") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("snapshot over 64 MiB", func(t *testing.T) {
		root := emojiTempDir(t)
		const each = 7*1024*1024 + 512*1024 // 7.5 MiB, nine files = 67.5 MiB
		files := make([]string, 0, 9)
		for index := 0; index < 9; index++ {
			name := fmt.Sprintf("images/bulk-%d.png", index)
			writeEmojiLibraryTruncatedFile(t, root, name, each)
			files = append(files, name)
		}
		writeEmojiLibraryManifest(t, root, fmt.Sprintf(`{"version":1,"categories":{"a":%s}}`, emojiLibraryJSONList(files)))
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "snapshot budget") {
			t.Fatalf("error = %v", err)
		}
	})

	// A narrowed remaining budget is enforced in the same bounded stat pass, so
	// an application can load several snapshots without overrunning the
	// aggregate. The failing file names the point the budget was reached.
	t.Run("narrowed remaining budget", func(t *testing.T) {
		root := emojiTempDir(t)
		first := emojiLibraryPNG(t, 4, 4, color.RGBA{R: 200, A: 255})
		second := emojiLibraryPNG(t, 8, 8, color.RGBA{G: 200, A: 255})
		writeEmojiLibraryFile(t, root, "images/a.png", first)
		writeEmojiLibraryFile(t, root, "images/b.png", second)
		writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"a":["images/a.png","images/b.png"]}}`)

		total := int64(len(first) + len(second))
		if _, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root, MaxTotalBytes: total}); err != nil {
			t.Fatalf("exact narrowed budget rejected: %v", err)
		}
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root, MaxTotalBytes: total - 1})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "snapshot budget") || !strings.Contains(err.Error(), "images/b.png") {
			t.Fatalf("error = %v", err)
		}
	})
}

// TestEmojiLibraryBudgetIsClampedToTheHardCap pins the contract that a caller
// can narrow the budget but never raise it.
func TestEmojiLibraryBudgetIsClampedToTheHardCap(t *testing.T) {
	if got := (EmojiLibraryOptions{}).totalByteLimit(); got != EmojiLibraryBudgetBytes {
		t.Fatalf("zero value limit = %d, want the hard cap %d", got, EmojiLibraryBudgetBytes)
	}
	if got := (EmojiLibraryOptions{MaxTotalBytes: EmojiLibraryBudgetBytes + 1}).totalByteLimit(); got != EmojiLibraryBudgetBytes {
		t.Fatalf("raised limit = %d, want the hard cap %d", got, EmojiLibraryBudgetBytes)
	}
	if got := (EmojiLibraryOptions{MaxTotalBytes: 128}).totalByteLimit(); got != 128 {
		t.Fatalf("narrowed limit = %d, want 128", got)
	}
	if got := (EmojiLibraryOptions{MaxTotalBytes: -1}).totalByteLimit(); got != EmojiLibraryBudgetBytes {
		t.Fatalf("negative limit = %d, want the hard cap", got)
	}
	if EmojiLibraryBudgetBytes != 64<<20 {
		t.Fatalf("hard cap = %d, want 64 MiB", EmojiLibraryBudgetBytes)
	}
}

// TestEmojiLibraryRawImageBytesCountsUniqueFiles pins the accounting unit: one
// file referenced by two categories is held and billed once.
func TestEmojiLibraryRawImageBytesCountsUniqueFiles(t *testing.T) {
	root := t.TempDir()
	data := emojiLibraryPNG(t, 6, 6, color.RGBA{B: 180, A: 255})
	writeEmojiLibraryFile(t, root, "images/shared.png", data)
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"default":["images/shared.png"],"阿夸":["images/shared.png"]}}`)
	library, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if got := library.RawImageBytes(); got != int64(len(data)) {
		t.Fatalf("RawImageBytes() = %d, want %d", got, len(data))
	}
	if got := (*EmojiLibrary)(nil).RawImageBytes(); got != 0 {
		t.Fatalf("nil RawImageBytes() = %d, want 0", got)
	}
}

func TestEmojiLibraryRejectsInvalidImages(t *testing.T) {
	pngBytes := emojiLibraryPNG(t, 4, 4, color.RGBA{R: 200, G: 150, A: 255})
	gifBytes := emojiLibraryGIF(t, 2)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "empty"},
		{"truncated png", pngBytes[:len(pngBytes)-16], "corrupt png"},
		{"png header only", append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, []byte("garbage")...), "unreadable image header"},
		{"unsupported bitmap", []byte("BM-synthetic-bitmap"), "unreadable image header"},
		{"truncated gif", gifBytes[:len(gifBytes)-10], "truncated gif"},
		{"gif too many frames", emojiLibraryGIF(t, emojiImageMaxGIFrames+1), "exceeds 64 frames"},
		{"png side over 4096", emojiLibraryPNG(t, 5000, 1, color.Gray{Y: 10}), "side exceeds 4096"},
		{"png pixels over eight Mi", emojiLibraryPNG(t, 4096, 2049, color.Gray{Y: 10}), "pixels exceed"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			writeEmojiLibraryFile(t, root, "images/a.png", testCase.data)
			writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"a":["images/a.png"]}}`)
			_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
			if !errors.Is(err, ErrEmojiLibraryInvalid) {
				t.Fatalf("error = %v, want ErrEmojiLibraryInvalid", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error %q does not contain %q", err, testCase.want)
			}
			// A failed load must also release every handle.
			if err := os.RemoveAll(root); err != nil {
				t.Fatalf("remove failed library: %v", err)
			}
		})
	}
}

func TestEmojiLibraryRootForms(t *testing.T) {
	t.Run("missing root", func(t *testing.T) {
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: filepath.Join(t.TempDir(), "missing")})
		if !errors.Is(err, ErrEmojiLibraryInvalid) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("relative root", func(t *testing.T) {
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: "relative/library"})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "not an absolute path") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("empty root", func(t *testing.T) {
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "root is empty") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("root is a file", func(t *testing.T) {
		base := t.TempDir()
		root := filepath.Join(base, "library")
		if err := os.WriteFile(root, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("manifest is a directory", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, EmojiLibraryManifestName), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("error = %v", err)
		}
	})
}

// TestEmojiLibraryJunctionConfinement exercises the Windows reparse-point
// boundary that a manifest can reach through a directory junction. A junction
// pointing outside the root must be rejected; a junction pointing at another
// directory inside the root is also expected to be refused because os.Root
// declines absolute reparse targets, and that permitted restriction is logged
// rather than asserted as an escape. When the host cannot create a junction the
// limitation is reported as a skip, never as a pass.
func TestEmojiLibraryJunctionConfinement(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junction confinement is a Windows-only boundary")
	}
	pngBytes := emojiLibraryPNG(t, 2, 2, color.RGBA{R: 30, G: 160, A: 255})
	base := t.TempDir()

	makeJunction := func(t *testing.T, link, target string) {
		t.Helper()
		if _, err := os.Lstat(link); err == nil {
			t.Fatalf("junction path already exists: %s", link)
		}
		command := exec.Command("pwsh", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
			"New-Item -ItemType Junction -Path $env:OTONASHI_JUNCTION_PATH -Target $env:OTONASHI_JUNCTION_TARGET -ErrorAction Stop | Out-Null")
		command.Env = append(os.Environ(),
			"OTONASHI_JUNCTION_PATH="+link,
			"OTONASHI_JUNCTION_TARGET="+target,
		)
		if output, err := command.CombinedOutput(); err != nil {
			t.Skipf("junction creation is unavailable on this host, reparse-point boundary not exercised: %v: %s", err, output)
		}
		t.Cleanup(func() {
			if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("remove junction %s: %v", link, err)
			}
		})
	}

	t.Run("outside root", func(t *testing.T) {
		root := filepath.Join(base, "outside-root")
		outside := filepath.Join(base, "outside-material")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "escape.png"), pngBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		makeJunction(t, filepath.Join(root, "junction"), outside)
		writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"a":["junction/escape.png"]}}`)
		_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if !errors.Is(err, ErrEmojiLibraryInvalid) {
			t.Fatalf("escaping junction was accepted: %v", err)
		}
		if !strings.Contains(err.Error(), "junction/escape.png") {
			t.Fatalf("diagnostic named something other than the manifest entry: %v", err)
		}
	})

	t.Run("inside root", func(t *testing.T) {
		root := filepath.Join(base, "inside-root")
		inside := filepath.Join(root, "inside")
		for _, dir := range []string{root, inside} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(inside, "fixture.png"), pngBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		makeJunction(t, filepath.Join(root, "junction"), inside)
		writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"a":["junction/fixture.png"]}}`)
		library, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
		if err != nil {
			// The documented behaviour: os.Root refuses an absolute reparse target
			// even when it stays inside the root. This is a permitted restriction,
			// not a defect, and must not be loosened.
			if !errors.Is(err, ErrEmojiLibraryInvalid) {
				t.Fatalf("internal junction produced an unexpected error class: %v", err)
			}
			t.Logf("absolute in-root junction refused by root confinement (permitted restriction): %v", err)
			return
		}
		// If a future Go release starts following in-root junctions, confinement
		// still holds: the served segment must be the fixture image, never a
		// category error or an empty payload.
		segment, err := library.Emoji(context.Background(), "a")
		if err != nil {
			t.Fatalf("internal junction loaded but is unusable: %v", err)
		}
		file, _ := segment.Data["file"].(string)
		if segment.Type != "image" || !strings.HasPrefix(file, "base64://") {
			t.Fatalf("internal junction served an unexpected segment: %+v", segment)
		}
		t.Logf("absolute in-root junction accepted and served the fixture bytes")
	})
}

// TestEmojiLibraryRejectsSymlinkEscape proves os.Root confinement rather than
// a string prefix check. Windows only allows os.Symlink in Developer Mode or
// with the symlink privilege; when the link cannot be created the limitation is
// reported as a skip, never as a pass.
func TestEmojiLibraryRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.png")
	if err := os.WriteFile(outside, emojiLibraryPNG(t, 1, 1, color.RGBA{R: 255, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "images", "escape.png")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink creation is unavailable on this host, root-confinement escape not exercised: %v", err)
	}
	writeEmojiLibraryManifest(t, root, `{"version":1,"categories":{"a":["images/escape.png"]}}`)
	_, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root})
	if !errors.Is(err, ErrEmojiLibraryInvalid) {
		t.Fatalf("escaping symlink was accepted: %v", err)
	}
	if strings.Contains(err.Error(), "outside.png") && !strings.Contains(err.Error(), "escape.png") {
		t.Fatalf("error named the outside target instead of the manifest entry: %v", err)
	}
}

func TestEmojiLibraryLoadIsReadOnly(t *testing.T) {
	root := t.TempDir()
	writeEmojiLibraryFile(t, root, "images/a.png", emojiLibraryPNG(t, 1, 1, color.RGBA{A: 255}))
	// Field order is irrelevant; a shared file across categories is counted once
	// and serves both categories.
	writeEmojiLibraryManifest(t, root, `{"categories":{"阿夸":["images/a.png"],"default":["images/a.png"]},"version":1}`)

	before, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(filepath.Join(root, "images", "a.png"))
	if err != nil {
		t.Fatal(err)
	}
	library := mustLoadEmojiLibrary(t, root, func(int) int { return 0 })
	for _, category := range []string{"阿夸", "default"} {
		if got := emojiLibrarySegmentBytes(t, mustEmoji(t, library, category)); !bytes.Equal(got, mustReadEmojiLibraryFile(t, root, "images/a.png")) {
			t.Fatalf("shared file served category %q with different bytes", category)
		}
	}
	after, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("loader changed the library directory: before=%v after=%v", emojiLibraryDirNames(before), emojiLibraryDirNames(after))
	}
	afterInfo, err := os.Stat(filepath.Join(root, "images", "a.png"))
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatal("loader modified a source image")
	}
}

func mustReadEmojiLibraryFile(t *testing.T, root, relative string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func emojiLibraryDirNames(entries []os.DirEntry) []string {
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name()
	}
	return names
}

func mustLoadEmojiLibrary(t *testing.T, root string, random func(int) int) *EmojiLibrary {
	t.Helper()
	library, err := LoadEmojiLibrary(EmojiLibraryOptions{Root: root, Rand: random})
	if err != nil {
		t.Fatal(err)
	}
	return library
}

func mustEmoji(t *testing.T, library *EmojiLibrary, category string) sdk.Segment {
	t.Helper()
	segment, err := library.Emoji(context.Background(), category)
	if err != nil {
		t.Fatal(err)
	}
	return segment
}

func emojiLibrarySegmentBytes(t *testing.T, segment sdk.Segment) []byte {
	t.Helper()
	file, ok := segment.Data["file"].(string)
	if !ok || !strings.HasPrefix(file, "base64://") {
		t.Fatalf("segment is not an inline image: %+v", segment.Data)
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://"))
	if err != nil {
		t.Fatalf("decode inline image: %v", err)
	}
	return payload
}

func emojiLibraryPNG(t *testing.T, width, height int, fill color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func emojiLibraryJPEG(t *testing.T, width, height int, fill color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, fill)
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func emojiLibraryGIF(t *testing.T, frames int) []byte {
	t.Helper()
	animation := &gif.GIF{}
	for frame := 0; frame < frames; frame++ {
		palette := color.Palette{
			color.RGBA{R: uint8(frame % 256), G: 40, B: 90, A: 255},
			color.RGBA{R: 10, G: uint8(frame % 256), B: 200, A: 255},
		}
		img := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
		for index := range img.Pix {
			img.Pix[index] = uint8(index % len(palette))
		}
		animation.Image = append(animation.Image, img)
		animation.Delay = append(animation.Delay, 5)
	}
	animation.Config = image.Config{ColorModel: animation.Image[0].Palette, Width: 2, Height: 2}
	var buffer bytes.Buffer
	if err := gif.EncodeAll(&buffer, animation); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func writeEmojiLibraryFile(t *testing.T, root, relative string, data []byte) {
	t.Helper()
	absolute := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absolute, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeEmojiLibraryTruncatedFile(t *testing.T, root, relative string, size int64) {
	t.Helper()
	absolute := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(absolute)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(size); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeEmojiLibraryManifest(t *testing.T, root, document string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, EmojiLibraryManifestName), []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
}

func emojiLibraryJSONList(values []string) string {
	quoted := make([]string, len(values))
	for index, value := range values {
		quoted[index] = fmt.Sprintf("%q", value)
	}
	return "[" + strings.Join(quoted, ",") + "]"
}
