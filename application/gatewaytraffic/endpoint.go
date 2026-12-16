// Package gatewaytraffic observes one logical generation, not each retry or SSE frame.
package gatewaytraffic

import "strings"

// Endpoint returns only bounded labels. In particular a model lookup, a local
// countTokens operation and a management route are not generation requests.
func Endpoint(path string) string {
	switch path {
	case "/v1/responses", "/v1/messages", "/v1/chat/completions", "/v1/images/generations", "/v1/images/edits":
		return path
	case "/api/paas/v4/chat/completions", "/api/v3/chat/completions":
		return "/v1/chat/completions"
	}
	for _, prefix := range []string{"/v1/models/", "/v1beta/models/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			for _, action := range []string{":generateContent", ":streamGenerateContent"} {
				if model, ok := strings.CutSuffix(rest, action); ok && strings.TrimSpace(model) != "" && !strings.ContainsAny(model, "/?#") {
					return prefix + "{model}" + action
				}
			}
		}
	}
	return ""
}
