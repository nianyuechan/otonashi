package renderer

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseUpstreamProxyValidation(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{raw: "", want: true},
		{raw: "http://127.0.0.1:7897", want: true},
		{raw: "https://proxy.example.com:8443", want: true},
		{raw: "http://user:pass@127.0.0.1:7897", want: true},
		{raw: " http://127.0.0.1:7897", want: false},
		{raw: "http://127.0.0.1:7897/", want: true},
		{raw: "http://127.0.0.1:7897/#frag", want: false},
		{raw: "ftp://127.0.0.1:7897", want: false},
		{raw: "http://", want: false},
		{raw: "http://127.0.0.1:0", want: false},
		{raw: "http://127.0.0.1:7897/\x01", want: false},
	}
	for _, tc := range cases {
		parsed, err := ParseUpstreamProxy(tc.raw)
		if tc.want && (err != nil || (tc.raw != "" && parsed == nil)) {
			t.Errorf("ParseUpstreamProxy(%q) = %v, %v; want valid", tc.raw, parsed, err)
		}
		if !tc.want && err == nil {
			t.Errorf("ParseUpstreamProxy(%q) accepted invalid proxy", tc.raw)
		}
	}
}

func TestNetworkPolicyBlocksInternalHostnames(t *testing.T) {
	policy := NetworkPolicy{AllowedPorts: map[int]bool{80: true, 443: true}}
	for _, raw := range []string{
		"http://localhost/",
		"http://LOCALHOST./",
		"http://a.local/",
		"http://b.internal/",
		"http://c.localdomain./",
	} {
		if _, err := policy.ValidateURL(raw); err == nil {
			t.Errorf("ValidateURL(%q) accepted internal hostname", raw)
		}
	}
}

type fakeUpstreamMode int

const (
	fakeUpstreamDefault fakeUpstreamMode = iota
	fakeUpstreamRedirect
	fakeUpstreamRejectConnect
)

type fakeUpstreamProxy struct {
	server   *httptest.Server
	requests atomic.Int64
}

func newFakeUpstreamProxy(t *testing.T, mode fakeUpstreamMode) *fakeUpstreamProxy {
	t.Helper()
	fake := &fakeUpstreamProxy{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.requests.Add(1)
		if r.Method == http.MethodConnect {
			if mode == fakeUpstreamRejectConnect {
				http.Error(w, "denied", http.StatusForbidden)
				return
			}
			target := r.Host
			upstream, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				http.Error(w, "dial target failed", http.StatusBadGateway)
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				_ = upstream.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			client, _, err := hijacker.Hijack()
			if err != nil {
				_ = upstream.Close()
				http.Error(w, "hijack failed", http.StatusInternalServerError)
				return
			}
			_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go relay(client, upstream)
			return
		}
		if mode == fakeUpstreamRedirect && r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("upstream-http-ok"))
	}))
	server.Start()
	fake.server = server
	t.Cleanup(server.Close)
	return fake
}

func (f *fakeUpstreamProxy) URL(t *testing.T) *url.URL {
	t.Helper()
	parsed, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func (f *fakeUpstreamProxy) assertCount(t *testing.T, want int64) {
	t.Helper()
	if got := f.requests.Load(); got != want {
		t.Fatalf("upstream request count = %d, want %d", got, want)
	}
}

func proxyClient(t *testing.T, proxyURL *url.URL, tlsInsecure bool) *http.Client {
	t.Helper()
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	if tlsInsecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // test-local certificate
	}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

func TestSSRFProxyCascadesHTTPToUpstreamProxy(t *testing.T) {
	fake := newFakeUpstreamProxy(t, fakeUpstreamDefault)
	policy := NetworkPolicy{
		AllowedPorts:  map[int]bool{80: true, 443: true},
		UpstreamProxy: fake.URL(t),
	}
	proxy, err := newSSRFProxy(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := proxyClient(t, mustParseURL(t, proxy.proxyURL()), false)
	response, err := client.Get("http://example.com/")
	if err != nil {
		t.Fatalf("HTTP through upstream: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || string(body) != "upstream-http-ok" {
		t.Fatalf("response = %d %q", response.StatusCode, body)
	}
	fake.assertCount(t, 1)
}

func TestSSRFProxyCascadesHTTPSConnectToUpstreamProxy(t *testing.T) {
	fake := newFakeUpstreamProxy(t, fakeUpstreamDefault)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("connect-ok"))
	}))
	defer target.Close()
	targetURL := mustParseURL(t, target.URL)
	targetPort, _ := strconv.Atoi(targetURL.Port())
	policy := NetworkPolicy{
		AllowedPorts:     map[int]bool{80: true, 443: true, targetPort: true},
		AllowPrivateHost: true,
		UpstreamProxy:    fake.URL(t),
	}
	proxy, err := newSSRFProxy(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := proxyClient(t, mustParseURL(t, proxy.proxyURL()), true)
	response, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("HTTPS CONNECT through upstream: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || string(body) != "connect-ok" {
		t.Fatalf("response = %d %q", response.StatusCode, body)
	}
	fake.assertCount(t, 1)
}

func TestSSRFProxyBlocksInternalTargetsBeforeUpstream(t *testing.T) {
	fake := newFakeUpstreamProxy(t, fakeUpstreamDefault)
	policy := NetworkPolicy{
		AllowedPorts:  map[int]bool{80: true, 443: true},
		UpstreamProxy: fake.URL(t),
	}
	proxy, err := newSSRFProxy(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := proxyClient(t, mustParseURL(t, proxy.proxyURL()), false)
	cases := []string{
		"http://127.0.0.1/",
		"http://169.254.169.254/latest/meta-data",
		"http://localhost/",
		"http://a.local/",
		"http://b.internal/",
		"http://example.com:8080/",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			fake.requests.Store(0)
			response, err := client.Get(raw)
			if err != nil {
				t.Fatalf("Get(%q): %v", raw, err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusForbidden {
				t.Fatalf("Get(%q) status = %d, want 403", raw, response.StatusCode)
			}
			if response.Header.Get("X-Otonashi-SSRF-Blocked") != "1" {
				t.Fatalf("Get(%q) missing SSRF blocked header", raw)
			}
			fake.assertCount(t, 0)
		})
	}
}

func TestSSRFProxyBlocksRedirectTargetBeforeUpstream(t *testing.T) {
	fake := newFakeUpstreamProxy(t, fakeUpstreamRedirect)
	policy := NetworkPolicy{
		AllowedPorts:  map[int]bool{80: true, 443: true},
		UpstreamProxy: fake.URL(t),
	}
	proxy, err := newSSRFProxy(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := proxyClient(t, mustParseURL(t, proxy.proxyURL()), false)
	response, err := client.Get("http://example.com/redirect")
	if err != nil {
		t.Fatalf("redirect request: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("redirect target status = %d, want 403", response.StatusCode)
	}
	if response.Header.Get("X-Otonashi-SSRF-Blocked") != "1" {
		t.Fatal("redirect target missing SSRF blocked header")
	}
	// The first hop must reach the upstream; the internal redirect hop must be
	// rejected locally and never be sent to the upstream.
	fake.assertCount(t, 1)
}

func TestSSRFProxyUpstreamConnectFailureIsBadGateway(t *testing.T) {
	fake := newFakeUpstreamProxy(t, fakeUpstreamRejectConnect)
	policy := NetworkPolicy{
		AllowedPorts:     map[int]bool{80: true, 443: true},
		AllowPrivateHost: true,
		UpstreamProxy:    fake.URL(t),
	}
	proxy, err := newSSRFProxy(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	client := proxyClient(t, mustParseURL(t, proxy.proxyURL()), true)
	_, err = client.Get("https://example.com/")
	if err == nil {
		t.Fatal("expected failed CONNECT to surface as a client error")
	}
	fake.assertCount(t, 1)
}

func TestWebpageServiceParsesUpstreamProxy(t *testing.T) {
	service := newWebpageService(context.Background(), WebpageServiceConfig{
		AllowedPorts:  []int{80, 443},
		UpstreamProxy: "http://127.0.0.1:7897",
	}, nil)
	if service.configErr != nil {
		t.Fatalf("configErr = %v", service.configErr)
	}
	if service.policy.UpstreamProxy == nil || service.policy.UpstreamProxy.String() != "http://127.0.0.1:7897" {
		t.Fatalf("policy upstream proxy = %v", service.policy.UpstreamProxy)
	}
}

func TestWebpageServiceRejectsInvalidUpstreamProxyAtStart(t *testing.T) {
	service := newWebpageService(context.Background(), WebpageServiceConfig{
		AllowedPorts:  []int{80, 443},
		UpstreamProxy: "ftp://127.0.0.1:7897",
	}, nil)
	err := service.Start()
	if err == nil || !strings.Contains(err.Error(), "invalid webpage upstream proxy") {
		t.Fatalf("Start() error = %v, want invalid upstream proxy", err)
	}
	if service.ready.Load() {
		t.Fatal("service became ready with an invalid proxy")
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
