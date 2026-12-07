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

// acceptMetadataWitness runs under mutationMu after a committed metadata-only
// mutation (chmod / times / private ACL) from this mount. Only live local
// descriptors matching path, parent and the exact prior version advance so
// reconnect witness recovery stays synchronized (e.g. git fchmodat on an open
// .git/config.lock). External edits or identity/size changes never advance.
func (v *volume) acceptMetadataWitness(nodePath, parentIdentity string, prev, next p.MountMetadata) {
	if prev.Identity == "" || next.Identity != prev.Identity || next.Size != prev.Size || next == prev {
		return
	}
	for h, witness := range v.writeWitnesses {
		if h.path == nodePath && h.parent == parentIdentity && witness == prev {
			v.writeWitnesses[h] = next
		}
	}
	for h, witness := range v.appendWitnesses {
		if h.path == nodePath && h.parent == parentIdentity && witness == prev {
			v.appendWitnesses[h] = next
		}
	}
}
