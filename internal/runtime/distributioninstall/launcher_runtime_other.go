//go:build !linux && !windows

package distributioninstall

import "context"

func ensureLauncherRuntime(_ context.Context, _ Options, _ Build) error { return nil }
