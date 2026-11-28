package renderer

import (
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

func TestWebpageDomainPolicyOnlyFiltersMainFrameDocuments(t *testing.T) {
	const mainFrame = cdp.FrameID("main")
	request := api.WebpageRequest{
		Mode: api.ModeScreenshot,
		Options: api.WebpageOptions{
			AllowedDomains: []string{"example.com"},
			BlockedDomains: []string{"ads.example.com"},
		},
	}
	cases := []struct {
		name     string
		url      string
		resource network.ResourceType
		frame    cdp.FrameID
		allowed  bool
		block    bool
	}{
		{name: "allowed document", url: "https://example.com/", resource: network.ResourceTypeDocument, frame: mainFrame, allowed: true},
		{name: "allowed subdomain document", url: "https://news.example.com/", resource: network.ResourceTypeDocument, frame: mainFrame, allowed: true},
		{name: "blocked subdomain document", url: "https://ads.example.com/", resource: network.ResourceTypeDocument, frame: mainFrame, allowed: true, block: true},
		{name: "outside allowlist document", url: "https://evil.test/", resource: network.ResourceTypeDocument, frame: mainFrame, allowed: true, block: true},
		{name: "lookalike suffix document", url: "https://notexample.com/", resource: network.ResourceTypeDocument, frame: mainFrame, allowed: true, block: true},
		{name: "cdn image outside allowlist", url: "https://cdn.evil.test/hero.png", resource: network.ResourceTypeImage, frame: mainFrame, allowed: true},
		{name: "blocked-domain image still allowed", url: "https://ads.example.com/pixel.png", resource: network.ResourceTypeImage, frame: mainFrame, allowed: true},
		{name: "iframe document outside allowlist", url: "https://embed.evil.test/", resource: network.ResourceTypeDocument, frame: cdp.FrameID("child"), allowed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event := &fetch.EventRequestPaused{
				Request:      &network.Request{URL: tc.url},
				ResourceType: tc.resource,
				FrameID:      tc.frame,
			}
			allowed, block := webpageRequestDecision(request, event, mainFrame)
			if allowed != tc.allowed || block != tc.block {
				t.Fatalf("decision = %v,%v, want %v,%v", allowed, block, tc.allowed, tc.block)
			}
		})
	}
}

func TestWebpageDomainDeniedUsesBlockedBeforeAllowed(t *testing.T) {
	if !webpageDomainDenied("https://ads.example.com/", []string{"example.com"}, []string{"ads.example.com"}) {
		t.Fatal("blocked domain must override the allowlist")
	}
	if webpageDomainDenied("https://example.com/", []string{"example.com"}, nil) {
		t.Fatal("allowed exact domain was denied")
	}
	if webpageDomainDenied("https://other.test/", nil, nil) {
		t.Fatal("empty policies must not restrict domains")
	}
}
