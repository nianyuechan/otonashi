package app

import (
	"errors"
	"reflect"
	"testing"
)

func TestBrowserURLAllowedWhitelist(t *testing.T) {
	allowed := []string{
		"http://127.0.0.1:6060/#code=abc_DEF-123",
		"http://127.0.0.1:6060/",
		"http://127.0.0.2:6060/",
		"http://localhost:6060/#code=one-time",
		"http://localhost:18080/setup?x=1#code=z",
		"http://127.0.0.1:1/#code=x",
		"http://[::1]:6060/#code=abc",
	}
	for _, target := range allowed {
		if !browserURLAllowed(target) {
			t.Fatalf("browserURLAllowed(%q) = false, want true", target)
		}
	}
	rejected := []string{
		"",
		"http://127.0.0.1/",
		"http://localhost/",
		"https://127.0.0.1:6060/",
		"http://127.0.0.1.evil.example:6060/",
		"http://localhost.evil.example:6060/",
		"http://user:pass@127.0.0.1:6060/",
		"http://127.0.0.1:0/",
		"http://127.0.0.1:70000/",
		"http://127.0.0.1:abc/",
		"http://127.0.0.1:6060/a b",
		"http://127.0.0.1:6060/\n",
		" http://127.0.0.1:6060/",
		"file:///tmp/index.html",
		"javascript:alert(1)",
		"http://[2001:db8::1]:6060/",
		"http://[::2]:6060/",
		"//127.0.0.1:6060/",
	}
	for _, target := range rejected {
		if browserURLAllowed(target) {
			t.Fatalf("browserURLAllowed(%q) = true, want false", target)
		}
	}
}

func TestOpenBrowserURLPlatformCommands(t *testing.T) {
	t.Setenv(noBrowserEnv, "")
	target := "http://127.0.0.1:6060/#code=secret"

	cases := []struct {
		goos string
		want []string
	}{
		{"windows", []string{"rundll32", "url.dll,FileProtocolHandler", target}},
		{"darwin", []string{"open", target}},
		{"linux", []string{"xdg-open", target}},
	}
	for _, tc := range cases {
		t.Run(tc.goos, func(t *testing.T) {
			previousGOOS, previousRun := openBrowserGOOS, openBrowserRun
			t.Cleanup(func() {
				openBrowserGOOS, openBrowserRun = previousGOOS, previousRun
			})
			openBrowserGOOS = tc.goos
			var got []string
			openBrowserRun = func(name string, args ...string) error {
				got = append([]string{name}, args...)
				return nil
			}
			if err := openBrowserURL(target); err != nil {
				t.Fatalf("openBrowserURL() error = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("command = %v, want %v", got, tc.want)
			}

			got = nil
			if err := openBrowserURL("http://evil.example:6060/"); err == nil {
				t.Fatal("invalid URL was accepted")
			}
			if len(got) != 0 {
				t.Fatalf("invalid URL still ran command %v", got)
			}
		})
	}
}

func TestOpenBrowserURLSkipEnvAndFailure(t *testing.T) {
	previousGOOS, previousRun := openBrowserGOOS, openBrowserRun
	t.Cleanup(func() { openBrowserGOOS, openBrowserRun = previousGOOS, previousRun })
	openBrowserGOOS = "linux"
	calls := 0
	openBrowserRun = func(string, ...string) error {
		calls++
		return nil
	}

	t.Setenv(noBrowserEnv, "1")
	if err := openBrowserURL("http://127.0.0.1:6060/#code=x"); err != nil {
		t.Fatalf("OTONASHI_NO_BROWSER=1 returned error: %v", err)
	}
	if calls != 0 {
		t.Fatalf("OTONASHI_NO_BROWSER=1 still launched %d times", calls)
	}

	t.Setenv(noBrowserEnv, "0")
	if err := openBrowserURL("http://127.0.0.1:6060/#code=x"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("OTONASHI_NO_BROWSER=0 calls = %d, want 1", calls)
	}

	boom := errors.New("browser missing")
	openBrowserRun = func(string, ...string) error { return boom }
	if err := openBrowserURL("http://localhost:6060/#code=x"); !errors.Is(err, boom) {
		t.Fatalf("openBrowserURL() error = %v, want %v", err, boom)
	}
}
