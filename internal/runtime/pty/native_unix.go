//go:build !windows

package pty

// NewNativeStarter is the native workspace terminal backend. On Unix
// confinement is supplied by the authority's isolated starter.
func NewNativeStarter() Starter { return NewStarter() }
