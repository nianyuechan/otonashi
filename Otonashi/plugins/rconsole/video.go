package rconsole

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const videoDownloadTimeout = 10 * time.Minute

type videoJob struct {
	sender   sdk.Sender
	outgoing sdk.Outgoing
	meta     videoMeta
	maxBytes int64
}

func (p *plugin) deliverVideo(parent context.Context, job videoJob) {
	if job.sender == nil || job.meta.BVID == "" || job.maxBytes <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, videoDownloadTimeout)
	defer cancel()
	stream, size, err := p.bili.playURL(ctx, job.meta)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.Warn("rconsole playurl unavailable", "account", job.outgoing.AccountID, "video", job.meta.BVID)
		}
		p.sendLink(parent, job, "未获取到可直链视频，已保留原链接")
		return
	}
	if size > job.maxBytes {
		p.logger.Info("rconsole video skipped", "account", job.outgoing.AccountID, "video", job.meta.BVID, "bytes", size, "limit", job.maxBytes)
		p.sendLink(parent, job, fmt.Sprintf("视频超过 %d MB，已保留原链接", job.maxBytes>>20))
		return
	}
	path, written, err := p.downloadVideo(ctx, stream, job.maxBytes)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.Warn("rconsole video download failed", "account", job.outgoing.AccountID, "video", job.meta.BVID, "error", err)
		}
		p.sendLink(parent, job, "视频下载失败或超过体积上限，已保留原链接")
		return
	}
	defer os.Remove(path)
	segment, err := sdk.VideoFile(path)
	if err != nil {
		p.sendLink(parent, job, "视频文件不可用，已保留原链接")
		return
	}
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{segment}
	if _, err := job.sender.SendMessage(ctx, outgoing); err != nil {
		if ctx.Err() == nil {
			p.logger.Warn("rconsole video send failed", "account", job.outgoing.AccountID, "video", job.meta.BVID, "error", err)
		}
		p.sendLink(parent, job, "视频发送失败，已保留原链接")
		return
	}
	p.logger.Info("rconsole video sent", "account", job.outgoing.AccountID, "video", job.meta.BVID, "bytes", written)
}

func (p *plugin) downloadVideo(ctx context.Context, stream string, maxBytes int64) (string, int64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, stream, nil)
	if err != nil {
		return "", 0, errors.New("rconsole: build video request")
	}
	request.Header.Set("Referer", "https://www.bilibili.com/")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Otonashi/1.0")
	request.Header.Set("Accept", "video/mp4,video/*;q=0.9,*/*;q=0.8")
	response, err := p.http.Do(request)
	if err != nil {
		return "", 0, errors.New("rconsole: video request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return "", 0, fmt.Errorf("rconsole: video http status %d", response.StatusCode)
	}
	if response.ContentLength > maxBytes {
		return "", 0, errors.New("rconsole: video content length exceeds limit")
	}
	file, err := os.CreateTemp(p.tempDir, "rconsole-*.mp4")
	if err != nil {
		return "", 0, errors.New("rconsole: create temp video")
	}
	name := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = file.Close()
			_ = os.Remove(name)
		}
	}()
	written, err := io.Copy(file, io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return "", 0, errors.New("rconsole: video copy failed")
	}
	if written > maxBytes {
		return "", 0, errors.New("rconsole: video exceeds limit")
	}
	if written == 0 {
		return "", 0, errors.New("rconsole: empty video")
	}
	if err := file.Close(); err != nil {
		return "", 0, errors.New("rconsole: close temp video")
	}
	if err := validateMP4(name); err != nil {
		return "", 0, err
	}
	cleanup = false
	return name, written, nil
}

func validateMP4(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return errors.New("rconsole: open downloaded video")
	}
	defer file.Close()
	header := make([]byte, 12)
	if _, err := io.ReadFull(file, header); err != nil {
		return errors.New("rconsole: video header is too short")
	}
	if string(header[4:8]) != "ftyp" {
		return errors.New("rconsole: downloaded file is not MP4")
	}
	return nil
}

func (p *plugin) sendLink(ctx context.Context, job videoJob, note string) {
	outgoing := job.outgoing
	outgoing.Message = []sdk.Segment{sdk.Text(note + "\n" + job.meta.URL)}
	if _, err := job.sender.SendMessage(ctx, outgoing); err != nil && ctx.Err() == nil {
		p.logger.Warn("rconsole link fallback failed", "account", job.outgoing.AccountID, "video", job.meta.BVID)
	}
}
