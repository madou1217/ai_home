package openairesponsesapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestStreamDisconnectedFailureCarriesRequestID(t *testing.T) {
	failure := streamDisconnectedFailure("req-canonical-1")
	if failure.status != http.StatusBadGateway || failure.code != "stream_disconnected" {
		t.Fatalf("unexpected failure: %+v", failure)
	}
	if !strings.Contains(failure.message, "req-canonical-1") {
		t.Fatalf("message lost request id: %q", failure.message)
	}
	if without := streamDisconnectedFailure(""); strings.Contains(without.message, "request id") {
		t.Fatalf("empty request id must not add suffix: %q", without.message)
	}
}
