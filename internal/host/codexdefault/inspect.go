package codexdefault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/host/aihdefault"
)

// Inspection describes the persisted LOCAL host selection, not a remote Server
// account relation and not proof that an already-running client loaded it.
type Inspection struct {
	Mode         string `json:"mode"`
	Selector     string `json:"selector,omitempty"`
	Source       string `json:"source"`
	AccountRef   string `json:"account_ref,omitempty"`
	CLIAccountID string `json:"cli_account_id,omitempty"`
	UpdatedAtMS  int64  `json:"updated_at_ms,omitempty"`
}

// Inspect shares Apply's ownership semantics without Apply's filesystem,
// credential, journal-recovery, schema or process side effects.
func Inspect(ctx context.Context, aiHomeDir string) (Inspection, error) {
	out := Inspection{Mode: "unset", Source: "local_host"}
	facts, err := sqliteaccount.InspectCodexHostDefault(ctx, aiHomeDir)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	state := facts.State
	if state.Owner == "go" && !facts.HasOwnership {
		return out, fmt.Errorf("codex_default_state_inconsistent")
	}
	if facts.HasOwnership {
		if facts.OwnershipOwner != "go" || state.Owner != "go" || state.Legacy != "" || state.ExpectedRef != state.Ref {
			return out, fmt.Errorf("codex_default_state_inconsistent")
		}
		out.Source = "go_owned"
	}
	if state.Profile != "" {
		if state.Profile != aihdefault.ServerProfileID || state.Ref != "" || state.Legacy != "" {
			return out, fmt.Errorf("codex_default_state_inconsistent")
		}
		out.Mode, out.Selector = "gateway", aihdefault.ServerProfileID
		return out, nil
	}
	if state.Ref == "" {
		if facts.HasOwnership || state.Owner == "go" || state.Legacy != "" {
			return out, fmt.Errorf("codex_default_state_inconsistent")
		}
		return out, nil
	}
	if !facts.AccountFound || facts.AccountProvider != "codex" || !facts.Enabled || !facts.HasCredential || facts.CLIAccountID <= 0 {
		return out, fmt.Errorf("codex_default_account_unavailable")
	}
	if _, err := accountcore.ParseAccountRef(state.Ref); err != nil {
		return out, fmt.Errorf("codex_default_state_invalid")
	}
	out.Mode, out.AccountRef = "native", state.Ref
	out.CLIAccountID = strconv.FormatInt(facts.CLIAccountID, 10)
	out.Selector, out.UpdatedAtMS = out.CLIAccountID, state.Version
	return out, nil
}
