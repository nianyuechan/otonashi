package rconsole

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	neteasePickPattern   = regexp.MustCompile(`^#?(?:点歌|网易云点歌)\s*(.+)$`)
	neteaseListenPattern = regexp.MustCompile(`^#?听\s*([1-9][0-9]*)$`)
	neteasePlayPattern   = regexp.MustCompile(`^#?播放\s*(.+)$`)
)

type neteaseSelection struct {
	AccountID int64          `json:"account_id"`
	Scope     string         `json:"scope"`
	Query     string         `json:"query"`
	Tracks    []neteaseTrack `json:"tracks"`
	CreatedAt int64          `json:"created_at"`
}

type neteaseCardData struct {
	Query      string
	Songs      []neteaseCardTrack
	Cover      template.URL
	Background template.URL
}

func (data neteaseCardData) BackdropURI() template.URL {
	if data.Background != "" {
		return data.Background
	}
	return data.Cover
}

type neteaseCardTrack struct {
	Index    string
	Name     string
	Subtitle string
	Duration string
	Cover    template.URL
}

func (p *plugin) handleNeteasePick(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !neteaseEventReady(c) {
		return sdk.Next, nil
	}
	match := neteasePickPattern.FindStringSubmatch(neteaseMessageText(c.Event.Message))
	if len(match) != 2 {
		return sdk.Next, nil
	}
	query := normalizeNeteaseQuery(match[1])
	if query == "" {
		if err := replyNeteaseText(ctx, c, "请在 #点歌 后输入歌名或歌手，例如：#点歌 晴天"); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}
	if c.Store == nil {
		if err := replyNeteaseText(ctx, c, "点歌会话状态暂不可用，请稍后再试。"); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}

	account := accountID(c)
	tracks, err := p.searchNetease(ctx, c.Store, account, query)
	if err != nil {
		p.logger.Warn("rconsole netease search failed", "account", account, "error", err)
		text := "网易云搜索暂时不可用，请稍后再试。"
		if errors.Is(err, errNeteaseNoResults) {
			text = "没有找到与“" + query + "”匹配的歌曲，换个关键词试试。"
		}
		if sendErr := replyNeteaseText(ctx, c, text); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}

	scope := neteaseSessionScope(c.Event)
	selection := neteaseSelection{
		AccountID: account, Scope: scope, Query: query,
		Tracks: tracks, CreatedAt: p.now().Unix(),
	}
	payload, err := json.Marshal(selection)
	if err != nil {
		p.logger.Warn("rconsole netease selection marshal failed", "account", account)
		if sendErr := replyNeteaseText(ctx, c, "点歌状态保存失败，请稍后再试。"); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	if err := c.Store.Set(ctx, neteaseSelectionKey(account, scope), payload, neteaseSelectionTTL); err != nil {
		p.logger.Warn("rconsole netease selection save failed", "account", account, "error", err)
		if sendErr := replyNeteaseText(ctx, c, "点歌状态保存失败，请稍后再试。"); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}

	background := ""
	if c.Render != nil && buildNeteaseCardData(query, tracks).Cover == "" {
		background = p.helpBackground(ctx, c).URI
	}
	fallback := neteaseFallback(query, tracks)
	result := p.renderNeteaseCard(ctx, c.Store, c.Render, account, query, tracks, fallback, background)
	if result.Image {
		if _, err := c.Reply(ctx, result.Segment); err != nil {
			return sdk.Stop, fmt.Errorf("rconsole: send netease card: %w", err)
		}
		return sdk.Stop, nil
	}
	text := result.Text
	if text == "" {
		text = fallback
	}
	if _, err := c.Reply(ctx, sdk.Text(text)); err != nil {
		return sdk.Stop, fmt.Errorf("rconsole: send netease fallback: %w", err)
	}
	return sdk.Stop, nil
}

func (p *plugin) handleNeteaseListen(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !neteaseEventReady(c) {
		return sdk.Next, nil
	}
	match := neteaseListenPattern.FindStringSubmatch(neteaseMessageText(c.Event.Message))
	if len(match) != 2 {
		return sdk.Next, nil
	}
	if c.Store == nil {
		if err := replyNeteaseText(ctx, c, "选歌会话状态暂不可用，请重新 #点歌。"); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}
	number, err := strconv.Atoi(match[1])
	if err != nil || number <= 0 {
		if sendErr := replyNeteaseText(ctx, c, "试听序号无效，请发送 #听1 这样的正整数序号。"); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}

	account := accountID(c)
	scope := neteaseSessionScope(c.Event)
	selection, err := p.loadNeteaseSelection(ctx, c.Store, account, scope)
	if err != nil {
		text := "选歌列表已过期或尚未点歌，请先发送 #点歌 <关键词>。"
		if !errors.Is(err, sdk.ErrKeyNotFound) {
			p.logger.Warn("rconsole netease selection read failed", "account", account, "error", err)
			text = "选歌列表读取失败，请重新 #点歌。"
		}
		if sendErr := replyNeteaseText(ctx, c, text); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	if number > len(selection.Tracks) {
		text := fmt.Sprintf("序号超出范围，当前共 %d 首候选，请发送 #听1 ~ #听%d。", len(selection.Tracks), len(selection.Tracks))
		if len(selection.Tracks) == 0 {
			text = "选歌列表已过期或尚未点歌，请先发送 #点歌 <关键词>。"
		}
		if sendErr := replyNeteaseText(ctx, c, text); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	track := selection.Tracks[number-1]
	if track.SongID <= 0 {
		if sendErr := replyNeteaseText(ctx, c, "该候选歌曲信息无效，请重新 #点歌。"); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	streamURL, err := p.resolveNeteaseStream(ctx, track)
	if err != nil {
		p.logger.Warn("rconsole netease stream unavailable", "account", account, "song", track.SongID, "error", err)
		if sendErr := replyNeteaseText(ctx, c, neteaseAudioErrorText(err)); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	return p.sendNeteaseStream(ctx, c, track, streamURL)
}

func (p *plugin) handleNeteasePlay(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !neteaseEventReady(c) {
		return sdk.Next, nil
	}
	match := neteasePlayPattern.FindStringSubmatch(neteaseMessageText(c.Event.Message))
	if len(match) != 2 {
		return sdk.Next, nil
	}
	query := normalizeNeteaseQuery(match[1])
	if query == "" {
		if err := replyNeteaseText(ctx, c, "请在 #播放 后输入歌名或歌手，例如：#播放 晴天"); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}
	account := accountID(c)
	tracks, err := p.searchNetease(ctx, c.Store, account, query)
	if err != nil {
		p.logger.Warn("rconsole netease playback search failed", "account", account, "error", err)
		text := "网易云搜索暂时不可用，请稍后再试。"
		if errors.Is(err, errNeteaseNoResults) {
			text = "没有找到与“" + query + "”匹配的歌曲，换个关键词试试。"
		}
		if sendErr := replyNeteaseText(ctx, c, text); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}

	var lastErr error
	for _, track := range tracks {
		streamURL, resolveErr := p.resolveNeteaseStream(ctx, track)
		if resolveErr != nil {
			lastErr = resolveErr
			if errors.Is(resolveErr, errNeteaseUnsafeMedia) {
				break
			}
			continue
		}
		return p.sendNeteaseStream(ctx, c, track, streamURL)
	}
	if lastErr != nil {
		p.logger.Warn("rconsole netease playback stream unavailable", "account", account, "error", lastErr)
		if sendErr := replyNeteaseText(ctx, c, neteaseAudioErrorText(lastErr)); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	if sendErr := replyNeteaseText(ctx, c, "这些候选曲目暂不支持公开试听，换一首歌试试。"); sendErr != nil {
		return sdk.Stop, sendErr
	}
	return sdk.Stop, nil
}

func (p *plugin) searchNetease(ctx context.Context, store sdk.KVStore, account int64, query string) ([]neteaseTrack, error) {
	if p.netease == nil {
		return nil, errNeteaseSearchFailed
	}
	if store != nil {
		p.bindCardCache(store)
	}
	if p.cardCache == nil {
		p.bindCardCache(nil)
	}
	key := neteaseSearchCacheKey(account, query)
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, key, func(loadCtx context.Context) ([]byte, error) {
		tracks, searchErr := p.netease.search(loadCtx, query)
		if searchErr != nil {
			return nil, searchErr
		}
		encoded, marshalErr := json.Marshal(tracks)
		if marshalErr != nil {
			return nil, errNeteaseSearchFailed
		}
		return encoded, nil
	}, func(data []byte) bool {
		var tracks []neteaseTrack
		return json.Unmarshal(data, &tracks) == nil && len(tracks) > 0
	})
	if err != nil {
		return nil, err
	}
	var tracks []neteaseTrack
	if err := json.Unmarshal(payload, &tracks); err != nil || len(tracks) == 0 {
		return nil, errNeteaseSearchFailed
	}
	return tracks, nil
}

func (p *plugin) loadNeteaseSelection(ctx context.Context, store sdk.KVStore, account int64, scope string) (neteaseSelection, error) {
	if store == nil {
		return neteaseSelection{}, sdk.ErrKeyNotFound
	}
	payload, err := store.Get(ctx, neteaseSelectionKey(account, scope))
	if err != nil {
		return neteaseSelection{}, err
	}
	var selection neteaseSelection
	if err := json.Unmarshal(payload, &selection); err != nil {
		return neteaseSelection{}, err
	}
	if selection.AccountID != account || selection.Scope != scope || len(selection.Tracks) == 0 {
		return neteaseSelection{}, sdk.ErrKeyNotFound
	}
	return selection, nil
}

func (p *plugin) resolveNeteaseStream(ctx context.Context, track neteaseTrack) (string, error) {
	if p.netease == nil {
		return "", errNeteaseStreamMissing
	}
	audioCtx, cancel := context.WithTimeout(ctx, neteaseAudioURLTimeout)
	defer cancel()
	return p.netease.audioURL(audioCtx, track.SongID)
}

func (p *plugin) sendNeteaseStream(ctx context.Context, c *sdk.Context, track neteaseTrack, streamURL string) (sdk.Result, error) {
	if p.netease == nil || c == nil || c.Sender == nil {
		return sdk.Stop, nil
	}
	path, err := p.netease.downloadAudio(ctx, streamURL, p.tempDir)
	if err != nil {
		p.logger.Warn("rconsole netease audio download failed", "account", accountID(c), "song", track.SongID, "error", err)
		if sendErr := replyNeteaseText(ctx, c, neteaseAudioErrorText(err)); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	defer os.Remove(path)

	record, err := sdk.RecordFile(path)
	if err != nil {
		p.logger.Warn("rconsole netease record segment failed", "account", accountID(c), "song", track.SongID)
		if sendErr := replyNeteaseText(ctx, c, "试听语音文件不可用，请稍后再试。"); sendErr != nil {
			return sdk.Stop, sendErr
		}
		return sdk.Stop, nil
	}
	receipt := track.Name
	if subtitle := neteaseSubtitle(track.Artists, track.Album); subtitle != "" {
		receipt += " - " + subtitle
	}
	if _, err := c.Reply(ctx, sdk.Text(receipt), record); err != nil {
		return sdk.Stop, fmt.Errorf("rconsole: send netease audio: %w", err)
	}
	return sdk.Stop, nil
}

func (p *plugin) renderNeteaseCard(ctx context.Context, store sdk.KVStore, renderer sdk.Renderer, account int64, query string, tracks []neteaseTrack, fallback, background string) pluginkit.CardResult {
	if renderer == nil {
		return pluginkit.CardResult{Text: fallback, Err: sdk.ErrRenderUnavailable}
	}
	data := buildNeteaseCardData(query, tracks)
	if data.Cover == "" {
		data.Background = template.URL(background)
	}
	if store != nil {
		p.bindCardCache(store)
	}
	if p.cardCache == nil {
		p.bindCardCache(nil)
	}
	cacheKey := neteaseCardCacheKey(account, query)
	if data.Background != "" {
		cacheKey += ":" + neteaseQueryHash(background)
	}
	coverFailed := false
	payload, err := p.cardCache.LoadWithCachePolicy(ctx, cacheKey, func(loadCtx context.Context) ([]byte, error) {
		coverClient := p.http
		if p.netease != nil {
			coverClient = p.netease.cloneWithMediaRedirects()
		}
		firstCoverRequested := data.Cover != ""
		if data.Cover != "" {
			safe, safeErr := parseNeteaseMediaURL(string(data.Cover))
			if safeErr != nil {
				coverFailed = true
				data.Cover = ""
			} else {
				coverCtx, coverCancel := context.WithTimeout(loadCtx, coverTimeout)
				uri, coverErr := pluginkit.CoverDataURI(coverCtx, coverClient, safe.String(), 320)
				coverCancel()
				if coverErr != nil {
					coverFailed = true
					data.Cover = ""
					p.logger.Warn("rconsole netease cover failed", "account", account, "error", coverErr)
				} else {
					data.Cover = template.URL(uri)
				}
			}
		}
		for index := range data.Songs {
			if index == 0 && firstCoverRequested {
				data.Songs[index].Cover = data.Cover
				continue
			}
			if index >= len(tracks) {
				continue
			}
			safe, safeErr := parseNeteaseMediaURL(tracks[index].CoverURL)
			if safeErr != nil {
				continue
			}
			songCtx, songCancel := context.WithTimeout(loadCtx, coverTimeout)
			uri, coverErr := pluginkit.CoverDataURI(songCtx, coverClient, safe.String(), 96)
			songCancel()
			if coverErr != nil {
				coverFailed = true
				p.logger.Warn("rconsole netease song cover failed", "account", account, "index", index, "error", coverErr)
				continue
			}
			data.Songs[index].Cover = template.URL(uri)
		}
		card, cardErr := p.neteaseCardRenderer(renderer, neteaseCardHeight(len(data.Songs)))
		if cardErr != nil {
			return nil, cardErr
		}
		payload, renderErr := p.renderNeteaseCardPayload(loadCtx, card, data, fallback)
		if renderErr == nil {
			cacheRenderedCard(loadCtx, store, cacheKey, payload, !coverFailed)
		}
		return payload, renderErr
	}, func([]byte) bool {
		return !coverFailed
	})
	if err != nil {
		return pluginkit.CardResult{Text: fallback, Err: err}
	}
	return decodeCardPayload(payload, fallback)
}

func (p *plugin) neteaseCardRenderer(renderer sdk.Renderer, height int) (*pluginkit.CardRenderer, error) {
	if renderer == nil {
		return nil, sdk.ErrRenderUnavailable
	}
	if p.neteaseTemplate == nil {
		return nil, errors.New("rconsole: netease template is not initialized")
	}
	if height <= 0 {
		height = neteaseCardHeight(1)
	}
	if height > neteaseMaxCardHeight {
		height = neteaseMaxCardHeight
	}
	return pluginkit.NewCardRendererFromTemplate(renderer, p.neteaseTemplate, pluginkit.CardOptions{
		Width: pluginkit.PosterGlassWidth, Height: height, DeviceScaleFactor: 2,
		Timeout: 12 * time.Second, WaitUntil: sdk.WaitDocumentStable, WaitSelector: "#ready",
		OmitBackground: true,
	})
}

func (p *plugin) renderNeteaseCardPayload(ctx context.Context, card *pluginkit.CardRenderer, data neteaseCardData, fallback string) ([]byte, error) {
	result := card.Render(ctx, data, fallback)
	if !result.Image {
		if result.Err != nil {
			return nil, result.Err
		}
		return nil, errors.New("rconsole: netease card renderer returned text")
	}
	decoded, format, err := pluginkit.DecodeCardBytes(result.Segment)
	if err != nil {
		return nil, err
	}
	if len(decoded) > pluginkit.MaxCardBytes {
		return nil, errors.New("rconsole: rendered netease card exceeds the OneBot image budget")
	}
	return json.Marshal(cachedCard{Format: format, Data: decoded})
}

func buildNeteaseCardData(query string, tracks []neteaseTrack) neteaseCardData {
	if len(tracks) > neteaseMaxCandidates {
		tracks = tracks[:neteaseMaxCandidates]
	}
	keyword := normalizeNeteaseQuery(query)
	if keyword == "" {
		keyword = "网易云音乐"
	}
	if runes := []rune(keyword); len(runes) > 40 {
		keyword = string(runes[:40]) + "…"
	}
	data := neteaseCardData{Query: keyword}
	if len(tracks) > 0 && tracks[0].CoverURL != "" {
		data.Cover = template.URL(tracks[0].CoverURL)
	}
	for index, track := range tracks {
		data.Songs = append(data.Songs, neteaseCardTrack{
			Index: fmt.Sprintf("%02d", index+1), Name: track.Name,
			Subtitle: neteaseSubtitle(track.Artists, track.Album), Duration: track.Duration,
		})
	}
	return data
}

func neteaseCardHeight(count int) int {
	return neteaseCardLayoutHeight(count)
}

func neteaseFallback(query string, tracks []neteaseTrack) string {
	if len(tracks) > neteaseMaxCandidates {
		tracks = tracks[:neteaseMaxCandidates]
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "【网易云点歌】关键词：%s\n", normalizeNeteaseQuery(query))
	for index, track := range tracks {
		details := make([]string, 0, 2)
		if subtitle := neteaseSubtitle(track.Artists, track.Album); subtitle != "" {
			details = append(details, subtitle)
		}
		if duration := cleanNeteaseText(track.Duration); duration != "" {
			details = append(details, duration)
		}
		fmt.Fprintf(&builder, "%02d. %s", index+1, track.Name)
		if len(details) > 0 {
			fmt.Fprintf(&builder, " - %s", strings.Join(details, " · "))
		}
		builder.WriteString("\n")
	}
	if len(tracks) > 0 {
		fmt.Fprintf(&builder, "发送 #听1 ~ #听%d 即可试听", len(tracks))
	}
	return builder.String()
}

func neteaseAudioErrorText(err error) string {
	switch {
	case errors.Is(err, errNeteaseUnsafeMedia):
		return "该歌曲的试听地址未通过网易云官方域名校验，已拒绝下载。"
	case errors.Is(err, errNeteaseAudioTooLarge):
		return "该歌曲音频超过 30 MiB 上限，暂不发送。"
	case errors.Is(err, errNeteaseStreamMissing), errors.Is(err, errNeteaseInvalidSong):
		return "该歌曲暂不支持公开试听或需要 VIP，换一首试试。"
	default:
		return "试听音频获取失败，请稍后再试。"
	}
}

func neteaseSearchCacheKey(account int64, query string) string {
	return fmt.Sprintf("rconsole:netease:search:v2:%d:%s", account, neteaseQueryHash(query))
}

func neteaseCardCacheKey(account int64, query string) string {
	return fmt.Sprintf("rconsole:netease:card:v6:%d:%s", account, neteaseQueryHash(query))
}

func neteaseSelectionKey(account int64, scope string) string {
	return fmt.Sprintf("rconsole:netease:picks:v1:%d:%s", account, scope)
}

func neteaseQueryHash(query string) string {
	sum := sha256.Sum256([]byte(query))
	return hex.EncodeToString(sum[:16])
}

func neteaseSessionScope(event *sdk.Event) string {
	if event == nil {
		return "private:0"
	}
	if event.MessageType == "group" {
		return "group:" + strconv.FormatInt(event.GroupID, 10)
	}
	return "private:" + strconv.FormatInt(event.UserID, 10)
}

func neteaseMessageText(segments []sdk.Segment) string {
	var builder strings.Builder
	for _, segment := range segments {
		if !strings.EqualFold(segment.Type, "text") {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	return strings.TrimSpace(builder.String())
}

func neteaseEventReady(c *sdk.Context) bool {
	if c == nil || c.Event == nil || c.Sender == nil {
		return false
	}
	event := c.Event
	if event.PostType != "message" || (event.MessageType != "group" && event.MessageType != "private") {
		return false
	}
	if event.UserID <= 0 || event.SelfID <= 0 || event.UserID == event.SelfID {
		return false
	}
	if event.MessageType == "group" && event.GroupID <= 0 {
		return false
	}
	return readSettings(c.Config).Enabled
}

func replyNeteaseText(ctx context.Context, c *sdk.Context, text string) error {
	if c == nil || c.Sender == nil {
		return nil
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return err
}
