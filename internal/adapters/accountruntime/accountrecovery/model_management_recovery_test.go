package accountrecovery

import (
	"context"
	"errors"
	"testing"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/internal/adapters/accountruntime/inmemory"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
)

type probeModelManagementStub struct {
	refreshErr error
}

func (stub probeModelManagementStub) ListAccountModels(
	context.Context,
	accountcore.AccountRef,
) ([]accountapp.AccountModel, error) {
	return nil, nil
}

func (stub probeModelManagementStub) RefreshAccountModels(
	context.Context,
	accountcore.AccountRef,
) ([]accountapp.AccountModel, error) {
	if stub.refreshErr != nil {
		return nil, stub.refreshErr
	}
	return nil, nil
}

func (stub probeModelManagementStub) SetManualModelPolicy(
	context.Context,
	accountcore.AccountRef,
	string,
	accountapp.ModelManualPolicy,
) ([]accountapp.AccountModel, error) {
	return nil, nil
}

func TestModelProbeSuccessClearsCredentialBlockOnlyAfterRealRefresh(t *testing.T) {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	runtime, err := inmemory.New(func() time.Time { return now })
	if err != nil {
		t.Fatalf("inmemory.New() error = %v", err)
	}
	accountRef := modelRecoveryTestAccountRef(t)
	route, err := runtimecore.NewModelRoute(accountRef, "gpt-probe-test")
	if err != nil {
		t.Fatalf("NewModelRoute() error = %v", err)
	}
	credentialFailure, err := attemptfailure.NewClassified(runtimecore.FailureCredentialRejected)
	if err != nil {
		t.Fatalf("NewClassified(credential_rejected) error = %v", err)
	}
	if err := runtime.RecordFailure(context.Background(), route, credentialFailure); err != nil {
		t.Fatalf("RecordFailure() error = %v", err)
	}
	decorator, err := NewModelManagement(probeModelManagementStub{}, runtime)
	if err != nil {
		t.Fatalf("NewModelManagement() error = %v", err)
	}
	if _, err := decorator.RefreshAccountModels(context.Background(), accountRef); err != nil {
		t.Fatalf("RefreshAccountModels() error = %v", err)
	}
	eligibility, err := runtime.CheckEligibility(context.Background(), route)
	if err != nil {
		t.Fatalf("CheckEligibility() error = %v", err)
	}
	if eligibility.Status() != runtimecore.EligibilityAvailable {
		t.Fatalf("eligibility after probe success = %q, want available", eligibility.Status())
	}

	// 手动模型策略更新没有访问上游，不是探测成功证据，不能解除凭据阻塞。
	if err := runtime.RecordFailure(context.Background(), route, credentialFailure); err != nil {
		t.Fatalf("RecordFailure() second error = %v", err)
	}
	if _, err := decorator.SetManualModelPolicy(context.Background(), accountRef, "gpt-probe-test", accountapp.ModelPolicyInherit); err != nil {
		t.Fatalf("SetManualModelPolicy() error = %v", err)
	}
	eligibility, err = runtime.CheckEligibility(context.Background(), route)
	if err != nil {
		t.Fatalf("CheckEligibility() second error = %v", err)
	}
	if eligibility.Status() != runtimecore.EligibilityCredentialBlocked {
		t.Fatalf("eligibility after manual policy = %q, want credential_blocked", eligibility.Status())
	}

	failed, err := NewModelManagement(probeModelManagementStub{refreshErr: errors.New("probe failed")}, runtime)
	if err != nil {
		t.Fatalf("NewModelManagement(failed) error = %v", err)
	}
	if _, err := failed.RefreshAccountModels(context.Background(), accountRef); err == nil {
		t.Fatal("RefreshAccountModels() expected probe failure")
	}
	eligibility, err = runtime.CheckEligibility(context.Background(), route)
	if err != nil {
		t.Fatalf("CheckEligibility() third error = %v", err)
	}
	if eligibility.Status() != runtimecore.EligibilityCredentialBlocked {
		t.Fatalf("eligibility after failed probe = %q, want credential_blocked", eligibility.Status())
	}
}

type credentialRecoveryRuntimeStub struct {
	recovered int
}

func (stub *credentialRecoveryRuntimeStub) ClearAccountBlock(
	context.Context,
	accountcore.AccountRef,
	runtimecore.RecoveryTrigger,
) error {
	return nil
}

func (stub *credentialRecoveryRuntimeStub) ClearModelBlocks(
	context.Context,
	accountcore.AccountRef,
	[]runtimecore.ModelID,
	runtimecore.RecoveryTrigger,
) error {
	return nil
}

func (stub *credentialRecoveryRuntimeStub) RecoverCredentialRejection(
	context.Context,
	accountcore.AccountRef,
) error {
	stub.recovered++
	return nil
}

func TestModelProbeSuccessUsesCredentialRecoveryCapability(t *testing.T) {
	accountRef := modelRecoveryTestAccountRef(t)
	runtime := &credentialRecoveryRuntimeStub{}
	decorator, err := NewModelManagement(probeModelManagementStub{}, runtime)
	if err != nil {
		t.Fatalf("NewModelManagement() error = %v", err)
	}
	if _, err := decorator.RefreshAccountModels(context.Background(), accountRef); err != nil {
		t.Fatalf("RefreshAccountModels() error = %v", err)
	}
	if runtime.recovered != 1 {
		t.Fatalf("RecoverCredentialRejection calls = %d, want 1", runtime.recovered)
	}
}

func modelRecoveryTestAccountRef(t *testing.T) accountcore.AccountRef {
	t.Helper()
	credential, err := codex.NewAPIKeyAuth(codex.APIKeyInput{APIKey: "sk-probe-recovery-test"})
	if err != nil {
		t.Fatalf("NewAPIKeyAuth() error = %v", err)
	}
	ref, err := accountcore.DeriveAccountRef(credential)
	if err != nil {
		t.Fatalf("DeriveAccountRef() error = %v", err)
	}
	return ref
}
