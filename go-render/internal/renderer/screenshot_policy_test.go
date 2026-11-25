package renderer

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestFastPNGOnlyForLargeDocuments pins the encoder switch to the request
// shape it was measured for. The shipped help card (~3.1 MB of inline art)
// takes the fast encoder; only very small documents stay on the size-oriented
// encoder. Sign/fortune cards (about 57-60 KB of HTML) are above the threshold
// since 2026-11-19, which is what the end-to-end measurement supports.
func TestFastPNGOnlyForLargeDocuments(t *testing.T) {
	cases := []struct {
		name string
		html int
		want bool
	}{
		{"empty", 0, false},
		{"tiny-card", 4 << 10, false},
		{"sign-card", 60 << 10, true},
		{"just-below-threshold", fastPNGHTMLBytes - 1, false},
		{"threshold", fastPNGHTMLBytes, true},
		{"help-card", 3111104, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fastPNGForHTML(tc.html); got != tc.want {
				t.Fatalf("fastPNGForHTML(%d) = %v, want %v", tc.html, got, tc.want)
			}
		})
	}
}

func TestCaptureScreenshotBudgetFallback(t *testing.T) {
	const budget = 8 << 20
	var normalCaptureFailure = errors.New("normal capture failed")
	tests := []struct {
		name       string
		fastBytes  int
		normalErr  error
		canceledAt int
		wantBytes  int
		wantCalls  int
		wantErr    error
	}{
		{name: "below budget", fastBytes: budget - 1, wantBytes: budget - 1, wantCalls: 1},
		{name: "exact budget", fastBytes: budget, wantBytes: budget, wantCalls: 1},
		{name: "over budget normal fits", fastBytes: budget + 1, wantBytes: budget - 1, wantCalls: 2},
		{name: "normal also over budget", fastBytes: budget + 1, wantBytes: budget + 2, wantCalls: 2},
		{name: "normal capture fails", fastBytes: budget + 1, normalErr: normalCaptureFailure, wantCalls: 2, wantErr: normalCaptureFailure},
		{name: "fast capture fails", fastBytes: budget + 1, wantCalls: 1, wantErr: context.Canceled},
		{name: "no caller budget", fastBytes: budget + 1, wantBytes: budget + 1, wantCalls: 1},
		{name: "ordinary HTML", fastBytes: budget + 1, wantBytes: budget + 1, wantCalls: 1},
		{name: "canceled before fallback", fastBytes: budget + 1, canceledAt: 1, wantCalls: 1, wantErr: context.Canceled},
		{name: "canceled during fallback", fastBytes: budget + 1, canceledAt: 2, wantCalls: 2, wantErr: context.Canceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			maxBytes := budget
			if tc.name == "no caller budget" {
				maxBytes = 0
			}
			htmlBytes := fastPNGHTMLBytes
			if tc.name == "ordinary HTML" {
				htmlBytes--
			}
			got, err := captureScreenshot(ctx, htmlBytes, maxBytes, func(ctx context.Context, fast bool) ([]byte, error) {
				calls++
				wantFast := tc.name != "ordinary HTML"
				if calls == 1 && fast != wantFast {
					t.Fatalf("first capture fast = %v, want %v", fast, wantFast)
				}
				if calls > 1 && fast {
					t.Fatal("fallback capture used the fast encoder")
				}
				if calls == tc.canceledAt {
					cancel()
				}
				if calls == 1 {
					if tc.name == "fast capture fails" {
						return nil, context.Canceled
					}
					return make([]byte, tc.fastBytes), nil
				}
				if tc.normalErr != nil {
					return nil, tc.normalErr
				}
				return make([]byte, tc.wantBytes), nil
			})
			if calls != tc.wantCalls {
				t.Fatalf("captures = %d, want %d", calls, tc.wantCalls)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && len(got) != tc.wantBytes {
				t.Fatalf("image bytes = %d, want %d", len(got), tc.wantBytes)
			}
		})
	}
}

func TestCaptureScreenshotFallbackKeepsOriginalDeadlineContext(t *testing.T) {
	const budget = 8 << 20
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	wantDeadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("test context has no deadline")
	}
	calls := 0
	_, err := captureScreenshot(ctx, fastPNGHTMLBytes, budget, func(gotCtx context.Context, fast bool) ([]byte, error) {
		calls++
		if gotCtx != ctx {
			t.Fatalf("capture %d received a different context", calls)
		}
		deadline, ok := gotCtx.Deadline()
		if !ok || !deadline.Equal(wantDeadline) {
			t.Fatalf("capture %d deadline = %v, %v; want %v", calls, deadline, ok, wantDeadline)
		}
		if calls == 1 {
			if !fast {
				t.Fatal("first capture did not use fast encoding")
			}
			return make([]byte, budget+1), nil
		}
		if fast {
			t.Fatal("fallback capture used the fast encoder")
		}
		<-gotCtx.Done()
		return []byte("late normal PNG"), nil
	})
	if calls != 2 {
		t.Fatalf("captures = %d, want one fast capture and one fallback", calls)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("fallback error = %v, want original request deadline", err)
	}
}
