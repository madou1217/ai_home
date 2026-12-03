package sshremote

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseWSLDistribution(t *testing.T) {
	t.Parallel()
	cases := []struct {
		host string
		want string
		ok   bool
	}{
		{host: "wsl://Debian", want: "Debian", ok: true},
		{host: "WSL://Ubuntu-24.04", want: "Ubuntu-24.04", ok: true},
		{host: "example.com", ok: false},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.host, func(t *testing.T) {
			t.Parallel()
			got, ok, err := parseWSLDistribution(testCase.host)
			if err != nil || ok != testCase.ok || got != testCase.want {
				t.Fatalf("parseWSLDistribution(%q) = (%q, %v, %v)", testCase.host, got, ok, err)
			}
		})
	}
	for _, host := range []string{"wsl://", "wsl://  ", "wsl://Debian\nUbuntu"} {
		if _, _, err := parseWSLDistribution(host); ErrorCode(err) != CodeInvalidConfig {
			t.Fatalf("parseWSLDistribution(%q) error = %v", host, err)
		}
	}
}

func TestWSLConfigRequiresWindowsJump(t *testing.T) {
	t.Parallel()
	config := Config{Host: "wsl://Debian", Port: 22, User: "model", AuthType: AuthAgent}
	if err := config.Validate(); ErrorCode(err) != CodeInvalidConfig {
		t.Fatalf("WSL without jump Validate() = %v", err)
	}
	config.Jump = &Config{Host: "windows.example", Port: 22009, User: "madou", AuthType: AuthAgent}
	if err := config.Validate(); err != nil {
		t.Fatalf("WSL with Windows jump Validate() = %v", err)
	}
	if got, want := config.address(), "[wsl://Debian]:22"; got != want {
		t.Fatalf("logical address = %q, want %q", got, want)
	}
}

func TestWSLAddressScriptQuotesDistribution(t *testing.T) {
	t.Parallel()
	script := wslAddressScript("Debian's Test")
	for _, expected := range []string{"$aihDistribution = 'Debian''s Test'", "wsl.exe -d $aihDistribution", "hostname -I"} {
		if !strings.Contains(script, expected) {
			t.Fatalf("WSL resolver script missing %q: %s", expected, script)
		}
	}
}

func TestResolveWSLAddressPrefersIPv4(t *testing.T) {
	t.Parallel()
	called := false
	address, err := resolveWSLAddress(context.Background(), func(_ context.Context, command string, limit int) (Result, error) {
		called = true
		if !strings.Contains(command, "-EncodedCommand") || limit != 4096 {
			t.Fatalf("resolver command=%q limit=%d", command, limit)
		}
		return Result{Code: 0, Stdout: []byte("fd12::1234 127.0.0.1 172.20.212.124\r\n")}, nil
	}, "Debian", 22)
	if err != nil || address != "172.20.212.124:22" || !called {
		t.Fatalf("resolveWSLAddress = (%q, %v), called=%v", address, err, called)
	}
}

func TestResolveWSLAddressSupportsIPv6Only(t *testing.T) {
	t.Parallel()
	address, err := resolveWSLAddress(context.Background(), func(context.Context, string, int) (Result, error) {
		return Result{Code: 0, Stdout: []byte("::1 fd12::1234\n")}, nil
	}, "Ubuntu-24.04", 22022)
	if err != nil || address != "[fd12::1234]:22022" {
		t.Fatalf("resolveWSLAddress = (%q, %v)", address, err)
	}
}

func TestResolveWSLAddressRejectsMissingAddress(t *testing.T) {
	t.Parallel()
	_, err := resolveWSLAddress(context.Background(), func(context.Context, string, int) (Result, error) {
		return Result{Code: 0, Stdout: []byte("127.0.0.1 ::1\n")}, nil
	}, "Debian", 22)
	if ErrorCode(err) != CodeDialFailed {
		t.Fatalf("error = %v, want %s", err, CodeDialFailed)
	}
}

func TestResolveWSLAddressPreservesJumpFailure(t *testing.T) {
	t.Parallel()
	cause := errors.New("Windows jump disconnected")
	_, err := resolveWSLAddress(context.Background(), func(context.Context, string, int) (Result, error) {
		return Result{}, cause
	}, "Debian", 22)
	if ErrorCode(err) != CodeDialFailed || !errors.Is(err, cause) {
		t.Fatalf("error = %v, code=%s", err, ErrorCode(err))
	}
}

func TestResolveWSLAddressReportsDistroFailure(t *testing.T) {
	t.Parallel()
	_, err := resolveWSLAddress(context.Background(), func(context.Context, string, int) (Result, error) {
		return Result{Code: 0xFFFFFFFF, Stderr: []byte("The distribution was not found")}, nil
	}, "MissingDistro", 22)
	if ErrorCode(err) != CodeDialFailed || !strings.Contains(err.Error(), "MissingDistro") {
		t.Fatalf("error = %v, code=%s", err, ErrorCode(err))
	}
}
