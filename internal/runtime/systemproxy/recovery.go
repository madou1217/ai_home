package systemproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

// Preserve the original baseline before changing any network service. Leave
// it behind after a crash or failed restore; never replace a previous claim.
type recovery struct {
	PID    int          `json:"pid"`
	Before Snapshot     `json:"before"`
	Owned  ServiceState `json:"owned"`
}

func recoveryPath(home string) string {
	return filepath.Join(home, "run", "proxy", "system-takeover.json")
}
func (t *Takeover) ApplyTracked(ctx context.Context, home string, endpoint Endpoint) (Result, func(context.Context) error, error) {
	if endpoint.Authenticated() {
		return Result{}, nil, ErrAuthUnsupported
	}
	endpoint, err := normalizeEndpoint(endpoint, false)
	if err != nil {
		return Result{}, nil, err
	}
	t.setEndpoint(endpoint)
	data, err := json.Marshal(recovery{os.Getpid(), t.before, t.owned})
	if err != nil {
		return Result{}, nil, err
	}
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return Result{}, nil, err
	}
	path, err := configsnapshot.Resolve(recoveryPath(root))
	if err != nil {
		return Result{}, nil, err
	}
	_, err = configsnapshot.Update(path, func(s configsnapshot.Snapshot) ([]byte, bool, error) {
		if s.Exists || s.Path != path || path != recoveryPath(root) {
			return nil, false, errors.New("已有系统代理接管记录，请先恢复原设置")
		}
		return data, false, nil
	})
	if err != nil {
		return Result{}, nil, err
	}
	restore := func(op context.Context) error {
		if _, e := t.Restore(op); e != nil {
			return e
		}
		return forgetRecovery(path, data)
	}
	result, err := t.Apply(ctx, false)
	if err != nil {
		op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		return result, nil, errors.Join(err, restore(op))
	}
	return result, restore, nil
}
func forgetRecovery(path string, data []byte) error {
	_, err := configsnapshot.Update(path, func(s configsnapshot.Snapshot) ([]byte, bool, error) {
		if s.Path != path || !bytes.Equal(s.Content, data) {
			return nil, false, ErrStateChanged
		}
		return nil, true, nil
	})
	return err
}

// A non-nil owner requests a read-only preflight. During execution a live
// proxy always blocks recovery, even if the service manager lost its job.
func RecoverStopped(ctx context.Context, home string, owner func(int) bool) (bool, error) {
	path := recoveryPath(home)
	s, err := configsnapshot.Read(path)
	if err != nil || !s.Exists {
		return false, err
	}
	var r recovery
	invalid := errors.New("系统代理恢复记录不可信，请手动核对")
	if s.Path != path || json.Unmarshal(s.Content, &r) != nil || r.PID <= 1 || r.Before.Platform != runtime.GOOS || r.Before.Scope != currentBackend().scope() || runtime.GOOS != "windows" && s.Mode.Perm()&0077 != 0 {
		return true, invalid
	}
	ep, err := normalizeEndpoint(Endpoint{Host: r.Owned.HTTP.Host, Port: r.Owned.HTTP.Port}, false)
	if err != nil {
		return true, invalid
	}
	t, err := planTakeover(r.Before, ep, true)
	if err != nil || checkExpected(r.Owned, &t.owned) != nil {
		return true, invalid
	}
	if live, known := platform.ProcessState(r.PID); !known || live && (owner == nil || !owner(r.PID)) {
		return true, errors.New("请先正常退出 aih proxy serve 以恢复系统代理")
	}
	if owner != nil {
		actual, e := t.observe(ctx)
		if e != nil {
			return true, e
		}
		if checkExpected(actual, t.options.expected) != nil && checkExpected(actual, &r.Owned) != nil {
			return true, ErrStateChanged
		}
		return true, nil
	}
	if _, err = t.Restore(ctx); err != nil {
		return true, err
	}
	return true, forgetRecovery(path, s.Content)
}
