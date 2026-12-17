package sqliteaccount

import (
	"context"
	"fmt"
	"github.com/madou1217/ai_home/application/modelsettingssync"
	"github.com/madou1217/ai_home/core/inference"
	"testing"
	"time"
)

func TestRelayEffortPolicyPersistsAndIsolatesModels(t *testing.T) {
	ctx := context.Background()
	store, dir, catalog, refs := openRoutingExclusionStore(t)
	publishModels(t, store, refs[0], "gpt-5", "gpt-5-codex")
	publishModels(t, store, refs[1], "gpt-5")
	model := mustModelID(t, "gpt-5")
	other := mustModelID(t, "gpt-5-codex")
	if !store.RelayEffortAllowed(refs[0], model, "xhigh") || !store.RelayEffortAllowed(refs[0], model, "") {
		t.Fatal("default must be unrestricted")
	}
	save := func(raw string) {
		t.Helper()
		now := time.Now().UnixMilli()
		value := fmt.Sprintf(`{"accountModels":[{"id":"gpt-5","provider":"codex","accountRef":%q,"enabled":true,"relayEfforts":%s}]}`, refs[0].String(), raw)
		if _, err := store.SaveModelSettings(ctx, modelsettingssync.Document{Value: value, UpdatedAtMS: now}); err != nil {
			t.Fatal(err)
		}
	}
	save(`["xhigh","max"]`)
	for _, test := range []struct {
		effort inference.ReasoningEffort
		want   bool
	}{{"xhigh", true}, {"max", true}, {"high", false}, {"none", false}, {"", false}} {
		if got := store.RelayEffortAllowed(refs[0], model, test.effort); got != test.want {
			t.Errorf("effort %q -> %v want %v", test.effort, got, test.want)
		}
	}
	if !store.RelayEffortAllowed(refs[1], model, "high") || !store.RelayEffortAllowed(refs[0], other, "high") {
		t.Fatal("policy leaked across account or model")
	}
	publishModels(t, store, refs[0], "gpt-5", "gpt-5-codex")
	if store.RelayEffortAllowed(refs[0], model, "high") {
		t.Fatal("refresh erased policy")
	}
	reopened, err := Open(ctx, OpenOptions{AIHomeDir: dir, Catalog: catalog})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.RelayEffortAllowed(refs[0], model, "high") || !reopened.RelayEffortAllowed(refs[0], model, "xhigh") {
		t.Fatal("policy did not survive reopen")
	}
	save(`[]`)
	if store.RelayEffortAllowed(refs[0], model, "xhigh") || store.RelayEffortAllowed(refs[0], model, "") {
		t.Fatal("empty policy must exclude all requests")
	}
	save(`null`)
	if !store.RelayEffortAllowed(refs[0], model, "high") || !store.RelayEffortAllowed(refs[0], model, "") {
		t.Fatal("reset must inherit all")
	}
}
