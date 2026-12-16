package sdk

import (
	"context"
	"errors"
	"time"
)

// MaxRenderImageBytes is the largest rendered image a plugin should send in one message.
// 8 MiB becomes roughly 11 MiB after the base64 encoding the OneBot array
// format uses, so the limit keeps one card from dominating a send budget.
const MaxRenderImageBytes = 8 << 20

// WaitDocumentStable is the RenderOptions.WaitUntil value for self-contained
// pages: the render service waits for fonts, every <img> and CSS background
// image to decode, then two animation frames. It replaces the fixed
// network-idle silence window for cards whose assets are inline data URIs, and
// leaves network_idle available for pages that really fetch over the network.
const WaitDocumentStable = "document_stable"

var (
	// ErrRenderUnavailable reports a render attempt when the core injected no
	// render backend. It is distinct from ErrNotRunning and
	// ErrCapabilityRequired so a plugin can tell "this deployment cannot
	// render" from "my plugin generation has stopped" and "I never declared
	// the capability".
	ErrRenderUnavailable = errors.New("plugin render backend is unavailable")
	// ErrRenderImageTooLarge reports a successful render whose image exceeds
	// MaxRenderImageBytes. A plugin should answer with text instead of sending
	// that image.
	ErrRenderImageTooLarge = errors.New("render image exceeds the send limit")
)

// RenderRequest describes one HTML to image render. Only HTML and the options
// below cross the contract: plugins never see the HTTP request, retry policy,
// auth token, or response classification.
type RenderRequest struct {
	HTML string
	// FilePath optionally renders a local HTML file through the render
	// service's file:// path instead of inline HTML. It is only honoured when
	// the service is started with an allowlisted file root; the inline-HTML
	// contract remains the default and the fallback for other cards.
	FilePath string
	Options  RenderOptions
}

// RenderOptions mirrors the viewport and wait settings understood by the
// render service. Zero values keep the service defaults, so a plugin that only
// cares about the card size can set Width and Height and nothing else.
type RenderOptions struct {
	Width             int
	Height            int
	DeviceScaleFactor float64
	// Timeout bounds one service-side render. Zero lets the service derive it
	// from the client timeout of the deployment.
	Timeout time.Duration
	// WaitUntil is "", "load", "dom_content_loaded", "network_idle", or
	// "document_stable". Zero keeps the service default.
	WaitUntil string
	// WaitSelector waits for one CSS selector before capturing. Optional and
	// limited to 2048 bytes by the render service.
	WaitSelector string
	// OmitBackground captures the page's default background as transparent.
	// The HTML must keep the desired transparent regions unpainted; false keeps
	// the existing default-background behavior for every other card.
	OmitBackground bool
	// CaptureSelector captures the first matching element instead of the viewport.
	CaptureSelector string
	// ImageFormat is "", "png", or "jpeg". Empty keeps the PNG default.
	ImageFormat string
	// ImageQuality is the JPEG quality. Zero uses the service default.
	ImageQuality int
}

// RenderImage is one image produced by the render service. Format is "png" or
// "jpeg"; Width and Height describe the captured pixels.
type RenderImage struct {
	Data   []byte
	Width  int
	Height int
	Format string
}

// RenderOutcome is the result of RenderWithFallback. Exactly one of Image and
// Text carries the usable payload: Image on success, Text on failure. Err
// keeps the classified error for logging and is never required for a readable
// reply.
type RenderOutcome struct {
	Image *RenderImage
	Text  string
	Err   error
}

// Renderer renders HTML card templates into images.
//
// Context.Render and TaskContext.Render are always non-nil facades over this
// interface, and they gate every call in three layers before the backend is
// touched:
//
//  1. the plugin's runtime generation is alive, otherwise ErrNotRunning;
//  2. the plugin descriptor declares CapabilityRender, otherwise a wrapped
//     ErrCapabilityRequired;
//  3. the core injected a render backend, otherwise ErrRenderUnavailable.
//
// Render reports a successful capture or the classified backend error, and
// rejects an image larger than MaxRenderImageBytes with ErrRenderImageTooLarge.
// RenderWithFallback never fails silently: it returns either an image or a
// readable Chinese text fallback, so a plugin can reply with text instead of
// dropping the interaction. Data returned by either method is a copy, so a
// plugin cannot corrupt the backend or a later call by mutating it.
//
// Implementations must be safe for concurrent use: one facade is shared by all
// events of the plugin generation.
type Renderer interface {
	Render(context.Context, RenderRequest) (RenderImage, error)
	RenderWithFallback(context.Context, RenderRequest) RenderOutcome
}
