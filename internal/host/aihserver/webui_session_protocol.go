package aihserver

import (
	"context"

	"github.com/madou1217/ai_home/internal/host/codexlocalappserver"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionprotocol"
)

type liveSessionFunc func(context.Context) ([]persistent.SessionRow, error)

func (fn liveSessionFunc) CollectLiveSessions(ctx context.Context) ([]persistent.SessionRow, error) {
	return fn(ctx)
}

func listLocalCodexServers(aiHomeDir string) []sessionprotocol.LocalCodexServerInfo {
	records := codexlocalappserver.ListLiveLocalServers(aiHomeDir)
	out := make([]sessionprotocol.LocalCodexServerInfo, len(records))
	for i, rec := range records {
		out[i] = sessionprotocol.LocalCodexServerInfo{
			URL:         rec.URL,
			Token:       rec.Token,
			ParentPID:   rec.ParentPID,
			TmuxSocket:  rec.TmuxSocket,
			TmuxSession: rec.TmuxSession,
			TmuxPane:    rec.TmuxPane,
		}
	}
	return out
}
