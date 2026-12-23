package phigros

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

// difficultyOrder lists the canonical Phigros chart difficulties.
var difficultyOrder = []string{"EZ", "HD", "IN", "AT"}

const (
	maxCatalogBytes = 4 << 20
	// maxCoverBytes caps remote CoverURL / template fetches; local files may use
	// the full-resolution originals up to maxLocalCoverBytes (8 MiB).
	maxCoverBytes              = 4 << 20
	maxLocalCoverBytes         = 8 << 20
	maxCatalogURLBytes         = 2048
	defaultCatalogCacheEntries = 8
	defaultLocalCacheEntries   = 8
	defaultCoverCacheEntries   = 32
	// Base64 inflates an 8 MiB local cover to ~10.7 MiB of Data URI, so the LRU
	// budget leaves room for several hi-res illustrations at once.
	defaultCoverCacheBytes = 64 << 20
	floatTolerance         = 1e-9
	catalogUserAgent       = "Otonashi-Phigros/1.0"
)

var (
	utf8BOM         = []byte{0xEF, 0xBB, 0xBF}
	coverExtensions = []string{".png", ".jpg", ".webp", ".jpeg"}
)

var (
	errBlockedIP     = errors.New("phigros: address is private or loopback")
	errInvalidURL    = errors.New("phigros: invalid data_url")
	errCatalogLarge  = errors.New("phigros: catalog exceeds size limit")
	errInvalidJSON   = errors.New("phigros: invalid catalog json")
	errEmptyCatalog  = errors.New("phigros: catalog has no valid songs")
	errInvalidRange  = errors.New("定数范围格式无效，示例：15、15.5 或 14.5-15.5（范围 1.0–18.0）。")
	errCatalogStatus = errors.New("phigros: unexpected http status")
)

// Chart holds the public metadata of one difficulty chart.
type Chart struct {
	Constant float64 `json:"constant"`
	Notes    int     `json:"notes"`
	Charter  string  `json:"charter"`
}

// Song holds the public metadata and difficulty charts of one Phigros track.
type Song struct {
	ID          string           `json:"id"`
	Title       string           `json:"title"`
	Composer    string           `json:"composer"`
	Illustrator string           `json:"illustrator"`
	Chapter     string           `json:"chapter"`
	BPM         string           `json:"bpm"`
	CoverURL    string           `json:"cover_url,omitempty"`
	Aliases     []string         `json:"aliases,omitempty"`
	Charts      map[string]Chart `json:"charts"`
}

type catalogResult struct {
	Songs        []Song
	FromFallback bool
}

type chartMatch struct {
	Song       Song
	Difficulty string
	Chart      Chart
}

type constantRange struct {
	Min   float64
	Max   float64
	Exact bool
}

func (r constantRange) matches(constant float64) bool {
	return constant >= r.Min-floatTolerance && constant <= r.Max+floatTolerance
}

// builtinSampleSongs is a small clean-room offline baseline containing only
// basic public metadata for 8 well-known Phigros tracks. Chart constants and
// note counts are representative offline demo/test values; operators can point
// data_url at an external JSON catalog for full up-to-date data.
var builtinSampleSongs = []Song{
	{
		ID:          "glaciaxion",
		Title:       "Glaciaxion",
		Composer:    "SunsetRay",
		Illustrator: "—",
		Chapter:     "过去的章节",
		BPM:         "150",
		Aliases:     []string{"冰河", "glacia"},
		Charts: map[string]Chart{
			"EZ": {Constant: 4.5, Notes: 280, Charter: "—"},
			"HD": {Constant: 9.5, Notes: 520, Charter: "—"},
			"IN": {Constant: 12.5, Notes: 760, Charter: "—"},
		},
	},
	{
		ID:          "cross-soul",
		Title:       "Cross†Soul",
		Composer:    "HyuN feat. Syepias",
		Illustrator: "—",
		Chapter:     "单曲精选集",
		BPM:         "200",
		Aliases:     []string{"cross soul", "十字灵魂"},
		Charts: map[string]Chart{
			"EZ": {Constant: 6.5, Notes: 360, Charter: "—"},
			"HD": {Constant: 11.0, Notes: 640, Charter: "—"},
			"IN": {Constant: 15.1, Notes: 1020, Charter: "—"},
		},
	},
	{
		ID:          "chronostasis",
		Title:       "Chronostasis",
		Composer:    "黒皇帝",
		Illustrator: "—",
		Chapter:     "第七章 时钟悖论",
		BPM:         "185",
		Aliases:     []string{"时间静止", "chrono"},
		Charts: map[string]Chart{
			"EZ": {Constant: 6.0, Notes: 340, Charter: "—"},
			"HD": {Constant: 11.5, Notes: 680, Charter: "—"},
			"IN": {Constant: 15.3, Notes: 1080, Charter: "—"},
		},
	},
	{
		ID:          "spasmodic",
		Title:       "Spasmodic",
		Composer:    "姜米條",
		Illustrator: "—",
		Chapter:     "第五章 霓虹灯牌",
		BPM:         "150",
		Aliases:     []string{"痉挛", "spas"},
		Charts: map[string]Chart{
			"EZ": {Constant: 6.5, Notes: 380, Charter: "—"},
			"HD": {Constant: 11.5, Notes: 710, Charter: "—"},
			"IN": {Constant: 15.6, Notes: 1140, Charter: "—"},
			"AT": {Constant: 16.3, Notes: 1320, Charter: "—"},
		},
	},
	{
		ID:          "rrharil",
		Title:       "Rrhar'il",
		Composer:    "Team Grimoire",
		Illustrator: "—",
		Chapter:     "第七章 时钟悖论",
		BPM:         "186",
		Aliases:     []string{"rr", "阿哈", "表魔王"},
		Charts: map[string]Chart{
			"EZ": {Constant: 7.0, Notes: 410, Charter: "—"},
			"HD": {Constant: 12.0, Notes: 760, Charter: "—"},
			"IN": {Constant: 15.7, Notes: 1210, Charter: "—"},
			"AT": {Constant: 16.8, Notes: 1480, Charter: "—"},
		},
	},
	{
		ID:          "igallta",
		Title:       "Igallta",
		Composer:    "Se-U-Ra",
		Illustrator: "—",
		Chapter:     "第六章 方舟",
		BPM:         "185",
		Aliases:     []string{"iga", "伊加尔塔"},
		Charts: map[string]Chart{
			"EZ": {Constant: 7.5, Notes: 420, Charter: "—"},
			"HD": {Constant: 12.5, Notes: 780, Charter: "—"},
			"IN": {Constant: 15.8, Notes: 1190, Charter: "—"},
			"AT": {Constant: 16.7, Notes: 1440, Charter: "—"},
		},
	},
	{
		ID:          "destruction-321",
		Title:       "Destruction 3,2,1",
		Composer:    "Normal1zer vs. Broken Nerdz",
		Illustrator: "—",
		Chapter:     "第八章 凌日潮汐",
		BPM:         "162",
		Aliases:     []string{"321", "d321", "毁灭"},
		Charts: map[string]Chart{
			"EZ": {Constant: 7.0, Notes: 400, Charter: "—"},
			"HD": {Constant: 12.0, Notes: 740, Charter: "—"},
			"IN": {Constant: 15.8, Notes: 1240, Charter: "—"},
			"AT": {Constant: 16.6, Notes: 1460, Charter: "—"},
		},
	},
	{
		ID:          "distorted-fate",
		Title:       "Distorted Fate",
		Composer:    "Sakuzyo",
		Illustrator: "—",
		Chapter:     "第八章 凌日潮汐",
		BPM:         "190",
		Aliases:     []string{"df", "扭曲命运"},
		Charts: map[string]Chart{
			"EZ": {Constant: 7.0, Notes: 430, Charter: "—"},
			"HD": {Constant: 12.5, Notes: 810, Charter: "—"},
			"IN": {Constant: 15.9, Notes: 1280, Charter: "—"},
			"AT": {Constant: 16.9, Notes: 1520, Charter: "—"},
		},
	},
}

// builtinTips is an original concise collection of rhythm-game practice tips.
var builtinTips = []string{
	"延迟校准建议先用打击音效微调，再连续打两三遍低难度熟悉歌确认手感。",
	"高密度交互段落不必死盯单个音符，可以把视线微微上移以提前预读谱面。",
	"出现频繁 Bad 时先降低一档难度练习稳定度，往往比硬刚高定数更快涨 RKS。",
	"多指玩家可提前规划换指路线，减少临时交叉带来的误触与位移负担。",
	"蓝键（Drag）和黄键（Flick）在判定线上按住或滑过即可，不必刻意卡点重敲。",
	"长押（Hold）只需盯住开头判定，尾判通常比较宽松，可以把注意力转给下一拍。",
	"反手或旋转谱面感到眩晕时，试着锁定判定线中点并用余光跟随下落节奏。",
	"RKS 计算只看单曲最高 ACC；ACC 低于 70% 时该谱面贡献值为 0。",
	"想稳步冲分，可以优先挑定数略低于目标、但能稳定打到 98% 以上的谱面推 ACC。",
	"手感发僵或手指疲劳时及时休息几分钟，避免在低状态时反复刷坏肌肉记忆。",
	"遇到难段可以把流速略微调快一点，拉开音符间距有时能明显减轻读谱压力。",
	"练习新曲前先听两遍原曲记下变速与重音位置，实战时更容易稳住节奏。",
}

type localCatalogEntry struct {
	fingerprint string
	songs       []Song
}

type catalogClient struct {
	injected   *http.Client
	cache      *pluginkit.TTLLRUCache[string, []Song]
	coverCache *pluginkit.TTLLRUCache[string, string]
	localMu    sync.Mutex
	localCache map[string]localCatalogEntry
	mu         sync.Mutex
	clients    map[bool]*http.Client
}

func newCatalogClient(options Options) *catalogClient {
	return &catalogClient{
		injected: options.HTTPClient,
		cache: pluginkit.NewTTLLRUCache[string, []Song](pluginkit.TTLLRUCacheConfig[[]Song]{
			MaxEntries: defaultCatalogCacheEntries,
			Now:        options.Now,
		}),
		coverCache: pluginkit.NewTTLLRUCache[string, string](pluginkit.TTLLRUCacheConfig[string]{
			MaxEntries: defaultCoverCacheEntries,
			MaxBytes:   defaultCoverCacheBytes,
			SizeFn:     func(v string) int64 { return int64(len(v)) },
			Now:        options.Now,
		}),
		localCache: map[string]localCatalogEntry{},
		clients:    map[bool]*http.Client{},
	}
}

func (c *catalogClient) close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, client := range c.clients {
		if transport, ok := client.Transport.(*http.Transport); ok {
			transport.CloseIdleConnections()
		}
	}
	c.clients = map[bool]*http.Client{}
}

func (c *catalogClient) clientFor(allowPrivate bool) *http.Client {
	if c.injected != nil {
		return c.injected
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if client, ok := c.clients[allowPrivate]; ok {
		return client
	}
	client := newCatalogHTTPClient(allowPrivate)
	c.clients[allowPrivate] = client
	return client
}

// newCatalogHTTPClient builds a transport without environment proxies so
// private/loopback blocking cannot be bypassed indirectly. Redirects are never
// followed.
func newCatalogHTTPClient(allowPrivate bool) *http.Client {
	dialContext := guardedDialContext
	if allowPrivate {
		dialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: maxTimeoutMS * time.Millisecond,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// isBlockedIP reports whether ip is not a normal public unicast address. It
// rejects loopback, private, link-local, CGNAT, documentation, benchmarking,
// multicast and reserved ranges for both IPv4 and IPv6.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4.IsLoopback() || v4.IsPrivate() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() ||
			v4.IsMulticast() || v4.IsUnspecified() || v4.IsInterfaceLocalMulticast() {
			return true
		}
		switch {
		case v4[0] == 0, v4[0] >= 240:
			return true
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return true
		case v4[0] == 192 && v4[1] == 0 && (v4[2] == 0 || v4[2] == 2):
			return true
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return true
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100:
			return true
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113:
			return true
		}
		return false
	}
	if len(ip) >= 4 && ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast()
}

// guardedDialContext resolves the target host and dials only verified public
// addresses. The Control hook repeats the check on the socket address actually
// being connected, guarding against DNS rebinding between lookup and dial.
func guardedDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		if isBlockedIP(parsed) {
			return nil, fmt.Errorf("%w: %s", errBlockedIP, parsed)
		}
		ips = []net.IP{parsed}
	} else {
		addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if len(addresses) == 0 {
			return nil, fmt.Errorf("phigros: resolve %s: no addresses", host)
		}
		for _, entry := range addresses {
			if isBlockedIP(entry.IP) {
				return nil, fmt.Errorf("%w: %s", errBlockedIP, entry.IP)
			}
			ips = append(ips, entry.IP)
		}
	}
	dialer := &net.Dialer{
		Timeout:   4 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, target string, _ syscall.RawConn) error {
			targetHost, _, splitErr := net.SplitHostPort(target)
			if splitErr != nil {
				return splitErr
			}
			if ip := net.ParseIP(targetHost); ip != nil && isBlockedIP(ip) {
				return fmt.Errorf("%w: %s", errBlockedIP, ip)
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errors.New("phigros: no usable address")
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

func validateDataURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxCatalogURLBytes || strings.ContainsAny(raw, " \t\r\n") {
		return nil, errInvalidURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, errInvalidURL
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errInvalidURL
	}
	if parsed.User != nil {
		return nil, errInvalidURL
	}
	parsed.Scheme = scheme
	return parsed, nil
}

func (c *catalogClient) load(ctx context.Context, cfg Config) catalogResult {
	fallback := func() catalogResult {
		return catalogResult{Songs: cloneSongs(builtinSampleSongs), FromFallback: true}
	}
	if c == nil {
		return fallback()
	}
	// Priority 1: explicit remote data_url (if valid and fetch succeeds).
	if strings.TrimSpace(cfg.DataURL) != "" {
		if songs, ok := c.loadRemoteCatalog(ctx, cfg); ok {
			return catalogResult{Songs: songs, FromFallback: false}
		}
	}
	// Priority 2: explicit local_data_dir or auto-probed local CSV/YAML catalog.
	if dir := resolveLocalDir(cfg.LocalDataDir, defaultLocalDataDirs); dir != "" {
		if songs, err := c.loadLocalCatalog(dir); err == nil && len(songs) > 0 {
			return catalogResult{Songs: songs, FromFallback: false}
		}
	}
	// Priority 3: clean-room built-in sample catalog.
	return fallback()
}

func (c *catalogClient) loadRemoteCatalog(ctx context.Context, cfg Config) ([]Song, bool) {
	parsed, err := validateDataURL(cfg.DataURL)
	if err != nil {
		return nil, false
	}
	cacheKey := parsed.String() + "|private=" + strconv.FormatBool(cfg.AllowPrivateURL)
	if cached, ok := c.cache.Get(cacheKey); ok && len(cached) > 0 {
		return cloneSongs(cached), true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeoutMS := cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = defaultTimeoutMS
	}
	timeoutMS = clampInt(timeoutMS, minTimeoutMS, maxTimeoutMS)
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()

	songs, err := c.fetchCatalog(reqCtx, parsed.String(), cfg.AllowPrivateURL)
	if err != nil || len(songs) == 0 {
		return nil, false
	}
	ttlMinutes := cfg.CacheTTLMinutes
	if ttlMinutes <= 0 {
		ttlMinutes = defaultCacheTTLMinutes
	}
	ttlMinutes = clampInt(ttlMinutes, minCacheTTLMinutes, maxCacheTTLMinutes)
	c.cache.Set(cacheKey, cloneSongs(songs), time.Duration(ttlMinutes)*time.Minute)
	return cloneSongs(songs), true
}

func resolveLocalDir(configured string, defaults []string) string {
	if dir := strings.TrimSpace(configured); dir != "" {
		return dir
	}
	for _, candidate := range defaults {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func stripUTF8BOM(data []byte) []byte {
	return bytes.TrimPrefix(data, utf8BOM)
}

func optionalFileSig(path string) string {
	if stat, err := os.Stat(path); err == nil && !stat.IsDir() {
		return fmt.Sprintf("%d:%d", stat.Size(), stat.ModTime().UnixNano())
	}
	return "absent"
}

func localCatalogFingerprint(dir string) (string, error) {
	infoPath := filepath.Join(dir, "info.csv")
	infoStat, err := os.Stat(infoPath)
	if err != nil || infoStat.IsDir() {
		return "", errEmptyCatalog
	}
	diffPath := filepath.Join(dir, "difficulty.csv")
	diffStat, err := os.Stat(diffPath)
	if err != nil || diffStat.IsDir() {
		return "", errEmptyCatalog
	}
	nickSig := optionalFileSig(filepath.Join(dir, "nicklist.yaml"))
	infoJSONSig := optionalFileSig(filepath.Join(dir, "infolist.json"))
	notesJSONSig := optionalFileSig(filepath.Join(dir, "notesInfo.json"))
	return fmt.Sprintf("i=%d:%d|d=%d:%d|n=%s|il=%s|ni=%s",
		infoStat.Size(), infoStat.ModTime().UnixNano(),
		diffStat.Size(), diffStat.ModTime().UnixNano(),
		nickSig,
		infoJSONSig,
		notesJSONSig,
	), nil
}

func (c *catalogClient) loadLocalCatalog(dir string) ([]Song, error) {
	cleanDir := filepath.Clean(dir)
	if abs, err := filepath.Abs(cleanDir); err == nil {
		cleanDir = abs
	}
	fingerprint, err := localCatalogFingerprint(cleanDir)
	if err != nil {
		return nil, err
	}
	c.localMu.Lock()
	if entry, ok := c.localCache[cleanDir]; ok && entry.fingerprint == fingerprint && len(entry.songs) > 0 {
		songs := cloneSongs(entry.songs)
		c.localMu.Unlock()
		return songs, nil
	}
	c.localMu.Unlock()

	songs, err := parseLocalCatalogDir(cleanDir)
	if err != nil || len(songs) == 0 {
		return nil, errEmptyCatalog
	}
	c.localMu.Lock()
	if c.localCache == nil {
		c.localCache = map[string]localCatalogEntry{}
	}
	if _, exists := c.localCache[cleanDir]; !exists && len(c.localCache) >= defaultLocalCacheEntries {
		clear(c.localCache)
	}
	c.localCache[cleanDir] = localCatalogEntry{
		fingerprint: fingerprint,
		songs:       cloneSongs(songs),
	}
	c.localMu.Unlock()
	return cloneSongs(songs), nil
}

func parseLocalCatalogDir(dir string) ([]Song, error) {
	infoBytes, err := os.ReadFile(filepath.Join(dir, "info.csv"))
	if err != nil {
		return nil, err
	}
	diffBytes, err := os.ReadFile(filepath.Join(dir, "difficulty.csv"))
	if err != nil {
		return nil, err
	}
	infoMap, order, err := parseInfoCSV(infoBytes)
	if err != nil {
		return nil, err
	}
	diffMap, err := parseDifficultyCSV(diffBytes)
	if err != nil {
		return nil, err
	}
	var nickMap map[string][]string
	if nickBytes, nickErr := os.ReadFile(filepath.Join(dir, "nicklist.yaml")); nickErr == nil {
		nickMap = parseNicklistYAML(nickBytes)
	}
	var infoJSONMap map[string]localSongExtra
	if infoJSONBytes, infoJSONErr := os.ReadFile(filepath.Join(dir, "infolist.json")); infoJSONErr == nil {
		infoJSONMap = parseInfoListJSON(infoJSONBytes)
	}
	var notesJSONMap map[string]map[string]int
	if notesJSONBytes, notesJSONErr := os.ReadFile(filepath.Join(dir, "notesInfo.json")); notesJSONErr == nil {
		notesJSONMap = parseNotesInfoJSON(notesJSONBytes)
	}
	songs := make([]Song, 0, len(order))
	for _, id := range order {
		info := infoMap[id]
		constants := diffMap[id]
		if len(constants) == 0 {
			continue
		}
		songNotes := notesJSONMap[id]
		charts := make(map[string]Chart, len(constants))
		for _, diff := range difficultyOrder {
			constant, ok := constants[diff]
			if !ok {
				continue
			}
			charts[diff] = Chart{
				Constant: constant,
				Notes:    songNotes[diff],
				Charter:  info.charters[diff],
			}
		}
		if len(charts) == 0 {
			continue
		}
		extra := infoJSONMap[id]
		aliases := mergeAliases(nickMap[strings.ToLower(info.title)], nickMap[strings.ToLower(id)])
		songs = append(songs, Song{
			ID:          id,
			Title:       info.title,
			Composer:    info.composer,
			Illustrator: info.illustrator,
			Chapter:     extra.chapter,
			BPM:         extra.bpm,
			Aliases:     aliases,
			Charts:      charts,
		})
	}
	if len(songs) == 0 {
		return nil, errEmptyCatalog
	}
	return songs, nil
}

type localSongExtra struct {
	bpm     string
	chapter string
}

func cleanPlaceholderDash(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "--" {
		return ""
	}
	return trimmed
}

func parseInfoListJSON(data []byte) map[string]localSongExtra {
	var raw map[string]struct {
		BPM     string `json:"bpm"`
		Chapter string `json:"chapter"`
	}
	if err := json.Unmarshal(stripUTF8BOM(data), &raw); err != nil {
		return nil
	}
	out := make(map[string]localSongExtra, len(raw))
	for id, item := range raw {
		key := strings.TrimSpace(id)
		if key == "" {
			continue
		}
		out[key] = localSongExtra{
			bpm:     cleanPlaceholderDash(item.BPM),
			chapter: cleanPlaceholderDash(item.Chapter),
		}
	}
	return out
}

func parseNotesInfoJSON(data []byte) map[string]map[string]int {
	var raw map[string]map[string]json.RawMessage
	if err := json.Unmarshal(stripUTF8BOM(data), &raw); err != nil {
		return nil
	}
	out := make(map[string]map[string]int, len(raw))
	for id, diffs := range raw {
		key := strings.TrimSpace(id)
		if key == "" || len(diffs) == 0 {
			continue
		}
		parsedDiffs := make(map[string]int, len(diffs))
		for rawDiff, payload := range diffs {
			diff := strings.ToUpper(strings.TrimSpace(rawDiff))
			if !isValidDifficulty(diff) {
				continue
			}
			if total := parseChartNotesCount(payload); total > 0 {
				parsedDiffs[diff] = total
			}
		}
		if len(parsedDiffs) > 0 {
			out[key] = parsedDiffs
		}
	}
	return out
}

// parseChartNotesCount extracts total note count from a notesInfo.json chart
// entry, supporting integer values, {"t": [tap, drag, hold, flick]} arrays, or
// explicit tap/drag/hold/flick object fields.
func parseChartNotesCount(raw json.RawMessage) int {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0
	}
	var count int
	if err := json.Unmarshal(trimmed, &count); err == nil {
		if count > 0 {
			return count
		}
		return 0
	}
	var obj struct {
		T     []int `json:"t"`
		Tap   int   `json:"tap"`
		Drag  int   `json:"drag"`
		Hold  int   `json:"hold"`
		Flick int   `json:"flick"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return 0
	}
	if len(obj.T) > 0 {
		total := 0
		for _, n := range obj.T {
			if n > 0 {
				total += n
			}
		}
		return total
	}
	total := 0
	for _, n := range []int{obj.Tap, obj.Drag, obj.Hold, obj.Flick} {
		if n > 0 {
			total += n
		}
	}
	return total
}

type csvSongInfo struct {
	id          string
	title       string
	composer    string
	illustrator string
	charters    map[string]string
}

func csvHeaderIndex(header []string) map[string]int {
	index := make(map[string]int, len(header))
	for i, cell := range header {
		key := strings.ToLower(strings.TrimSpace(cell))
		if key != "" {
			if _, exists := index[key]; !exists {
				index[key] = i
			}
		}
	}
	return index
}

func csvField(row []string, index map[string]int, key string) string {
	pos, ok := index[key]
	if !ok || pos < 0 || pos >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[pos])
}

func parseInfoCSV(data []byte) (map[string]csvSongInfo, []string, error) {
	reader := csv.NewReader(bytes.NewReader(stripUTF8BOM(data)))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil || len(rows) < 2 {
		return nil, nil, errEmptyCatalog
	}
	header := csvHeaderIndex(rows[0])
	if _, ok := header["id"]; !ok {
		return nil, nil, errEmptyCatalog
	}
	infoMap := make(map[string]csvSongInfo, len(rows)-1)
	order := make([]string, 0, len(rows)-1)
	for _, row := range rows[1:] {
		id := csvField(row, header, "id")
		title := csvField(row, header, "song")
		if id == "" || title == "" {
			continue
		}
		charters := make(map[string]string, len(difficultyOrder))
		for _, diff := range difficultyOrder {
			if charter := csvField(row, header, strings.ToLower(diff)); charter != "" {
				charters[diff] = charter
			}
		}
		if _, exists := infoMap[id]; !exists {
			order = append(order, id)
		}
		infoMap[id] = csvSongInfo{
			id:          id,
			title:       title,
			composer:    csvField(row, header, "composer"),
			illustrator: csvField(row, header, "illustrator"),
			charters:    charters,
		}
	}
	if len(infoMap) == 0 {
		return nil, nil, errEmptyCatalog
	}
	return infoMap, order, nil
}

func parseDifficultyCSV(data []byte) (map[string]map[string]float64, error) {
	reader := csv.NewReader(bytes.NewReader(stripUTF8BOM(data)))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil || len(rows) < 2 {
		return nil, errEmptyCatalog
	}
	header := csvHeaderIndex(rows[0])
	if _, ok := header["id"]; !ok {
		return nil, errEmptyCatalog
	}
	result := make(map[string]map[string]float64, len(rows)-1)
	for _, row := range rows[1:] {
		id := csvField(row, header, "id")
		if id == "" {
			continue
		}
		constants := make(map[string]float64, len(difficultyOrder))
		for _, diff := range difficultyOrder {
			raw := csvField(row, header, strings.ToLower(diff))
			if raw == "" {
				continue
			}
			val, parseErr := strconv.ParseFloat(raw, 64)
			if parseErr != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 || val > maxChartConstant {
				continue
			}
			constants[diff] = val
		}
		if len(constants) > 0 {
			result[id] = constants
		}
	}
	if len(result) == 0 {
		return nil, errEmptyCatalog
	}
	return result, nil
}

// parseNicklistYAML parses a simple mapping of "song title:\n  - alias" using
// only the standard library, tolerating UTF-8 BOM, blank lines, comments and
// single/double quoted scalars. Returned keys are lowercased for merging.
func parseNicklistYAML(data []byte) map[string][]string {
	text := string(stripUTF8BOM(data))
	lines := strings.Split(text, "\n")
	out := map[string][]string{}
	currentKey := ""
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		cleaned := stripYAMLComment(line)
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if !indented {
			if strings.HasSuffix(trimmed, ":") {
				key := unquoteYAMLScalar(strings.TrimSpace(strings.TrimSuffix(trimmed, ":")))
				currentKey = strings.ToLower(strings.TrimSpace(key))
				continue
			}
			currentKey = ""
			continue
		}
		if currentKey == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "-") && (len(trimmed) == 1 || trimmed[1] == ' ' || trimmed[1] == '\t') {
			val := unquoteYAMLScalar(strings.TrimSpace(trimmed[1:]))
			val = strings.TrimSpace(val)
			if val != "" {
				out[currentKey] = append(out[currentKey], val)
			}
		}
	}
	return out
}

func stripYAMLComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if quote == '"' && ch == '\\' {
				escaped = true
				continue
			}
			if quote == '\'' && ch == '\'' && i+1 < len(line) && line[i+1] == '\'' {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

func unquoteYAMLScalar(raw string) string {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if unquoted, err := strconv.Unquote(raw); err == nil {
			return unquoted
		}
		return raw[1 : len(raw)-1]
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'")
	}
	return raw
}

func mergeAliases(lists ...[]string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, list := range lists {
		for _, raw := range list {
			alias := strings.TrimSpace(raw)
			if alias == "" {
				continue
			}
			lower := strings.ToLower(alias)
			if _, exists := seen[lower]; exists {
				continue
			}
			seen[lower] = struct{}{}
			out = append(out, alias)
		}
	}
	return out
}

// LoadCoverDataURI resolves a song illustration from the local illustration
// directory (strictly guarded against path traversal) and falls back to
// song.CoverURL or cfg.IllustrationURLTemplate with SSRF protection. All misses
// and failures silently return "".
func (c *catalogClient) LoadCoverDataURI(ctx context.Context, cfg Config, song Song) string {
	if c == nil {
		return ""
	}
	if dir := resolveLocalDir(cfg.IllustrationDir, defaultIllustrationDirs); dir != "" {
		if uri := c.loadLocalCoverDataURI(dir, song.ID); uri != "" {
			return uri
		}
	}
	if raw := strings.TrimSpace(song.CoverURL); raw != "" {
		if uri := c.fetchRemoteCoverDataURI(ctx, cfg, raw); uri != "" {
			return uri
		}
	}
	if tmpl := strings.TrimSpace(cfg.IllustrationURLTemplate); tmpl != "" {
		songID := strings.TrimSpace(song.ID)
		if songID != "" && strings.Contains(tmpl, "{id}") {
			endpoint := strings.ReplaceAll(tmpl, "{id}", url.PathEscape(songID))
			if uri := c.fetchRemoteCoverDataURI(ctx, cfg, endpoint); uri != "" {
				return uri
			}
		}
	}
	return ""
}

// LoadLocalCoverDataURI resolves only local illustration files (never remote):
// it probes the configured directory and the default directories in order,
// preferring hi-res ill/ entries and falling back to illLow/ per song. All
// misses silently return "".
func (c *catalogClient) LoadLocalCoverDataURI(cfg Config, rawSongID string) string {
	if c == nil {
		return ""
	}
	dirs := make([]string, 0, 1+len(defaultIllustrationDirs))
	if configured := strings.TrimSpace(cfg.IllustrationDir); configured != "" {
		dirs = append(dirs, configured)
	}
	dirs = append(dirs, defaultIllustrationDirs...)
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		key := filepath.Clean(dir)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		if uri := c.loadLocalCoverDataURI(dir, rawSongID); uri != "" {
			return uri
		}
	}
	return ""
}

// LoadLowResCoverDataURI resolves a compact local illustration for the B30
// grid: it probes the low-resolution illustration directories first (illLow)
// and only then the configured directory and hi-res ill directories, so a
// 30-cover card never inlines thirty full-size originals. Remote fetch is
// intentionally not used here. All misses silently return "".
func (c *catalogClient) LoadLowResCoverDataURI(cfg Config, rawSongID string) string {
	if c == nil {
		return ""
	}
	dirs := make([]string, 0, 2+len(defaultIllustrationDirs)+1)
	dirs = append(dirs, defaultLowResIllustrationDirs...)
	if configured := strings.TrimSpace(cfg.IllustrationDir); configured != "" {
		dirs = append(dirs, configured)
	}
	dirs = append(dirs, defaultIllustrationDirs...)
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		key := filepath.Clean(dir)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		if uri := c.loadLocalCoverDataURI(dir, rawSongID); uri != "" {
			return uri
		}
	}
	return ""
}

func hasTraversalRisk(raw string) bool {
	if raw == "" || raw == "." || raw == ".." {
		return true
	}
	if strings.Contains(raw, "..") || strings.ContainsAny(raw, "/\\\x00") {
		return true
	}
	return filepath.IsAbs(raw) || filepath.VolumeName(raw) != ""
}

func isAllowedCoverExt(ext string) bool {
	return slices.Contains(coverExtensions, strings.ToLower(ext))
}

func normalizeCoverStems(songID string) []string {
	lower := strings.ToLower(songID)
	var stems []string
	seen := map[string]struct{}{songID: {}}
	add := func(s string) {
		if s == "" || hasTraversalRisk(s) {
			return
		}
		if _, exists := seen[s]; exists {
			return
		}
		seen[s] = struct{}{}
		stems = append(stems, s)
	}
	add(lower)
	add(strings.ReplaceAll(songID, " ", "_"))
	add(strings.ReplaceAll(lower, " ", "_"))
	var b strings.Builder
	b.Grow(len(lower))
	lastUnderscore := false
	for _, r := range lower {
		switch {
		case r == ' ' || r == '_' || r == '-':
			if !lastUnderscore && b.Len() > 0 {
				b.WriteByte('_')
				lastUnderscore = true
			}
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.':
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if r > 127 {
				b.WriteRune(r)
				lastUnderscore = false
			}
		}
	}
	add(strings.Trim(b.String(), "_."))
	return stems
}

func (c *catalogClient) loadLocalCoverDataURI(dir, rawSongID string) string {
	songID := strings.TrimSpace(rawSongID)
	if hasTraversalRisk(songID) {
		return ""
	}
	absBase, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return ""
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		realBase = absBase
	}
	baseInfo, err := os.Stat(realBase)
	if err != nil || !baseInfo.IsDir() {
		return ""
	}
	stems := make([]string, 0, 5)
	stems = append(stems, songID)
	stems = append(stems, normalizeCoverStems(songID)...)
	for _, stem := range stems {
		for _, ext := range coverExtensions {
			if uri := c.readSafeCoverFile(realBase, stem+ext); uri != "" {
				return uri
			}
		}
	}
	return ""
}

func (c *catalogClient) readSafeCoverFile(realBase, fileName string) string {
	if hasTraversalRisk(fileName) || filepath.Base(fileName) != fileName || !isAllowedCoverExt(filepath.Ext(fileName)) {
		return ""
	}
	candidate := filepath.Clean(filepath.Join(realBase, fileName))
	if !isDirectChildPath(realBase, candidate) {
		return ""
	}
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxLocalCoverBytes {
		return ""
	}
	realCand, err := filepath.EvalSymlinks(candidate)
	if err != nil || !isDirectChildPath(realBase, realCand) {
		return ""
	}
	cacheKey := fmt.Sprintf("local:%s|%d|%d", realCand, info.Size(), info.ModTime().UnixNano())
	if cached, ok := c.coverCache.Get(cacheKey); ok && cached != "" {
		return cached
	}
	file, err := os.Open(realCand)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxLocalCoverBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxLocalCoverBytes {
		return ""
	}
	uri := encodeCoverDataURI(data)
	if uri == "" {
		return ""
	}
	c.coverCache.Set(cacheKey, uri, 0)
	return uri
}

func isDirectChildPath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return filepath.Dir(rel) == "."
}

func (c *catalogClient) fetchRemoteCoverDataURI(ctx context.Context, cfg Config, rawURL string) string {
	parsed, err := validateDataURL(rawURL)
	if err != nil {
		return ""
	}
	cacheKey := "remote:" + parsed.String() + "|private=" + strconv.FormatBool(cfg.AllowPrivateURL)
	if cached, ok := c.coverCache.Get(cacheKey); ok && cached != "" {
		return cached
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeoutMS := cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = defaultTimeoutMS
	}
	timeoutMS = clampInt(timeoutMS, minTimeoutMS, maxTimeoutMS)
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp")
	req.Header.Set("User-Agent", catalogUserAgent)

	resp, err := c.clientFor(cfg.AllowPrivateURL).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxCoverBytes {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxCoverBytes {
		return ""
	}
	uri := encodeCoverDataURI(data)
	if uri == "" {
		return ""
	}
	ttlMinutes := cfg.CacheTTLMinutes
	if ttlMinutes <= 0 {
		ttlMinutes = defaultCacheTTLMinutes
	}
	ttlMinutes = clampInt(ttlMinutes, minCacheTTLMinutes, maxCacheTTLMinutes)
	c.coverCache.Set(cacheKey, uri, time.Duration(ttlMinutes)*time.Minute)
	return uri
}

func detectCoverMIME(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	detected := http.DetectContentType(data)
	switch detected {
	case "image/png", "image/jpeg", "image/webp":
		return detected
	default:
		return ""
	}
}

func encodeCoverDataURI(data []byte) string {
	mime := detectCoverMIME(data)
	if mime == "" {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func (c *catalogClient) fetchCatalog(ctx context.Context, endpoint string, allowPrivate bool) ([]Song, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", catalogUserAgent)

	resp, err := c.clientFor(allowPrivate).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: %d", errCatalogStatus, resp.StatusCode)
	}
	if resp.ContentLength > maxCatalogBytes {
		return nil, errCatalogLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCatalogBytes {
		return nil, errCatalogLarge
	}
	return parseCatalogJSON(data)
}

func parseCatalogJSON(data []byte) ([]Song, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errInvalidJSON
	}
	var rawSongs []Song
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawSongs); err != nil {
			return nil, errInvalidJSON
		}
	case '{':
		var envelope struct {
			Songs []Song `json:"songs"`
		}
		if err := json.Unmarshal(trimmed, &envelope); err != nil {
			return nil, errInvalidJSON
		}
		rawSongs = envelope.Songs
	default:
		return nil, errInvalidJSON
	}
	songs := make([]Song, 0, len(rawSongs))
	for _, raw := range rawSongs {
		if song, ok := normalizeSong(raw); ok {
			songs = append(songs, song)
		}
	}
	if len(songs) == 0 {
		return nil, errEmptyCatalog
	}
	return songs, nil
}

func normalizeSong(raw Song) (Song, bool) {
	title := strings.TrimSpace(raw.Title)
	if title == "" {
		return Song{}, false
	}
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		id = title
	}
	charts := make(map[string]Chart, len(raw.Charts))
	for diffKey, ch := range raw.Charts {
		diff := strings.ToUpper(strings.TrimSpace(diffKey))
		if !isValidDifficulty(diff) {
			continue
		}
		if math.IsNaN(ch.Constant) || math.IsInf(ch.Constant, 0) ||
			ch.Constant < minChartConstant || ch.Constant > maxChartConstant {
			continue
		}
		if ch.Notes < 0 {
			continue
		}
		charts[diff] = Chart{
			Constant: ch.Constant,
			Notes:    ch.Notes,
			Charter:  strings.TrimSpace(ch.Charter),
		}
	}
	if len(charts) == 0 {
		return Song{}, false
	}
	var aliases []string
	seen := make(map[string]struct{}, len(raw.Aliases))
	for _, rawAlias := range raw.Aliases {
		alias := strings.TrimSpace(rawAlias)
		if alias == "" {
			continue
		}
		lower := strings.ToLower(alias)
		if _, exists := seen[lower]; exists {
			continue
		}
		seen[lower] = struct{}{}
		aliases = append(aliases, alias)
	}
	return Song{
		ID:          id,
		Title:       title,
		Composer:    strings.TrimSpace(raw.Composer),
		Illustrator: strings.TrimSpace(raw.Illustrator),
		Chapter:     strings.TrimSpace(raw.Chapter),
		BPM:         strings.TrimSpace(raw.BPM),
		CoverURL:    strings.TrimSpace(raw.CoverURL),
		Aliases:     aliases,
		Charts:      charts,
	}, true
}

func isValidDifficulty(diff string) bool {
	return difficultyRank(diff) >= 0
}

func difficultyRank(diff string) int {
	return slices.Index(difficultyOrder, diff)
}

func cloneSong(s Song) Song {
	cloned := s
	if len(s.Aliases) > 0 {
		cloned.Aliases = append([]string(nil), s.Aliases...)
	}
	if len(s.Charts) > 0 {
		cloned.Charts = make(map[string]Chart, len(s.Charts))
		for k, v := range s.Charts {
			cloned.Charts[k] = v
		}
	}
	return cloned
}

func cloneSongs(songs []Song) []Song {
	if len(songs) == 0 {
		return nil
	}
	out := make([]Song, len(songs))
	for i, s := range songs {
		out[i] = cloneSong(s)
	}
	return out
}

func parseConstantRange(raw string) (constantRange, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return constantRange{}, errInvalidRange
	}
	if strings.Contains(text, "-") {
		parts := strings.Split(text, "-")
		if len(parts) != 2 {
			return constantRange{}, errInvalidRange
		}
		lo, err := parseBoundedConstant(parts[0])
		if err != nil {
			return constantRange{}, errInvalidRange
		}
		hi, err := parseBoundedConstant(parts[1])
		if err != nil {
			return constantRange{}, errInvalidRange
		}
		if lo > hi+floatTolerance {
			return constantRange{}, errInvalidRange
		}
		return constantRange{Min: lo, Max: hi, Exact: math.Abs(hi-lo) <= floatTolerance}, nil
	}
	value, err := parseBoundedConstant(text)
	if err != nil {
		return constantRange{}, errInvalidRange
	}
	return constantRange{Min: value, Max: value, Exact: true}, nil
}

func parseBoundedConstant(raw string) (float64, error) {
	token := strings.TrimSpace(raw)
	if token == "" {
		return 0, errInvalidRange
	}
	value, err := strconv.ParseFloat(token, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errInvalidRange
	}
	if value < minChartConstant-floatTolerance || value > maxChartConstant+floatTolerance {
		return 0, errInvalidRange
	}
	return value, nil
}

func findSongs(songs []Song, query string) []Song {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" || len(songs) == 0 {
		return nil
	}
	type rankedSong struct {
		song Song
		rank int
	}
	var ranked []rankedSong
	for _, song := range songs {
		rank := matchSongRank(song, needle)
		if rank < 0 {
			continue
		}
		ranked = append(ranked, rankedSong{song: song, rank: rank})
	}
	slices.SortFunc(ranked, func(a, b rankedSong) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		if cmp := strings.Compare(strings.ToLower(a.song.Title), strings.ToLower(b.song.Title)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.song.ID, b.song.ID)
	})
	out := make([]Song, len(ranked))
	for i, item := range ranked {
		out[i] = cloneSong(item.song)
	}
	return out
}

func matchSongRank(song Song, needle string) int {
	candidates := make([]string, 0, 2+len(song.Aliases))
	candidates = append(candidates, strings.ToLower(song.ID), strings.ToLower(song.Title))
	for _, alias := range song.Aliases {
		candidates = append(candidates, strings.ToLower(alias))
	}
	best := -1
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		var rank int
		switch {
		case candidate == needle:
			rank = 0
		case strings.HasPrefix(candidate, needle):
			rank = 1
		case strings.Contains(candidate, needle):
			rank = 2
		default:
			continue
		}
		if best < 0 || rank < best {
			best = rank
		}
		if best == 0 {
			return 0
		}
	}
	return best
}

func filterChartsByConstant(songs []Song, r constantRange, limit int) (matches []chartMatch, remaining int) {
	if limit <= 0 {
		limit = defaultMaxTableResults
	}
	var all []chartMatch
	for _, song := range songs {
		for _, diff := range difficultyOrder {
			chart, ok := song.Charts[diff]
			if !ok {
				continue
			}
			if !r.matches(chart.Constant) {
				continue
			}
			all = append(all, chartMatch{
				Song:       song,
				Difficulty: diff,
				Chart:      chart,
			})
		}
	}
	slices.SortFunc(all, func(a, b chartMatch) int {
		if math.Abs(a.Chart.Constant-b.Chart.Constant) > floatTolerance {
			if a.Chart.Constant > b.Chart.Constant {
				return -1
			}
			return 1
		}
		if cmp := strings.Compare(strings.ToLower(a.Song.Title), strings.ToLower(b.Song.Title)); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Song.Title, b.Song.Title); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Song.ID, b.Song.ID); cmp != 0 {
			return cmp
		}
		return difficultyRank(b.Difficulty) - difficultyRank(a.Difficulty)
	})
	if len(all) > limit {
		remaining = len(all) - limit
		all = all[:limit]
	}
	matches = make([]chartMatch, len(all))
	for i, item := range all {
		item.Song = cloneSong(item.Song)
		matches[i] = item
	}
	return matches, remaining
}

func pickRandomChart(songs []Song, r *constantRange, difficulty string, rng func(int) int) (chartMatch, bool) {
	diffFilter := strings.ToUpper(strings.TrimSpace(difficulty))
	if diffFilter != "" && !isValidDifficulty(diffFilter) {
		return chartMatch{}, false
	}
	var candidates []chartMatch
	for _, song := range songs {
		for _, diff := range difficultyOrder {
			if diffFilter != "" && diff != diffFilter {
				continue
			}
			chart, ok := song.Charts[diff]
			if !ok {
				continue
			}
			if r != nil && !r.matches(chart.Constant) {
				continue
			}
			candidates = append(candidates, chartMatch{
				Song:       song,
				Difficulty: diff,
				Chart:      chart,
			})
		}
	}
	if len(candidates) == 0 {
		return chartMatch{}, false
	}
	chosen := candidates[pickIndex(len(candidates), rng)]
	chosen.Song = cloneSong(chosen.Song)
	return chosen, true
}

func pickRandomTip(rng func(int) int) string {
	return builtinTips[pickIndex(len(builtinTips), rng)]
}

func pickIndex(n int, rng func(int) int) int {
	if n <= 1 {
		return 0
	}
	var idx int
	if rng != nil {
		idx = rng(n)
	} else {
		idx = rand.Intn(n)
	}
	idx %= n
	if idx < 0 {
		idx += n
	}
	return idx
}
