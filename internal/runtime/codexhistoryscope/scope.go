// Package codexhistoryscope decides whether a Codex /resume list is shared by
// every account of the same project or limited to the signed-in ChatGPT
// account.
//
// Codex 0.173+ stamps new threads with creator_account_id and the official TUI
// sends thread/list with currentAccountOnly=true. AIH projects every account
// onto one shared session store, so without an explicit decision each account
// only sees its own threads. This package owns that decision; the app-server
// rewrite layer only applies the resolved value.
package codexhistoryscope

import (
	"errors"
	"strings"
)

// Mode is the persisted/requested history scope.
type Mode string

const (
	// ModeUnset means "no value at this level"; resolution falls through.
	ModeUnset Mode = ""
	// ModeInherit forwards the client's own currentAccountOnly unchanged.
	ModeInherit Mode = "inherit"
	// ModeShared lists threads of every account in the project.
	ModeShared Mode = "shared"
	// ModeIsolated lists only threads created by the signed-in account.
	ModeIsolated Mode = "isolated"

	// DefaultMode applies when neither launch, account nor global sets a value:
	// all accounts of the same project see each other's sessions.
	DefaultMode = ModeShared

	// EnvOverride is the one-launch override honoured by every launcher,
	// including the hooked native `codex` command.
	EnvOverride = "AIH_CODEX_HISTORY_SCOPE"
)

// Source names the level that produced the effective mode.
type Source string

const (
	SourceLaunch  Source = "launch"
	SourceAccount Source = "account"
	SourceGlobal  Source = "global"
	SourceDefault Source = "default"
)

// ErrInvalidMode rejects values other than inherit/shared/isolated.
var ErrInvalidMode = errors.New("codex_history_scope_invalid")

// ParseMode accepts inherit/shared/isolated; an empty string is ModeUnset.
func ParseMode(raw string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeUnset:
		return ModeUnset, nil
	case ModeInherit:
		return ModeInherit, nil
	case ModeShared:
		return ModeShared, nil
	case ModeIsolated:
		return ModeIsolated, nil
	default:
		return ModeUnset, ErrInvalidMode
	}
}

// CurrentAccountOnly maps a mode to the thread/list parameter. nil means the
// rewrite layer must leave the client's value untouched.
func (mode Mode) CurrentAccountOnly() *bool {
	switch mode {
	case ModeShared:
		value := false
		return &value
	case ModeIsolated:
		value := true
		return &value
	default:
		return nil
	}
}

// Resolution is the effective mode plus every level, for UI and diagnostics.
type Resolution struct {
	Effective Mode   `json:"effective"`
	Source    Source `json:"source"`
	Launch    Mode   `json:"launch,omitempty"`
	Account   Mode   `json:"account"`
	Global    Mode   `json:"global"`
	Default   Mode   `json:"default"`
}

// Resolve applies launch > account > global > default. Each argument may be
// ModeUnset.
func Resolve(launch, account, global Mode) Resolution {
	resolution := Resolution{Launch: launch, Account: account, Global: global, Default: DefaultMode}
	switch {
	case launch != ModeUnset:
		resolution.Effective, resolution.Source = launch, SourceLaunch
	case account != ModeUnset:
		resolution.Effective, resolution.Source = account, SourceAccount
	case global != ModeUnset:
		resolution.Effective, resolution.Source = global, SourceGlobal
	default:
		resolution.Effective, resolution.Source = DefaultMode, SourceDefault
	}
	return resolution
}
