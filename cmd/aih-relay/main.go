// Command aih-relay runs the lightweight AI Home Multi-Path Relay daemon.
// It pairs authenticated host/client lanes over WebSocket (TLS-443/nginx friendly)
// and optional UDP, enabling multi-connection throughput aggregation and instant
// BGP failover for Remote Desktop and Network Fabric sessions.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

var readyMagic = []byte{'A', 'I', 'H', 'R'}

type relayServer struct {
	secret      string
	udpPort     int
	startedAt   time.Time
	mu          sync.Mutex
	waiters     map[string]*waitingPeer
	activePairs atomic.Int64
	totalBytes  atomic.Int64
}

type waitingPeer struct {
	role    string
	ws      *websocket.Conn
	ctx     context.Context
	paired  chan *websocket.Conn
	done    chan struct{}
	created time.Time
}

func newRelayServer(secret string, udpPort int) *relayServer {
	return &relayServer{
		secret:    secret,
		udpPort:   udpPort,
		startedAt: time.Now(),
		waiters:   make(map[string]*waitingPeer),
	}
}

func (s *relayServer) verifySig(room, lane, role, tsRaw, sig string) error {
	if s.secret == "" {
		return nil
	}
	if room == "" || lane == "" || (role != "host" && role != "client") {
		return errors.New("invalid_params")
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return errors.New("invalid_ts")
	}
	now := time.Now().Unix()
	if now-ts > 300 || ts-now > 300 {
		return errors.New("expired_ts")
	}
	mac := hmac.New(sha256.New, []byte(s.secret))
	mac.Write([]byte(room + ":" + lane + ":" + role + ":" + tsRaw))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(sig)), []byte(expected)) {
		return errors.New("bad_signature")
	}
	return nil
}

func (s *relayServer) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	waiting := len(s.waiters)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":           true,
		"service":      "aih-relay",
		"waitingRooms": waiting,
		"activePairs":  s.activePairs.Load(),
		"totalBytes":   s.totalBytes.Load(),
		"udpRelayPort": s.udpPort,
		"uptimeSec":    int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *relayServer) handleSpeedtest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if err := s.verifySig("speedtest", "probe", "client", q.Get("ts"), q.Get("sig")); err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	size, _ := strconv.Atoi(q.Get("bytes"))
	if size <= 0 || size > 8<<20 {
		size = 1 << 20
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(size))
	w.Header().Set("Cache-Control", "no-store")
	chunk := make([]byte, 32<<10)
	rem := size
	for rem > 0 {
		n := len(chunk)
		if rem < n {
			n = rem
		}
		if _, err := w.Write(chunk[:n]); err != nil {
			return
		}
		rem -= n
	}
}

func (s *relayServer) handleWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	room := strings.TrimSpace(q.Get("room"))
	lane := strings.TrimSpace(q.Get("lane"))
	role := strings.TrimSpace(q.Get("role"))
	if err := s.verifySig(room, lane, role, q.Get("ts"), q.Get("sig")); err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)

	key := room + "|" + lane
	ctx := r.Context()

	s.mu.Lock()
	existing, ok := s.waiters[key]
	if ok && existing.role != role {
		delete(s.waiters, key)
		s.mu.Unlock()
		// Signal waiter and own the splice from this goroutine.
		select {
		case existing.paired <- ws:
		default:
			_ = ws.Close(websocket.StatusTryAgainLater, "pair_race")
			return
		}
		defer close(existing.done)
		s.bridgePair(ctx, existing.ctx, ws, existing.ws)
		return
	}
	if ok && existing.role == role {
		// Replace stale same-role waiter.
		delete(s.waiters, key)
		close(existing.paired)
		_ = existing.ws.Close(websocket.StatusNormalClosure, "replaced")
	}
	waiter := &waitingPeer{
		role:    role,
		ws:      ws,
		ctx:     ctx,
		paired:  make(chan *websocket.Conn, 1),
		done:    make(chan struct{}),
		created: time.Now(),
	}
	s.waiters[key] = waiter
	s.mu.Unlock()

	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()

	select {
	case peer, ok := <-waiter.paired:
		if !ok || peer == nil {
			return
		}
		select {
		case <-waiter.done:
		case <-ctx.Done():
		}
	case <-timer.C:
		s.mu.Lock()
		if cur, ok := s.waiters[key]; ok && cur == waiter {
			delete(s.waiters, key)
		}
		s.mu.Unlock()
		_ = ws.Close(websocket.StatusNormalClosure, "pair_timeout")
	case <-ctx.Done():
		s.mu.Lock()
		if cur, ok := s.waiters[key]; ok && cur == waiter {
			delete(s.waiters, key)
		}
		s.mu.Unlock()
		_ = ws.Close(websocket.StatusNormalClosure, "canceled")
	}
}

func (s *relayServer) bridgePair(ctxA, ctxB context.Context, a, b *websocket.Conn) {
	s.activePairs.Add(1)
	defer s.activePairs.Add(-1)

	pairCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		select {
		case <-ctxA.Done():
			cancel()
		case <-ctxB.Done():
			cancel()
		case <-pairCtx.Done():
		}
	}()

	writeCtx, cancelWrite := context.WithTimeout(pairCtx, 5*time.Second)
	errA := a.Write(writeCtx, websocket.MessageBinary, readyMagic)
	errB := b.Write(writeCtx, websocket.MessageBinary, readyMagic)
	cancelWrite()
	if errA != nil || errB != nil {
		_ = a.Close(websocket.StatusInternalError, "ready_failed")
		_ = b.Close(websocket.StatusInternalError, "ready_failed")
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	pump := func(src, dst *websocket.Conn) {
		defer wg.Done()
		defer cancel()
		for {
			msgType, data, err := src.Read(pairCtx)
			if err != nil {
				return
			}
			if len(data) == 0 {
				continue
			}
			if err := dst.Write(pairCtx, msgType, data); err != nil {
				return
			}
			s.totalBytes.Add(int64(len(data)))
		}
	}
	go pump(a, b)
	go pump(b, a)
	wg.Wait()
	_ = a.Close(websocket.StatusNormalClosure, "done")
	_ = b.Close(websocket.StatusNormalClosure, "done")
}

// runUDPRelay runs an optional stateless high-speed UDP packet reflector for
// sessions where direct UDP to the relay port is allowed.
// Packet layout: [magic:4="AIHU"][roomKey:8][role:1 (0=host,1=client)][payload...]
func (s *relayServer) runUDPRelay(ctx context.Context, addr string) error {
	udpAddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp4", udpAddr)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(4 << 20)
	_ = conn.SetWriteBuffer(4 << 20)

	type udpRoom struct {
		hostAddr   *net.UDPAddr
		clientAddr *net.UDPAddr
		lastSeen   time.Time
	}
	var mu sync.Mutex
	rooms := make(map[[8]byte]*udpRoom)

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	go func() {
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				cutoff := time.Now().Add(-2 * time.Minute)
				mu.Lock()
				for k, r := range rooms {
					if r.lastSeen.Before(cutoff) {
						delete(rooms, k)
					}
				}
				mu.Unlock()
			}
		}
	}()

	buf := make([]byte, 2048)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return nil
			}
			continue
		}
		if n < 13 || string(buf[0:4]) != "AIHU" {
			continue
		}
		var roomKey [8]byte
		copy(roomKey[:], buf[4:12])
		role := buf[12]

		mu.Lock()
		rm, ok := rooms[roomKey]
		if !ok {
			rm = &udpRoom{}
			rooms[roomKey] = rm
		}
		rm.lastSeen = time.Now()
		var peer *net.UDPAddr
		if role == 0 {
			rm.hostAddr = src
			peer = rm.clientAddr
		} else {
			rm.clientAddr = src
			peer = rm.hostAddr
		}
		mu.Unlock()

		if peer != nil && n > 13 {
			_, _ = conn.WriteToUDP(buf[:n], peer)
			s.totalBytes.Add(int64(n))
		}
	}
}

func main() {
	listen := flag.String("listen", "127.0.0.1:19527", "HTTP/WebSocket listen address")
	udpListen := flag.String("udp-listen", ":39527", "Optional UDP relay listen address (empty to disable)")
	secret := flag.String("secret", os.Getenv("AIH_RELAY_SECRET"), "HMAC shared secret")
	flag.Parse()

	udpPort := 0
	if *udpListen != "" {
		if _, p, err := net.SplitHostPort(*udpListen); err == nil {
			udpPort, _ = strconv.Atoi(p)
		}
	}

	srv := newRelayServer(strings.TrimSpace(*secret), udpPort)
	mux := http.NewServeMux()
	for _, prefix := range []string{"/_aih_mp_relay", ""} {
		mux.HandleFunc(prefix+"/healthz", srv.handleHealthz)
		mux.HandleFunc(prefix+"/ws", srv.handleWS)
		mux.HandleFunc(prefix+"/speedtest", srv.handleSpeedtest)
	}

	httpServer := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *udpListen != "" {
		go func() {
			if err := srv.runUDPRelay(ctx, *udpListen); err != nil {
				log.Printf("udp relay error: %v", err)
			}
		}()
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutCtx)
	}()

	log.Printf("aih-relay listening http=%s udp=%s auth=%v", *listen, *udpListen, srv.secret != "")
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "aih-relay failed: %v\n", err)
		os.Exit(1)
	}
}
