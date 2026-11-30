package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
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
		owner, ok := lease.Snapshot.TranslationOwners[item.ID]
		if !ok || owner.ID == "" {
			continue
		}
		d.ConfigOwner = owner.ID
		d.ClientFreeAdapter = ""
		id := item.ID
		snapshot.Providers[d.ID] = translation.PluginProvider{Descriptor: d, Revision: translationDescriptorRevision(owner.Revision, d), Execute: func(ctx context.Context, in translation.ExecuteRouteInput, cfg map[string]string, emit func(translation.StreamEvent)) translation.RunResult {
			failure := func(code string) translation.RunResult {
				return translation.RunResult{Error: &translation.ExecutionError{Code: code, Message: "翻译插件执行失败", Retryable: true}}
			}
			if ctx.Err() != nil {
				return failure("translation_aborted")
			}
			value := map[string]any{"schemaVersion": 1, "kind": "translate", "provider": d.ID, "model": in.Route.Model, "operation": in.Operation, "text": in.Text, "source": in.Source, "target": in.Target, "glossary": in.Glossary, "formality": in.Formality, "config": cfg, "messages": in.Messages, "maxTokens": in.MaxTokens, "stream": d.Capabilities.Streaming}
			if d.Capabilities.Streaming {
				return s.executeTranslationStream(ctx, lease.Generation, id, value, emit)
			}
			raw, err := s.runtime.invokeTranslation(ctx, lease.Generation, id, value, 30*time.Second, nil)
			if err != nil {
				return failure("translation_plugin_failed")
			}
			return decodeTranslationResult(raw, false)

		}}
	}
	return snapshot
}

type translationPluginResult struct {
	Done  bool                      `json:"done,omitempty"`
	Text  string                    `json:"text"`
	Usage *translation.UsageSummary `json:"usage,omitempty"`
	Error *struct {
		Code      string `json:"code"`
		Status    int    `json:"status"`
		Retryable bool   `json:"retryable"`
	} `json:"error,omitempty"`
}

func translationPluginFailure(code string, retryable bool) translation.RunResult {
	return translation.RunResult{Error: &translation.ExecutionError{Code: code, Message: "翻译插件执行失败", Retryable: retryable}}
}
func decodeTranslationResult(raw json.RawMessage, stream bool) translation.RunResult {
	var result translationPluginResult
	if len(raw) > translation.MaxAdapterResponseBytes || json.Unmarshal(raw, &result) != nil {
		return translationPluginFailure("translation_response_invalid", true)
	}
	if result.Error != nil {
		code := "translation_plugin_failed"
		switch result.Error.Code {
		case "translation_auth_failed", "translation_rate_limited", "translation_quota_exceeded", "translation_timeout", "translation_config_invalid", "translation_language_unsupported", "translation_response_invalid", "translation_aborted":
			code = result.Error.Code
		}
		status := result.Error.Status
		if status < 400 || status > 599 {
			status = 0
		}
		return translation.RunResult{Error: &translation.ExecutionError{Code: code, Message: "翻译插件返回错误", Status: status, Retryable: result.Error.Retryable}}
	}
	if strings.TrimSpace(result.Text) == "" && !(stream && result.Done) {
		return translationPluginFailure("translation_response_invalid", true)
	}
	return translation.RunResult{OK: true, Text: result.Text, Usage: result.Usage}
}

// executeTranslationStream uses existing protocol-v2 reverse calls. Each delta is
// acknowledged only after delivery; sequence and byte limits protect the stream.
func (s *Service) executeTranslationStream(ctx context.Context, generation int64, id string, value map[string]any, emit func(translation.StreamEvent)) translation.RunResult {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var mu sync.Mutex
	var text strings.Builder
	next := 1
	closed := false
	invalid := false
	onCall := func(callCtx context.Context, method string, raw json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if closed || ctx.Err() != nil || callCtx.Err() != nil {
			return nil, context.Canceled
		}
		var delta struct {
			Sequence int    `json:"sequence"`
			Content  string `json:"content"`
		}
		if method != "translation.delta" || len(raw) > 65536 || json.Unmarshal(raw, &delta) != nil || delta.Sequence != next || delta.Content == "" || text.Len()+len(delta.Content) > translation.MaxAdapterResponseBytes {
			invalid = true
			return nil, errors.New("translation_delta_invalid")
		}
		text.WriteString(delta.Content)
		next++
		if emit != nil {
			emit(translation.StreamEvent{Type: "delta", Content: delta.Content})
		}
		return map[string]any{"sequence": delta.Sequence}, nil
	}
	raw, err := s.runtime.invokeTranslation(ctx, generation, id, value, 2*time.Minute, onCall)
	mu.Lock()
	closed = true
	partial := text.String()
	bad := invalid
	mu.Unlock()
	if err != nil || bad || ctx.Err() != nil {
		result := translationPluginFailure("translation_stream_failed", partial == "")
		if ctx.Err() != nil {
			result = translationPluginFailure("translation_aborted", false)
		}
		result.Text = partial
		return result
	}
	result := decodeTranslationResult(raw, true)
	if result.OK && (partial == "" || (result.Text != "" && result.Text != partial)) {
		result = translationPluginFailure("translation_response_invalid", partial == "")
	}
	result.Text = partial
	return result
}

type translationPluginOwner struct{ ID, Revision string }

func translationPluginOwners(plugins []PluginSpec) map[string]translationPluginOwner {
	owners := map[string]translationPluginOwner{}
	for _, p := range plugins {
		for _, c := range mapSlice(p.Manifest, "contributes") {
			if stringField(c, "capability") != TranslationProviderCapability {
				continue
			}
			owner := translationPluginOwner{ID: p.PluginID}
			if p.Digest != "" {
				raw, err := json.Marshal([]any{p.PluginID, p.Version, p.Digest, p.InstanceID, p.Configuration})
				if err == nil {
					sum := sha256.Sum256(raw)
					owner.Revision = hex.EncodeToString(sum[:])
				}
			}
			owners[stringField(c, "id")] = owner
		}
	}
	return owners
}
func translationDescriptorRevision(revision string, d translation.ProviderDescriptor) string {
	if revision == "" {
		return ""
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(revision), raw...))
	return hex.EncodeToString(sum[:])
}
