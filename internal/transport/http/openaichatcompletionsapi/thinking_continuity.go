package openaichatcompletionsapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/contracts/chatcompat"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

const (
	continuityMaxBlockBytes = 256 * 1024
)

var (
	// errContinuityInvalid is a malformed continuity request: the client opted
	// into a contract it did not satisfy. It stays a hard 400.
	errContinuityInvalid = errors.New("invalid thinking continuity request")
	// errContinuityDegraded means continuity state is unavailable (expired,
	// evicted, conflicting, store missing/failing). The request continues as a
	// plain stateless turn instead of failing the whole conversation.
	errContinuityDegraded = errors.New("thinking continuity unavailable")
)

// thinkingContinuity requires a durable store: a volatile fallback would
// silently change TTL/durability semantics (a restart would turn live
// conversations into 400s). Assemblies without a store degrade explicitly.
type thinkingContinuity struct {
	store inferencegateway.ThinkingContinuityStore
}

func (c *thinkingContinuity) lookup(ctx context.Context, key, secret [32]byte) ([]inference.ReasoningContent, bool) {
	if c.store == nil {
		return nil, false
	}
	return c.durableLookup(ctx, key, secret)
}
func (c *thinkingContinuity) put(ctx context.Context, key, secret [32]byte, thinking []inference.ReasoningContent) error {
	if c.store == nil {
		return errContinuityDegraded
	}
	return c.durablePut(ctx, key, secret, thinking)
}

// Renew every matched ancestor together, only after the full request has
// been validated. This is an inactivity TTL, not a maximum conversation age.
func (c *thinkingContinuity) touch(ctx context.Context, secret [32]byte, keys map[[32]byte][]inference.ReasoningContent) bool {
	if c.store == nil {
		return false
	}
	return c.durableTouch(ctx, secret, keys)
}

// Hash the full visible prefix, not just reasoning text or tool IDs. The
// cache stores only the original signed block, not prompts or credentials.
type visibleContent struct {
	Kind     string
	Text     string
	ID       string
	Name     string
	Args     json.RawMessage
	Error    bool
	Children []visibleContent
}

func projectVisible(content inference.Content) (visibleContent, bool) {
	switch v := content.(type) {
	case inference.TextContent:
		return visibleContent{Kind: "text", Text: v.Text()}, true
	case inference.RefusalContent:
		return visibleContent{Kind: "refusal", Text: v.Refusal()}, true
	case inference.ReasoningContent:
		if v.ReasoningKind() != inference.ReasoningSummary && v.ReasoningKind() != inference.ReasoningThinking {
			return visibleContent{}, false
		}
		return visibleContent{Kind: "reasoning", Text: v.Text()}, true
	case inference.ToolCallContent:
		if _, ok := v.Namespace(); ok || v.Freeform() {
			return visibleContent{}, false
		}
		var args any
		d := json.NewDecoder(bytes.NewReader(v.Arguments()))
		d.UseNumber()
		if d.Decode(&args) != nil {
			return visibleContent{}, false
		}
		encoded, e := json.Marshal(args)
		if e != nil {
			return visibleContent{}, false
		}
		return visibleContent{Kind: "call", ID: v.CallID(), Name: v.Name(), Args: encoded}, true
	case inference.ToolResultContent:
		out := visibleContent{Kind: "result", ID: v.CallID(), Error: v.IsError()}
		for _, part := range v.Contents() {
			p, ok := projectVisible(part)
			if !ok {
				return visibleContent{}, false
			}
			out.Children = append(out.Children, p)
		}
		return out, true
	default:
		return visibleContent{}, false
	}
}
func advanceVisible(prefix [32]byte, role inference.Role, contents []inference.Content) ([32]byte, bool) {
	projected := make([]visibleContent, 0, len(contents))
	for _, content := range contents {
		if r, ok := content.(inference.ReasoningContent); ok && (r.ReasoningKind() == inference.ReasoningRedacted || r.ReasoningKind() == inference.ReasoningThinking && r.Text() == "") {
			continue
		}
		p, ok := projectVisible(content)
		if !ok {
			return prefix, false
		}
		// Chat aggregates adjacent text blocks into one field.
		if len(projected) > 0 && (p.Kind == "text" || p.Kind == "reasoning") && projected[len(projected)-1].Kind == p.Kind {
			projected[len(projected)-1].Text += p.Text
		} else {
			projected = append(projected, p)
		}
	}
	data, err := json.Marshal(struct {
		Role     inference.Role
		Contents []visibleContent
	}{role, projected})
	if err != nil {
		return prefix, false
	}
	h := sha256.New()
	h.Write(prefix[:])
	h.Write(data)
	var result [32]byte
	copy(result[:], h.Sum(nil))
	return result, true
}

type continuityCapture struct {
	secret           [32]byte
	unsigned         bool
	cache            *thinkingContinuity
	prefix           [32]byte
	account          string
	model            string
	contents         []inference.Content
	size             int
	invalid          bool
	successful       bool
	pendingReasoning map[[2]uint32]bool
	// finalize runs once after the terminal event has been observed, so a
	// persistence failure can only degrade continuity, never the turn.
	finalize  func()
	finalized bool
}
type continuityContextKey struct{}

func (c *thinkingContinuity) prepare(ctx context.Context, headers http.Header, req inference.Request) (context.Context, inference.Request, error) {
	values := headers.Values(chatcompat.ContinuityHeader)
	mode := headers.Values(chatcompat.ModeHeader)
	checkpoint := headers.Values(chatcompat.CheckpointHeader)
	if len(mode) > 1 || len(mode) == 1 && mode[0] != chatcompat.DeepSeekUnsigned || len(checkpoint) > 1 || len(checkpoint) == 1 && checkpoint[0] != "1" {
		return ctx, req, errContinuityInvalid
	}
	unsigned := len(mode) == 1
	compacted := len(checkpoint) == 1

	if len(values) == 0 {
		if unsigned || compacted {
			return ctx, req, errContinuityInvalid
		}
		return ctx, req, nil
	}
	if len(values) != 1 || len(values[0]) != 32 || len(headers.Values(chatcompat.ReasoningHeader)) != 0 {
		return ctx, req, errContinuityInvalid
	}
	if _, err := hex.DecodeString(values[0]); err != nil {
		return ctx, req, errContinuityInvalid
	}
	auth := headers.Values("Authorization")
	ref, pinned := inferencegateway.PinnedAccount(ctx)
	if !pinned || len(auth) != 1 || !strings.HasPrefix(auth[0], "Bearer ") || len(auth[0]) <= 7 || req.AccountHint() != "" || req.ProviderHint() != "" && req.ProviderHint() != "claude" || req.ClientProtocol() != inference.ClientProtocolOpenAIChatCompletions {
		return ctx, req, errContinuityInvalid
	}
	if c.store == nil {
		log.Printf("thinking continuity: no durable store; degrading this turn to stateless")
		return ctx, req, errContinuityDegraded
	}
	if reasoning, ok := req.Reasoning(); ok {
		if reasoning.Effort() == inference.ReasoningEffortNone {
			return ctx, req, errContinuityInvalid
		}
	} else {
		// Opting into thinking continuity explicitly enables thinking even
		// when the vendor CLI fails to serialize its selected effort.
		// Keep every explicit non-none reasoning configuration unchanged.
		reasoning, err := inference.NewEffortReasoning(inference.ReasoningEffortHigh, "")
		if err != nil {
			return ctx, req, errContinuityInvalid
		}
		req = req.ReplaceReasoning(&reasoning)
	}
	ctx, err := inferencegateway.WithStrictPinnedAccount(ctx)
	if err != nil {
		return ctx, req, errContinuityInvalid
	}
	scopeParts := []string{auth[0], values[0], ref.String(), req.Model()}
	if unsigned {
		ctx, err = inferencegateway.WithUnsignedDeepSeekThinking(ctx)
		if err != nil {
			return ctx, req, errContinuityInvalid
		}
		scopeParts = append(scopeParts, chatcompat.DeepSeekUnsigned)
	}
	// Compaction is an explicit boundary; an outstanding tool or reasoning
	// history cannot be relabeled as plain checkpoint context.
	if compacted {
		for _, message := range req.Messages() {
			for _, part := range message.Contents() {
				if _, ok := part.(inference.TextContent); !ok {
					return ctx, req, errContinuityInvalid
				}
			}
		}
	}
	scope, _ := json.Marshal(scopeParts)
	prefix := sha256.Sum256(scope)
	secret := continuitySecret(scope)
	// This mode is Claude-specific. Do not reinterpret signed history as a
	// different Provider's reasoning format.
	req = req.WithProviderHint("claude")

	// Validate transcript tool pairing upfront so automatic compaction recovery
	// never re-anchors a broken or orphaned tool_use/tool_result history.
	messages := req.Messages()
	toolsBalanced := validateToolPairing(messages)

	type pendingRestore struct {
		index  int
		signed []inference.ReasoningContent
	}
	matched := make(map[[32]byte][]inference.ReasoningContent)
	matchedExisting := 0
	restores := make([]pendingRestore, 0)
	reanchorPrefixes := make([][32]byte, 0)
	prefixPlainTextSoFar := true
	reanchored := false

	for i, message := range messages {
		if !messageIsPlainTextOnly(message) {
			prefixPlainTextSoFar = false
		}
		var ok bool
		prefix, ok = advanceVisible(prefix, message.Role(), message.Contents())
		if !ok {
			return ctx, req, errContinuityDegraded
		}
		if message.Role() != inference.RoleAssistant {
			continue
		}
		signed, found := c.lookup(ctx, prefix, secret)
		if compacted {
			if found && len(signed) != 0 {
				return ctx, req, errContinuityDegraded
			}
			if !found {
				reanchorPrefixes = append(reanchorPrefixes, prefix)
				matched[prefix] = nil
				continue
			}
		}
		if !found {
			// Automatic client compaction recovery: if earlier turns were replaced
			// with a clean plain-text compaction summary (no reasoning, no tool
			// calls/results in the compacted prefix, no orphaned tool_use/tool_result
			// anywhere in the transcript, and no prior matched turns before this
			// boundary), re-anchor continuity on this summary prefix with an explicit
			// empty thinking record (never fabricating signatures or decrypting).
			if canAutoReanchorCompaction(prefixPlainTextSoFar, toolsBalanced, matchedExisting, message) {
				reanchorPrefixes = append(reanchorPrefixes, prefix)
				matched[prefix] = nil
				reanchored = true
				continue
			}
			return ctx, req, errContinuityDegraded
		}
		for _, block := range signed {
			if block.ReasoningKind() == inference.ReasoningSummary && !unsigned {
				return ctx, req, errContinuityDegraded
			}
		}

		matched[prefix] = signed
		matchedExisting++
		if len(signed) > 0 {
			restores = append(restores, pendingRestore{index: i, signed: signed})
		} else {
			for _, content := range message.Contents() {
				if _, ok := content.(inference.ReasoningContent); ok {
					return ctx, req, errContinuityDegraded
				}
			}
		}
	}

	// Commit re-anchor checkpoints only after the entire transcript validates,
	// so rejected or degraded turns never pollute the durable continuity store.
	for _, anchorKey := range reanchorPrefixes {
		if err := c.putCheckpoint(ctx, anchorKey, secret); err != nil {
			return ctx, req, errContinuityDegraded
		}
	}
	if reanchored {
		log.Printf("thinking continuity: re-anchored compacted text prefix (%d checkpoint(s))", len(reanchorPrefixes))
	}
	for _, item := range restores {
		req, err = req.RestoreAssistantThinking(item.index, item.signed...)
		if err != nil {
			return ctx, req, errContinuityDegraded
		}
	}
	if !c.touch(ctx, secret, matched) {
		return ctx, req, errContinuityDegraded
	}
	return context.WithValue(ctx, continuityContextKey{}, &continuityCapture{unsigned: unsigned, secret: secret, cache: c, prefix: prefix, account: ref.String(), model: req.Model()}), req, nil
}

func messageIsPlainTextOnly(message inference.Message) bool {
	for _, part := range message.Contents() {
		if _, ok := part.(inference.TextContent); !ok {
			return false
		}
	}
	return true
}

func canAutoReanchorCompaction(prefixPlainText, toolsBalanced bool, priorMatched int, message inference.Message) bool {
	if !prefixPlainText || !toolsBalanced || priorMatched > 0 {
		return false
	}
	return messageIsPlainTextOnly(message)
}

// validateToolPairing verifies that every tool_use has a matching subsequent
// tool_result and no orphaned tool_result appears without a prior tool_use.
func validateToolPairing(messages []inference.Message) bool {
	openCalls := make(map[string]struct{})
	for _, message := range messages {
		if message.Role() == inference.RoleAssistant {
			if len(openCalls) > 0 {
				// An assistant turn began while previous tool calls were still unanswered.
				return false
			}
			for _, part := range message.Contents() {
				if call, ok := part.(inference.ToolCallContent); ok {
					id := strings.TrimSpace(call.CallID())
					if id == "" {
						return false
					}
					if _, dup := openCalls[id]; dup {
						return false
					}
					openCalls[id] = struct{}{}
				}
			}
			continue
		}
		for _, part := range message.Contents() {
			if res, ok := part.(inference.ToolResultContent); ok {
				id := strings.TrimSpace(res.CallID())
				if id == "" {
					return false
				}
				if _, exists := openCalls[id]; !exists {
					return false
				}
				delete(openCalls, id)
			}
		}
	}
	return len(openCalls) == 0
}

func (c *continuityCapture) add(content inference.Content, size int) {
	if c.invalid {
		return
	}
	c.size += size
	if c.size > continuityMaxBlockBytes || len(c.contents) >= 128 || content == nil {
		c.invalid = true
		c.contents = nil
		return
	}
	c.contents = append(c.contents, content)
}
func (c *continuityCapture) observe(event inference.StreamEvent) {
	if c.invalid {
		return
	}
	switch v := event.(type) {
	case inference.ResponseCompletedEvent:
		c.successful = v.StopReason() == inference.StopReasonToolUse || v.StopReason() == inference.StopReasonEndTurn || v.StopReason() == inference.StopReasonStopSequence
	case inference.ResponseFailedEvent:
		c.invalid = true

	case inference.ResponseStartedEvent:
		if v.Model() != c.model {
			c.invalid = true
		}
	case inference.ReasoningDeltaEvent:
		if c.pendingReasoning == nil {
			c.pendingReasoning = make(map[[2]uint32]bool)
		}
		pos := [2]uint32{v.OutputIndex(), v.BlockIndex()}
		c.pendingReasoning[pos] = true
		if len(c.pendingReasoning) > 128 {
			c.invalid = true
		}
	case inference.ContentBlockCompletedEvent:
		if c.pendingReasoning[[2]uint32{v.OutputIndex(), v.BlockIndex()}] {
			c.invalid = true
		}
	case inference.ReasoningCompletedEvent:
		delete(c.pendingReasoning, [2]uint32{v.OutputIndex(), v.BlockIndex()})
		r := v.Content()
		if !r.IsValid() || (r.ReasoningKind() != inference.ReasoningThinking && r.ReasoningKind() != inference.ReasoningRedacted && !(c.unsigned && r.ReasoningKind() == inference.ReasoningSummary)) {
			c.invalid = true
			return
		}
		for _, part := range c.contents {
			if _, ok := part.(inference.ReasoningContent); !ok {
				c.invalid = true
				return
			}
		}
		c.add(r, len(r.Text())+len(r.Signature())+len(r.RedactedData()))
	case inference.TextCompletedEvent:
		t, e := inference.NewTextContent(v.Text())
		if e != nil {
			c.invalid = true
			return
		}
		c.add(t, len(v.Text()))
	case inference.RefusalCompletedEvent:
		// Refusal is not a replayable tool continuation.
		c.invalid = true
	case inference.ToolCallCompletedEvent:
		if _, ok := v.Namespace(); ok {
			c.invalid = true
			return
		}
		t, e := inference.NewToolCallContent(v.CallID(), v.Name(), v.Arguments())
		if e != nil {
			c.invalid = true
			return
		}
		c.add(t, len(v.CallID())+len(v.Name())+len(v.Arguments()))
	}
}
func (c *continuityCapture) commit(ctx context.Context, headers http.Header) error {
	if c.invalid || len(c.pendingReasoning) != 0 || len(c.contents) == 0 || headers.Get(inferenceapi.ServedAccountRefHeader) != c.account || headers.Get(inferenceapi.ServedProviderHeader) != "claude" {
		return nil
	}
	var signed []inference.ReasoningContent
	for _, part := range c.contents {
		r, ok := part.(inference.ReasoningContent)
		if !ok {
			break
		}
		signed = append(signed, r)
	}
	key, ok := advanceVisible(c.prefix, inference.RoleAssistant, c.contents)
	if ok {
		return c.cache.put(ctx, key, c.secret, signed)
	}
	return nil
}
func captureFromContext(ctx context.Context) *continuityCapture {
	c, _ := ctx.Value(continuityContextKey{}).(*continuityCapture)
	return c
}

func captureContinuity(ctx context.Context, sink inferencegateway.EventSink) inferencegateway.EventSink {
	c := captureFromContext(ctx)
	if c == nil {
		return sink
	}
	return func(event inference.StreamEvent) error {
		if _, terminal := event.(inference.ResponseCompletedEvent); terminal {
			c.observe(event)
			if c.finalize != nil && !c.finalized {
				c.finalized = true
				c.finalize()
			}
			if err := sink(event); err != nil {
				c.invalid = true
				return err
			}
			return nil
		}
		if err := sink(event); err != nil {
			c.invalid = true
			return err
		}
		c.observe(event)
		return nil
	}
}

func commitContinuity(ctx context.Context, headers http.Header) error {
	if c := captureFromContext(ctx); c != nil && c.successful {
		return c.commit(ctx, headers)
	}
	return nil
}
