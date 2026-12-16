package webuiaccountegressapi

import (
	"context"

	"github.com/madou1217/ai_home/internal/adapters/agy/egress"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
)

// The account modal edits scope and strategy; only the assignment API may
// change the pool, group, pin and fallback constraints. Both use one writer.
type transitionController interface {
	BeginAccountTransition(accountRef string) func()
	ResolvePoolReferences(*runtimeegress.AccountEgressAssignment) error
	EmitChanged(reason string)
}

type poolWriter interface {
	ReplacePool(context.Context, string, egress.PoolScope, string, egress.PoolConstraints) (egress.Binding, error)
}

func (handler *Handler) writePool(ctx context.Context, a runtimeegress.AccountEgressAssignment) (egress.Binding, error) {
	if writer, ok := handler.store.(poolWriter); ok {
		return writer.ReplacePool(ctx, a.AccountRef, a.Scope, a.Strategy, a.Constraints())
	}
	if a.PoolID != "" || a.PoolGroupID != "" || a.PinnedNodeID != "" || (a.FallbackPolicy != "" && a.FallbackPolicy != "none") {
		return egress.Binding{}, egress.ErrInvalidWriteBinding
	}
	return handler.store.Replace(ctx, a.AccountRef, egress.ModePool, "", a.Scope, a.Strategy)
}

func (handler *Handler) preparePool(ref string, payload map[string]any, previous *runtimeegress.AccountEgressAssignment) (runtimeegress.AccountEgressAssignment, error) {
	a := runtimeegress.AccountEgressAssignment{AccountRef: ref}
	if previous != nil {
		a = *previous
	}
	if _, present := payload["scope"]; present || previous == nil {
		scope, err := runtimeegress.NormalizePoolScopeMap(payload)
		if err != nil {
			return a, err
		}
		a.Scope = scope
	}
	if strategy := textValue(payload["strategy"]); strategy != "" {
		a.Strategy = strategy
	}
	if manager, ok := handler.runtime.(transitionController); ok {
		if err := manager.ResolvePoolReferences(&a); err != nil {
			return a, err
		}
	}
	return a, nil
}
