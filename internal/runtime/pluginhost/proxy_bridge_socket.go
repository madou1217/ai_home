package pluginhost

import (
	"net"
	"sync"
)

// Only the actual original connection. Close is requested once; observing a
// timeout never retries Close, substitutes a socket or drops this receipt.
type processBridgeSocket struct {
	conn net.Conn
	once sync.Once
	done chan struct{}
	err  error
}

func ownProcessBridgeSocket(conn net.Conn) *processBridgeSocket {
	return &processBridgeSocket{conn: conn, done: make(chan struct{})}
}

func (s *processBridgeSocket) beginClose() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		go func() {
			s.err = s.conn.Close()
			close(s.done)
		}()
	})
}

func (s *processBridgeSocket) collected() bool {
	return s == nil || (channelDone(s.done) && s.err == nil)
}
