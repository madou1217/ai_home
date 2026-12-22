package inferencegateway

import (
	"context"
	"testing"

	accountcore "github.com/madou1217/ai_home/core/accounts"
)

func TestFallbackPinnedAccountKeepsOriginalPinEvidence(t *testing.T) {
	ref, err := accountcore.ParseAccountRef("acct_00000000000000000001")
	if err != nil {
		t.Fatalf("parse account ref: %v", err)
	}
	ctx, err := WithPinnedAccount(context.Background(), ref)
	if err != nil {
		t.Fatalf("pin account: %v", err)
	}
	fallback := withoutPinnedAccount(ctx)
	if _, pinned := PinnedAccount(fallback); pinned {
		t.Fatal("fallback phase must not keep active account pin")
	}
	got, ok := FallbackPinnedAccount(fallback)
	if !ok || got != ref {
		t.Fatalf("fallback pin evidence = %q, %v; want %q, true", got, ok, ref)
	}
	if _, ok := FallbackPinnedAccount(context.Background()); ok {
		t.Fatal("unpinned request must not gain fallback pin evidence")
	}
}
