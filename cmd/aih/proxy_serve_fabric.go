package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/proxyingress"
	"github.com/madou1217/ai_home/internal/runtime/proxytransport"
)

// runProxyServeFabric borrows a proxy lease over Network Fabric's mTLS
// proxy-borrow service without requiring a remote Management Key or shell.
func runProxyServeFabric(ctx context.Context, options proxyServeOptions, runtime commandRuntime) (retErr error) {
	// This runs last, after every lease/ingress/manager/store close defer.
	defer func() { retErr = markManagedOwnerFailure(retErr) }()
	target := n.NodeID(options.fabric)
	if !n.ValidNodeID(target) {
		return n.ErrIdentity
	}
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	store, err := openNetworkStore(ctx, filepath.Join(home, "network-fabric"), runtime)
	if err != nil {
		return fmt.Errorf("无法打开 Network Fabric 身份存储: %w", err)
	}
	manager, err := nf.New(ctx, store)
	if err != nil {
		return errors.Join(err, store.AbortOpen())
	}
	if err = store.ActivateRuntimeWitness(ctx); err != nil {
		return errors.Join(err, manager.Close(), store.AbortOpen())
	}
	defer func() {
		if e := manager.Close(); e != nil {
			retErr = errors.Join(retErr, e)
			return
		}
		retErr = errors.Join(retErr, store.Close())
	}()

	registry, err := nf.OpenRegistry(ctx, manager.NodeID(), store)
	if err != nil {
		return fmt.Errorf("无法加载 Network Fabric 路径注册表: %w", err)
	}
	adapters := map[string]nf.Transport{
		"tcp":  nt.TCP{},
		"quic": nf.QUICTransport{Manager: manager},
	}
	if rawCoord, ok := runtime.lookupEnv("AIH_NETWORK_FABRIC_RELAY_COORDINATOR"); ok {
		coord := n.NodeID(strings.TrimSpace(rawCoord))
		if n.ValidNodeID(coord) {
			adapters["relay"] = nf.RelayTransport{Manager: manager, Coordinator: coord}
		}
	}
	dialer, err := nf.NewDialer(manager, registry, adapters)
	if err != nil {
		return err
	}
	serviceDialer, err := nf.NewServiceDialer(manager, registry, dialer, nf.NewPathScorer())
	if err != nil {
		return err
	}

	policy := nf.DefaultRoutePolicy(options.allowRelay)
	if options.fabricPath != "" {
		for _, part := range strings.Split(options.fabricPath, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				policy.PreferredPathIDs = append(policy.PreferredPathIDs, n.PathID(trimmed))
			}
		}
	}

	connector, err := proxytransport.NewFabricProxyConnector(serviceDialer, target, policy)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, connector.Close()) }()

	lease, err := connector.Lease(ctx, options.selector)
	if err != nil {
		return fmt.Errorf("Fabric 节点借用代理失败: %w", err)
	}
	defer func() {
		if releaseErr := connector.Release(lease.ID); releaseErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("Fabric 代理租约释放未确认: %w", releaseErr))
		}
	}()

	listenAddress := func(port int) string {
		if port <= 0 {
			return ""
		}
		return fmt.Sprintf("127.0.0.1:%d", port)
	}
	startIngress := func(httpListen, socksListen string) (*proxyingress.Ingress, error) {
		return proxyingress.Start(ctx, proxyingress.Config{
			Credentials:        proxyingress.Credentials{Username: lease.Username, Password: lease.Password},
			HTTP:               true,
			SOCKS5:             !options.noSocks,
			AllowAnonymous:     options.anonymous,
			HTTPListenAddress:  httpListen,
			SOCKSListenAddress: socksListen,
			Dial: func(dialCtx context.Context) (io.ReadWriteCloser, error) {
				return connector.Connect(dialCtx, lease.ID)
			},
		})
	}
	ingress, ingressErr := startIngress(listenAddress(options.httpPort), listenAddress(options.socksPort))
	if ingressErr != nil {
		if options.httpPortSet || options.socksPortSet {
			return fmt.Errorf("代理入口端口不可用（请换端口或停止占用进程）: %w", ingressErr)
		}
		ingress, ingressErr = startIngress("", "")
	}
	if ingressErr != nil {
		return fmt.Errorf("无法建立本机代理入口: %w", ingressErr)
	}
	defer func() { _ = ingress.Close() }()

	stream := connector.LastStream()
	pathMode := string(n.Unknown)
	pathEvidence := map[string]string{"transport": "fabric"}
	if stream != nil {
		pathMode = string(stream.Mode)
		pathEvidence["mode"] = string(stream.Mode)
		pathEvidence["confidence"] = "observed"
		pathEvidence["source"] = stream.EvidenceSource
		pathEvidence["path"] = string(stream.PathID)
		pathEvidence["transport"] = stream.Transport
	}

	name := strings.TrimSpace(lease.Name)
	if name == "" {
		name = "Fabric 对等出口"
	}
	httpURL := ingress.HTTPURL()
	socksURL := ingress.SOCKS5URL()

	if options.json {
		encoded, marshalErr := json.MarshalIndent(map[string]any{
			"ok":             true,
			"httpUrl":        httpURL,
			"socks5Url":      socksURL,
			"name":           name,
			"selector":       options.selector,
			"transport":      "fabric",
			"fabric":         string(target),
			"pathMode":       pathMode,
			"pathConfidence": "observed",
			"pathEvidence":   pathEvidence,
		}, "", "  ")
		if marshalErr != nil {
			return marshalErr
		}
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
	} else {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] Fabric 节点：%s\n", target)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] Fabric 路径：%s（%s）\n", pathMode, pathEvidence["source"])
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] HTTP 代理入口：%s\n", httpURL)
		if socksURL != "" {
			_, _ = fmt.Fprintf(runtime.stdout, "[aih] SOCKS5 代理入口：%s\n", socksURL)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 出口：%s\n", name)
		allProxy := httpURL
		if socksURL != "" {
			allProxy = socksURL
		}
		_, _ = fmt.Fprintf(runtime.stdout, "export HTTP_PROXY='%s' HTTPS_PROXY='%s' ALL_PROXY='%s'\n", httpURL, httpURL, allProxy)
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] 按 Ctrl+C 结束并释放 Fabric 租约。")
	}

	renewInterval := options.renewInterval
	if renewInterval <= 0 {
		<-ctx.Done()
		return nil
	}
	ticker := time.NewTicker(renewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			renewCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			renewErr := connector.Renew(renewCtx, lease.ID)
			cancel()
			if renewErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("Fabric 代理租约续期失败: %w", renewErr)
			}
		}
	}
}
