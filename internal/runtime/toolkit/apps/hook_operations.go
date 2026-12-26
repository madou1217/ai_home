package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/codexpreferences"
	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
	"github.com/madou1217/ai_home/internal/runtime/providerconfigs"
	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
)

func hookReadFailure(profile resolvedHookProfile, target string, err error) HookDiagnosis {
	return HookDiagnosis{Supported: profile.supported, Provider: profile.provider, TargetPath: target, TargetKind: profile.targetKind, SyncMode: profile.syncMode, Events: profile.events, MissingEvents: profile.events, Reason: err.Error(), Error: err.Error()}
}
func installSingleProviderHook(ctx context.Context, cat *providers.Catalog, provider string, opts Options) HookOperationOutcome {
	profile := resolveProviderHookProfile(cat, provider)
	if len(opts.HookEvents) > 0 {
		profile.events = uniqueStrings(opts.HookEvents)
	}
	hookName := nonEmpty(strings.TrimSpace(opts.HookName), agyManagedHookName)
	if !profile.supported {
		return HookOperationOutcome{Provider: provider, Error: "unsupported_provider"}
	}
	targets := hookTargets(profile, opts)
	outcome := HookOperationOutcome{DryRun: opts.HookDryRun, Provider: provider, TargetPath: firstHookTarget(targets), TargetPaths: targets, TargetKind: profile.targetKind, Events: profile.events}
	if len(targets) == 0 {
		outcome.Error = "hook_target_missing"
		return outcome
	}
	if profile.adapter == providers.HookAdapterOpenCodePlugin {
		if info, err := os.Lstat(targets[0]); err == nil && info.Mode()&os.ModeSymlink != 0 {
			outcome.Error = "hook_plugin_symlink_conflict"
			return outcome
		}
	}

	var features *CodexFeaturesView
	if profile.featureFlag {
		// Validate Codex preferences before touching the separate hooks JSON file.
		home := ResolveHostHome(opts)
		doc, err := codexpreferences.Read(filepath.Join(home, providerroot.ConfigDir("codex")))
		if err != nil {
			outcome.Error = err.Error()
			return outcome
		}
		raw, err := os.ReadFile(doc.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			outcome.Error = err.Error()
			return outcome
		}
		if len(raw) > 0 && !providerconfigs.ValidateContent(string(raw), "toml").Valid {
			outcome.Error = "hook_codex_config_invalid"
			return outcome
		}
	}
	transform := hookInstallTransform(profile, hookName, provider, opts)
	changed := false
	failures := []string{}
	for _, target := range targets {
		targetChanged, err := updateHookFile(target, opts.HookDryRun, transform)
		changed = changed || targetChanged
		if err != nil {
			failures = append(failures, target+": "+err.Error())
		}
	}
	if len(failures) > 0 {
		outcome.Error = strings.Join(failures, "; ")
		outcome.Changed = changed
		return outcome
	}
	if profile.featureFlag {
		value, err := enableCodexHooksFeatureSafe(ctx, opts)
		features = &value
		if err != nil {
			outcome.Error = err.Error()
			outcome.Changed = changed
			outcome.CodexFeatures = features
			return outcome
		}
		changed = changed || value.Changed
	}
	outcome.OK = true
	outcome.Changed = changed
	outcome.CodexFeatures = features
	if profile.adapter == providers.HookAdapterOpenCodePlugin {
		outcome.TargetKind = "plugin.js"
	}
	return outcome
}

// hookInstallTransform writes the managed handlers into one hook document.
// Every projection target gets the same document; only the file differs.
func hookInstallTransform(profile resolvedHookProfile, hookName, provider string, opts Options) func(configsnapshot.Snapshot) ([]byte, bool, error) {
	return func(before configsnapshot.Snapshot) ([]byte, bool, error) {
		if profile.adapter == providers.HookAdapterOpenCodePlugin {
			if before.Exists && !ownedOpenCodeSource(before.Content) {
				return nil, false, errors.New("hook_plugin_ownership_conflict")
			}
			return []byte(buildOpenCodePluginSource(providersessionhook.SenderExecutable(opts.SenderExecPath, resolvePlatform(opts)))), false, nil
		}
		object, err := parseHookDocument(profile.adapter, before)
		if err != nil {
			return nil, false, err
		}
		next := cloneJSONMap(object)
		if profile.adapter == providers.HookAdapterZCodeConfigHooks {
			hooks, _ := next["hooks"].(map[string]any)
			if hooks == nil {
				hooks = map[string]any{}
			}
			hooks["enabled"] = true
			events, _ := hooks["events"].(map[string]any)
			cleaned, _ := removeManagedHandlersFromHooksMap(events, provider)
			for _, event := range profile.events {
				handler := map[string]any{"type": "command", "command": resolveSenderCommand(profile, event, opts), "timeoutMs": configuredHookTimeout(profile, event, opts), "shell": true, "enabled": true}
				group := map[string]any{"hooks": []any{handler}}
				existing, _ := cleaned[event].([]any)
				cleaned[event] = append(existing, group)
			}
			hooks["events"] = cleaned
			next["hooks"] = hooks
		} else if profile.adapter == providers.HookAdapterAgyNamedHooks {
			hook := map[string]any{}
			if prior, exists := next[hookName]; exists {
				if !agyHookOwned(prior, provider) {
					return nil, false, errors.New("hook_entry_ownership_conflict")
				}
				hook = cloneJSONMap(prior.(map[string]any))
			}
			hook["enabled"] = true
			for _, event := range profile.events {
				handler := map[string]any{"type": "command", "command": resolveSenderCommand(profile, event, opts), "timeout": configuredHookTimeout(profile, event, opts)}
				if event == "PreToolUse" || event == "PostToolUse" {
					hook[event] = []any{map[string]any{"matcher": "*", "hooks": []any{handler}}}
				} else {
					hook[event] = []any{handler}
				}
			}
			next[hookName] = hook
		} else {
			hooks, _ := next["hooks"].(map[string]any)
			cleaned, _ := removeManagedHandlersFromHooksMap(hooks, provider)
			for _, event := range profile.events {
				handler := map[string]any{"type": "command", "command": resolveSenderCommand(profile, event, opts), "timeout": configuredHookTimeout(profile, event, opts)}
				group := map[string]any{"hooks": []any{handler}}
				if matcher := profile.eventMatchers[event]; matcher != "" {
					group["matcher"] = matcher
				}
				existing, _ := cleaned[event].([]any)
				cleaned[event] = append(existing, group)
			}
			next["hooks"] = cleaned
		}
		// Compare semantic JSON before rewriting: a repeated install must not change
		// formatting, numeric spelling, mode or inode of an already configured file.
		prior, _ := json.Marshal(object)
		following, err := json.Marshal(next)
		if err != nil {
			return nil, false, err
		}
		if bytes.Equal(prior, following) {
			return nil, false, nil
		}
		encoded, err := json.MarshalIndent(next, "", "  ")
		return append(encoded, '\n'), false, err
	}
}

func uninstallSingleProviderHook(cat *providers.Catalog, provider string, opts Options) HookOperationOutcome {
	profile := resolveProviderHookProfile(cat, provider)
	if len(opts.HookEvents) > 0 {
		profile.events = uniqueStrings(opts.HookEvents)
	}
	hookName := nonEmpty(strings.TrimSpace(opts.HookName), agyManagedHookName)
	if !profile.supported {
		return HookOperationOutcome{Provider: provider, Error: "unsupported_provider"}
	}
	targets := hookTargets(profile, opts)
	out := HookOperationOutcome{DryRun: opts.HookDryRun, Provider: provider, TargetPath: firstHookTarget(targets), TargetPaths: targets, TargetKind: profile.targetKind}
	if len(targets) == 0 {
		out.Error = "hook_target_missing"
		return out
	}

	transform := hookUninstallTransform(profile, hookName, provider)
	changed := false
	failures := []string{}
	for _, target := range targets {
		initial, readErr := configsnapshot.Read(target)
		if readErr != nil && !errors.Is(readErr, configsnapshot.ErrRecovery) {
			failures = append(failures, target+": "+readErr.Error())
			continue
		}
		if readErr == nil && !initial.Exists {
			continue
		}
		if profile.adapter == providers.HookAdapterOpenCodePlugin {
			if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
				failures = append(failures, "hook_plugin_symlink_conflict")
				continue
			}
		}
		targetChanged, err := updateHookFile(target, opts.HookDryRun, transform)
		changed = changed || targetChanged
		if err != nil {
			failures = append(failures, target+": "+err.Error())
		}
	}
	out.OK = len(failures) == 0
	out.Changed = changed
	if len(failures) > 0 {
		out.Error = strings.Join(failures, "; ")
	}
	return out
}

// hookUninstallTransform removes only the managed handlers from one document.
func hookUninstallTransform(profile resolvedHookProfile, hookName, provider string) func(configsnapshot.Snapshot) ([]byte, bool, error) {
	return func(before configsnapshot.Snapshot) ([]byte, bool, error) {
		if !before.Exists {
			return nil, false, nil
		}
		if profile.adapter == providers.HookAdapterOpenCodePlugin {
			if !ownedOpenCodeSource(before.Content) {
				return nil, false, errors.New("hook_plugin_ownership_conflict")
			}
			return nil, true, nil
		}
		object, err := parseHookDocument(profile.adapter, before)
		if err != nil {
			return nil, false, err
		}
		next := cloneJSONMap(object)
		changed := false
		if profile.adapter == providers.HookAdapterZCodeConfigHooks {
			hooks, _ := next["hooks"].(map[string]any)
			events, _ := hooks["events"].(map[string]any)
			cleaned, removed := removeManagedHandlersFromHooksMap(events, provider)
			if removed {
				if len(cleaned) > 0 {
					hooks["events"] = cleaned
				} else {
					delete(hooks, "events")
				}
				if len(hooks) == 0 {
					delete(next, "hooks")
				} else {
					next["hooks"] = hooks
				}
			}
			changed = removed
		} else if profile.adapter == providers.HookAdapterAgyNamedHooks {
			if prior, exists := next[hookName]; exists {
				if !agyHookOwned(prior, provider) {
					return nil, false, errors.New("hook_entry_ownership_conflict")
				}
				kept := cloneJSONMap(prior.(map[string]any))
				for key := range kept {
					if key == "enabled" {
						delete(kept, key)
						continue
					}
					if agyKnownEvent(key) {
						delete(kept, key)
					}
				}
				if len(kept) == 0 {
					delete(next, hookName)
				} else {
					next[hookName] = kept
				}
				changed = true
			}
		} else {
			hooks, _ := next["hooks"].(map[string]any)
			cleaned, removed := removeManagedHandlersFromHooksMap(hooks, provider)
			changed = removed
			if changed {
				if len(cleaned) > 0 {
					next["hooks"] = cleaned
				} else {
					delete(next, "hooks")
				}
			}
		}
		if !changed {
			return nil, false, nil
		}
		encoded, err := json.MarshalIndent(next, "", "  ")
		return append(encoded, '\n'), false, err
	}
}

func isManagedCommandString(cmd, provider string) bool {
	if !strings.Contains(cmd, managedHookMarker) {
		return false
	}
	return providersessionhook.ReferencesProvider(cmd, provider)
}

// InstallProviderHooks is the shared explicit write port, without inventory or
// implicit client installation. Toolkit/WebUI/Node all delegate here.
func InstallProviderHooks(ctx context.Context, provider string, opts Options) HookOperationOutcome {
	return installSingleProviderHook(ctx, resolveCatalog(opts), provider, opts)
}
func UninstallProviderHooks(provider string, opts Options) HookOperationOutcome {
	return uninstallSingleProviderHook(resolveCatalog(opts), provider, opts)
}
func updateHookFile(target string, dry bool, transform func(configsnapshot.Snapshot) ([]byte, bool, error)) (bool, error) {
	if !dry {
		return configsnapshot.Update(target, transform)
	}
	before, err := configsnapshot.Read(target)
	if err != nil {
		return false, err
	}
	next, remove, err := transform(before)
	if err != nil {
		return false, err
	}
	if remove {
		return before.Exists, nil
	}
	return next != nil && !bytes.Equal(next, before.Content), nil
}

func configuredHookTimeout(profile resolvedHookProfile, event string, opts Options) int {
	if profile.provider == "codex" && event == "Interrupt" {
		timeout := opts.HookTimeoutSeconds
		if timeout <= 0 {
			timeout = codexInterruptHookTimeoutSeconds
		}
		return min(codexInterruptHookTimeoutSeconds, max(1, timeout))
	}
	if profile.timeoutUnit == providers.HookTimeoutMilliseconds {
		if opts.HookTimeoutMilliseconds > 0 {
			return max(100, opts.HookTimeoutMilliseconds)
		}
		if opts.HookTimeoutSeconds > 0 {
			return max(100, opts.HookTimeoutSeconds*1000)
		}
	} else if opts.HookTimeoutSeconds > 0 {
		return max(1, opts.HookTimeoutSeconds)
	}
	return hookHandlerTimeout(profile, event)
}
