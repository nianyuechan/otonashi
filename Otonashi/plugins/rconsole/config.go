package rconsole

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultMaxVideoMB = 70
	maxVideoMBLimit   = 512
)

type settings struct {
	Enabled    bool
	SendVideo  bool
	MaxVideoMB int64
}

func readSettings(view sdk.ConfigView) settings {
	config := settings{Enabled: true, SendVideo: true, MaxVideoMB: defaultMaxVideoMB}
	if view == nil {
		return config
	}
	if raw, ok := view.Get("enabled"); ok {
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err == nil {
			config.Enabled = enabled
		}
	}
	if raw, ok := view.Get("send_video"); ok {
		var sendVideo bool
		if err := json.Unmarshal(raw, &sendVideo); err == nil {
			config.SendVideo = sendVideo
		}
	}
	if raw, ok := view.Get("max_video_mb"); ok {
		var limit int64
		if err := json.Unmarshal(raw, &limit); err == nil && limit > 0 && limit <= maxVideoMBLimit {
			config.MaxVideoMB = limit
		}
	}
	return config
}
