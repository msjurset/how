package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingReturnsDefault(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nonexistent.toml")
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load missing file returned error: %v", err)
	}
	if cfg.Model != DefaultModel {
		t.Errorf("got model %q, want %q", cfg.Model, DefaultModel)
	}
	if cfg.APIKey != DefaultAPIKeyRef {
		t.Errorf("got api_key %q, want %q", cfg.APIKey, DefaultAPIKeyRef)
	}
}

func TestWriteDefaultAndLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "how", "config.toml")
	written, err := WriteDefault(p, false)
	if err != nil {
		t.Fatalf("WriteDefault failed: %v", err)
	}
	if written != p {
		t.Errorf("got written path %q, want %q", written, p)
	}

	// Second call without force must error
	if _, err := WriteDefault(p, false); err == nil {
		t.Error("expected error when overwriting without force")
	}

	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.APIKey != DefaultAPIKeyRef {
		t.Errorf("got api_key %q, want %q", cfg.APIKey, DefaultAPIKeyRef)
	}
	if len(cfg.FallbackModels) != 2 {
		t.Errorf("got %d fallback models, want 2", len(cfg.FallbackModels))
	}
}

func TestParseCustomTOML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	content := `
# Custom config
api_key = "op://Work/Gemini/credential" # inline comment
model = "gemini-2.5-flash"
fallback_models = ["gemini-3.1-pro-preview"]
research_model = "gemini-2.5-flash"
max_output_tokens = 1024
max_dir_entries = 40
max_path_tools = 500
timeout_seconds = 15
show_usage = true
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.APIKey != "op://Work/Gemini/credential" {
		t.Errorf("got api_key %q", cfg.APIKey)
	}
	if cfg.Model != "gemini-2.5-flash" {
		t.Errorf("got model %q", cfg.Model)
	}
	if len(cfg.FallbackModels) != 1 || cfg.FallbackModels[0] != "gemini-3.1-pro-preview" {
		t.Errorf("got fallbacks %v", cfg.FallbackModels)
	}
	if cfg.MaxOutputTokens != 1024 || cfg.MaxDirEntries != 40 || cfg.MaxPathTools != 500 || cfg.TimeoutSeconds != 15 || !cfg.ShowUsage {
		t.Errorf("unexpected parsed numeric/bool fields: %+v", cfg)
	}
}
