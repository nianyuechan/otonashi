package profile

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const profileChangeUnsupportedText = "暂不支持该换配装指令。当前支持：换武器/光锥、换圣遗物/遗器套装、换命座、换天赋、换等级、满行迹（星铁）；跨角色/UID 取装备、单部位替换和换角色本体尚未迁移。"

func (p *plugin) handleProfileChange(ctx context.Context, c *sdk.Context, command profileChangeCommand) (result sdk.Result, err error) {
	if p.provider == nil {
		return sdk.Next, nil
	}
	if !p.started {
		return sdk.Stop, errors.New("miao profile plugin is not started")
	}
	match, err := p.characters.Resolve(command.Name, command.Game)
	if errors.Is(err, errUnknownCharacter) {
		return sdk.Next, nil
	}
	if err != nil {
		return sdk.Stop, err
	}
	if command.Unsupported != "" {
		message := profileChangeUnsupportedText
		if reason := strings.TrimSpace(command.Unsupported); reason != "" {
			message += "\n原因：" + reason
		}
		_, replyErr := c.Reply(ctx, sdk.Text(message))
		return sdk.Stop, replyErr
	}
	if command.Change == nil {
		_, replyErr := c.Reply(ctx, sdk.Text(profileChangeUnsupportedText))
		return sdk.Stop, replyErr
	}
	for _, token := range command.Change.Tokens {
		candidate, resolveErr := p.characters.Resolve(token, match.Game)
		if resolveErr == nil && candidate.Name != match.Name {
			_, replyErr := c.Reply(ctx, sdk.Text("换角色本体暂不支持；请用目标角色自己的面板命令查看。"))
			return sdk.Stop, replyErr
		}
	}
	request := Request{
		Name: match.Name, UID: command.UID, Mode: command.Mode,
		DamageIndex: command.DamageIndex, IndexIsInput: command.DamageIndex > 0,
		Game: match.Game, AccountID: profileBindingAccountID(c),
		UserID: c.Event.UserID, GroupID: c.Event.GroupID,
		LiangshiCalc: p.liangshiCalc, Change: command.Change,
	}
	if request.UID == "" {
		bound, bindErr := p.boundUID(ctx, c, request.Game)
		if bindErr != nil {
			return sdk.Stop, bindErr
		}
		if bound == "" {
			return p.replyProfileListNeedUID(ctx, c)
		}
		request.UID = bound
	}
	timing := newProfileTiming()
	timing.game, timing.mode = request.Game, request.Mode
	defer func() {
		timing.finish(p, "change")
	}()
	generation := p.profileCacheGeneration(ctx, c.Store, request.Game, request.UID)
	timing.generation = generation
	cacheKey := profileChangeCardKey(request, generation)
	caption := profileChangeCaption(command.Change)
	if cached, hit := p.profilePNG.Get(cacheKey); hit {
		timing.imgCacheHit = true
		timing.source = "cache"
		timing.cardBytes = len(cached)
		timing.cardFormat = profileImageFormat(cached)
		started := time.Now()
		_, replyErr := c.Reply(ctx, sdk.Text(caption), profileImageSegment(cached, timing.cardFormat))
		timing.markSend(started)
		return sdk.Stop, replyErr
	}

	data, err := p.loadProfileChangeWithStats(ctx, c.Store, request, timing)
	if err != nil {
		p.logWarn("miao profile change failed", "game", request.Game, "mode", request.Mode,
			"error", profileErrorDetail(err, request.UID))
		_, replyErr := c.Reply(ctx, sdk.Text("暂时无法生成模拟面板，请确认武器/套装名称与角色类型匹配，或稍后重试"))
		return sdk.Stop, replyErr
	}
	if timing.generation != "" {
		generation = timing.generation
		cacheKey = profileChangeCardKey(request, generation)
		if cached, hit := p.profilePNG.Get(cacheKey); hit {
			timing.imgCacheHit = true
			timing.cardBytes = len(cached)
			timing.cardFormat = profileImageFormat(cached)
			started := time.Now()
			_, replyErr := c.Reply(ctx, sdk.Text(caption), profileImageSegment(cached, timing.cardFormat))
			timing.markSend(started)
			return sdk.Stop, replyErr
		}
	}
	uid, _ := data["uid"].(string)
	if uid == "" {
		uid = request.UID
		data["uid"] = uid
	}
	if currentGame, _ := data["game"].(string); currentGame == "" {
		data["game"] = request.Game
	}
	data["mode"] = request.Mode
	view, err := parseNativeProfileView(data, request.DamageIndex)
	if err != nil {
		return sdk.Stop, err
	}
	fallback := caption + "\n" + nativeProfileText(view)
	if c.Render == nil {
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	document, height, err := p.renderNativeProfileDocument(view)
	if err != nil {
		p.logWarn("miao profile change card template failed", "error", err)
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	renderStarted := time.Now()
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: document, Options: nativeCardRenderOptions(height)})
	timing.renderMS += time.Since(renderStarted).Milliseconds()
	if outcome.Image == nil {
		p.logWarn("miao profile change card render fell back to text", "mode", request.Mode, "render_bytes", len(document), "error", outcome.Err)
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	image, format := prepareProfileCardImage(outcome.Image.Data, request.Mode)
	p.profilePNG.Put(cacheKey, image)
	timing.cardBytes = len(image)
	timing.cardFormat = format
	sendStarted := time.Now()
	_, replyErr := c.Reply(ctx, sdk.Text(caption), profileImageSegment(image, format))
	timing.markSend(sendStarted)
	return sdk.Stop, replyErr
}

func profileChangeCaption(change *ProfileChange) string {
	summary := ""
	if change != nil {
		summary = change.Summary()
	}
	if summary == "" {
		return "【模拟换配装】（非游戏实际数据）"
	}
	return fmt.Sprintf("【模拟换配装】%s（非游戏实际数据）", summary)
}
