package pluginhost

// ArtifactInUse conservatively keeps files during generation transitions and
// while active, prepared or draining generations can still read them.
// TryLock avoids waiting for a publisher that may itself need the control DB.
func (r *Runtime) ArtifactInUse(digest string) bool {
	if r == nil || digest == "" {
		return false
	}
	if !r.opMu.TryLock() {
		return true
	}
	defer r.opMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	// A discarded candidate may no longer have a pending/live snapshot while
	// its original host still owns unconfirmed Dispose/Stop/cleanup receipts.
	// Keep artifacts fail-closed until that same retirement gate is clear.
	if r.retirementGateLocked() != nil {
		return true
	}
	if r.pending != nil && r.pending.snapshot.ArtifactDigests[digest] {
		return true
	}
	for _, snapshot := range r.liveSnapshots {
		if snapshot.ArtifactDigests[digest] {
			return true
		}
	}
	return false
}

func generationArtifactDigests(plugins []PluginSpec) map[string]bool {
	digests := make(map[string]bool, len(plugins))
	for _, plugin := range plugins {
		if plugin.Digest != "" {
			digests[plugin.Digest] = true
		}
	}
	return digests
}
