//go:build !darwin

package pluginhost

func collectProcessSnapshot(_ *snapshotAttempt, _ *snapshotArena) error {
	return brokerError("plugin_host_permission_unsupported")
}
