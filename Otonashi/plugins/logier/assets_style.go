package logier

// The original logier-plugin help/sign templates used remote QQ avatars, remote
// random illustrations and the public hitokoto API. Otonashi stays offline: the
// artwork below is the plugin's own local fallback material, resized for the
// rendered card and embedded as data URIs so go-render's default egress policy
// never has to allow a network subresource.

import (
	"embed"
	"encoding/base64"
)

//go:embed assets/sign-illustration.jpg
var signIllustrationJPEG []byte

//go:embed assets/help-main.png
var helpMainPNG []byte

//go:embed assets/help-icon.png
var helpIconSpritePNG []byte

//go:embed assets/help-logier-icon.png
var helpLogierIconPNG []byte

//go:embed assets/help-deer-icon.png
var helpDeerIconPNG []byte

//go:embed assets/help-notice-icon.svg
var helpNoticeIconSVG []byte

//go:embed assets/help-games-icon.svg
var helpGamesIconSVG []byte

//go:embed assets/help-tools-icon.svg
var helpToolsIconSVG []byte

//go:embed assets/covers
var helpCoverAssets embed.FS

var (
	signIllustrationDataURI = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(signIllustrationJPEG)
	helpMainDataURI         = "data:image/png;base64," + base64.StdEncoding.EncodeToString(helpMainPNG)
	helpIconSpriteDataURI   = "data:image/png;base64," + base64.StdEncoding.EncodeToString(helpIconSpritePNG)
	helpLogierIconDataURI   = "data:image/png;base64," + base64.StdEncoding.EncodeToString(helpLogierIconPNG)
	helpDeerIconDataURI     = "data:image/png;base64," + base64.StdEncoding.EncodeToString(helpDeerIconPNG)
	helpNoticeIconDataURI   = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(helpNoticeIconSVG)
	helpGamesIconDataURI    = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(helpGamesIconSVG)
	helpToolsIconDataURI    = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(helpToolsIconSVG)
)
