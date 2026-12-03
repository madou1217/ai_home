package sshtrust

import (
	"net"
	"testing"
)

func TestSSHHostIdentityKeepsWSLLogicalNameAcrossNATAddressChanges(t *testing.T) {
	t.Parallel()
	firstHost, firstPort, err := sshHostIdentity("[wsl://Debian]:22", &net.TCPAddr{IP: net.ParseIP("172.20.212.124"), Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	secondHost, secondPort, err := sshHostIdentity("[wsl://Debian]:22", &net.TCPAddr{IP: net.ParseIP("172.24.88.9"), Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	if firstHost != "wsl://Debian" || secondHost != firstHost || firstPort != 22 || secondPort != firstPort {
		t.Fatalf("WSL host identities = (%q, %d), (%q, %d)", firstHost, firstPort, secondHost, secondPort)
	}
}

func TestSSHHostIdentitySupportsIPv6(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		hostname string
		remote   net.Addr
		wantHost string
		wantPort int
	}{
		{
			name:     "bracketed host and explicit port",
			hostname: "[2001:db8::1]:22009",
			wantHost: "2001:db8::1",
			wantPort: 22009,
		},
		{
			name:     "unbracketed host uses remote port",
			hostname: "2001:db8::2",
			remote:   &net.TCPAddr{IP: net.ParseIP("2001:db8::2"), Port: 22008},
			wantHost: "2001:db8::2",
			wantPort: 22008,
		},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			host, port, err := sshHostIdentity(testCase.hostname, testCase.remote)
			if err != nil {
				t.Fatal(err)
			}
			if host != testCase.wantHost || port != testCase.wantPort {
				t.Fatalf("sshHostIdentity() = (%q, %d), want (%q, %d)", host, port, testCase.wantHost, testCase.wantPort)
			}
		})
	}
}
