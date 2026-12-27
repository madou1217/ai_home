package qoderrelay

import (
	"encoding/json"
	"errors"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/internal/adapters/qoder/modelcatalog"
	"github.com/madou1217/ai_home/internal/transport/http/relaycore"
)

// ClassifyPreparationFailure exposes only a stable category. In particular,
// catalog 403/code 105 must remain an account authentication failure instead of
// turning a valid OpenAI conversation into invalid_relay_request.
func (*Provider) ClassifyPreparationFailure(err error) relaycore.PreparationFailureKind {
	switch {
	case errors.Is(err, accountapp.ErrModelAuthenticationRejected):
		return relaycore.PreparationAuthenticationRejected
	case errors.Is(err, modelcatalog.ErrRateLimited):
		return relaycore.PreparationCatalogRateLimited
	case errors.Is(err, ErrModelCatalogUnavailable):
		return relaycore.PreparationCatalogUnavailable
	case errors.Is(err, ErrModelNotInCatalog):
		return relaycore.PreparationModelUnsupported
	case errors.Is(err, ErrUnsupportedCredential):
		return relaycore.PreparationCredentialUnavailable
	case errors.Is(err, ErrPromptRequired):
		return relaycore.PreparationInvalidRequest
	default:
		var syntax *json.SyntaxError
		var shape *json.UnmarshalTypeError
		if errors.As(err, &syntax) || errors.As(err, &shape) {
			return relaycore.PreparationInvalidRequest
		}
		return relaycore.PreparationRuntimeUnavailable
	}
}
