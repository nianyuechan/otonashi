package phigros

// score.go implements the single-song personal score card (#phi单曲 / #phi score):
// it reads the caller's bound cloud save and lines up the four difficulty slots
// against the catalog entry for the requested song.

import (
	"context"
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var scoreDifficultyLevels = map[string]int{
	"EZ": saveLevelEZ,
	"HD": saveLevelHD,
	"IN": saveLevelIN,
	"AT": saveLevelAT,
}

// scoreRowData is one difficulty line of the score card.
type scoreRowData struct {
	Difficulty   string
	DiffTone     string
	ConstantText string
	Played       bool
	ScoreText    string
	AccText      string
	RKSText      string
	Grade        string
	GradeTone    string
	FCTag        string
}

// scoreCardData is the template model for score_card.html.
type scoreCardData struct {
	ID          string
	Title       string
	Composer    string
	Illustrator string
	Chapter     string
	BPM         string
	Nickname    string
	TotalRKS    string
	Rows        []scoreRowData
	CoverURI    template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (scoreCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS layers the validated inline picture beneath the shared
// gradient; an empty URI keeps the gradient-only backdrop.
func (d scoreCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

func lookupSongRecordSlots(data *cloudSaveData, songID string) *[saveLevelCount]saveChartRecord {
	if data == nil || data.Records == nil {
		return nil
	}
	canonical := canonicalSaveSongID(songID)
	if slots := data.Records[canonical]; slots != nil {
		return slots
	}
	for rawID, slots := range data.Records {
		if slots != nil && strings.EqualFold(canonicalSaveSongID(rawID), canonical) {
			return slots
		}
	}
	return nil
}

// buildScoreRows always returns the four EZ/HD/IN/AT rows in order; slots with
// no scored record stay Played=false and render as 「未游玩」.
func buildScoreRows(data *cloudSaveData, song Song) []scoreRowData {
	slots := lookupSongRecordSlots(data, song.ID)
	rows := make([]scoreRowData, 0, len(difficultyOrder))
	for _, diff := range difficultyOrder {
		row := scoreRowData{Difficulty: diff, DiffTone: difficultyTone(diff)}
		chart, hasChart := song.Charts[diff]
		if hasChart {
			row.ConstantText = fmt.Sprintf("%.1f", chart.Constant)
		} else {
			row.ConstantText = "—"
		}
		if level, ok := scoreDifficultyLevels[diff]; ok && slots != nil {
			record := slots[level]
			if record.Score > 0 {
				row.Played = true
				row.ScoreText = strconv.Itoa(record.Score)
				row.AccText = fmt.Sprintf("%.2f%%", record.Acc)
				rks := 0.0
				if hasChart && chart.Constant >= minChartConstant {
					if computed, _, err := calcRKS(chart.Constant, record.Acc); err == nil {
						rks = computed
					}
				}
				row.RKSText = fmt.Sprintf("%.4f", rks)
				row.Grade = calcGrade(record.Acc)
				row.GradeTone = gradeTone(row.Grade)
				if record.FC {
					row.FCTag = "FC"
				}
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func buildScoreCardData(data *cloudSaveData, totalRKS float64, song Song, coverURI string) scoreCardData {
	return scoreCardData{
		ID:          song.ID,
		Title:       song.Title,
		Composer:    fallbackUnknown(song.Composer),
		Illustrator: fallbackUnknown(song.Illustrator),
		Chapter:     strings.TrimSpace(song.Chapter),
		BPM:         fallbackDash(song.BPM),
		Nickname:    displayNickname(data),
		TotalRKS:    fmt.Sprintf("%.4f", totalRKS),
		Rows:        buildScoreRows(data, song),
		CoverURI:    template.URL(coverURI),
	}
}

func scoreGradeSuffix(row scoreRowData) string {
	suffix := row.Grade
	if row.FCTag != "" {
		suffix += "/" + row.FCTag
	}
	return suffix
}

// formatScoreText is the plain-text fallback (missing renderer or render error).
func formatScoreText(data *cloudSaveData, totalRKS float64, song Song, rows []scoreRowData) string {
	var builder strings.Builder
	builder.WriteString("Phigros 单曲成绩\n")
	if song.ID != "" {
		fmt.Fprintf(&builder, "曲目：%s（ID：%s）\n", song.Title, song.ID)
	} else {
		fmt.Fprintf(&builder, "曲目：%s\n", song.Title)
	}
	fmt.Fprintf(&builder, "玩家：%s · 总 RKS：%.4f\n", displayNickname(data), totalRKS)
	for _, row := range rows {
		header := strings.TrimSpace(fmt.Sprintf("%s %s", row.Difficulty, row.ConstantText))
		if !row.Played {
			fmt.Fprintf(&builder, "%s：未游玩\n", header)
			continue
		}
		fmt.Fprintf(&builder, "%s：%s · %s · RKS %s（%s）\n", header, row.ScoreText, row.AccText, row.RKSText, scoreGradeSuffix(row))
	}
	return strings.TrimRight(builder.String(), "\n")
}

// handleScore renders the personal score card for the requested song.
func (p *plugin) handleScore(ctx context.Context, c *sdk.Context, cfg Config, query string) (sdk.Result, error) {
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, "插件存储未就绪，暂时无法查询单曲成绩。")
	}
	userID := saveStoreUserID(c)
	if userID <= 0 {
		return pluginkit.ReplyText(ctx, c, "无法识别当前用户。")
	}
	token, ok, err := loadStoredSessionToken(ctx, c.Store, userID)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "读取绑定信息失败，请稍后重试。")
	}
	if !ok {
		return pluginkit.ReplyText(ctx, c, "尚未绑定 TapTap sessionToken，请先私聊发送：#phi绑定 <sessionToken>")
	}
	if p.saveClient == nil || p.catalog == nil {
		return pluginkit.ReplyText(ctx, c, "云存档客户端未就绪，请稍后重试。")
	}
	catalog := p.catalog.load(ctx, cfg)
	matches := findSongs(catalog.Songs, stripGuessWrappers(query))
	if len(matches) == 0 {
		message := fmt.Sprintf("未找到匹配「%s」的曲目，请尝试曲名、别名或曲目 ID。", strings.TrimSpace(query))
		if catalog.FromFallback {
			message += "\n" + fallbackCatalogNotice
		}
		return pluginkit.ReplyText(ctx, c, message)
	}
	song := matches[0]
	data, err := p.saveClient.fetchCloudSave(ctx, cfg, token)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, "查询成绩失败："+describeSaveError(err))
	}
	totalRKS := computeB30(data.Records, catalog.Songs).TotalRKS
	coverURI := p.catalog.LoadCoverDataURI(ctx, cfg, song)
	card := buildScoreCardData(data, totalRKS, song, coverURI)
	fallback := formatScoreText(data, totalRKS, song, card.Rows)
	if _, err := p.renderGlassCard(ctx, c, scoreCardTemplate, card, fallback, defaultCardViewportHeight); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
