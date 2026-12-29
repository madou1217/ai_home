package main

import (
	"context"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// Only CLI reads maintain the registry used by aih codex resume. The WebUI
// can resolve an updated binding for display without editing a user's session.
// Only bindings proven by the pane itself reach this point (Codex write lock
// or the harness's own tmux address), never a project-directory guess.
func persistSessionBinding(store *persistent.TmuxSessionStore) func(persistent.SessionRow) {
	return func(row persistent.SessionRow) {
		if strings.TrimSpace(row.Socket) == "" || strings.TrimSpace(row.NativeID) == "" || strings.TrimSpace(row.Name) == "" {
			return
		}
		// Merge into the registered entry so the launch token and vendor field
		// spellings written at launch survive this refresh.
		if err := store.Registry.BindNativeID(context.Background(), row.Socket, row.Name, row.NativeID); err == nil {
			return
		}
		if _, exists, err := store.Registry.Get(context.Background(), row.Socket, row.Name); err == nil && exists {
			return
		}
		accountRef := strings.TrimSpace(row.LaunchAccountRef)
		if accountRef == "" {
			accountRef = strings.TrimSpace(row.AccountRef)
		}
		runtimeScope := accountRef
		gateway := row.Gateway || accountRef == ""
		if gateway {
			runtimeScope = "gateway"
		}
		var created time.Time
		if ms := persistent.CreatedAtMillis(row); ms > 0 {
			created = time.UnixMilli(ms).UTC()
		}
		_ = store.Registry.Write(context.Background(), persistent.Entry{
			Provider:     row.Provider,
			RuntimeScope: runtimeScope,
			Gateway:      gateway,
			AccountRef:   accountRef,
			Socket:       row.Socket,
			Session:      row.Name,
			CWD:          row.Path,
			Label:        row.Label,
			NativeID:     row.NativeID,
			ForwardArgs:  row.ForwardArgs,
			CreatedAt:    created,
		})
	}
}

func managedNativeIDs(home string, rows []persistent.SessionRow) map[string]bool {
	return sessioninventory.ManagedNativeIDs(home, rows)
}

func isManagedRecentNativeSession(provider, id string, managed map[string]bool) bool {
	return sessioninventory.IsManagedRecentNativeSession(provider, id, managed)
}
