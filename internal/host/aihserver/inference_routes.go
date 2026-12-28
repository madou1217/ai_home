package aihserver

import (
	"net/http"

	"github.com/madou1217/ai_home/internal/transport/http/effortspec"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceingress"
)

// inferenceRoutes shares the actual protocol chains between the original mux
// and the restricted listener. Relay fallbacks below are protocol-local; none
// points at the management mux, a reverse proxy or an unknown-path fallback.
type inferenceRoutes struct {
	models    http.Handler
	chat      http.Handler
	responses http.Handler
	messages  http.Handler
}

func newInferenceRoutes(handlers serverHandlers) inferenceRoutes {
	responses := http.Handler(responsesDispatcher{
		canonical:  handlers.inference,
		nativeHTTP: handlers.codexResponsesHTTP,
		websocket:  handlers.codexResponsesWS,
		observe:    handlers.observeCodexClient,
	})
	if handlers.relayResponses != nil {
		if setter, ok := handlers.relayResponses.(interface{ SetFallback(http.Handler) }); ok {
			setter.SetFallback(responses)
		}
		responses = handlers.relayResponses
	}
	chat := handlers.familyRelay
	if chat == nil {
		chat = handlers.inference
	}
	messages := handlers.claudeNativeRelay
	if handlers.relayMessages != nil {
		messages = handlers.relayMessages
	}
	return inferenceRoutes{
		models:    handlers.models,
		chat:      handlers.plugins.wrap("openai_chat", effortspec.Middleware(chat)),
		responses: handlers.plugins.wrap("openai_responses", effortspec.Middleware(responses)),
		messages:  handlers.plugins.wrap("anthropic_messages", effortspec.Middleware(messages)),
	}
}

func newInferenceIngress(handlers serverHandlers, routes inferenceRoutes) http.Handler {
	// Identity/limits/client-key statistics are installed by the fail-closed
	// ingress before this business-audit layer or any protocol/plugin handler.
	withAudit := func(next http.Handler) http.Handler {
		if handlers.metrics != nil && next != nil {
			return handlers.metrics.gateway.middleware(next)
		}
		return next
	}
	var ingress http.Handler = inferenceingress.NewHandler(handlers.clientAuthorizer, inferenceingress.Routes{
		Models:    withAudit(routes.models),
		Chat:      withAudit(routes.chat),
		Responses: withAudit(routes.responses),
		Messages:  withAudit(routes.messages),
	})
	if handlers.metrics != nil {
		ingress = handlers.metrics.Middleware(ingress)
	}
	// Deliberately no management-browser access, remote-WebUI routing or path
	// aliases. The ingress validates the untouched request target first.
	return withRequestID(ingress)
}
