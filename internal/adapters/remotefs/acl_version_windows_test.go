//go:build windows

package remotefs

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Native descriptor regression specification. Distinct ACLs that project to
// the same broad mode must have distinct optimistic versions.
func TestNTFSACLVersionDistinguishesNativeDescriptors(t *testing.T) {
	descriptors := []string{
		"O:SYG:SYD:P(A;;FA;;;SY)(A;;FR;;;BA)",
		"O:SYG:SYD:P(A;;FA;;;SY)(A;;FW;;;BA)",
		"O:SYG:SYD:P(A;;FR;;;BA)(A;;FA;;;SY)",
		"O:SYG:SYD:(A;;FA;;;SY)(A;;FR;;;BA)",
		"O:BAG:SYD:P(A;;FA;;;SY)(A;;FR;;;BA)",
		"O:SYG:BAD:P(A;;FA;;;SY)(A;;FR;;;BA)",
		"O:SYG:SYD:",
		"O:SYG:SY",
	}
	seen := map[string]string{}
	for _, value := range descriptors {
		sd, err := windows.SecurityDescriptorFromString(value)
		if err != nil {
			t.Fatalf("descriptor %q: %v", value, err)
		}
		digest, err := winACLVersion(sd)
		if err != nil || !strings.HasPrefix(digest, "sha256:") || len(digest) != 71 {
			t.Fatalf("descriptor %q: %q %v", value, digest, err)
		}
		again, err := winACLVersion(sd)
		if err != nil || again != digest {
			t.Fatalf("unstable descriptor version: %v", err)
		}
		if prior, ok := seen[digest]; ok {
			t.Fatalf("descriptor collision: %q and %q", prior, value)
		}
		seen[digest] = value
	}
}
