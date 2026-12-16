package anime

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func calendarTestCertificate(t *testing.T, dnsName string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: dnsName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{dnsName},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("failed to append test certificate")
	}
	return certificate, pool
}

// TestCalendarClientUsesEnvironmentProxyEndToEnd proves the production client
// works through a local HTTP proxy: the request still targets the compile-time
// https://api.bgm.tv/calendar URL, CONNECT tunnels to a local TLS upstream, and
// the old loopback-rejecting dial/GotConn hooks are gone.
func TestCalendarClientUsesEnvironmentProxyEndToEnd(t *testing.T) {
	certificate, pool := calendarTestCertificate(t, "api.bgm.tv")
	var mu sync.Mutex
	var paths, accepts, agents, events []string
	var upstreamHits atomic.Int32
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		accepts = append(accepts, r.Header.Get("Accept"))
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, fixture)
	}))
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	upstream.StartTLS()
	defer upstream.Close()

	var connects sync.WaitGroup
	var connectHost string
	var connectErr error
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		events = append(events, fmt.Sprintf("proxy method=%s host=%s url=%s", r.Method, r.Host, r.URL.String()))
		mu.Unlock()
		if r.Method != http.MethodConnect {
			http.Error(w, "expected CONNECT", http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		connectHost = r.Host
		mu.Unlock()
		target, err := net.DialTimeout("tcp", upstream.Listener.Addr().String(), 3*time.Second)
		if err != nil {
			mu.Lock()
			connectErr = err
			mu.Unlock()
			http.Error(w, "upstream dial failed", http.StatusBadGateway)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			_ = target.Close()
			http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
			return
		}
		clientConn, buffered, err := hijacker.Hijack()
		if err != nil {
			_ = target.Close()
			return
		}
		if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
			_ = clientConn.Close()
			_ = target.Close()
			return
		}
		mu.Lock()
		events = append(events, "proxy tunnel established")
		mu.Unlock()
		connects.Add(2)
		go func() {
			defer connects.Done()
			defer target.Close()
			_, _ = io.Copy(target, buffered)
			_ = clientConn.Close()
		}()
		go func() {
			defer connects.Done()
			defer clientConn.Close()
			_, _ = io.Copy(clientConn, target)
			_ = target.Close()
		}()
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")

	client := calendarClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T", client.Transport)
	}
	if transport.Proxy == nil {
		t.Fatal("calendar client has no environment proxy hook")
	}
	transport.TLSClientConfig = &tls.Config{RootCAs: pool}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		connects.Wait()
	})

	p := New().(*plugin)
	p.client = client
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	data, err := p.today(t.Context(), now)
	text := formatText(data)
	if err != nil || !strings.Contains(text, "海边小镇　8.2 分") || !strings.Contains(text, "星空") {
		mu.Lock()
		snapshot := append([]string(nil), events...)
		mu.Unlock()
		t.Fatalf("today() = %q, %v events=%v upstreamHits=%d proxyURL=%s upstream=%s", text, err, snapshot, upstreamHits.Load(), proxy.URL, upstream.Listener.Addr().String())
	}

	mu.Lock()
	defer mu.Unlock()
	if connectErr != nil {
		t.Fatalf("proxy upstream dial: %v", connectErr)
	}
	if connectHost != "api.bgm.tv:443" {
		t.Fatalf("CONNECT host = %q, want api.bgm.tv:443 (request did not use the environment proxy)", connectHost)
	}
	if len(paths) != 1 || paths[0] != "/calendar" {
		t.Fatalf("upstream paths = %v, want [/calendar]", paths)
	}
	if accepts[0] != "application/json" {
		t.Fatalf("Accept = %q", accepts[0])
	}
	if agents[0] != "Otonashi/1.0 (calendar; github.com/nianyuechan/otonashi)" {
		t.Fatalf("User-Agent = %q", agents[0])
	}
}

func TestCalendarClientConfig(t *testing.T) {
	client := calendarClient()
	if client.Timeout != 8*time.Second {
		t.Fatalf("client timeout = %s, want 8s", client.Timeout)
	}
	if client.CheckRedirect == nil {
		t.Fatal("client has no redirect policy")
	}
	request := &http.Request{URL: mustParseURL(t, endpoint)}
	if err := client.CheckRedirect(request, nil); err == nil {
		t.Fatal("redirect policy accepted a request with no hop history")
	}
	if err := client.CheckRedirect(request, []*http.Request{{URL: mustParseURL(t, endpoint)}}); err == nil {
		t.Fatal("redirect policy accepted a redirect hop (must forbid every redirect)")
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T", client.Transport)
	}
	if transport.Proxy == nil {
		t.Fatal("transport must use the environment proxy hook")
	}
	if transport.DialContext == nil {
		t.Fatal("transport must use the standard dialer")
	}
	if transport.TLSHandshakeTimeout != 5*time.Second {
		t.Fatalf("TLSHandshakeTimeout = %s, want 5s", transport.TLSHandshakeTimeout)
	}
	if transport.ResponseHeaderTimeout != 6*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %s, want 6s", transport.ResponseHeaderTimeout)
	}
	if transport.MaxConnsPerHost != 2 || transport.MaxIdleConnsPerHost != 2 {
		t.Fatalf("connection pool limits = %d/%d, want 2/2", transport.MaxConnsPerHost, transport.MaxIdleConnsPerHost)
	}
	if transport.MaxResponseHeaderBytes != 32768 {
		t.Fatalf("MaxResponseHeaderBytes = %d, want 32768", transport.MaxResponseHeaderBytes)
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
