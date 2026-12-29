package aihserver

import (
	"context"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionownership"
)

func TestHookSessionOwnershipResolvesProviderFromAccountRef(t *testing.T) {
	store, aiHomeDir, catalog := openStatusRefresherStore(t)
	ref := registerStatusAccount(t, catalog, store)
	// 构造环境：hook 命令因共享 settings 传了 provider="codebuddy"，但 accountRef 对应的是 codex 账号。
	effects := &hookAccountSideEffects{aiHomeDir: aiHomeDir, store: store}
	effects.RecordSessionOwner(context.Background(), "codebuddy", "sess-provider-check", ref.String(), false, time.Now())

	owners := sessionownership.LoadAll(aiHomeDir)
	if owners["codex"]["sess-provider-check"] != ref.String() {
		t.Fatalf("owner provider not resolved from accountRef: %+v", owners)
	}
	if _, wrong := owners["codebuddy"]["sess-provider-check"]; wrong {
		t.Fatalf("owner was written under hook --provider label instead of account provider_id: %+v", owners)
	}
}
