package phigros

// guess.go implements two mini games sharing one bounded session manager:
//   - 猜曲绘 (#phi猜曲绘 / #phi guess): a random 28%-35% crop of a local artwork;
//   - 开字母 (#phi开字母 / #phi letter): five titles masked to "*" with
//     #phi开 <char> reveals.
//
// Sessions are keyed by chat scope (group id for group chats, sender user id
// for private chats), expire after guessSessionTTL and are capped at
// maxGuessSessions. All session state is guarded by one mutex and only value
// snapshots escape the lock, so concurrent handlers stay race-free.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"image"
	_ "image/jpeg"
	"image/png"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	guessSessionTTL           = 5 * time.Minute
	maxGuessSessions          = 128
	guessCropMinPercent       = 45
	guessCropMaxPercent       = 55
	guessPromptViewportHeight = 640
	letterSongCount           = 5
	noActiveGameText          = "当前没有进行中的对局，发送 #phi猜曲绘 或 #phi开字母 开始一局。"
)

type guessSessionKind int

const (
	guessKindArtwork guessSessionKind = iota + 1
	guessKindLetter
)

func (k guessSessionKind) label() string {
	if k == guessKindLetter {
		return "开字母"
	}
	return "猜曲绘"
}

type letterRow struct {
	Song   Song
	Solved bool
}

type guessSession struct {
	kind      guessSessionKind
	startedAt time.Time
	expiresAt time.Time

	// 猜曲绘 state.
	answer     Song
	guessCount int
	hintsUsed  int

	// 开字母 state.
	rows       []letterRow
	opened     map[rune]bool
	hintCursor int
}

func (s *guessSession) clone() *guessSession {
	if s == nil {
		return nil
	}
	out := *s
	out.rows = append([]letterRow(nil), s.rows...)
	out.opened = make(map[rune]bool, len(s.opened))
	for r, open := range s.opened {
		out.opened[r] = open
	}
	return &out
}

type guessManager struct {
	mu          sync.Mutex
	sessions    map[string]*guessSession
	now         func() time.Time
	maxSessions int
}

func newGuessManager(now func() time.Time) *guessManager {
	if now == nil {
		now = time.Now
	}
	return &guessManager{sessions: map[string]*guessSession{}, now: now, maxSessions: maxGuessSessions}
}

// guessScopeKey isolates sessions per group chat (one shared game per group)
// or per private user.
func guessScopeKey(c *sdk.Context) string {
	if c == nil {
		return ""
	}
	messageType := ""
	if c.Event != nil {
		messageType = c.Event.MessageType
	}
	if messageType == "" {
		messageType = c.Runtime.MessageType
	}
	if messageType == "group" {
		groupID := int64(0)
		if c.Event != nil {
			groupID = c.Event.GroupID
		}
		if groupID == 0 {
			groupID = c.Runtime.GroupID
		}
		if groupID != 0 {
			return "group:" + strconv.FormatInt(groupID, 10)
		}
	}
	userID := int64(0)
	if c.Event != nil {
		userID = c.Event.UserID
	}
	if userID == 0 {
		userID = c.Runtime.UserID
	}
	return "user:" + strconv.FormatInt(userID, 10)
}

// purgeLocked drops expired sessions; caller holds m.mu.
func (m *guessManager) purgeLocked(now time.Time) {
	for key, sess := range m.sessions {
		if !now.Before(sess.expiresAt) {
			delete(m.sessions, key)
		}
	}
}

// peek returns a snapshot of the active session for key, or nil.
func (m *guessManager) peek(key string) *guessSession {
	if m == nil || key == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked(m.now())
	sess, ok := m.sessions[key]
	if !ok {
		return nil
	}
	return sess.clone()
}

// start installs session for key unless another active session already holds
// the slot. When the cap is reached the session expiring earliest is evicted.
func (m *guessManager) start(key string, session *guessSession) (installed *guessSession, existing *guessSession) {
	if m == nil || key == "" || session == nil {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.purgeLocked(now)
	if current, ok := m.sessions[key]; ok {
		return nil, current.clone()
	}
	if m.maxSessions > 0 && len(m.sessions) >= m.maxSessions {
		victim := ""
		var victimExpiry time.Time
		for candidate, sess := range m.sessions {
			if victim == "" || sess.expiresAt.Before(victimExpiry) {
				victim, victimExpiry = candidate, sess.expiresAt
			}
		}
		if victim != "" {
			delete(m.sessions, victim)
		}
	}
	session.startedAt = now
	session.expiresAt = now.Add(guessSessionTTL)
	m.sessions[key] = session
	return session.clone(), nil
}

// mutate applies fn to the active session for key under the lock; fn returns
// keep=false to finish (delete) the session. Every effective interaction
// (#phi提示 / #phi开 / #phi猜) refreshes the 5-minute TTL so players typing a
// reply never lose a live round. The returned snapshot is safe to use after
// the lock is released; nil means there was no active session.
func (m *guessManager) mutate(key string, fn func(sess *guessSession) (keep bool)) *guessSession {
	if m == nil || key == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.purgeLocked(now)
	sess, ok := m.sessions[key]
	if !ok {
		return nil
	}
	keep := true
	if fn != nil {
		keep = fn(sess)
	}
	if !keep {
		delete(m.sessions, key)
	} else {
		sess.expiresAt = now.Add(guessSessionTTL)
	}
	return sess.clone()
}

// activeCount reports the number of unexpired sessions (used by tests).
func (m *guessManager) activeCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purgeLocked(m.now())
	return len(m.sessions)
}

func (p *plugin) randIntn(n int) int {
	if n <= 1 {
		return 0
	}
	if p != nil && p.randomIntn != nil {
		return p.randomIntn(n)
	}
	return rand.Intn(n)
}

func shuffledIndexes(n int, randIntn func(int) int) []int {
	indexes := make([]int, n)
	for i := range indexes {
		indexes[i] = i
	}
	for i := n - 1; i > 0; i-- {
		j := randIntn(i + 1)
		indexes[i], indexes[j] = indexes[j], indexes[i]
	}
	return indexes
}

func decodeCoverDataURI(uri string) ([]byte, bool) {
	const marker = ";base64,"
	index := strings.Index(uri, marker)
	if index < 0 {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(uri[index+len(marker):])
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	return raw, true
}

// cropGuessArtwork decodes a PNG/JPEG artwork with the standard library and
// crops a fixed 4:3 region whose height is 45%-55% of the original height
// (width = height*4/3, clamped to the image bounds). At that size the slice
// keeps enough pixel density for a 500px frame while covering roughly 15%-20%
// of the artwork. It returns the cropped PNG bytes.
func cropGuessArtwork(raw []byte, randIntn func(int) int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < 8 || height < 8 {
		return nil, errors.New("phigros: artwork too small to crop")
	}
	pct := guessCropMinPercent + randIntn(guessCropMaxPercent-guessCropMinPercent+1)
	cropH := height * pct / 100
	if cropH < 1 {
		cropH = 1
	}
	if cropH > height {
		cropH = height
	}
	cropW := cropH * 4 / 3
	if cropW > width {
		cropW = width
		cropH = cropW * 3 / 4
	}
	if cropW < 1 {
		cropW = 1
	}
	if cropH < 1 {
		cropH = 1
	}
	maxX := width - cropW
	maxY := height - cropH
	x, y := 0, 0
	if maxX > 0 {
		x = randIntn(maxX + 1)
	}
	if maxY > 0 {
		y = randIntn(maxY + 1)
	}
	rect := image.Rect(bounds.Min.X+x, bounds.Min.Y+y, bounds.Min.X+x+cropW, bounds.Min.Y+y+cropH)
	sub := img
	if subber, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		sub = subber.SubImage(rect)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, sub); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---------------------------------------------------------------------------
// 猜曲绘卡片 (guess_card.html) model
// ---------------------------------------------------------------------------

type guessCardData struct {
	// IsPrompt selects the compact 540x405 full-bleed prompt layout (slice art
	// + corner pills + bottom command strip). False renders the 760x428
	// full-bleed reveal card.
	IsPrompt   bool
	Badge      string
	Headline   string
	Subline    string
	Stats      string
	CornerPill string
	FooterLeft string
	ArtworkURI template.URL
	Alt        string
	HasArtwork bool
	CoverURI   template.URL
}

// PosterCSS returns the shared glass-poster stylesheet as trusted CSS.
func (guessCardData) PosterCSS() template.CSS { return template.CSS(pluginkit.PosterGlassCSS) }

// BackgroundCSS layers the validated inline picture beneath the shared
// gradient; an empty URI keeps the gradient-only backdrop.
func (d guessCardData) BackgroundCSS() template.CSS {
	return pluginkit.PosterBackgroundCSS(string(d.CoverURI))
}

func (p *plugin) renderGuessCard(ctx context.Context, c *sdk.Context, card guessCardData, fallback string) (sdk.Result, error) {
	if _, err := p.renderGlassCard(ctx, c, guessCardTemplate, card, fallback, defaultCardViewportHeight); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

// renderGuessPromptCard renders the compact 540px prompt card. When no
// renderer is available or the card render fails, it degrades to sending the
// raw cropped slice as a plain image plus the one-line caption.
func (p *plugin) renderGuessPromptCard(ctx context.Context, c *sdk.Context, card guessCardData, cropPNG []byte, caption string) (sdk.Result, error) {
	degrade := func() (sdk.Result, error) {
		if _, err := c.Reply(ctx, sdk.ImagePNG(cropPNG), sdk.Text(caption)); err != nil {
			return sdk.Stop, err
		}
		return sdk.Stop, nil
	}
	renderer := c.Render
	if renderer == nil {
		renderer = p.renderer
	}
	if renderer == nil || guessCardTemplate == nil || guessCardTemplateErr != nil {
		return degrade()
	}
	markup, err := guessCardTemplate.Render(card)
	if err != nil {
		return degrade()
	}
	renderCtx, cancel := context.WithTimeout(ctx, cardRenderTimeout)
	defer cancel()
	outcome := renderer.RenderWithFallback(renderCtx, sdk.RenderRequest{
		HTML: markup,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            guessPromptViewportHeight,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			CaptureSelector:   ".poster-frame",
			OmitBackground:    true,
		},
	})
	if outcome.Err != nil || outcome.Image == nil || len(outcome.Image.Data) == 0 || len(outcome.Image.Data) > sdk.MaxRenderImageBytes {
		return degrade()
	}
	segment, err := pluginkit.CompressCardTo(outcome.Image.Data, pluginkit.MaxCardBytes)
	if err != nil {
		return degrade()
	}
	if _, err := c.Reply(ctx, segment); err != nil {
		return sdk.Stop, err
	}
	return sdk.Stop, nil
}

func activeSessionNotice(kind guessSessionKind) string {
	return fmt.Sprintf("当前会话已有进行中的%s对局，请先完成或发送 #phi放弃 结束本局。", kind.label())
}

// formatHighestConstant renders the largest chart constant of a song.
func formatHighestConstant(song Song) string {
	highest := 0.0
	found := false
	for _, chart := range song.Charts {
		if !found || chart.Constant > highest {
			highest = chart.Constant
			found = true
		}
	}
	if !found {
		return "—"
	}
	return fmt.Sprintf("%.1f", highest)
}

// ---------------------------------------------------------------------------
// 猜曲绘 handlers
// ---------------------------------------------------------------------------

// guessWrapperPairs lists the matching outer wrappers players copy verbatim
// from prompts.
var guessWrapperPairs = [][2]string{{"<", ">"}, {"《", "》"}, {"「", "」"}, {"【", "】"}}

// stripGuessWrappers removes matching outer wrapper pairs (up to a few
// nested layers) from guesses and song queries, so copy-pasted
// 「#phi猜<曲名>」/《曲名》/「曲名」/【曲名】 still match.
func stripGuessWrappers(raw string) string {
	value := strings.TrimSpace(raw)
	for depth := 0; depth < 3; depth++ {
		stripped := false
		for _, pair := range guessWrapperPairs {
			open, close := pair[0], pair[1]
			if len(value) < len(open)+len(close) || !strings.HasPrefix(value, open) || !strings.HasSuffix(value, close) {
				continue
			}
			inner := strings.TrimSpace(value[len(open) : len(value)-len(close)])
			if inner == "" {
				continue
			}
			value = inner
			stripped = true
			break
		}
		if !stripped {
			break
		}
	}
	return value
}

// guessStartCaption is the one-line prompt sent together with the raw cropped
// slice. It must never contain anything about the answer.
const guessStartCaption = "Phigros 猜曲绘（5 分钟内有效）：#phi猜 曲名 · #phi提示 · #phi放弃"

func (p *plugin) handleGuessStart(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	key := guessScopeKey(c)
	if key == "" {
		return sdk.Next, nil
	}
	if existing := p.guess.peek(key); existing != nil {
		return pluginkit.ReplyText(ctx, c, activeSessionNotice(existing.kind))
	}
	if p.catalog == nil {
		return pluginkit.ReplyText(ctx, c, "曲库未就绪，暂时无法开始猜曲绘。")
	}
	catalog := p.catalog.load(ctx, cfg)
	if len(catalog.Songs) == 0 {
		return pluginkit.ReplyText(ctx, c, "当前曲库为空，无法开始猜曲绘。")
	}
	order := shuffledIndexes(len(catalog.Songs), p.randIntn)
	var picked *Song
	var cropPNG []byte
	for _, index := range order {
		song := catalog.Songs[index]
		uri := p.catalog.LoadLocalCoverDataURI(cfg, song.ID)
		if uri == "" {
			continue
		}
		raw, ok := decodeCoverDataURI(uri)
		if !ok {
			continue
		}
		cropped, err := cropGuessArtwork(raw, p.randIntn)
		if err != nil || len(cropped) == 0 {
			continue
		}
		songCopy := song
		picked = &songCopy
		cropPNG = cropped
		break
	}
	if picked == nil {
		return pluginkit.ReplyText(ctx, c, "本地曲库没有可用曲绘（请确认 data/phigros/ill 或 illLow 目录存在），暂时无法开始猜曲绘。")
	}
	installed, existing := p.guess.start(key, &guessSession{kind: guessKindArtwork, answer: *picked})
	if existing != nil {
		return pluginkit.ReplyText(ctx, c, activeSessionNotice(existing.kind))
	}
	if installed == nil {
		return pluginkit.ReplyText(ctx, c, "开启猜曲绘失败，请稍后再试。")
	}
	sliceURI := encodeCoverDataURI(cropPNG)
	if sliceURI == "" {
		return pluginkit.ReplyText(ctx, c, "曲绘切片编码失败，请稍后再试。")
	}
	card := guessCardData{
		IsPrompt:   true,
		Badge:      "猜曲绘",
		CornerPill: "5 分钟有效",
		FooterLeft: "#phi猜 曲名 · #phi提示 · #phi放弃",
		ArtworkURI: template.URL(sliceURI),
		Alt:        "局部曲绘",
		HasArtwork: true,
		CoverURI:   template.URL(sliceURI),
	}
	return p.renderGuessPromptCard(ctx, c, card, cropPNG, guessStartCaption)
}

func (p *plugin) handleGuessHint(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	key := guessScopeKey(c)
	if key == "" {
		return sdk.Next, nil
	}
	reply := ""
	snapshot := p.guess.mutate(key, func(sess *guessSession) bool {
		switch sess.kind {
		case guessKindArtwork:
			if sess.hintsUsed >= 3 {
				reply = "本局 3 条线索已全部给出，没有更多提示了，加油猜吧！"
				return true
			}
			sess.hintsUsed++
			song := sess.answer
			switch sess.hintsUsed {
			case 1:
				reply = fmt.Sprintf("线索 1/3：所属章节「%s」", fallbackDash(song.Chapter))
			case 2:
				reply = fmt.Sprintf("线索 2/3：曲师 %s · 画师 %s", fallbackUnknown(song.Composer), fallbackUnknown(song.Illustrator))
			default:
				reply = fmt.Sprintf("线索 3/3：BPM %s · 最高定数 %s", fallbackDash(song.BPM), formatHighestConstant(song))
			}
		case guessKindLetter:
			unsolved := make([]int, 0, len(sess.rows))
			for i, row := range sess.rows {
				if !row.Solved {
					unsolved = append(unsolved, i)
				}
			}
			if len(unsolved) == 0 {
				reply = "所有曲目都已解出，没有可提示的内容了。"
				return true
			}
			if sess.hintCursor >= len(unsolved) {
				reply = "没有更多提示了，试试 #phi猜 曲名 或 #phi放弃。"
				return true
			}
			rowIndex := unsolved[sess.hintCursor]
			sess.hintCursor++
			row := sess.rows[rowIndex]
			reply = fmt.Sprintf("提示：第 %d 首 — 章节「%s」· 曲师 %s", rowIndex+1, fallbackDash(row.Song.Chapter), fallbackUnknown(row.Song.Composer))
		}
		return true
	})
	if snapshot == nil {
		return pluginkit.ReplyText(ctx, c, noActiveGameText)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

func (p *plugin) revealGuessArtwork(ctx context.Context, c *sdk.Context, cfg Config, sess *guessSession, solved bool) (sdk.Result, error) {
	song := sess.answer
	fullURI := ""
	if p.catalog != nil {
		fullURI = p.catalog.LoadLocalCoverDataURI(cfg, song.ID)
		if fullURI == "" {
			fullURI = p.catalog.LoadCoverDataURI(ctx, cfg, song)
		}
	}
	badge := "答案揭晓"
	stats := "已揭晓答案"
	if solved {
		badge = "猜中了！"
		stats = fmt.Sprintf("共猜 %d 次", sess.guessCount)
	}
	card := guessCardData{
		Badge:      badge,
		Headline:   song.Title,
		Subline:    fmt.Sprintf("曲师 %s · 画师 %s", fallbackUnknown(song.Composer), fallbackUnknown(song.Illustrator)),
		Stats:      stats,
		ArtworkURI: template.URL(fullURI),
		Alt:        song.Title,
		HasArtwork: fullURI != "",
		CoverURI:   template.URL(fullURI),
	}
	fallback := fmt.Sprintf("Phigros 猜曲绘结算：%s — 曲师 %s（%s）", song.Title, fallbackUnknown(song.Composer), stats)
	return p.renderGuessCard(ctx, c, card, fallback)
}

// ---------------------------------------------------------------------------
// 开字母 handlers
// ---------------------------------------------------------------------------

func maskLetterTitle(title string, opened map[rune]bool) string {
	var builder strings.Builder
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if opened[unicode.ToLower(r)] {
				builder.WriteRune(r)
			} else {
				builder.WriteRune('*')
			}
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func sortedOpenedRunes(opened map[rune]bool) []rune {
	runes := make([]rune, 0, len(opened))
	for r, open := range opened {
		if open {
			runes = append(runes, r)
		}
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })
	return runes
}

func letterBoardText(sess *guessSession, headline string) string {
	var builder strings.Builder
	builder.WriteString(headline)
	builder.WriteString("\n")
	for index, row := range sess.rows {
		if row.Solved {
			fmt.Fprintf(&builder, "%d. %s（已猜出）\n", index+1, row.Song.Title)
			continue
		}
		fmt.Fprintf(&builder, "%d. %s\n", index+1, maskLetterTitle(row.Song.Title, sess.opened))
	}
	if opened := sortedOpenedRunes(sess.opened); len(opened) > 0 {
		fmt.Fprintf(&builder, "已翻开字符：%s\n", string(opened))
	} else {
		builder.WriteString("已翻开字符：无\n")
	}
	builder.WriteString("指令：#phi开 <字符> 翻字 · #phi猜 曲名 作答 · #phi提示 · #phi放弃")
	return builder.String()
}

func (p *plugin) handleLetterStart(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	key := guessScopeKey(c)
	if key == "" {
		return sdk.Next, nil
	}
	if existing := p.guess.peek(key); existing != nil {
		return pluginkit.ReplyText(ctx, c, activeSessionNotice(existing.kind))
	}
	if p.catalog == nil {
		return pluginkit.ReplyText(ctx, c, "曲库未就绪，暂时无法开始开字母。")
	}
	catalog := p.catalog.load(ctx, cfg)
	if len(catalog.Songs) < letterSongCount {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("曲库中曲目不足 %d 首，暂时无法开始开字母。", letterSongCount))
	}
	order := shuffledIndexes(len(catalog.Songs), p.randIntn)
	rows := make([]letterRow, 0, letterSongCount)
	for i := 0; i < letterSongCount; i++ {
		rows = append(rows, letterRow{Song: catalog.Songs[order[i]]})
	}
	session := &guessSession{kind: guessKindLetter, rows: rows, opened: map[rune]bool{}}
	installed, existing := p.guess.start(key, session)
	if existing != nil {
		return pluginkit.ReplyText(ctx, c, activeSessionNotice(existing.kind))
	}
	if installed == nil {
		return pluginkit.ReplyText(ctx, c, "开启开字母失败，请稍后再试。")
	}
	return pluginkit.ReplyText(ctx, c, letterBoardText(installed, "Phigros 开字母：猜出以下 5 首曲目！"))
}

func (p *plugin) handleLetterOpen(ctx context.Context, c *sdk.Context, rawChar string) (sdk.Result, error) {
	key := guessScopeKey(c)
	if key == "" {
		return sdk.Next, nil
	}
	arg := strings.TrimSpace(rawChar)
	if utf8.RuneCountInString(arg) != 1 {
		return pluginkit.ReplyText(ctx, c, "请发送单个字符，例如：#phi开 A 或 #phi开 曲。")
	}
	r, _ := utf8.DecodeRuneInString(arg)
	if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
		return pluginkit.ReplyText(ctx, c, "只能翻开字母、数字或汉字，空格与标点本来就显示在题板上。")
	}
	lower := unicode.ToLower(r)
	reply := ""
	snapshot := p.guess.mutate(key, func(sess *guessSession) bool {
		if sess.kind != guessKindLetter {
			reply = "当前进行中的是猜曲绘对局，请使用 #phi猜 曲名 作答或 #phi放弃。"
			return true
		}
		if sess.opened[lower] {
			reply = fmt.Sprintf("字符「%c」已经翻开过了。\n%s", r, letterBoardText(sess, "Phigros 开字母"))
			return true
		}
		matches := 0
		for _, row := range sess.rows {
			if row.Solved {
				continue
			}
			for _, titleRune := range row.Song.Title {
				if (unicode.IsLetter(titleRune) || unicode.IsDigit(titleRune)) && unicode.ToLower(titleRune) == lower {
					matches++
				}
			}
		}
		if matches == 0 {
			reply = fmt.Sprintf("未解出的曲名中都没有「%c」，换一个字符试试。", r)
			return true
		}
		sess.opened[lower] = true
		reply = fmt.Sprintf("翻开了字符「%c」（共 %d 处）。\n%s", r, matches, letterBoardText(sess, "Phigros 开字母"))
		return true
	})
	if snapshot == nil {
		return pluginkit.ReplyText(ctx, c, noActiveGameText)
	}
	return pluginkit.ReplyText(ctx, c, reply)
}

// ---------------------------------------------------------------------------
// Shared answer / give-up handlers
// ---------------------------------------------------------------------------

func normalizeGuessText(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

// guessMatchesSong compares a player guess against the song's title, aliases
// and ID after case/whitespace normalization.
func guessMatchesSong(song Song, raw string) bool {
	needle := normalizeGuessText(raw)
	if needle == "" {
		return false
	}
	candidates := make([]string, 0, 3+len(song.Aliases))
	candidates = append(candidates, song.Title, song.ID, canonicalSaveSongID(song.ID))
	candidates = append(candidates, song.Aliases...)
	for _, candidate := range candidates {
		if normalizeGuessText(candidate) == needle {
			return true
		}
	}
	return false
}

func (p *plugin) handleGuessAnswer(ctx context.Context, c *sdk.Context, cfg Config, rawGuess string) (sdk.Result, error) {
	key := guessScopeKey(c)
	if key == "" {
		return sdk.Next, nil
	}
	guess := stripGuessWrappers(rawGuess)
	if guess == "" {
		return pluginkit.ReplyText(ctx, c, "请给出想猜的曲名或别名。")
	}
	var finished *guessSession
	textReply := ""
	snapshot := p.guess.mutate(key, func(sess *guessSession) bool {
		switch sess.kind {
		case guessKindArtwork:
			sess.guessCount++
			if guessMatchesSong(sess.answer, guess) {
				finished = sess.clone()
				return false
			}
			textReply = fmt.Sprintf("未猜中（已猜 %d 次），再试试吧！可发送 #phi提示 获取线索。", sess.guessCount)
			return true
		case guessKindLetter:
			for i := range sess.rows {
				if !guessMatchesSong(sess.rows[i].Song, guess) {
					continue
				}
				if sess.rows[i].Solved {
					textReply = fmt.Sprintf("「%s」已经解出来了，试试别的曲目。\n%s", sess.rows[i].Song.Title, letterBoardText(sess, "Phigros 开字母"))
					return true
				}
				sess.rows[i].Solved = true
				allSolved := true
				for _, row := range sess.rows {
					if !row.Solved {
						allSolved = false
						break
					}
				}
				if allSolved {
					textReply = letterBoardText(sess, fmt.Sprintf("猜中了「%s」！全部 %d 首均已解出，开字母结束：", sess.rows[i].Song.Title, len(sess.rows)))
					return false
				}
				textReply = letterBoardText(sess, fmt.Sprintf("猜中了「%s」！", sess.rows[i].Song.Title))
				return true
			}
			textReply = "没有匹配到列表里未解出的曲目，再想想或发送 #phi提示。"
			return true
		}
		return true
	})
	if finished != nil {
		return p.revealGuessArtwork(ctx, c, cfg, finished, true)
	}
	if snapshot == nil {
		return pluginkit.ReplyText(ctx, c, noActiveGameText)
	}
	return pluginkit.ReplyText(ctx, c, textReply)
}

func (p *plugin) handleGuessGiveUp(ctx context.Context, c *sdk.Context, cfg Config) (sdk.Result, error) {
	key := guessScopeKey(c)
	if key == "" {
		return sdk.Next, nil
	}
	var final *guessSession
	snapshot := p.guess.mutate(key, func(sess *guessSession) bool {
		final = sess.clone()
		return false
	})
	if snapshot == nil || final == nil {
		return pluginkit.ReplyText(ctx, c, noActiveGameText)
	}
	if final.kind == guessKindArtwork {
		return p.revealGuessArtwork(ctx, c, cfg, final, false)
	}
	var builder strings.Builder
	builder.WriteString("Phigros 开字母已结束，全部答案：\n")
	for index, row := range final.rows {
		fmt.Fprintf(&builder, "%d. %s — 曲师 %s\n", index+1, row.Song.Title, fallbackUnknown(row.Song.Composer))
	}
	return pluginkit.ReplyText(ctx, c, strings.TrimRight(builder.String(), "\n"))
}
