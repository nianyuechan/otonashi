package memes

import "testing"

// TestBaseURLFromConfig covers the operator override parsing, including
// whitespace trimming and malformed values falling back to the default.
func TestBaseURLFromConfig(t *testing.T) {
	cases := []struct {
		name string
		view fakeConfig
		want string
	}{
		{"missing", fakeConfig{}, ""},
		{"trimmed", fakeConfig{"base_url": "  https://example.com/memes/  "}, "https://example.com/memes/"},
		{"empty", fakeConfig{"base_url": "   "}, ""},
		{"not a string", fakeConfig{"base_url": 42}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := BaseURLFromConfig(tc.view); got != tc.want {
				t.Fatalf("BaseURLFromConfig = %q, want %q", got, tc.want)
			}
		})
	}
	if got := BaseURLFromConfig(nil); got != "" {
		t.Fatalf("nil view = %q, want empty", got)
	}
}

// TestNewMemeClientInvalidBaseURLFallsBack proves a bad operator URL degrades
// to the default generator instead of panicking during app assembly.
func TestNewMemeClientInvalidBaseURLFallsBack(t *testing.T) {
	client := newMemeClient(memeClientOptions{BaseURL: "://not-a-url"})
	if got := client.base.String(); got != DefaultMemeBaseURL {
		t.Fatalf("fallback base = %q, want %q", got, DefaultMemeBaseURL)
	}
}

// TestNewMemeClientAppendsTrailingSlash keeps the {base}/{key}/ wire format
// even when the operator omits the trailing slash.
func TestNewMemeClientAppendsTrailingSlash(t *testing.T) {
	client := newMemeClient(memeClientOptions{BaseURL: "https://example.com/memes"})
	if got := client.base.String(); got != "https://example.com/memes/" {
		t.Fatalf("normalized base = %q, want trailing slash", got)
	}
}
