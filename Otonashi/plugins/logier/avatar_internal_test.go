package logier

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func avatarTestProvider(t *testing.T, fields map[string]any) AvatarProvider {
	t.Helper()
	provider := NewIllustrationProvider(IllustrationOptions{
		ConfigFor: func(int64, int64) sdk.ConfigView {
			return illustrationView(t, fields)
		},
	})
	t.Cleanup(func() {
		if err := provider.(interface{ Close() error }).Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	avatars, ok := provider.(AvatarProvider)
	if !ok {
		t.Fatal("shared illustration provider does not implement AvatarProvider")
	}
	return avatars
}

// TestGroupAvatarProviderGatesBeforeAnyNetwork covers the offline branches of
// the optional group provider: a closed switch and a non-positive group id both
// fail before the shared fetcher could issue a request.
func TestGroupAvatarProviderGatesBeforeAnyNetwork(t *testing.T) {
	provider := avatarTestProvider(t, map[string]any{"avatar_enabled": false})
	groupProvider, ok := provider.(GroupAvatarProvider)
	if !ok {
		t.Fatal("the shared provider does not implement GroupAvatarProvider")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := groupProvider.GroupAvatar(ctx, GroupAvatarRequest{AccountID: 10, GroupID: 200}); !errors.Is(err, errAvatarUnavailable) {
		t.Fatalf("disabled switch error = %v, want errAvatarUnavailable", err)
	}
	enabled := avatarTestProvider(t, map[string]any{"avatar_enabled": true})
	enabledGroup, ok := enabled.(GroupAvatarProvider)
	if !ok {
		t.Fatal("the shared provider does not implement GroupAvatarProvider")
	}
	if _, err := enabledGroup.GroupAvatar(ctx, GroupAvatarRequest{AccountID: 10, GroupID: 0}); !errors.Is(err, errAvatarUnavailable) {
		t.Fatalf("zero group error = %v, want errAvatarUnavailable", err)
	}
}

func TestAvatarProviderOnlyRequiresAvatarSwitchAndPublicPolicy(t *testing.T) {
	picture := illustrationPNG(t, 32, 32, color.RGBA{R: 40, G: 120, B: 230, A: 255})
	for _, test := range []struct {
		name           string
		avatarEnabled  bool
		remote         bool
		allowPrivate   bool
		wantRequests   int32
		wantSuccessful bool
	}{
		// The remote-illustration switch must not gate the qlogo/avatar path:
		// built-in or local galleries can still request a real avatar.
		{name: "avatar enabled with remote illustrations off", avatarEnabled: true, remote: false, allowPrivate: true, wantRequests: 1, wantSuccessful: true},
		{name: "avatar disabled", avatarEnabled: false, remote: true, allowPrivate: true, wantRequests: 0},
		{name: "private host denied", avatarEnabled: true, remote: true, allowPrivate: false, wantRequests: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(picture)
			}))
			defer server.Close()
			avatars := avatarTestProvider(t, map[string]any{
				"remote_enabled": test.remote, "avatar_enabled": test.avatarEnabled,
				"allow_private_hosts": test.allowPrivate,
				"avatar_source":       server.URL + "/avatar/{user_id}.png",
			})
			image, err := avatars.Avatar(context.Background(), AvatarRequest{UserID: 42})
			if test.wantSuccessful {
				if err != nil {
					t.Fatalf("Avatar() error = %v", err)
				}
				if !bytes.Equal(image.Data, picture) {
					t.Fatal("Avatar() returned different bytes")
				}
			} else if err == nil {
				t.Fatal("Avatar() unexpectedly succeeded")
			}
			if got := requests.Load(); got != test.wantRequests {
				t.Fatalf("HTTP requests = %d, want %d", got, test.wantRequests)
			}
		})
	}
}

func TestAvatarProviderUsesSingleFlightAndCache(t *testing.T) {
	picture := illustrationPNG(t, 32, 32, color.RGBA{R: 40, G: 120, B: 230, A: 255})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/avatar/42.png" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(picture)
	}))
	defer server.Close()
	avatars := avatarTestProvider(t, map[string]any{
		"remote_enabled": true, "avatar_enabled": true, "allow_private_hosts": true,
		"avatar_source": server.URL + "/avatar/{user_id}.png",
	})

	const callers = 8
	start := make(chan struct{})
	errs := make(chan error, callers)
	var wait sync.WaitGroup
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			image, err := avatars.Avatar(context.Background(), AvatarRequest{UserID: 42})
			if err == nil && !bytes.Equal(image.Data, picture) {
				t.Error("Avatar() returned different bytes")
			}
			errs <- err
		}()
	}
	close(start)
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Avatar() error = %v", err)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("concurrent HTTP requests = %d, want 1", got)
	}
	if _, err := avatars.Avatar(context.Background(), AvatarRequest{UserID: 42}); err != nil {
		t.Fatalf("cached Avatar() error = %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("cached HTTP requests = %d, want 1", got)
	}
}

func TestAvatarProviderRejectsTemplateWithoutUserPlaceholder(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	avatars := avatarTestProvider(t, map[string]any{
		"remote_enabled": true, "avatar_enabled": true, "allow_private_hosts": true,
		"avatar_source": server.URL + "/fixed.png",
	})
	if _, err := avatars.Avatar(context.Background(), AvatarRequest{UserID: 42}); err == nil {
		t.Fatal("Avatar() unexpectedly accepted a shared fixed avatar")
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("HTTP requests = %d, want 0", got)
	}
}
