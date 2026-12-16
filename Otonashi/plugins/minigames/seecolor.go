package minigames

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	scIdleSeconds      = 45
	scHighIdleSeconds  = 60
	scMinDelta         = 12
	scTopN             = 10
	scMaxSide          = 16
	activeSCMaxEntries = 2048
)

var (
	seeColorGuessPattern     = regexp.MustCompile(`^[#/]块\s*(\d+)$`)
	seeColorRawNumberPattern = regexp.MustCompile(`^[1-9]\d{0,2}$`)
)

// activeSC keeps bounded in-memory active hints keyed by "account:scope".
// The primary map stores deadlineUnix exactly; totals lets raw-number Accept
// reject obvious out-of-range chatter without touching the KV store.
type activeSC struct {
	mu      sync.RWMutex
	entries map[string]int64
	totals  map[string]int
}

func newActiveSC() *activeSC {
	return &activeSC{entries: map[string]int64{}, totals: map[string]int{}}
}

func activeSCHintKey(account int64, scope string) string {
	return fmt.Sprintf("%d:%s", account, scope)
}

func (a *activeSC) set(account int64, scope string, deadline int64, total int, now int64) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.entries == nil {
		a.entries = map[string]int64{}
	}
	if a.totals == nil {
		a.totals = map[string]int{}
	}
	key := activeSCHintKey(account, scope)
	if _, exists := a.entries[key]; !exists && len(a.entries) >= activeSCMaxEntries {
		for candidate, candidateDeadline := range a.entries {
			if candidateDeadline <= now {
				delete(a.entries, candidate)
				delete(a.totals, candidate)
			}
		}
		if len(a.entries) >= activeSCMaxEntries {
			var victim string
			var earliest int64
			first := true
			for candidate, candidateDeadline := range a.entries {
				if first || candidateDeadline < earliest || (candidateDeadline == earliest && candidate < victim) {
					victim = candidate
					earliest = candidateDeadline
					first = false
				}
			}
			if !first {
				delete(a.entries, victim)
				delete(a.totals, victim)
			}
		}
	}
	a.entries[key] = deadline
	a.totals[key] = total
}

func (a *activeSC) lookup(account int64, scope string, now int64) (deadline int64, total int, ok bool) {
	if a == nil {
		return 0, 0, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := activeSCHintKey(account, scope)
	value, exists := a.entries[key]
	if !exists {
		return 0, 0, false
	}
	if value <= now {
		delete(a.entries, key)
		delete(a.totals, key)
		return 0, 0, false
	}
	return value, a.totals[key], true
}

func (a *activeSC) remove(account int64, scope string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := activeSCHintKey(account, scope)
	delete(a.entries, key)
	delete(a.totals, key)
}

func (a *activeSC) clear() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = map[string]int64{}
	a.totals = map[string]int{}
}

func (p plugin) rememberSeeColor(account int64, scope string, game seecolorGame) {
	if p.activeSC == nil {
		return
	}
	p.activeSC.set(account, scope, game.Deadline, game.Side*game.Side, p.currentNow().Unix())
}

func (p plugin) forgetSeeColor(account int64, scope string) {
	if p.activeSC != nil {
		p.activeSC.remove(account, scope)
	}
}

func (p plugin) seeColorHint(account int64, scope string) (deadline int64, total int, ok bool) {
	if p.activeSC == nil {
		return 0, 0, false
	}
	return p.activeSC.lookup(account, scope, p.currentNow().Unix())
}

const seeColorNeedPicture = "#给我点颜色看看 需要开启图片卡片且渲染服务可用。"

type seecolorGame struct {
	RoundID  string           `json:"round_id"`
	State    string           `json:"state"` // playing / finished
	Epoch    uint64           `json:"epoch"`
	Account  int64            `json:"account"`
	Scope    string           `json:"scope"`
	GroupID  int64            `json:"group_id,omitempty"`
	OwnerID  int64            `json:"owner_id"`
	Level    int              `json:"level"`
	Side     int              `json:"side"`
	Base     [3]uint8         `json:"base"`
	Diff     [3]uint8         `json:"diff"`
	Target   int              `json:"target"`
	Scores   map[int64]int    `json:"scores,omitempty"`
	Names    map[int64]string `json:"names,omitempty"`
	Deadline int64            `json:"deadline"`
}

type scBest struct {
	Best  int `json:"best"`
	Total int `json:"total"`
}

type scBoardEntry struct {
	Best  int    `json:"best"`
	Total int    `json:"total"`
	Name  string `json:"name,omitempty"`
}

type scBoard map[int64]scBoardEntry

func seeColorSide(level int) int {
	if level < 1 {
		level = 1
	}
	side := level + 1
	if side > scMaxSide {
		side = scMaxSide
	}
	if side < 2 {
		side = 2
	}
	return side
}

func seeColorIdleSeconds(side int) int64 {
	if side >= 9 {
		return scHighIdleSeconds
	}
	return scIdleSeconds
}

func decodeSeeColorGame(raw []byte) (seecolorGame, bool) {
	var game seecolorGame
	if json.Unmarshal(raw, &game) != nil || !validRoundID(game.RoundID) {
		return seecolorGame{}, false
	}
	if game.State != "playing" && game.State != "finished" {
		return seecolorGame{}, false
	}
	if _, _, ok := parseScope(game.Scope); !ok || game.Account <= 0 || game.OwnerID <= 0 {
		return seecolorGame{}, false
	}
	if game.Level < 1 || game.Side < 2 || game.Side > scMaxSide || game.Side != seeColorSide(game.Level) {
		return seecolorGame{}, false
	}
	if game.Target < 0 || game.Target >= game.Side*game.Side {
		return seecolorGame{}, false
	}
	if game.Epoch == 0 {
		return seecolorGame{}, false
	}
	if game.State == "playing" && game.Deadline <= 0 {
		return seecolorGame{}, false
	}
	if game.Base == game.Diff {
		return seecolorGame{}, false
	}
	if len(game.Scores) > scBoardLimit || len(game.Names) > scBoardLimit {
		return seecolorGame{}, false
	}
	return game, true
}

func seeColorTTL(game seecolorGame) time.Duration {
	if game.State == "finished" {
		return scFinishedTTL
	}
	return scGameTTL
}

func decodeScBest(raw []byte) (scBest, bool) {
	var best scBest
	if json.Unmarshal(raw, &best) != nil || best.Best < 0 || best.Total < 0 {
		return scBest{}, false
	}
	return best, true
}

func decodeScBoard(raw []byte) (scBoard, bool) {
	var b scBoard
	if json.Unmarshal(raw, &b) != nil || b == nil || len(b) > scBoardLimit {
		return nil, false
	}
	for id, entry := range b {
		if id <= 0 || entry.Best < 0 || entry.Total < 0 {
			return nil, false
		}
	}
	return b, true
}

// seeColorDelta narrows gently from a prominent 46 channel difference to a
// visible floor of 12 while keeping a smooth high-level curve.
func seeColorDelta(level int) int {
	if level < 1 {
		level = 1
	}
	if level <= 10 {
		return 46 - (level-1)*3
	}
	delta := 19 - (level - 10)
	if delta < scMinDelta {
		delta = scMinDelta
	}
	return delta
}

func clampColor(value int) uint8 {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return uint8(value)
}

// generateColors shifts at least two channels in the same direction, always
// including G at the full delta, so the result survives 4:2:0 JPEG chroma
// subsampling and QQ recompression.
func (p plugin) generateColors(level, side int) (base, diff [3]uint8, target int) {
	for i := range base {
		base[i] = uint8(70 + p.randInt(116))
	}
	delta := seeColorDelta(level)
	if delta < 1 {
		delta = 1
	}
	half := delta / 2
	if half < 1 {
		half = 1
	}
	modes := [5][3]int{
		{delta, delta, half},
		{half, delta, delta},
		{delta, delta, 0},
		{0, delta, delta},
		{delta, delta, delta},
	}
	offsets := modes[p.randInt(len(modes))]
	sign := 1
	if p.randInt(2) == 0 {
		sign = -1
	}
	build := func(direction int) [3]uint8 {
		var candidate [3]uint8
		for channel := range candidate {
			value := int(base[channel]) + direction*offsets[channel]
			if value < 0 || value > 255 {
				value = int(base[channel]) - direction*offsets[channel]
			}
			candidate[channel] = clampColor(value)
		}
		return candidate
	}
	diff = build(sign)
	if diff == base {
		diff = build(-sign)
	}
	if diff == base {
		// Last-resort guard for pathological deltas; the normal curve never
		// reaches this branch because G is always offset by at least 12.
		for channel := range diff {
			if int(base[channel]) >= delta {
				diff = base
				diff[channel] = uint8(int(base[channel]) - delta)
				break
			}
			if int(base[channel])+delta <= 255 {
				diff = base
				diff[channel] = uint8(int(base[channel]) + delta)
				break
			}
		}
	}
	target = p.randInt(side * side)
	return base, diff, target
}

func newSeeColorGame(p plugin, account int64, scope string, groupID, ownerID int64, ownerName string, nowUnix int64) seecolorGame {
	game := seecolorGame{
		RoundID: p.newRoundID(), State: "playing", Epoch: 1,
		Account: account, Scope: scope, GroupID: groupID, OwnerID: ownerID,
		Level: 1, Side: 2, Deadline: nowUnix + seeColorIdleSeconds(2),
		Scores: map[int64]int{}, Names: map[int64]string{},
	}
	if ownerName != "" {
		game.Names[ownerID] = ownerName
	}
	game.Base, game.Diff, game.Target = p.generateColors(game.Level, game.Side)
	return game
}

func cloneSeeColorGame(game seecolorGame) seecolorGame {
	next := game
	next.Scores = make(map[int64]int, len(game.Scores))
	for id, score := range game.Scores {
		next.Scores[id] = score
	}
	next.Names = make(map[int64]string, len(game.Names))
	for id, name := range game.Names {
		next.Names[id] = name
	}
	return next
}

func seeColorTotalScore(game seecolorGame) int {
	total := 0
	for _, score := range game.Scores {
		total += score
	}
	return total
}

func (p plugin) accept(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Store == nil || c.Event.PostType != "message" {
		return sdk.AcceptNextPlugin, nil
	}
	text := pluginkit.CommandText(c.Event)
	if !seeColorRawNumberPattern.MatchString(text) {
		return sdk.AcceptNextPlugin, nil
	}
	number, err := strconv.Atoi(text)
	if err != nil || number < 1 || number > scMaxSide*scMaxSide {
		return sdk.AcceptNextPlugin, nil
	}
	cfg, ok := p.ready(c, "seecolor")
	if !ok {
		return sdk.AcceptNextPlugin, nil
	}
	account, user := accountIDOf(c), c.Event.UserID
	scope, scopeOK := scopeForEvent(c)
	if account <= 0 || user <= 0 || !scopeOK {
		return sdk.AcceptNextPlugin, nil
	}
	_, total, active := p.seeColorHint(account, scope)
	if !active {
		return sdk.AcceptNextPlugin, nil
	}
	if total > 0 && number > total {
		return sdk.AcceptNextPlugin, nil
	}
	result, err := p.guessSeeColor(ctx, c, cfg, account, user, scope, number, true)
	if err != nil {
		return sdk.AcceptReturn, err
	}
	if result == sdk.Next {
		return sdk.AcceptNextPlugin, nil
	}
	return sdk.AcceptReturn, nil
}

func (p plugin) handleSeeColor(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	cfg, ok := p.ready(c, "seecolor")
	if !ok || c.Store == nil {
		return sdk.Next, nil
	}
	account, user := accountIDOf(c), c.Event.UserID
	scope, scopeOK := scopeForEvent(c)
	if account <= 0 || user <= 0 || !scopeOK {
		return sdk.Next, nil
	}
	text := pluginkit.CommandText(c.Event)
	cmd := strings.TrimLeft(text, "#/")
	switch cmd {
	case "给我点颜色看看", "给我点颜色", "找色差":
		return p.startSeeColor(ctx, c, cfg, account, user, scope)
	case "结束找色":
		return p.endSeeColor(ctx, c, cfg, account, user, scope)
	case "色榜":
		return p.showSeeColorBoard(ctx, c, cfg, account, user, scope)
	}
	if match := seeColorGuessPattern.FindStringSubmatch(text); match != nil {
		number, err := strconv.Atoi(match[1])
		if err != nil {
			number = 0
		}
		return p.guessSeeColor(ctx, c, cfg, account, user, scope, number)
	}
	return pluginkit.ReplyText(ctx, c, "发送 #给我点颜色看看 开始找色差，或 #色榜 查看记录。")
}

func seeColorActiveReply(game seecolorGame) string {
	return fmt.Sprintf("本会话已有进行中的找色差对局（第 %d 关 · %d×%d），请直接发编号或发送 #块 <编号>，或发送 #结束找色。",
		game.Level, game.Side, game.Side)
}

func (p plugin) seeColorAvailable(c *sdk.Context, cfg Config) bool {
	if !cfg.UsePicture || c == nil || c.Render == nil || cardTemplates == nil || cardTemplates["seecolor"] == nil {
		return false
	}
	return true
}

func (p plugin) startSeeColor(ctx context.Context, c *sdk.Context, cfg Config, account, user int64, scope string) (sdk.Result, error) {
	if !p.seeColorAvailable(c, cfg) {
		return pluginkit.ReplyText(ctx, c, seeColorNeedPicture)
	}
	key := scGameKey(account, scope)
	raw, err := loadRaw(ctx, c.Store, key)
	if err != nil {
		return sdk.Stop, err
	}
	if raw != nil {
		existing, ok := decodeSeeColorGame(raw)
		if !ok {
			p.forgetSeeColor(account, scope)
			return pluginkit.ReplyText(ctx, c, "找色差对局记录暂时无法读取，请稍后再试。")
		}
		if existing.State == "playing" {
			return pluginkit.ReplyText(ctx, c, seeColorActiveReply(existing))
		}
	}
	groupID := int64(0)
	if eventIsGroup(c) {
		groupID = groupIDOf(c)
	}
	game := newSeeColorGame(p, account, scope, groupID, user, senderName(c.Event), p.currentNow().Unix())
	background := p.cardBackground(ctx, c)
	view := buildSeeColorCardView(game)
	segment, ok := p.buildCardSegment(ctx, c.Render, "seecolor", view, background)
	if !ok {
		return pluginkit.ReplyText(ctx, c, seeColorNeedPicture)
	}
	game.Deadline = p.currentNow().Unix() + seeColorIdleSeconds(game.Side)
	saved := false
	reply, err := updateKV(ctx, c.Store, key, decodeSeeColorGame, seeColorTTL,
		func(raw []byte, existing seecolorGame, exists bool) (*seecolorGame, string, error) {
			saved = false
			if exists && existing.State == "playing" {
				return nil, seeColorActiveReply(existing), nil
			}
			next := game
			if exists {
				next.Epoch = existing.Epoch + 1
			}
			game = next
			saved = true
			return &next, "", nil
		})
	if err != nil {
		if errors.Is(err, errKVCorrupt) {
			p.forgetSeeColor(account, scope)
		}
		return p.replyKVError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !saved {
		return sdk.Stop, nil
	}
	p.rememberSeeColor(account, scope, game)
	if err := upsertTimer(ctx, c.Store, timerItem{
		Account: account, Scope: scope, UserID: game.OwnerID,
		Epoch: game.Epoch, Deadline: game.Deadline,
	}); err != nil {
		p.warn("timer-upsert", "seecolor", err)
	}
	return p.deliverCardSegment(ctx, c, segment, background)
}

func (p plugin) guessSeeColor(ctx context.Context, c *sdk.Context, cfg Config, account, user int64, scope string, number int, silentMiss ...bool) (sdk.Result, error) {
	silent := len(silentMiss) > 0 && silentMiss[0]
	key := scGameKey(account, scope)
	for range casAttempts {
		raw, err := loadRaw(ctx, c.Store, key)
		if err != nil {
			return sdk.Stop, err
		}
		if raw == nil {
			p.forgetSeeColor(account, scope)
			if silent {
				return sdk.Next, nil
			}
			return pluginkit.ReplyText(ctx, c, "当前没有进行中的找色差对局，发送 #给我点颜色看看 开始吧。")
		}
		game, ok := decodeSeeColorGame(raw)
		if !ok {
			p.forgetSeeColor(account, scope)
			if silent {
				return sdk.Next, nil
			}
			return pluginkit.ReplyText(ctx, c, "找色差对局记录暂时无法读取，请稍后再试。")
		}
		if game.State != "playing" {
			p.forgetSeeColor(account, scope)
			if silent {
				return sdk.Next, nil
			}
			return pluginkit.ReplyText(ctx, c, "当前没有进行中的找色差对局，发送 #给我点颜色看看 开始吧。")
		}
		total := game.Side * game.Side
		if number < 1 || number > total {
			if silent {
				p.forgetSeeColor(account, scope)
				return sdk.Next, nil
			}
			return pluginkit.ReplyText(ctx, c, fmt.Sprintf("编号需在 1 到 %d 之间。", total))
		}
		if number-1 != game.Target {
			return pluginkit.ReplyText(ctx, c, "没猜中，再仔细看看，继续直接发编号或 #块 <编号> 吧。")
		}
		if !p.seeColorAvailable(c, cfg) {
			return pluginkit.ReplyText(ctx, c, "图片卡片暂时不可用，本关已保留，请稍后再试。")
		}
		next := cloneSeeColorGame(game)
		next.Scores[user] += total
		if name := senderName(c.Event); name != "" {
			next.Names[user] = name
		}
		next.Level = game.Level + 1
		next.Side = seeColorSide(next.Level)
		next.Base, next.Diff, next.Target = p.generateColors(next.Level, next.Side)
		next.RoundID = p.newRoundID()
		next.Epoch = game.Epoch + 1
		background := p.cardBackground(ctx, c)
		view := buildSeeColorCardView(next)
		segment, ok := p.buildCardSegment(ctx, c.Render, "seecolor", view, background)
		if !ok {
			return pluginkit.ReplyText(ctx, c, "图片卡片暂时不可用，本关已保留，请稍后再试。")
		}
		next.Deadline = p.currentNow().Unix() + seeColorIdleSeconds(next.Side)
		data, err := json.Marshal(next)
		if err != nil {
			return sdk.Stop, err
		}
		ok, err = c.Store.CompareAndSwap(ctx, key, raw, data, scGameTTL)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			continue
		}
		p.rememberSeeColor(account, scope, next)
		if err := upsertTimer(ctx, c.Store, timerItem{
			Account: account, Scope: scope, UserID: next.OwnerID,
			Epoch: next.Epoch, Deadline: next.Deadline,
		}); err != nil {
			p.warn("timer-upsert", "seecolor", err)
		}
		return p.deliverCardSegment(ctx, c, segment, background)
	}
	return pluginkit.ReplyText(ctx, c, "对局刚刚有变化，请再试一次。")
}

func (p plugin) endSeeColor(ctx context.Context, c *sdk.Context, cfg Config, account, user int64, scope string) (sdk.Result, error) {
	key := scGameKey(account, scope)
	var finished seecolorGame
	var oldEpoch uint64
	var timerUser int64
	finishedOK := false
	reply, err := updateKV(ctx, c.Store, key, decodeSeeColorGame, seeColorTTL,
		func(raw []byte, game seecolorGame, exists bool) (*seecolorGame, string, error) {
			if !exists || game.State != "playing" {
				return nil, "当前没有进行中的找色差对局。", nil
			}
			if eventIsGroup(c) {
				privileged := c.Permissions.IsMaster || c.Permissions.IsOwner || c.Permissions.IsAdmin
				if user != game.OwnerID && !privileged {
					return nil, "只有发起者或管理员可以结束找色差。", nil
				}
			}
			next := cloneSeeColorGame(game)
			next.State = "finished"
			next.Epoch++
			finished = next
			oldEpoch = game.Epoch
			timerUser = game.OwnerID
			finishedOK = true
			return &next, "", nil
		})
	if err != nil {
		if errors.Is(err, errKVCorrupt) {
			p.forgetSeeColor(account, scope)
		}
		return p.replyKVError(ctx, c, err)
	}
	if reply != "" {
		return pluginkit.ReplyText(ctx, c, reply)
	}
	if !finishedOK {
		return sdk.Stop, nil
	}
	p.forgetSeeColor(account, scope)
	_ = removeTimerIfEpoch(ctx, c.Store, timerItem{Account: account, Scope: scope, UserID: timerUser, Epoch: oldEpoch})
	p.updateSeeColorRecords(ctx, c.Store, finished)
	view := buildSeeColorResultView(finished)
	return p.sendCard(ctx, c, cfg, "sc_board", view, seeColorResultText(finished))
}

func (p plugin) showSeeColorBoard(ctx context.Context, c *sdk.Context, cfg Config, account, user int64, scope string) (sdk.Result, error) {
	isGroup, groupID, ok := parseScope(scope)
	if !ok {
		return sdk.Next, nil
	}
	if !isGroup {
		raw, err := loadRaw(ctx, c.Store, scBestKey(account, user))
		if err != nil {
			return sdk.Stop, err
		}
		if raw == nil {
			return pluginkit.ReplyText(ctx, c, "你还没有找色差记录，发送 #给我点颜色看看 开始挑战吧。")
		}
		best, ok := decodeScBest(raw)
		if !ok {
			return pluginkit.ReplyText(ctx, c, "色榜暂时读不到，请稍后再试。")
		}
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("【我的色榜】最高分 %d 分，累计 %d 分。", best.Best, best.Total))
	}
	raw, err := loadRaw(ctx, c.Store, scBoardKey(account, groupID))
	if err != nil {
		return sdk.Stop, err
	}
	var b scBoard
	if raw != nil {
		decoded, ok := decodeScBoard(raw)
		if !ok {
			return pluginkit.ReplyText(ctx, c, "色榜暂时读不到，请稍后再试。")
		}
		b = decoded
	}
	if !cfg.UsePicture || c.Render == nil || cardTemplates == nil || cardTemplates["sc_board"] == nil {
		return pluginkit.ReplyText(ctx, c, seeColorBoardText(b, user))
	}
	view := buildSeeColorBoardView(b, user)
	return p.sendCard(ctx, c, cfg, "sc_board", view, seeColorBoardText(b, user))
}

func sortedScBoardIDs(b scBoard) []int64 {
	ids := make([]int64, 0, len(b))
	for id := range b {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, c := ids[i], ids[j]
		if b[a].Best != b[c].Best {
			return b[a].Best > b[c].Best
		}
		if b[a].Total != b[c].Total {
			return b[a].Total > b[c].Total
		}
		return a < c
	})
	return ids
}

func (p plugin) updateSeeColorRecords(ctx context.Context, store sdk.KVStore, game seecolorGame) {
	if store == nil || len(game.Scores) == 0 {
		return
	}
	isGroup, groupID, ok := parseScope(game.Scope)
	if !ok {
		return
	}
	userIDs := make([]int64, 0, len(game.Scores))
	for id := range game.Scores {
		userIDs = append(userIDs, id)
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })
	for _, userID := range userIDs {
		score := game.Scores[userID]
		if score <= 0 || userID <= 0 {
			continue
		}
		name := sanitizeName(game.Names[userID])
		if _, err := updateKV(ctx, store, scBestKey(game.Account, userID), decodeScBest,
			func(scBest) time.Duration { return scBestTTL },
			func(raw []byte, best scBest, exists bool) (*scBest, string, error) {
				if score > best.Best {
					best.Best = score
				}
				best.Total += score
				return &best, "", nil
			}); err != nil {
			p.warn("sc-best", "seecolor", err)
		}
		if !isGroup {
			continue
		}
		if _, err := updateKV(ctx, store, scBoardKey(game.Account, groupID), decodeScBoard,
			func(scBoard) time.Duration { return scBoardTTL },
			func(raw []byte, b scBoard, exists bool) (*scBoard, string, error) {
				if b == nil {
					b = scBoard{}
				}
				entry, found := b[userID]
				if !found && len(b) >= scBoardLimit {
					return nil, "", nil
				}
				if score > entry.Best {
					entry.Best = score
				}
				entry.Total += score
				if name != "" {
					entry.Name = name
				}
				b[userID] = entry
				return &b, "", nil
			}); err != nil {
			p.warn("sc-board", "seecolor", err)
		}
	}
}

func seeColorBoardText(b scBoard, user int64) string {
	if len(b) == 0 {
		return "本群还没有色榜记录，发送 #给我点颜色看看 开始挑战吧。"
	}
	ids := sortedScBoardIDs(b)
	var builder strings.Builder
	builder.WriteString("【本群色榜】")
	for index, id := range ids {
		entry := b[id]
		name := sanitizeName(entry.Name)
		if name == "" {
			name = fmt.Sprintf("群友 #%d", index+1)
		}
		if index < 5 {
			fmt.Fprintf(&builder, "\n第 %d 名 · %s · 最高 %d 分 / 累计 %d 分", index+1, name, entry.Best, entry.Total)
			if id == user {
				builder.WriteString("（你）")
			}
		} else if id == user {
			fmt.Fprintf(&builder, "\n你排第 %d 名 · %s · 最高 %d 分 / 累计 %d 分", index+1, name, entry.Best, entry.Total)
		}
	}
	return builder.String()
}

func seeColorResultText(game seecolorGame) string {
	var builder strings.Builder
	builder.WriteString("【找色差 · 本局结算】")
	if len(game.Scores) == 0 {
		builder.WriteString("\n本局还没人答对，发送 #给我点颜色看看 再开一局吧。")
		return builder.String()
	}
	type row struct {
		id    int64
		score int
	}
	rows := make([]row, 0, len(game.Scores))
	for id, score := range game.Scores {
		rows = append(rows, row{id: id, score: score})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].score != rows[j].score {
			return rows[i].score > rows[j].score
		}
		return rows[i].id < rows[j].id
	})
	fmt.Fprintf(&builder, "\n共通过 %d 关 · 本局最高 %d 分", game.Level-1, rows[0].score)
	for index, item := range rows {
		name := sanitizeName(game.Names[item.id])
		if name == "" {
			name = fmt.Sprintf("群友 #%d", index+1)
		}
		fmt.Fprintf(&builder, "\n第 %d 名 · %s · %d 分", index+1, name, item.score)
	}
	return builder.String()
}
