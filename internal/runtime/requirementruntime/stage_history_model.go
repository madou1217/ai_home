package requirementruntime

import (
	"context"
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
func (d *WorkDispatcher) historicalModelCheck(ctx context.Context, workspace string, r requirements.StageRun, src chatruntime.HistoricalStageSource) string {
	const unavailable = "unavailable"
	spec := r.Requested
	projection := sessionread.ResolveAccountRuntimeDir(d.AIHomeDir, "codex", spec.AccountRef)
	if !chatruntime.IsPublicAccountRef(spec.AccountRef) || !filepath.IsAbs(projection) || src.Home != filepath.Join(projection, providerroot.ConfigDir("codex")) ||
		!strings.HasSuffix(filepath.Base(src.Path), "-"+r.NativeThreadID+".jsonl") || !filepath.IsAbs(workspace) ||
		r.Observed == nil || src.Effort != r.Observed.ReasoningEffort || spec.ReasoningEffort == "" || spec.Model == "" || src.Model == "" {
		return unavailable
	}
	file, err := d.openStageRollout(spec.AccountRef, src.Home, src.Path)
	if err != nil {
		return unavailable
	}
	defer file.Close()
	target := codexrollout.HistoricalTurn{
		ThreadID: r.NativeThreadID, TurnID: src.NativeTurn, Cwd: workspace,
		NotBefore: r.CreatedAt, NotAfter: src.EndedAt, Terminal: src.Terminal,
	}
	model, effort, ok := target.ReadContext(ctx, file)
	if !ok {
		return unavailable
	}
	if model != spec.Model || effort != spec.ReasoningEffort || src.Model != model || src.Effort != effort {
		return "mismatch"
	}
	return "matched"
}
