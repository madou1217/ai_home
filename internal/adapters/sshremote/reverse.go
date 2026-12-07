package sshremote

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ReverseTunnelStats 是反向隧道的运行计数；只用于状态面，不参与调度。
type ReverseTunnelStats struct {
	Connections int64 `json:"connections"`
	Failed      int64 `json:"failed"`
	Rebounds    int64 `json:"rebounds"`
}

// ReverseTunnel 在远端回环上申请一个监听端口，把进来的 TCP 连接转发到本机目标端口。
//
// 远端只监听 127.0.0.1，不开公网端口；隧道本身不授予权限，远端仍需通过本机 sshd 认证。
type ReverseTunnel struct {
	client     *Client
	listener   net.Listener
	remotePort int
	localPort  int

	mutex    sync.Mutex
	closed   bool
	stats    ReverseTunnelStats
	active   map[net.Conn]struct{}
	done     chan struct{}
	doneOnce sync.Once
}

// OpenReverseTunnel 建立独立 SSH 连接并申请远端监听。
func OpenReverseTunnel(ctx context.Context, config Config, remotePort int, localPort int) (*ReverseTunnel, error) {
	if remotePort != 0 && (remotePort < 1024 || remotePort > 65535) {
		return nil, newError(CodeInvalidConfig, "反向隧道远端端口必须为 0（自动分配）或在 1024-65535", nil)
	}
	if localPort < 1 || localPort > 65535 {
		return nil, newError(CodeInvalidConfig, "反向隧道本机端口必须在 1-65535", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client, err := Dial(ctx, config, 0)
	if err != nil {
		return nil, err
	}
	banner := string(client.client.ServerVersion())
	// Windows OpenSSH has been observed acknowledging a fixed loopback port
	// already owned by an independent SSH session. SSH success is not an
	// exclusive-bind proof. Do not try a probe-then-bind, a local lock, or
	// silently switch a requested fixed endpoint to a different port.
	// The final authenticated target banner, not the client OS or jump host,
	// selects this compatibility policy. It is not general OS attestation.
	if remotePort != 0 && windowsOpenSSH(banner) {
		_ = client.Close()
		return nil, newError(CodeReverseFixedPortUnsupported, "Windows OpenSSH 不保证固定反向端口独占，请在连接设置中显式启用自动分配模式（remotePort=0）后重连", nil)
	}
	if remotePort == 0 && !supportsAtomicReversePort(banner) {
		_ = client.Close()
		return nil, newError("tunnel_forward_refused", "远端 OpenSSH 版本不支持安全自动分配反向隧道端口", nil)
	}
	// tcpip-forward 没有 context 参数；取消时关闭本隧道的独立 SSH 连接。
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	listener, err := client.client.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", remotePort))
	if err != nil && ctx.Err() == nil {
		// Support IPv6-only loopback remotes ([::1]) alongside 127.0.0.1.
		listener, err = client.client.Listen("tcp", fmt.Sprintf("[::1]:%d", remotePort))
	}
	if err != nil {
		_ = client.Close()
		return nil, newError("tunnel_forward_refused", "远端拒绝反向转发（端口被占用或不允许 AllowTcpForwarding）", err)
	}
	if !stop() || ctx.Err() != nil {
		_ = client.Close()
		return nil, ctx.Err()
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !address.IP.IsLoopback() || address.Port < 1 || address.Port > 65535 || (remotePort != 0 && address.Port != remotePort) {
		_ = client.Close()
		return nil, newError("tunnel_forward_refused", "远端未返回有效的反向隧道端口", nil)
	}
	tunnel := &ReverseTunnel{
		client:     client,
		listener:   listener,
		remotePort: address.Port,
		localPort:  localPort,
		active:     make(map[net.Conn]struct{}),
		done:       make(chan struct{}),
	}
	go tunnel.acceptLoop(listener)
	go func() {
		_ = client.client.Wait()
		tunnel.markDone()
	}()
	return tunnel, nil
}

// Recognize Microsoft's banner even when its version is malformed.
func windowsOpenSSH(banner string) bool {
	return strings.Contains(strings.ToLower(banner), "openssh_for_windows")
}

// supportsAtomicReversePort keeps the pre-6.0 OpenSSH guard, including
// Microsoft's OpenSSH_for_Windows_<major>.<minor> banner. Do not treat an
// unparseable OpenSSH version as a modern implementation. The actual Listen
// call remains the protocol-level admission (no guessed port fallback).
func supportsAtomicReversePort(banner string) bool {
	_, version, openSSH := strings.Cut(banner, "OpenSSH_")
	if !openSSH {
		return true // other SSH implementations must return the allocated port
	}
	version = strings.TrimPrefix(version, "for_Windows_")
	major, rest, ok := strings.Cut(version, ".")
	if !ok || len(major) == 0 || len(rest) == 0 || rest[0] < '0' || rest[0] > '9' {
		return false
	}
	for _, c := range major {
		if c < '0' || c > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(major)
	return err == nil && n >= 6
}

func (tunnel *ReverseTunnel) acceptLoop(listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			tunnel.mutex.Lock()
			current := tunnel.listener
			closed := tunnel.closed
			tunnel.mutex.Unlock()
			if !closed && current == listener {
				tunnel.markDone()
			}
			return
		}
		go tunnel.forward(connection)
	}
}

func (tunnel *ReverseTunnel) forward(remote net.Conn) {
	portStr := strconv.Itoa(tunnel.localPort)
	local, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", portStr), 10*time.Second)
	if err != nil {
		local, err = net.DialTimeout("tcp", net.JoinHostPort("::1", portStr), 10*time.Second)
	}
	if err != nil {
		tunnel.mutex.Lock()
		tunnel.stats.Failed++
		tunnel.mutex.Unlock()
		_ = remote.Close()
		return
	}
	tunnel.mutex.Lock()
	if tunnel.closed {
		tunnel.mutex.Unlock()
		_ = remote.Close()
		_ = local.Close()
		return
	}
	tunnel.stats.Connections++
	tunnel.active[remote] = struct{}{}
	tunnel.active[local] = struct{}{}
	tunnel.mutex.Unlock()
	defer func() {
		_ = remote.Close()
		_ = local.Close()
		tunnel.mutex.Lock()
		delete(tunnel.active, remote)
		delete(tunnel.active, local)
		tunnel.mutex.Unlock()
	}()
	finished := make(chan struct{}, 1)
	go func() {
		pipeAndClose(remote, local)
		finished <- struct{}{}
	}()
	pipeAndClose(local, remote)
	<-finished
}

func pipeAndClose(destination net.Conn, source net.Conn) {
	_, err := io.Copy(destination, source)
	if closer, ok := destination.(interface{ CloseWrite() error }); ok && err == nil {
		_ = closer.CloseWrite()
	} else {
		_ = destination.Close()
		_ = source.Close()
	}
}

// BoundRemotePort 返回 sshd 原子分配的端口（不是配置中的 0）。
func (tunnel *ReverseTunnel) BoundRemotePort() int {
	if tunnel == nil {
		return 0
	}
	return tunnel.remotePort
}

// BoundRemoteAddress reports the loopback family and port confirmed by sshd.
func (tunnel *ReverseTunnel) BoundRemoteAddress() string {
	return tunnel.listener.Addr().String()
}

// DialStreamLocal opens an OpenSSH direct-streamlocal channel on this exact
// authenticated connection. The caller supplies the workspace's private socket.
func (tunnel *ReverseTunnel) DialStreamLocal(ctx context.Context, socket string) (net.Conn, error) {
	return tunnel.client.DialTCP(ctx, "unix", socket)
}

// Probe 只检查这条 SSH 连接是否仍可响应，绝不重新绑定或占用其它监听。
// 不支持 keepalive 的服务端可以回复 false；收到回复本身就证明连接存活。
func (tunnel *ReverseTunnel) Probe(ctx context.Context) error {
	if tunnel == nil {
		return newError(CodeDialFailed, "反向隧道未建立", nil)
	}
	select {
	case <-tunnel.Done():
		return newError("tunnel_closed", "反向隧道已关闭", nil)
	default:
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, _, err := tunnel.client.client.SendRequest("keepalive@openssh.com", true, nil)
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			_ = tunnel.Close()
			return newError("tunnel_probe_failed", "反向隧道探活失败", err)
		}
		return nil
	case <-ctx.Done():
		_ = tunnel.Close()
		return newError("tunnel_probe_failed", "反向隧道探活超时或取消", ctx.Err())
	}
}

// Done 在 SSH 连接断开/监听失败时关闭，供监督者退避重建。
func (tunnel *ReverseTunnel) Done() <-chan struct{} {
	if tunnel == nil {
		channel := make(chan struct{})
		close(channel)
		return channel
	}
	return tunnel.done
}

// Stats 返回当前计数快照。
func (tunnel *ReverseTunnel) Stats() ReverseTunnelStats {
	if tunnel == nil {
		return ReverseTunnelStats{}
	}
	tunnel.mutex.Lock()
	defer tunnel.mutex.Unlock()
	return tunnel.stats
}

// Close 关闭远端监听、SSH 连接与所有转发中的连接。
func (tunnel *ReverseTunnel) Close() error {
	if tunnel == nil {
		return nil
	}
	tunnel.mutex.Lock()
	if tunnel.closed {
		tunnel.mutex.Unlock()
		return nil
	}
	tunnel.closed = true
	listener := tunnel.listener
	active := make([]net.Conn, 0, len(tunnel.active))
	for connection := range tunnel.active {
		active = append(active, connection)
	}
	tunnel.active = nil
	tunnel.mutex.Unlock()
	if tunnel.client != nil {
		_ = tunnel.client.Close()
	}
	if listener != nil {
		_ = listener.Close()
	}
	for _, connection := range active {
		_ = connection.Close()
	}
	tunnel.markDone()
	return nil
}

func (tunnel *ReverseTunnel) markDone() {
	tunnel.doneOnce.Do(func() { close(tunnel.done) })
}
