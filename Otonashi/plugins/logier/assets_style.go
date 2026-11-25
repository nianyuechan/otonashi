package logier

// The original logier-plugin help/sign templates used remote QQ avatars, remote
// random illustrations and the public hitokoto API. Otonashi stays offline: the
// artwork below is the plugin's own local fallback material, resized for the
// rendered card and embedded as data URIs so go-render's default egress policy
// never has to allow a network subresource.

import (
	_ "embed"
	"encoding/base64"
)

//go:embed assets/sign-illustration.jpg
var signIllustrationJPEG []byte

//go:embed assets/help-main.png
var helpMainPNG []byte

//go:embed assets/help-bg.jpg
var helpBackgroundJPEG []byte

//go:embed assets/help-icon.png
var helpIconSpritePNG []byte

var (
	signIllustrationDataURI = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(signIllustrationJPEG)
	helpMainDataURI         = "data:image/png;base64," + base64.StdEncoding.EncodeToString(helpMainPNG)
	helpBackgroundDataURI   = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(helpBackgroundJPEG)
	helpIconSpriteDataURI   = "data:image/png;base64," + base64.StdEncoding.EncodeToString(helpIconSpritePNG)
)
