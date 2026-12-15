package requirementruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// Never use the session's current runtime binding as evidence of a superseded
// attempt. A successful comparison is a diagnostic, not a stage identity.
func (d *WorkDispatcher) historicalSource(workspace string, r requirements.StageRun, src chatruntime.HistoricalStageSource) (*os.File, codexrollout.HistoricalTurn) {
	spec := r.Requested
	projection := sessionread.ResolveAccountRuntimeDir(d.AIHomeDir, "codex", spec.AccountRef)
	if !chatruntime.IsPublicAccountRef(spec.AccountRef) || !filepath.IsAbs(projection) || src.Home != filepath.Join(projection, providerroot.ConfigDir("codex")) ||
		!strings.HasSuffix(filepath.Base(src.Path), "-"+r.NativeThreadID+".jsonl") || !filepath.IsAbs(workspace) ||
		r.Observed == nil || src.Effort != r.Observed.ReasoningEffort || spec.ReasoningEffort == "" || spec.Model == "" || src.Model == "" {
		return nil, codexrollout.HistoricalTurn{}
	}
	file, err := d.openStageRollout(spec.AccountRef, src.Home, src.Path)
	if err != nil {
		return nil, codexrollout.HistoricalTurn{}
	}
	return file, codexrollout.HistoricalTurn{
		ThreadID: r.NativeThreadID, TurnID: src.NativeTurn, Cwd: workspace,
		NotBefore: r.CreatedAt, NotAfter: src.EndedAt, Terminal: src.Terminal,
	}
}

func (d *WorkDispatcher) historicalModelCheck(ctx context.Context, workspace string, r requirements.StageRun, src chatruntime.HistoricalStageSource) string {
	const unavailable = "unavailable"
	spec := r.Requested
	file, target := d.historicalSource(workspace, r, src)
	if file == nil {
		return unavailable
	}
	defer file.Close()
	model, effort, ok := target.ReadContext(ctx, file)
	if !ok {
		return unavailable
	}
	if model != spec.Model || effort != spec.ReasoningEffort || src.Model != model || src.Effort != effort {
		return "mismatch"
	}
	return "matched"
}
