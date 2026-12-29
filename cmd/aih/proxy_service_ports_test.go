package main

import "testing"

func TestBuildProxyServiceArgsForwardsPorts(t *testing.T) {
	t.Run("explicit-ports-roundtrip", func(t *testing.T) {
		opts, err := parseProxyServeOptions([]string{
			"--selector", "us",
			"--http-port", "16152",
			"--socks-port", "16153",
			"--server", "http://127.0.0.1:9527",
		})
		if err != nil {
			t.Fatal(err)
		}
		args := buildProxyServiceArgs(opts, "/tmp/management.key")
		reparsed, err := parseProxyServeOptions(args[2:])
		if err != nil {
			t.Fatalf("generated proxy serve args failed to parse: %v (args=%v)", err, args)
		}
		if reparsed.httpPort != 16152 || reparsed.socksPort != 16153 {
			t.Fatalf("ports lost in service args: http=%d socks=%d args=%v", reparsed.httpPort, reparsed.socksPort, args)
		}
		if reparsed.selector != "us" || reparsed.server != "http://127.0.0.1:9527" || reparsed.managementKeyFile != "/tmp/management.key" || !reparsed.exitWithParent {
			t.Fatalf("unexpected core fields: %+v", reparsed)
		}
	})

	t.Run("no-socks-does-not-start-socks", func(t *testing.T) {
		opts, err := parseProxyServeOptions([]string{"--no-socks", "--http-port", "16152"})
		if err != nil {
			t.Fatal(err)
		}
		args := buildProxyServiceArgs(opts, "/tmp/management.key")
		reparsed, err := parseProxyServeOptions(args[2:])
		if err != nil {
			t.Fatal(err)
		}
		if !reparsed.noSocks || reparsed.httpPort != 16152 {
			t.Fatalf("unexpected reparsed options: %+v args=%v", reparsed, args)
		}
		for _, a := range args {
			if a == "--socks-port" {
				t.Fatalf("--no-socks service should not pin socks-port: args=%v", args)
			}
		}
	})
}
