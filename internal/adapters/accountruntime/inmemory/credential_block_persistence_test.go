package inmemory

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/inferencegateway"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	"github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
)

type alwaysCurrentObservedCredentials struct{}

func (alwaysCurrentObservedCredentials) IsCurrentCredentialObservation(
	context.Context,
	accountcredentials.CredentialObservation,
) (bool, error) {
	return true, nil
}

func TestStaticCredentialRejectionPersistsUntilExplicitRecovery(t *testing.T) {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	runtime, err := New(func() time.Time { return now })
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	credential, err := codex.NewAPIKeyAuth(codex.APIKeyInput{APIKey: "sk-static-test"})
	if err != nil {
		t.Fatalf("NewAPIKeyAuth() error = %v", err)
	}
	accountRef, err := accountcore.DeriveAccountRef(credential)
	if err != nil {
		t.Fatalf("DeriveAccountRef() error = %v", err)
	}
	route, err := runtimecore.NewModelRoute(accountRef, "gpt-static-test")
	if err != nil {
		t.Fatalf("NewModelRoute() error = %v", err)
	}
	snapshot, err := accountapp.NewCredentialSnapshot(accountRef, "codex", credential, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("NewCredentialSnapshot() error = %v", err)
	}
	observation, err := accountcredentials.NewCredentialObservation(snapshot)
	if err != nil {
		t.Fatalf("NewCredentialObservation() error = %v", err)
	}
	if !observation.IsStaticSecret() {
		t.Fatal("test credential observation must be static secret")
	}
	classification, err := upstreamfailure.ObserveHTTP(http.StatusUnauthorized, nil, nil, now)
	if err != nil {
		t.Fatalf("ObserveHTTP() error = %v", err)
	}
	failure, err := attemptfailure.New(classification)
	if err != nil {
		t.Fatalf("attemptfailure.New() error = %v", err)
	}
	recorder, err := inferencegateway.NewObservedAttemptRecorder(runtime, alwaysCurrentObservedCredentials{})
	if err != nil {
		t.Fatalf("NewObservedAttemptRecorder() error = %v", err)
	}
	recorded, _, err := recorder.RecordFailureWithReceipt(context.Background(), route, observation, failure)
	if err != nil || !recorded {
		t.Fatalf("RecordFailureWithReceipt() = (%v, %v), want (true, nil)", recorded, err)
	}
	assertEligibility(t, runtime, route, runtimecore.EligibilityCredentialBlocked)
	// 远超原来的 30s 冷却：凭据被拒不能随时间自动重试，软冷却逃生阀也不能放行。
	now = now.Add(2 * time.Hour)
	assertEligibility(t, runtime, route, runtimecore.EligibilityCredentialBlocked)

	if err := runtime.ClearAccountBlock(context.Background(), accountRef, runtimecore.RecoveryCredentialsUpdated); err != nil {
		t.Fatalf("ClearAccountBlock() error = %v", err)
	}
	assertEligibility(t, runtime, route, runtimecore.EligibilityAvailable)
}

func TestCredentialBlockDoesNotExpireLikeTemporaryBlocks(t *testing.T) {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	runtime, err := New(func() time.Time { return now })
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	accountRef := testAccountRef(t)
	route, err := runtimecore.NewModelRoute(accountRef, "gpt-block-test")
	if err != nil {
		t.Fatalf("NewModelRoute() error = %v", err)
	}
	credentialFailure, err := attemptfailure.NewClassified(runtimecore.FailureCredentialRejected)
	if err != nil {
		t.Fatalf("NewClassified(credential_rejected) error = %v", err)
	}
	if err := runtime.RecordFailure(context.Background(), route, credentialFailure); err != nil {
		t.Fatalf("RecordFailure(credential_rejected) error = %v", err)
	}
	now = now.Add(time.Minute)
	assertEligibility(t, runtime, route, runtimecore.EligibilityCredentialBlocked)
	if err := runtime.ClearAccountBlock(context.Background(), accountRef, runtimecore.RecoveryCredentialsUpdated); err != nil {
		t.Fatalf("ClearAccountBlock() error = %v", err)
	}

	billingFailure, err := attemptfailure.NewClassified(runtimecore.FailureBillingBlocked)
	if err != nil {
		t.Fatalf("NewClassified(billing_blocked) error = %v", err)
	}
	if err := runtime.RecordFailure(context.Background(), route, billingFailure); err != nil {
		t.Fatalf("RecordFailure(billing_blocked) error = %v", err)
	}
	assertEligibility(t, runtime, route, runtimecore.EligibilityQuotaBlocked)
	// 非凭据硬阻塞仍按复核间隔到期，避免把所有阻塞都变成永久态。
	now = now.Add(runtimecore.BlockRecheckInterval + time.Second)
	assertEligibility(t, runtime, route, runtimecore.EligibilityAvailable)
}

func testAccountRef(t *testing.T) accountcore.AccountRef {
	t.Helper()
	credential, err := codex.NewAPIKeyAuth(codex.APIKeyInput{APIKey: "sk-block-test"})
	if err != nil {
		t.Fatalf("NewAPIKeyAuth() error = %v", err)
	}
	ref, err := accountcore.DeriveAccountRef(credential)
	if err != nil {
		t.Fatalf("DeriveAccountRef() error = %v", err)
	}
	return ref
}

func assertEligibility(
	t *testing.T,
	runtime *Runtime,
	route runtimecore.ModelRoute,
	want runtimecore.EligibilityStatus,
) {
	t.Helper()
	got, err := runtime.CheckEligibility(context.Background(), route)
	if err != nil {
		t.Fatalf("CheckEligibility() error = %v", err)
	}
	if got.Status() != want {
		t.Fatalf("CheckEligibility() status = %q, want %q", got.Status(), want)
	}
}
