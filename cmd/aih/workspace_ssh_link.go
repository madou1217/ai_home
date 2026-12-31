package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	connectorapi "github.com/madou1217/ai_home/internal/adapters/workspaceconnectorapi"
	"github.com/madou1217/ai_home/internal/runtime/workspacelink"
)

func workspaceLinkConfig(profile map[string]any) connectorapi.Config {
	return connectorapi.Config{BaseURL: textValueFromMap(profile, "endpoint"), ManagementKey: textValueFromMap(profile, "managementKey")}
}

func workspaceLinkVerify(config connectorapi.Config) workspacelink.VerifyHub {
	return func(ctx context.Context, hc *http.Client, workspace, connector string) (string, error) {
		client, err := connectorapi.New(hc, config)
		if err != nil {
			return "", err
		}
		inventory, err := client.List(ctx)
		if err != nil {
			return "", err
		}
		if !inventory.OK || inventory.ServerID == "" {
			return "", errors.New("workspace inventory did not identify the selected Hub")
		}
		if workspace != "" || connector != "" {
			for _, w := range inventory.Workspaces {
				if workspace != "" && connector != "" && w.ID == workspace && w.ConnectorID == connector && !w.Revoked() {
					return inventory.ServerID, nil
				}
			}
			return "", errors.New("saved Workspace Connector is absent or revoked at this Hub")
		}
		return inventory.ServerID, nil
	}
}

func runWorkspaceSSHLink(ctx context.Context, args []string, runtime commandRuntime) error {
	flags := flag.NewFlagSet("aih workspace ssh-link", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(runtime.stderr)
	connection := flags.String("connection", "", "registered SSH connection ID on the Hub host")
	server := flags.String("server", "", "local Hub server profile")
	socket := flags.String("socket", "", "owner-private path printed by workspace connect --ssh-link")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *connection == "" || *server == "" || !workspacelink.ControlPath(*socket) {
		return errors.New("usage: aih workspace ssh-link --connection ID --server PROFILE --socket PRIVATE_CONTROL_SOCKET")
	}
	_, profile, _, err := newWorkspaceClient(ctx, runtime, *server)
	if err != nil {
		return err
	}
	config := workspaceLinkConfig(profile)
	address, err := workspacelink.LoopbackAddress(config.BaseURL)
	if err != nil {
		return err
	}
	resolver, err := loadSSHResolver(ctx, runtime)
	if err != nil {
		return err
	}
	sshConfig, err := resolver.Config(*connection)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	hub := workspacelink.Hub{Address: address, ManagementKey: config.ManagementKey, Socket: *socket, Verify: workspaceLinkVerify(config),
		Open: func(ctx context.Context, port int) (workspacelink.Reverse, error) {
			return sshremote.OpenReverseTunnel(ctx, sshConfig, 0, port)
		},
		Log: func(s string) { _, _ = fmt.Fprintln(runtime.stderr, "[aih] workspace SSH link", s) }}
	err = hub.Run(ctx)
	if ctx.Err() != nil {
		return cliExitCode{code: 130}
	}
	return err
}
