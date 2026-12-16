package config

import (
	"strings"
	"testing"
	"time"
)

func TestControlDefaultsAreDisabledAndLoopback(t *testing.T) {
	cfg := Default()
	if cfg.Control.Enabled {
		t.Fatal("control plane is enabled by default")
	}
	if cfg.Control.EffectiveListen() != DefaultControlListen {
		t.Fatalf("listen = %q", cfg.Control.EffectiveListen())
	}
	if cfg.Control.EffectiveSessionTTL() != DefaultControlSessionTTL {
		t.Fatalf("session ttl = %s", cfg.Control.EffectiveSessionTTL())
	}
	cfg.OneBot.AccessToken = "token"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled default rejected: %v", err)
	}
}

func TestControlValidation(t *testing.T) {
	t.Setenv(ControlTokenEnv, "")
	base := func() Config {
		cfg := Default()
		cfg.OneBot.AccessToken = "token"
		return cfg
	}

	enabledWithoutToken := base()
	enabledWithoutToken.Control.Enabled = true
	if err := enabledWithoutToken.Validate(); err == nil || !strings.Contains(err.Error(), "control.token") {
		t.Fatalf("missing token error = %v", err)
	}

	enabled := base()
	enabled.Control.Enabled = true
	enabled.Control.Token = "control-token"
	if err := enabled.Validate(); err != nil {
		t.Fatalf("valid control rejected: %v", err)
	}

	for name, listen := range map[string]string{
		"all interfaces": "0.0.0.0:6060",
		"ipv6 any":       "[::]:6060",
		"empty host":     ":6060",
	} {
		cfg := base()
		cfg.Control.Listen = listen
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s (%s) accepted", name, listen)
		}
	}

	badTTL := base()
	badTTL.Control.SessionTTL = 30 * time.Second
	if err := badTTL.Validate(); err == nil {
		t.Fatal("short session ttl accepted")
	}
	maxTTL := base()
	maxTTL.Control.SessionTTL = 168 * time.Hour
	if err := maxTTL.Validate(); err != nil {
		t.Fatalf("168h session ttl rejected: %v", err)
	}
	tooLong := base()
	tooLong.Control.SessionTTL = 169 * time.Hour
	if err := tooLong.Validate(); err == nil {
		t.Fatal("169h session ttl accepted")
	}

	master := base()
	master.Control.Listen = "localhost:6060"
	if err := master.Validate(); err != nil {
		t.Fatalf("loopback hostname rejected: %v", err)
	}
}

func TestControlTokenFromEnvironmentSatisfiesValidation(t *testing.T) {
	t.Setenv(ControlTokenEnv, "env-control-token")
	cfg := Default()
	cfg.OneBot.AccessToken = "token"
	cfg.Control.Enabled = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("env token rejected: %v", err)
	}
	cfg.Control.Token = "file-token"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("env override rejected: %v", err)
	}
}

func TestControlBlockLoadsFromYAML(t *testing.T) {
	path := writeTempConfig(t, `onebot:
  access_token: "bot-token"
storage:
  path: "state.sqlite"
control:
  enabled: true
  listen: "127.0.0.1:6060"
  token: "yaml-token"
  session_ttl: 2h
`)
	t.Setenv(ControlTokenEnv, "")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Control.Enabled || cfg.Control.Token != "yaml-token" || cfg.Control.SessionTTL != 2*time.Hour {
		t.Fatalf("control = %#v", cfg.Control)
	}
}
