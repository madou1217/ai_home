package desktoptranslation

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/desktopprotocol"
	"github.com/madou1217/ai_home/internal/runtime/translation"
)

// queue is latest-wins, with one executing and one pending operation. Stale operations
// may finish their transport cleanup but can never publish into a newer selection.
func (s *Service) queue(source context.Context, event map[string]any) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.mu.Lock()
	if s.closed || !s.enabled || source == nil || source.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.cancelLocked()
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Minute)
	delivery, deliveryCancel := context.WithCancel(s.ctx)
	s.deliveryCancel = deliveryCancel
	op := &operation{event: event, epoch: s.epoch, ctx: ctx, cancel: cancel, delivery: delivery}
	s.pending = op
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}
func (s *Service) run() {
	defer close(s.workerDone)
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.notify:
			for {
				s.mu.Lock()
				op := s.pending
				s.pending = nil
				if op != nil {
					s.active = op
				}
				s.mu.Unlock()
				if op == nil {
					break
				}
				s.execute(op)
				op.cancel()
				s.mu.Lock()
				if s.active == op {
					s.active = nil
				}
				s.mu.Unlock()
			}
		}
	}
}
func (s *Service) emit(op *operation, event map[string]any) bool {
	s.controlMu.Lock()
	s.mu.Lock()
	valid := !s.closed && s.active == op && s.epoch == op.epoch && op.ctx.Err() == nil
	s.mu.Unlock()
	s.controlMu.Unlock()
	if !valid {
		return false
	}
	event["id"] = op.event["id"]
	if generation, ok := op.event["generation"]; ok {
		event["generation"] = generation
	}
	// Admission may wait for pipe capacity; never hold controlMu while waiting.
	// A superseding selection cancels delivery, and the writer drops stale frames.
	if err := s.launcher.SendOrderedContext(op.ctx, op.delivery, event); err != nil {
		if op.ctx.Err() == nil && op.delivery.Err() == nil {
			timeout, cancel := context.WithTimeout(op.delivery, time.Second)
			_ = s.launcher.SendOrderedContext(timeout, op.delivery, map[string]any{"type": "error", "id": op.event["id"], "code": "translation_delivery_failed", "message": "翻译结果未能完整交付，已保留部分结果"})
			cancel()
		}
		op.cancel()
		return false
	}
	return true
}
func (s *Service) execute(op *operation) {
	s.mu.Lock()
	settings := s.settings
	target := s.target
	s.mu.Unlock()
	text := strings.TrimSpace(desktopprotocol.Text(op.event["text"]))
	if text == "" || desktopprotocol.Units(text) > 8000 {
		return
	}
	source := desktopprotocol.Text(op.event["source"])
	if source == "" {
		source = "auto"
	}
	targetLanguage := desktopprotocol.Text(op.event["target"])
	if targetLanguage == "" {
		targetLanguage = settings.Target
	}
	policy := desktopprotocol.Text(op.event["targetPolicy"])
	if policy == "" {
		policy = settings.TargetPolicy
	}
	model := strings.TrimSpace(desktopprotocol.Text(op.event["model"]))
	provider := strings.TrimSpace(desktopprotocol.Text(op.event["provider"]))
	routes := selectionRoutes(settings.Routes)
	if provider == "" && model != "" {
		for _, route := range routes {
			if route.Enabled {
				provider = route.ModelProvider
				if provider == "" && settings.ExecutionTarget == "direct-provider" {
					provider = route.Provider
				}
				break
			}
		}
		if provider == "" {
			provider = settings.Provider
		}
	}
	if model != "" {
		if settings.ExecutionTarget == "aih-server" {
			routes = nil
		} else {
			routes = selectedRoutes(routes, provider, model)
		}
	} else if settings.ExecutionTarget == "aih-server" && len(routes) == 0 {
		routes = nil
	}
	var plugins translation.PluginSnapshot
	if settings.ExecutionTarget == "direct-provider" {
		plugins = s.executor.acquirePlugins(op.ctx)
		defer plugins.Close()
	}
	if op.event["type"] == "translate-intent" {
		detectText := text
		if desktopprotocol.Units(detectText) > 4000 {
			detectText = string([]rune(detectText)[:min(4000, len([]rune(detectText)))])
		}
		detection := translation.DetectLanguage(detectText)
		intent := translation.ResolveLanguageIntent(translation.LanguageIntentInput{Source: "auto", Target: targetLanguage, Detected: detection.Code, Confidence: detection.Confidence, AllowAutoSource: translation.RoutesAllowAutoSource(routes, "selection", settings.ExecutionTarget == "aih-server", plugins), TargetPolicy: policy})
		if intent.State == "same_language" && policy != "explicit" {
			if strings.HasPrefix(detection.Code, "zh") {
				targetLanguage = "en"
			} else {
				targetLanguage = "zh-Hans"
			}
			source = detection.Code
			policy = "explicit"
		} else if intent.State != "ready" {
			suggested := []string{}
			for _, lang := range translation.ListLanguages() {
				if lang.Code != intent.Source {
					suggested = append(suggested, lang.Code)
				}
				if len(suggested) == 3 {
					break
				}
			}
			s.emit(op, map[string]any{"type": "confirmation", "state": intent.State, "detected": detection.Code, "confidence": detection.Confidence, "target": targetLanguage, "suggestedTargets": suggested})
			return
		} else {
			source = intent.Source
			targetLanguage = intent.Target
		}
	}
	request := TranslationRequest{Text: text, Source: source, Target: targetLanguage, Policy: policy, Model: model, Provider: provider, Routes: routes, ExecutionTarget: settings.ExecutionTarget, ServerTarget: target, plugins: &plugins}
	s.emit(op, map[string]any{"type": "start", "from": source, "to": targetLanguage, "model": model, "provider": provider})
	partial := false
	errorSent := false
	var delivered strings.Builder
	emit := func(event translation.StreamEvent) {
		if errorSent {
			return
		}
		if event.Type == "delta" && event.Content != "" {
			for _, chunk := range outputChunks(event.Content) {
				copy := event
				copy.Content = chunk
				if !s.emit(op, toMap(copy)) {
					errorSent = true
					return
				}
				delivered.WriteString(chunk)
				partial = true
			}
			return
		}
		// The executor's result, not a provisional done frame, owns completion.
		if event.Type == "done" {
			return
		}
		// attempt_success/failure and routing diagnostics are internal events.
		// The v1 desktop protocol only accepts start/attempt_start/delta/error.
		// Sending an unrecognized diagnostic previously aborted a valid result.
		if event.Type != "start" && event.Type != "attempt_start" && event.Type != "error" {
			return
		}
		if event.Type == "error" {
			errorSent = true
		}
		s.emit(op, toMap(event))
	}
	result := s.executor.Execute(op.ctx, request, emit)
	if !result.OK && result.Error != nil && result.Error.Retryable && !partial && settings.ExecutionTarget == "direct-provider" && s.options.Mode != "full-app" && target.Origin != "" {
		request.ExecutionTarget = "aih-server"
		result = s.executor.Execute(op.ctx, request, emit)
	}
	if op.ctx.Err() != nil {
		return
	}
	if result.OK {
		if !errorSent {
			final := result.Text
			if final == "" {
				final = delivered.String()
			}
			prior := delivered.String()
			if strings.HasPrefix(final, prior) {
				// Replay only the missing suffix, never duplicate displayed deltas.
				for _, chunk := range outputChunks(strings.TrimPrefix(final, prior)) {
					if !s.emit(op, map[string]any{"type": "delta", "content": chunk}) {
						return
					}
				}
			} else {
				// Existing v1 clients can replace their output atomically with a
				// bounded done frame. Never claim completion for an unreconcilable
				// long response or introduce an unsupported protocol event.
				encoded, _ := json.Marshal(final)
				if len(encoded) > 60000 {
					s.emit(op, map[string]any{"type": "error", "code": "translation_final_mismatch", "message": "完整译文与已接收内容不一致，请重试"})
					return
				}
				s.emit(op, map[string]any{"type": "done", "text": final, "usage": result.Usage})
				return
			}
			s.emit(op, map[string]any{"type": "done", "usage": result.Usage})
		}
	} else if !errorSent {
		code, message := "translation_failed", "翻译失败"
		if result.Error != nil {
			code = result.Error.Code
			message = result.Error.Message
		}
		s.emit(op, map[string]any{"type": "error", "code": code, "message": message})
	}
}

func selectionRoutes(routes []translation.Route) []translation.Route {
	result := make([]translation.Route, 0, len(routes))
	for _, route := range routes {
		if !route.Enabled {
			continue
		}
		selection := len(route.Operations) == 0
		for _, op := range route.Operations {
			selection = selection || op == "selection"
		}
		if selection {
			result = append(result, route)
		}
	}
	return result
}
func selectedRoutes(routes []translation.Route, provider, model string) []translation.Route {
	match := func(r translation.Route) bool {
		return provider == "" || r.ModelProvider == provider || r.Provider == provider
	}
	for _, r := range routes {
		if match(r) && r.Model == model {
			return []translation.Route{r}
		}
	}
	for _, r := range routes {
		if match(r) {
			r.Model = model
			return []translation.Route{r}
		}
	}
	return []translation.Route{}
}

// outputChunks budgets the JSON string representation (including Go HTML/control
// escaping), leaving room for request identity and event envelope. No byte is truncated.
func outputChunks(text string) []string {
	chunks := []string{}
	for text != "" {
		end := min(len(text), 60000)
		for end < len(text) && end > 0 && text[end]&0xc0 == 0x80 {
			end--
		}
		for {
			encoded, _ := json.Marshal(text[:end])
			if len(encoded) <= 60000 {
				break
			}
			end /= 2
			for end > 0 && text[end]&0xc0 == 0x80 {
				end--
			}
		}
		if end == 0 {
			return chunks
		}
		chunks = append(chunks, text[:end])
		text = text[end:]
	}
	return chunks
}
