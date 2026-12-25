// Package projectedhome detects account-projected CLI home directories and
// resolves the real host user home and AIH_HOME_DIR even when invoked from
// inside a projected session (/run/auth-projections/, /run/login/, or
// /run/desktop-commander/accounts/).
package projectedhome

import (
	"errors"
	"os/user"
	"path/filepath"
	"strings"
)

var (
	// ErrHomeUnavailable indicates neither AIH_HOME_DIR nor a host home could be determined.
	ErrHomeUnavailable = errors.New("projectedhome_unavailable")

	projectedSegments = []string{
		"/run/auth-projections/",
		"/run/login/",
		"/run/desktop-commander/accounts/",
	}
)

// IsProjected reports whether path lies inside a known AIH account projection
// or temporary login home directory.
func IsProjected(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	normalized := "/" + strings.Trim(strings.ToLower(filepath.ToSlash(trimmed)), "/") + "/"
	for _, seg := range projectedSegments {
		if strings.Contains(normalized, seg) {
			return true
		}
	}
	return false
}

// ExtractAIHomeDir recovers the enclosing AIH data directory when path points
// inside <aiHome>/run/(auth-projections|login|desktop-commander/accounts)/...
func ExtractAIHomeDir(path string) (string, bool) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", false
	}
	slashed := filepath.ToSlash(filepath.Clean(trimmed))
	lower := strings.ToLower(slashed)
	best := -1
	for _, seg := range projectedSegments {
		if idx := strings.Index(lower, seg); idx > 0 && (best == -1 || idx < best) {
			best = idx
		}
	}
	if best <= 0 {
		return "", false
	}
	prefix := slashed[:best]
	if prefix == "" || prefix == "/" || prefix == "." {
		return "", false
	}
	aiHome := filepath.Clean(filepath.FromSlash(prefix))
	if aiHome == "" || aiHome == "/" || aiHome == "." || IsProjected(aiHome) {
		return "", false
	}
	return aiHome, true
}

func envTrim(lookupEnv func(string) (string, bool), key string) string {
	if lookupEnv == nil {
		return ""
	}
	value, ok := lookupEnv(key)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

// ResolveHostHome resolves the real unprojected OS user home directory.
// Non-projected explicit values (AIH_HOST_HOME, HOME/USERPROFILE, userHomeDir)
// are preserved as-is so test-injected temp dirs continue to work.
func ResolveHostHome(lookupEnv func(string) (string, bool), userHomeDir func() (string, error)) string {
	if v := envTrim(lookupEnv, "AIH_HOST_HOME"); v != "" && !IsProjected(v) {
		return v
	}
	homeEnv := envTrim(lookupEnv, "HOME")
	if homeEnv == "" {
		homeEnv = envTrim(lookupEnv, "USERPROFILE")
	}
	if homeEnv != "" && !IsProjected(homeEnv) {
		return homeEnv
	}
	userHome := ""
	if userHomeDir != nil {
		if v, err := userHomeDir(); err == nil {
			userHome = strings.TrimSpace(v)
		}
	}
	if userHome != "" && !IsProjected(userHome) {
		return userHome
	}
	if current, err := user.Current(); err == nil {
		if cur := strings.TrimSpace(current.HomeDir); cur != "" && !IsProjected(cur) {
			return cur
		}
	}
	for _, cand := range []string{homeEnv, userHome} {
		if aiHome, ok := ExtractAIHomeDir(cand); ok && filepath.Base(aiHome) == ".ai_home" {
			parent := filepath.Dir(aiHome)
			if parent != "" && parent != "/" && parent != "." && !IsProjected(parent) {
				return parent
			}
		}
	}
	if userHome != "" {
		return userHome
	}
	return homeEnv
}

// ResolveAIHome resolves AIH_HOME_DIR for CLI and server entry points.
// An explicit AIH_HOME_DIR is returned as an absolute path verbatim (so
// downstream guards can reject a projected explicit override rather than
// silently redirecting it). When AIH_HOME_DIR is unset and the process HOME is
// projected, the enclosing <aiHome> is recovered from the projection path.
func ResolveAIHome(lookupEnv func(string) (string, bool), userHomeDir func() (string, error)) (string, error) {
	if explicit := envTrim(lookupEnv, "AIH_HOME_DIR"); explicit != "" {
		return filepath.Abs(explicit)
	}
	homeEnv := envTrim(lookupEnv, "HOME")
	if homeEnv == "" {
		homeEnv = envTrim(lookupEnv, "USERPROFILE")
	}
	userHome := ""
	if userHomeDir != nil {
		if v, err := userHomeDir(); err == nil {
			userHome = strings.TrimSpace(v)
		}
	}
	for _, cand := range []string{homeEnv, userHome} {
		if IsProjected(cand) {
			if aiHome, ok := ExtractAIHomeDir(cand); ok {
				return filepath.Abs(aiHome)
			}
			host := ResolveHostHome(lookupEnv, userHomeDir)
			if host == "" {
				return "", ErrHomeUnavailable
			}
			return filepath.Abs(filepath.Join(host, ".ai_home"))
		}
	}
	if userHome != "" {
		return filepath.Abs(filepath.Join(userHome, ".ai_home"))
	}
	host := ResolveHostHome(lookupEnv, userHomeDir)
	if host == "" {
		return "", ErrHomeUnavailable
	}
	return filepath.Abs(filepath.Join(host, ".ai_home"))
}
