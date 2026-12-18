package wordcloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	groupLimit     = 300
	personalLimit  = 100
	memberLimit    = 5000
	candidateLimit = 32
	retention      = 14 * 24 * time.Hour
)

var (
	shanghai = func() *time.Location {
		zone, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			return time.FixedZone("Asia/Shanghai", 8*3600)
		}
		return zone
	}()
	errCorrupt    = errors.New("wordcloud: invalid bucket")
	errContention = errors.New("wordcloud: concurrent updates exceeded retry budget")
)

type scope struct{ account, group int64 }

func (s scope) key(day time.Time, user int64) string {
	return fmt.Sprintf("day:%d:%d:%d:%s", s.account, s.group, user, day.In(shanghai).Format(time.DateOnly))
}

// A stable group-specific fingerprint allows a union across days without
// putting a roster or any display names in the group value.
func (s scope) member(user int64) uint64 {
	hash := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%d", s.account, s.group, user)))
	return binary.BigEndian.Uint64(hash[:8])
}

type candidate struct {
	Fingerprint uint64
	Count       int
}

type bucket struct {
	Recent   []candidate `json:"recent,omitempty"`
	Words    counts      `json:"words"`
	Messages int         `json:"messages"`
	Hours    [24]int     `json:"hours"`
	Members  []uint64    `json:"members,omitempty"`
	Overflow bool        `json:"overflow,omitempty"`
}

func load(ctx context.Context, kv sdk.KVStore, key string, limit int) (bucket, []byte, error) {
	raw, err := kv.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return bucket{Words: counts{}}, nil, nil
	}
	if err != nil {
		return bucket{}, nil, err
	}
	var b bucket
	if json.Unmarshal(raw, &b) != nil || b.Words == nil || b.Messages < 1 || len(b.Words) > limit || len(b.Members) > memberLimit || len(b.Recent) > candidateLimit {
		return bucket{}, nil, errCorrupt
	}
	total := 0
	for _, n := range b.Hours {
		if n < 0 || n > b.Messages-total {
			return bucket{}, nil, errCorrupt
		}
		total += n
	}
	if total != b.Messages {
		return bucket{}, nil, errCorrupt
	}
	for _, c := range b.Recent {
		if c.Count <= 0 {
			return bucket{}, nil, errCorrupt
		}
	}
	for w, n := range b.Words {
		if n < 1 || len(w) > 24 || len(w) < 2 {
			return bucket{}, nil, errCorrupt
		}
	}
	return b, raw, nil
}

type delta struct {
	scope
	user  int64
	at    time.Time
	words counts
}

func (d delta) update(ctx context.Context, kv sdk.KVStore, personal bool) error {
	user, limit := int64(0), groupLimit
	if personal {
		user, limit = d.user, personalLimit
	}
	key := d.key(d.at, user)
	for attempt := 0; attempt < 32; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, old, err := load(ctx, kv, key, limit)
		if err != nil {
			return err
		}
		b.Messages++
		b.Hours[d.at.In(shanghai).Hour()]++
		if !personal {
			id := d.member(d.user)
			if !slices.Contains(b.Members, id) {
				if len(b.Members) < memberLimit {
					b.Members = append(b.Members, id)
				} else {
					b.Overflow = true
				}
			}
		}
		b.merge(d.words, limit)
		next, err := json.Marshal(b)
		if err != nil {
			return err
		}
		swapped, err := kv.CompareAndSwap(ctx, key, old, next, retention)
		if err != nil || swapped {
			return err
		}
	}
	return errContention
}

// A strict top-N alone freezes as soon as all N counts exceed one: even a
// trending new word arriving once per message would always be discarded.
// Remember only fingerprints and counts for the last 32 evictions. This
// gives returning terms a chance to re-enter without retaining more text.
func fingerprint(w string) uint64 {
	h := sha256.Sum256([]byte(w))
	return binary.BigEndian.Uint64(h[:8])
}

func (b *bucket) merge(incoming counts, limit int) {
	freq := b.Words
	for w, n := range incoming {
		if freq[w] == 0 && len(b.Recent) > 0 {
			id := fingerprint(w)
			for i, c := range b.Recent {
				if c.Fingerprint == id {
					n += c.Count
					b.Recent = slices.Delete(b.Recent, i, i+1)
					break
				}
			}
		}
		freq[w] += n
	}
	if len(freq) <= limit {
		return
	}
	list := make([]term, 0, len(freq))
	for w, n := range freq {
		list = append(list, term{w, n})
	}
	sortTerms(list)
	for i := len(list) - 1; i >= limit; i-- {
		t := list[i]
		b.Recent = append(b.Recent, candidate{fingerprint(t.Text), t.Count})
		delete(freq, t.Text)
	}
	if n := len(b.Recent); n > candidateLimit {
		b.Recent = b.Recent[n-candidateLimit:]
	}
}

type summary struct {
	Words            []term
	Messages, People int
	Hours            [24]int
	Overflow         bool
}

// The query window includes the current Shanghai day, even across a
// week/month/year boundary. Personal queries never read the group bucket.
func (s scope) report(ctx context.Context, kv sdk.KVStore, now time.Time, user int64, days int, extra map[string]bool) (summary, error) {
	var result summary
	all := counts{}
	people := map[uint64]bool{}
	limit := groupLimit
	if user != 0 {
		limit = personalLimit
	}
	for i := 0; i < days; i++ {
		day := now.In(shanghai).AddDate(0, 0, -i)
		b, _, err := load(ctx, kv, s.key(day, user), limit)
		if err != nil {
			return summary{}, err
		}
		for w, n := range b.Words {
			all[w] += n
		}
		result.Messages += b.Messages
		result.Overflow = result.Overflow || b.Overflow
		for h, n := range b.Hours {
			result.Hours[h] += n
		}
		for _, id := range b.Members {
			people[id] = true
		}
	}
	result.People = len(people)
	result.Words = ranked(all, extra)
	return result, nil
}
