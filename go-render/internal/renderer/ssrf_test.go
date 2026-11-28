package renderer

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIsBlockedIPCoverage(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "fe80::1", "100.64.0.1", "fc00::1", "fd12::1",
		"224.0.0.1", "ff02::1", "0.0.0.0", "::", "192.0.2.1", "198.51.100.1",
		"203.0.113.1", "198.18.0.1", "240.0.0.1", "255.255.255.255",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254",
	}
	for _, raw := range blocked {
		if ip := net.ParseIP(raw); ip == nil || !IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%s) = false, want true", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if ip := net.ParseIP(raw); ip == nil || IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%s) = true, want false", raw)
		}
	}
}

func TestMatchDomainHostRequiresExactDomainOrDotSubdomain(t *testing.T) {
	cases := []struct {
		host   string
		domain string
		want   bool
	}{
		{host: "example.com", domain: "example.com", want: true},
		{host: "EXAMPLE.COM.", domain: "example.com", want: true},
		{host: "news.example.com", domain: "example.com", want: true},
		{host: "deep.news.example.com", domain: "example.com", want: true},
		{host: "notexample.com", domain: "example.com", want: false},
		{host: "example.com.evil.test", domain: "example.com", want: false},
		{host: "example.co", domain: "example.com", want: false},
	}
	for _, tc := range cases {
		if got := MatchDomainHost(tc.host, tc.domain); got != tc.want {
			t.Errorf("MatchDomainHost(%q, %q) = %v, want %v", tc.host, tc.domain, got, tc.want)
		}
	}
}

func TestNetworkPolicyValidateURLPortAndCredentials(t *testing.T) {
	policy := NetworkPolicy{AllowedPorts: map[int]bool{80: true, 443: true}}
	if _, err := policy.ValidateURL("https://example.com/a"); err != nil {
		t.Fatalf("public URL rejected: %v", err)
	}
	cases := []struct {
		raw  string
		want string
	}{
		{raw: "file:///etc/passwd", want: "http or https"},
		{raw: "ftp://example.com/a", want: "http or https"},
		{raw: "https://user:pass@example.com/", want: "userinfo"},
		{raw: "https://example.com:8443/", want: "port"},
		{raw: "http://127.0.0.1/", want: "not allowed"},
		{raw: "http://[::1]/", want: "not allowed"},
		{raw: "http://169.254.169.254/latest/meta-data", want: "not allowed"},
	}
	for _, tc := range cases {
		if _, err := policy.ValidateURL(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ValidateURL(%q) = %v, want %q", tc.raw, err, tc.want)
		}
	}
}

func TestDialContextPinsValidatedAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(parsed.Port())

	blocked := NetworkPolicy{AllowedPorts: map[int]bool{port: true}}
	if _, err := blocked.DialContext(context.Background(), "tcp", parsed.Host); !errors.Is(err, errSSRFBlockedAddress) {
		t.Fatalf("loopback dial error = %v, want blocked address", err)
	}

	allowed := NetworkPolicy{AllowedPorts: map[int]bool{port: true}, AllowPrivateHost: true}
	conn, err := allowed.DialContext(context.Background(), "tcp", parsed.Host)
	if err != nil {
		t.Fatalf("allow-private dial failed: %v", err)
	}
	defer conn.Close()
	if !strings.HasPrefix(conn.RemoteAddr().String(), "127.0.0.1:") {
		t.Fatalf("remote = %s, want loopback test server", conn.RemoteAddr())
	}
}

func TestSSRFProxyAllowsOnlyPolicyTargetsAndRevalidatesRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("proxy-ok"))
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(parsed.Port())

	t.Run("private denied before dial", func(t *testing.T) {
		proxy, err := newSSRFProxy(NetworkPolicy{AllowedPorts: map[int]bool{port: true}})
		if err != nil {
			t.Fatal(err)
		}
		defer proxy.Close()
		proxyURL, _ := url.Parse(proxy.proxyURL())
		client := &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy: http.ProxyURL(proxyURL),
			},
		}
		response, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("proxy request error: %v", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", response.StatusCode)
		}
	})

	t.Run("fixture allowed but redirect to metadata blocked", func(t *testing.T) {
		proxy, err := newSSRFProxy(NetworkPolicy{AllowedPorts: map[int]bool{port: true, 80: true}, AllowPrivateHost: true})
		if err != nil {
			t.Fatal(err)
		}
		defer proxy.Close()
		proxyURL, _ := url.Parse(proxy.proxyURL())
		client := &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy: http.ProxyURL(proxyURL),
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		response, err := client.Get(server.URL + "/ok")
		if err != nil {
			t.Fatalf("proxy request error: %v", err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || string(body) != "proxy-ok" {
			t.Fatalf("allowed response = %d %q", response.StatusCode, body)
		}

		response, err = client.Get(server.URL + "/redirect")
		if err != nil {
			t.Fatalf("first redirect hop error: %v", err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusFound {
			t.Fatalf("first hop status = %d, want 302", response.StatusCode)
		}
		location, _ := url.Parse(response.Header.Get("Location"))
		second, err := client.Get(location.String())
		if err != nil {
			t.Fatalf("second redirect hop error: %v", err)
		}
		defer second.Body.Close()
		if second.StatusCode != http.StatusForbidden {
			t.Fatalf("metadata redirect status = %d, want 403 from revalidation", second.StatusCode)
		}
	})
}

func TestSSRFProxyAllowsHTTPSConnectTunnel(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("connect-ok"))
	}))
	defer server.Close()
	parsed, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(parsed.Port())

	proxy, err := newSSRFProxy(NetworkPolicy{
		AllowedPorts:     map[int]bool{port: true},
		AllowPrivateHost: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.proxyURL())
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // test-local certificate
		},
	}
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("HTTPS CONNECT through proxy: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || string(body) != "connect-ok" {
		t.Fatalf("HTTPS CONNECT response = %d %q", response.StatusCode, body)
	}
}
