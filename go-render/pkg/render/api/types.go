package api

import (
	"fmt"
	"strings"
	"time"
)

const (
	CodeInvalidArgument    = "invalid_argument"
	CodeUnauthorized       = "unauthorized"
	CodeTimeout            = "timeout"
	CodePageCrashed        = "page_crashed"
	CodeBrowserUnavailable = "browser_unavailable"
	CodeQueueFull          = "queue_full"
	CodeUnavailable        = "unavailable"
	CodeInternal           = "internal"
	WaitLoad               = "load"
	WaitDOMContentLoaded   = "dom_content_loaded"
	WaitNetworkIdle        = "network_idle"
	// WaitDocumentStable waits for the document to be fully usable without the
	// fixed network-idle silence window: fonts loaded, every <img> and CSS
	// background image decoded, and two animation frames painted. It is the
	// right choice for self-contained cards whose assets are inline data URIs;
	// network_idle remains the default for pages that fetch over the network.
	WaitDocumentStable   = "document_stable"
	defaultTimeoutMS     = 10000
	defaultWidth         = 800
	defaultHeight        = 600
	maxViewportSide      = 8192
	maxDeviceScaleFactor = 4.0
)

type Request struct {
	HTML    string  `json:"html"`
	Options Options `json:"options"`
}

type Options struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
	OmitBackground    bool    `json:"omit_background,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

type ErrorResponse struct {
	Error *Error `json:"error"`
}

// Readiness is the render pool snapshot served by GET /readyz. Ready is true
// only when the service is started, has workers, and its Chromium instance is
// alive; the counters explain what an operator needs to know when it is false.
// It contains no configuration, filesystem path, or page content.
type Readiness struct {
	Ready             bool   `json:"ready"`
	Status            string `json:"status"`
	Reason            string `json:"reason,omitempty"`
	Workers           int    `json:"workers"`
	IdleWorkers       int    `json:"idle_workers"`
	BusyWorkers       int    `json:"busy_workers"`
	Queued            int    `json:"queued"`
	BrowserAlive      bool   `json:"browser_alive"`
	BrowserGeneration uint64 `json:"browser_generation"`
}

func (r *Request) Validate(maxTimeout time.Duration) *Error {
	if strings.TrimSpace(r.HTML) == "" {
		return invalid("html must not be empty")
	}
	if r.Options.Width < 0 || r.Options.Width > maxViewportSide {
		return invalid("width must be between 1 and 8192")
	}
	if r.Options.Height < 0 || r.Options.Height > maxViewportSide {
		return invalid("height must be between 1 and 8192")
	}
	if r.Options.Width == 0 {
		r.Options.Width = defaultWidth
	}
	if r.Options.Height == 0 {
		r.Options.Height = defaultHeight
	}
	if r.Options.DeviceScaleFactor < 0 || r.Options.DeviceScaleFactor > maxDeviceScaleFactor {
		return invalid("device_scale_factor must be between 0.1 and 4")
	}
	if r.Options.DeviceScaleFactor == 0 {
		r.Options.DeviceScaleFactor = 1
	} else if r.Options.DeviceScaleFactor < 0.1 {
		return invalid("device_scale_factor must be between 0.1 and 4")
	}
	if r.Options.TimeoutMS < 0 {
		return invalid("timeout_ms must not be negative")
	}
	if r.Options.TimeoutMS == 0 {
		r.Options.TimeoutMS = defaultTimeoutMS
	}
	if maxTimeout > 0 && time.Duration(r.Options.TimeoutMS)*time.Millisecond > maxTimeout {
		return invalid(fmt.Sprintf("timeout_ms must not exceed %d", maxTimeout.Milliseconds()))
	}
	if r.Options.WaitUntil == "" {
		r.Options.WaitUntil = WaitLoad
	}
	switch r.Options.WaitUntil {
	case WaitLoad, WaitDOMContentLoaded, WaitNetworkIdle, WaitDocumentStable:
	default:
		return invalid("wait_until must be load, dom_content_loaded, network_idle, or document_stable")
	}
	if len(r.Options.WaitSelector) > 2048 {
		return invalid("wait_selector must not exceed 2048 bytes")
	}
	return nil
}

func invalid(message string) *Error {
	return &Error{Code: CodeInvalidArgument, Message: message}
}
