package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

// serveRequest is one control-protocol line. Every request except the initial
// capability probe must carry the token written to --token-file.
type serveRequest struct {
	Token        string `json:"token"`
	Op           string `json:"op"`
	InstanceID   string `json:"instanceId,omitempty"`
	RootPID      int    `json:"rootPid,omitempty"`
	ProxyURL     string `json:"proxyUrl,omitempty"`
	DNS          string `json:"dns,omitempty"`
	PIDs         []int  `json:"pids,omitempty"`
	SiblingImage string `json:"siblingImage,omitempty"`
}

type serveResponse struct {
	OK      bool                  `json:"ok"`
	Error   string                `json:"error,omitempty"`
	Status  *netguard.GuardStatus `json:"status,omitempty"`
	Running []string              `json:"running,omitempty"`
	Token   string                `json:"token,omitempty"`
}

type serveInstance struct {
	guard netguard.Guard
}

// runServe hosts multiple strict guards in one privileged process so every
// instance shares the platform driver/cgroup owner instead of spawning a
// short-lived aih-netguard per app.
func runServe(arguments []string) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	listen := flags.String("listen", "127.0.0.1:0", "loopback control address")
	tokenFile := flags.String("token-file", "", "file to write the control token")
	stateFile := flags.String("state-file", "", "file to publish pid/endpoint/token")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	// A resident guard exists to take over traffic transparently; per-launch
	// CLI runs stay blocking unless AIH_NETGUARD_TRANSPARENT is set.
	_ = os.Setenv("AIH_NETGUARD_TRANSPARENT", "1")
	address := strings.TrimSpace(*listen)
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve: 无效的 --listen:", err)
		return 2
	}
	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		fmt.Fprintln(os.Stderr, "serve: 只允许 loopback --listen")
		return 2
	}
	token, err := newServeToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	if path := strings.TrimSpace(*tokenFile); path != "" {
		if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "serve: 写入 token 失败:", err)
			return 1
		}
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	defer listener.Close()
	fmt.Printf("netguard serve listening on %s\n", listener.Addr())
	if path := strings.TrimSpace(*stateFile); path != "" {
		state := struct {
			PID      int    `json:"pid"`
			Endpoint string `json:"endpoint"`
			Token    string `json:"token"`
		}{PID: os.Getpid(), Endpoint: listener.Addr().String(), Token: token}
		encoded, _ := json.Marshal(state)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
			_ = os.WriteFile(path, encoded, 0o600)
			defer os.Remove(path)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var (
		mu        sync.Mutex
		instances = map[string]*serveInstance{}
	)
	shutdown := func() {
		mu.Lock()
		defer mu.Unlock()
		for id, instance := range instances {
			_ = instance.guard.Stop(context.Background())
			delete(instances, id)
		}
	}
	defer shutdown()

	for {
		conn, err := listener.Accept()
		if err != nil {
			return 0
		}
		go handleServeConn(ctx, conn, token, &mu, instances, shutdown)
	}
}

func handleServeConn(ctx context.Context, conn net.Conn, token string, mu *sync.Mutex, instances map[string]*serveInstance, shutdown func()) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	encoder := json.NewEncoder(conn)
	for scanner.Scan() {
		var request serveRequest
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			_ = encoder.Encode(serveResponse{Error: "invalid_json"})
			continue
		}
		if request.Token != token {
			_ = encoder.Encode(serveResponse{Error: "unauthorized"})
			continue
		}
		response := serveResponse{OK: true}
		switch strings.ToLower(strings.TrimSpace(request.Op)) {
		case "status":
			mu.Lock()
			for id := range instances {
				response.Running = append(response.Running, id)
			}
			mu.Unlock()
		case "attach":
			instanceID := strings.TrimSpace(request.InstanceID)
			if instanceID == "" || request.RootPID <= 0 || strings.TrimSpace(request.ProxyURL) == "" {
				response = serveResponse{Error: "invalid_attach"}
				break
			}
			mu.Lock()
			_, exists := instances[instanceID]
			mu.Unlock()
			if exists {
				response = serveResponse{Error: "already_attached"}
				break
			}
			dns := netguard.DNSMode(strings.TrimSpace(request.DNS))
			switch dns {
			case netguard.DNSProxy, netguard.DNSBridge, netguard.DNSLocal:
			case "":
				dns = netguard.DNSProxy
			default:
				response = serveResponse{Error: "invalid_dns"}
				break
			}
			guard, err := netguard.New(netguard.Options{
				InstanceID: instanceID,
				Policy: netguard.Policy{
					Mode:  netguard.ModeStrict,
					Proxy: netguard.ProxySpec{Kind: netguard.ProxyURL, URL: strings.TrimSpace(request.ProxyURL)},
					DNS:   dns,
				},
				ProxyURL:     strings.TrimSpace(request.ProxyURL),
				SiblingImage: strings.TrimSpace(request.SiblingImage),
			})
			if err != nil {
				response = serveResponse{Error: err.Error()}
				break
			}
			if err := guard.Start(ctx); err != nil {
				response = serveResponse{Error: err.Error()}
				break
			}
			if err := guard.SetProcessTree(ctx, request.RootPID, request.PIDs); err != nil {
				_ = guard.Stop(context.Background())
				response = serveResponse{Error: err.Error()}
				break
			}
			mu.Lock()
			instances[instanceID] = &serveInstance{guard: guard}
			mu.Unlock()
			status := guard.Status()
			response.Status = &status
		case "detach":
			instanceID := strings.TrimSpace(request.InstanceID)
			mu.Lock()
			instance, exists := instances[instanceID]
			if exists {
				delete(instances, instanceID)
			}
			mu.Unlock()
			if !exists {
				response = serveResponse{Error: "not_found"}
				break
			}
			if err := instance.guard.Stop(context.Background()); err != nil {
				response = serveResponse{Error: err.Error()}
			}
		case "shutdown":
			_ = encoder.Encode(serveResponse{OK: true})
			shutdown()
			return
		default:
			response = serveResponse{Error: "unknown_op"}
		}
		_ = encoder.Encode(response)
	}
}

func newServeToken() (string, error) {
	buffer := make([]byte, 24)
	if _, err := rand.Read(buffer); err != nil {
		return "", errors.New("生成控制 token 失败: " + err.Error())
	}
	return hex.EncodeToString(buffer), nil
}
