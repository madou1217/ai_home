// Package guardserve is the user-mode client for `aih-netguard serve`.
//
// The resident guard owns the platform driver and accepts attach/detach over a
// loopback token-authenticated JSON-line protocol. appguard reuses one server
// process per AIH home instead of spawning a guard per instance.
package guardserve

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

// State is the published control endpoint of a resident guard process.
type State struct {
	PID      int    `json:"pid"`
	Endpoint string `json:"endpoint"`
	Token    string `json:"token"`
}

type request struct {
	Token        string `json:"token"`
	Op           string `json:"op"`
	InstanceID   string `json:"instanceId,omitempty"`
	RootPID      int    `json:"rootPid,omitempty"`
	ProxyURL     string `json:"proxyUrl,omitempty"`
	DNS          string `json:"dns,omitempty"`
	PIDs         []int  `json:"pids,omitempty"`
	SiblingImage string `json:"siblingImage,omitempty"`
}

type response struct {
	OK      bool                  `json:"ok"`
	Error   string                `json:"error,omitempty"`
	Status  *netguard.GuardStatus `json:"status,omitempty"`
	Running []string              `json:"running,omitempty"`
}

// StatePath is where a home's resident guard publishes its endpoint.
func StatePath(homeDir string) string {
	return filepath.Join(homeDir, "run", "netguard", "serve.json")
}

// Read loads the published state if present.
func Read(homeDir string) (State, bool) {
	raw, err := os.ReadFile(StatePath(homeDir))
	if err != nil {
		return State{}, false
	}
	var state State
	if json.Unmarshal(raw, &state) != nil || state.PID <= 0 || state.Endpoint == "" || state.Token == "" {
		return State{}, false
	}
	return state, true
}

// Ensure returns a live resident guard, starting one with binary when the
// published endpoint is missing or no longer answers.
func Ensure(ctx context.Context, homeDir, binary string, env []string) (State, error) {
	if state, ok := Read(homeDir); ok {
		if _, err := call(ctx, state, request{Token: state.Token, Op: "status"}); err == nil {
			return state, nil
		}
		_ = os.Remove(StatePath(homeDir))
	}
	path := StatePath(homeDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return State{}, err
	}
	command := exec.Command(binary, "serve", "--listen", "127.0.0.1:0", "--state-file", path)
	command.Env = env
	if err := command.Start(); err != nil {
		return State{}, fmt.Errorf("启动常驻 guard 失败: %w", err)
	}
	pid := command.Process.Pid
	go func() { _ = command.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, ok := Read(homeDir)
		if ok && state.PID == pid {
			if _, err := call(ctx, state, request{Token: state.Token, Op: "status"}); err == nil {
				return state, nil
			}
		}
		select {
		case <-ctx.Done():
			return State{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	_ = command.Process.Kill()
	return State{}, errors.New("常驻 guard 未在 5s 内就绪")
}

// Attach attaches one instance tree to the resident guard.
func Attach(ctx context.Context, state State, instanceID string, rootPID int, proxyURL, dns string, pids []int, siblingImage string) (netguard.GuardStatus, error) {
	result, err := call(ctx, state, request{Token: state.Token, Op: "attach", InstanceID: instanceID, RootPID: rootPID, ProxyURL: proxyURL, DNS: dns, PIDs: pids, SiblingImage: siblingImage})
	if err != nil {
		return netguard.GuardStatus{}, err
	}
	if !result.OK {
		return netguard.GuardStatus{}, errors.New(result.Error)
	}
	if result.Status == nil {
		return netguard.GuardStatus{}, errors.New("attach 未返回状态")
	}
	return *result.Status, nil
}

// Detach removes one instance from the resident guard.
func Detach(ctx context.Context, state State, instanceID string) error {
	result, err := call(ctx, state, request{Token: state.Token, Op: "detach", InstanceID: instanceID})
	if err != nil {
		return err
	}
	if !result.OK {
		return errors.New(result.Error)
	}
	return nil
}

// Running lists attached instance ids.
func Running(ctx context.Context, state State) ([]string, error) {
	result, err := call(ctx, state, request{Token: state.Token, Op: "status"})
	if err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, errors.New(result.Error)
	}
	return result.Running, nil
}

// Shutdown stops the resident guard.
func Shutdown(ctx context.Context, state State) error {
	_, err := call(ctx, state, request{Token: state.Token, Op: "shutdown"})
	return err
}

func call(ctx context.Context, state State, payload request) (response, error) {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", state.Endpoint)
	if err != nil {
		return response{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	encoded, err := json.Marshal(payload)
	if err != nil {
		return response{}, err
	}
	if _, err := conn.Write(append(encoded, '\n')); err != nil {
		return response{}, err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return response{}, err
	}
	var result response
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &result); err != nil {
		return response{}, err
	}
	return result, nil
}
