package app

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestToRenderRequestPreservesLegacyCaptureOptions(t *testing.T) {
	request := sdk.RenderRequest{HTML: "<p>ok</p>", Options: sdk.RenderOptions{
		CaptureSelector: "#container",
		ImageFormat:     "jpeg",
		ImageQuality:    90,
	}}
	converted := toRenderRequest(request)
	if converted.Options.CaptureSelector != "#container" || converted.Options.ImageFormat != "jpeg" || converted.Options.ImageQuality != 90 {
		t.Fatalf("render bridge dropped legacy capture options: %+v", converted.Options)
	}
}
