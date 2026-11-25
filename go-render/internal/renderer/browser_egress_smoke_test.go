package renderer

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

// egressProbeHTML exercises the three ways a page can reach the network:
// an image GET, a WebSocket handshake opened by the page, and a WebSocket
// handshake opened from a dedicated worker. The worker case is the one that
// page-level CDP interception cannot see.
func egressProbeHTML(serverURL string) string {
	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/probe-ws"
	workerSource := fmt.Sprintf(`let socket;
try { socket = new WebSocket(%q) } catch (error) { postMessage("error") }
socket.onopen = () => { postMessage("open"); socket.close() }
socket.onerror = () => postMessage("error")
socket.onclose = () => postMessage("closed")`, wsURL)
	return fmt.Sprintf(`<!doctype html><html><body><p>egress probe</p><script>
const settle = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const workerSource = %q;
const attempts = [
  new Promise((resolve) => {
    const image = new Image();
    image.onload = image.onerror = resolve;
    image.src = %q;
    document.body.appendChild(image);
  }),
  new Promise((resolve) => {
    let socket;
    try { socket = new WebSocket(%q) } catch (error) { resolve(); return }
    socket.onopen = () => { socket.close(); resolve() };
    socket.onerror = resolve;
    socket.onclose = resolve;
  }),
  new Promise((resolve) => {
    try {
      const worker = new Worker(URL.createObjectURL(new Blob([workerSource], {type: "text/javascript"})));
      worker.onmessage = () => resolve();
    } catch (error) { resolve(); }
  }),
];
Promise.race([Promise.all(attempts), settle(5000)]).then(() => {
  const marker = document.createElement("div");
  marker.id = "probe-done";
  marker.textContent = "done";
  document.body.appendChild(marker);
});
</script></body></html>`, workerSource, serverURL+"/probe-http", wsURL)
}

func TestChromedpEgressRealBrowser(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the real-browser egress regression")
	}

	for _, allowNetwork := range []bool{false, true} {
		allowNetwork := allowNetwork
		t.Run(fmt.Sprintf("allow_network_%v", allowNetwork), func(t *testing.T) {
			var httpHits, wsHits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/probe-http":
					httpHits.Add(1)
				case "/probe-ws":
					wsHits.Add(1)
				}
				// The server deliberately refuses every request. A hit is
				// evidence that the request left the browser; it never proves
				// a WebSocket session was established.
				http.Error(w, "controlled local egress probe", http.StatusBadRequest)
			}))
			defer server.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			browser, err := newChromedpBrowser(ctx, executable, EgressPolicy{AllowNetwork: allowNetwork}, []chromedp.ExecAllocatorOption{
				// Test-only isolation: Edge's Local Network Access checks also
				// block the allow-network control from reaching the local
				// httptest server, which previously made the control meaningless.
				chromedp.Flag("disable-features", "LocalNetworkAccessChecks,LocalNetworkAccessChecksWebSockets"),
			})
			if err != nil {
				t.Fatalf("start browser: %v", err)
			}
			defer func() {
				if err := browser.Close(); err != nil {
					t.Errorf("close browser: %v", err)
				}
			}()
			page, err := browser.NewPage(ctx)
			if err != nil {
				t.Fatalf("create page: %v", err)
			}
			defer page.Close()

			req := api.Request{
				HTML: egressProbeHTML(server.URL),
				Options: api.Options{
					Width:        320,
					Height:       200,
					TimeoutMS:    20000,
					WaitUntil:    api.WaitDOMContentLoaded,
					WaitSelector: "#probe-done",
				},
			}
			if err := req.Validate(25 * time.Second); err != nil {
				t.Fatalf("validate request: %v", err)
			}
			image, err := page.Render(ctx, req)
			if err != nil {
				t.Fatalf("render egress probe: %v", err)
			}
			if _, err := png.DecodeConfig(bytes.NewReader(image)); err != nil {
				t.Fatalf("render output is not a PNG: %v", err)
			}

			// The marker above is appended only after every probe settles or
			// the bounded 5s wait expires. Give any late network failure event
			// a short quiet window before taking the final count, still bounded.
			deadline := time.Now().Add(2 * time.Second)
			lastHTTP, lastWS := httpHits.Load(), wsHits.Load()
			for time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
				if httpHits.Load() == lastHTTP && wsHits.Load() == lastWS {
					break
				}
				lastHTTP, lastWS = httpHits.Load(), wsHits.Load()
			}
			t.Logf("AllowNetwork=%v HTTP hits=%d WebSocket handshake hits=%d", allowNetwork, httpHits.Load(), wsHits.Load())

			if !allowNetwork {
				if httpHits.Load() != 0 || wsHits.Load() != 0 {
					t.Fatalf("default egress policy let a request reach the local server: http=%d ws=%d", httpHits.Load(), wsHits.Load())
				}
				return
			}
			if httpHits.Load() != 1 {
				t.Fatalf("allow-network control: image GET hits = %d, want 1", httpHits.Load())
			}
			if wsHits.Load() != 2 {
				t.Fatalf("allow-network control: WebSocket handshake hits = %d, want 2 (page + worker)", wsHits.Load())
			}
		})
	}
}

// TestChromedpInlineCardStillRenders guards the data:/about:/blob: paths that
// the egress isolation must never break. It runs under the default deny policy.
func TestChromedpInlineCardStillRenders(t *testing.T) {
	executable := os.Getenv("RENDER_SMOKE_CHROMIUM")
	if executable == "" {
		t.Skip("set RENDER_SMOKE_CHROMIUM to run the inline-card regression")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	browser, err := NewChromedpBrowser(ctx, executable)
	if err != nil {
		t.Fatalf("start browser: %v", err)
	}
	defer browser.Close()
	page, err := browser.NewPage(ctx)
	if err != nil {
		t.Fatalf("create page: %v", err)
	}
	defer page.Close()

	const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	const cardHTML = `<!doctype html><html><head><style>
html,body{margin:0;background:#101820;color:#f2f4f8;font:16px sans-serif}
#card{width:320px;height:200px;box-sizing:border-box;padding:16px;border:2px solid #5ad}
</style></head><body><div id="card"><p>inline card</p>
<img id="data-img" src="data:image/png;base64,` + onePixelPNG + `">
<img id="blob-img" width="1" height="1">
</div>
<script>
const results = {data: false, blob: false};
const dataImage = document.getElementById("data-img");
results.data = dataImage.naturalWidth > 0;
const blobURL = URL.createObjectURL(new Blob([
  '<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><rect width="4" height="4" fill="#0f0"/></svg>'
], {type: "image/svg+xml"}));
const blobImage = document.getElementById("blob-img");
let finished = false;
blobImage.onload = () => { results.blob = blobImage.naturalWidth > 0; finish(); };
blobImage.onerror = finish;
blobImage.src = blobURL;
function finish() {
  if (finished) return;
  finished = true;
  const ready = document.createElement("p");
  ready.id = "ready";
  ready.textContent = "data=" + results.data + " blob=" + results.blob;
  document.getElementById("card").appendChild(ready);
}
setTimeout(finish, 2500);
</script></body></html>`

	req := api.Request{
		HTML: cardHTML,
		Options: api.Options{
			Width:        320,
			Height:       200,
			TimeoutMS:    15000,
			WaitUntil:    api.WaitDOMContentLoaded,
			WaitSelector: "#ready",
		},
	}
	if err := req.Validate(20 * time.Second); err != nil {
		t.Fatalf("validate request: %v", err)
	}
	image, err := page.Render(ctx, req)
	if err != nil {
		t.Fatalf("render inline card: %v", err)
	}
	decoded, err := png.DecodeConfig(bytes.NewReader(image))
	if err != nil {
		t.Fatalf("inline card is not a PNG: %v", err)
	}
	if decoded.Width != 320 || decoded.Height != 200 {
		t.Fatalf("inline card dimensions = %dx%d, want 320x200", decoded.Width, decoded.Height)
	}
	text, err := chromedp.Run(page.(*chromedpPage).ctx, chromedp.Text("#ready"))
	if err != nil {
		t.Fatalf("read inline card status: %v", err)
	}
	if !strings.Contains(text, "data=true") || !strings.Contains(text, "blob=true") {
		t.Fatalf("inline card data/blob status = %q, want both loaded", text)
	}
	t.Logf("inline card rendered under denied egress: bytes=%d dimensions=%dx%d status=%q", len(image), decoded.Width, decoded.Height, text)
}
