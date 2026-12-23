//go:build windows

package main

// The fingerprint browser is macOS-only. Windows keeps the entry until the
// server process tree is torn down by the OS.
func ownerProcessAlive(int) bool { return true }
