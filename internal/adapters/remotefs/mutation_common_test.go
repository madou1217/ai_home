//go:build darwin || linux || windows

package remotefs

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func privateACLRequest(kind string, mode uint32) p.MutationRequest {
	return p.MutationRequest{
		ID: uuid.NewString(), Operation: p.MutationPrivateACL, Path: "private-object", ParentIdentity: "parent-id", Mode: mode,
		Expected: &p.MountMetadata{
			Identity: "file-id", NativeACLVersion: "sha256:" + strings.Repeat("a", 64), NativeACLModel: "native-opaque",
			RemoteFSMetadata: p.RemoteFSMetadata{Kind: kind},
		},
	}
}

func TestPrivateACLMutationValidationIsExact(t *testing.T) {
	if err := validateMutation(privateACLRequest("file", 0600)); err != nil {
		t.Fatalf("valid private file ACL: %v", err)
	}
	if err := validateMutation(privateACLRequest("directory", 0700)); err != nil {
		t.Fatalf("valid private directory ACL: %v", err)
	}
	for name, request := range map[string]p.MutationRequest{
		"broad-mode":       func() p.MutationRequest { r := privateACLRequest("file", 0640); return r }(),
		"missing-expected": func() p.MutationRequest { r := privateACLRequest("file", 0600); r.Expected = nil; return r }(),
		"missing-acl-version": func() p.MutationRequest {
			r := privateACLRequest("file", 0600)
			r.Expected.NativeACLVersion = ""
			return r
		}(),
		"wrong-directory-mode": privateACLRequest("directory", 0600),
		"wrong-file-mode":      privateACLRequest("file", 0700),
	} {
		if err := validateMutation(request); err == nil {
			t.Errorf("%s request was admitted", name)
		}
	}
}
