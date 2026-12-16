package yenai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/gif"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxNSFWJSONBytes  = 2 << 20
	maxNSFWImageBytes = 8 << 20
	maxImageSide      = 4096
	maxImagePixels    = 8 << 20
	maxGIFFrames      = 120
)

var errPolicyBlocked = errors.New("目标地址不在公网访问策略内")

type policyHTTPClient struct {
	client *http.Client
}

func newPolicyHTTPClient(timeout time.Duration) *policyHTTPClient {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           publicDialContext(dialer),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: timeout,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return errors.New("重定向次数过多")
			}
			return validatePublicURL(req.URL)
		},
	}
	return &policyHTTPClient{client: client}
}

func publicDialContext(dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return nil, errors.New("端口无效")
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, candidate := range ips {
			if !publicIP(candidate.IP) {
				continue
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, errPolicyBlocked
	}
}

func validatePublicURL(target *url.URL) error {
	if target == nil {
		return errors.New("地址为空")
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return errors.New("仅支持 http/https")
	}
	if target.User != nil || target.Hostname() == "" {
		return errors.New("地址包含凭据或缺少主机")
	}
	host := target.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if !publicIP(ip) {
			return errPolicyBlocked
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(context.Background(), host)
	if err != nil {
		return err
	}
	for _, candidate := range ips {
		if !publicIP(candidate.IP) {
			continue
		}
		return nil
	}
	return errPolicyBlocked
}

func publicIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || !ip.IsGlobalUnicast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// CGNAT and documentation/reserved ranges.
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return false
		}
		if v4[0] == 0 || v4[0] == 127 || v4[0] >= 240 {
			return false
		}
		if v4[0] == 192 && v4[1] == 0 && v4[2] == 0 {
			return false
		}
		if v4[0] == 192 && v4[1] == 0 && v4[2] == 2 {
			return false
		}
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return false
		}
		if v4[0] == 198 && v4[1] == 51 && v4[2] == 100 {
			return false
		}
		if v4[0] == 203 && v4[1] == 0 && v4[2] == 113 {
			return false
		}
		return true
	}
	// IPv6 documentation and NAT64 ranges are not public unicast targets for
	// this feature even though net.IP.IsGlobalUnicast may accept them.
	if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
		return false
	}
	if ip[0] == 0x3f && ip[1] == 0xff {
		return false
	}
	if ip[0] == 0x00 && ip[1] == 0x64 && ip[2] == 0xff && ip[3] == 0x9b {
		return false
	}
	return true
}

func (c *policyHTTPClient) do(req *http.Request) (*http.Response, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("HTTP 客户端未初始化")
	}
	if err := validatePublicURL(req.URL); err != nil {
		return nil, err
	}
	var blocked atomic.Bool
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Conn == nil {
				return
			}
			host, _, err := net.SplitHostPort(info.Conn.RemoteAddr().String())
			if err != nil || !publicIP(net.ParseIP(host)) {
				blocked.Store(true)
			}
		},
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	if blocked.Load() {
		_ = resp.Body.Close()
		return nil, errPolicyBlocked
	}
	return resp, nil
}

func fetchJSON(ctx context.Context, client *http.Client, method, rawURL string, headers map[string]string, body []byte, out any) error {
	if client == nil {
		return errors.New("HTTP 客户端未初始化")
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	var resp *http.Response
	if policy, ok := client.Transport.(*http.Transport); ok && policy.Proxy == nil {
		resp, err = (&policyHTTPClient{client: client}).do(req)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("上游 HTTP %d", resp.StatusCode)
	}
	limited := io.LimitReader(resp.Body, maxNSFWJSONBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if len(data) > maxNSFWJSONBytes {
		return errors.New("上游 JSON 超过大小上限")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("上游返回了无法解析的 JSON")
	}
	return nil
}

func fetchImage(ctx context.Context, client *http.Client, rawURL, referer string) ([]byte, error) {
	if client == nil {
		return nil, errors.New("HTTP 客户端未初始化")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("Accept", "image/jpeg,image/png,image/gif")
	var resp *http.Response
	if policy, ok := client.Transport.(*http.Transport); ok && policy.Proxy == nil {
		resp, err = (&policyHTTPClient{client: client}).do(req)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("图片 HTTP %d", resp.StatusCode)
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch contentType {
	case "image/jpeg", "image/png", "image/gif":
	default:
		return nil, errors.New("上游不是受支持的图片类型")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxNSFWImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxNSFWImageBytes {
		return nil, errors.New("图片超过大小上限")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("图片无法完整解码")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageSide || cfg.Height > maxImageSide ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, errors.New("图片尺寸超过上限")
	}
	if format == "gif" {
		animated, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return nil, errors.New("GIF 无法完整解码")
		}
		if len(animated.Image) > maxGIFFrames {
			return nil, errors.New("GIF 帧数超过上限")
		}
	}
	return data, nil
}

func mediaTypeImage(data []byte) string {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	_ = cfg
	return strings.ToLower(format)
}
