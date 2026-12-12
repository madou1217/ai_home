package clipboardruntime

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"

	"github.com/madou1217/ai_home/application/clipboard"
)

var ErrSyncDisabled = errors.New("clipboard sync disabled or no target selected")

// Guarded by fabricMu. Turning sync off must invalidate pending sync work, but
// not a diagnostic probe, which is valid even when sync is disabled.
type manualTargetState struct {
	revision  uint64
	enabled   bool
	endpoints []string
}

func (t *manualTargetState) observe(settings clipboard.Settings, routeChanged bool) bool {
	if !routeChanged && t.enabled == settings.SyncEnabled && slices.Equal(t.endpoints, settings.TransferEndpoints) {
		return false
	}
	t.revision++
	t.enabled = settings.SyncEnabled
	t.endpoints = slices.Clone(settings.TransferEndpoints)
	return true
}

// ManualSyncTarget pins a pass to a generation. Neither credentials nor
// settings (including alternate endpoints) are retained in a receipt.
type ManualSyncTarget struct {
	profileID string
	revision  uint64
}

func profileIdentity(endpoint, key string) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.TrimRight(strings.TrimSpace(endpoint), "/") + "\x00" + key))
}

func (t ProbeTarget) ManualSync(settings clipboard.Settings) (ManualSyncTarget, error) {
	if !settings.SyncEnabled || settings.SyncTargetProfileID == "" {
		return ManualSyncTarget{}, ErrSyncDisabled
	}
	if !t.matches(settings) || t.identity == [sha256.Size]byte{} {
		return ManualSyncTarget{}, ErrProbeChanged
	}
	return ManualSyncTarget{profileID: t.profileID, revision: t.manualRevision}, nil
}

func (s *Syncer) matchesManualTarget(expected ManualSyncTarget, route ProbeTarget, settings clipboard.Settings) bool {
	s.fabricMu.RLock()
	defer s.fabricMu.RUnlock()
	return s.manualTarget.revision == expected.revision && s.manualTarget.enabled && settings.SyncEnabled &&
		slices.Equal(s.manualTarget.endpoints, settings.TransferEndpoints) && route.SameRevision(s.probeTarget) &&
		route.profileID == expected.profileID && route.matches(settings)
}

func (s *Syncer) RunManualSync(ctx context.Context, target ManualSyncTarget) error {
	return s.syncTarget(ctx, target.profileID, &target)
}
