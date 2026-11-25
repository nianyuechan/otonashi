package rconsole

import (
	"crypto/md5"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// mixinKeyEncTab is Bilibili's public WBI permutation table. It is not a
// secret; the actual keys are fetched from the nav endpoint and cached.
var mixinKeyEncTab = [...]int{
	46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35,
	27, 43, 5, 49, 33, 9, 42, 19, 29, 28, 14, 39, 12, 38, 41, 13,
	37, 48, 7, 16, 24, 55, 40, 61, 26, 17, 0, 1, 60, 51, 30, 4,
	22, 25, 54, 21, 56, 59, 6, 63, 57, 62, 11, 36, 20, 34, 44, 52,
}

const wbiMixinKeyLength = 32

func mixinKey(imgKey, subKey string) string {
	joined := imgKey + subKey
	var builder strings.Builder
	builder.Grow(len(mixinKeyEncTab))
	for _, index := range mixinKeyEncTab {
		if index >= 0 && index < len(joined) {
			builder.WriteByte(joined[index])
		}
	}
	key := builder.String()
	if len(key) > wbiMixinKeyLength {
		return key[:wbiMixinKeyLength]
	}
	return key
}

// signWBI returns a signed copy of params. It adds wts, filters the five
// characters Bilibili excludes from values, sorts keys, percent-encodes with
// uppercase hex and %20 for spaces, then appends w_rid. The original map is
// never mutated.
func signWBI(params url.Values, imgKey, subKey string, timestamp time.Time) url.Values {
	signed := make(url.Values, len(params)+2)
	for key, values := range params {
		for _, value := range values {
			signed.Add(key, filterWBIValue(value))
		}
	}
	signed.Set("wts", formatUnixSeconds(timestamp))
	query := encodeWBIQuery(signed)
	hash := md5.Sum([]byte(query + mixinKey(imgKey, subKey)))
	signed.Set("w_rid", hex.EncodeToString(hash[:]))
	return signed
}

func formatUnixSeconds(timestamp time.Time) string {
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	return strconv.FormatInt(timestamp.Unix(), 10)
}

func filterWBIValue(value string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '!', '\'', '(', ')', '*':
			return -1
		default:
			return r
		}
	}, value)
}

func encodeWBIQuery(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for index, key := range keys {
		if index > 0 {
			builder.WriteByte('&')
		}
		builder.WriteString(escapeWBI(key))
		builder.WriteByte('=')
		builder.WriteString(escapeWBI(filterWBIValue(values.Get(key))))
	}
	return builder.String()
}

func escapeWBI(value string) string {
	// QueryEscape emits "+" for spaces; Bilibili expects encodeURIComponent
	// semantics, where spaces are %20 and hex digits are uppercase.
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}
