package sessionprotocol

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/agysession"
)

const agyPrefix = "agy:"

func agyTargetKey(id string) string {
	return agyPrefix + strings.TrimSpace(id)
}

func agyEndpointFromView(view agysession.View) *Endpoint {
	state := strings.ToLower(strings.TrimSpace(view.Status))
	if state == "running" {
		state = "working"
	} else if state == "" {
		state = "idle"
	}
	return &Endpoint{
		CapabilityView: CapabilityView{
			Protocol:      ProtocolAGYSession,
			Label:         "AGY Session",
			TargetKey:     agyTargetKey(view.ID),
			TargetID:      firstNonEmpty(view.ConversationID, view.ID),
			State:         state,
			SupportsSteer: false,
			Features:      []string{"submit"},
		},
		sessionID: view.ID,
	}
}

func (s *Service) resolveAGY(id string) (*Endpoint, error) {
	port := s.getAGY()
	if port == nil {
		return nil, fmt.Errorf("%w: agy session manager unavailable", ErrProtocolUnsupported)
	}
	view, err := port.Get(id)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSessionNotFound, err)
	}
	if !view.Alive || view.Status == agysession.StatusClosed {
		return nil, fmt.Errorf("%w: agy session is not alive", ErrSessionNotFound)
	}
	return agyEndpointFromView(view), nil
}

func (s *Service) listLiveAGY() []agysession.View {
	port := s.getAGY()
	if port == nil {
		return nil
	}
	views, err := port.List()
	if err != nil {
		return nil
	}
	var live []agysession.View
	for _, view := range views {
		if view.Alive && view.Status != agysession.StatusClosed {
			live = append(live, view)
		}
	}
	return live
}

func (s *Service) sendAGY(ctx context.Context, ep Endpoint, req SendRequest) (SendReceipt, error) {
	port := s.getAGY()
	if port == nil {
		return SendReceipt{}, fmt.Errorf("%w: agy session manager unavailable", ErrProtocolUnsupported)
	}
	turnID, err := port.Submit(ctx, ep.sessionID, req.Body)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "closed") || strings.Contains(msg, "not_found") {
			return SendReceipt{}, fmt.Errorf("%w: %v", ErrSessionNotFound, err)
		}
		if strings.Contains(msg, "busy") {
			return SendReceipt{}, fmt.Errorf("%w: %v", ErrTargetBusy, err)
		}
		return SendReceipt{}, fmt.Errorf("%w: %v", ErrProtocolFailed, err)
	}
	return SendReceipt{
		OK:                true,
		Protocol:          ProtocolAGYSession,
		ReceiptStatus:     ReceiptAccepted,
		ProtocolMessageID: fmt.Sprintf("agy-%s-t%d", ep.sessionID, turnID),
		TargetSessionID:   firstNonEmpty(ep.TargetID, ep.sessionID),
		TurnID:            strconv.FormatInt(turnID, 10),
		SentAt:            time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}
