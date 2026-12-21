package mcbridge

import (
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	statusCardWidth       = 760
	statusCardScaleFactor = 2
	statusCardBodyWidth   = 646
	maxCardMOTDRunes      = 500
	maxSampleNameRunes    = 32
)

const statusCardCSS = `
.mc-body {
  position: relative;
  z-index: 1;
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding: 24px 28px 22px;
}

.mc-head {
  display: flex;
  align-items: center;
  gap: 16px;
  min-height: 76px;
}

.mc-icon-wrap {
  flex: 0 0 76px;
  width: 76px;
  height: 76px;
  border-radius: 18px;
  padding: 5px;
  background: linear-gradient(145deg, rgba(255, 255, 255, 0.94), rgba(211, 226, 255, 0.76));
  border: 1px solid rgba(255, 255, 255, 0.95);
  box-shadow: 0 10px 24px rgba(70, 99, 176, 0.16), inset 0 0 0 1px rgba(106, 133, 230, 0.16);
}

.mc-icon {
  width: 64px;
  height: 64px;
  border-radius: 12px;
  object-fit: cover;
  display: block;
}

.mc-icon-fallback {
  color: #6a85e6;
  background: linear-gradient(145deg, #eef4ff, #dbe7ff);
  padding: 9px;
}

.mc-heading {
  min-width: 0;
  flex: 1 1 auto;
}

.mc-kicker {
  font-size: 11.5px;
  line-height: 16px;
  font-weight: 700;
  letter-spacing: 0.16em;
  color: #6f7fab;
  margin-bottom: 4px;
}

.mc-title {
  font-size: 26px;
  line-height: 34px;
  font-weight: 700;
  color: #1b244d;
  overflow-wrap: anywhere;
}

.mc-address {
  margin-top: 4px;
  font-size: 14px;
  line-height: 20px;
  color: #4f5f91;
  font-family: ui-monospace, "SFMono-Regular", Consolas, monospace;
  overflow-wrap: anywhere;
}

.mc-badges {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.mc-badge {
  display: inline-flex;
  align-items: center;
  min-height: 30px;
  padding: 4px 12px;
  border-radius: 999px;
  border: 1px solid rgba(106, 133, 230, 0.24);
  background: linear-gradient(180deg, rgba(255, 255, 255, 0.86), rgba(232, 241, 255, 0.74));
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.85);
  color: #2b386b;
  font-size: 13px;
  line-height: 20px;
  font-weight: 600;
  overflow-wrap: anywhere;
}

.mc-version {
  color: #384a85;
}

.mc-latency {
  color: #315a9c;
}

.mc-online {
  color: #2c6480;
}

.mc-panel {
  position: relative;
  padding: 14px 16px;
  border-radius: 16px;
  border: 1px solid rgba(106, 133, 230, 0.18);
  background: linear-gradient(160deg, rgba(255, 255, 255, 0.78), rgba(235, 243, 255, 0.56));
  box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.86);
}

.mc-section-label {
  margin-bottom: 7px;
  font-size: 11.5px;
  line-height: 16px;
  font-weight: 700;
  letter-spacing: 0.13em;
  color: #6f7fab;
}

.mc-motd {
  font-size: 15px;
  line-height: 24px;
  color: #26325f;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.mc-player-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.mc-player-pill {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  padding: 4px 10px;
  border-radius: 999px;
  border: 1px solid rgba(106, 133, 230, 0.22);
  background: rgba(255, 255, 255, 0.72);
  color: #3d4f88;
  font-size: 13px;
  line-height: 18px;
  overflow-wrap: anywhere;
}

.mc-empty {
  font-size: 13px;
  line-height: 20px;
  color: #6f7fab;
}

.mc-body .card-footer {
  margin-top: 2px;
}
`

const statusCardHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>Minecraft 服务器状态</title>
<style>
__OTONASHI_MEDIA_BASE_CSS__
__MCBRIDGE_CARD_CSS__
__OTONASHI_MEDIA_FOOTER_CSS__
</style>
</head>
<body>
<div class="oto-card">
  <div class="oto-glass-wash"></div>
  __OTONASHI_MEDIA_MOTIF_SVG__
  <div class="mc-body">
    <header class="mc-head">
      <div class="mc-icon-wrap">
        {{if .HasIcon}}<img class="mc-icon" src="{{.IconURL}}" alt="服务器图标">{{else}}<svg class="mc-icon mc-icon-fallback" viewBox="0 0 64 64" fill="none" aria-hidden="true"><path d="M32 6 55 19v26L32 58 9 45V19L32 6Z" fill="currentColor" opacity="0.18"/><path d="M32 6 55 19 32 32 9 19 32 6Z" fill="currentColor" opacity="0.82"/><path d="M9 19l23 13v26L9 45V19Z" fill="currentColor" opacity="0.48"/><path d="M55 19 32 32v26l23-13V19Z" fill="currentColor" opacity="0.64"/><path d="M24 27v10l8 5 8-5V27" stroke="#ffffff" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" opacity="0.84"/></svg>{{end}}
      </div>
      <div class="mc-heading">
        <div class="mc-kicker">MINECRAFT · JAVA EDITION</div>
        <h1 class="mc-title">{{.Title}}</h1>
        <div class="mc-address">{{.Address}}</div>
      </div>
    </header>

    <section class="mc-badges" aria-label="服务器指标">
      <span class="mc-badge mc-version">{{.VersionLabel}}</span>
      <span class="mc-badge mc-latency">{{.LatencyLabel}}</span>
      <span class="mc-badge mc-online">{{.OnlineLabel}}</span>
    </section>

    <section class="mc-panel mc-motd-panel">
      <div class="mc-section-label">MOTD</div>
      <div class="mc-motd">{{if .HasMOTD}}{{.MOTD}}{{else}}（服务器未提供 MOTD）{{end}}</div>
    </section>

    <section class="mc-panel mc-players-panel">
      <div class="mc-section-label">在线玩家样本</div>
      {{if .HasSamples}}<div class="mc-player-list">{{range .Samples}}<span class="mc-player-pill">{{.}}</span>{{end}}</div>{{else}}<div class="mc-empty">暂无公开的在线玩家样本</div>{{end}}
    </section>

    <footer class="card-footer" id="ready">
      <span class="footer-brand">
        <svg viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="M12 2.5C13.6 7 17 10.4 21.5 12C17 13.6 13.6 17 12 21.5C10.4 17 7 13.6 2.5 12C7 10.4 10.4 7 12 2.5Z" fill="currentColor" opacity="0.85"/></svg>
        OTONASHI · 音无
      </span>
      <span>MCBRIDGE · STATUS</span>
    </footer>
  </div>
</div>
</body>
</html>`

var cardTemplate, cardTemplateErr = sdk.ParseHTMLTemplate("mcbridge.card", strings.NewReplacer(
	"__OTONASHI_MEDIA_BASE_CSS__", string(pluginkit.MediaCardBaseCSS()),
	"__MCBRIDGE_CARD_CSS__", statusCardCSS,
	"__OTONASHI_MEDIA_FOOTER_CSS__", string(pluginkit.MediaCardFooterCSS()),
	"__OTONASHI_MEDIA_MOTIF_SVG__", string(pluginkit.MediaCardMotifSVG()),
).Replace(statusCardHTML))

type statusCardData struct {
	Title        string
	Address      string
	VersionLabel string
	LatencyLabel string
	OnlineLabel  string
	MOTD         string
	HasMOTD      bool
	Samples      []string
	HasSamples   bool
	IconURL      template.URL
	HasIcon      bool
}

func buildStatusCardData(title string, res StatusResult) statusCardData {
	address := strings.TrimSpace(res.Address)
	if address == "" {
		address = "未知地址"
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = address
	}
	version := strings.TrimSpace(res.Version)
	if version == "" {
		if res.Protocol > 0 {
			version = fmt.Sprintf("协议 %d", res.Protocol)
		} else {
			version = "未知版本"
		}
	}
	online := res.Online
	if online < 0 {
		online = 0
	}
	maxPlayers := res.Max
	if maxPlayers < 0 {
		maxPlayers = 0
	}
	latency := res.LatencyMS
	if latency < 0 {
		latency = 0
	}
	motd := strings.TrimSpace(res.MOTD)
	if len([]rune(motd)) > maxCardMOTDRunes {
		runes := []rune(motd)
		motd = string(runes[:maxCardMOTDRunes]) + "…"
	}
	samples := make([]string, 0, len(res.SamplePlayers))
	for _, sample := range res.SamplePlayers {
		name := strings.TrimSpace(sample)
		if name == "" {
			continue
		}
		if len([]rune(name)) > maxSampleNameRunes {
			name = string([]rune(name)[:maxSampleNameRunes]) + "…"
		}
		samples = append(samples, name)
		if len(samples) >= slpMaxSamplePlayers {
			break
		}
	}
	icon := sanitizeFavicon(res.FaviconDataURI)
	data := statusCardData{
		Title:        title,
		Address:      address,
		VersionLabel: version,
		LatencyLabel: fmt.Sprintf("%d ms", latency),
		OnlineLabel:  fmt.Sprintf("%d / %d", online, maxPlayers),
		MOTD:         motd,
		HasMOTD:      motd != "",
		Samples:      samples,
		HasSamples:   len(samples) > 0,
	}
	if icon != "" {
		data.HasIcon = true
		data.IconURL = template.URL(icon)
	}
	return data
}

func renderStatusCardHTML(title string, res StatusResult) (string, statusCardData, error) {
	data := buildStatusCardData(title, res)
	if cardTemplateErr != nil {
		return "", data, cardTemplateErr
	}
	html, err := cardTemplate.Render(data)
	if err != nil {
		return "", data, err
	}
	return html, data, nil
}

// statusCardHeight conservatively estimates the rendered card height so the
// footer is never clipped even with long titles, MOTDs, or many players.
func statusCardHeight(data statusCardData) int {
	height := 390 // shell, paddings, header icon, panels and footer baseline
	titleLines := estimateWrappedLines(data.Title, 26, 600)
	if titleLines > 2 {
		height += (titleLines - 2) * 34
	}
	addressLines := estimateWrappedLines(data.Address, 14, 600)
	if addressLines > 1 {
		height += (addressLines - 1) * 20
	}
	badgeRows := estimateBadgeRows(data)
	if badgeRows > 1 {
		height += (badgeRows - 1) * 38
	}
	motdText := data.MOTD
	if motdText == "" {
		motdText = "（服务器未提供 MOTD）"
	}
	motdLines := estimateWrappedLines(motdText, 15, statusCardBodyWidth-34)
	if motdLines < 1 {
		motdLines = 1
	}
	height += motdLines * 26
	playerRows := estimatePlayerRows(data.Samples)
	if playerRows < 1 {
		playerRows = 1
	}
	height += playerRows * 34
	return int(math.Ceil(float64(height)))
}

func estimateWrappedLines(text string, fontSize, maxWidth float64) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	lines := 0
	for _, paragraph := range strings.Split(text, "\n") {
		lines++
		width := 0.0
		for _, r := range paragraph {
			units := 0.56
			if r == '\t' {
				units = 1.0
			} else if r >= 0x2e80 {
				units = 1.0
			}
			glyph := units * fontSize
			if width > 0 && width+glyph > maxWidth {
				lines++
				width = 0
			}
			width += glyph
		}
	}
	return lines
}

func estimateBadgeRows(data statusCardData) int {
	items := []string{data.VersionLabel, data.LatencyLabel, data.OnlineLabel}
	rows := 1
	used := 0.0
	const gap = 8.0
	const maxWidth = 690.0
	for _, item := range items {
		if item == "" {
			continue
		}
		width := float64(len([]rune(item)))*13.0 + 26.0
		if width > maxWidth {
			width = maxWidth
		}
		if used > 0 && used+gap+width > maxWidth {
			rows++
			used = 0
		}
		if used > 0 {
			used += gap
		}
		used += width
	}
	return rows
}

func estimatePlayerRows(samples []string) int {
	if len(samples) == 0 {
		return 1
	}
	rows := 1
	used := 0.0
	const gap = 8.0
	const maxWidth = 660.0
	for _, sample := range samples {
		width := float64(len([]rune(sample)))*13.0 + 20.0
		if width > maxWidth {
			width = maxWidth
		}
		if used > 0 && used+gap+width > maxWidth {
			rows++
			used = 0
		}
		if used > 0 {
			used += gap
		}
		used += width
	}
	return rows
}

func formatStatusText(res StatusResult) string {
	address := strings.TrimSpace(res.Address)
	if address == "" {
		address = "未知地址"
	}
	version := strings.TrimSpace(res.Version)
	if version == "" {
		if res.Protocol > 0 {
			version = fmt.Sprintf("协议 %d", res.Protocol)
		} else {
			version = "未知版本"
		}
	}
	online := res.Online
	if online < 0 {
		online = 0
	}
	maxPlayers := res.Max
	if maxPlayers < 0 {
		maxPlayers = 0
	}
	latency := res.LatencyMS
	if latency < 0 {
		latency = 0
	}
	motd := strings.TrimSpace(res.MOTD)
	if motd == "" {
		motd = "（无）"
	}
	var builder strings.Builder
	builder.WriteString("【Minecraft 服务器状态】\n")
	builder.WriteString("地址：")
	builder.WriteString(address)
	builder.WriteString("\n版本：")
	builder.WriteString(version)
	if res.Protocol > 0 && version != fmt.Sprintf("协议 %d", res.Protocol) {
		builder.WriteString(fmt.Sprintf("（协议 %d）", res.Protocol))
	}
	builder.WriteString(fmt.Sprintf("\n在线：%d / %d\n延迟：%d ms\nMOTD：%s\n", online, maxPlayers, latency, motd))
	if len(res.SamplePlayers) > 0 {
		builder.WriteString("在线玩家：")
		builder.WriteString(strings.Join(res.SamplePlayers, "、"))
	} else {
		builder.WriteString("在线玩家：（无公开样本）")
	}
	return builder.String()
}
