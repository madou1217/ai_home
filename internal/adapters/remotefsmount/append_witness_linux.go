//go:build linux

package remotefsmount

import p "github.com/madou1217/ai_home/internal/remoteconnector"

// acceptAppendWitness runs under mutationMu after a committed operation with
// a matching ID. Only registered local live descriptors with the exact prior
// version can advance. The authority still verifies the exact version on
// reopen; no lookup-derived version, cross-mount guess or mutation replay.
func (v *volume) acceptAppendWitness(h *writeHandle, op string, length int, out p.MutationResult) {
	self, ok := v.appendWitnesses[h]
	if !ok || out.Metadata == nil || out.State != "committed" {
		return
	}
	next := out.Metadata.Version()
	if op == p.MutationAppend && out.AppendPrevious != nil {
		prev := out.AppendPrevious.Version()
		if self != prev {
			delete(v.appendWitnesses, h)
			return
		}
		if out.State == "committed" &&
			prev.Identity != "" && prev.Identity == next.Identity && next.Identity == h.expected.Identity &&
			prev.Kind == "file" && next.Kind == "file" && length > 0 && out.Written == length &&
			prev.Mode == next.Mode && prev.NativeACLVersion == next.NativeACLVersion && prev.NativeACLModel == next.NativeACLModel &&
			prev.Size >= 0 && next.Size >= prev.Size && next.Size-prev.Size == int64(length) {
			for peer, witness := range v.appendWitnesses {
				if peer != h && peer.path == h.path && peer.parent == h.parent && witness == prev {
					v.appendWitnesses[peer] = next
				}
			}
		}
	}
	v.appendWitnesses[h] = next
}
