package distributioninstall

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
)

// The server only holds admission while this local proof exists. A crashed
// client can't leave a running server quiesced indefinitely.
func (p *removalPlan) reserveFile() (string, func(), error) {
	name := "uninstall-" + strings.ToLower(rand.Text())
	path := filepath.Join(p.Home, "run", name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", nil, err
	}
	original, err := f.Stat()
	closeErr := f.Close()
	if err != nil {
		return "", nil, err
	}
	remove := func() {
		if info, e := os.Lstat(path); e == nil && os.SameFile(info, original) {
			_ = os.Remove(path)
		}
	}
	if closeErr != nil {
		remove()
		return "", nil, closeErr
	}
	return name, remove, nil
}

func (p *removalPlan) checkServer(ctx context.Context, c config, pid int, reserve bool) error {
	method := http.MethodGet
	if reserve {
		method = http.MethodPost
	}
	local := "http://127.0.0.1:" + strconv.Itoa(c.Port) + serveridentity.UninstallPath
	req, err := http.NewRequestWithContext(ctx, method, local, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.ManagementKey)
	if reserve {
		name, cleanup, e := p.reserveFile()
		if e != nil {
			return e
		}
		p.releaseProof = cleanup
		req.Header.Set(serveridentity.UninstallHeader, name)
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	unavailable := errors.New("Server 不支持或无法核实卸载保护，请确认空闲后用 aih server stop --graceful 停止再重试")
	resp, err := client.Do(req)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	var status serveridentity.UninstallStatus
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &status) != nil || status.PID != pid {
		return unavailable
	}
	if resp.StatusCode == http.StatusConflict && status.Busy != "" {
		return fmt.Errorf("仍有活跃工作（%s），请等待结束再卸载", status.Busy)
	}
	if resp.StatusCode != http.StatusOK || !status.OK || status.Held != reserve || status.Busy != "" || ctx.Err() != nil {
		return unavailable
	}
	if reserve {
		info, ok := serveridentity.Reservation(p.Home, req.Header.Get(serveridentity.UninstallHeader))
		if !ok || time.Since(info.ModTime()) > serveridentity.ReservationTTL/3 {
			return unavailable
		}
	}
	return nil
}
