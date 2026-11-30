//go:build !darwin && !linux

package workspaceconnector

func trustedSandboxBinary(string) bool { return false }
