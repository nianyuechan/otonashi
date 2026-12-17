package idiom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	sessionVersion  = 1
	boardVersion    = 1
	maxCASAttempts  = 16
	maxBoardRows    = 10
	maxSettleRows   = 10
	rankBarMaxWidth = 160
)

var (
	errSessionCorrupt = errors.New("idiom: corrupt session state")
	errBoardCorrupt   = errors.New("idiom: corrupt leaderboard state")
	errStateConflict  = errors.New("idiom: state update conflict")
)

type session struct {
	Version      int            `json:"version"`
	Host         int64          `json:"host,omitempty"`
	Puzzle       int            `json:"puzzle"`
	Used         []int          `json:"used,omitempty"`
	Round        int            `json:"round"`
	Deadline     int64          `json:"deadline"`
	StartedAt    int64          `json:"started_at"`
	Closed       bool           `json:"closed,omitempty"`
	Scores       map[string]int `json:"scores,omitempty"`
	CorrectTotal int            `json:"correct_total,omitempty"`
	Skipped      int            `json:"skipped,omitempty"`
	LastAnswer   string         `json:"last_answer,omitempty"`
	LastRound    int            `json:"last_round,omitempty"`
	LastWinner   int64          `json:"last_winner,omitempty"`
}

type leaderboard struct {
	Version   int            `json:"version"`
	Counts    map[string]int `json:"counts,omitempty"`
	UpdatedAt int64          `json:"updated_at,omitempty"`
}

type scoreEntry struct {
	UserID int64
	Name   string
	Score  int
	Bar    int
}

func accountIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.AccountID > 0 {
		return c.Runtime.AccountID
	}
	if c.Event != nil && c.Event.SelfID > 0 {
		return c.Event.SelfID
	}
	return 0
}

func userIDOf(c *sdk.Context) int64 {
	if c == nil {
		return 0
	}
	if c.Runtime.UserID > 0 {
		return c.Runtime.UserID
	}
	if c.Event != nil {
		return c.Event.UserID
	}
	return 0
}

func groupIDOf(c *sdk.Context) int64 {
	if c == nil || c.Event == nil {
		return 0
	}
	return c.Event.GroupID
}

func scopeName(groupID, userID int64) string {
	if groupID > 0 {
		return fmt.Sprintf("group:%d", groupID)
	}
	return fmt.Sprintf("private:%d", userID)
}

func sessionKey(accountID, groupID, userID int64) string {
	return fmt.Sprintf("session:v1:%d:%s", accountID, scopeName(groupID, userID))
}

func boardKey(accountID, groupID, userID int64) string {
	return fmt.Sprintf("leaderboard:v1:%d:%s", accountID, scopeName(groupID, userID))
}

func loadSession(ctx context.Context, store sdk.KVStore, key string) (raw []byte, game session, exists bool, err error) {
	data, getErr := store.Get(ctx, key)
	if errors.Is(getErr, sdk.ErrKeyNotFound) {
		return nil, session{}, false, nil
	}
	if getErr != nil {
		return nil, session{}, false, getErr
	}
	var decoded session
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Version != sessionVersion ||
		decoded.Round < 1 || decoded.Puzzle < 0 || decoded.Puzzle >= len(puzzles) {
		return nil, session{}, false, errSessionCorrupt
	}
	return data, decoded, true, nil
}

func sessionActive(game session, exists bool, now time.Time) bool {
	return exists && !game.Closed && now.UnixMilli() < game.Deadline
}

func commitSession(ctx context.Context, store sdk.KVStore, key string, expected []byte, next session) (bool, error) {
	next.Version = sessionVersion
	data, err := json.Marshal(&next)
	if err != nil {
		return false, err
	}
	return store.CompareAndSwap(ctx, key, expected, data, 0)
}

func cloneScores(source map[string]int) map[string]int {
	clone := make(map[string]int, len(source)+1)
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

func loadLeaderboard(ctx context.Context, store sdk.KVStore, key string) (raw []byte, board leaderboard, err error) {
	data, getErr := store.Get(ctx, key)
	if errors.Is(getErr, sdk.ErrKeyNotFound) {
		return nil, leaderboard{Version: boardVersion, Counts: map[string]int{}}, nil
	}
	if getErr != nil {
		return nil, leaderboard{}, getErr
	}
	var decoded leaderboard
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Version != boardVersion {
		return nil, leaderboard{}, errBoardCorrupt
	}
	if decoded.Counts == nil {
		decoded.Counts = map[string]int{}
	}
	return data, decoded, nil
}

func addLeaderboardPoint(ctx context.Context, store sdk.KVStore, key string, userID int64, now time.Time) error {
	for attempt := 0; attempt < maxCASAttempts; attempt++ {
		raw, board, err := loadLeaderboard(ctx, store, key)
		if err != nil {
			return err
		}
		board.Version = boardVersion
		if board.Counts == nil {
			board.Counts = map[string]int{}
		}
		board.Counts[strconv.FormatInt(userID, 10)]++
		board.UpdatedAt = now.UnixMilli()
		data, err := json.Marshal(&board)
		if err != nil {
			return err
		}
		ok, err := store.CompareAndSwap(ctx, key, raw, data, 0)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errStateConflict
}

// rollBelow normalizes an injected deterministic RNG result into [0, scale).
func rollBelow(rng Random, scale int) int {
	if scale <= 0 {
		return 0
	}
	value := rng.Intn(scale)
	if value < 0 || value >= scale {
		value = ((value % scale) + scale) % scale
	}
	return value
}

// choosePuzzle picks an unused puzzle index for this session and returns the
// updated used index list. Once every puzzle has been shown in one session the
// used set is cleared so the game can continue without repeating until then.
func choosePuzzle(rng Random, used []int) (int, []int) {
	total := len(puzzles)
	if total == 0 {
		return 0, nil
	}
	valid := make([]int, 0, len(used))
	seen := make(map[int]struct{}, len(used))
	for _, index := range used {
		if index < 0 || index >= total {
			continue
		}
		if _, exists := seen[index]; exists {
			continue
		}
		seen[index] = struct{}{}
		valid = append(valid, index)
	}
	if len(valid) >= total {
		valid = nil
		seen = make(map[int]struct{})
	}
	available := total - len(seen)
	pick := rollBelow(rng, available)
	chosen := -1
	for index := 0; index < total; index++ {
		if _, exists := seen[index]; exists {
			continue
		}
		if pick == 0 {
			chosen = index
			break
		}
		pick--
	}
	if chosen < 0 {
		chosen = 0
	}
	nextUsed := append(append([]int(nil), valid...), chosen)
	return chosen, nextUsed
}

func remainingSeconds(now time.Time, deadline int64) int {
	remainingMS := deadline - now.UnixMilli()
	if remainingMS <= 0 {
		return 0
	}
	return int((remainingMS + 999) / 1000)
}

func maskUserID(id int64) string {
	if id <= 0 {
		return "未知玩家"
	}
	digits := strconv.FormatInt(id, 10)
	runes := []rune(digits)
	if len(runes) <= 4 {
		return "用户" + digits
	}
	return "用户" + string(runes[:2]) + "***" + string(runes[len(runes)-2:])
}

func sortedScores(counts map[string]int, limit int, barMaxWidth int) []scoreEntry {
	if len(counts) == 0 {
		return nil
	}
	entries := make([]scoreEntry, 0, len(counts))
	maxScore := 0
	for key, score := range counts {
		userID, err := strconv.ParseInt(strings.TrimSpace(key), 10, 64)
		if err != nil || userID <= 0 || score <= 0 {
			continue
		}
		if score > maxScore {
			maxScore = score
		}
		entries = append(entries, scoreEntry{UserID: userID, Name: maskUserID(userID), Score: score})
	}
	sort.Slice(entries, func(left, right int) bool {
		if entries[left].Score != entries[right].Score {
			return entries[left].Score > entries[right].Score
		}
		return entries[left].UserID < entries[right].UserID
	})
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	if maxScore > 0 && barMaxWidth > 0 {
		visibleMax := entries[0].Score
		if visibleMax <= 0 {
			visibleMax = maxScore
		}
		for index := range entries {
			width := entries[index].Score * barMaxWidth / visibleMax
			if width < 0 {
				width = 0
			}
			if width > barMaxWidth {
				width = barMaxWidth
			}
			entries[index].Bar = width
		}
	}
	return entries
}

func isFourHan(text string) bool {
	runes := []rune(text)
	if len(runes) != 4 {
		return false
	}
	for _, r := range runes {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
	}
	return true
}
