//go:build !darwin && !linux

package sshbridge

import (
	"context"
	"net"
)

func listenPaneEndpoint(string) (net.Listener, error)            { return nil, ErrPaneUnavailable }
func dialPaneEndpoint(context.Context, string) (net.Conn, error) { return nil, ErrPaneUnavailable }
