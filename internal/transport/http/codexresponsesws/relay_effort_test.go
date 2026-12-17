package codexresponsesws

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/coder/websocket"
	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/application/codexwebsocket"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
)

type effortFrameConnection struct {
	captureConnection
	frame []byte
}

func (c *effortFrameConnection) Read(context.Context) (websocket.MessageType, []byte, error) {
	if c.frame == nil {
		return 0, nil, io.EOF
	}
	payload := c.frame
	c.frame = nil
	return websocket.MessageText, payload, nil
}

type effortTestSelector struct{ observed inference.ReasoningEffort }

func (*effortTestSelector) Select(context.Context, codexwebsocket.Request) (codexwebsocket.Selection, error) {
	panic("must not select inside the pump")
}
func (s *effortTestSelector) RelayEffortAllowed(_ accountcore.AccountRef, _ runtimecore.ModelID, effort inference.ReasoningEffort) bool {
	s.observed = effort
	return false
}

func TestRelayEffortWebSocketBlockedReuse(t *testing.T) {
	for _, test := range []struct {
		name, frame string
		switchModel bool
	}{
		{"full frame", `{"type":"response.create","model":"gpt-5","reasoning":{"effort":"xhigh"}}`, true},
		{"omitted model", `{"type":"response.create","reasoning":{"effort":"xhigh"}}`, true},
		{"incremental", `{"type":"response.create","previous_response_id":"resp_1","reasoning":{"effort":"xhigh"}}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &effortFrameConnection{frame: []byte(test.frame)}
			upstream := &captureConnection{}
			session := newManagedSession(client, context.Background())
			defer session.cancel()
			session.SetUpstream(upstream)
			selector := &effortTestSelector{}
			handler := &Handler{selector: selector}
			ref, err := accountcore.ParseAccountRef("acct_0123456789abcdef0123")
			if err != nil {
				t.Fatal(err)
			}
			route, err := runtimecore.NewModelRoute(ref, "gpt-5")
			if err != nil {
				t.Fatal(err)
			}
			observer := &turnObserver{model: "gpt-5", route: route}
			results := make(chan pumpResult, 1)
			handler.pumpClientToUpstream(session, observer, nil, results)
			result := <-results
			if selector.observed != "xhigh" || len(upstream.writes) != 0 || observer.active {
				t.Fatalf("blocked turn leaked: effort=%q upstream=%d active=%v", selector.observed, len(upstream.writes), observer.active)
			}
			if test.switchModel {
				if result.model != "gpt-5" || string(result.modelSwitch) != test.frame {
					t.Fatalf("full turn not returned for reselection: %+v", result)
				}
			} else if !errors.Is(result.err, ErrRelayEffortNotAllowed) || len(client.writes) != 1 {
				t.Fatalf("incremental turn must be rejected safely: %+v", result)
			}
		})
	}
}

func TestRelayEffortWebSocketRetryContext(t *testing.T) {
	session := newManagedSession(&captureConnection{}, context.Background())
	defer session.cancel()
	for _, test := range []struct {
		frame string
		want  inference.ReasoningEffort
	}{
		{`{"reasoning":{"effort":"xhigh"}}`, "xhigh"}, {`{"reasoning":{"effort":"max"}}`, "max"}, {`{"model":"gpt-5"}`, ""},
	} {
		session.setRelayEffort([]byte(test.frame))
		ctx, stop := watchSessionWaitContext(session)
		if got := accountrouting.RelayEffort(ctx); got != test.want {
			stop()
			t.Fatalf("retry effort = %q, want %q", got, test.want)
		}
		stop()
	}
}
