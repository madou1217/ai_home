package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/translation"
)

const TranslationProviderCapability = "translation.provider"

// AcquireTranslationProviders binds discovery and execution to the same live generation.
func (s *Service) AcquireTranslationProviders(ctx context.Context) translation.PluginSnapshot {
	if s == nil || s.runtime == nil {
		return translation.PluginSnapshot{}
	}
	lease := s.runtime.Acquire()
	if lease == nil {
		return translation.PluginSnapshot{}
	}
	snapshot := translation.PluginSnapshot{Providers: map[string]translation.PluginProvider{}, Revision: fmt.Sprint(lease.Generation), Release: lease.Release}
	duplicates := map[string]bool{}
	for _, item := range lease.Snapshot.Projection.ByCapability(TranslationProviderCapability) {
		raw, err := s.runtime.Invoke(ctx, lease.Generation, item.ID, map[string]any{"schemaVersion": 1, "kind": "describe"}, 3*time.Second)
		if err != nil || len(raw) > 65536 {
			continue
		}
		var d translation.ProviderDescriptor
		if json.Unmarshal(raw, &d) != nil || !translation.ValidatePluginDescriptor(d) || !item.Applies(d.ID, "", "") {
			continue
		}
		// Plugin IDs are isolated from built-in credentials and cannot shadow them.
		if _, exists := translation.FindProviderDescriptor(d.ID); exists {
			continue
		}
		if _, exists := snapshot.Providers[d.ID]; exists {
			delete(snapshot.Providers, d.ID)
			duplicates[d.ID] = true
		}
		if duplicates[d.ID] {
			continue
		}
		d.ClientFreeAdapter = ""
		id := item.ID
		snapshot.Providers[d.ID] = translation.PluginProvider{Descriptor: d, Execute: func(ctx context.Context, in translation.ExecuteRouteInput, cfg map[string]string) translation.RunResult {
			failure := func(code string) translation.RunResult {
				return translation.RunResult{Error: &translation.ExecutionError{Code: code, Message: "翻译插件执行失败", Retryable: true}}
			}
			if ctx.Err() != nil {
				return failure("translation_aborted")
			}
			raw, err := s.runtime.Invoke(ctx, lease.Generation, id, map[string]any{"schemaVersion": 1, "kind": "translate", "provider": d.ID, "model": in.Route.Model, "operation": in.Operation, "text": in.Text, "source": in.Source, "target": in.Target, "glossary": in.Glossary, "formality": in.Formality, "config": cfg}, 30*time.Second)
			if err != nil {
				return failure("translation_plugin_failed")
			}
			var result struct {
				Text  string                    `json:"text"`
				Usage *translation.UsageSummary `json:"usage,omitempty"`
			}
			if len(raw) > translation.MaxAdapterResponseBytes || json.Unmarshal(raw, &result) != nil || strings.TrimSpace(result.Text) == "" {
				return failure("translation_response_invalid")
			}
			return translation.RunResult{OK: true, Text: result.Text, Usage: result.Usage}
		}}
	}
	return snapshot
}
