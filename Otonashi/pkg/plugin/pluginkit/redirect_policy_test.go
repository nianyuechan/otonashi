package pluginkit

import (
	"net/http"
	"testing"
)

func redirectVia(hosts ...string) []*http.Request {
	via := make([]*http.Request, 0, len(hosts))
	for _, host := range hosts {
		request, err := http.NewRequest(http.MethodGet, host, nil)
		if err != nil {
			panic(err)
		}
		via = append(via, request)
	}
	return via
}

// TestRedirectPolicyRejectsUnsafeHops pins the shared guard: the hop budget, the
// scheme allow-list and the credential-in-URL rule.
func TestRedirectPolicyRejectsUnsafeHops(t *testing.T) {
	policy := RedirectPolicy(DefaultMaxRedirects)
	target, err := http.NewRequest(http.MethodGet, "https://cdn.example.com/b", nil)
	if err != nil {
		t.Fatal(err)
	}
	via := redirectVia(
		"https://api.example.com/a", "https://api.example.com/a", "https://api.example.com/a",
		"https://api.example.com/a", "https://api.example.com/a",
	)
	if err := policy(target, via); err == nil {
		t.Fatal("policy allowed a hop beyond the configured limit")
	}
	if err := policy(target, via[:len(via)-1]); err != nil {
		t.Fatalf("policy rejected an allowed hop: %v", err)
	}

	ftp, _ := http.NewRequest(http.MethodGet, "ftp://cdn.example.com/b", nil)
	if err := policy(ftp, nil); err == nil {
		t.Fatal("policy allowed a non-http(s) redirect")
	}
	credentials, _ := http.NewRequest(http.MethodGet, "https://user:pass@cdn.example.com/b", nil)
	if err := policy(credentials, nil); err == nil {
		t.Fatal("policy allowed a redirect URL carrying credentials")
	}
	if err := RedirectPolicy(0)(target, nil); err == nil {
		t.Fatal("RedirectPolicy(0) must reject every redirect")
	}
}

// TestRedirectPolicyStripsCredentialsAcrossHosts proves the header rule: a host
// change drops Authorization/Cookie/Proxy-Authorization and keeps Referer.
func TestRedirectPolicyStripsCredentialsAcrossHosts(t *testing.T) {
	policy := RedirectPolicy(DefaultMaxRedirects)
	target, _ := http.NewRequest(http.MethodGet, "https://cdn.example.com/b", nil)
	target.Header.Set("Authorization", "Bearer secret")
	target.Header.Set("Cookie", "session=1")
	target.Header.Set("Proxy-Authorization", "Basic secret")
	target.Header.Set("Referer", "https://www.bilibili.com/video/BV1")
	via := redirectVia("https://api.example.com/a")
	if err := policy(target, via); err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if got := target.Header.Get(header); got != "" {
			t.Fatalf("%s survived a cross-host redirect: %q", header, got)
		}
	}
	if got := target.Header.Get("Referer"); got == "" {
		t.Fatal("Referer was stripped; public CDNs require it")
	}

	// The same host keeps the credentials, including a port change.
	sameHost, _ := http.NewRequest(http.MethodGet, "https://api.example.com:8443/c", nil)
	sameHost.Header.Set("Authorization", "Bearer secret")
	sameVia := redirectVia("https://api.example.com/a")
	if err := policy(sameHost, sameVia); err != nil {
		t.Fatal(err)
	}
	if got := sameHost.Header.Get("Authorization"); got != "Bearer secret" {
		t.Fatalf("same-host Authorization = %q, want it preserved", got)
	}
}
