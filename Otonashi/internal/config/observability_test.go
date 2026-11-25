package config

import "testing"

func TestValidateObservabilityStatusAddr(t *testing.T) {
	cfg := Default()
	cfg.OneBot.AccessToken = "unit-test-token"
	for _, addr := range []string{"0.0.0.0:60617", ":60617", "[::]:60617", "192.0.2.1:60617"} {
		cfg.Observability.StatusAddr = addr
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate() accepted non-loopback status address %q", addr)
		}
	}
	cfg.Observability.StatusAddr = "127.0.0.1:60617"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid loopback status address rejected: %v", err)
	}
	cfg.Observability.StatusAddr = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled status endpoint rejected: %v", err)
	}
}

func TestLoadExampleKeepsStatusEndpointDisabled(t *testing.T) {
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Observability.StatusAddr != "" {
		t.Fatalf("example status_addr = %q, want empty", cfg.Observability.StatusAddr)
	}
}
