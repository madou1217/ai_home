//go:build !windows

package remotefs

func platformPathValid(string) bool { return true }
