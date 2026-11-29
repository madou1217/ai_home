//go:build linux

package netguard

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	soOriginalDst  = 80
	ip6OriginalDst = 80
	solIPv6        = 41
)

func linuxTransparentEnabled() bool {
	return strings.TrimSpace(os.Getenv("AIH_NETGUARD_TRANSPARENT")) == "1"
}

func linuxDebugEnabled() bool {
	return strings.TrimSpace(os.Getenv("AIH_NETGUARD_DEBUG")) != ""
}

// startTransparentRedirect installs a nat OUTPUT rule that redirects TCP from
// the instance cgroup to the local relay. Loopback destinations are excluded
// so the relay's own proxy connection is not captured again.
func (guard *LinuxGuard) startTransparentRedirect(ctx context.Context, cgroupPath string) error {
	listener4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("启动 TCP relay 失败: %w", err)
	}
	port4 := uint16(listener4.Addr().(*net.TCPAddr).Port)
	var listener6 net.Listener
	var port6 uint16
	if candidate, err := net.Listen("tcp6", "[::1]:0"); err == nil {
		listener6 = candidate
		port6 = uint16(candidate.Addr().(*net.TCPAddr).Port)
	}
	cleanupListeners := func() {
		_ = listener4.Close()
		if listener6 != nil {
			_ = listener6.Close()
		}
	}
	table := guard.table + "_nat"
	_ = sudoRun(ctx, "nft", "delete", "table", "inet", table)
	if err := sudoRun(ctx, "nft", "add", "table", "inet", table); err != nil {
		cleanupListeners()
		return fmt.Errorf("创建 TCP nat table 失败: %w", err)
	}
	if err := sudoRun(ctx, "nft", "add", "chain", "inet", table, "output",
		"{ type nat hook output priority -100; policy accept; }"); err != nil {
		cleanupListeners()
		_ = sudoRun(context.Background(), "nft", "delete", "table", "inet", table)
		return fmt.Errorf("创建 TCP nat chain 失败: %w", err)
	}
	match := []string{"socket", "cgroupv2", "level", "2", strconv.Quote(cgroupPath)}
	rules := [][]string{
		append(append([]string{}, match...), "meta", "l4proto", "tcp", "ip", "daddr", "!=", "127.0.0.0/8", "redirect", "to", ":"+strconv.Itoa(int(port4))),
	}
	if listener6 != nil {
		rules = append(rules, append(append([]string{}, match...), "meta", "l4proto", "tcp", "ip6", "daddr", "!=", "::1", "redirect", "to", ":"+strconv.Itoa(int(port6))))
	}
	for _, rule := range rules {
		if err := sudoRun(ctx, "nft", append([]string{"add", "rule", "inet", table, "output"}, rule...)...); err != nil {
			cleanupListeners()
			_ = sudoRun(context.Background(), "nft", "delete", "table", "inet", table)
			return fmt.Errorf("安装 TCP redirect 规则失败: %w", err)
		}
	}
	guard.natTable = table
	guard.redirectV4 = listener4
	guard.redirectPort4 = port4
	go guard.acceptTransparent(listener4, 4)
	if listener6 != nil {
		guard.redirectV6 = listener6
		guard.redirectPort6 = port6
		go guard.acceptTransparent(listener6, 6)
	}
	return nil
}

func (guard *LinuxGuard) stopTransparentRedirect() {
	if guard.redirectV4 != nil {
		_ = guard.redirectV4.Close()
		guard.redirectV4 = nil
	}
	if guard.redirectV6 != nil {
		_ = guard.redirectV6.Close()
		guard.redirectV6 = nil
	}
	if guard.natTable != "" {
		_ = sudoRun(context.Background(), "nft", "delete", "table", "inet", guard.natTable)
		guard.natTable = ""
	}
}

func (guard *LinuxGuard) acceptTransparent(listener net.Listener, family int) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func(client net.Conn) {
			defer client.Close()
			destination, err := originalDestination(client, family)
			if err != nil {
				if linuxDebugEnabled() {
					fmt.Fprintf(os.Stderr, "linux redirect original-dst failed: %v\n", err)
				}
				return
			}
			target := net.JoinHostPort(destination.IP.String(), strconv.Itoa(destination.Port))
			upstream, err := dialLinuxProxy(guard.options.ProxyURL, target)
			if err != nil {
				if linuxDebugEnabled() {
					fmt.Fprintf(os.Stderr, "linux redirect upstream failed %s: %v\n", target, err)
				}
				return
			}
			defer upstream.Close()
			if linuxDebugEnabled() {
				fmt.Fprintf(os.Stderr, "linux redirect %s -> %s\n", client.RemoteAddr(), target)
			}
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(upstream, client); done <- struct{}{} }()
			go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
			<-done
		}(conn)
	}
}

// originalDestination recovers the pre-redirect destination of a NAT'ed
// socket via SO_ORIGINAL_DST / IP6T_SO_ORIGINAL_DST.
func originalDestination(conn net.Conn, family int) (*net.TCPAddr, error) {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return nil, errors.New("not a TCP connection")
	}
	raw, err := tcpConn.SyscallConn()
	if err != nil {
		return nil, err
	}
	level := syscall.IPPROTO_IP
	option := soOriginalDst
	if family == 6 {
		level = solIPv6
		option = ip6OriginalDst
	}
	var address *net.TCPAddr
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		buffer := make([]byte, 128)
		length := uint32(len(buffer))
		_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, uintptr(level), uintptr(option),
			uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&length)), 0)
		if errno != 0 {
			sockErr = errno
			return
		}
		address, sockErr = parseOriginalDestination(buffer[:length], family)
	}); err != nil {
		return nil, err
	}
	return address, sockErr
}

func parseOriginalDestination(buffer []byte, family int) (*net.TCPAddr, error) {
	if len(buffer) < 8 {
		return nil, errors.New("SO_ORIGINAL_DST 返回数据过短")
	}
	port := int(buffer[2])<<8 | int(buffer[3])
	if family == 6 {
		if len(buffer) < 24 {
			return nil, errors.New("SO_ORIGINAL_DST v6 数据过短")
		}
		return &net.TCPAddr{IP: net.IP(append([]byte(nil), buffer[8:24]...)), Port: port}, nil
	}
	return &net.TCPAddr{IP: net.IP(append([]byte(nil), buffer[4:8]...)), Port: port}, nil
}

// dialLinuxProxy opens a CONNECT tunnel through the instance's local proxy.
func dialLinuxProxy(proxyURL, target string) (net.Conn, error) {
	endpoint, err := url.Parse(strings.TrimSpace(proxyURL))
	if err != nil || endpoint == nil || endpoint.Host == "" {
		return nil, errors.New("代理 URL 无效")
	}
	host := endpoint.Host
	if endpoint.Port() == "" {
		host = net.JoinHostPort(endpoint.Hostname(), "80")
	}
	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	request := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"
	if _, err := conn.Write([]byte(request)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if response.Body != nil {
		_ = response.Body.Close()
	}
	if response.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("代理 CONNECT 返回 %s", response.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

// bufferedConn preserves bytes the HTTP reader already consumed past the
// CONNECT response.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (conn *bufferedConn) Read(p []byte) (int, error) {
	return conn.reader.Read(p)
}
