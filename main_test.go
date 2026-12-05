package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMutatesShellState(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"cd /tmp", true},
		{"cd", true},
		{"export FOO=bar", true},
		{"unset FOO", true},
		{"alias ll='ls -la'", true},
		{"source ~/.zshrc", true},
		{". ./env.sh", true},
		{"eza -D -s modified -r | head -n 10", false},
		{"find . -type d", false},
	}
	for _, tc := range tests {
		if got := mutatesShellState(tc.cmd); got != tc.want {
			t.Errorf("mutatesShellState(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestRunVersionAndCompletions(t *testing.T) {
	if code := run([]string{"-version"}); code != 0 {
		t.Errorf("-version returned %d, want 0", code)
	}
	if code := run([]string{"-completion", "zsh"}); code != 0 {
		t.Errorf("-completion zsh returned %d, want 0", code)
	}
	if code := run([]string{"-completion", "bash"}); code != 0 {
		t.Errorf("-completion bash returned %d, want 0", code)
	}
	if code := run([]string{"-completion", "fish"}); code != 2 {
		t.Errorf("-completion fish returned %d, want 2", code)
	}
}

func TestRunInitConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if code := run([]string{"-init-config", "-config", p}); code != 0 {
		t.Fatalf("-init-config returned %d, want 0", code)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("expected config at %s: %v", p, err)
	}
	// Second run without -force must fail
	if code := run([]string{"-init-config", "-config", p}); code != 1 {
		t.Errorf("second -init-config without -force returned %d, want 1", code)
	}
	// With -force succeeds
	if code := run([]string{"-init-config", "-force", "-config", p}); code != 0 {
		t.Errorf("-init-config -force returned %d, want 0", code)
	}
}

func TestReadStdinSample(t *testing.T) {
	short := readStdinSample(strings.NewReader(`{"a":1}`), 64)
	if short != `{"a":1}` {
		t.Errorf("got %q, want %q", short, `{"a":1}`)
	}
	long := readStdinSample(strings.NewReader(strings.Repeat("x", 100)), 20)
	if !strings.HasSuffix(long, "... (truncated)") {
		t.Errorf("expected truncation suffix, got %q", long)
	}
}
