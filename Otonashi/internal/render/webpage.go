package render

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxWebpageScreenshotBytes = 8 << 20

type WebpageRequest struct {
	URL     string         `json:"url"`
	Mode    string         `json:"mode,omitempty"`
	Options WebpageOptions `json:"options"`
}

type WebpageOptions struct {
	Width          int      `json:"width,omitempty"`
	Height         int      `json:"height,omitempty"`
	TimeoutMS      int      `json:"timeout_ms,omitempty"`
	WaitUntil      string   `json:"wait_until,omitempty"`
	MaxTextRunes   int      `json:"max_text_runes,omitempty"`
	ImageFormat    string   `json:"image_format,omitempty"`
	ImageQuality   int      `json:"image_quality,omitempty"`
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	BlockedDomains []string `json:"blocked_domains,omitempty"`
}

type WebpageResult struct {
	URL           string
	FinalURL      string
	Title         string
	Description   string
	Keywords      string
	Text          string
	TextTruncated bool
	StatusCode    int
	Redirects     []string
	ContentType   string
	Screenshot    []byte
}

// InspectWebpage calls the independent POST /v1/webpage endpoint. It shares
// the client's concurrency slot and HTTP transport, but never the card
// renderer's endpoint or payload shape.
func (c *Client) InspectWebpage(ctx context.Context, request WebpageRequest) (WebpageResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return WebpageResult{}, webpageContextError(err, 0)
	}
	if err := c.validateWebpageRequest(&request); err != nil {
		return WebpageResult{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return WebpageResult{}, &Error{Kind: ErrorInvalidArgument, Code: "encode_request", Message: "无法编码网页检查请求", Err: err}
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return WebpageResult{}, webpageContextError(ctx.Err(), 0)
	}
	var lastErr *Error
	for attempt := 1; attempt <= c.maxRetries+1; attempt++ {
		result, webpageErr := c.doWebpageAttempt(ctx, payload, attempt)
		if webpageErr == nil {
			return result, nil
		}
		lastErr = webpageErr
		if ctx.Err() != nil || !retryable(webpageErr.Kind) || attempt > c.maxRetries {
			return WebpageResult{}, webpageErr
		}
		if err := sleep(ctx, c.retryBackoff<<uint(attempt-1)); err != nil {
			return WebpageResult{}, webpageContextError(err, attempt)
		}
	}
	return WebpageResult{}, lastErr
}

func (c *Client) validateWebpageRequest(request *WebpageRequest) *Error {
	invalid := func(message string) *Error {
		return &Error{Kind: ErrorInvalidArgument, Code: "invalid_argument", Message: message}
	}
	if len(request.URL) > 2048 {
		return invalid("url 不能超过 2048 字节")
	}
	parsed, err := url.Parse(strings.TrimSpace(request.URL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return invalid("url 必须是绝对 http:// 或 https:// 地址")
	}
	if parsed.User != nil {
		return invalid("url 不能包含凭据")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return invalid("url 只允许 http:// 或 https://")
	}
	switch request.Mode {
	case "", "extract", "screenshot", "both":
	default:
		return invalid("mode 必须是 extract、screenshot 或 both")
	}
	if request.Mode == "" {
		request.Mode = "extract"
	}
	if request.Options.Width < 0 || request.Options.Width > 4096 || request.Options.Height < 0 || request.Options.Height > 4096 {
		return invalid("视口尺寸必须在 1 到 4096 之间")
	}
	if request.Options.Width == 0 {
		request.Options.Width = 1280
	}
	if request.Options.Height == 0 {
		request.Options.Height = 900
	}
	if request.Options.TimeoutMS < 0 {
		return invalid("timeout_ms 不能为负数")
	}
	if request.Options.TimeoutMS == 0 {
		request.Options.TimeoutMS = int(c.timeout / time.Millisecond)
		if request.Options.TimeoutMS == 0 {
			request.Options.TimeoutMS = 1
		}
	}
	switch request.Options.WaitUntil {
	case "", "load", "dom_content_loaded", "network_idle":
	default:
		return invalid("wait_until 必须是 load、dom_content_loaded 或 network_idle")
	}
	if request.Options.WaitUntil == "" {
		request.Options.WaitUntil = "load"
	}
	if request.Options.MaxTextRunes < 0 || request.Options.MaxTextRunes > 20000 {
		return invalid("max_text_runes 必须在 0 到 20000 之间")
	}
	if request.Options.MaxTextRunes == 0 {
		request.Options.MaxTextRunes = 6000
	}
	switch strings.ToLower(strings.TrimSpace(request.Options.ImageFormat)) {
	case "":
		request.Options.ImageFormat = "png"
	case "png", "jpeg":
		request.Options.ImageFormat = strings.ToLower(strings.TrimSpace(request.Options.ImageFormat))
	default:
		return invalid("image_format 必须是 png 或 jpeg")
	}
	if request.Options.ImageQuality < 0 || request.Options.ImageQuality > 100 {
		return invalid("image_quality 必须在 0 到 100 之间")
	}
	return nil
}

func (c *Client) doWebpageAttempt(ctx context.Context, payload []byte, attempt int) (WebpageResult, *Error) {
	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	httpRequest, err := http.NewRequestWithContext(requestCtx, http.MethodPost, c.baseURL+"/v1/webpage", bytes.NewReader(payload))
	if err != nil {
		return WebpageResult{}, &Error{Kind: ErrorInvalidArgument, Code: "build_request", Message: "无法创建网页检查请求", Attempts: attempt, Err: err}
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	if c.authToken != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	response, err := c.httpClient.Do(httpRequest)
	if err != nil {
		if ctx.Err() != nil {
			return WebpageResult{}, webpageContextError(ctx.Err(), attempt)
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
			return WebpageResult{}, &Error{Kind: ErrorTimeout, Code: "http_timeout", Message: "网页检查请求超时", Attempts: attempt, Err: err}
		}
		return WebpageResult{}, &Error{Kind: ErrorUnavailable, Code: "http_unavailable", Message: "网页检查服务连接失败", Attempts: attempt, Err: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return WebpageResult{}, c.webpageResponseError(response, attempt)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, c.maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return WebpageResult{}, webpageContextError(ctx.Err(), attempt)
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
			return WebpageResult{}, &Error{Kind: ErrorTimeout, Code: "http_timeout", Message: "网页检查请求超时", StatusCode: response.StatusCode, Attempts: attempt, Err: err}
		}
		return WebpageResult{}, &Error{Kind: ErrorUnavailable, Code: "read_response", Message: "读取网页检查响应失败", StatusCode: response.StatusCode, Attempts: attempt, Err: err}
	}
	if int64(len(data)) > c.maxResponseBytes {
		return WebpageResult{}, &Error{Kind: ErrorWebpageTooLarge, Code: "response_too_large", Message: "网页检查响应超过大小上限", StatusCode: response.StatusCode, Attempts: attempt}
	}
	var wire webpageWireResponse
	if err := json.Unmarshal(data, &wire); err != nil {
		return WebpageResult{}, &Error{Kind: ErrorUnavailable, Code: "invalid_response", Message: "网页检查服务返回了无效 JSON", StatusCode: response.StatusCode, Attempts: attempt, Err: err}
	}
	result := WebpageResult{
		URL:           wire.URL,
		FinalURL:      wire.FinalURL,
		Title:         wire.Title,
		Description:   wire.Description,
		Keywords:      wire.Keywords,
		Text:          wire.Text,
		TextTruncated: wire.TextTruncated,
		StatusCode:    wire.StatusCode,
		Redirects:     wire.Redirects,
		ContentType:   wire.ContentType,
		Screenshot:    wire.Screenshot,
	}
	if len(result.Screenshot) > maxWebpageScreenshotBytes {
		return WebpageResult{}, &Error{Kind: ErrorWebpageTooLarge, Code: "webpage_too_large", Message: "网页截图超过 8 MiB", StatusCode: response.StatusCode, Attempts: attempt}
	}
	if len(result.Screenshot) > 0 {
		_, format, err := image.DecodeConfig(bytes.NewReader(result.Screenshot))
		if err != nil {
			return WebpageResult{}, &Error{Kind: ErrorInvalidImage, Code: "invalid_image", Message: "网页截图不是有效的 PNG/JPEG", StatusCode: response.StatusCode, Attempts: attempt, Err: err}
		}
		if format != "png" && format != "jpeg" {
			return WebpageResult{}, &Error{Kind: ErrorInvalidImage, Code: "invalid_image", Message: "网页截图格式不是 PNG/JPEG", StatusCode: response.StatusCode, Attempts: attempt}
		}
	}
	return result, nil
}

type webpageWireResponse struct {
	URL           string   `json:"url"`
	FinalURL      string   `json:"final_url"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Keywords      string   `json:"keywords"`
	Text          string   `json:"text"`
	TextTruncated bool     `json:"text_truncated"`
	StatusCode    int      `json:"status_code"`
	Redirects     []string `json:"redirects"`
	ContentType   string   `json:"content_type"`
	Screenshot    []byte   `json:"screenshot"`
}

func (c *Client) webpageResponseError(response *http.Response, attempt int) *Error {
	payload, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var body wireErrorResponse
	_ = json.Unmarshal(payload, &body)
	code := "http_status"
	message := http.StatusText(response.StatusCode)
	if body.Error != nil {
		if strings.TrimSpace(body.Error.Code) != "" {
			code = body.Error.Code
		}
		if strings.TrimSpace(body.Error.Message) != "" {
			message = body.Error.Message
		}
	}
	kind := ErrorUnavailable
	switch {
	case code == "webpage_disabled":
		kind = ErrorWebpageDisabled
	case code == "webpage_blocked" || response.StatusCode == http.StatusForbidden:
		kind = ErrorWebpageBlocked
	case code == "webpage_too_large" || response.StatusCode == http.StatusRequestEntityTooLarge:
		kind = ErrorWebpageTooLarge
	case response.StatusCode == http.StatusGatewayTimeout || response.StatusCode == http.StatusRequestTimeout:
		kind = ErrorTimeout
	case response.StatusCode == http.StatusUnauthorized:
		kind = ErrorUnauthorized
	case response.StatusCode >= 400 && response.StatusCode <= 499 && response.StatusCode != http.StatusTooManyRequests:
		// Remaining 4xx answers (404, 405, 422, ...) are caller-side outcomes;
		// retrying them only wastes the retry budget.
		kind = ErrorInvalidArgument
	}
	return &Error{Kind: kind, Code: code, Message: message, StatusCode: response.StatusCode, Attempts: attempt}
}

func webpageContextError(err error, attempts int) *Error {
	kind := ErrorUnavailable
	code := "canceled"
	message := "网页检查请求已取消"
	if errors.Is(err, context.DeadlineExceeded) {
		kind = ErrorTimeout
		code = "context_timeout"
		message = "网页检查请求超过调用方期限"
	}
	return &Error{Kind: kind, Code: code, Message: message, Attempts: attempts, Err: err}
}
