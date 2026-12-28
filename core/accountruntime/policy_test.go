package accountruntime

import "testing"

func TestStaticCredentialRejectedIsPersistentAccountCredentialBlock(t *testing.T) {
	policy, err := PolicyFor(FailureStaticCredentialRejected)
	if err != nil {
		t.Fatalf("PolicyFor(static_credential_rejected) error = %v", err)
	}
	if policy.Action() != ActionCredentialBlock {
		t.Fatalf("static_credential_rejected action = %q, want %q", policy.Action(), ActionCredentialBlock)
	}
	if policy.Recovery() != RecoveryCredentialsUpdated {
		t.Fatalf("static_credential_rejected recovery = %q, want %q", policy.Recovery(), RecoveryCredentialsUpdated)
	}
	directive, err := DefaultBlockDirective(FailureStaticCredentialRejected)
	if err != nil {
		t.Fatalf("DefaultBlockDirective(static_credential_rejected) error = %v", err)
	}
	if directive.Scope() != BlockScopeAccount || directive.RecoveryTrigger() != RecoveryCredentialsUpdated {
		t.Fatalf("static_credential_rejected directive = (%q,%q), want (account, credentials_updated)",
			directive.Scope(), directive.RecoveryTrigger())
	}
}
