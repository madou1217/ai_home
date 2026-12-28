package aihserver

import (
	"context"
	"errors"
	"testing"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	runtimeinmemory "github.com/madou1217/ai_home/internal/adapters/accountruntime/inmemory"
	"github.com/madou1217/ai_home/internal/runtime/tokenrefreshdaemon"
)

func TestModelProbeSuccessAndKeyUpdateClearPersistedAuthInvalid(t *testing.T) {
	ctx := context.Background()
	store, _, catalog := openStatusRefresherStore(t)
	accountRef := registerStatusAccount(t, catalog, store)
	runtime, err := runtimeinmemory.NewWithStore(ctx, time.Now, store, nil)
	if err != nil {
		t.Fatalf("runtimeinmemory.NewWithStore() error = %v", err)
	}
	route, err := runtimecore.NewModelRoute(accountRef, "gpt-persisted-recovery")
	if err != nil {
		t.Fatalf("NewModelRoute() error = %v", err)
	}
	markBlocked := func() {
		t.Helper()
		marked, markErr := tokenrefreshdaemon.MarkAccountReauthRequired(
			ctx,
			store,
			runtime,
			accountRef,
			"模型目录认证被拒绝，请重新授权",
			time.Now(),
		)
		if markErr != nil || !marked {
			t.Fatalf("MarkAccountReauthRequired() = (%v, %v), want (true, nil)", marked, markErr)
		}
		eligibility, eligErr := runtime.CheckEligibility(ctx, route)
		if eligErr != nil || eligibility.Status() != runtimecore.EligibilityCredentialBlocked {
			t.Fatalf("CheckEligibility() blocked = (%q, %v), want credential_blocked", eligibility.Status(), eligErr)
		}
	}
	assertRecovered := func() {
		t.Helper()
		state, stateErr := store.GetAccountState(ctx, accountRef)
		if stateErr == nil {
			if status := state.DeriveStatus(time.Now()).Status(); status != "healthy" {
				t.Fatalf("persisted runtime status = %q, want healthy", status)
			}
		} else if !errors.Is(stateErr, accountapp.ErrAccountNotFound) {
			t.Fatalf("GetAccountState() error = %v", stateErr)
		}
		eligibility, eligErr := runtime.CheckEligibility(ctx, route)
		if eligErr != nil || eligibility.Status() != runtimecore.EligibilityAvailable {
			t.Fatalf("CheckEligibility() after recovery = (%q, %v), want available", eligibility.Status(), eligErr)
		}
	}

	markBlocked()
	recovery := modelRecoveryRuntime{runtime: runtime, store: store}
	if err := recovery.RecoverCredentialRejection(ctx, accountRef); err != nil {
		t.Fatalf("RecoverCredentialRejection() error = %v", err)
	}
	assertRecovered()

	markBlocked()
	credentialRotationCleanup{runtime: runtime, store: store}.ForgetAccount(accountRef)
	assertRecovered()
}
