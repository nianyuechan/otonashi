package renderer

import "testing"

func TestEgressPolicyBlocksNetworkByDefault(t *testing.T) {
	policy := EgressPolicy{}
	tests := []struct {
		url  string
		want bool
	}{
		{"data:image/png;base64,AAAA", true},
		{"about:blank", true},
		{"blob:https://example.com/1234", true},
		{"http://127.0.0.1:8080/metrics", false},
		{"https://example.com/a.png", false},
		{"ws://127.0.0.1:3001/", false},
		{"wss://example.com/socket", false},
		{"file:///C:/Windows/win.ini", false},
		{"ftp://example.com/file", false},
		{"chrome-extension://abc/page.html", false},
		{"//example.com/protocol-relative", false},
		{"not a url", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := policy.Allows(tt.url); got != tt.want {
			t.Fatalf("Allows(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}

func TestEgressPolicyAllowNetworkKeepsLocalSchemesSafe(t *testing.T) {
	policy := EgressPolicy{AllowNetwork: true}
	tests := []struct {
		url  string
		want bool
	}{
		{"http://127.0.0.1:8080/metrics", true},
		{"https://example.com/a.png", true},
		{"ws://127.0.0.1:3001/", true},
		{"wss://example.com/socket", true},
		{"data:image/png;base64,AAAA", true},
		{"about:blank", true},
		{"blob:https://example.com/1234", true},
		{"file:///C:/Windows/win.ini", false},
		{"ftp://example.com/file", false},
		{"chrome-extension://abc/page.html", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := policy.Allows(tt.url); got != tt.want {
			t.Fatalf("Allows(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}
