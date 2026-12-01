package workspaceconnector

import (
	"encoding/json"
	"slices"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestMissingRequiredMountLease(t *testing.T) {
	capabilities := p.Capabilities{RemoteFSMount: true, MountLeaseRequired: true}
	marshal := func(value any) json.RawMessage {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	cases := []struct {
		name      string
		operation string
		payload   any
		want      bool
	}{
		{"bootstrap root lookup", p.OperationMountLookup, p.MountPathRequest{Path: "."}, false},
		{"unscoped lookup", p.OperationMountLookup, p.MountPathRequest{Path: "src"}, true},
		{"unscoped list", p.OperationMountList, p.MountPathRequest{Path: "."}, true},
		{"unscoped open", p.OperationMountOpen, p.MountPathRequest{Path: "src/main.go"}, true},
		{"leased open", p.OperationMountOpen, struct {
			p.MountLeaseRef
			p.MountPathRequest
		}{p.MountLeaseRef{Lease: "lease-1"}, p.MountPathRequest{Path: "src/main.go"}}, false},
		{"lease admission", p.OperationMountLeaseOpen, p.MountLeaseOpenRequest{RequestID: "request-1"}, false},
		{"lease renewal", p.OperationMountLeaseRenew, p.MountLeaseRef{Lease: "lease-1"}, false},
		{"unscoped renewal", p.OperationMountLeaseRenew, p.MountLeaseRef{}, true},
		{"legacy policy", p.OperationMountOpen, p.MountPathRequest{Path: "src/main.go"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caps := capabilities
			if tc.name == "legacy policy" {
				caps.MountLeaseRequired = false
			}
			if got := missingRequiredMountLease(caps, tc.operation, marshal(tc.payload)); got != tc.want {
				t.Fatalf("missingRequiredMountLease() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExperimentalNativeGrantIncludesCompletePTYLeaseLifecycle(t *testing.T) {
	operations := experimentalNativeOperations()
	for _, operation := range []string{
		p.OperationPTYInspectOwned,
		p.OperationPTYOpenOwned,
		p.OperationPTYCancelOwned,
		p.OperationPTYStatus,
		p.OperationPTYLeaseAcquire,
		p.OperationPTYLeaseRelease,
		p.OperationPTYLeaseStatus,
		p.OperationPTYLeaseRead,
		p.OperationPTYLeaseInput,
		p.OperationPTYLeaseResize,
	} {
		if !slices.Contains(operations, operation) {
			t.Fatalf("experimental native grant omits required PTY lifecycle operation %q", operation)
		}
	}
	for _, operation := range []string{
		p.OperationPTYOpen,
		p.OperationPTYOpenIsolated,
		p.OperationPTYRead,
		p.OperationPTYInput,
		p.OperationPTYResize,
		p.OperationPTYClose,
		p.OperationRemoteExecStart,
		p.OperationRemoteExecCancelLaunch,
	} {
		if slices.Contains(operations, operation) {
			t.Fatalf("experimental native grant exposes legacy unowned operation %q", operation)
		}
	}
}
