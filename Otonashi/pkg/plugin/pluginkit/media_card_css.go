package pluginkit

import "html/template"

// mediaCardBaseCSS is the shared shell for the 760 px crystal-glass media
// cards. It owns the indigo/periwinkle palette, the reset, the card frame, the
// default ice-blue glass wash, and the four-petal motif placement. Cards that
// need a lighter wash (for example NetEase with a blurred cover backdrop)
// override .oto-glass-wash after this block in their own template.
const mediaCardBaseCSS = `:root {
  --indigo-900: #1b244d;
  --indigo-800: #2b386b;
  --indigo-600: #4f5f91;
  --indigo-500: #6f7fab;
  --periwinkle-500: #6a85e6;
  --periwinkle-400: #87a0f2;
}

* {
  box-sizing: border-box;
  margin: 0;
  padding: 0;
}

html, body {
  width: 760px;
  background: transparent;
  font-family: "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  color: var(--indigo-900);
  -webkit-font-smoothing: antialiased;
}

.oto-card {
  position: relative;
  width: 760px;
  border-radius: 28px;
  overflow: hidden;
  background: linear-gradient(158deg, #fcfdff 0%, #f1f6ff 52%, #e6eeff 100%);
  border: 1px solid rgba(255, 255, 255, 0.96);
  box-shadow: inset 0 0 0 1px rgba(106, 133, 230, 0.2);
  isolation: isolate;
}

.oto-glass-wash {
  position: absolute;
  inset: 0;
  background:
    radial-gradient(circle at 88% 8%, rgba(169, 196, 255, 0.36) 0%, rgba(169, 196, 255, 0) 46%),
    radial-gradient(circle at 8% 92%, rgba(135, 160, 242, 0.22) 0%, rgba(135, 160, 242, 0) 48%),
    linear-gradient(180deg, rgba(255, 255, 255, 0.72) 0%, rgba(246, 250, 255, 0.84) 100%);
  z-index: -1;
  pointer-events: none;
}

/* 音无四瓣花与星芒极淡底纹 */
.oto-motif {
  position: absolute;
  right: 18px;
  bottom: 48px;
  width: 126px;
  height: 126px;
  opacity: 0.085;
  pointer-events: none;
  z-index: -1;
}`

// mediaCardFooterCSS is the shared unframed footer row and brand lockup.
// Templates whose divider, line-height or shadow differs keep only the
// overriding declarations after this block in their own template.
const mediaCardFooterCSS = `.card-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding-top: 11px;
  border-top: 1px solid rgba(106, 133, 230, 0.14);
  font-size: 11.5px;
  font-weight: 600;
  color: var(--indigo-500);
  letter-spacing: 0.11em;
}

.footer-brand {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--indigo-600);
}

.footer-brand svg {
  width: 14px;
  height: 14px;
  color: var(--periwinkle-500);
}`

// mediaCardMotifSVG is the shared four-petal flower and star-spark motif.
const mediaCardMotifSVG = `<svg class="oto-motif" viewBox="0 0 120 120" fill="none" aria-hidden="true">
  <path d="M60 12 C69 34, 86 51, 108 60 C86 69, 69 86, 60 108 C51 86, 34 69, 12 60 C34 51, 51 34, 60 12 Z" stroke="#6a85e6" stroke-width="3" fill="rgba(106,133,230,0.16)" />
  <circle cx="60" cy="60" r="8" fill="#6a85e6" />
  <path d="M98 18 L101 25 L108 28 L101 31 L98 38 L95 31 L88 28 L95 25 Z" fill="#6a85e6" />
</svg>`

// MediaCardBaseCSS returns the shared 760 px crystal-glass media-card shell.
// It is typed template.CSS so templates can embed it without contextual
// escaping; it contains no remote fonts, images or links.
func MediaCardBaseCSS() template.CSS {
	return template.CSS(mediaCardBaseCSS)
}

// MediaCardFooterCSS returns the shared unframed footer row and brand lockup
// for the media cards. Cards with a different divider or line-height append
// only overriding declarations after this block.
func MediaCardFooterCSS() template.CSS {
	return template.CSS(mediaCardFooterCSS)
}

// MediaCardMotifSVG returns the shared four-petal Otonashi motif markup.
func MediaCardMotifSVG() template.HTML {
	return template.HTML(mediaCardMotifSVG)
}
