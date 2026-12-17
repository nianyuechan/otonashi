package xianxin

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	galleryMaxImages     = 9
	galleryMaxWidth      = 1280
	galleryWorkers       = 3
	privateImageInterval = 600 * time.Millisecond
)

// normalizePostImages keeps only official-CDN https image links, dropping
// duplicates and preserving the post order.
func normalizePostImages(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	result := make([]string, 0, len(raw))
	for _, item := range raw {
		normalized := pluginkit.NormalizeMiyousheMediaURL(item)
		if normalized == "" {
			continue
		}
		if _, duplicate := seen[normalized]; duplicate {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	return result
}

// fetchImageFrame downloads one image and re-encodes it as a bounded JPEG so
// the OneBot payload stays inside the card image budget.
func (p *plugin) fetchImageFrame(ctx context.Context, rawURL string) ([]byte, error) {
	var data []byte
	var err error
	if p.options.ImageFetcher != nil {
		data, err = p.options.ImageFetcher(ctx, rawURL)
	} else {
		data, err = pluginkit.DownloadMiyousheImage(ctx, p.http, rawURL)
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > pluginkit.MiyousheImageLimit {
		return nil, pluginkit.ErrMiyousheImageTooBig
	}
	uri, err := pluginkit.ImageDataURI(data, galleryMaxWidth)
	if err != nil {
		return nil, err
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return nil, errors.New("xianxin: image is not JPEG")
	}
	frame, err := base64.StdEncoding.DecodeString(uri[len(prefix):])
	if err != nil || len(frame) == 0 {
		return nil, errors.New("xianxin: image payload is malformed")
	}
	return frame, nil
}

// downloadFrames fetches images with at most galleryWorkers in flight and
// returns only the frames that decoded successfully, in URL order.
func (p *plugin) downloadFrames(ctx context.Context, urls []string) [][]byte {
	if len(urls) == 0 {
		return nil
	}
	frames := make([][]byte, len(urls))
	semaphore := make(chan struct{}, galleryWorkers)
	var wait sync.WaitGroup
	for index, rawURL := range urls {
		wait.Add(1)
		go func(index int, rawURL string) {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			imageCtx, cancel := context.WithTimeout(ctx, pluginkit.MiyousheRequestTimeout)
			defer cancel()
			frame, err := p.fetchImageFrame(imageCtx, rawURL)
			if err != nil {
				return
			}
			frames[index] = frame
		}(index, rawURL)
	}
	wait.Wait()
	valid := make([][]byte, 0, len(frames))
	for _, frame := range frames {
		if len(frame) > 0 {
			valid = append(valid, frame)
		}
	}
	return valid
}

// deliverPostImages sends the selected post images. Group chats receive one
// image directly or a merged forward for many; private chats get one message
// per image with a short interval. !isReplyMulti keeps only one random image.
func (p *plugin) deliverPostImages(ctx context.Context, c *sdk.Context, post imagePost, cfg settings) (sdk.Result, error) {
	urls := normalizePostImages(post.Images)
	if len(urls) == 0 {
		return pluginkit.ReplyText(ctx, c, "这个帖子没有可用的图片，换一条试试吧～")
	}
	if len(urls) > galleryMaxImages {
		urls = urls[:galleryMaxImages]
	}
	if !cfg.IsReplyMulti {
		urls = []string{urls[p.intn(len(urls))]}
	}
	frames := p.downloadFrames(ctx, urls)
	if len(frames) == 0 {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("图片下载失败了，可稍后再试或查看原帖：\n%s", post.URL))
	}
	if c.Event.MessageType == "private" {
		return sdk.Stop, p.replyFramesOneByOne(ctx, c, frames)
	}
	if len(frames) == 1 {
		_, err := c.Reply(ctx, sdk.ImageJPEG(frames[0]))
		return sdk.Stop, err
	}
	nodes := pluginkit.BuildMiyousheGalleryNodes(post.Title, frames, p.selfID(c), p.now(), pluginkit.MiyousheGalleryOptions{
		HeaderName:  "OTONASHI",
		NodeName:    "MIYOUSHE · XIANXIN",
		TitlePrefix: "【米游社图集】",
	})
	if _, err := c.SendForward(ctx, nodes...); err != nil {
		// Protocol adapters without ForwardSender still get every image.
		return sdk.Stop, p.replyFramesOneByOne(ctx, c, frames)
	}
	return sdk.Stop, nil
}

func (p *plugin) replyFramesOneByOne(ctx context.Context, c *sdk.Context, frames [][]byte) error {
	for index, frame := range frames {
		if _, err := c.Reply(ctx, sdk.ImageJPEG(frame)); err != nil {
			return err
		}
		if index < len(frames)-1 {
			_ = p.sleep(ctx, privateImageInterval)
		}
	}
	return nil
}
