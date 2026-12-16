package netguard

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// DNSBridge is a local DNS-over-HTTPS forwarder. It is the building block for
// the "doh_bridge" DNS mode: the instance sends plain DNS to a loopback port,
// the bridge forwards the raw query to a DoH endpoint through the instance's
// proxy, and the answer never leaves through a local resolver.
type DoHBridge struct {
	listener  net.PacketConn
	tcp       net.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	client    *http.Client
	endpoint  string
	closeOnce sync.Once
}

// NewDoHBridge starts loopback UDP and TCP listeners on the same port.
//
// proxyURL is the instance proxy (HTTP CONNECT); dohURL must be an https URL.
func NewDoHBridge(proxyURL, dohURL string) (*DoHBridge, error) {
	return NewDoHBridgeOn(proxyURL, dohURL, "127.0.0.1:0")
}

// NewDoHBridgeOn serves only a literal loopback address; it never changes the system resolver.
func NewDoHBridgeOn(proxyURL, dohURL, listenAddr string) (*DoHBridge, error) {
	proxy, err := url.Parse(proxyURL)
	if err != nil || proxy.Host == "" {
		return nil, errors.New("DNS 桥需要有效的代理 URL")
	}
	endpoint, err := url.Parse(dohURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" {
		return nil, errors.New("DNS 桥需要有效的 HTTPS DoH 地址")
	}
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("DNS 桥只能监听回环地址")
	}
	listener, err := net.ListenPacket("udp", listenAddr)
	if err != nil {
		return nil, err
	}
	tcp, err := net.Listen("tcp", listener.LocalAddr().String())
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	bridge := &DoHBridge{
		listener: listener, tcp: tcp, ctx: ctx, cancel: cancel,
		client:   &http.Client{Transport: transport, Timeout: 10 * time.Second},
		endpoint: endpoint.String(),
	}
	go bridge.serve()
	go bridge.serveTCP()
	return bridge, nil
}

// Addr returns the loopback address applications should use as their resolver.
func (bridge *DoHBridge) Addr() string {
	return bridge.listener.LocalAddr().String()
}

func (bridge *DoHBridge) serve() {
	buffer := make([]byte, 65535)
	for {
		count, peer, err := bridge.listener.ReadFrom(buffer)
		if err != nil {
			return
		}
		query := append([]byte(nil), buffer[:count]...)
		go func() {
			answer, err := bridge.exchange(query)
			if err != nil {
				return
			}
			_, _ = bridge.listener.WriteTo(answer, peer)
		}()
	}
}

// TCP DNS uses a two-byte length prefix, unlike both UDP and DoH.
func (bridge *DoHBridge) serveTCP() {
	for {
		conn, err := bridge.tcp.Accept()
		if err != nil {
			return
		}
		go bridge.handleTCP(conn)
	}
}

func (bridge *DoHBridge) handleTCP(conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(bridge.ctx, func() { _ = conn.Close() })
	defer stop()
	var size [2]byte
	for {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return
		}
		query := make([]byte, int(binary.BigEndian.Uint16(size[:])))
		if len(query) == 0 {
			return
		}
		if _, err := io.ReadFull(conn, query); err != nil {
			return
		}
		answer, err := bridge.exchange(query)
		if err != nil {
			return
		}
		binary.BigEndian.PutUint16(size[:], uint16(len(answer)))
		if _, err := conn.Write(append(size[:], answer...)); err != nil {
			return
		}
	}
}

func (bridge *DoHBridge) exchange(query []byte) ([]byte, error) {
	request, err := http.NewRequestWithContext(bridge.ctx, http.MethodPost, bridge.endpoint, bytes.NewReader(query))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/dns-message")
	request.Header.Set("Accept", "application/dns-message")
	response, err := bridge.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("DoH 返回 " + response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 65536))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 || len(body) > 65535 {
		return nil, errors.New("DoH 响应长度无效")
	}
	return body, nil
}

// Close stops the listener.
func (bridge *DoHBridge) Close() error {
	if bridge == nil {
		return nil
	}
	var err error
	bridge.closeOnce.Do(func() {
		bridge.cancel()
		err = errors.Join(bridge.listener.Close(), bridge.tcp.Close())
		bridge.client.CloseIdleConnections()
	})
	return err
}
