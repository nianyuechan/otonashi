package api

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWebpageValidateDefaultsAndBounds(t *testing.T) {
	request := WebpageRequest{URL: "https://example.com/a"}
	if err := request.Validate(DefaultWebpageLimits(30 * time.Second)); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if request.Mode != ModeExtract || request.Options.Width != 1280 || request.Options.Height != 900 ||
		request.Options.DeviceScaleFactor != 1 || request.Options.TimeoutMS != 15000 || request.Options.WaitUntil != WaitLoad ||
		request.Options.MaxTextRunes != 6000 || request.Options.ImageFormat != "png" {
		t.Fatalf("defaults not applied: %+v", request)
	}
	if request.URL != "https://example.com/a" {
		t.Fatalf("url normalized unexpectedly: %q", request.URL)
	}

	cases := []struct {
		name string
		req  WebpageRequest
		want string
	}{
		{name: "long url", req: WebpageRequest{URL: "https://example.com/" + strings.Repeat("a", 2100)}, want: "2048"},
		{name: "no host", req: WebpageRequest{URL: "https:///path"}, want: "host"},
		{name: "file scheme", req: WebpageRequest{URL: "file:///etc/passwd"}, want: "http or https"},
		{name: "userinfo", req: WebpageRequest{URL: "https://user:pass@example.com/"}, want: "userinfo"},
		{name: "bad port", req: WebpageRequest{URL: "https://example.com:8443/"}, want: "port"},
		{name: "non numeric port", req: WebpageRequest{URL: "https://example.com:abc/"}, want: "absolute"},
		{name: "bad mode", req: WebpageRequest{URL: "https://example.com/", Mode: "pdf"}, want: "mode"},
		{name: "wide viewport", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{Width: 4097}}, want: "width"},
		{name: "tall viewport", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{Height: 4097}}, want: "height"},
		{name: "bad scale", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{DeviceScaleFactor: 4.1}}, want: "device_scale_factor"},
		{name: "timeout over limit", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{TimeoutMS: 40000}}, want: "timeout_ms"},
		{name: "document stable not supported", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{WaitUntil: WaitDocumentStable}}, want: "wait_until"},
		{name: "negative text", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{MaxTextRunes: -1}}, want: "max_text_runes"},
		{name: "text too large", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{MaxTextRunes: 20001}}, want: "max_text_runes"},
		{name: "bad image format", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{ImageFormat: "webp"}}, want: "image_format"},
		{name: "negative quality", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{ImageFormat: "jpeg", ImageQuality: -1}}, want: "image_quality"},
		{name: "quality too high", req: WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{ImageFormat: "jpeg", ImageQuality: 101}}, want: "image_quality"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.req.Validate(DefaultWebpageLimits(30 * time.Second))
			if err == nil {
				t.Fatal("invalid request accepted")
			}
			if err.Code != CodeInvalidArgument || !strings.Contains(err.Message, tc.want) {
				t.Fatalf("error = %+v, want %q", err, tc.want)
			}
		})
	}
}

func TestWebpageValidateImageOptions(t *testing.T) {
	request := WebpageRequest{URL: "https://example.com/", Options: WebpageOptions{ImageFormat: " JPEG ", ImageQuality: 85}}
	if err := request.Validate(DefaultWebpageLimits(30 * time.Second)); err != nil {
		t.Fatalf("valid jpeg request rejected: %v", err)
	}
	if request.Options.ImageFormat != "jpeg" || request.Options.ImageQuality != 85 {
		t.Fatalf("image options = %+v", request.Options)
	}
}

func TestWebpageValidatePortWhitelist(t *testing.T) {
	limits := WebpageLimits{MaxTimeout: 30 * time.Second, AllowedPorts: map[int]bool{8080: true}}
	for _, raw := range []string{"http://example.com/", "https://example.com/", "http://example.com:8080/"} {
		request := WebpageRequest{URL: raw}
		err := request.Validate(limits)
		if raw == "http://example.com:8080/" {
			if err != nil {
				t.Fatalf("allowed port rejected: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Message, "allowed port") {
			t.Fatalf("%s was not rejected by port whitelist: %v", raw, err)
		}
	}
}

func TestWebpageValidateNormalizesDomainPolicies(t *testing.T) {
	request := WebpageRequest{
		URL: "https://example.com/",
		Options: WebpageOptions{
			AllowedDomains: []string{" Example.COM. ", "example.com", "news.example.com"},
			BlockedDomains: []string{"ADS.Example.COM."},
		},
	}
	if err := request.Validate(DefaultWebpageLimits(30 * time.Second)); err != nil {
		t.Fatalf("valid domain policy rejected: %v", err)
	}
	if got := request.Options.AllowedDomains; len(got) != 2 || got[0] != "example.com" || got[1] != "news.example.com" {
		t.Fatalf("allowed domains = %#v", got)
	}
	if got := request.Options.BlockedDomains; len(got) != 1 || got[0] != "ads.example.com" {
		t.Fatalf("blocked domains = %#v", got)
	}

	cases := []struct {
		name string
		opts WebpageOptions
		want string
	}{
		{name: "wildcard", opts: WebpageOptions{AllowedDomains: []string{"*.example.com"}}, want: "wildcard"},
		{name: "path", opts: WebpageOptions{BlockedDomains: []string{"example.com/path"}}, want: "wildcard or path"},
		{name: "empty", opts: WebpageOptions{AllowedDomains: []string{"  "}}, want: "empty"},
		{name: "leading dot", opts: WebpageOptions{AllowedDomains: []string{".example.com"}}, want: "start with a dot"},
		{name: "double dot", opts: WebpageOptions{AllowedDomains: []string{"example..com"}}, want: "empty labels"},
		{name: "whitespace", opts: WebpageOptions{AllowedDomains: []string{"exa mple.com"}}, want: "whitespace"},
		{name: "hyphen edge", opts: WebpageOptions{AllowedDomains: []string{"-example.com"}}, want: "hyphen"},
		{name: "too many", opts: WebpageOptions{AllowedDomains: manyDomains(65)}, want: "64"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := WebpageRequest{URL: "https://example.com/", Options: tc.opts}
			err := req.Validate(DefaultWebpageLimits(30 * time.Second))
			if err == nil || err.Code != CodeInvalidArgument || !strings.Contains(err.Message, tc.want) {
				t.Fatalf("error = %+v, want %q", err, tc.want)
			}
		})
	}
}

func manyDomains(count int) []string {
	result := make([]string, 0, count)
	for index := 0; index < count; index++ {
		result = append(result, "d"+strconv.Itoa(index)+".example.com")
	}
	return result
}
