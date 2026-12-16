package inferencegateway

import (
	"context"
	"errors"
	"time"

	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/application/admission"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/inference"
)

type chatCapacityKey struct{}

// WithChatCapacityFeedback opts in the in-process, strictly pinned Chat client.
// The observer receives only a not-before timestamp, never provider messages.
func WithChatCapacityFeedback(ctx context.Context, notify func(time.Time)) context.Context {
	if !StrictPinnedAccount(ctx) || notify == nil {
		return ctx
	}
	return context.WithValue(ctx, chatCapacityKey{}, notify)
}

func chatCapacityObserver(ctx context.Context) func(time.Time) {
	if !StrictPinnedAccount(ctx) {
		return nil
	}
	notify, _ := ctx.Value(chatCapacityKey{}).(func(time.Time))
	return notify
}

func reportChatCooldown(ctx context.Context, cooldown runtimecore.Eligibility) {
	if notify := chatCapacityObserver(ctx); notify != nil && cooldown.FailureKind() == runtimecore.FailureModelOverloaded {
		notify(cooldown.RetryAt())
	}
}

func reportChatCapacity(ctx context.Context, failure AttemptFailure, receipt runtimecore.CooldownReceipt, clock func() time.Time) {
	notify := chatCapacityObserver(ctx)
	if notify == nil || failure.RuntimeKind() != runtimecore.FailureModelOverloaded {
		return
	}
	until := receipt.RetryAt()
	if wait := failure.RetryAfter(); wait > 0 {
		if hint := clock().Add(wait); hint.After(until) {
			until = hint
		}
	}
	notify(until)
}

const maxChatCapacityWait = 5 * time.Second

// CheckCapacityRefusal asks the adapter for extra wire evidence only on the
// first eligible WebUI attempt. Public clients cannot request this by header.
func (inv Invocation) CheckCapacityRefusal() bool { return inv.checkCapacityRefusal }

func (c *Coordinator) canCheckCapacity(ctx context.Context, inv Invocation) bool {
	pinned, ok := PinnedAccount(ctx)
	if inv.capacityRetry || !ok || pinned != inv.Account().Ref() || chatCapacityObserver(ctx) == nil || c.upstreamAttemptLimit < 2 ||
		inv.Route().ProtocolID() != inference.ProtocolCodexResponses || inv.CredentialObservation().IsStaticSecret() {
		return false
	}
	req := inv.Request()
	_, continued := req.Continuation()
	store, _ := req.Store()
	allowed, _ := inference.NewCapabilitySet(inference.CapabilityTextGeneration, inference.CapabilityStreaming, inference.CapabilityReasoning)
	return req.ClientProtocol() == inference.ClientProtocolOpenAIChatCompletions && req.Stream() && req.Model() == inv.Route().EffectiveModel() &&
		!store && !continued && !req.IncludeEncryptedReasoning() && allowed.ContainsAll(req.RequiredCapabilities())
}

// response.created is metadata, not output. Hold just that event until the
// next event or the attempt result. Preserve normal commit semantics even on
// EOF, unless the adapter proves the model explicitly refused this request.
func (c *Coordinator) executeChatAware(ctx context.Context, inv Invocation, up UpstreamAdapter, stream *attemptStream) (AttemptResult, error) {
	if !c.canCheckCapacity(ctx, inv) {
		result, err := up.Execute(ctx, inv, stream.Accept)
		result.capacityRejected = false
		return result, err
	}
	inv.checkCapacityRefusal = true
	var start inference.StreamEvent
	flush := func() error {
		if start == nil {
			return nil
		}
		first := start
		start = nil
		return stream.Accept(first)
	}
	result, err := up.Execute(ctx, inv, func(event inference.StreamEvent) error {
		if event != nil && event.Kind() == inference.EventResponseStarted && event.Sequence() == 0 && start == nil && !stream.hasSequence {
			start = event
			return nil
		}
		if err := flush(); err != nil {
			return err
		}
		return stream.Accept(event)
	})
	result.capacityRejected = result.capacityRejected && err == nil && start != nil && !stream.hasSequence && stream.Err() == nil &&
		result.failure.RetryAfter() > 0 && result.failure.RetryAfter() <= maxChatCapacityWait
	if !result.capacityRejected {
		if flushErr := flush(); flushErr != nil {
			return AttemptResult{}, flushErr
		}
	}
	return result, err
}

// One fresh attempt outside admission, after the first attempt was recorded.
// Reacquire the exact account, credential generation, model and egress through
// normal gates. Do not waive cooldown, fall back to another route or recurse.
func (c *Coordinator) retryChatCapacity(ctx context.Context, inv Invocation, up UpstreamAdapter, emit EventSink, failures *requestAccountFailureRecorder, first attemptOutcome) error {
	finish := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.stopFailover(ctx, first.stream, failures)
	}
	// A missing receipt can mean an unverified credential generation, a
	// below-threshold streak, or another request's active cooldown. None
	// of those is proof this attempt owns the refusal we are waiting out.
	receipt := first.cooldownReceipt
	if !receipt.IsValid() || receipt.Kind() != runtimecore.FailureModelOverloaded ||
		receipt.Route().AccountRef() != inv.Account().Ref() || receipt.Route().ModelID().String() != inv.Route().EffectiveModel() {
		return finish()
	}
	wait := max(first.failure.RetryAfter(), time.Second, receipt.RetryAt().Sub(c.clock()))
	if deadline, ok := ctx.Deadline(); wait > maxChatCapacityWait || ok && time.Until(deadline) <= wait {
		return finish()
	}
	if err := (timerRetrySleeper{}).Sleep(ctx, wait); err != nil {
		return err
	}
	// Carry only the original binding through egress and plugin selection.
	// Re-recruit *inside* next(), not before potentially blocking middleware.
	inv.capacityRetry = true
	second, err := c.executeAttempt(ctx, inv, up, emit, failures)
	if err != nil {
		// No second request left the gateway. Preserve the original refusal
		// rather than turning a raced admission limit into a new gateway error.
		if rejection, ok := admission.AsRejection(err); !second.Visible() && (errors.Is(err, errAdmittedAccountUnavailable) ||
			errors.Is(err, errAdmittedAccountConcurrency) || ok && rejection.Reason != admission.ReasonCanceled) {
			return finish()
		}
		return err
	}
	if second.retry {
		return c.stopFailover(ctx, second.stream, failures)
	}
	return nil
}

// refreshCapacityRetry runs directly before non-queuing admission. Rebuild
// the invocation from a fresh candidate, including current quota and policy.
func (c *Coordinator) refreshCapacityRetry(ctx context.Context, inv Invocation, up UpstreamAdapter) (Invocation, error) {
	pinned, ok := PinnedAccount(ctx)
	if !ok || pinned != inv.Account().Ref() || chatCapacityObserver(ctx) == nil {
		return Invocation{}, errAdmittedAccountUnavailable
	}
	session, err := c.beginRecruitment(ctx, inv.Request(), inv.Route(), up)
	if err != nil {
		return Invocation{}, errAdmittedAccountUnavailable
	}
	next, err := session.Next(ctx)
	if errors.Is(err, accountrouting.ErrModelCooldown) {
		reportChatCooldown(ctx, next.PinnedCooldown())
	}
	if err != nil || next.Account().Ref() != pinned || !sameCredentialObservation(next.CredentialObservation(), inv.CredentialObservation()) {
		return Invocation{}, errAdmittedAccountUnavailable
	}
	current, err := c.attempts.IsCurrentCredentialObservation(ctx, inv.CredentialObservation())
	if err != nil || !current {
		return Invocation{}, errAdmittedAccountUnavailable
	}
	retry, err := newInvocation(inv.Request(), inv.Route(), next.Account(), next.Binding(), next.CredentialObservation(), next.QuotaBucket())
	if err != nil {
		return Invocation{}, errAdmittedAccountUnavailable
	}
	retry.capacityRetry = true
	return retry, nil
}
