package providercliupgrade

import "github.com/madou1217/ai_home/internal/runtime/codexruntime"

// Old receipts still identify the npm package that is running. Subsequent
// updates use the same npm lifecycle as new installations.
func legacyCodexNPM(home, resolved string) bool {
	current, _, err := codexruntime.Current(home)
	return err == nil && current != "" && current == resolved
}
