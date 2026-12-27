package relaycore

import (
	"context"
	"net/http"

	"github.com/madou1217/ai_home/application/accountcredentials"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/failureprovenance"
	"github.com/madou1217/ai_home/core/requestid"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
	"github.com/madou1217/ai_home/internal/runtime/serverlog"
)

// PreparationFailureKind separates client errors from account and local-runtime
// failures before an inference request has been sent. Values are safe to log;
// raw signer errors, signed URLs and credentials never cross this boundary.
type PreparationFailureKind string

const (
	PreparationInvalidRequest         PreparationFailureKind = "invalid_request"
	PreparationCredentialUnavailable  PreparationFailureKind = "credential_unavailable"
	PreparationAuthenticationRejected PreparationFailureKind = "authentication_rejected"
	PreparationCatalogUnavailable     PreparationFailureKind = "catalog_unavailable"
	PreparationCatalogRateLimited     PreparationFailureKind = "catalog_rate_limited"
	PreparationModelUnsupported       PreparationFailureKind = "model_unsupported"
	PreparationRuntimeUnavailable     PreparationFailureKind = "runtime_unavailable"
)

// PreparationFailureClassifier is an optional provider capability. A rewrite can
// need a catalog or signing runtime, so not every rewrite error is bad client JSON.
type PreparationFailureClassifier interface {
	ClassifyPreparationFailure(error) PreparationFailureKind
}

type preparationFailurePolicy struct {
	failure relayFailure
	kind    runtimecore.FailureKind
}

func preparationPolicy(kind PreparationFailureKind) preparationFailurePolicy {
	switch kind {
	case PreparationInvalidRequest:
		return preparationFailurePolicy{failure: relayFailure{
			status: http.StatusBadRequest, code: "invalid_relay_request", message: "透传请求无效",
		}}
	case PreparationCredentialUnavailable:
		return preparationFailurePolicy{failure: relayFailure{
			status: http.StatusServiceUnavailable, code: "relay_credential_unavailable", message: "透传账号凭据或客户端配置不可用",
		}}
	case PreparationAuthenticationRejected:
		return preparationFailurePolicy{
			failure: relayFailure{status: http.StatusServiceUnavailable, code: "relay_reauthentication_required", message: "透传账号认证被拒绝，请重新授权"},
			kind:    runtimecore.FailureReauthenticationRequired,
		}
	case PreparationCatalogUnavailable:
		return preparationFailurePolicy{
			failure: relayFailure{status: http.StatusServiceUnavailable, code: "relay_model_catalog_unavailable", message: "透传账号模型目录暂不可用，请稍后重试"},
			kind:    runtimecore.FailureUpstreamUnavailable,
		}
	case PreparationCatalogRateLimited:
		return preparationFailurePolicy{
			failure: relayFailure{status: http.StatusTooManyRequests, code: "relay_model_catalog_rate_limited", message: "透传账号模型目录请求被限流，请稍后重试"},
			kind:    runtimecore.FailureRateLimited,
		}
	case PreparationModelUnsupported:
		return preparationFailurePolicy{
			failure: relayFailure{status: http.StatusNotFound, code: "relay_model_not_supported", message: "透传账号的当前目录不支持此模型"},
			kind:    runtimecore.FailureModelUnsupported,
		}
	default:
		return preparationFailurePolicy{failure: relayFailure{
			status: http.StatusBadGateway, code: "relay_preparation_unavailable", message: "透传请求准备服务暂不可用",
		}}
	}
}

func (handler *Handler) preparationFailureOutcome(
	ctx context.Context,
	provider Provider,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	kind PreparationFailureKind,
) (attemptOutcome, bool) {
	policy := preparationPolicy(kind)
	if policy.failure.code == "relay_preparation_unavailable" {
		kind = PreparationRuntimeUnavailable
	}
	retry := false
	if ctx.Err() == nil && policy.kind != "" {
		classification, err := sharedfailure.NewClassification(policy.kind, 0)
		if err == nil {
			classification = classification.WithProvenance(failureprovenance.New(
				failureprovenance.SourceLocal, "relay.preparation."+string(kind), provider.ID(), "", "", 0,
			))
			retry = handler.recordClassification(ctx, route, observation, classification)
		}
	}
	if ctx.Err() != nil {
		retry = false
	}
	serverlog.Emit("relay_preparation_failure", map[string]any{
		"requestId": requestid.FromContext(ctx),
		"provider":  provider.ID(),
		"account":   route.AccountRef().String(),
		"model":     route.ModelID().String(),
		"reason":    string(kind),
		"status":    policy.failure.status,
		"code":      policy.failure.code,
	})
	return attemptOutcome{
		route:        route,
		provider:     provider.ID(),
		retryAccount: retry,
		failureKind:  policy.kind,
		failure:      policy.failure,
	}, retry
}
