package codexhistoryscope

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

const (
	// AccountKeyPrefix is the app_kv prefix of per-account history scopes.
	AccountKeyPrefix = "account:codex-history-scope:"
	// GlobalKey is the app_kv key of the global history scope.
	GlobalKey = "config:codex-history-scope"
)

type record struct {
	Mode Mode `json:"mode"`
}

// Store persists global and per-account history scopes in app_kv.
type Store struct {
	databasePath string
}

// NewStore resolves the app-state path once at wiring time.
func NewStore(aiHomeDir string) (*Store, error) {
	path, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return nil, err
	}
	return &Store{databasePath: path}, nil
}

// Account returns the account's saved mode, or ModeUnset.
func (store *Store) Account(ctx context.Context, accountRef string) (Mode, error) {
	reference := strings.TrimSpace(accountRef)
	if reference == "" {
		return ModeUnset, nil
	}
	return store.read(ctx, AccountKeyPrefix+reference)
}

// SetAccount saves the account's mode; ModeUnset removes the override.
func (store *Store) SetAccount(ctx context.Context, accountRef string, mode Mode) error {
	reference := strings.TrimSpace(accountRef)
	if reference == "" {
		return ErrInvalidMode
	}
	return store.write(ctx, AccountKeyPrefix+reference, mode)
}

// Global returns the global mode, or ModeUnset.
func (store *Store) Global(ctx context.Context) (Mode, error) {
	return store.read(ctx, GlobalKey)
}

// SetGlobal saves the global mode; ModeUnset removes it.
func (store *Store) SetGlobal(ctx context.Context, mode Mode) error {
	return store.write(ctx, GlobalKey, mode)
}

// Resolve reads the account and global levels and applies launch on top.
func (store *Store) Resolve(ctx context.Context, accountRef string, launch Mode) (Resolution, error) {
	account, err := store.Account(ctx, accountRef)
	if err != nil {
		return Resolution{}, err
	}
	global, err := store.Global(ctx)
	if err != nil {
		return Resolution{}, err
	}
	return Resolve(launch, account, global), nil
}

// LookupProvider returns the provider that owns accountRef.
func (store *Store) LookupProvider(ctx context.Context, accountRef string) (string, bool, error) {
	return appstate.LookupAccountProvider(ctx, store.databasePath, accountRef)
}

func (store *Store) read(ctx context.Context, key string) (Mode, error) {
	raw, found, err := appstate.ReadKV(ctx, store.databasePath, key)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return ModeUnset, err
	}
	var value record
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return ModeUnset, err
	}
	return ParseMode(string(value.Mode))
}

func (store *Store) write(ctx context.Context, key string, mode Mode) error {
	parsed, err := ParseMode(string(mode))
	if err != nil {
		return err
	}
	if parsed == ModeUnset {
		return appstate.DeleteKV(ctx, store.databasePath, key)
	}
	raw, err := json.Marshal(record{Mode: parsed})
	if err != nil {
		return err
	}
	return appstate.WriteKV(ctx, store.databasePath, key, string(raw), time.Now().UnixMilli())
}
