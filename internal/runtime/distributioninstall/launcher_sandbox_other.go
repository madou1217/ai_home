//go:build !linux

package distributioninstall

import "context"

func ensureLauncherSandbox(context.Context, Options) error { return nil }
