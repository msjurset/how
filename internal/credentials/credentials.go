package credentials

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const (
	serviceName      = "how"
	DefaultGeminiRef = "op://Private/Gemini API Key/credential"
	DefaultKeyName   = "gemini-api-key"
	OpRefKeyName     = "gemini-op-ref"
)

// Store saves a secret to the platform keychain under the given key.
func Store(key, value string) error {
	return platformStore(serviceName, key, value)
}

// Load retrieves a secret from the platform keychain by key.
// Returns empty string and nil error if the key does not exist.
func Load(key string) (string, error) {
	return platformLoad(serviceName, key)
}

// Delete removes a secret from the platform keychain by key.
func Delete(key string) error {
	return platformDelete(serviceName, key)
}

// ResolveOp calls `op read` to resolve a 1Password secret reference,
// triggering the 1Password biometric prompt if not unlocked.
func ResolveOp(ref string) (string, error) {
	ref = CleanOpRef(ref)
	cmd := exec.Command("op", "read", ref)
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("op read %s: %s", ref, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", fmt.Errorf("op read %s: %w", ref, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ResolveAndCache resolves an op:// reference via 1Password CLI,
// stores both the resolved key and the op:// reference in the platform keychain,
// and returns the resolved secret.
func ResolveAndCache(key, opRef string) (string, error) {
	val, err := ResolveOp(opRef)
	if err != nil {
		return "", err
	}
	if err := Store(key, val); err != nil {
		return "", fmt.Errorf("storing in keychain: %w", err)
	}
	_ = Store(OpRefKeyName, CleanOpRef(opRef))
	return val, nil
}

// ResolveGeminiKey resolves the Gemini API key in order:
//  1. If forceAuth is true: resolves configOrRef (op:// via 1Password or raw key) and caches it in Keychain.
//  2. Platform Keychain cache ("how" / "gemini-api-key") — if configAPIKey changed to a different op:// ref, re-resolves.
//  3. Environment variables: HOW_API_KEY, GEMINI_PAID_API_KEY, GEMINI_API_KEY (resolving op:// if needed).
//  4. Config file api_key (raw key or op:// reference via `op read`, caching in Keychain).
//  5. 1Password CLI fallback using HOW_OP_REF / GEMINI_OP_REF / DefaultGeminiRef.
func ResolveGeminiKey(configAPIKey string, forceAuth bool) (string, error) {
	configAPIKey = strings.TrimSpace(configAPIKey)

	if forceAuth {
		target := configAPIKey
		if target == "" {
			for _, envName := range []string{"HOW_OP_REF", "GEMINI_OP_REF", "HOW_API_KEY", "GEMINI_PAID_API_KEY", "GEMINI_API_KEY"} {
				if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
					target = v
					break
				}
			}
		}
		if target == "" {
			if savedRef, err := Load(OpRefKeyName); err == nil && savedRef != "" {
				target = savedRef
			} else {
				target = DefaultGeminiRef
			}
		}
		if IsOpRef(target) {
			return ResolveAndCache(DefaultKeyName, target)
		}
		if err := Store(DefaultKeyName, target); err != nil {
			return "", fmt.Errorf("storing API key in keychain: %w", err)
		}
		return target, nil
	}

	// 1. Keychain cache (valid unless config specifies a different op:// ref than what was cached)
	if val, err := Load(DefaultKeyName); err == nil && val != "" && !IsOpRef(val) {
		if !IsOpRef(configAPIKey) {
			return val, nil
		}
		savedRef, _ := Load(OpRefKeyName)
		if savedRef == "" || CleanOpRef(savedRef) == CleanOpRef(configAPIKey) {
			return val, nil
		}
	}

	// 2. Environment variables
	for _, envName := range []string{"HOW_API_KEY", "GEMINI_PAID_API_KEY", "GEMINI_API_KEY"} {
		if envVal := strings.TrimSpace(os.Getenv(envName)); envVal != "" {
			if IsOpRef(envVal) {
				return ResolveAndCache(DefaultKeyName, envVal)
			}
			return envVal, nil
		}
	}

	// 3. Config file api_key (raw key or op:// reference)
	if configAPIKey != "" {
		if IsOpRef(configAPIKey) {
			if _, err := exec.LookPath("op"); err != nil {
				return "", fmt.Errorf("config api_key uses 1Password (%s) but `op` CLI is not installed", configAPIKey)
			}
			return ResolveAndCache(DefaultKeyName, configAPIKey)
		}
		return configAPIKey, nil
	}

	// 4. 1Password CLI fallback
	if _, err := exec.LookPath("op"); err == nil {
		ref := ""
		for _, envName := range []string{"HOW_OP_REF", "GEMINI_OP_REF"} {
			if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
				ref = v
				break
			}
		}
		if ref == "" {
			if savedRef, lErr := Load(OpRefKeyName); lErr == nil && savedRef != "" {
				ref = savedRef
			} else {
				ref = DefaultGeminiRef
			}
		}
		if IsOpRef(ref) {
			return ResolveAndCache(DefaultKeyName, ref)
		}
	}

	return "", fmt.Errorf("no Gemini API key found (configure ~/.config/how/config.toml, set GEMINI_API_KEY, or run `how -auth`)")
}

// CleanOpRef removes surrounding quotes and whitespace from an op:// reference.
func CleanOpRef(val string) string {
	return strings.Trim(val, "\"' \t")
}

// IsOpRef returns true if the value is a 1Password reference (op:// prefix).
func IsOpRef(val string) bool {
	return strings.HasPrefix(CleanOpRef(val), "op://")
}
