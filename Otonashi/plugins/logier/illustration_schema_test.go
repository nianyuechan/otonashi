package logier

import "testing"

func TestIllustrationConfigSchemaMatchesReadKeys(t *testing.T) {
	schema := IllustrationConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("illustration schema invalid: %v", err)
	}
	want := map[string]bool{
		"illustration_dir":            true,
		"sources":                     true,
		"illustration_urls":           true,
		"remote_illustration_enabled": true,
		"remote_enabled":              true,
		"allow_private_hosts":         true,
		"remote_batch_interval":       true,
		"avatar_enabled":              true,
		"avatar_source":               true,
	}
	got := make(map[string]bool, len(schema.Fields))
	for _, field := range schema.Fields {
		got[field.Key] = true
	}
	for key := range want {
		if !got[key] {
			t.Fatalf("illustration schema missing %q", key)
		}
	}
	for key := range got {
		if !want[key] {
			t.Fatalf("illustration schema contains undeclared key %q", key)
		}
	}
	// The shared gallery settings are ordinary operator values: a local
	// directory and a source list are meant to be read back.
	for _, key := range []string{"illustration_dir", "sources", "illustration_urls", "avatar_source"} {
		found := false
		for _, field := range schema.Fields {
			if field.Key != key {
				continue
			}
			found = true
			if field.Secret {
				t.Fatalf("%q must be visible to the operator", key)
			}
		}
		if !found {
			t.Fatalf("illustration schema missing %q", key)
		}
	}
	// logier carries no real credential, so nothing may claim Secret: true.
	// A real credential (for example webpage's proxy_url) keeps the Secret
	// flag instead of relying on the userinfo fallback.
	for _, field := range schema.Fields {
		if field.Secret {
			t.Fatalf("%q must not be marked as a secret", field.Key)
		}
	}
}
