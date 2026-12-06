//go:build linux

package remotefsmount

import (
	"context"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"syscall"
)

func (v *volume) checkRoot(ctx context.Context) syscall.Errno {
	var md p.MountMetadata
	if e := v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: ".", Identity: v.rootIdentity}, &md); e != 0 {
		return e
	}
	if md.Identity != v.rootIdentity || md.Kind != "directory" {
		return syscall.ESTALE
	}
	return 0
}
func (h *handle) reopen(ctx context.Context) syscall.Errno {
	if e := h.v.checkRoot(ctx); e != 0 {
		return e
	}
	var r p.MountOpenResult
	if e := h.v.call(ctx, p.OperationMountOpen, p.MountPathRequest{Path: h.path, Identity: h.expected.Identity}, &r); e != 0 {
		return e
	}
	if r.Handle == "" || r.Metadata.Version() != h.expected.Version() {
		if r.Handle != "" {
			_ = h.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: r.Handle}, nil)
		}
		return syscall.ESTALE
	}
	h.id = r.Handle
	return 0
}
func (h *writeHandle) reopen(ctx context.Context) syscall.Errno {
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	return h.reopenLocked(ctx)
}

func (h *writeHandle) reopenLocked(ctx context.Context) syscall.Errno {
	if h.appendRecoveryBlocked {
		return syscall.EIO
	}
	if h.v.writeBlocked && !h.v.tryRecoverWriteGateLocked(ctx) {
		return syscall.EIO
	}
	if e := h.v.checkRoot(ctx); e != 0 {
		return e
	}
	expected := h.expected
	if witness, ok := h.v.appendWitnesses[h]; ok {
		expected = witness
	} else if witness, ok := h.v.writeWitnesses[h]; ok {
		expected = witness
	}
	r, e := h.v.openWrite(ctx, h.path, h.parent, expected, h.appendMode)
	if e != 0 {
		if e == syscall.EAGAIN {
			delete(h.v.writeWitnesses, h)
			if h.appendMode {
				h.appendRecoveryBlocked = true
				delete(h.v.appendWitnesses, h)
			}
		}
		return e
	}
	h.id = r.id
	h.expected = expected
	return 0
}
