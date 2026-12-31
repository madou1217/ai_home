package main

import (
	"testing"

	"github.com/madou1217/ai_home/core/providers"
)

func TestBareLaunchExcludesExplicitPoolAndManagementVerbs(t *testing.T) {
	cases := []struct {
		name string
		rest []string
		want bool
	}{
		{name: "bare", rest: nil, want: true},
		{name: "native prompt", rest: []string{"hello"}, want: true},
		{name: "native model flag", rest: []string{"--model", "deepseek-v4.1-flash"}, want: true},
		{name: "native escape", rest: []string{"--", "--version"}, want: true},
		{name: "explicit pool", rest: []string{"pool"}, want: false},
		{name: "explicit relay", rest: []string{"relay"}, want: false},
		{name: "export", rest: []string{"export"}, want: false},
		{name: "import", rest: []string{"import"}, want: false},
		{name: "default", rest: []string{"default"}, want: false},
		{name: "effort", rest: []string{"effort"}, want: false},
		{name: "policy", rest: []string{"policy"}, want: false},
		{name: "mobile", rest: []string{"mobile"}, want: false},
		{name: "numeric account", rest: []string{"2"}, want: false},
		{name: "account ref", rest: []string{"acct_0123456789abcdef0123"}, want: false},
		{name: "desktop flag", rest: []string{"--desktop"}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := bareLaunchNeedsSelection(tc.rest); got != tc.want {
				t.Fatalf("bareLaunchNeedsSelection(%v)=%v, want %v", tc.rest, got, tc.want)
			}
		})
	}
}

func TestExplicitPoolUnsupportedMatchesProviderContract(t *testing.T) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	sawSupported, sawUnsupported := false, false
	for providerID := range launchProviders {
		definition, found := catalog.Get(providerID)
		if !found {
			t.Fatalf("launchProviders 含未知 Provider: %s", providerID)
		}
		supported := catalog.Supports(definition.ID, providers.CapabilityGatewayProfile)
		if supported {
			sawSupported = true
		} else {
			sawUnsupported = true
		}
		for _, token := range []string{"pool", "relay"} {
			got := explicitPoolUnsupported(providerID, []string{token})
			if got == supported {
				t.Fatalf("%s %s: explicitPoolUnsupported=%v, gateway_profile=%v", providerID, token, got, supported)
			}
		}
		if explicitPoolUnsupported(providerID, nil) {
			t.Fatalf("%s 裸启动不应判为不支持 pool", providerID)
		}
		if explicitPoolUnsupported(providerID, []string{"--model", "pool"}) {
			t.Fatalf("%s 非首 token 的 pool 参数不应触发 pool 校验", providerID)
		}
	}
	if !sawSupported || !sawUnsupported {
		t.Fatal("Provider 合同应同时包含支持与不支持 pool 的 Provider，测试矩阵失效")
	}
}

func TestExplicitPoolUnsupportedKnownProviders(t *testing.T) {
	for _, providerID := range []string{"agy", "kimi", "cline", "grok", "qoder", "qodercn", "kiro"} {
		if !explicitPoolUnsupported(providerID, []string{"pool"}) {
			t.Fatalf("%s 应不支持 pool", providerID)
		}
	}
	for _, providerID := range []string{"codex", "claude", "gemini", "opencode", "zcode", "codebuddy", "codebuddycn", "workbuddy", "workbuddycn"} {
		if explicitPoolUnsupported(providerID, []string{"pool"}) {
			t.Fatalf("%s 应支持 pool", providerID)
		}
	}
}
