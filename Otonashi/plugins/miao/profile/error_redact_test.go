package profile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestProfileErrorDetailKeepsClassAndRedactsIdentifiers(t *testing.T) {
	for _, test := range []struct {
		name      string
		err       error
		secrets   []string
		want      []string
		forbidden []string
	}{
		{
			name: "http status",
			err:  &publicSourceError{source: "homo", status: 429, retryable: true, err: errors.New("unexpected HTTP status 429")},
			want: []string{"public profile source homo", "429"},
		},
		{
			name: "url timeout",
			err: &publicSourceError{source: "enkaHSR", err: &url.Error{
				Op:  "Get",
				URL: "https://enka.network/api/hsr/uid/100000001?token=secret-token",
				Err: context.DeadlineExceeded,
			}},
			want:      []string{"public profile source enkaHSR", "timed out"},
			forbidden: []string{"100000001", "enka.network", "secret-token", "https://"},
		},
		{
			name: "connect failure",
			err: &publicSourceError{source: "mgg", err: &net.OpError{
				Op: "dial", Net: "tcp", Err: errors.New("connection refused"),
			}},
			want: []string{"public profile source mgg", "network failure"},
		},
		{
			name: "local path",
			err: fmt.Errorf("convert profile: %w", &os.PathError{
				Op:   "open",
				Path: `C:\Users\example\Agent\音无\data\farm.json`,
				Err:  errors.New("file not found"),
			}),
			want:      []string{"<local-path>", "file not found"},
			forbidden: []string{`D:\`, "音无"},
		},
		{
			name: "joined sources",
			err: errors.Join(
				&publicSourceError{source: "homo", status: 502, err: errors.New("unexpected HTTP status 502")},
				&publicSourceError{source: "enkaHSR", err: errors.New("response exceeds 8 MiB")},
			),
			want: []string{"homo", "502", "enkaHSR", "response exceeds 8 MiB"},
		},
		{
			name:      "bare text with uid url and query",
			err:       errors.New("request https://api.mihomo.me/sr_info/100000001?token=abc failed for 100000001"),
			secrets:   []string{"100000001"},
			want:      []string{"https://api.mihomo.me/<redacted>", "<redacted>"},
			forbidden: []string{"100000001", "token=abc"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := profileErrorDetail(test.err, test.secrets...)
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Fatalf("detail %q misses %q", got, want)
				}
			}
			for _, forbidden := range test.forbidden {
				if strings.Contains(got, forbidden) {
					t.Fatalf("detail %q leaks %q", got, forbidden)
				}
			}
		})
	}
}

func TestProfileDetailLoadFailureLogsSanitizedUpstreamError(t *testing.T) {
	const commandUID = "100000001"
	for _, test := range []struct {
		name string
		err  error
		want []string
	}{
		{
			name: "http 429",
			err:  &publicSourceError{source: "homo", status: 429, retryable: true, err: errors.New("unexpected HTTP status 429")},
			want: []string{"miao profile load failed", "source homo", "429"},
		},
		{
			name: "http 502",
			err:  &publicSourceError{source: "enkaHSR", status: 502, retryable: true, err: errors.New("unexpected HTTP status 502")},
			want: []string{"miao profile load failed", "source enkaHSR", "502"},
		},
		{
			name: "url timeout",
			err: &publicSourceError{source: "enkaHSR", err: &url.Error{
				Op:  "Get",
				URL: "https://enka.network/api/hsr/uid/" + commandUID + "?token=secret-token",
				Err: context.DeadlineExceeded,
			}},
			want: []string{"miao profile load failed", "source enkaHSR", "timed out"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			provider := &profileDetailTestProvider{err: test.err}
			router, store, renderer := newProfileDetailHarnessWithOptions(t, provider, Options{
				Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
			})
			sender := &profileTestSender{}
			result, err := router.handlers["miao.profile.detail"](context.Background(), &sdk.Context{
				Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#雷电将军面板" + commandUID)}},
				Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
				Sender:  sender, Render: renderer, Store: store,
			})
			if err != nil || result != sdk.Stop {
				t.Fatalf("result=%v error=%v", result, err)
			}
			text := logs.String()
			for _, want := range test.want {
				if !strings.Contains(text, want) {
					t.Fatalf("log %q misses %q", text, want)
				}
			}
			for _, forbidden := range []string{commandUID, "https://", "enka.network", "secret-token", "雷电将军"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("log %q leaks %q", text, forbidden)
				}
			}
			reply := profileOutgoingText(sender)
			if !strings.Contains(reply, "橱窗") || strings.Contains(reply, "source") {
				t.Fatalf("reply = %q, want the short user guide", reply)
			}
		})
	}
}
