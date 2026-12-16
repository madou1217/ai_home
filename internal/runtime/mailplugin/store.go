package mailplugin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

func readSettings(ctx context.Context, path string) (settings, error) {
	raw, found, err := appstate.ReadKV(ctx, path, appstate.KeyMailPlugin)
	if err != nil {
		return settings{}, ErrUnavailable
	}
	if !found {
		return settings{Config: Config{Accounts: []Account{}, Templates: []Template{}, Hook: Hook{Events: []string{}}}}, nil
	}
	s, err := unsealSettings(path, raw)
	if err != nil {
		return settings{}, ErrUnavailable
	}
	// Fail closed instead of using partially decoded credentials or defaults.
	_, err = newSettings(s, Update{Config: s.Config})
	if err != nil {
		return settings{}, ErrUnavailable
	}
	return s, nil
}

func storeSettings(ctx context.Context, path string, s settings) error {
	raw, err := sealSettings(path, s)
	if err != nil || len(raw) > 384*1024 {
		return ErrUnavailable
	}
	db, err := appstate.OpenWritableImmediate(ctx, path)
	if err != nil {
		return ErrUnavailable
	}
	defer db.Close()
	// Do not inherit the normal five second writer wait on a WebUI route.
	if _, err = db.ExecContext(ctx, "PRAGMA busy_timeout=100"); err != nil {
		return ErrUnavailable
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	prev, found, err := appstate.ReadRawKVStrict(ctx, tx, appstate.KeyMailPlugin)
	if err != nil {
		return ErrUnavailable
	}
	var version struct {
		Revision int64 `json:"revision"`
	}
	if (found && json.Unmarshal([]byte(prev), &version) != nil) || version.Revision != s.Revision-1 {
		return ErrConflict
	}
	if appstate.WriteRawKV(ctx, tx, appstate.KeyMailPlugin, string(raw), time.Now().UnixMilli()) != nil || tx.Commit() != nil {
		return ErrUnavailable
	}
	return nil
}
