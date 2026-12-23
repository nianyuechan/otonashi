package phigros

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var saveDifficultyNames = []string{"EZ", "HD", "IN", "AT"}

const (
	b30PhiSlots      = 3
	b30BestSlots     = 27
	b30TotalSlots    = b30PhiSlots + b30BestSlots
	b30PlainTopCount = 10
)

// b30Entry is one ranked chart score after catalog matching.
type b30Entry struct {
	SongID     string
	Title      string
	Difficulty string
	Constant   float64
	Score      int
	Acc        float64
	RKS        float64
	Grade      string
	FC         bool
}

// b30Result is the computed player RKS breakdown. Phi holds up to 3 100%-ACC
// charts (highest RKS first); Best holds up to 27 highest-RKS charts (which may
// include charts that also appear in Phi, matching the game's B30 rule).
type b30Result struct {
	Phi         []b30Entry
	Best        []b30Entry
	TotalRKS    float64
	P3Mean      float64
	B27Mean     float64
	RecordCount int
}

func b30EntryLess(a, b b30Entry) bool {
	if math.Abs(a.RKS-b.RKS) > 1e-12 {
		return a.RKS > b.RKS
	}
	if math.Abs(a.Acc-b.Acc) > 1e-12 {
		return a.Acc > b.Acc
	}
	if math.Abs(a.Constant-b.Constant) > 1e-12 {
		return a.Constant > b.Constant
	}
	if a.SongID != b.SongID {
		return a.SongID < b.SongID
	}
	return a.Difficulty < b.Difficulty
}

func songLookupMaps(songs []Song) (exact map[string]Song, lower map[string]Song) {
	exact = make(map[string]Song, len(songs))
	lower = make(map[string]Song, len(songs))
	for _, song := range songs {
		id := strings.TrimSpace(song.ID)
		if id == "" {
			continue
		}
		exact[id] = song
		lowerKey := strings.ToLower(id)
		if _, taken := lower[lowerKey]; !taken {
			lower[lowerKey] = song
		}
	}
	return exact, lower
}

// computeB30 applies the Phigros RKS rule: Phi 3 = the three highest-RKS charts
// with 100% ACC, Best 27 = the 27 highest-RKS charts (any ACC; charts below 70%
// ACC contribute a single-chart RKS of 0 but still occupy a slot when fewer
// than 27 positive scores exist). Total RKS = (sum(Phi3) + sum(Best27)) / 30;
// missing slots contribute 0 while the denominator stays 30.
func computeB30(records map[string]*[saveLevelCount]saveChartRecord, songs []Song) b30Result {
	exact, lower := songLookupMaps(songs)
	all := make([]b30Entry, 0, len(records))
	for songID, slots := range records {
		if slots == nil {
			continue
		}
		canonicalID := canonicalSaveSongID(songID)
		if canonicalID == "" {
			continue
		}
		song, ok := exact[canonicalID]
		if !ok {
			song, ok = lower[strings.ToLower(canonicalID)]
		}
		for level := 0; level < saveLevelCount; level++ {
			record := slots[level]
			if record.Score <= 0 {
				continue
			}
			diffName := saveDifficultyNames[level]
			constant := 0.0
			if ok {
				if chart, exists := song.Charts[diffName]; exists {
					constant = chart.Constant
				}
			}
			rks := 0.0
			if constant >= minChartConstant {
				if computed, _, err := calcRKS(constant, record.Acc); err == nil {
					rks = computed
				}
			}
			title := strings.TrimSpace(song.Title)
			if !ok || title == "" {
				title = canonicalID
			}
			all = append(all, b30Entry{
				SongID:     canonicalID,
				Title:      title,
				Difficulty: diffName,
				Constant:   constant,
				Score:      record.Score,
				Acc:        record.Acc,
				RKS:        rks,
				Grade:      calcGrade(record.Acc),
				FC:         record.FC,
			})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return b30EntryLess(all[i], all[j]) })
	phi := make([]b30Entry, 0, b30PhiSlots)
	for _, entry := range all {
		if len(phi) >= b30PhiSlots {
			break
		}
		if entry.Acc >= 100-calcEpsilon {
			phi = append(phi, entry)
		}
	}
	best := all
	if len(best) > b30BestSlots {
		best = best[:b30BestSlots]
	}
	sumPhi, sumBest := 0.0, 0.0
	for _, entry := range phi {
		sumPhi += entry.RKS
	}
	for _, entry := range best {
		sumBest += entry.RKS
	}
	return b30Result{
		Phi:         phi,
		Best:        append([]b30Entry(nil), best...),
		TotalRKS:    (sumPhi + sumBest) / float64(b30TotalSlots),
		P3Mean:      sumPhi / float64(b30PhiSlots),
		B27Mean:     sumBest / float64(b30BestSlots),
		RecordCount: len(all),
	}
}

// b30CardEntry is one cell of the B30 glass card.
type b30CardEntry struct {
	Slot         string
	Title        string
	Difficulty   string
	DiffTone     string
	ConstantText string
	ScoreText    string
	AccText      string
	RKSText      string
	Grade        string
	GradeTone    string
	FCTag        string
	CoverURI     template.URL
	HasCover     bool
	Placeholder  bool
}

// b30CardData is the template model for b30_card.html.
type b30CardData struct {
	Nickname       string
	DataText       string
	UpdatedAt      string
	ChallengeBadge string
	TotalRKS       string
	P3Mean         string
	B27Mean        string
	RecordCount    int
	BestCountText  string
	Phi            []b30CardEntry
	Best           []b30CardEntry
	CoverURI       template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (b30CardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS layers the validated inline picture beneath the shared
// gradient; an empty URI keeps the gradient-only backdrop.
func (d b30CardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

func difficultyTone(name string) string {
	tone := strings.ToLower(strings.TrimSpace(name))
	if tone == "" {
		return "na"
	}
	return tone
}

func buildB30CardEntry(slot string, entry b30Entry, coverFor func(string) template.URL) b30CardEntry {
	cover := template.URL("")
	if coverFor != nil && entry.SongID != "" {
		cover = coverFor(entry.SongID)
	}
	fcTag := ""
	if entry.FC {
		fcTag = "FC"
	}
	return b30CardEntry{
		Slot:         slot,
		Title:        entry.Title,
		Difficulty:   entry.Difficulty,
		DiffTone:     difficultyTone(entry.Difficulty),
		ConstantText: fmt.Sprintf("%.1f", entry.Constant),
		ScoreText:    strconv.Itoa(entry.Score),
		AccText:      fmt.Sprintf("%.2f%%", entry.Acc),
		RKSText:      fmt.Sprintf("%.4f", entry.RKS),
		Grade:        entry.Grade,
		GradeTone:    gradeTone(entry.Grade),
		FCTag:        fcTag,
		CoverURI:     cover,
		HasCover:     cover != "",
	}
}

func playerChallengeRank(data *cloudSaveData) int {
	if data == nil {
		return 0
	}
	if rank := data.Summary.ChallengeModeRank; rank != 0 {
		return rank
	}
	return data.Progress.ChallengeModeRank
}

func displayNickname(data *cloudSaveData) string {
	if data == nil {
		return "Phigros 玩家"
	}
	if nickname := strings.TrimSpace(data.Nickname); nickname != "" {
		return nickname
	}
	return "Phigros 玩家"
}

func buildB30CardData(data *cloudSaveData, result b30Result, coverFor func(string) template.URL, backdrop template.URL) b30CardData {
	phiEntries := make([]b30CardEntry, 0, b30PhiSlots)
	for slot := 0; slot < b30PhiSlots; slot++ {
		label := fmt.Sprintf("φ%d", slot+1)
		if slot < len(result.Phi) {
			phiEntries = append(phiEntries, buildB30CardEntry(label, result.Phi[slot], coverFor))
		} else {
			phiEntries = append(phiEntries, b30CardEntry{Slot: label, Placeholder: true})
		}
	}
	bestEntries := make([]b30CardEntry, 0, len(result.Best))
	for index, entry := range result.Best {
		bestEntries = append(bestEntries, buildB30CardEntry(fmt.Sprintf("B%d", index+1), entry, coverFor))
	}
	bestCountText := "暂无有效成绩"
	if len(result.Best) > 0 {
		bestCountText = fmt.Sprintf("B1–B%d", len(result.Best))
	}
	return b30CardData{
		Nickname:       displayNickname(data),
		DataText:       formatSaveMoney(data.Progress.Money),
		UpdatedAt:      data.UpdatedAtText,
		ChallengeBadge: formatChallengeModeRank(playerChallengeRank(data)),
		TotalRKS:       fmt.Sprintf("%.4f", result.TotalRKS),
		P3Mean:         fmt.Sprintf("%.4f", result.P3Mean),
		B27Mean:        fmt.Sprintf("%.4f", result.B27Mean),
		RecordCount:    result.RecordCount,
		BestCountText:  bestCountText,
		Phi:            phiEntries,
		Best:           bestEntries,
		CoverURI:       backdrop,
	}
}

func b30GradeSuffix(entry b30Entry) string {
	suffix := entry.Grade
	if entry.FC {
		suffix += "/FC"
	}
	return suffix
}

// formatB30Text is the plain-text fallback (missing renderer or render error):
// total RKS, P3/B27 means and the top 10 chart details.
func formatB30Text(data *cloudSaveData, result b30Result) string {
	var builder strings.Builder
	builder.WriteString("Phigros B30 查分\n")
	fmt.Fprintf(&builder, "玩家：%s · 总 RKS：%.4f\n", displayNickname(data), result.TotalRKS)
	fmt.Fprintf(&builder, "P3 均值：%.4f · B27 均值：%.4f\n", result.P3Mean, result.B27Mean)
	fmt.Fprintf(&builder, "挑战模式：%s · Data：%s · 存档时间：%s\n", formatChallengeModeRank(playerChallengeRank(data)), formatSaveMoney(data.Progress.Money), data.UpdatedAtText)
	if len(result.Phi) == 0 {
		builder.WriteString("Phi 3：暂无 100% ACC 成绩\n")
	} else {
		builder.WriteString("Phi 3：\n")
		for index, entry := range result.Phi {
			fmt.Fprintf(&builder, "φ%d. [%s %.1f] %s — %.2f%% · %.4f（%s）\n",
				index+1, entry.Difficulty, entry.Constant, entry.Title, entry.Acc, entry.RKS, b30GradeSuffix(entry))
		}
	}
	if len(result.Best) == 0 {
		builder.WriteString("Best 27：暂无有效成绩")
		return builder.String()
	}
	limit := len(result.Best)
	if limit > b30PlainTopCount {
		limit = b30PlainTopCount
	}
	fmt.Fprintf(&builder, "Best 27（前 %d 条，共 %d 条）：\n", limit, len(result.Best))
	for index := 0; index < limit; index++ {
		entry := result.Best[index]
		fmt.Fprintf(&builder, "B%d. [%s %.1f] %s — %.2f%% · %.4f（%s）\n",
			index+1, entry.Difficulty, entry.Constant, entry.Title, entry.Acc, entry.RKS, b30GradeSuffix(entry))
	}
	return strings.TrimRight(builder.String(), "\n")
}

func b30CardViewportHeight(bestCount int) int {
	rows := (bestCount + 2) / 3
	if rows < 1 {
		rows = 1
	}
	height := 760 + rows*196
	if height < defaultCardViewportHeight {
		return defaultCardViewportHeight
	}
	return height
}

// b30CoverResolver returns a memoized low-resolution cover lookup (illLow
// first, then ill) so the 30-cell card never inlines 30 full-size originals.
func (p *plugin) b30CoverResolver(cfg Config) func(string) template.URL {
	cache := map[string]template.URL{}
	return func(songID string) template.URL {
		if songID == "" || p == nil || p.catalog == nil {
			return ""
		}
		if uri, ok := cache[songID]; ok {
			return uri
		}
		uri := template.URL(p.catalog.LoadLowResCoverDataURI(cfg, songID))
		cache[songID] = uri
		return uri
	}
}

// renderB30Card renders the glass B30 card and falls back to formatB30Text on
// missing renderer, render error or card compression failure.
func (p *plugin) renderB30Card(ctx context.Context, c *sdk.Context, card b30CardData, fallback string) (sdk.Result, error) {
	if _, err := p.renderGlassCard(ctx, c, b30CardTemplate, card, fallback, b30CardViewportHeight(len(card.Best))); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}
