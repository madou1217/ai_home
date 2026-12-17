package proxycontrol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
)

const guardPath = "/uninstall-guard"

// This runs behind the existing loopback control token. It exposes no lease
// or credentials and cannot stop a process. A second check of the same proof
// confirms the listener is still reserved before the service manager acts.
func (s Server) uninstall(home string, w http.ResponseWriter, r *http.Request) {
	if s.ReserveIdle == nil || r.Header.Get("Origin") != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	hold := r.Method == http.MethodPost
	if !hold && r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := r.Header.Get(serveridentity.UninstallHeader)
	var proof os.FileInfo
	if hold {
		var ok bool
		if proof, ok = serveridentity.Reservation(home, name); !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	}
	state := s.reservation
	state.mu.Lock()
	defer state.mu.Unlock()
	result := serveridentity.UninstallStatus{PID: os.Getpid()}
	if hold && state.proof != nil && os.SameFile(proof, state.proof) {
		result.OK, result.Held = true, true
	} else if resume, ok := s.ReserveIdle(hold); !ok {
		w.WriteHeader(http.StatusConflict)
	} else {
		result.OK, result.Held = true, hold
		if hold {
			state.proof = proof
			go serveridentity.WatchReservation(home, name, proof, func() {
				state.mu.Lock()
				defer state.mu.Unlock()
				state.proof = nil
				resume()
			})
		}
	}
	_ = json.NewEncoder(w).Encode(result)
}

type reservationState struct {
	mu    sync.Mutex
	proof os.FileInfo
}

// CheckIdle checks the control publisher before sending anything. A missing
// or older endpoint is never evidence that the proxy is unused.
func (client *Client) CheckIdle(ctx context.Context, owns func(int) bool, name string) error {
	unknown := errors.New("无法确认代理是否空闲，请核对 aih proxy service status 和连接，正常关闭旧入口后再重试")
	if client.appPID != 0 || !owns(client.publisher) {
		return unknown
	}
	method := http.MethodGet
	if name != "" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, client.base+guardPath, nil)
	if err != nil {
		return unknown
	}
	req.Header.Set(tokenHeader, client.token)
	if name != "" {
		req.Header.Set(serveridentity.UninstallHeader, name)
	}
	resp, err := client.http.Do(req)
	if err != nil {
		return unknown
	}
	defer resp.Body.Close()
	var result serveridentity.UninstallStatus
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1025))
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &result) != nil || result.PID != client.publisher {
		return unknown
	}
	if resp.StatusCode == http.StatusConflict {
		return errors.New("代理仍有连接或已被占用，请先退出使用代理的应用")
	}
	if resp.StatusCode != http.StatusOK || !result.OK || result.Held != (name != "") {
		return unknown
	}
	return nil
}
