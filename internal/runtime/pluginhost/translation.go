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

	appplugins "github.com/madou1217/ai_home/application/pluginruntime"
	"github.com/madou1217/ai_home/internal/runtime/translation"
)

const TranslationProviderCapability = "translation.provider"

// TranslationProviderCatalog only leases already published bindings. It never
// calls prepare, restarts process plugins or starts a JS host during a read.
func (s *Service) TranslationProviderCatalog() translation.PluginSnapshot {
	if s == nil || s.runtime == nil {
		return translation.PluginSnapshot{}
	}
	snapshot := s.activeTranslationProviders()
	if s.bundledTranslation {
		snapshot.BundlesOnDemand = s.runtime.canLoadTranslationBundles()
	}
	return snapshot
}

// AcquireTranslationProviders activates release plugins for actual execution.
func (s *Service) AcquireTranslationProviders(ctx context.Context) translation.PluginSnapshot {
	if s == nil || s.runtime == nil {
		return translation.PluginSnapshot{}
	}
	if s.bundledTranslation {
		_ = s.runtime.ensureTranslationBundles(ctx)
	}
	return s.activeTranslationProviders()
}

func (s *Service) activeTranslationProviders() translation.PluginSnapshot {
	lease := s.runtime.Acquire()
	if lease == nil {
		return translation.PluginSnapshot{}
	}
	s.runtime.mu.Lock()
	host := s.runtime.host
	s.runtime.mu.Unlock()
	snapshot := translation.PluginSnapshot{Providers: map[string]translation.PluginProvider{}, Revision: fmt.Sprint(lease.Generation), Release: lease.Release}
	for _, binding := range lease.Snapshot.TranslationBindings {
		d, id, revision := binding.Descriptor, binding.ContributionID, binding.Revision
		if !translationBindingLive(host, lease.Generation, id, lease.Snapshot.ProcessContributions[id]) {
			continue
		}
		snapshot.Providers[d.ID] = translation.PluginProvider{Descriptor: d, Revision: revision, Execute: func(ctx context.Context, in translation.ExecuteRouteInput, cfg map[string]string, emit func(translation.StreamEvent)) translation.RunResult {
			if ctx.Err() != nil {
				return translationPluginFailure("translation_aborted", false)
			}
			value := map[string]any{"schemaVersion": 1, "kind": "translate", "provider": d.ID, "model": in.Route.Model, "operation": in.Operation, "text": in.Text, "source": in.Source, "target": in.Target, "glossary": in.Glossary, "formality": in.Formality, "config": cfg, "messages": in.Messages, "maxTokens": in.MaxTokens, "stream": d.Capabilities.Streaming}
			if d.Capabilities.Streaming {
				return s.executeTranslationStream(ctx, lease.Generation, id, value, d.Capabilities.StreamOptional, emit)
			}
			attemptCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			raw, err := s.runtime.invokeTranslation(attemptCtx, lease.Generation, id, value, 30*time.Second, nil)
			if err != nil || attemptCtx.Err() != nil {
				return translationInvocationFailure(ctx, attemptCtx, err, false)
			}
			return decodeTranslationResult(raw, false)

		}}
	}
	return snapshot
}

// Collect descriptors as part of candidate publication, not on the data plane.
// A malformed or conflicting contribution must not replace a healthy generation.
type translationBinding struct {
	Descriptor     translation.ProviderDescriptor
	ContributionID string
	Revision       string
}

func collectTranslationBindings(ctx context.Context, projection appplugins.Projection, owners map[string]translationPluginOwner, invoke func(context.Context, int64, string, any, time.Duration) (json.RawMessage, error)) (map[string]translationBinding, error) {
	bindings := map[string]translationBinding{}
	for _, item := range projection.ByCapability(TranslationProviderCapability) {
		owner, ok := owners[item.ID]
		if !ok || owner.ID == "" {
			return nil, fmt.Errorf("translation plugin owner missing: %s", item.ID)
		}
		raw, err := invoke(ctx, projection.Generation, item.ID, map[string]any{"schemaVersion": 1, "kind": "describe"}, 3*time.Second)
		var d translation.ProviderDescriptor
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &d) != nil || !translation.ValidatePluginDescriptor(d) || !item.Applies(d.ID, "", "") {
			return nil, fmt.Errorf("invalid translation provider descriptor: %s", item.ID)
		}
		if _, exists := translation.FindProviderDescriptor(d.ID); exists && owner.BundledProvider != d.ID {
			return nil, fmt.Errorf("reserved translation provider identity: %s", d.ID)
		}
		if owner.BundledProvider != "" && owner.BundledProvider != d.ID {
			return nil, fmt.Errorf("bundled translation identity mismatch: %s", item.ID)
		}
		if _, exists := bindings[d.ID]; exists {
			return nil, fmt.Errorf("duplicate translation provider identity: %s", d.ID)
		}
		d.ConfigOwner = owner.ID
		if owner.BundledProvider != "" {
			d.ConfigOwner = ""
		}
		if d.Metadata == nil {
			d.Metadata = map[string]string{}
		}
		// Host-owned metadata must not be spoofable by a descriptor.
		delete(d.Metadata, "bundled")
		d.Metadata["transport"] = "plugin"
		d.Metadata["pluginId"] = owner.ID
		if owner.BundledProvider != "" {
			d.Metadata["bundled"] = "true"
		}
		d.ClientFreeAdapter = ""
		bindings[d.ID] = translationBinding{Descriptor: d, ContributionID: item.ID, Revision: translationDescriptorRevision(owner.Revision, d)}
	}
	return bindings, nil
}

type translationPluginResult struct {
	Done  bool   `json:"done,omitempty"`
	Text  string `json:"text"`
	Error *struct {
		Code      string `json:"code"`
		Status    int    `json:"status"`
		Retryable bool   `json:"retryable"`
	} `json:"error,omitempty"`
}

func translationPluginFailure(code string, retryable bool) translation.RunResult {
	return translation.RunResult{Error: &translation.ExecutionError{Code: code, Message: "翻译插件执行失败", Retryable: retryable}}
}

// Distinguish a caller cancellation from an upstream/transport deadline.
func translationInvocationFailure(parent, attempt context.Context, err error, partial bool) translation.RunResult {
	if parent.Err() != nil || errors.Is(attempt.Err(), context.Canceled) {
		return translationPluginFailure("translation_aborted", false)
	}
	if errors.Is(attempt.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || errorCode(err) == "plugin_rpc_timeout" {
		return translationPluginFailure("translation_timeout", !partial)
	}
	return translationPluginFailure("translation_plugin_failed", !partial)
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
		return translation.RunResult{Error: &translation.ExecutionError{Code: code, Message: "翻译插件返回错误", Status: status, Retryable: result.Error.Retryable && code != "translation_aborted"}}
	}
	if strings.TrimSpace(result.Text) == "" && !(stream && result.Done) {
		return translationPluginFailure("translation_response_invalid", true)
	}
	return translation.RunResult{OK: true, Text: result.Text}
}

// executeTranslationStream uses existing protocol-v2 reverse calls. Each delta is
// acknowledged only after delivery; sequence and byte limits protect the stream.
func (s *Service) executeTranslationStream(ctx context.Context, generation int64, id string, value map[string]any, allowComplete bool, emit func(translation.StreamEvent)) translation.RunResult {
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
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
		result := translationInvocationFailure(parent, ctx, err, partial != "")
		if bad && ctx.Err() == nil {
			result = translationPluginFailure("translation_response_invalid", partial == "")
		}
		result.Text = partial
		return result
	}
	result := decodeTranslationResult(raw, true)
	if result.OK && partial == "" && allowComplete && strings.TrimSpace(result.Text) != "" {
		return result
	}
	if result.OK && (partial == "" || (result.Text != "" && result.Text != partial)) {
		result = translationPluginFailure("translation_response_invalid", partial == "")
	}
	result.Text = partial
	return result
}

type translationPluginOwner struct{ ID, Revision, BundledProvider string }

func translationPluginOwners(plugins []PluginSpec) map[string]translationPluginOwner {
	owners := map[string]translationPluginOwner{}
	for _, p := range plugins {
		for _, c := range mapSlice(p.Manifest, "contributes") {
			if stringField(c, "capability") != TranslationProviderCapability {
				continue
			}
			owner := translationPluginOwner{ID: p.PluginID, BundledProvider: p.BundledTranslation}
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
