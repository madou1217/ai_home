package workspaceconnector

import (
	"context"
	"slices"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func validateRecoveredEnrollment(record workspaceRecord, hello p.Hello) error {
	if record.RevokedAt > 0 {
		return p.NewProtocolError(p.CodeWorkspaceRevoked, "workspace enrollment was revoked")
	}
	if record.ClaimCodeHash == "" || !record.Capabilities.MountWrite || !hello.Capabilities.MountWrite || record.RootLabel != sanitizeText(hello.RootLabel, "", maxRootLabelRunes) || record.Platform != sanitizeText(hello.Platform, "", maxPlatformRunes) {
		return p.NewProtocolError(p.CodeInvalidToken, "enrollment recovery scope differs")
	}
	intersected := p.IntersectCapabilities(record.Capabilities, hello.Capabilities)
	stored := record.Capabilities.NamesOrDerived()
	requested := intersected.NamesOrDerived()
	slices.Sort(stored)
	slices.Sort(requested)
	if !slices.Equal(stored, requested) {
		return p.NewProtocolError(p.CodeCapabilityNotAllowed, "enrollment recovery capability differs")
	}
	storedOperations := slices.Clone(record.Capabilities.Operations)
	requestedOperations := slices.Clone(intersected.Operations)
	slices.Sort(storedOperations)
	slices.Sort(requestedOperations)
	if record.Capabilities.MountLeaseProtocol != intersected.MountLeaseProtocol ||
		record.Capabilities.MountLeaseRequired != intersected.MountLeaseRequired ||
		(record.Capabilities.Operations == nil) != (intersected.Operations == nil) ||
		!slices.Equal(storedOperations, requestedOperations) {
		return p.NewProtocolError(p.CodeCapabilityNotAllowed, "enrollment recovery operation grant differs")
	}
	return nil
}

// RecoverEnrollment discovers only a previously claimed native workspace by
// its exact client-generated reconnect secret. No new enrollment is created.
// It remains usable after the one-time enrollment record has been pruned.
func (store *Store) RecoverEnrollment(ctx context.Context, hello p.Hello) (Workspace, string, error) {
	if !hello.ResumeEnrollment || hello.Token != hello.EnrollmentToken || !p.ValidEnrollmentToken(hello.EnrollmentToken) || hello.WorkspaceID != "" || hello.ConnectorID != "" {
		return Workspace{}, "", p.NewProtocolError(p.CodeInvalidToken, "invalid native enrollment recovery proof")
	}
	state, err := store.load(ctx)
	if err != nil {
		return Workspace{}, "", err
	}
	hash := hashToken(hello.EnrollmentToken)
	for _, r := range state.Workspaces {
		if r.ClaimCodeHash == "" || !equalHash(r.TokenHash, hash) {
			continue
		}
		if err = validateRecoveredEnrollment(r, hello); err != nil {
			return Workspace{}, "", err
		}
		return workspaceView(r), hello.EnrollmentToken, nil
	}
	return Workspace{}, "", p.NewProtocolError(p.CodeEnrollmentNotFound, "no claimed native enrollment; supply the original enrollment code")
}
