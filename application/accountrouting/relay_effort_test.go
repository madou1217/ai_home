package accountrouting

import (
	"context"
	"errors"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"testing"
)

type rejectEffortSource struct{}

func (rejectEffortSource) LoadRoutingCandidates(context.Context, string, runtimecore.ModelID) (*accountapp.RoutingCandidates, error) {
	panic("not used")
}
func (rejectEffortSource) RelayEffortAllowed(_ accountcore.AccountRef, _ runtimecore.ModelID, effort inference.ReasoningEffort) bool {
	return effort == "xhigh"
}

type testEffortTransport struct{}

func (testEffortTransport) SupportsCredential(accountapp.Credential) bool {
	panic("policy must run before credential resolution")
}

func TestRelayEffortDeniedBeforeRuntimeOrCredential(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		session, candidate := newUsageGateTestSession(t, nil)
		session.recruiter.candidates = rejectEffortSource{}
		session.candidates = accountapp.NewRoutingCandidates([]accountapp.RoutingAccount{candidate})
		session.transport = testEffortTransport{}
		if pinned {
			session.pinned = true
			session.pinnedFound = true
			session.pinnedCandidate = candidate
			session.request.pinnedAccount = candidate.Ref()
		}
		for _, effort := range []inference.ReasoningEffort{"low", "none", ""} {
			// Copy the session so each check starts from a fresh cursor.
			current := *session
			result, err := current.Next(WithRelayEffort(context.Background(), effort))
			if !errors.Is(err, ErrNoRoutableAccount) || !result.OtherBlocked() {
				t.Fatalf("pinned=%t effort=%q result=%+v err=%v", pinned, effort, result, err)
			}
		}
	}
}

func TestRelayPayloadEffortProtocolShapes(t *testing.T) {
	for _, test := range []struct {
		body string
		want inference.ReasoningEffort
	}{
		{`{"reasoning":{"effort":"xhigh"}}`, "xhigh"}, {`{"reasoning_effort":"none"}`, "none"}, {`{"output_config":{"effort":"max"}}`, "max"}, {`{"model":"gpt-5"}`, ""},
	} {
		if got := RelayEffort(WithRelayPayloadEffort(context.Background(), []byte(test.body))); got != test.want {
			t.Fatalf("%s -> %q want %q", test.body, got, test.want)
		}
	}
}
