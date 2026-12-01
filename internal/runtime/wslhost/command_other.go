//go:build !windows

package wslhost

import "context"

func ExecutablePath() (string, error)                                   { return "", ErrUnsupported }
func ResolveExecutable(context.Context, string, string) (string, error) { return "", ErrUnsupported }
