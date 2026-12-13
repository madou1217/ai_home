package accountcredentials

import (
	"context"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// InspectLaunchCredential mirrors normal native resolution without contacting
// the provider. Never let scheduling consume a claim to discover a known
// failure or perform the first refresh for this credential generation.
func (resolver *Resolver) InspectLaunchCredential(ctx context.Context, provider string, ref accountcore.AccountRef) (needsRefresh bool, err error) {
	candidate, err := resolver.InspectRefreshCandidate(ctx, ref)
	if err != nil {
		return false, err
	}
	if candidate.Snapshot.ProviderID() != provider {
		return false, ErrCredentialIdentityChanged
	}
	now, err := resolver.currentTime()
	if err != nil || !refreshDue(candidate.ExpiresAt, candidate.Refreshable, now) {
		return false, err
	}
	valid := candidate.ExpiresAt.After(now)
	if candidate.Delegated {
		if valid {
			return false, nil
		}
		return false, ErrRefreshUnavailable
	}
	if failure, blocked := resolver.suppressedRefresh(candidate.Snapshot, now); blocked {
		switch {
		case failure.identityMismatch:
			return false, accountapp.ErrReauthenticationIdentityMismatch
		case valid:
			// The resolver permits this still-current access token until
			// expiry or the next normal refresh window, whichever is first.
			return false, nil
		case failure.reauthentication:
			return false, ErrReauthenticationRequired
		default:
			return false, ErrRefreshUnavailable
		}
	}
	return true, nil
}

// PrepareLaunchCredential uses the same singleflight, ownership, suppression
// and CAS as native launch. No credential leaves the resolver for scheduling.
func (resolver *Resolver) PrepareLaunchCredential(ctx context.Context, provider string, ref accountcore.AccountRef) error {
	binding, err := resolver.ResolveCredentialBinding(ctx, ref)
	if err != nil {
		return err
	}
	if binding.AccountRef() != ref || binding.ProviderID() != provider {
		return ErrCredentialIdentityChanged
	}
	return nil
}
