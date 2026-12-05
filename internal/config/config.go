package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultModel           = "gemini-4-hydrogen"
	DefaultResearchModel   = "gemini-4-hydrogen"
	DefaultAPIKeyRef       = "op://Private/Gemini API Key/credential"
	DefaultMaxOutputTokens = 2048
	DefaultMaxDirEntries   = 80
	DefaultMaxPathTools    = 1500
	DefaultTimeoutSeconds  = 25
)

// DefaultFallbackModels defines the fast-failover model chain when the primary model fails.
var DefaultFallbackModels = []string{
	"gemini-2.5-flash",
	"gemini-3.1-pro-preview",
}

// Config holds user preferences loaded from ~/.config/how/config.toml.
type Config struct {
	APIKey          string
	Model           string
	FallbackModels  []string
	ResearchModel   string
	MaxOutputTokens int
	MaxDirEntries   int
	MaxPathTools    int
	TimeoutSeconds  int
	ShowUsage       bool
	ConfigPath      string
}

// Default returns a Config populated with sensible defaults.
func Default() Config {
	fallbacks := make([]string, len(DefaultFallbackModels))
	copy(fallbacks, DefaultFallbackModels)
	return Config{
		APIKey:          DefaultAPIKeyRef,
		Model:           DefaultModel,
		FallbackModels:  fallbacks,
		ResearchModel:   DefaultResearchModel,
		MaxOutputTokens: DefaultMaxOutputTokens,
		MaxDirEntries:   DefaultMaxDirEntries,
		MaxPathTools:    DefaultMaxPathTools,
		TimeoutSeconds:  DefaultTimeoutSeconds,
		ShowUsage:       false,
		ConfigPath:      DefaultPath(),
	}
}

// DefaultPath returns the path to the config file (~/.config/how/config.toml,
// respecting XDG_CONFIG_HOME if set).
func DefaultPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "how", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "how", "config.toml")
	}
	return filepath.Join(home, ".config", "how", "config.toml")
}

// Load reads the config file from path (or DefaultPath() if path is empty).
// If the file does not exist, it returns Default() with nil error.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultPath()
	}
	cfg.ConfigPath = path

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("opening config %s: %w", path, err)
	}
	defer f.Close()

	if err := parseTOML(f, &cfg); err != nil {
		return cfg, fmt.Errorf("parsing config %s: %w", path, err)
	}
	return cfg, nil
}

// WriteDefault creates the default config file at path (creating parent directories).
// If force is false and the file already exists, it returns an error.
func WriteDefault(path string, force bool) (string, error) {
	if path == "" {
		path = DefaultPath()
	}
	if !force {
		if _, err := os.Stat(path); err == nil {
			return path, fmt.Errorf("config already exists at %s (use -force to overwrite)", path)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return path, fmt.Errorf("creating config directory: %w", err)
	}
	content := DefaultTOML()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return path, fmt.Errorf("writing config %s: %w", path, err)
	}
	return path, nil
}

// DefaultTOML returns the commented default configuration file contents.
func DefaultTOML() string {
	return `# Configuration for how
# Location: ~/.config/how/config.toml

# Gemini API key: supports a 1Password CLI reference (op://...) or a raw key.
# When set to an op:// reference, ` + "`how`" + ` calls ` + "`op read`" + ` and caches the
# resolved key in your system keychain so biometric unlock only happens once.
api_key = "op://Private/Gemini API Key/credential"

# Primary model for local-tool command synthesis.
model = "gemini-4-hydrogen"

# Fast-failover models used if the primary model is unavailable.
fallback_models = ["gemini-2.5-flash", "gemini-3.1-pro-preview"]

# Model used when you opt in to online research (uses Google Search grounding).
research_model = "gemini-4-hydrogen"

# Cost & context bounds
max_output_tokens = 2048
max_dir_entries = 80
max_path_tools = 1500
timeout_seconds = 25

# Print model and token usage after each query
show_usage = false
`
}

// parseTOML parses a flat or single-section TOML file into Config without external dependencies.
func parseTOML(f *os.File, cfg *Config) error {
	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(stripInlineComment(scanner.Text()))
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			return fmt.Errorf("line %d: expected key = value", lineNum)
		}
		key := strings.TrimSpace(line[:eq])
		rawVal := strings.TrimSpace(line[eq+1:])

		switch key {
		case "api_key":
			cfg.APIKey = unquote(rawVal)
		case "model":
			if v := unquote(rawVal); v != "" {
				cfg.Model = v
			}
		case "research_model":
			if v := unquote(rawVal); v != "" {
				cfg.ResearchModel = v
			}
		case "fallback_models":
			if list, err := parseStringArray(rawVal); err == nil {
				cfg.FallbackModels = list
			} else {
				return fmt.Errorf("line %d: fallback_models: %w", lineNum, err)
			}
		case "max_output_tokens":
			if n, err := strconv.Atoi(rawVal); err == nil && n > 0 {
				cfg.MaxOutputTokens = n
			}
		case "max_dir_entries":
			if n, err := strconv.Atoi(rawVal); err == nil && n > 0 {
				cfg.MaxDirEntries = n
			}
		case "max_path_tools":
			if n, err := strconv.Atoi(rawVal); err == nil && n > 0 {
				cfg.MaxPathTools = n
			}
		case "timeout_seconds":
			if n, err := strconv.Atoi(rawVal); err == nil && n > 0 {
				cfg.TimeoutSeconds = n
			}
		case "show_usage":
			if b, err := strconv.ParseBool(rawVal); err == nil {
				cfg.ShowUsage = b
			}
		}
	}
	return scanner.Err()
}

func stripInlineComment(line string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			escaped = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '#' && !inDouble && !inSingle {
			return line[:i]
		}
	}
	return line
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func parseStringArray(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("expected [...] array")
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, nil
	}
	parts := strings.Split(inner, ",")
	var out []string
	for _, p := range parts {
		v := unquote(p)
		if v != "" {
			out = append(out, v)
		}
	}
	return out, nil
}
