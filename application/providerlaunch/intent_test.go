package providerlaunch

import (
	"strings"
	"testing"

	"github.com/madou1217/ai_home/core/providers"
)

func TestParseLaunchIntentExplicitGatewayModes(t *testing.T) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("创建 Provider Catalog 失败: %v", err)
	}
	cases := []struct {
		name            string
		arguments       []string
		wantMode        LaunchMode
		wantExplicit    bool
		wantPinned      bool
		wantError       bool
		wantArgsContain string
	}{
		{name: "bare", wantMode: LaunchModeGatewayRelay, wantExplicit: false},
		{name: "bare native args", arguments: []string{"--model", "gpt-5.5"}, wantMode: LaunchModeGatewayRelay, wantExplicit: false, wantArgsContain: "--model"},
		{name: "pool", arguments: []string{"pool"}, wantMode: LaunchModeGatewayRelay, wantExplicit: true},
		{name: "pool native args", arguments: []string{"pool", "--model", "deepseek-v4.1-flash"}, wantMode: LaunchModeGatewayRelay, wantExplicit: true, wantArgsContain: "deepseek-v4.1-flash"},
		{name: "pool rejects account id", arguments: []string{"pool", "2"}, wantError: true},
		{name: "pool rejects cross provider", arguments: []string{"pool", "claude", "2"}, wantError: true},
		{name: "relay", arguments: []string{"relay"}, wantMode: LaunchModeGatewayRelay, wantExplicit: true},
		{name: "relay account", arguments: []string{"relay", "2"}, wantMode: LaunchModeGatewayRelay, wantExplicit: true, wantPinned: true},
		{name: "numeric native", arguments: []string{"2", "--model", "x"}, wantMode: LaunchModeNativeDirect, wantExplicit: false, wantPinned: true, wantArgsContain: "x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent, err := ParseLaunchIntent(catalog, "codex", tc.arguments)
			if tc.wantError {
				if err == nil {
					t.Fatalf("期望解析失败，实际 intent=%v", intent)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if intent.Mode() != tc.wantMode {
				t.Fatalf("mode=%s, want %s", intent.Mode(), tc.wantMode)
			}
			if intent.ExplicitGateway() != tc.wantExplicit {
				t.Fatalf("ExplicitGateway=%v, want %v", intent.ExplicitGateway(), tc.wantExplicit)
			}
			if intent.HasPinnedAccount() != tc.wantPinned {
				t.Fatalf("HasPinnedAccount=%v, want %v", intent.HasPinnedAccount(), tc.wantPinned)
			}
			if tc.wantArgsContain != "" {
				if !strings.Contains(strings.Join(intent.Arguments(), " "), tc.wantArgsContain) {
					t.Fatalf("arguments=%v 缺少 %q", intent.Arguments(), tc.wantArgsContain)
				}
			}
		})
	}
}
