package app

import (
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"unicode"
)

const noBrowserEnv = "OTONASHI_NO_BROWSER"

var (
	// Test seams: unit tests stub the platform selection and command runner
	// without ever spawning a real browser.
	openBrowserGOOS = runtime.GOOS
	openBrowserRun  = defaultBrowserRun
)

func defaultBrowserRun(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// browserURLAllowed accepts only plain http URLs whose host is loopback
// (localhost, 127.0.0.0/8 or ::1) with an explicit valid port. The one-time
// login code lives in the URL fragment, so queries and fragments are allowed;
// HTTPS, credentials, other schemes, non-loopback hosts and whitespace or
// control characters are rejected.
func browserURLAllowed(raw string) bool {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Opaque != "" || parsed.User != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	portText := parsed.Port()
	if portText == "" {
		return false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return false
	}
	return true
}

// browserOpenDisabled reports the explicit operator/test opt-out.
func browserOpenDisabled() bool {
	return strings.TrimSpace(os.Getenv(noBrowserEnv)) == "1"
}

// openBrowserURL validates target and opens it with the platform default
// browser. OTONASHI_NO_BROWSER=1 skips the launch entirely.
func openBrowserURL(target string) error {
	if browserOpenDisabled() {
		return nil
	}
	if !browserURLAllowed(target) {
		return errors.New("open browser: url is not an allowed loopback http URL")
	}
	switch openBrowserGOOS {
	case "windows":
		return openBrowserRun("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		return openBrowserRun("open", target)
	default:
		return openBrowserRun("xdg-open", target)
	}
}
