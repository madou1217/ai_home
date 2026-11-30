package workspaceconnector

import (
	"context"
	"encoding/hex"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Take one coherent observation of the input acknowledgement and output
// ring. Do not hold the plane lock while waiting for input completion:
// input failure may trigger the terminal's shutdown/pump.
func (t *ptyPlane) status(ctx context.Context, ref p.PTYRef, leased bool) (p.PTYStatusResult, error) {
	var out p.PTYStatusResult
	t.mu.Lock()
	s := t.items[ref.ID]
	if t.closed || t.log == nil || s == nil {
		t.mu.Unlock()
		return out, p.NewProtocolError(p.CodeStaleHandle, "PTY no longer exists")
	}
	journalID, root, isolated := t.log.Instance(), t.rootIdentity, t.isolated
	t.mu.Unlock()
	s.inputMu.Lock()
	if err := ctx.Err(); err != nil {
		s.inputMu.Unlock()
		return out, err
	}
	s.mu.Lock()
	// Plain status is management observation only; it reveals no token
	// and never renews a lease.
	if leased {
		if err := s.authorizeLeaseLocked(ref, true); err != nil {
			s.mu.Unlock()
			s.inputMu.Unlock()
			return out, err
		}
	} else if !ref.Unleased() {
		s.mu.Unlock()
		s.inputMu.Unlock()
		return out, p.NewProtocolError(p.CodeInvalidPayload, "lease status requires versioned operation")
	}
	out = p.PTYStatusResult{LeaseGeneration: s.leaseGeneration, LeaseActive: s.leaseActiveLocked(), ID: ref.ID, Journal: journalID, RootIdentity: root, Owned: s.owned != nil, Isolated: isolated, Floor: s.floor, End: s.end, LastInputSequence: s.inputSeq, InputFailed: s.inputFailed, Closing: s.closing || s.confirmed, Exited: s.exited, Incomplete: s.incomplete, ExitCode: s.exitCode}
	if s.inputSeq != 0 {
		out.LastInputSHA256 = hex.EncodeToString(s.inputDigest[:])
	}
	s.mu.Unlock()
	s.inputMu.Unlock()
	// Do not report a retired object as current. Never reopen it.
	t.mu.Lock()
	alive := !t.closed && t.items[ref.ID] == s
	t.mu.Unlock()
	if !alive {
		return p.PTYStatusResult{}, p.NewProtocolError(p.CodeStaleHandle, "PTY retired during observation")
	}
	if err := p.ValidatePTYStatus(ref, out); err != nil {
		return p.PTYStatusResult{}, p.NewProtocolError(p.CodeInternal, "invalid live PTY observation")
	}
	return out, nil
}
