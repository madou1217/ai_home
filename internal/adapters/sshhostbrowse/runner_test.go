package sshhostbrowse

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshhostbrowseapi"
)

type fakeRemoteCommandRunner struct {
	results     []sshremote.Result
	errors      []error
	commands    []string
	argvs       [][]string
	argvResults []sshremote.Result
}

func (runner *fakeRemoteCommandRunner) Run(_ context.Context, command string, _ int) (sshremote.Result, error) {
	runner.commands = append(runner.commands, command)
	index := len(runner.commands) - 1
	if index < len(runner.errors) && runner.errors[index] != nil {
		return sshremote.Result{}, runner.errors[index]
	}
	if index >= len(runner.results) {
		return sshremote.Result{}, errors.New("unexpected remote command")
	}
	return runner.results[index], nil
}

func (runner *fakeRemoteCommandRunner) RunArgv(_ context.Context, argv []string, _ int) (sshremote.Result, error) {
	runner.argvs = append(runner.argvs, append([]string(nil), argv...))
	index := len(runner.argvs) - 1
	if index >= len(runner.argvResults) {
		return sshremote.Result{}, errors.New("unexpected argv command")
	}
	return runner.argvResults[index], nil
}

func TestRunRemoteArgvUsesPowerShellWhenStarted(t *testing.T) {
	fake := &fakeRemoteCommandRunner{results: []sshremote.Result{{Code: 0, Stdout: []byte("windows-output"), Stderr: []byte(powerShellExecMarker)}}}
	result, err := runRemoteArgv(context.Background(), fake, []string{"whoami"}, 4096)
	if err != nil || string(result.Stdout) != "windows-output" {
		t.Fatalf("runRemoteArgv = (%q, %v)", result.Stdout, err)
	}
	if len(fake.commands) != 1 || len(fake.argvs) != 0 {
		t.Fatalf("PowerShell path commands=%d argv=%d", len(fake.commands), len(fake.argvs))
	}
}

func TestRunRemoteArgvFallsBackToPOSIXWhenPowerShellMissing(t *testing.T) {
	fake := &fakeRemoteCommandRunner{
		results:     []sshremote.Result{{Code: 127, Stderr: []byte("powershell: command not found")}},
		argvResults: []sshremote.Result{{Code: 0, Stdout: []byte("posix-output")}},
	}
	result, err := runRemoteArgv(context.Background(), fake, []string{"whoami"}, 4096)
	if err != nil || string(result.Stdout) != "posix-output" {
		t.Fatalf("runRemoteArgv = (%q, %v)", result.Stdout, err)
	}
	if len(fake.commands) != 1 || len(fake.argvs) != 1 {
		t.Fatalf("fallback commands=%d argv=%d", len(fake.commands), len(fake.argvs))
	}
}

func TestDetectRemoteHomePrefersPOSIX(t *testing.T) {
	fake := &fakeRemoteCommandRunner{results: []sshremote.Result{{Code: 0, Stdout: []byte("Linux\nAIH_POSIX\n/home/deploy\n")}}}
	dialect, home, ok, err := detectRemoteHome(context.Background(), fake)
	if err != nil || !ok || dialect != sshhost.DialectPOSIX || home != "/home/deploy" {
		t.Fatalf("detectRemoteHome = (%q, %q, %v, %v)", dialect, home, ok, err)
	}
	if len(fake.commands) != 1 || fake.commands[0] != posixDetectAndHomeCommand {
		t.Fatalf("commands = %#v", fake.commands)
	}
}

func TestDetectRemoteHomeFallsBackToCmdOnWindows(t *testing.T) {
	fake := &fakeRemoteCommandRunner{results: []sshremote.Result{
		{Code: 9009, Stderr: []byte("uname is not recognized")},
		{Code: 0, Stdout: []byte("AIH_WINDOWS\r\nC:\\Users\\dev\r\n")},
	}}
	dialect, home, ok, err := detectRemoteHome(context.Background(), fake)
	if err != nil || !ok || dialect != sshhost.DialectPowerShell || home != `C:\Users\dev` {
		t.Fatalf("detectRemoteHome = (%q, %q, %v, %v)", dialect, home, ok, err)
	}
	if len(fake.commands) != 2 || fake.commands[0] != posixDetectAndHomeCommand || fake.commands[1] != windowsDetectAndHomeCommand {
		t.Fatalf("commands = %#v", fake.commands)
	}
	if !strings.Contains(windowsDetectAndHomeCommand, `cmd.exe /d /c`) || !strings.Contains(windowsDetectAndHomeCommand, `%USERPROFILE%`) {
		t.Fatalf("Windows fallback is not cmd-compatible: %q", windowsDetectAndHomeCommand)
	}
}

func TestPowerShellArgvScriptQuotesEveryArgument(t *testing.T) {
	script, err := powerShellArgvScript([]string{"git", "commit", "-m", "it's a test", `C:\path with spaces`}, "AIH_TEST_MARKER")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"$aihInvocation = ", "Invoke-Expression $aihInvocation", "-m", "it''''s a test", "C:\\path with spaces"} {
		if !strings.Contains(script, expected) {
			t.Fatalf("script missing %q: %s", expected, script)
		}
	}
	if _, err := powerShellArgvScript(nil, "AIH_TEST_MARKER"); err == nil {
		t.Fatal("empty argv accepted")
	}
	for _, argument := range []string{"-Path", "-ErrorAction", "--help", "-m", `-Path:C:\tmp`} {
		if !isPowerShellParameterToken(argument) {
			t.Errorf("%q should be a PowerShell parameter token", argument)
		}
	}
	for _, argument := range []string{"-1", "-", "-file name", `C:\path`, `-Path=C:\tmp`, "it's a value"} {
		if isPowerShellParameterToken(argument) {
			t.Errorf("%q should remain a quoted positional argument", argument)
		}
	}
	dangerous := "safe'; Write-Output PWNED; '"
	invocation := "& 'Write-Output' " + sshhost.PSQuote(dangerous)
	injectionScript, err := powerShellArgvScript([]string{"Write-Output", dangerous}, "AIH_TEST_MARKER")
	if err != nil || !strings.Contains(injectionScript, "$aihInvocation = "+sshhost.PSQuote(invocation)) {
		t.Fatalf("unsafe PowerShell argument serialization: err=%v script=%s", err, injectionScript)
	}
}

func TestConfigForMapsConnectionFields(t *testing.T) {
	config := configFor(webuisshhostbrowseapi.Conn{
		Host: "example.com", Port: 2222, User: "me",
		AuthType: "key-file", IdentityFile: "~/.ssh/id_ed25519",
	}, "/home/me")
	if config.Host != "example.com" || config.Port != 2222 || config.User != "me" {
		t.Fatalf("config = %+v", config)
	}
	if config.AuthType != sshremote.AuthKeyFile || config.IdentityFile != "~/.ssh/id_ed25519" {
		t.Fatalf("auth = %+v", config)
	}
	if config.HomeDir != "/home/me" {
		t.Fatalf("home = %q", config.HomeDir)
	}
}

func TestRunRejectsTunnelConnectionsBeforeDial(t *testing.T) {
	runner := Runner{}
	_, err := runner.Run(context.Background(), webuisshhostbrowseapi.Conn{
		Host: "example.com", EgressConnectionID: "egress-1",
	}, []string{"sh", "-c", "ls"})
	var failure *webuisshhostbrowseapi.RemoteFailure
	if !errors.As(err, &failure) || failure.Code != "ssh_egress_unresolved" {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigForResolvesJumpChain(t *testing.T) {
	config := configFor(webuisshhostbrowseapi.Conn{
		Host: "target", Port: 2200, User: "target-user", AuthType: "agent",
		EgressConnectionID: "jump-1",
		Jump: &webuisshhostbrowseapi.Conn{
			Host: "jump", Port: 22, User: "jump-user", AuthType: "password", Password: "secret",
		},
	}, "/home/me")
	if config.Jump == nil || config.Jump.Host != "jump" || config.Jump.User != "jump-user" {
		t.Fatalf("jump = %+v", config.Jump)
	}
	if config.Host != "target" || config.Port != 2200 {
		t.Fatalf("target = %+v", config)
	}
}

func TestTranslateKeepsSSHRemoteCode(t *testing.T) {
	failure := translate(&sshremote.Error{Code: "ssh_auth_failed", Message: "认证失败"})
	var remote *webuisshhostbrowseapi.RemoteFailure
	if !errors.As(failure, &remote) || remote.Code != "ssh_auth_failed" || remote.Message != "认证失败" {
		t.Fatalf("failure = %#v", failure)
	}
}

func TestParseDetectAndHome(t *testing.T) {
	dialect, home, ok := parseDetectAndHome("Linux\nAIH_POSIX\n/home/deploy\n")
	if !ok || dialect != "posix" || home != "/home/deploy" {
		t.Fatalf("posix = (%q, %q, %v)", dialect, home, ok)
	}
	dialect, home, ok = parseDetectAndHome("AIH_WINDOWS\r\nC:\\Users\\dev\r\n")
	if !ok || dialect != "powershell" || home != `C:\Users\dev` {
		t.Fatalf("win = (%q, %q, %v)", dialect, home, ok)
	}
}

func TestTranslateIdentityFileErrorPreservesReason(t *testing.T) {
	err := translate(&sshremote.Error{
		Code:    sshremote.CodeKeyInvalid,
		Message: "bad key",
		Err:     &sshhost.IdentityFileError{Code: sshhost.IdentityFileOutsideSSHDir},
	})
	var remote *webuisshhostbrowseapi.RemoteFailure
	if !errors.As(err, &remote) || remote.Code != "invalid_identity_file" || remote.Reason != sshhost.IdentityFileOutsideSSHDir {
		t.Fatalf("remote = %#v", remote)
	}
}
