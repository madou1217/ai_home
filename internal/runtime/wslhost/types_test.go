package wslhost

import "testing"

func TestExecutionFingerprintBindsProtocolVersionWithoutChangingLegacyV3(t *testing.T) {
	spec := ExecutionSpec{
		Distribution: "Ubuntu", ID: "job-0123456789abcdef01",
		StateRoot:     "/home/test/.local/state/aih-wsl-supervisor-v3/execution-v4",
		WorkspaceRoot: "/home/test/.local/state/aih-wsl-supervisor-v3/mount-0123456789abcdef",
		DrvFSRoot:     "/mnt/c/workspace", WorkspaceID: "workspace-id",
		WindowsRoot: `C:\workspace`, WindowsState: `C:\workspace\.aih-state`,
		StateDirLinux: "/mnt/c/workspace/.aih-state", WindowsCwd: `C:\workspace`,
		AuthorityIdentity: "authority-identity", Cwd: "/workspace",
		Executable: "/usr/bin/python3", Args: []string{"-c", "print('x')"}, TimeoutMS: 5000,
	}
	legacy, err := ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil {
		t.Fatal(err)
	}
	spec.ProtocolVersion = 3
	legacyV3, err := ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if legacyV3 != legacy {
		t.Fatal("legacy v3 fingerprint changed during compatibility handling")
	}
	spec.ProtocolVersion = 4
	current, err := ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if legacy == current {
		t.Fatal("protocol version 4 was not included in the execution fingerprint")
	}
	spec.ProtocolVersion = 0
	again, err := ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if again != legacy {
		t.Fatal("legacy protocol fingerprint changed when protocol version is omitted")
	}
}
