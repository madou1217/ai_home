package remoteconnector

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestOperationAllowlistIntersectsAndEnforces(t *testing.T) {
	allowed := NormalizeCapabilities(Capabilities{
		RemoteExec: true, Approval: true, WatchJob: true, InterruptJob: true, RemoteFSMount: true,
		RemoteFSRead: true, ReadFile: true, ListDirectory: true,
		Operations: []string{OperationRemoteExecStartOwned, OperationRemoteExecInspect, OperationRemoteExecCancelOwned},
	})
	declared := Capabilities{
		RemoteExec: true, Approval: true, WatchJob: true, InterruptJob: true, RemoteFSMount: true,
		RemoteFSRead: true, ReadFile: true, ListDirectory: true,
	}
	granted := IntersectCapabilities(allowed, declared)
	if !SupportsOperation(granted, OperationRemoteExecStartOwned) ||
		!SupportsOperation(granted, OperationRemoteExecInspect) ||
		!SupportsOperation(granted, OperationRemoteExecCancelOwned) {
		t.Fatal("explicit owned operations were not preserved")
	}
	if SupportsOperation(granted, OperationRemoteExecStart) ||
		SupportsOperation(granted, OperationRemoteExecCancelLaunch) {
		t.Fatal("legacy unowned operations escaped the explicit allowlist")
	}

	narrow := declared
	narrow.Operations = []string{OperationRemoteExecInspect, OperationRemoteExecStart}
	narrowed := IntersectCapabilities(allowed, narrow)
	if !SupportsOperation(narrowed, OperationRemoteExecInspect) ||
		SupportsOperation(narrowed, OperationRemoteExecStartOwned) ||
		SupportsOperation(narrowed, OperationRemoteExecStart) {
		t.Fatal("operation intersection did not enforce the narrower declaration")
	}
}

func TestOperationAllowlistLegacyNilAndExplicitEmptyDiffer(t *testing.T) {
	legacy := NormalizeCapabilities(Capabilities{RemoteExec: true, Approval: true, WatchJob: true, InterruptJob: true, RemoteFSMount: true})
	if !SupportsOperation(legacy, OperationRemoteExecStart) {
		t.Fatal("nil operation list must preserve legacy coarse-grained behavior")
	}

	empty := IntersectCapabilities(Capabilities{
		RemoteExec: true, Approval: true, WatchJob: true, InterruptJob: true, RemoteFSMount: true,
		RemoteFSRead: true, ReadFile: true, ListDirectory: true,
		Operations: []string{OperationRemoteExecStartOwned},
	}, Capabilities{
		RemoteExec: true, Approval: true, WatchJob: true, InterruptJob: true, RemoteFSMount: true,
		RemoteFSRead: true, ReadFile: true, ListDirectory: true,
		Operations: []string{},
	})
	if empty.Operations == nil || len(empty.Operations) != 0 {
		t.Fatalf("empty intersection lost explicit deny-all state: %#v", empty.Operations)
	}
	if SupportsOperation(empty, OperationRemoteExecStartOwned) {
		t.Fatal("explicit empty operation list must deny all operations")
	}
}

func TestMountLeaseRequiredIsServerOwnedPolicy(t *testing.T) {
	serverGrant := Capabilities{RemoteFSMount: true, RemoteFSRead: true, ReadFile: true, ListDirectory: true, MountLeaseProtocol: true, MountLeaseRequired: true}
	supportedConnector := Capabilities{RemoteFSMount: true, RemoteFSRead: true, ReadFile: true, ListDirectory: true, MountLeaseProtocol: true}
	granted := IntersectCapabilities(serverGrant, supportedConnector)
	if !granted.MountLeaseRequired {
		t.Fatal("connector omitted server-owned mount lease policy despite declaring protocol support")
	}
	legacyConnector := Capabilities{RemoteFSMount: true, RemoteFSRead: true, ReadFile: true, ListDirectory: true}
	if IntersectCapabilities(serverGrant, legacyConnector).MountLeaseRequired {
		t.Fatal("legacy connector without the lease protocol was granted a managed mount session")
	}
	if IntersectCapabilities(
		Capabilities{RemoteFSMount: true, RemoteFSRead: true, ReadFile: true, ListDirectory: true},
		Capabilities{RemoteFSMount: true, RemoteFSRead: true, ReadFile: true, ListDirectory: true, MountLeaseProtocol: true, MountLeaseRequired: true},
	).MountLeaseRequired {
		t.Fatal("connector self-declaration created a server mount lease policy")
	}
}

func TestNormalizeCapabilitiesCanonicalizesOperationAllowlist(t *testing.T) {
	got := NormalizeCapabilities(Capabilities{Operations: []string{" z ", "a", "z", "", "a"}})
	want := []string{"a", "z"}
	if !reflect.DeepEqual(got.Operations, want) {
		t.Fatalf("operations = %#v, want %#v", got.Operations, want)
	}
	empty := NormalizeCapabilities(Capabilities{Operations: []string{}})
	if empty.Operations == nil {
		t.Fatal("explicit empty operation list became nil")
	}
}

func TestCapabilitiesJSONPreservesNilAndEmptyOperationAllowlist(t *testing.T) {
	for _, operations := range [][]string{nil, []string{}} {
		raw, err := json.Marshal(Capabilities{Operations: operations})
		if err != nil {
			t.Fatal(err)
		}
		var decoded Capabilities
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if (operations == nil) != (decoded.Operations == nil) {
			t.Fatalf("operation allowlist nilness changed across JSON: input=%#v output=%#v", operations, decoded.Operations)
		}
	}
}
