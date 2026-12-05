//go:build !windows

package apps

func readWindowsRegistryFacts() []windowsRegistryFact { return nil }
func readWindowsAppxFacts() []windowsAppxFact         { return nil }
