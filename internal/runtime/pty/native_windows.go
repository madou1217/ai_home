//go:build windows

package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 10 / Server 2016 creation-time job assignment. ConPTY requires
// Windows 10 1809 or later. Never fall back to an uncontained process.
const procThreadAttributeJobList = 0x0002000D
const nativeTerminalDrainTimeout = 5 * time.Second

var (
	ptyKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procUpdateProcThreadAttribute = ptyKernel32.NewProc("UpdateProcThreadAttribute")
)

// updateProcThreadAttributeHandle writes a handle value (such as HPCON for
// PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE) directly into a ProcThreadAttributeList
// without converting a non-pointer OS handle into unsafe.Pointer or storing it
// in Go pointer-scanned slices.
func updateProcThreadAttributeHandle(list *windows.ProcThreadAttributeList, attribute uintptr, value windows.Handle) error {
	if err := procUpdateProcThreadAttribute.Find(); err != nil {
		return err
	}
	r1, _, err := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(list)),
		0,
		attribute,
		uintptr(value),
		unsafe.Sizeof(value),
		0,
		0,
	)
	if r1 == 0 {
		if err != nil && !errors.Is(err, windows.ERROR_SUCCESS) {
			return err
		}
		return errors.New("UpdateProcThreadAttribute failed")
	}
	return nil
}

type nativeWindowsStarter struct{}

func NewNativeStarter() Starter { return nativeWindowsStarter{} }

// Job membership is a process lifetime boundary, not a filesystem,
// credential, token or network sandbox. The remote authority must supply
// a separate isolation policy before enabling untrusted native execution.
type windowsTerminalJob struct {
	mu     sync.Mutex
	handle windows.Handle
}
type jobAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

func newWindowsTerminalJob() (*windowsTerminalJob, error) {
	h, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return nil, e
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = 64
	if _, e = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); e != nil {
		windows.CloseHandle(h)
		return nil, e
	}
	return &windowsTerminalJob{handle: h}, nil
}
func (j *windowsTerminalJob) terminate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.handle, 1)
}
func (j *windowsTerminalJob) empty() (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return false, errors.New("job handle already closed")
	}
	var info jobAccounting
	var returned uint32
	e := windows.QueryInformationJobObject(j.handle, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &returned)
	return e == nil && info.ActiveProcesses == 0, e
}
func (j *windowsTerminalJob) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle != 0 {
		_ = windows.CloseHandle(j.handle)
		j.handle = 0
	}
}
func (j *windowsTerminalJob) stopAndConfirm() error {
	// Query before termination (a naturally exited family may be empty).
	empty, e := j.empty()
	if e == nil && empty {
		return nil
	}
	if e = j.terminate(); e != nil {
		return e
	}
	end := time.Now().Add(nativeTerminalDrainTimeout)
	for {
		empty, e = j.empty()
		if e != nil {
			return e
		}
		if empty {
			return nil
		}
		if !time.Now().Before(end) {
			return errors.New("Windows job still has active processes")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

type nativeWindowsSession struct {
	job           *windowsTerminalJob
	process       windows.Handle
	pid           int
	consoleMu     sync.Mutex
	console       windows.Handle
	input, output *os.File
	queue         chan []byte
	discard       chan struct{}
	discardOnce   sync.Once
	done          chan struct{}
	drained       chan struct{}
	readMu        sync.Mutex
	pending       []byte
	readErr       error // published by drain before closing queue
	waitErr       error // published by supervisor before closing done
}
type nativeWindowsExitCode uint32

func (e nativeWindowsExitCode) Error() string {
	return fmt.Sprintf("Windows process exited with code %d", uint32(e))
}
func (e nativeWindowsExitCode) ExitCode() int { return int(uint32(e)) }

func nativeWindowsEnvironment(values []string) ([]uint16, error) {
	if len(values) == 0 {
		return nil, errors.New("explicit terminal environment required")
	}
	entries := make(map[string]string, len(values))
	for _, v := range values {
		name, _, ok := strings.Cut(v, "=")
		if !ok || name == "" || strings.ContainsRune(v, 0) {
			return nil, errors.New("invalid terminal environment")
		}
		entries[strings.ToUpper(name)] = v
	}
	if _, ok := entries["SYSTEMROOT"]; !ok {
		root, e := windows.GetWindowsDirectory()
		if e != nil {
			return nil, e
		}
		entries["SYSTEMROOT"] = "SystemRoot=" + root
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	block := make([]uint16, 0, 4096)
	for _, k := range keys {
		value, e := windows.UTF16FromString(entries[k])
		if e != nil {
			return nil, e
		}
		block = append(block, value...)
		if len(block) > 32766 {
			return nil, errors.New("terminal environment exceeds limit")
		}
	}
	return append(block, 0), nil
}
func (nativeWindowsStarter) Start(ctx context.Context, spec Spec) (Session, error) {
	if ctx == nil || spec.Path == "" || !filepath.IsAbs(spec.Dir) || spec.Size.Rows < 1 || spec.Size.Rows > 200 || spec.Size.Cols < 2 || spec.Size.Cols > 500 {
		return nil, errors.New("invalid native Windows terminal specification")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	name, e := exec.LookPath(spec.Path)
	if e != nil || !filepath.IsAbs(name) || !strings.EqualFold(filepath.Ext(name), ".exe") {
		return nil, errors.New("absolute resolved Windows executable required")
	}
	executable, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return nil, e
	}
	for _, arg := range spec.Args {
		if strings.ContainsRune(arg, 0) {
			return nil, errors.New("invalid Windows argv")
		}
	}
	command, e := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{name}, spec.Args...)))
	if e != nil {
		return nil, e
	}
	cwd, e := windows.UTF16PtrFromString(spec.Dir)
	if e != nil {
		return nil, e
	}
	env, e := nativeWindowsEnvironment(spec.Env)
	if e != nil {
		return nil, e
	}
	job, e := newWindowsTerminalJob()
	if e != nil {
		return nil, e
	}
	launched := false
	defer func() {
		if !launched {
			job.close()
		}
	}()
	// Pseudoconsole has two distinct synchronous pipes. Parent endpoints
	// remain private; no inherited process handles or ambient standard IO.
	inConsole, inParent, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer inConsole.Close()
	outParent, outConsole, e := os.Pipe()
	if e != nil {
		inParent.Close()
		return nil, e
	}
	defer outConsole.Close()
	var console windows.Handle
	if e = windows.CreatePseudoConsole(windows.Coord{X: int16(spec.Size.Cols), Y: int16(spec.Size.Rows)}, windows.Handle(inConsole.Fd()), windows.Handle(outConsole.Fd()), 0, &console); e != nil {
		inParent.Close()
		outParent.Close()
		return nil, e
	}
	// Close our copies of console-owned pipe endpoints before child launch.
	_ = inConsole.Close()
	_ = outConsole.Close()
	s := &nativeWindowsSession{job: job, console: console, input: inParent, output: outParent, queue: make(chan []byte, 256), discard: make(chan struct{}), done: make(chan struct{}), drained: make(chan struct{})}
	// Always drain on a separate goroutine, even when the consumer goes
	// away. This prevents pre-24H2 ClosePseudoConsole output deadlocks.
	go s.drain()
	defer func() {
		if !launched {
			s.abandon()
			_ = job.terminate()
			s.closeConsole()
			_ = s.input.Close()
			<-s.drained
			_ = s.output.Close()
		}
	}()
	attrs, e := windows.NewProcThreadAttributeList(2)
	if e != nil {
		return nil, e
	}
	defer attrs.Delete()
	if e = updateProcThreadAttributeHandle(attrs.List(), windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, console); e != nil {
		return nil, e
	}
	// The attribute takes an array of handles; keep it live until after
	// CreateProcess returns and the attribute list is deleted.
	jobList := [1]windows.Handle{job.handle}
	if e = attrs.Update(procThreadAttributeJobList, unsafe.Pointer(&jobList[0]), unsafe.Sizeof(jobList)); e != nil {
		return nil, e
	}
	info := windows.StartupInfoEx{}
	info.Cb = uint32(unsafe.Sizeof(info))
	info.ProcThreadAttributeList = attrs.List()
	var proc windows.ProcessInformation
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_SUSPENDED)
	if e = windows.CreateProcess(executable, command, nil, nil, false, flags, &env[0], cwd, &info.StartupInfo, &proc); e != nil {
		return nil, e
	}
	defer windows.CloseHandle(proc.Thread)
	s.process, s.pid = proc.Process, int(proc.ProcessId)
	if e = ctx.Err(); e != nil {
		_ = job.terminate()
		_ = windows.CloseHandle(proc.Process)
		return nil, e
	}
	if previous, e := windows.ResumeThread(proc.Thread); e != nil || previous != 1 {
		_ = job.terminate()
		_ = windows.CloseHandle(proc.Process)
		return nil, errors.New("cannot resume contained terminal process")
	}
	launched = true
	go s.supervise(ctx)
	return s, nil
}

func (s *nativeWindowsSession) abandon() { s.discardOnce.Do(func() { close(s.discard) }) }
func (s *nativeWindowsSession) drain() {
	defer close(s.drained)
	defer close(s.queue)
	buf := make([]byte, 4096)
	overflow := false
	for {
		n, e := s.output.Read(buf)
		if n > 0 && !overflow {
			select {
			case <-s.discard:
				overflow = true
			default:
				chunk := append([]byte(nil), buf[:n]...)
				select {
				case s.queue <- chunk:
				case <-s.discard:
					overflow = true
				default:
					// Never silently truncate the terminal transcript.
					// Kill the family and keep draining the console.
					overflow = true
					s.readErr = errors.Join(ErrOutputIncomplete, errors.New("native terminal output backlog exceeded"))
					_ = s.job.terminate()
				}
			}
		}
		if e != nil {
			if !errors.Is(e, io.EOF) && !errors.Is(e, windows.ERROR_BROKEN_PIPE) && s.readErr == nil {
				s.readErr = errors.Join(ErrOutputIncomplete, e)
				_ = s.job.terminate()
			}
			return
		}
	}
}
func (s *nativeWindowsSession) closeConsole() {
	s.consoleMu.Lock()
	defer s.consoleMu.Unlock()
	if s.console != 0 {
		windows.ClosePseudoConsole(s.console)
		s.console = 0
	}
}
func (s *nativeWindowsSession) supervise(ctx context.Context) {
	defer close(s.done)
	defer s.job.close()
	defer windows.CloseHandle(s.process)
	var waitErr error
	for {
		status, e := windows.WaitForSingleObject(s.process, 100)
		if e != nil {
			waitErr = e
			break
		}
		if status == windows.WAIT_OBJECT_0 {
			break
		}
		if status != uint32(windows.WAIT_TIMEOUT) {
			waitErr = errors.New("unexpected native process wait status")
			break
		}
		if ctx.Err() != nil {
			if e = s.job.terminate(); e != nil {
				waitErr = e
				break
			}
		}
	}
	familyErr := s.job.stopAndConfirm()
	var code uint32
	codeErr := windows.GetExitCodeProcess(s.process, &code)
	if e := errors.Join(waitErr, familyErr, codeErr); e != nil {
		s.waitErr = errors.Join(ErrTerminationUnconfirmed, e)
	} else if code != 0 {
		s.waitErr = nativeWindowsExitCode(code)
	}
	// If family proof failed, closing our last job handle still requests
	// kernel termination. Never turn this fallback into proof of exit.
	if familyErr != nil {
		s.job.close()
	}
	// Close the console before the input writer: a concurrent blocked
	// Write must be released by the console closing its input endpoint.
	s.closeConsole()
	_ = s.input.Close()
	// The drain is always consuming output, including the final console
	// shutdown frame. Do not close the read side before its final EOF.
	<-s.drained
	_ = s.output.Close()
	if s.readErr != nil {
		s.waitErr = errors.Join(s.waitErr, s.readErr)
	}
}
func (s *nativeWindowsSession) ProcessID() int { return s.pid }
func (s *nativeWindowsSession) Read(b []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	if len(s.pending) == 0 {
		select {
		case <-s.discard:
			return 0, io.EOF
		case chunk, ok := <-s.queue:
			if !ok {
				if s.readErr != nil {
					return 0, s.readErr
				}
				return 0, io.EOF
			}
			s.pending = chunk
		}
	}
	n := copy(b, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}
func (s *nativeWindowsSession) Write(b []byte) (int, error) { return s.input.Write(b) }
func (s *nativeWindowsSession) Resize(size Size) error {
	if size.Rows < 1 || size.Rows > 200 || size.Cols < 2 || size.Cols > 500 {
		return errors.New("invalid native terminal size")
	}
	s.consoleMu.Lock()
	defer s.consoleMu.Unlock()
	if s.console == 0 {
		return io.ErrClosedPipe
	}
	return windows.ResizePseudoConsole(s.console, windows.Coord{X: int16(size.Cols), Y: int16(size.Rows)})
}
func (s *nativeWindowsSession) Kill() error { return s.job.terminate() }
func (s *nativeWindowsSession) Wait() error { <-s.done; return s.waitErr }
func (s *nativeWindowsSession) Close() error {
	s.abandon()
	_ = s.job.terminate()
	select {
	case <-s.done:
		if errors.Is(s.waitErr, ErrTerminationUnconfirmed) {
			return s.waitErr
		}
		return nil
	case <-time.After(nativeTerminalDrainTimeout):
		return ErrTerminationUnconfirmed
	}
}
