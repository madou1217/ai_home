package completion

import (
	"os/exec"
	"strings"
)

// ExternalCommand reports whether the PATH shorthand can be used. Never run a
// command to discover its flags, and never shadow an AIH command or provider.
func ExternalCommand(name string) bool {
	if name == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "__") ||
		strings.ContainsAny(name, `/\`) || isAllDigits(name) {
		return false
	}
	switch strings.ToLower(name) {
	case "aih", "aih-go", "version", "doctor", "bench", "network", "launch", "toolkit":
		// Internal and diagnostic commands not listed in the public command tree.
		return false
	}
	if _, found := findTopLevelCommand(name); found || knownProvider(name) || isHarnessShorthand(name) {
		return false
	}
	_, err := exec.LookPath(name)
	return err == nil
}

func managesProxyFlag(prior []string) bool {
	head := at(prior, 0)
	if isProviderName(head) {
		return at(prior, 1) == "install" || at(prior, 1) == "update"
	}
	return head == "exec" || ExternalCommand(head)
}
