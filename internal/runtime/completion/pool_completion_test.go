package completion

import (
	"testing"

	"github.com/madou1217/ai_home/core/providers"
)

func actionNames(actions []namedSummary) map[string]bool {
	names := make(map[string]bool, len(actions))
	for _, action := range actions {
		names[action.Name] = true
	}
	return names
}

// pool/relay 动作必须与 Provider 合同的 gateway_profile 能力一致。
func TestPoolActionVisibilityMatchesProviderContract(t *testing.T) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	withPool, withoutPool := 0, 0
	for _, definition := range catalog.List() {
		if !providerHasCLI(definition.ID) {
			continue
		}
		actions := actionNames(listProviderActions(definition.ID))
		want := supportsAihServerProfile(definition.ID)
		if actions["pool"] != want {
			t.Fatalf("%s pool 动作=%v，合同 gateway_profile=%v", definition.ID, actions["pool"], want)
		}
		if actions["relay"] != want {
			t.Fatalf("%s relay 动作=%v，合同 gateway_profile=%v", definition.ID, actions["relay"], want)
		}
		if want {
			withPool++
		} else {
			withoutPool++
		}
	}
	if withPool == 0 || withoutPool == 0 {
		t.Fatalf("Provider 矩阵应同时覆盖支持/不支持 pool：with=%d without=%d", withPool, withoutPool)
	}
}

func TestPoolActionCompletionOffersOnlyPoolFlags(t *testing.T) {
	context := resolverForTest()
	candidates := resolveCompletion([]string{"codex", "pool", ""}, context)
	for _, wanted := range []string{"--help", "--model", "-m"} {
		assertCandidate(t, candidates, wanted)
	}
	// pool 不接受账号或跨 Provider 目标；relay 才提供这些候选。
	assertNoCandidate(t, candidates, "41")
	assertNoCandidate(t, candidates, "claude")
	assertNoCandidate(t, candidates, "codex:41")
}

func TestPoolCompletionDoesNotLeakForUnsupportedProvider(t *testing.T) {
	context := resolverForTest()
	candidates := resolveCompletion([]string{"agy", "pool", ""}, context)
	assertNoCandidate(t, candidates, "--model")
	assertNoCandidate(t, candidates, "-m")
	actions := actionNames(listProviderActions("agy"))
	if actions["pool"] || actions["relay"] {
		t.Fatalf("agy 不应有 pool/relay 动作: %+v", actions)
	}
}

func TestPoolModelCompletionUsesGatewayCatalog(t *testing.T) {
	context := resolverForTest()
	for _, flag := range []string{"--model", "-m"} {
		candidates := resolveCompletion([]string{"codex", "pool", flag, ""}, context)
		assertCandidate(t, candidates, "gpt-6.2-sol")
		assertCandidate(t, candidates, "gpt-6.2-astra")
		prefix := resolveCompletion([]string{"codex", "pool", flag, "gpt-6.2-s"}, context)
		assertCandidate(t, prefix, "gpt-6.2-sol")
		assertNoCandidate(t, prefix, "gpt-6.2-astra")
	}
	afterModel := resolveCompletion([]string{"codex", "pool", "--model", "gpt-6.2-sol", ""}, context)
	assertCandidate(t, afterModel, "--model-alias")
	assertCandidate(t, afterModel, "--model")
}

func TestOpencodePoolEffortCompletion(t *testing.T) {
	context := resolverForTest()
	flags := resolveCompletion([]string{"opencode", "pool", ""}, context)
	assertCandidate(t, flags, "--effort")
	efforts := resolveCompletion([]string{"opencode", "pool", "--effort", ""}, context)
	if len(efforts) == 0 {
		t.Fatal("opencode pool --effort 应补全 effort 取值")
	}
	for _, candidate := range efforts {
		if candidate.Value == "high" {
			return
		}
	}
	t.Fatalf("opencode pool --effort 缺少 high 候选: %v", candidateValues(efforts))
}

func TestPoolCompletionMatrixForGatewayProviders(t *testing.T) {
	context := resolverForTest()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	count := 0
	for _, definition := range catalog.List() {
		if !providerHasCLI(definition.ID) || !supportsAihServerProfile(definition.ID) {
			continue
		}
		count++
		t.Run(definition.ID, func(t *testing.T) {
			flags := resolveCompletion([]string{definition.ID, "pool", ""}, context)
			assertCandidate(t, flags, "--model")
			assertCandidate(t, flags, "-m")
			models := resolveCompletion([]string{definition.ID, "pool", "--model", ""}, context)
			assertCandidate(t, models, "gpt-6.2-sol")
			session := resolveCompletion([]string{definition.ID, "pool", "--model", "gpt-6.2-sol", ""}, context)
			assertCandidate(t, session, "--model-alias")
		})
	}
	if count == 0 {
		t.Fatal("没有覆盖到支持 pool 的 CLI Provider")
	}
}

func TestPoolNativeEscapeCompletion(t *testing.T) {
	context := resolverForTest()
	context.nativeFlagLister = func(provider, current string) []nativeFlagEntry {
		if provider != "codex" {
			return nil
		}
		return []nativeFlagEntry{{Value: "--sandbox", Description: "原生沙箱旗标"}}
	}
	candidates := resolveCompletion([]string{"codex", "pool", "--", "-"}, context)
	assertCandidate(t, candidates, "--sandbox")
}
