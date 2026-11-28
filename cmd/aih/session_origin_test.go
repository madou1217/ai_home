package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

func providerIDs(t *testing.T) []string {
	t.Helper()
	manifest := providers.BuiltinManifest()
	ids := make([]string, 0, len(manifest.Providers))
	for _, definition := range manifest.Providers {
		ids = append(ids, definition.ID)
	}
	if len(ids) == 0 {
		t.Fatal("provider manifest is empty")
	}
	return ids
}

// TestManagedNativeIDsCoversEveryProvider 保证 managed 判定来自 ownership 记录，
// 而不是某个 provider 白名单；新增 provider 自动进入用例。
func TestManagedNativeIDsCoversEveryProvider(t *testing.T) {
	home := t.TempDir()
	accountRef := "acct_" + strings.Repeat("a", 20)
	ids := providerIDs(t)
	for index, providerID := range ids {
		sessionID := fmt.Sprintf("session-%d", index)
		if err := sessionownership.Write(home, providerID, sessionID, accountRef, false, time.Now()); err != nil {
			t.Fatalf("write ownership for %s: %v", providerID, err)
		}
	}
	managed := managedNativeIDs(home, nil)
	for index, providerID := range ids {
		sessionID := fmt.Sprintf("session-%d", index)
		if !isManagedRecentNativeSession(providerID, sessionID, managed) {
			t.Fatalf("provider %s session %s was not recognized as managed", providerID, sessionID)
		}
		if isManagedRecentNativeSession(providerID, "external-session", managed) {
			t.Fatalf("provider %s external session was recognized as managed", providerID)
		}
	}
}

// TestExternalOriginFilterCoversEveryProvider 保证任何 provider 的 external 行
// 都不会进入 ss；tmux 行继续保留。
func TestExternalOriginFilterCoversEveryProvider(t *testing.T) {
	for _, providerID := range providerIDs(t) {
		rows := []persistent.SessionRow{
			{Provider: providerID, Origin: persistent.SessionOriginExternalCodex, Name: "external"},
			{Provider: providerID, Origin: persistent.SessionOriginTmux, Name: "managed"},
		}
		filtered := filterExternalSessionRows(rows)
		if len(filtered) != 1 || filtered[0].Origin != persistent.SessionOriginTmux {
			t.Fatalf("provider %s external rows were not filtered: %#v", providerID, filtered)
		}
	}
}
