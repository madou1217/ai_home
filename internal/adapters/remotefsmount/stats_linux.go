//go:build linux

package remotefsmount

// Snapshot is a non-transactional diagnostic counter sample. LookupRPCs
// counts outbound attempts, including explicit pre-dispatch retry attempts;
// LookupBatches and LookupBatchItems count logical batches and unique
// items, not a claim about requests actually reaching the authority.
type MountStats struct {
	VerifiedReadHits         uint64 `json:"verifiedReadHits"`
	VerifiedReadMisses       uint64 `json:"verifiedReadMisses"`
	VerifiedReadBytesAvoided uint64 `json:"verifiedReadBytesAvoided"`
	VerifiedReadFailures     uint64 `json:"verifiedReadFailures"`
	LookupRPCs               uint64 `json:"lookupRPCs"`
	LookupBatches            uint64 `json:"lookupBatches"`
	LookupBatchItems         uint64 `json:"lookupBatchItems"`
	LookupCoalesced          uint64 `json:"lookupCoalesced"`
	LookupBatchFailures      uint64 `json:"lookupBatchFailures"`
	WatchEvents              uint64 `json:"watchEvents"`
	WatchResets              uint64 `json:"watchResets"`
	WatchInvalidations       uint64 `json:"watchInvalidations"`
	WatchDeleteNotifications uint64 `json:"watchDeleteNotifications"`
	WatchFailures            uint64 `json:"watchFailures"`
}

func (s *WatchStatus) Snapshot() MountStats {
	return MountStats{
		VerifiedReadHits: s.VerifiedReadHits.Load(), VerifiedReadMisses: s.VerifiedReadMisses.Load(), VerifiedReadBytesAvoided: s.VerifiedReadBytesAvoided.Load(), VerifiedReadFailures: s.VerifiedReadFailures.Load(),
		LookupRPCs: s.LookupRPCs.Load(), LookupBatches: s.LookupBatches.Load(), LookupBatchItems: s.LookupBatchItems.Load(), LookupCoalesced: s.LookupCoalesced.Load(), LookupBatchFailures: s.LookupBatchFailures.Load(),
		WatchEvents: s.Events.Load(), WatchResets: s.Resets.Load(), WatchInvalidations: s.Invalidations.Load(), WatchDeleteNotifications: s.DeleteNotifications.Load(), WatchFailures: s.Failures.Load(),
	}
}
