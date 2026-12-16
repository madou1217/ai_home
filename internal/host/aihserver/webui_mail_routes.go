package aihserver

import (
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/mailplugin"
	"github.com/madou1217/ai_home/internal/transport/http/webuimailapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionhookapi"
)

func newMailRoutes(d webuiRouteDependencies) []webuiRoute {
	h := webuimailapi.Handler{Authorizer: d.Authorizer, Plugin: d.Mail}
	return []webuiRoute{
		{Pattern: "GET " + webuimailapi.Path, Handler: h},
		{Pattern: "POST " + webuimailapi.Path + "/config", Handler: h},
		{Pattern: "POST " + webuimailapi.Path + "/send", Handler: h},
	}
}

func observeMailHook(p *mailplugin.Service) func(string, webuisessionhookapi.NormalizeResult) {
	if p == nil {
		return nil
	}
	return func(id string, x webuisessionhookapi.NormalizeResult) {
		e := x.Event
		var kind string
		switch e.Type {
		case "session:turn-completed":
			// Idle observations and child stops are not additional deliveries.
			switch strings.ToLower(e.EventName) {
			case "stop", "appserverturncompleted", "afteragent":
				kind = "completed"
			default:
				return
			}
		case "session:turn-failed":
			kind = "failed"
		case "question-opened":
			kind = "waiting"
		default:
			return
		}
		p.Observe(mailplugin.Event{Kind: kind, Provider: x.Session.Provider, Session: x.Session.SessionID, Turn: e.TurnID, ID: id})
	}
}

func mailExtensions(p *mailplugin.Service) (*chatruntime.ExtensionPipeline, error) {
	if p == nil {
		return nil, nil
	}
	ext := &chatruntime.Extension{Observe: func(raw map[string]any, ctx chatruntime.ExtensionContext) {
		if ctx.Source != "runtime" {
			return
		}
		var kind string
		switch raw["type"] {
		case "turn.completed":
			kind = "completed"
		case "turn.failed":
			kind = "failed"
		case "interaction.requested":
			kind = "waiting"
		default:
			return
		}
		id, _ := raw["eventId"].(string)
		turn, _ := raw["turnId"].(string)
		src, _ := raw["source"].(map[string]any)
		provider, _ := src["provider"].(string)
		p.Observe(mailplugin.Event{Kind: kind, Provider: provider, Session: ctx.SessionID, Turn: turn, ID: id})
	}}
	return chatruntime.NewExtensionPipeline(chatruntime.ExtensionPipelineOptions{Extensions: []*chatruntime.Extension{ext}})
}
