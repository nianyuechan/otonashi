package profile

import (
	"context"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// buildUIDListData keeps binding reads and player summaries in the existing KV
// namespace, but exposes only the typed model needed by the native UID card.
func (p *plugin) buildUIDListData(ctx context.Context, c *sdk.Context) (nativeUIDListView, error) {
	accountID := profileBindingAccountID(c)
	view := nativeUIDListView{Games: make([]nativeUIDGameView, 0, 2)}
	for _, game := range []struct {
		key  string
		name string
	}{{"gs", "原神"}, {"sr", "星穹铁道"}} {
		binding, err := p.readBinding(ctx, c.Store, game.key, accountID, c.Event.UserID)
		if err != nil {
			return nativeUIDListView{}, err
		}
		gameView := nativeUIDGameView{Key: game.key, Name: game.name, Entries: make([]nativeUIDEntryView, 0, len(binding.UIDs))}
		for index, uid := range binding.UIDs {
			info, err := p.readPlayerInfo(ctx, c.Store, game.key, uid)
			if err != nil {
				return nativeUIDListView{}, err
			}
			gameView.Entries = append(gameView.Entries, nativeUIDEntryView{
				UID: uid, Name: info.Name, Level: info.Level, Face: info.Face, Current: index == binding.Main,
			})
		}
		switch game.key {
		case "gs":
			view.GSCount = len(gameView.Entries)
		case "sr":
			view.SRCount = len(gameView.Entries)
		}
		view.Total += len(gameView.Entries)
		view.Games = append(view.Games, gameView)
	}
	return view, nil
}

// replyUIDListCard sends the native card and reports whether it succeeded; the
// caller retains the readable UID text list as the degradation path.
func (p *plugin) replyUIDListCard(ctx context.Context, c *sdk.Context) (bool, error) {
	if !p.started {
		return false, nil
	}
	view, err := p.buildUIDListData(ctx, c)
	if err != nil {
		return false, err
	}
	background := p.helpHero(ctx, c)
	view.HeroURI = background.URI
	cacheKey := profileUIDCardKey(view)
	if cached, hit := p.profilePNG.Get(cacheKey); hit {
		result, replyErr := c.Reply(ctx, profileImageSegment(cached, profileImageFormat(cached)))
		if replyErr != nil {
			return true, replyErr
		}
		p.storeUIDListOrigin(ctx, c, result, background)
		return true, nil
	}
	if c.Render == nil {
		return false, nil
	}
	document, height, err := p.renderNativeUIDListDocument(view)
	if err != nil {
		p.logWarn("miao UID card template failed", "error", err)
		return false, nil
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: document, Options: nativeCardRenderOptions(height)})
	if outcome.Image == nil {
		p.logWarn("miao UID card render fell back to text", "render_bytes", len(document), "error", outcome.Err)
		return false, nil
	}
	image, format := prepareProfileCardImage(outcome.Image.Data, "uid")
	p.profilePNG.Put(cacheKey, image)
	result, err := c.Reply(ctx, profileImageSegment(image, format))
	if err != nil {
		return true, err
	}
	p.storeUIDListOrigin(ctx, c, result, background)
	return true, nil
}

func (p *plugin) storeUIDListOrigin(ctx context.Context, c *sdk.Context, result sdk.SendResult, background BackgroundImage) {
	if result.MessageID != 0 && (len(background.Original) > 0 || background.URI != "") {
		pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	}
}
