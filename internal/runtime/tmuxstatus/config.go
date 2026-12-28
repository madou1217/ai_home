// Package tmuxstatus renders the session-local tmux status bar for managed
// provider/harness sessions. Pure configuration, styling and layout logic lives
// here; fact collection and tmux IPC stay in cmd/aih.
package tmuxstatus

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// KVKey is the app_kv row in aih.db holding the JSON statusline configuration.
const KVKey = "config:statusline"

const (
	ThemeDefault = "default"
	ThemePlain   = "plain"

	TypeTemplate = "template"
	TypeCommand  = "command"
)

// Config is persisted as JSON in app_kv (KVKey). Missing fields overlay onto
// DefaultConfig so partial edits never break the bar.
type Config struct {
	Enabled  bool   `json:"enabled"`
	Interval int    `json:"interval"`
	Theme    string `json:"theme"`
	Left     string `json:"left"`
	Right    string `json:"right"`
	Type     string `json:"type"`
	Command  string `json:"command"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:  true,
		Interval: 3,
		Theme:    ThemeDefault,
		Type:     TypeTemplate,
	}
}

// Normalize clamps ranges and infers command mode from command presence.
func (cfg Config) Normalize() Config {
	if cfg.Interval <= 0 {
		cfg.Interval = 3
	}
	if cfg.Interval > 60 {
		cfg.Interval = 60
	}
	cfg.Theme = strings.ToLower(strings.TrimSpace(cfg.Theme))
	if cfg.Theme != ThemePlain {
		cfg.Theme = ThemeDefault
	}
	cfg.Command = strings.TrimSpace(cfg.Command)
	if len(cfg.Command) > 4000 {
		cfg.Command = cfg.Command[:4000]
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case TypeCommand:
		cfg.Type = TypeCommand
	default:
		cfg.Type = TypeTemplate
	}
	if cfg.Type == TypeCommand && cfg.Command == "" {
		cfg.Type = TypeTemplate
	}
	cfg.Left = cleanTemplate(cfg.Left)
	cfg.Right = cleanTemplate(cfg.Right)
	return cfg
}

func cleanTemplate(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > 1500 {
		runes = runes[:1500]
	}
	return string(runes)
}

// Parse overlays a stored JSON document onto DefaultConfig.
func Parse(raw string) Config {
	cfg := DefaultConfig()
	raw = strings.TrimSpace(raw)
	typeExplicit := false
	if raw != "" {
		var probe struct {
			Type *string `json:"type"`
		}
		_ = json.Unmarshal([]byte(raw), &probe)
		typeExplicit = probe.Type != nil
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	if !typeExplicit && cfg.Command != "" {
		cfg.Type = TypeCommand
	}
	return cfg.Normalize()
}

// Load reads config:statusline from aih.db; missing row yields DefaultConfig.
func Load(ctx context.Context, databasePath string) (Config, error) {
	raw, found, err := appstate.ReadKV(ctx, databasePath, KVKey)
	if err != nil || !found {
		return DefaultConfig(), err
	}
	return Parse(raw), nil
}

// Update applies mutate inside an immediate transaction on app_kv.
func Update(ctx context.Context, databasePath string, mutate func(*Config)) (Config, error) {
	var next Config
	err := appstate.UpdateKV(ctx, databasePath, KVKey, func(current string, found bool) (string, error) {
		currentCfg := DefaultConfig()
		if found {
			_ = json.Unmarshal([]byte(current), &currentCfg)
		}
		mutate(&currentCfg)
		next = currentCfg.Normalize()
		encoded, err := json.Marshal(next)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	})
	if err != nil {
		return Config{}, err
	}
	return next, nil
}

// Reset removes the custom row so DefaultConfig applies again.
func Reset(ctx context.Context, databasePath string) error {
	return appstate.DeleteKV(ctx, databasePath, KVKey)
}
