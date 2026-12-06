package resume

import "testing"

// TestAPIKeyPanesConfig: [resume] api_key_panes is a bool, false by default. A
// non-bool is an error, and it is a known key (an unknown key is still an error).
func TestAPIKeyPanesConfig(t *testing.T) {
	cfg, err := Parse("[resume]\nenabled = true\n")
	if err != nil || cfg.APIKeyPanes {
		t.Fatalf("default: APIKeyPanes = %v, err %v; want false", cfg.APIKeyPanes, err)
	}
	cfg, err = Parse("[resume]\napi_key_panes = true\n")
	if err != nil || !cfg.APIKeyPanes {
		t.Fatalf("api_key_panes = true: APIKeyPanes = %v, err %v", cfg.APIKeyPanes, err)
	}
	if _, err := Parse("[resume]\napi_key_panes = \"yes\"\n"); err == nil {
		t.Fatal("a string api_key_panes was accepted")
	}
	if _, err := Parse("[resume]\napi_key_pane = true\n"); err == nil {
		t.Fatal("a misspelt key was accepted")
	}
}
