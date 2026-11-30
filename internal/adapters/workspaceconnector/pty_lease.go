package workspaceconnector

import (
	"context"
	"encoding/hex"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const ptyLeaseTTL = time.Duration(p.PTYLeaseTTLMS) * time.Millisecond

// All fields are guarded by remotePTY.mu. Input, resize and lease transfer
// also hold inputMu, so a new controller cannot be granted while an old
// admitted write is in flight. The sticky generation fences legacy I/O
// for the remaining life of the terminal, even after release or expiry.
func (s *remotePTY) leaseActiveLocked() bool {
	return s.leaseToken != "" && time.Now().Before(s.leaseUntil)
}
func (s *remotePTY) authorizeLeaseLocked(ref p.PTYRef, leased bool) error {
	if !leased {
		if !ref.Unleased() {
			return p.NewProtocolError(p.CodeInvalidPayload, "lease requires versioned PTY operation")
		}
		if s.leaseGeneration != 0 {
			return p.NewProtocolError(p.CodeVersionConflict, "PTY requires its current attachment lease")
		}
		return nil
	}
	if !p.ValidPTYLeaseToken(ref.Lease) || ref.Generation == 0 || !s.leaseActiveLocked() || ref.Generation != s.leaseGeneration || ref.Lease != s.leaseToken {
		return p.NewProtocolError(p.CodeVersionConflict, "PTY attachment lease expired or fenced")
	}
	s.leaseUntil = time.Now().Add(ptyLeaseTTL)
	return nil
}

func (t *ptyPlane) acquireLease(ctx context.Context, r p.PTYLeaseAcquireRequest) (out p.PTYLeaseResult, retErr error) {
	if !p.ValidPTYLeaseToken(r.Lease) || r.Generation == ^uint64(0) || r.Journal == "" || r.RootIdentity == "" || !r.ValidCheckpoint() {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "invalid PTY attachment lease request")
	}
	t.mu.Lock()
	s := t.items[r.ID]
	if t.closed || t.log == nil || s == nil {
		t.mu.Unlock()
		return out, p.NewProtocolError(p.CodeStaleHandle, "PTY no longer exists")
	}
	valid := t.isolated && s.owned != nil && r.Journal == t.log.Instance() && r.RootIdentity == t.rootIdentity
	t.mu.Unlock()
	if !valid {
		return out, p.NewProtocolError(p.CodeVersionConflict, "owned PTY authority differs")
	}
	defer func() {
		if retErr != nil {
			return
		}
		t.mu.Lock()
		alive := !t.closed && t.items[r.ID] == s
		t.mu.Unlock()
		if !alive {
			out = p.PTYLeaseResult{}
			retErr = p.NewProtocolError(p.CodeStaleHandle, "PTY retired during lease acquisition")
		}
	}()
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if s.inputFailed || s.incomplete || (s.closing && !s.exited) {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY continuity unavailable")
	}
	if s.leaseActiveLocked() {
		if s.leaseToken != r.Lease || s.leaseGeneration != r.Generation+1 {
			return out, p.NewProtocolError(p.CodeVersionConflict, "PTY already attached")
		}
		// Retry the identical acquisition only while its grant is still live.
		s.leaseUntil = time.Now().Add(ptyLeaseTTL)
		return p.PTYLeaseResult{Generation: s.leaseGeneration, TTLMS: p.PTYLeaseTTLMS}, nil
	}
	if s.leaseGeneration != r.Generation {
		return out, p.NewProtocolError(p.CodeVersionConflict, "PTY attachment generation changed")
	}
	// A mismatched durable checkpoint must not fence a legacy controller,
	// even if the caller has the same privileged management credentials.
	digest := ""
	if s.inputSeq != 0 {
		digest = hex.EncodeToString(s.inputDigest[:])
	}
	if !r.MatchesCheckpoint(s.floor, s.end, s.inputSeq, digest) {
		return out, p.NewProtocolError(p.CodeVersionConflict, "PTY checkpoint differs from live authority")
	}
	s.leaseGeneration++
	s.leaseToken = r.Lease
	s.leaseUntil = time.Now().Add(ptyLeaseTTL)
	s.signal()
	return p.PTYLeaseResult{Generation: s.leaseGeneration, TTLMS: p.PTYLeaseTTLMS}, nil
}
func (t *ptyPlane) releaseLease(ctx context.Context, r p.PTYRef) error {
	s, err := t.find(r.ID)
	if err != nil {
		return err
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	if !p.ValidPTYLeaseToken(r.Lease) || r.Generation == 0 || r.Generation != s.leaseGeneration || r.Lease != s.leaseToken {
		return p.NewProtocolError(p.CodeVersionConflict, "PTY release lease differs")
	}
	// Keep the last token for idempotent release, but never revive it.
	s.leaseUntil = time.Time{}
	s.signal()
	return nil
}
