//go:build linux

package remotefsmount

import (
	"context"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type nativeACLInheritancePolicyKey struct{}

// WithNativeACLInheritance is trusted mount-owner policy, not an Agent RPC
// or a means to set Windows ACLs. Private creation is a separate contract.
func WithNativeACLInheritance(ctx context.Context) context.Context {
	return context.WithValue(ctx, nativeACLInheritancePolicyKey{}, true)
}

func nativeACLInheritanceAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(nativeACLInheritancePolicyKey{}).(bool)
	return allowed
}

func (v *volume) createPermissionMode(directory bool, mode uint32) (p.CreatePermissionMode, bool) {
	// POSIX chmod implies the existing POSIX create implementation.
	if v.writeFeatures[p.WriteFeatureChmod] {
		return "", true
	}
	if v.writeFeatures[p.WriteFeaturePrivateACL] && p.NativeACLPrivateCreateAllowed(directory, mode) {
		return p.CreatePrivateNativeACL, true
	}
	if v.writeFeatures[p.WriteFeatureNativeACL] && p.NativeACLCreateAllowed(directory, mode, v.allowNativeACLInherit) {
		return p.CreateInheritNativeACL, true
	}
	// Old/unknown authority may inherit broader permissions. Never
	// silently dispatch a create when the permission model is unknown.
	return "", false
}
