package config

import (
	"os"
	"strings"
	"testing"
)

func TestReverseWSAllowsReverseOnlyDeployment(t *testing.T) {
	cfg := Default()
	cfg.OneBot.URL = ""
	cfg.OneBot.AccessToken = "reverse-token"
	cfg.OneBot.ReverseWS = ReverseWS{Enabled: true, Listen: "127.0.0.1:3002", Path: "/onebot/v11/ws"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if connections := cfg.OneBot.Connections(); len(connections) != 0 {
		t.Fatalf("reverse-only deployment returned dial connections: %+v", connections)
	}
	if token := cfg.OneBot.ReverseWS.EffectiveAccessToken(cfg.OneBot.AccessToken); token != "reverse-token" {
		t.Fatalf("reverse token = %q", token)
	}
}

func TestReverseWSUsesOwnTokenAndDefaultsPath(t *testing.T) {
	cfg := Default()
	cfg.OneBot.URL = ""
	cfg.OneBot.AccessToken = ""
	cfg.OneBot.ReverseWS = ReverseWS{Enabled: true, AccessToken: "own-token"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if got := cfg.OneBot.ReverseWS.EffectivePath(); got != DefaultReverseWSPath {
		t.Fatalf("default path = %q", got)
	}
	if got := cfg.OneBot.ReverseWS.EffectiveListen(); got != DefaultReverseWSListen {
		t.Fatalf("default listen = %q", got)
	}
}

func TestReverseWSRejectsMissingTokenAndBadListen(t *testing.T) {
	for _, test := range []struct {
		name    string
		modify  func(*Config)
		wantSub string
	}{
		{"missing token", func(cfg *Config) {
			cfg.OneBot.AccessToken = ""
			cfg.OneBot.ReverseWS = ReverseWS{Enabled: true}
		}, "access_token is required"},
		{"bad listen", func(cfg *Config) {
			cfg.OneBot.ReverseWS = ReverseWS{Enabled: true, Listen: "127.0.0.1", AccessToken: "token"}
		}, "host:port"},
		{"bad path", func(cfg *Config) {
			cfg.OneBot.ReverseWS = ReverseWS{Enabled: true, Path: "onebot", AccessToken: "token"}
		}, "must start with /"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Default()
			cfg.OneBot.URL = ""
			cfg.OneBot.AccessToken = "token"
			test.modify(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), test.wantSub) {
				t.Fatalf("Validate() error = %v, want %q", err, test.wantSub)
			}
		})
	}
}

func TestReverseWSUnknownFieldIsRejected(t *testing.T) {
	path := t.TempDir() + "/config.yaml"
	content := strings.TrimSpace(`
onebot:
  access_token: ""
  reverse_ws:
    enabled: true
    listen: "127.0.0.1:3002"
    access_token: "reverse-token"
    bogus: true
render:
  url: "http://127.0.0.1:8080"
storage:
  path: data/state.sqlite
log:
  level: info
`) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load accepted an unknown reverse_ws field")
	}
}
