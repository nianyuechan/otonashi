package control

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/internal/control/ui"
)

// Static assets are compile-time bytes with stable URLs. Both the index and the
// assets are revalidated before every use so an updated binary is visible on a
// normal refresh; ETag/304 keeps unchanged assets cheap to revalidate. The
// control plane is loopback-only, so the extra conditional request is negligible
// and a non-zero max-age would let browsers skip the ETag check entirely.
const (
	indexCacheControl  = "no-cache"
	assetCacheControl  = "no-cache"
	staticContentType  = "Content-Type"
	staticETag         = "ETag"
	staticCacheControl = "Cache-Control"
)

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	serveEmbedded(w, r, ui.Index(), indexCacheControl)
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	asset, ok := ui.AssetByName(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	serveEmbedded(w, r, asset, assetCacheControl)
}

func serveEmbedded(w http.ResponseWriter, r *http.Request, asset ui.Asset, cacheControl string) {
	w.Header().Set(staticContentType, asset.ContentType)
	w.Header().Set(staticCacheControl, cacheControl)
	w.Header().Set(staticETag, asset.ETag)
	if etagMatches(r.Header.Get("If-None-Match"), asset.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(asset.Body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(asset.Body)
	}
}

// etagMatches accepts the exact tag, a weak form of it and the wildcard. The
// embedded set is immutable for a running process, so there is no need to
// compare multiple candidate representations.
func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || candidate == etag || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}
