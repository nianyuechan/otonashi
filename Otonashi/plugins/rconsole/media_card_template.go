package rconsole

import (
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

// Placeholders embedded in the six rconsole media-card templates. The shared
// palette, 760 px shell, glass wash, four-petal motif and footer lockup live in
// pluginkit so every card uses one source of truth.
const (
	mediaCardBaseCSSPlaceholder   = "/*__OTONASHI_MEDIA_CARD_BASE_CSS__*/"
	mediaCardFooterCSSPlaceholder = "/*__OTONASHI_MEDIA_CARD_FOOTER_CSS__*/"
	mediaCardMotifPlaceholder     = "<!--__OTONASHI_MEDIA_CARD_MOTIF__-->"
)

// injectMediaCardShared expands the shared pluginkit fragments into one
// embedded template. Templates keep only their card-specific declarations,
// which follow the shared blocks and therefore win the cascade.
func injectMediaCardShared(raw string) string {
	replacer := strings.NewReplacer(
		mediaCardBaseCSSPlaceholder, string(pluginkit.MediaCardBaseCSS()),
		mediaCardFooterCSSPlaceholder, string(pluginkit.MediaCardFooterCSS()),
		mediaCardMotifPlaceholder, string(pluginkit.MediaCardMotifSVG()),
	)
	return replacer.Replace(raw)
}

func init() {
	cardHTML = []byte(injectMediaCardShared(string(cardHTML)))
	xhhCardHTML = []byte(injectMediaCardShared(string(xhhCardHTML)))
	neteaseCardHTML = []byte(injectMediaCardShared(string(neteaseCardHTML)))
	douyinCardHTML = []byte(injectMediaCardShared(string(douyinCardHTML)))
	miyousheCardHTML = []byte(injectMediaCardShared(string(miyousheCardHTML)))
	xhsCardHTML = []byte(injectMediaCardShared(string(xhsCardHTML)))
}
