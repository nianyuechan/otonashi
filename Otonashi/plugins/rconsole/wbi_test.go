package rconsole

import (
	"net/url"
	"testing"
	"time"
)

func TestWBISigningVector(t *testing.T) {
	params := url.Values{"foo": {"114"}, "bar": {"514"}, "zab": {"1919810"}}
	signed := signWBI(params, "7cd084941338484aae1ad9425b84077c", "4932caff0ff746eab6f01bf08b70ac45", time.Unix(1702204169, 0))
	if got := signed.Get("wts"); got != "1702204169" {
		t.Fatalf("wts = %q", got)
	}
	if got := signed.Get("w_rid"); got != "8f6f2b5b3d485fe1886cec6a0be8c5d4" {
		t.Fatalf("w_rid = %q", got)
	}
	if params.Get("wts") != "" || params.Get("w_rid") != "" {
		t.Fatal("signWBI mutated the caller's params")
	}
}

func TestWBIEncodingAndFiltering(t *testing.T) {
	params := url.Values{
		"foo": {"one one four"},
		"bar": {"五一四"},
		"bad": {"a!b'c(d)e*f"},
	}
	encoded := encodeWBIQuery(params)
	want := "bad=abcdef&bar=%E4%BA%94%E4%B8%80%E5%9B%9B&foo=one%20one%20four"
	if encoded != want {
		t.Fatalf("encoded query = %q, want %q", encoded, want)
	}
}

func TestMixinKeyMatchesPublicVector(t *testing.T) {
	if got := mixinKey("7cd084941338484aae1ad9425b84077c", "4932caff0ff746eab6f01bf08b70ac45"); got != "ea1db124af3c7062474693fa704f4ff8" {
		t.Fatalf("mixin key = %q", got)
	}
}
