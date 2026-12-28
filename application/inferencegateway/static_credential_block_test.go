package inferencegateway

import (
	"testing"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/inference"
)

func TestForStaticSecretKeepsAccountCredentialBlockDirective(t *testing.T) {
	responseFailure, err := inference.NewResponseFailure("credential_rejected", "上游拒绝当前凭据", true)
	if err != nil {
		t.Fatalf("NewResponseFailure() error = %v", err)
	}
	directive, err := runtimecore.DefaultBlockDirective(runtimecore.FailureCredentialRejected)
	if err != nil {
		t.Fatalf("DefaultBlockDirective(credential_rejected) error = %v", err)
	}
	failure, err := NewAttemptFailure(AttemptFailureInput{
		ResponseFailure:    responseFailure,
		RuntimeKind:        runtimecore.FailureCredentialRejected,
		ObservedHTTPStatus: 401,
		BlockDirective:     directive,
	})
	if err != nil {
		t.Fatalf("NewAttemptFailure() error = %v", err)
	}
	converted := failure.forStaticSecret()
	if converted.RuntimeKind() != runtimecore.FailureStaticCredentialRejected {
		t.Fatalf("forStaticSecret() kind = %q, want %q", converted.RuntimeKind(), runtimecore.FailureStaticCredentialRejected)
	}
	if converted.BlockDirective().Scope() != runtimecore.BlockScopeAccount ||
		converted.BlockDirective().RecoveryTrigger() != runtimecore.RecoveryCredentialsUpdated {
		t.Fatalf("forStaticSecret() directive = (%q,%q), want (account, credentials_updated)",
			converted.BlockDirective().Scope(), converted.BlockDirective().RecoveryTrigger())
	}
	if !converted.BlockDirective().IsValidFor(converted.RuntimeKind()) {
		t.Fatal("forStaticSecret() directive is not valid for static_credential_rejected")
	}
}
