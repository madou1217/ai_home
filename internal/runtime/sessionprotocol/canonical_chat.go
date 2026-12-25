package sessionprotocol

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

const canonicalPrefix = "canonical:"

func canonicalTargetKey(sessionID string) string {
	return canonicalPrefix + strings.TrimSpace(sessionID)
}

func resolveCanonicalCapabilities(snap map[string]any) (canSteer bool, canQueue bool) {
	if snap == nil {
		return false, false
	}
	if modes, ok := snap["turnInterveneModes"].([]string); ok {
		for _, mode := range modes {
			if strings.TrimSpace(mode) == "steer_current" {
				canSteer = true
				break
			}
		}
	} else if modes, ok := snap["turnInterveneModes"].([]any); ok {
		for _, raw := range modes {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) == "steer_current" {
				canSteer = true
				break
			}
		}
	}
	if caps, ok := snap["capabilities"].(map[string]any); ok {
		if entry, ok := caps["turn.queue"].(map[string]any); ok {
			support, _ := entry["support"].(string)
			if support == "native" || support == "emulated" {
				canQueue = true
			}
		}
	}
	return canSteer, canQueue
}

func canonicalEndpointFromSnapshot(sessionID string, snap *chatruntime.Snapshot) *Endpoint {
	canSteer, canQueue := resolveCanonicalCapabilities(snap.CapabilitySnapshot)
	state := strings.TrimSpace(snap.State)
	if state == "" {
		state = "idle"
	}
	var features []string
	features = append(features, "turn.submit")
	if canSteer {
		features = append(features, "turn.intervene:steer_current")
	}
	if canQueue {
		features = append(features, "queue.add")
	}
	ep := &Endpoint{
		CapabilityView: CapabilityView{
			Protocol:      ProtocolCanonicalChat,
			Label:         "Canonical Chat",
			TargetKey:     canonicalTargetKey(sessionID),
			TargetID:      sessionID,
			State:         state,
			SupportsSteer: canSteer,
			Features:      features,
		},
		sessionID:   sessionID,
		supportsQ:   canQueue,
		canSteerNow: canSteer,
	}
	if snap.ActiveTurn != nil {
		ep.turnID = strings.TrimSpace(snap.ActiveTurn.RunID)
		ep.CapabilityView.State = "working"
	}
	return ep
}

func (s *Service) resolveCanonical(ctx context.Context, sessionID string) (*Endpoint, error) {
	port := s.getCanonical()
	if port == nil {
		return nil, fmt.Errorf("%w: canonical chat runtime unavailable", ErrProtocolUnsupported)
	}
	snap, err := port.GetSnapshot(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSessionNotFound, err)
	}
	if snap == nil || strings.EqualFold(snap.State, "closed") || strings.EqualFold(snap.State, "archived") {
		return nil, fmt.Errorf("%w: canonical session is closed", ErrSessionNotFound)
	}
	return canonicalEndpointFromSnapshot(sessionID, snap), nil
}

func (s *Service) listLiveCanonical(ctx context.Context) []chatruntime.Session {
	port := s.getCanonical()
	if port == nil {
		return nil
	}
	sessions, err := port.ListSessions(ctx, chatruntime.ListSessionsFilter{Limit: 32})
	if err != nil {
		return nil
	}
	var live []chatruntime.Session
	for _, sess := range sessions {
		state := strings.ToLower(strings.TrimSpace(sess.State))
		if state == "closed" || state == "archived" {
			continue
		}
		if sess.ActiveTurn != nil || state == "running" || state == "waiting_input" {
			live = append(live, sess)
		}
	}
	return live
}

func (s *Service) sendCanonical(ctx context.Context, ep Endpoint, req SendRequest) (SendReceipt, error) {
	port := s.getCanonical()
	if port == nil {
		return SendReceipt{}, fmt.Errorf("%w: canonical chat runtime unavailable", ErrProtocolUnsupported)
	}
	snap, err := port.GetSnapshot(ctx, ep.sessionID)
	if err != nil || snap == nil {
		return SendReceipt{}, fmt.Errorf("%w: canonical session unavailable", ErrSessionNotFound)
	}
	canSteer, canQueue := resolveCanonicalCapabilities(snap.CapabilitySnapshot)
	commandID := "proto-" + req.RequestID

	if snap.ActiveTurn != nil {
		if canSteer && strings.ToLower(strings.TrimSpace(req.Mode)) != "turn" {
			res, err := port.DispatchCommand(ctx, ep.sessionID, map[string]any{
				"commandId": commandID,
				"type":      "turn.intervene",
				"payload": map[string]any{
					"mode":          "steer_current",
					"content":       req.Body,
					"expectedRunId": snap.ActiveTurn.RunID,
				},
			})
			if err != nil {
				return SendReceipt{}, fmt.Errorf("%w: %v", ErrProtocolFailed, err)
			}
			turnID := firstNonEmpty(asString(res["turnId"]), snap.ActiveTurn.TurnID)
			return SendReceipt{
				OK:                true,
				Protocol:          ProtocolCanonicalChat,
				ReceiptStatus:     ReceiptSteered,
				ProtocolMessageID: commandID,
				TargetSessionID:   ep.sessionID,
				TurnID:            turnID,
				SentAt:            time.Now().UTC().Format(time.RFC3339Nano),
			}, nil
		}
		if canQueue {
			res, err := port.DispatchCommand(ctx, ep.sessionID, map[string]any{
				"commandId": commandID,
				"type":      "queue.add",
				"payload": map[string]any{
					"content": req.Body,
					"policy":  "after_turn",
				},
			})
			if err != nil {
				return SendReceipt{}, fmt.Errorf("%w: %v", ErrProtocolFailed, err)
			}
			queueID := asString(res["queueId"])
			return SendReceipt{
				OK:                true,
				Protocol:          ProtocolCanonicalChat,
				ReceiptStatus:     ReceiptHeld,
				ProtocolMessageID: firstNonEmpty(queueID, commandID),
				TargetSessionID:   ep.sessionID,
				SentAt:            time.Now().UTC().Format(time.RFC3339Nano),
				Detail:            "会话正在运行，已通过原生 queue.add 排入下一轮",
			}, nil
		}
		return SendReceipt{}, fmt.Errorf("%w: 会话正在执行中，当前通道不支持插话或排队", ErrTargetBusy)
	}

	res, err := port.DispatchCommand(ctx, ep.sessionID, map[string]any{
		"commandId": commandID,
		"type":      "turn.submit",
		"payload": map[string]any{
			"content": req.Body,
		},
	})
	if err != nil {
		return SendReceipt{}, fmt.Errorf("%w: %v", ErrProtocolFailed, err)
	}
	return SendReceipt{
		OK:                true,
		Protocol:          ProtocolCanonicalChat,
		ReceiptStatus:     ReceiptAccepted,
		ProtocolMessageID: commandID,
		TargetSessionID:   ep.sessionID,
		TurnID:            asString(res["turnId"]),
		SentAt:            time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}
