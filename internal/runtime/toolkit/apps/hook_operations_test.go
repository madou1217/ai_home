package apps

import (
	"testing"

	"github.com/madou1217/ai_home/core/providers"
)

func TestConfiguredCodexInterruptTimeoutHonorsThreeSecondCeiling(t *testing.T) {
	profile := resolvedHookProfile{
		provider:    "codex",
		timeoutUnit: providers.HookTimeoutSeconds,
	}
	tests := []struct {
		name string
		opts Options
		want int
	}{
		{name: "default", want: codexInterruptHookTimeoutSeconds},
		{name: "legacy ten second override is clamped", opts: Options{HookTimeoutSeconds: 10}, want: codexInterruptHookTimeoutSeconds},
		{name: "shorter explicit timeout is preserved", opts: Options{HookTimeoutSeconds: 1}, want: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := configuredHookTimeout(profile, "Interrupt", test.opts); got != test.want {
				t.Fatalf("configuredHookTimeout() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestConfiguredHookTimeoutKeepsOtherEventsUnchanged(t *testing.T) {
	profile := resolvedHookProfile{
		provider:    "codex",
		timeoutUnit: providers.HookTimeoutSeconds,
	}
	if got := configuredHookTimeout(profile, "SessionStart", Options{}); got != defaultHookTimeoutSeconds {
		t.Fatalf("SessionStart timeout = %d, want %d", got, defaultHookTimeoutSeconds)
	}
}
