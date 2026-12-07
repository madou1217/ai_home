//go:build windows

package autostart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func scmMarkerPath(options Options) string {
	safe := sanitizeWindowsLabel(options.Label)
	return filepath.Join(options.Home, "run", "windows-scm-"+safe+".json")
}

func isSCMAccessError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || os.IsPermission(err)
}

// IsWindowsService reports whether the current process is executing under the
// Windows Service Control Manager (SCM).
func IsWindowsService() (bool, error) {
	return svc.IsWindowsService()
}

// InstallWindowsSCMService registers and starts a native Windows SCM service.
// When the caller lacks Administrator privileges, it returns ErrSCMAccessDenied
// so callers can gracefully fall back to Task Scheduler (schtasks).
func InstallWindowsSCMService(ctx context.Context, options Options) (Status, error) {
	options, err := normalize(options)
	if err != nil {
		return Status{}, err
	}
	m, err := mgr.Connect()
	if err != nil {
		if isSCMAccessError(err) {
			return Status{}, fmt.Errorf("%w: %v", ErrSCMAccessDenied, err)
		}
		return Status{}, fmt.Errorf("connect windows scm: %w", err)
	}
	defer func() { _ = m.Disconnect() }()

	if err := os.MkdirAll(filepath.Join(options.Home, "run"), 0o700); err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(filepath.Dir(options.LogFile), 0o700); err != nil {
		return Status{}, err
	}

	if existing, openErr := m.OpenService(options.Label); openErr == nil {
		_ = stopSCMServiceHandle(ctx, existing, 15*time.Second)
		_ = existing.Delete()
		_ = existing.Close()
		// Give SCM a short window to finish removing the previous registration.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			probe, pErr := m.OpenService(options.Label)
			if pErr != nil {
				break
			}
			_ = probe.Close()
			time.Sleep(200 * time.Millisecond)
		}
	}

	cmd := serviceArgs(options)
	if len(cmd) == 0 {
		return Status{}, errors.New("autostart_server_binary_required")
	}
	displayName := strings.TrimSpace(options.Description)
	if displayName == "" {
		displayName = "AI Home (" + options.Label + ")"
	}
	cfg := mgr.Config{
		DisplayName: displayName,
		Description: options.Description,
		StartType:   mgr.StartAutomatic,
	}
	s, err := m.CreateService(options.Label, cmd[0], cfg, cmd[1:]...)
	if err != nil {
		if isSCMAccessError(err) {
			return Status{}, fmt.Errorf("%w: %v", ErrSCMAccessDenied, err)
		}
		return Status{}, fmt.Errorf("create windows scm service %s: %w", options.Label, err)
	}
	defer func() { _ = s.Close() }()

	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 86400)

	marker := scmMarkerPath(options)
	envMap := make(map[string]string)
	for _, pair := range serviceEnv(options) {
		envMap[pair[0]] = pair[1]
	}
	payload, _ := json.MarshalIndent(map[string]any{
		"service":     options.Label,
		"displayName": displayName,
		"binary":      cmd[0],
		"args":        cmd[1:],
		"home":        options.Home,
		"logFile":     options.LogFile,
		"env":         envMap,
	}, "", "  ")
	payload = append(payload, '\n')
	if err := atomicWrite(marker, payload, 0o600); err != nil {
		return Status{}, err
	}

	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return Status{}, fmt.Errorf("start windows scm service %s: %w", options.Label, err)
	}

	status := Status{
		Supported: true,
		Installed: true,
		File:      marker,
		Label:     options.Label,
		Strategy:  "windows_scm",
		Backend:   "windows-scm",
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if q, qErr := s.Query(); qErr == nil {
			status.PID = int(q.ProcessId)
			if q.State == svc.Running {
				status.Loaded = true
				break
			}
		}
		if ctx.Err() != nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	return status, nil
}

// UninstallWindowsSCMService stops and removes the named Windows SCM service.
func UninstallWindowsSCMService(ctx context.Context, options Options) error {
	options, err := normalizeBase(options)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		if isSCMAccessError(err) {
			return fmt.Errorf("%w: %v", ErrSCMAccessDenied, err)
		}
		return err
	}
	defer func() { _ = m.Disconnect() }()

	s, err := m.OpenService(options.Label)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			_ = os.Remove(scmMarkerPath(options))
			return nil
		}
		if isSCMAccessError(err) {
			return fmt.Errorf("%w: %v", ErrSCMAccessDenied, err)
		}
		return err
	}
	defer func() { _ = s.Close() }()

	_ = stopSCMServiceHandle(ctx, s, 15*time.Second)
	if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	_ = os.Remove(scmMarkerPath(options))
	return nil
}

// QueryWindowsSCMService inspects whether the service is registered in Windows SCM.
func QueryWindowsSCMService(options Options) (Status, bool, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return Status{}, false, err
	}
	m, err := mgr.Connect()
	if err != nil {
		if isSCMAccessError(err) {
			return Status{}, false, fmt.Errorf("%w: %v", ErrSCMAccessDenied, err)
		}
		return Status{}, false, err
	}
	defer func() { _ = m.Disconnect() }()

	s, err := m.OpenService(options.Label)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return Status{}, false, nil
		}
		return Status{}, false, err
	}
	defer func() { _ = s.Close() }()

	q, err := s.Query()
	if err != nil {
		return Status{}, false, err
	}
	marker := scmMarkerPath(options)
	return Status{
		Supported: true,
		Installed: true,
		Loaded:    q.State == svc.Running,
		File:      marker,
		Label:     options.Label,
		PID:       int(q.ProcessId),
		Backend:   "windows-scm",
	}, true, nil
}

func stopSCMServiceHandle(ctx context.Context, s *mgr.Service, timeout time.Duration) error {
	st, err := s.Control(svc.Stop)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return nil
		}
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		q, qErr := s.Query()
		if qErr != nil || q.State == svc.Stopped {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("windows scm service stop timed out")
}

type scmServiceHandler struct {
	run func(ctx context.Context) error
}

func (h *scmServiceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- h.run(ctx)
	}()

	changes <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case err := <-done:
			changes <- svc.Status{State: svc.StopPending}
			if err != nil && !errors.Is(err, context.Canceled) {
				return false, 1
			}
			return false, 0
		case req := <-r:
			switch req.Cmd {
			case svc.Interrogate:
				changes <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case err := <-done:
					if err != nil && !errors.Is(err, context.Canceled) {
						return false, 1
					}
				case <-time.After(40 * time.Second):
				}
				return false, 0
			}
		}
	}
}

// RunAsWindowsService runs work under the Windows Service Control Manager
// lifecycle, translating SCM Stop/Shutdown controls into context cancellation.
func RunAsWindowsService(serviceName string, run func(ctx context.Context) error) error {
	if strings.TrimSpace(serviceName) == "" {
		return ErrServiceLabelRequired
	}
	if run == nil {
		return errors.New("autostart_service_runner_required")
	}
	return svc.Run(serviceName, &scmServiceHandler{run: run})
}

func tryInstallWindowsSCM(ctx context.Context, options Options) (Status, bool, error) {
	st, err := InstallWindowsSCMService(ctx, options)
	if err == nil {
		return st, true, nil
	}
	if errors.Is(err, ErrSCMAccessDenied) {
		return Status{}, false, err
	}
	return Status{}, false, err
}

func tryUninstallWindowsSCM(ctx context.Context, options Options) (bool, error) {
	err := UninstallWindowsSCMService(ctx, options)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrSCMAccessDenied) {
		return false, nil
	}
	return false, err
}

func tryQueryWindowsSCM(options Options) (Status, bool, error) {
	return QueryWindowsSCMService(options)
}

func tryStartWindowsSCM(ctx context.Context, options Options) (bool, error) {
	m, err := mgr.Connect()
	if err != nil {
		return false, nil
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(options.Label)
	if err != nil {
		return false, nil
	}
	defer func() { _ = s.Close() }()
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return true, err
	}
	return true, nil
}

func tryStopWindowsSCM(ctx context.Context, options Options) (bool, error) {
	m, err := mgr.Connect()
	if err != nil {
		return false, nil
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(options.Label)
	if err != nil {
		return false, nil
	}
	defer func() { _ = s.Close() }()
	return true, stopSCMServiceHandle(ctx, s, 20*time.Second)
}

func tryRestartWindowsSCM(ctx context.Context, options Options) (Status, bool, error) {
	m, err := mgr.Connect()
	if err != nil {
		return Status{}, false, nil
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(options.Label)
	if err != nil {
		return Status{}, false, nil
	}
	defer func() { _ = s.Close() }()
	_ = stopSCMServiceHandle(ctx, s, 15*time.Second)
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return Status{}, true, err
	}
	st, ok, qErr := QueryWindowsSCMService(options)
	if qErr != nil || !ok {
		return Status{Supported: true, Installed: true, Loaded: true, Label: options.Label, Backend: "windows-scm"}, true, nil
	}
	return st, true, nil
}
