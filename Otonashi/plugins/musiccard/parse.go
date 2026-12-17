package musiccard

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PlatformNetEase = "netease"
	PlatformQQ      = "qq"
)

const maxCardPayloadBytes = 1 << 20

var (
	schemePattern    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	musicTextPattern = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z._/@-])((?:https?://)?(?:music\.163\.com|y\.music\.163\.com|163cn\.tv|y\.qq\.com|c6\.y\.qq\.com)/[^\s<>"'，。！？；：、）】》]*)`)
	neteaseIDPattern = regexp.MustCompile(`^[0-9]{1,20}$`)
	neteasePathID    = regexp.MustCompile(`(?i)/song/([0-9]{1,20})`)
	qqMidPattern     = regexp.MustCompile(`^[A-Za-z0-9]{6,32}$`)
	qqPathMidPattern = regexp.MustCompile(`(?i)/(?:songDetail|song)/([A-Za-z0-9]{6,32})(?:\.html)?(?:/|$)`)
	shortCodePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// songRef is one music target extracted from a text message or QQ share card.
// URL is always a normalized https URL on an allowlisted official music host.
// Card* fields are untrusted fallbacks that are only used if upstream metadata
// is unavailable; they are sanitized before rendering.
type songRef struct {
	Platform    string
	ID          string // NetEase numeric song id or QQ numeric songid
	Mid         string // QQ Music songmid
	URL         string
	Short       bool
	CardTitle   string
	CardArtist  string
	CardAlbum   string
	CardCover   string
	CardJumpURL string
}

func (r songRef) key() string {
	switch r.Platform {
	case PlatformNetEase:
		if r.ID != "" {
			return PlatformNetEase + ":" + r.ID
		}
		return PlatformNetEase + ":url:" + strings.ToLower(r.URL)
	case PlatformQQ:
		if r.Mid != "" {
			return PlatformQQ + ":mid:" + strings.ToLower(r.Mid)
		}
		if r.ID != "" {
			return PlatformQQ + ":id:" + r.ID
		}
		return PlatformQQ + ":url:" + strings.ToLower(r.URL)
	default:
		return r.Platform + ":" + strings.ToLower(r.URL)
	}
}

func (r songRef) hasTrackID() bool { return r.ID != "" || r.Mid != "" }

func platformSourceDomain(platform string) string {
	switch platform {
	case PlatformNetEase:
		return "music.163.com"
	case PlatformQQ:
		return "y.qq.com"
	default:
		return ""
	}
}

func platformLabel(platform string) string {
	switch platform {
	case PlatformNetEase:
		return "网易云音乐"
	case PlatformQQ:
		return "QQ音乐"
	default:
		return "音乐"
	}
}

func platformBadge(platform string) string {
	switch platform {
	case PlatformNetEase:
		return "NETEASE · 网易云音乐"
	case PlatformQQ:
		return "QQ MUSIC · QQ音乐"
	default:
		return "MUSIC"
	}
}

func parseMusicRefsFromSegments(segments []sdk.Segment) []songRef {
	var refs []songRef
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			text, _ := segment.Data["text"].(string)
			refs = appendUniqueSongRefs(refs, parseTextMusicRefs(text))
		case "json":
			refs = appendUniqueSongRefs(refs, parseMusicCardRefs(segment.Data))
		}
	}
	return refs
}

func parseMusicRefsFromJSONSegments(segments []sdk.Segment) []songRef {
	var refs []songRef
	for _, segment := range segments {
		if strings.EqualFold(strings.TrimSpace(segment.Type), "json") {
			refs = appendUniqueSongRefs(refs, parseMusicCardRefs(segment.Data))
		}
	}
	return refs
}

func appendUniqueSongRefs(existing, additions []songRef) []songRef {
	for _, addition := range additions {
		key := addition.key()
		found := -1
		for index := range existing {
			if existing[index].key() == key {
				found = index
				break
			}
		}
		if found < 0 {
			existing = append(existing, addition)
			continue
		}
		mergeCardFallback(&existing[found], addition)
	}
	return existing
}

func mergeCardFallback(target *songRef, source songRef) {
	if target == nil {
		return
	}
	if target.CardTitle == "" {
		target.CardTitle = source.CardTitle
	}
	if target.CardArtist == "" {
		target.CardArtist = source.CardArtist
	}
	if target.CardAlbum == "" {
		target.CardAlbum = source.CardAlbum
	}
	if target.CardCover == "" {
		target.CardCover = source.CardCover
	}
	if target.CardJumpURL == "" {
		target.CardJumpURL = source.CardJumpURL
	}
	if !target.hasTrackID() && source.hasTrackID() {
		target.ID = source.ID
		target.Mid = source.Mid
		target.URL = source.URL
		target.Short = source.Short
	}
}

func parseTextMusicRefs(text string) []songRef {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	text = strings.ReplaceAll(text, `\/`, "/")
	text = html.UnescapeString(text)
	var refs []songRef
	for _, match := range musicTextPattern.FindAllStringSubmatch(text, -1) {
		if len(match) < 2 {
			continue
		}
		if ref, ok := parseMusicRefFromURL(match[1]); ok {
			refs = appendUniqueSongRefs(refs, []songRef{ref})
		}
	}
	return refs
}

func trimURLToken(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(raw)
	raw = strings.TrimSpace(raw)
	return strings.TrimRight(raw, `.,;:!?)]}"'，。！？；：、）】》`)
}

func parsePossibleURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	} else if !schemePattern.MatchString(raw) {
		raw = "https://" + raw
	}
	return url.Parse(raw)
}

func parseMusicRefFromURL(raw string) (songRef, bool) {
	cleaned := trimURLToken(raw)
	if cleaned == "" || len(cleaned) > 4096 || strings.ContainsAny(cleaned, " \t\r\n\x00") {
		return songRef{}, false
	}
	parsed, err := parsePossibleURL(cleaned)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.Port() != "" {
		return songRef{}, false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return songRef{}, false
	}
	host := normalizeHost(parsed.Hostname())
	fragment := parsed.Fragment
	switch host {
	case "163cn.tv":
		code := strings.Trim(strings.TrimSpace(parsed.Path), "/")
		if !shortCodePattern.MatchString(code) || strings.Contains(code, "/") {
			return songRef{}, false
		}
		normalized := *parsed
		normalized.Scheme = "https"
		normalized.Host = "163cn.tv"
		normalized.Path = "/" + code
		normalized.RawPath = ""
		normalized.RawQuery = ""
		normalized.Fragment = ""
		normalized.RawFragment = ""
		return songRef{Platform: PlatformNetEase, URL: normalized.String(), Short: true}, true
	case "music.163.com", "y.music.163.com":
		id := extractNeteaseSongID(parsed, fragment)
		if id == "" {
			return songRef{}, false
		}
		return songRef{Platform: PlatformNetEase, ID: id, URL: canonicalNeteaseURL(id)}, true
	case "c6.y.qq.com":
		mid := extractQQMid(parsed)
		songID := extractQQSongID(parsed)
		if mid != "" || songID != "" {
			return songRef{Platform: PlatformQQ, Mid: mid, ID: songID, URL: canonicalQQURL(mid, songID)}, true
		}
		normalized := *parsed
		normalized.Scheme = "https"
		normalized.Host = "c6.y.qq.com"
		normalized.Fragment = ""
		normalized.RawFragment = ""
		if strings.TrimSpace(normalized.RawQuery) == "" && !strings.EqualFold(strings.TrimRight(normalized.Path, "/"), "/base/fcgi-bin/u") {
			return songRef{}, false
		}
		return songRef{Platform: PlatformQQ, URL: normalized.String(), Short: true}, true
	case "y.qq.com":
		mid := extractQQMid(parsed)
		songID := extractQQSongID(parsed)
		if mid == "" && songID == "" {
			return songRef{}, false
		}
		return songRef{Platform: PlatformQQ, Mid: mid, ID: songID, URL: canonicalQQURL(mid, songID)}, true
	default:
		return songRef{}, false
	}
}

func extractNeteaseSongID(parsed *url.URL, fragment string) string {
	location := strings.ToLower(parsed.Path + " " + fragment)
	if !strings.Contains(location, "song") {
		return ""
	}
	if value := strings.TrimSpace(parsed.Query().Get("id")); neteaseIDPattern.MatchString(value) {
		return value
	}
	if match := neteasePathID.FindStringSubmatch(parsed.Path); len(match) == 2 {
		return match[1]
	}
	if index := strings.Index(fragment, "?"); index >= 0 {
		if values, err := url.ParseQuery(fragment[index+1:]); err == nil {
			if value := strings.TrimSpace(values.Get("id")); neteaseIDPattern.MatchString(value) {
				return value
			}
		}
	}
	return ""
}

func extractQQMid(parsed *url.URL) string {
	if match := qqPathMidPattern.FindStringSubmatch(parsed.Path); len(match) == 2 {
		if qqMidPattern.MatchString(match[1]) {
			return match[1]
		}
	}
	for _, key := range []string{"songmid", "songMid", "mid", "song_mid"} {
		if value := strings.TrimSpace(parsed.Query().Get(key)); qqMidPattern.MatchString(value) {
			return value
		}
	}
	return ""
}

func extractQQSongID(parsed *url.URL) string {
	for _, key := range []string{"songid", "songId", "song_id", "id"} {
		value := strings.TrimSpace(parsed.Query().Get(key))
		if neteaseIDPattern.MatchString(value) {
			lowerPath := strings.ToLower(parsed.Path)
			if key == "id" && !strings.Contains(lowerPath, "song") {
				continue
			}
			return value
		}
	}
	return ""
}

func canonicalNeteaseURL(id string) string {
	return "https://music.163.com/song?id=" + id
}

func canonicalQQURL(mid, songID string) string {
	if mid != "" {
		return "https://y.qq.com/n/ryqq/songDetail/" + mid
	}
	if songID != "" {
		return "https://y.qq.com/n/ryqq/songDetail?songid=" + songID
	}
	return ""
}

func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
}

func isAllowedMusicPageHost(host string) bool {
	switch normalizeHost(host) {
	case "music.163.com", "y.music.163.com", "163cn.tv", "y.qq.com", "c6.y.qq.com":
		return true
	default:
		return false
	}
}

func isAllowedImageHost(host string) bool {
	switch normalizeHost(host) {
	case "p1.music.126.net", "p2.music.126.net", "p3.music.126.net", "p4.music.126.net", "y.gtimg.cn":
		return true
	default:
		return false
	}
}

// normalizeImageURL constrains card/API cover URLs to the official image CDNs,
// upgrades http to https, and drops query/fragment so the full-size image is
// fetched instead of a thumbnail variant.
func normalizeImageURL(raw string) (string, bool) {
	cleaned := trimURLToken(raw)
	if cleaned == "" || len(cleaned) > 4096 || strings.ContainsAny(cleaned, " \t\r\n\x00") {
		return "", false
	}
	parsed, err := parsePossibleURL(cleaned)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil || parsed.Port() != "" {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	host := normalizeHost(parsed.Hostname())
	if !isAllowedImageHost(host) || strings.Trim(parsed.Path, "/") == "" {
		return "", false
	}
	normalized := *parsed
	normalized.Scheme = "https"
	normalized.Host = host
	normalized.RawQuery = ""
	normalized.ForceQuery = false
	normalized.Fragment = ""
	normalized.RawFragment = ""
	return normalized.String(), true
}

func parseMusicCardRefs(data map[string]any) []songRef {
	if len(data) == 0 {
		return nil
	}
	roots := make([]map[string]any, 0, 3)
	for _, key := range []string{"data", "content", "json"} {
		raw, ok := data[key]
		if !ok {
			continue
		}
		if root := decodeCardObject(raw); root != nil {
			roots = append(roots, root)
		}
	}
	if _, ok := data["meta"]; ok {
		roots = append(roots, data)
	}
	var refs []songRef
	for _, root := range roots {
		refs = appendUniqueSongRefs(refs, parseCardRoot(root))
	}
	if len(refs) > 0 {
		return refs
	}
	for _, candidate := range pluginkit.ExtractCardURLsFromData(data) {
		if ref, ok := parseMusicRefFromURL(candidate.URL); ok {
			refs = appendUniqueSongRefs(refs, []songRef{ref})
		}
	}
	return refs
}

func decodeCardObject(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case string:
		if strings.TrimSpace(typed) == "" || len(typed) > maxCardPayloadBytes {
			return nil
		}
		candidates := []string{typed}
		if decoded, err := url.QueryUnescape(typed); err == nil && decoded != typed {
			candidates = append(candidates, decoded)
		}
		for _, candidate := range candidates {
			candidate = strings.TrimSpace(candidate)
			if !strings.HasPrefix(candidate, "{") {
				continue
			}
			var out map[string]any
			if err := json.Unmarshal([]byte(candidate), &out); err == nil && out != nil {
				return out
			}
		}
	}
	return nil
}

func parseCardRoot(root map[string]any) []songRef {
	meta, ok := lookupMapValue(root, "meta")
	if !ok {
		return nil
	}
	var refs []songRef
	for _, sectionName := range []string{"music", "news", "detail_1"} {
		section, ok := lookupMapValue(meta, sectionName)
		if !ok {
			continue
		}
		refs = appendUniqueSongRefs(refs, parseCardSection(section, root))
	}
	return refs
}

func parseCardSection(section map[string]any, root map[string]any) []songRef {
	fields := extractCardFields(section)
	var candidates []songRef
	for _, key := range []string{
		"jumpUrl", "jumpurl", "jump_url", "jumpURL",
		"musicUrl", "musicurl", "music_url", "musicURL",
		"qqdocurl", "url", "mobilUrl", "mobil_url", "mobilURL",
	} {
		value, ok := lookupStringValue(section, key)
		if !ok {
			continue
		}
		if ref, ok := parseMusicRefFromURL(value); ok {
			applyCardFields(&ref, fields)
			candidates = appendUniqueSongRefs(candidates, []songRef{ref})
		}
	}
	if len(candidates) == 0 {
		for _, candidate := range pluginkit.ExtractCardURLsFromData(section) {
			if ref, ok := parseMusicRefFromURL(candidate.URL); ok {
				applyCardFields(&ref, fields)
				candidates = appendUniqueSongRefs(candidates, []songRef{ref})
			}
		}
	}
	if len(candidates) == 0 {
		// Some cards carry URL fields at the outer object while the meta section
		// only holds display text. The bounded extractor handles that layout.
		for _, candidate := range pluginkit.ExtractCardURLsFromData(root) {
			if ref, ok := parseMusicRefFromURL(candidate.URL); ok {
				applyCardFields(&ref, fields)
				candidates = appendUniqueSongRefs(candidates, []songRef{ref})
			}
		}
	}
	if len(candidates) <= 1 {
		return candidates
	}
	for _, candidate := range candidates {
		if candidate.hasTrackID() {
			return []songRef{candidate}
		}
	}
	return candidates[:1]
}

type cardFields struct {
	title  string
	artist string
	album  string
	cover  string
}

func extractCardFields(section map[string]any) cardFields {
	title := cleanCardText(firstSectionString(section,
		"title", "name", "songName", "songname", "song_name", "musicName"))
	artist := cleanCardText(firstSectionString(section,
		"artist", "singer", "author", "artistName", "artist_name"))
	if artist == "" {
		desc := cleanCardText(firstSectionString(section, "desc", "description", "summary"))
		if desc != "" && !isPlatformAppLabel(desc) {
			artist = desc
		}
	}
	album := cleanCardText(firstSectionString(section,
		"album", "albumName", "album_name"))
	coverRaw := firstSectionString(section,
		"preview", "icon", "cover", "coverUrl", "cover_url", "pic", "image", "img")
	cover, _ := normalizeImageURL(coverRaw)
	return cardFields{title: title, artist: artist, album: album, cover: cover}
}

func applyCardFields(ref *songRef, fields cardFields) {
	if ref == nil {
		return
	}
	if ref.CardTitle == "" {
		ref.CardTitle = fields.title
	}
	if ref.CardArtist == "" {
		ref.CardArtist = fields.artist
	}
	if ref.CardAlbum == "" {
		ref.CardAlbum = fields.album
	}
	if ref.CardCover == "" {
		ref.CardCover = fields.cover
	}
	if ref.CardJumpURL == "" {
		ref.CardJumpURL = ref.URL
	}
}

func isPlatformAppLabel(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "网易云音乐", "网易云", "qq音乐", "qq 音乐", "qqmusic", "netease cloud music":
		return true
	default:
		return false
	}
}

func lookupMapValue(m map[string]any, key string) (map[string]any, bool) {
	value, ok := lookupValue(m, key)
	if !ok {
		return nil, false
	}
	typed, ok := value.(map[string]any)
	return typed, ok
}

func lookupValue(m map[string]any, key string) (any, bool) {
	if m == nil {
		return nil, false
	}
	if value, ok := m[key]; ok {
		return value, true
	}
	for candidate, value := range m {
		if strings.EqualFold(candidate, key) {
			return value, true
		}
	}
	return nil, false
}

func lookupStringValue(m map[string]any, key string) (string, bool) {
	value, ok := lookupValue(m, key)
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimSpace(text)
	return text, text != ""
}

func firstSectionString(section map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := lookupStringValue(section, key); ok {
			return value
		}
	}
	return ""
}

func cleanCardText(raw string) string {
	raw = strings.ReplaceAll(raw, `\/`, "/")
	raw = html.UnescapeString(raw)
	raw = strings.TrimSpace(raw)
	runes := []rune(raw)
	if len(runes) > 160 {
		runes = runes[:160]
	}
	return strings.TrimSpace(string(runes))
}
