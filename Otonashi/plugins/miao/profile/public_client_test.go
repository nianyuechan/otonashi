package profile

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// TestDefaultPublicProfileClientIsHardened pins the fallback client that is used
// when Options.HTTPClient is nil: the shared pooled transport, the five-hop
// redirect guard and the profile-specific whole-request timeout.
func TestDefaultPublicProfileClientIsHardened(t *testing.T) {
	client := defaultPublicProfileClient()
	if client.Timeout != publicProfileTimeout {
		t.Fatalf("timeout = %v, want %v", client.Timeout, publicProfileTimeout)
	}
	if client.CheckRedirect == nil {
		t.Fatal("default public profile client has no redirect guard")
	}
	if client.Transport == nil {
		t.Fatal("default public profile client has no transport")
	}

	chain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remaining, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if remaining <= 0 {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/?n=%d", remaining-1), http.StatusFound)
	}))
	defer chain.Close()
	allowed, err := client.Get(chain.URL + "/?n=4")
	if err != nil {
		t.Fatalf("four hops were rejected: %v", err)
	}
	allowed.Body.Close()
	if _, err := client.Get(chain.URL + "/?n=5"); err == nil {
		t.Fatal("a sixth hop was allowed")
	}

	provider := NewPublicProvider(PublicProviderOptions{Source: "enka"})
	if provider == nil {
		t.Fatal("NewPublicProvider returned nil")
	}
	if _, ok := provider.(*publicProvider); !ok {
		t.Fatalf("provider type = %T", provider)
	}
	if got := provider.(*publicProvider).client.Timeout; got != publicProfileTimeout {
		t.Fatalf("provider client timeout = %v", got)
	}
	_ = time.Second
}
