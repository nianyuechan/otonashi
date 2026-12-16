package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type nativeSRListCatalogEntry struct {
	ID     nativeSRInt `json:"id"`
	Name   string      `json:"name"`
	Abbr   string      `json:"abbr"`
	Star   int         `json:"star"`
	Elem   string      `json:"elem"`
	Weapon string      `json:"weapon"`
}

func renderNativeStarRailProfileList(raw []byte, source string, request Request, resourceRoot string, now time.Time) (map[string]any, error) {
	serviceName := ""
	switch source {
	case "homo":
		serviceName = "Mihomo"
	case "enkaHSR", "enkahsr":
		serviceName = "EnkaHSR"
	default:
		return nil, fmt.Errorf("unsupported Star Rail profile list source %q", source)
	}
	var input nativeSRRaw
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, fmt.Errorf("decode Star Rail profile list: %w", err)
	}
	if input.DetailInfo == nil {
		return nil, errors.New("Star Rail profile detailInfo is missing")
	}
	root := filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources")
	var catalog map[string]nativeSRListCatalogEntry
	if err := readNativeSRJSON(root, "meta-sr/character/data.json", &catalog); err != nil {
		return nil, err
	}
	abbrs := readNativeSRCharacterAbbr(root)
	avatars := map[int]nativeSRAvatar{}
	for _, list := range [][]nativeSRAvatar{input.DetailInfo.AssistAvatarList, input.DetailInfo.AvatarDetailList} {
		for _, avatar := range list {
			avatars[avatar.id()] = avatar
		}
	}
	chars := make([]any, 0, len(avatars))
	for _, avatar := range avatars {
		id := avatar.id()
		if avatar.EnhancedID == 1 {
			switch id {
			case 1212, 1205, 1005, 1006, 1004, 1102, 1217, 1310, 1306, 1307:
				id = 2000 + id%1000
			}
		}
		entry, ok := catalog[fmt.Sprint(id)]
		if !ok {
			continue
		}
		abbr := abbrs[entry.Name]
		var detail struct {
			Abbr string `json:"abbr"`
		}
		if err := readNativeSRJSON(root, "meta-sr/character/"+entry.Name+"/data.json", &detail); err == nil && detail.Abbr != "" {
			abbr = detail.Abbr
		}
		if abbr == "" {
			abbr = entry.Name
		}
		face := "/meta-sr/character/" + entry.Name + "/imgs/face.webp"
		if profileResourceExists(filepath.Join(root, "meta-sr", "character", entry.Name, "imgs", "face-q.webp")) {
			face = "/meta-sr/character/" + entry.Name + "/imgs/face-q.webp"
		}
		level := avatar.Level
		if level == 0 {
			level = 1
		}
		chars = append(chars, map[string]any{
			"id": id, "face": face, "name": entry.Name, "abbr": abbr, "star": entry.Star,
			"level": level, "cons": avatar.Rank, "isNew": 1,
		})
	}
	if len(chars) == 0 {
		return nil, errors.New("no exposed Star Rail character is present in metadata")
	}
	sortNativeProfileListChars(chars)
	uid := request.UID
	if uid == "" {
		uid = input.DetailInfo.UID.String()
	}
	return map[string]any{
		"save_id":    uid,
		"uid":        uid,
		"chars":      chars,
		"servName":   serviceName,
		"hasNew":     true,
		"msg":        "获取角色面板数据成功",
		"groupRank":  false,
		"updateTime": map[string]any{},
		"allowRank":  false,
		"rankCfg":    map[string]any{"timestamp": now.UnixMilli(), "status": 0, "limitTxt": "无限制", "time": now.Format("01-02 15:04"), "number": 15},
		"elem":       "sr",
	}, nil
}

type nativeGSListCatalogEntry struct {
	ID     nativeSRInt `json:"id"`
	Name   string      `json:"name"`
	Abbr   string      `json:"abbr"`
	Star   int         `json:"star"`
	Elem   string      `json:"elem"`
	Weapon string      `json:"weapon"`
}

func renderNativeGenshinProfileList(raw []byte, source string, request Request, resourceRoot string, now time.Time) (map[string]any, error) {
	serviceName := ""
	switch source {
	case "mgg":
		serviceName = "MiniGG-Api"
	case "enka":
		serviceName = "Enka.Network"
	default:
		return nil, fmt.Errorf("unsupported Genshin profile list source %q", source)
	}
	if request.Game != "" && request.Game != "gs" {
		return nil, fmt.Errorf("Genshin profile list source %s cannot serve game %s", source, request.Game)
	}
	var input struct {
		UID            json.RawMessage `json:"uid"`
		PlayerInfo     json.RawMessage `json:"playerInfo"`
		AvatarInfoList []struct {
			AvatarID int `json:"avatarId"`
			PropMap  map[string]struct {
				Val json.RawMessage `json:"val"`
			} `json:"propMap"`
			TalentIDList []int `json:"talentIdList"`
		} `json:"avatarInfoList"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, fmt.Errorf("decode Genshin profile list: %w", err)
	}
	if len(input.PlayerInfo) == 0 || string(input.PlayerInfo) == "null" {
		return nil, errors.New("Genshin profile playerInfo is missing")
	}
	root := filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources")
	var catalog map[string]nativeGSListCatalogEntry
	if err := nativeGSReadJSON(filepath.Join(root, "meta-gs", "character", "data.json"), &catalog); err != nil {
		return nil, err
	}
	chars := make([]any, 0, len(input.AvatarInfoList))
	for _, avatar := range input.AvatarInfoList {
		entry, ok := catalog[fmt.Sprint(avatar.AvatarID)]
		if !ok {
			continue
		}
		abbr := entry.Abbr
		var detail nativeGSCharacter
		if err := nativeGSReadJSON(filepath.Join(root, "meta-gs", "character", entry.Name, "data.json"), &detail); err == nil && detail.Abbr != "" {
			abbr = detail.Abbr
		}
		if abbr == "" {
			abbr = entry.Name
		}
		face := "/meta-gs/character/" + entry.Name + "/imgs/face.webp"
		if profileResourceExists(filepath.Join(root, "meta-gs", "character", entry.Name, "imgs", "face-q.webp")) {
			face = "/meta-gs/character/" + entry.Name + "/imgs/face-q.webp"
		}
		level := int(nativeGSRawNumber(avatar.PropMap["4001"].Val))
		if level == 0 {
			level = 1
		}
		chars = append(chars, map[string]any{
			"id": avatar.AvatarID, "face": face, "name": entry.Name, "abbr": abbr, "star": entry.Star,
			"level": level, "cons": len(avatar.TalentIDList), "isNew": 1,
		})
	}
	if len(chars) == 0 {
		return nil, errors.New("no exposed Genshin character is present in metadata")
	}
	sortNativeProfileListChars(chars)
	uid := request.UID
	if uid == "" {
		uid = strings.Trim(string(input.UID), `"`)
	}
	return map[string]any{
		"save_id":    uid,
		"uid":        uid,
		"chars":      chars,
		"servName":   serviceName,
		"hasNew":     true,
		"msg":        "获取角色面板数据成功",
		"groupRank":  false,
		"updateTime": map[string]any{},
		"allowRank":  false,
		"rankCfg":    map[string]any{"timestamp": now.UnixMilli(), "status": 0, "limitTxt": "无限制", "time": now.Format("01-02 15:04"), "number": 15},
		"elem":       "hydro",
	}, nil
}

func mergeNativeProfileList(previous, updated map[string]any) map[string]any {
	merged := nativeProfileListClone(updated)
	if previous != nil && previous["updateTime"] != nil {
		merged["updateTime"] = nativeProfileListClone(map[string]any{"updateTime": previous["updateTime"]})["updateTime"]
	}
	charsByID := map[int]map[string]any{}
	for _, value := range nativeProfileListChars(previous) {
		char := value.(map[string]any)
		char["isNew"] = float64(0)
		charsByID[nativeProfileListInt(char["id"])] = char
	}
	for _, value := range nativeProfileListChars(updated) {
		char := value.(map[string]any)
		char["isNew"] = float64(1)
		charsByID[nativeProfileListInt(char["id"])] = char
	}
	chars := make([]any, 0, len(charsByID))
	for _, char := range charsByID {
		chars = append(chars, char)
	}
	sortNativeProfileListChars(chars)
	merged["chars"] = chars
	merged["hasNew"] = len(nativeProfileListChars(updated)) > 0
	return merged
}

func readNativeSRCharacterAbbr(root string) map[string]string {
	content, err := readProfileResourceFile(filepath.Join(root, "meta-sr", "character", "alias.js"))
	if err != nil {
		return map[string]string{}
	}
	text := string(content)
	start := strings.Index(text, "export const abbr")
	if start < 0 {
		return map[string]string{}
	}
	text = text[start:]
	result := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, ","))
		colon := strings.LastIndex(line, ":")
		if colon < 0 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(line[:colon]), "'\"")
		value := strings.Trim(strings.TrimSpace(line[colon+1:]), "'\"")
		if key != "" && key != "export const abbr = {" && value != "" {
			result[key] = value
		}
	}
	return result
}

func sortNativeProfileListChars(chars []any) {
	sort.Slice(chars, func(i, j int) bool {
		left := chars[i].(map[string]any)
		right := chars[j].(map[string]any)
		for _, key := range []string{"isNew", "star", "level", "id"} {
			lv := nativeProfileListInt(left[key])
			rv := nativeProfileListInt(right[key])
			if lv != rv {
				return lv > rv
			}
		}
		return false
	})
}

func nativeProfileListChars(data map[string]any) []any {
	if data == nil {
		return nil
	}
	chars, _ := data["chars"].([]any)
	return chars
}

func nativeProfileListInt(value any) int {
	number, _ := nativeSRNumber(value)
	return int(number)
}

func nativeProfileListClone(input map[string]any) map[string]any {
	if input == nil {
		return map[string]any{}
	}
	encoded, _ := json.Marshal(input)
	var output map[string]any
	_ = json.Unmarshal(encoded, &output)
	return output
}

const profileListCASAttempts = 16

func (p *plugin) handleProfileRefresh(ctx context.Context, c *sdk.Context) (result sdk.Result, err error) {
	if p.provider == nil {
		return sdk.Next, nil
	}
	command, ok := parseProfileRefreshCommand(profileEventText(c.Event))
	if !ok {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, profileEventText(c.Event)) {
		return sdk.Next, nil
	}
	if !p.started {
		return sdk.Stop, errors.New("miao profile plugin is not started")
	}
	request, found, err := p.profileListRequest(ctx, c, command)
	if err != nil {
		return sdk.Stop, err
	}
	if !found {
		return p.replyProfileListNeedUID(ctx, c)
	}
	timing := newProfileTiming()
	timing.game, timing.mode = request.Game, "refresh"
	defer func() {
		timing.finish(p, "refresh")
	}()
	if _, err := c.Reply(ctx, sdk.Text("开始获取uid:"+request.UID+"的数据，可能会需要一定时间~")); err != nil {
		return sdk.Stop, err
	}
	data, err := p.refreshProfileListWithStats(ctx, c.Store, request, timing)
	if err != nil {
		p.logWarn("miao profile refresh failed", "game", request.Game,
			"error", profileErrorDetail(err, request.UID))
		return sdk.Stop, profileRedactedErrorOf(err, request.UID)
	}
	return p.renderProfileListWithStats(ctx, c, data, timing)
}

func (p *plugin) handleProfileList(ctx context.Context, c *sdk.Context) (result sdk.Result, err error) {
	if p.provider == nil {
		return sdk.Next, nil
	}
	command, ok := parseProfileListCommand(profileEventText(c.Event))
	if !ok {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, profileEventText(c.Event)) {
		return sdk.Next, nil
	}
	if !p.started {
		return sdk.Stop, errors.New("miao profile plugin is not started")
	}
	request, found, err := p.profileListRequest(ctx, c, command)
	if err != nil {
		return sdk.Stop, err
	}
	if !found {
		return p.replyProfileListNeedUID(ctx, c)
	}
	timing := newProfileTiming()
	timing.game, timing.mode = request.Game, "list"
	defer func() {
		timing.finish(p, "list")
	}()
	if c.Store == nil {
		_, replyErr := c.Reply(ctx, sdk.Text("本地暂无uid"+request.UID+"["+request.Game+"]的面板数据..."))
		return sdk.Stop, replyErr
	}
	raw, err := c.Store.Get(ctx, profileListStoreKey(request.Game, request.UID))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		_, replyErr := c.Reply(ctx, sdk.Text("本地暂无uid"+request.UID+"["+request.Game+"]的面板数据..."))
		return sdk.Stop, replyErr
	}
	if err != nil {
		return sdk.Stop, err
	}
	data, err := decodeProfile(raw)
	if err != nil {
		return sdk.Stop, err
	}
	return p.renderProfileListWithStats(ctx, c, data, timing)
}

func (p *plugin) profileListRequest(ctx context.Context, c *sdk.Context, command profileListCommand) (Request, bool, error) {
	uid := command.UID
	if uid == "" {
		bound, err := p.boundUID(ctx, c, command.Game)
		if err != nil {
			return Request{}, false, err
		}
		uid = bound
	}
	if !publicUIDPattern.MatchString(uid) {
		return Request{}, false, nil
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	return Request{UID: uid, Game: command.Game, AccountID: accountID, UserID: c.Event.UserID, GroupID: c.Event.GroupID}, true, nil
}

func (p *plugin) replyProfileListNeedUID(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.Text("请先发送【#绑定+你的UID】来绑定查询目标\n星铁请使用【#星铁绑定+UID】"))
	return sdk.Stop, err
}

func profileBindingStoreKey(game string, accountID, userID int64) string {
	return fmt.Sprintf("profile-bind:v1:%d:%d:%s", accountID, userID, game)
}

func profileListStoreKey(game, uid string) string {
	return "profile-list:v1:" + game + ":" + uid
}

func (p *plugin) refreshProfileList(ctx context.Context, store sdk.KVStore, request Request) (map[string]any, error) {
	return p.refreshProfileListWithStats(ctx, store, request, nil)
}

func (p *plugin) refreshProfileListWithStats(ctx context.Context, store sdk.KVStore, request Request, timing *profileTiming) (map[string]any, error) {
	provider, ok := p.provider.(ProfileListProvider)
	if !ok {
		return nil, errors.New("miao profile provider does not support profile lists")
	}
	var updated map[string]any
	var payload rawProfilePayload
	if rawProvider, ok := p.provider.(rawProfileListProvider); ok {
		fetched, err := p.fetchRawProfileDirect(ctx, request, timing)
		if err != nil {
			return nil, err
		}
		payload = fetched
		if timing != nil {
			timing.source = payload.Source
		}
		calcStarted := time.Now()
		updated, err = rawProvider.RenderProfileListRaw(ctx, request, payload)
		if timing != nil {
			timing.calcMS += time.Since(calcStarted).Milliseconds()
		}
		if err != nil {
			return nil, err
		}
	} else {
		started := time.Now()
		var err error
		updated, err = provider.ProfileList(ctx, request)
		if timing != nil {
			timing.fetchMS += time.Since(started).Milliseconds()
		}
		if err != nil {
			return nil, err
		}
	}
	if updated == nil {
		return nil, errors.New("miao profile list provider returned no data")
	}
	// The uid-list card needs the small player summary, but it must never leak
	// into the profile-list render data or its cumulative store entry.
	player, hasPlayer := updated["_player"]
	delete(updated, "_player")
	if store == nil {
		return updated, nil
	}
	// Every refreshed card must be able to replace the single-character cards
	// cached for this uid, so the generation advances before the list is stored.
	generation, err := p.invalidateProfileCache(ctx, store, request.Game, request.UID)
	if err != nil {
		return nil, err
	}
	if timing != nil {
		timing.generation = generation
	}
	if payload.Source != "" {
		if writeErr := p.writeRawProfile(ctx, store, profileRawCacheKey(generation, request.Game, request.UID), payload); writeErr != nil {
			p.logWarn("miao profile raw cache write failed after refresh", "game", request.Game,
				"error", profileErrorDetail(writeErr, request.UID))
		}
	}
	key := profileListStoreKey(request.Game, request.UID)
	for attempt := 0; attempt < profileListCASAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := store.Get(ctx, key)
		if err != nil && !errors.Is(err, sdk.ErrKeyNotFound) {
			return nil, err
		}
		var previous map[string]any
		if err == nil {
			previous, err = decodeProfile(raw)
			if err != nil {
				return nil, err
			}
		}
		merged := mergeNativeProfileList(previous, updated)
		persistent := nativeProfileListClone(merged)
		for _, value := range nativeProfileListChars(persistent) {
			value.(map[string]any)["isNew"] = float64(0)
		}
		persistent["hasNew"] = false
		persistent["msg"] = ""
		encoded, err := json.Marshal(persistent)
		if err != nil {
			return nil, fmt.Errorf("encode miao profile list: %w", err)
		}
		swapped, err := store.CompareAndSwap(ctx, key, raw, encoded, 0)
		if err != nil {
			return nil, err
		}
		if swapped {
			if hasPlayer {
				if info, ok := player.(nativePlayerInfo); ok {
					// The latest refresh wins, mirroring player.save(). Face and
					// banner follow the cumulative character list (current and
					// historical), exactly like the original Player.faceImgs.
					info = nativePlayerInfoWithChars(info, request.Game, nativeProfileListChars(merged))
					if encoded, err := json.Marshal(info); err == nil {
						_ = store.Set(ctx, playerInfoStoreKey(request.Game, request.UID), encoded, 0)
					}
				}
			}
			return merged, nil
		}
	}
	return nil, errors.New("miao profile list update kept conflicting; please retry")
}

func (p *plugin) renderProfileList(ctx context.Context, c *sdk.Context, data map[string]any) (sdk.Result, error) {
	return p.renderProfileListWithStats(ctx, c, data, nil)
}

func (p *plugin) renderProfileListWithStats(ctx context.Context, c *sdk.Context, data map[string]any, timing *profileTiming) (sdk.Result, error) {
	view, err := parseNativeProfileListView(data)
	if err != nil {
		return sdk.Stop, err
	}
	fallback := nativeProfileListText(view)
	background := p.helpHero(ctx, c)
	view.HeroURI = background.URI
	generation := p.profileCacheGeneration(ctx, c.Store, view.Game, view.UID)
	if timing != nil && timing.generation != "" {
		generation = timing.generation
	}
	if timing != nil {
		timing.generation = generation
	}
	cacheKey := profileListCardKey(view, generation)
	if cached, hit := p.profilePNG.Get(cacheKey); hit {
		if timing != nil {
			timing.imgCacheHit = true
			timing.source = "cache"
		}
		return p.replyProfileListImage(ctx, c, cached, profileImageFormat(cached), background, timing)
	}
	if c.Render == nil {
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	document, height, err := p.renderNativeProfileListDocument(view)
	if err != nil {
		p.logWarn("miao profile list template failed", "error", err)
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	renderStarted := time.Now()
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{HTML: document, Options: nativeCardRenderOptions(height)})
	if timing != nil {
		timing.renderMS += time.Since(renderStarted).Milliseconds()
	}
	if outcome.Image == nil {
		p.logWarn("miao profile list render fell back to text", "render_bytes", len(document), "error", outcome.Err)
		_, replyErr := c.Reply(ctx, sdk.Text(fallback))
		return sdk.Stop, replyErr
	}
	image, format := prepareProfileCardImage(outcome.Image.Data, "list")
	p.profilePNG.Put(cacheKey, image)
	return p.replyProfileListImage(ctx, c, image, format, background, timing)
}

func (p *plugin) replyProfileListImage(ctx context.Context, c *sdk.Context, image []byte, format string, background BackgroundImage, timing *profileTiming) (sdk.Result, error) {
	if timing != nil {
		timing.cardBytes = len(image)
		timing.cardFormat = format
	}
	started := time.Now()
	result, err := c.Reply(ctx, profileImageSegment(image, format))
	if timing != nil {
		timing.markSend(started)
	}
	if err != nil {
		return sdk.Stop, err
	}
	if result.MessageID != 0 && (len(background.Original) > 0 || background.URI != "") {
		pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
	}
	return sdk.Stop, nil
}
