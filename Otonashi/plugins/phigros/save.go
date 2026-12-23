package phigros

// save.go implements the TapTap (LeanCloud-backed) cloud-save client used by
// the phase 2 commands: session token validation, /users/me + /classes/_GameSave
// lookups, gameSave ZIP download and decoding, plus the per-user KV binding
// and snapshot cache stored through the plugin-scoped sdk.KVStore.
//
// The session token is a user secret: it is only ever written to the KV store
// (keyed by UserID) and to the X-LC-Session request header. It is never logged,
// echoed or embedded in error text; replies only show a masked hint.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultTapTapBaseURL = "https://rak3ffdi.cloud.tds1.tapapis.cn/1.1"
	// Public LeanCloud client identifiers embedded in the game's own clients.
	tapTapLCClientID  = "rAK3FfdieFob2Nn8Am"
	tapTapLCAppKey    = "Qr9AEqtuoSVS3zeD6iVbM4ZC0AtkJcQ89tywVyi0"
	tapTapLCUserAgent = "LeanCloud-CSharp-SDK/1.0.3"

	maxSaveJSONBytes = 2 << 20 // LeanCloud JSON responses
	maxSaveZipBytes  = 8 << 20 // gameSave ZIP download
)

var (
	errTapTapNetwork  = errors.New("phigros: taptap request failed")
	errTapTapAuth     = errors.New("phigros: session token rejected")
	errTapTapStatus   = errors.New("phigros: taptap unexpected status")
	errTapTapTooLarge = errors.New("phigros: taptap response too large")
	errTapTapFormat   = errors.New("phigros: taptap response invalid")
	errNoCloudSave    = errors.New("phigros: cloud save not found")

	sessionTokenPattern = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
)

// validSessionToken accepts only plain alphanumeric session tokens, which
// also guarantees the value can never inject header lines or URLs.
func validSessionToken(raw string) bool {
	return sessionTokenPattern.MatchString(strings.TrimSpace(raw))
}

// maskSessionToken returns a short non-reversible hint for replies: the first
// three and last two characters only. Raw tokens never leave this package.
func maskSessionToken(raw string) string {
	token := strings.TrimSpace(raw)
	if len(token) <= 6 {
		return "***"
	}
	return token[:3] + "…" + token[len(token)-2:]
}

func describeSaveError(err error) string {
	switch {
	case errors.Is(err, errTapTapAuth):
		return "sessionToken 无效或已过期，请重新获取后再试。"
	case errors.Is(err, errTapTapTooLarge):
		return "云存档响应超过大小上限，已拒绝处理。"
	case errors.Is(err, errNoCloudSave):
		return "未找到云存档，请先在 Phigros 中上传或同步存档。"
	case errors.Is(err, errSaveUnsupported):
		return "存档版本不受支持，请更新 Phigros 或稍后重试。"
	case errors.Is(err, errSaveDecrypt), errors.Is(err, errSaveFormat), errors.Is(err, errSaveTruncated):
		return "云存档数据解析失败，存档可能已损坏。"
	case errors.Is(err, errTapTapFormat):
		return "云存档服务返回了无法识别的数据。"
	default:
		return "云存档服务暂时不可用，请稍后重试。"
	}
}

type tapTapSaveClient struct {
	injected *http.Client
	baseURL  string
}

func newTapTapSaveClient(options Options) *tapTapSaveClient {
	base := strings.TrimRight(strings.TrimSpace(options.TapTapBaseURL), "/")
	if base == "" {
		base = defaultTapTapBaseURL
	}
	client := options.HTTPClient
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          4,
				MaxIdleConnsPerHost:   2,
				IdleConnTimeout:       60 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: maxTimeoutMS * time.Millisecond,
			},
		}
	}
	return &tapTapSaveClient{injected: client, baseURL: base}
}

func (c *tapTapSaveClient) close() {
	if c == nil {
		return
	}
	if transport, ok := c.injected.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

// doJSON performs one GET against the cloud-save API with the per-request
// timeout derived from cfg.TimeoutMS and the shared response size cap.
func (c *tapTapSaveClient) doJSON(ctx context.Context, cfg Config, target, sessionToken string, maxBytes int64) ([]byte, error) {
	timeoutMS := cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = defaultTimeoutMS
	}
	timeoutMS = clampInt(timeoutMS, minTimeoutMS, maxTimeoutMS)
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errTapTapFormat
	}
	req.Header.Set("X-LC-Id", tapTapLCClientID)
	req.Header.Set("X-LC-Key", tapTapLCAppKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", tapTapLCUserAgent)
	if sessionToken != "" {
		req.Header.Set("X-LC-Session", sessionToken)
	}
	resp, err := c.injected.Do(req)
	if err != nil {
		return nil, errTapTapNetwork
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, errTapTapAuth
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: %d", errTapTapStatus, resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return nil, errTapTapTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, errTapTapNetwork
	}
	if int64(len(data)) > maxBytes {
		return nil, errTapTapTooLarge
	}
	return data, nil
}

func (c *tapTapSaveClient) fetchNickname(ctx context.Context, cfg Config, sessionToken string) (string, error) {
	body, err := c.doJSON(ctx, cfg, c.baseURL+"/users/me", sessionToken, maxSaveJSONBytes)
	if err != nil {
		return "", err
	}
	var payload struct {
		Nickname string `json:"nickname"`
		Username string `json:"username"`
		ObjectID string `json:"objectId"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", errTapTapFormat
	}
	for _, candidate := range []string{payload.Nickname, payload.Username, payload.ObjectID} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed, nil
		}
	}
	return "", nil
}

type tapTapGameFile struct {
	URL string `json:"url"`
}

type tapTapSaveRecord struct {
	ObjectID   string          `json:"objectId"`
	Summary    string          `json:"summary"`
	GameFile   *tapTapGameFile `json:"gameFile"`
	ModifiedAt json.RawMessage `json:"modifiedAt"`
	UpdatedAt  string          `json:"updatedAt"`
}

func (c *tapTapSaveClient) fetchGameSaveRecords(ctx context.Context, cfg Config, sessionToken string) ([]tapTapSaveRecord, error) {
	body, err := c.doJSON(ctx, cfg, c.baseURL+"/classes/_GameSave", sessionToken, maxSaveJSONBytes)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Results []tapTapSaveRecord `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errTapTapFormat
	}
	return payload.Results, nil
}

// cloudSaveData is the fully decoded cloud save plus its metadata.
type cloudSaveData struct {
	Nickname      string
	Summary       saveSummary
	Progress      saveGameProgress
	User          saveGameUser
	Records       map[string]*[saveLevelCount]saveChartRecord
	UpdatedAt     time.Time
	UpdatedAtText string
	ModifiedAt    string // canonical RFC3339 UTC timestamp for change detection
}

func validateTapFileURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return "", errTapTapFormat
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errTapTapFormat
	}
	if parsed.User != nil {
		return "", errTapTapFormat
	}
	return parsed.String(), nil
}

func firstNonZeroTime(values ...time.Time) time.Time {
	for _, value := range values {
		if !value.IsZero() {
			return value
		}
	}
	return time.Time{}
}

func formatSaveTimestamp(value time.Time) string {
	if value.IsZero() {
		return "—"
	}
	return value.In(time.Local).Format("2006-01-02 15:04")
}

// parseSaveRecordTime extracts the canonical timestamp from a _GameSave
// record. LeanCloud returns modifiedAt as {"__type":"Date","iso":...} while
// updatedAt is a plain ISO string; both are accepted.
func parseSaveRecordTime(record tapTapSaveRecord) (best time.Time, canonical string, display string) {
	var parsed []time.Time
	var displayCandidate string
	raw := bytes.TrimSpace(record.ModifiedAt)
	if len(raw) > 0 && string(raw) != "null" {
		if raw[0] == '{' {
			var wrapped struct {
				ISO string `json:"iso"`
			}
			if err := json.Unmarshal(raw, &wrapped); err == nil {
				if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(wrapped.ISO)); err == nil {
					parsed = append(parsed, t)
					displayCandidate = wrapped.ISO
				}
			}
		} else {
			var text string
			if err := json.Unmarshal(raw, &text); err == nil {
				if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(text)); err == nil {
					parsed = append(parsed, t)
					displayCandidate = text
				}
			}
		}
	}
	if updated := strings.TrimSpace(record.UpdatedAt); updated != "" {
		if t, err := time.Parse(time.RFC3339Nano, updated); err == nil {
			parsed = append(parsed, t)
			if displayCandidate == "" {
				displayCandidate = updated
			}
		}
	}
	best = firstNonZeroTime(parsed...)
	if !best.IsZero() {
		return best, best.UTC().Format(time.RFC3339), formatSaveTimestamp(best)
	}
	if displayCandidate != "" {
		return time.Time{}, "", displayCandidate
	}
	return time.Time{}, "", "—"
}

// fetchCloudSave validates the session token against /users/me, picks the
// first _GameSave record with a downloadable file, downloads and decodes it.
func (c *tapTapSaveClient) fetchCloudSave(ctx context.Context, cfg Config, sessionToken string) (*cloudSaveData, error) {
	nickname, err := c.fetchNickname(ctx, cfg, sessionToken)
	if err != nil {
		return nil, err
	}
	records, err := c.fetchGameSaveRecords(ctx, cfg, sessionToken)
	if err != nil {
		return nil, err
	}
	var chosen *tapTapSaveRecord
	for i := range records {
		if records[i].GameFile != nil && strings.TrimSpace(records[i].GameFile.URL) != "" {
			chosen = &records[i]
			break
		}
	}
	if chosen == nil {
		return nil, errNoCloudSave
	}
	summary, err := decodeSaveSummary(chosen.Summary)
	if err != nil {
		return nil, err
	}
	if summary.SaveVersion > 0 && summary.SaveVersion < saveMinSupportedVersion {
		return nil, errSaveUnsupported
	}
	saveURL, err := validateTapFileURL(chosen.GameFile.URL)
	if err != nil {
		return nil, err
	}
	zipBytes, err := c.doJSON(ctx, cfg, saveURL, "", maxSaveZipBytes)
	if err != nil {
		return nil, err
	}
	payloads, err := decodeSaveZip(zipBytes)
	if err != nil {
		return nil, err
	}
	updatedAt, canonical, display := parseSaveRecordTime(*chosen)
	return &cloudSaveData{
		Nickname:      nickname,
		Summary:       summary,
		Progress:      payloads.Progress,
		User:          payloads.User,
		Records:       payloads.Records,
		UpdatedAt:     updatedAt,
		UpdatedAtText: display,
		ModifiedAt:    canonical,
	}, nil
}

// challengeModeNames maps the rank color digit (rank/100) to its Chinese name.
var challengeModeNames = []string{"白", "绿", "蓝", "红", "金", "彩"}

func formatChallengeModeRank(rank int) string {
	if rank <= 0 {
		return "未挑战"
	}
	colorIndex := rank / 100
	level := rank % 100
	if colorIndex < 0 || colorIndex >= len(challengeModeNames) {
		return fmt.Sprintf("段位 %d", rank)
	}
	return fmt.Sprintf("%s %d", challengeModeNames[colorIndex], level)
}

// saveMoneyUnits names the five gameProgress.money tiers in ascending order.
var saveMoneyUnits = []string{"KB", "MB", "GB", "TB", "PB"}

// formatSaveMoney renders gameProgress.money ([KB, MB, GB, TB, PB], binary 1024
// steps) in its highest non-zero unit. Higher units carry the next lower unit
// as a two-decimal fraction (e.g. [512, 12, 0, 0, 0] -> "12.50 MB"); the
// lowest unit renders as a plain integer ("256 KB"); all-zero renders "0 KB".
func formatSaveMoney(money [5]int) string {
	highest := -1
	for i := len(money) - 1; i >= 0; i-- {
		if money[i] > 0 {
			highest = i
			break
		}
	}
	if highest < 0 {
		return "0 KB"
	}
	if highest == 0 {
		return fmt.Sprintf("%d KB", money[0])
	}
	value := float64(money[highest])
	if lower := money[highest-1]; lower > 0 {
		value += float64(lower) / 1024.0
	}
	return fmt.Sprintf("%.2f %s", value, saveMoneyUnits[highest])
}

// Player KV binding: token and latest snapshot live under per-UserID keys in
// the plugin-scoped store (yzgo:phigros:v1 prefix added by the manager).
const (
	saveTokenKeyPrefix    = "save:token:"
	saveSnapshotKeyPrefix = "save:snapshot:"
)

func saveTokenKey(userID int64) string {
	return saveTokenKeyPrefix + strconv.FormatInt(userID, 10)
}

func saveSnapshotKey(userID int64) string {
	return saveSnapshotKeyPrefix + strconv.FormatInt(userID, 10)
}

func loadStoredSessionToken(ctx context.Context, store sdk.KVStore, userID int64) (string, bool, error) {
	raw, err := store.Get(ctx, saveTokenKey(userID))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	token := strings.TrimSpace(string(raw))
	if !validSessionToken(token) {
		return "", false, nil
	}
	return token, true, nil
}

func storeSessionToken(ctx context.Context, store sdk.KVStore, userID int64, token string) error {
	return store.Set(ctx, saveTokenKey(userID), []byte(token), 0)
}

func clearSaveBinding(ctx context.Context, store sdk.KVStore, userID int64) error {
	var errs []error
	if err := store.Delete(ctx, saveTokenKey(userID)); err != nil {
		errs = append(errs, err)
	}
	if err := store.Delete(ctx, saveSnapshotKey(userID)); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// saveSnapshot is the cached JSON snapshot of the last synced player state,
// used to report RKS changes on #phi更新.
type saveSnapshot struct {
	Nickname          string  `json:"nickname"`
	RKS               float64 `json:"rks"`
	P3Mean            float64 `json:"p3_mean"`
	B27Mean           float64 `json:"b27_mean"`
	ChallengeModeRank int     `json:"challenge_mode_rank"`
	Data              string  `json:"data"`
	ModifiedAt        string  `json:"modified_at"`
	UpdatedAtText     string  `json:"updated_at"`
	SavedAt           string  `json:"saved_at"`
}

func buildSaveSnapshot(data *cloudSaveData, result b30Result, now time.Time) saveSnapshot {
	challengeRank := data.Summary.ChallengeModeRank
	if challengeRank == 0 {
		challengeRank = data.Progress.ChallengeModeRank
	}
	return saveSnapshot{
		Nickname:          data.Nickname,
		RKS:               result.TotalRKS,
		P3Mean:            result.P3Mean,
		B27Mean:           result.B27Mean,
		ChallengeModeRank: challengeRank,
		Data:              formatSaveMoney(data.Progress.Money),
		ModifiedAt:        data.ModifiedAt,
		UpdatedAtText:     data.UpdatedAtText,
		SavedAt:           now.UTC().Format(time.RFC3339),
	}
}

func loadSaveSnapshot(ctx context.Context, store sdk.KVStore, userID int64) (saveSnapshot, bool) {
	raw, err := store.Get(ctx, saveSnapshotKey(userID))
	if err != nil || len(raw) == 0 {
		return saveSnapshot{}, false
	}
	var snapshot saveSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return saveSnapshot{}, false
	}
	return snapshot, true
}

func storeSaveSnapshot(ctx context.Context, store sdk.KVStore, userID int64, snapshot saveSnapshot) error {
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return store.Set(ctx, saveSnapshotKey(userID), raw, 0)
}
