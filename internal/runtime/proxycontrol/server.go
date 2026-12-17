package proxycontrol

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/platform"
)

// Server shares the same private, loopback-only protocol across CLI and
// in-process listeners. Only disposable application entries expose StopApp.
type Server struct {
	Status      func() Status
	Renew       func(context.Context) (Status, error)
	StopApp     context.CancelFunc
	ReserveIdle func(bool) (func(), bool)
	reservation *reservationState
}

func (s Server) Start(home string) (func(), error) {
	if strings.TrimSpace(home) == "" || s.Status == nil || s.Renew == nil {
		return nil, errors.New("代理入口控制参数不完整")
	}
	path := ControlPath(home)
	if s.StopApp != nil {
		path = appPath(home, os.Getpid())
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var secret [24]byte
	if _, err = rand.Read(secret[:]); err != nil {
		listener.Close()
		return nil, err
	}
	file := controlFile{Version: 1, PID: os.Getpid(), URL: "http://" + listener.Addr().String(), Token: hex.EncodeToString(secret[:])}
	s.reservation = &reservationState{}
	server := &http.Server{Handler: s.handler(home, file.Token), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = server.Serve(listener) }()
	if err := publish(path, file); err != nil {
		_ = server.Close()
		return nil, err
	}
	return sync.OnceFunc(func() {
		if current, err := readPublisher(path); err == nil && current == file {
			_ = os.Remove(path)
		}
		_ = server.Close()
	}), nil
}

func readPublisher(path string) (controlFile, error) {
	var file controlFile
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &file)
	}
	return file, err
}

// Publish complete contents without overwriting a live resident's endpoint.
func publish(path string, file controlFile) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".proxy-control-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = json.NewEncoder(temp).Encode(file)
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if old, err := readPublisher(path); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		if old.PID != file.PID && platform.ProcessAlive(old.PID) {
			return errors.New("另一个代理入口正在使用控制端点")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return os.Link(temp.Name(), path)
}

func (s Server) handler(home, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(token)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == guardPath {
			s.uninstall(home, w, r)
			return
		}
		var status Status
		var err error
		switch {
		case r.URL.Path == "/status" && r.Method == http.MethodGet:
			status = s.Status()
		case r.URL.Path == "/renew" && r.Method == http.MethodPost:
			status, err = s.Renew(r.Context())
		case r.URL.Path == "/stop" && s.StopApp != nil && r.Method == http.MethodPost:
			status = s.Status()
			// Flush the receipt before canceling the child and closing this server.
			defer s.StopApp()
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error(), "status": status})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "status": status})
		_ = http.NewResponseController(w).Flush()
	})
}
