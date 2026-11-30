//go:build windows

package workspaceconnector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const nativeCommandFamilyProof = true

const commandJobListAttribute = 0x0002000D
const commandJobProcessLimit = 64

var (
	commandKernel   = windows.NewLazySystemDLL("kernel32.dll")
	commandPeekPipe = commandKernel.NewProc("PeekNamedPipe")
	commandIsInJob  = commandKernel.NewProc("IsProcessInJob")
)

type commandJobAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

func commandJobEmpty(job windows.Handle) (bool, error) {
	var info commandJobAccounting
	var returned uint32
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &returned)
	if err != nil {
		return false, err
	}
	if returned != uint32(unsafe.Sizeof(info)) {
		return false, errors.New("unexpected Windows job accounting size")
	}
	return info.ActiveProcesses == 0, nil
}

func stopCommandJob(job windows.Handle) error {
	empty, err := commandJobEmpty(job)
	if err == nil && empty {
		return nil
	}
	if err = windows.TerminateJobObject(job, 1); err != nil {
		return err
	}
	until := time.Now().Add(commandKillGrace)
	for {
		empty, err = commandJobEmpty(job)
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
		if !time.Now().Before(until) {
			return errCommandTerminationUnconfirmed
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Each pipe has exactly one reader. Peek bounds synchronous ReadFile
// to bytes already buffered; no goroutine waits forever on a leaked
// writer in an unrelated process.
type commandPipe struct {
	read, write windows.Handle
	sink        io.Writer
	eof         bool
}

func newCommandPipe(sink io.Writer) (*commandPipe, error) {
	p := &commandPipe{sink: sink}
	if sink == nil {
		p.sink = io.Discard
	}
	if err := windows.CreatePipe(&p.read, &p.write, nil, 0); err != nil {
		return nil, err
	}
	return p, nil
}
func (p *commandPipe) closeWrite() {
	if p.write != 0 {
		windows.CloseHandle(p.write)
		p.write = 0
	}
}
func (p *commandPipe) close() {
	p.closeWrite()
	if p.read != 0 {
		windows.CloseHandle(p.read)
		p.read = 0
	}
}
func (p *commandPipe) drain(buf []byte) (bool, error) {
	if p.eof {
		return false, nil
	}
	var available uint32
	ok, _, err := commandPeekPipe.Call(uintptr(p.read), 0, 0, 0, uintptr(unsafe.Pointer(&available)), 0)
	if ok == 0 {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
			p.eof = true
			return false, nil
		}
		return false, err
	}
	if available == 0 {
		return false, nil
	}
	var n uint32
	if err := windows.ReadFile(p.read, buf[:min(int(available), len(buf))], &n, nil); err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
			p.eof = true
			return false, nil
		}
		return false, err
	}
	if n == 0 {
		return false, io.ErrNoProgress
	}
	written, err := p.sink.Write(buf[:n])
	if err == nil && written != int(n) {
		err = io.ErrShortWrite
	}
	return true, err
}

// runCommandProcess is the native Windows lifetime boundary for command
// and spooled job execution. This does NOT change the caller's security
// token or turn the legacy command grant into an OS sandbox.
func runCommandProcess(ctx context.Context, cmd *exec.Cmd) commandCompletion {
	rejected := func(err error) commandCompletion { return commandCompletion{Confirmed: true, ExitCode: -1, Err: err} }
	if err := ctx.Err(); err != nil {
		return rejected(err)
	}
	if cmd == nil || cmd.Stdin != nil || cmd.Env != nil || cmd.SysProcAttr != nil {
		return rejected(errors.New("unsupported Windows command launch configuration"))
	}
	if cmd.Err != nil {
		return rejected(cmd.Err)
	}
	if !filepath.IsAbs(cmd.Path) || !strings.EqualFold(filepath.Ext(cmd.Path), ".exe") || !filepath.IsAbs(cmd.Dir) || len(cmd.Args) == 0 {
		return rejected(errors.New("absolute resolved Windows executable and cwd required"))
	}
	exe, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return rejected(err)
	}
	args, err := windows.UTF16FromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil || len(args) > 32767 {
		return rejected(errors.New("Windows command line exceeds native limit"))
	}
	cwd, err := windows.UTF16PtrFromString(cmd.Dir)
	if err != nil {
		return rejected(err)
	}
	if err = commandPeekPipe.Find(); err != nil {
		return rejected(err)
	}
	if err = commandIsInJob.Find(); err != nil {
		return rejected(err)
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return rejected(err)
	}
	defer windows.CloseHandle(job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = commandJobProcessLimit
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return rejected(err)
	}
	stdout, err := newCommandPipe(cmd.Stdout)
	if err != nil {
		return rejected(err)
	}
	defer stdout.close()
	stderr, err := newCommandPipe(cmd.Stderr)
	if err != nil {
		return rejected(err)
	}
	defer stderr.close()
	input, err := os.Open(os.DevNull)
	if err != nil {
		return rejected(err)
	}
	defer input.Close()
	// Duplicate only the three stdio handles as inheritable. Job/process
	// handles are never inherited, nor are ambient management handles.
	current := windows.CurrentProcess()
	var handles [3]windows.Handle
	closeInherited := func() {
		for i, h := range handles {
			if h != 0 {
				windows.CloseHandle(h)
				handles[i] = 0
			}
		}
	}
	defer closeInherited()
	for i, h := range []windows.Handle{windows.Handle(input.Fd()), stdout.write, stderr.write} {
		if err = windows.DuplicateHandle(current, h, current, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return rejected(err)
		}
	}
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return rejected(err)
	}
	defer attrs.Delete()
	jobs := [1]windows.Handle{job}
	if err = attrs.Update(commandJobListAttribute, unsafe.Pointer(&jobs[0]), unsafe.Sizeof(jobs)); err != nil {
		return rejected(err)
	}
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return rejected(err)
	}
	info := windows.StartupInfoEx{}
	info.Cb = uint32(unsafe.Sizeof(info))
	info.Flags = windows.STARTF_USESTDHANDLES
	info.StdInput, info.StdOutput, info.StdErr = handles[0], handles[1], handles[2]
	info.ProcThreadAttributeList = attrs.List()
	if err = ctx.Err(); err != nil {
		return rejected(err)
	}
	var proc windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW)
	err = windows.CreateProcess(exe, &args[0], nil, nil, true, flags, nil, cwd, &info.StartupInfo, &proc)
	runtime.KeepAlive(jobs)
	runtime.KeepAlive(handles)
	if err != nil {
		return rejected(err)
	}
	defer windows.CloseHandle(proc.Process)
	defer windows.CloseHandle(proc.Thread)
	closeInherited()
	stdout.closeWrite()
	stderr.closeWrite()
	result := commandCompletion{Started: true, ExitCode: -1}
	// Verify actual job membership while the primary thread is suspended.
	var member uint32
	ok, _, memberErr := commandIsInJob.Call(uintptr(proc.Process), uintptr(job), uintptr(unsafe.Pointer(&member)))
	if ok == 0 || member == 0 {
		// No user code has run, and the exact process handle is still owned.
		killErr := windows.TerminateProcess(proc.Process, 1)
		status, waitErr := windows.WaitForSingleObject(proc.Process, uint32(commandKillGrace.Milliseconds()))
		result.Confirmed = killErr == nil && waitErr == nil && status == windows.WAIT_OBJECT_0
		result.Err = errors.Join(errors.New("Windows command job membership unavailable"), memberErr, killErr, waitErr)
		return result
	}
	if err = ctx.Err(); err == nil {
		var count uint32
		count, err = windows.ResumeThread(proc.Thread)
		if err == nil && count != 1 {
			err = errors.New("unexpected Windows primary thread suspension count")
		}
	}
	// Never resume a process outside the job, never fall back to exec.Start.
	// A cancellation or any transport/spool failure terminates the job.
	if err == nil {
		buf := make([]byte, 64*1024)
		for {
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
			a, ea := stdout.drain(buf)
			b, eb := stderr.drain(buf)
			if err = errors.Join(ea, eb); err != nil {
				break
			}
			delay := uint32(25)
			if a || b {
				delay = 0
			}
			status, e := windows.WaitForSingleObject(proc.Process, delay)
			if e != nil {
				err = e
				break
			}
			if status == windows.WAIT_OBJECT_0 {
				break
			}
			if status != uint32(windows.WAIT_TIMEOUT) {
				err = errors.New("unexpected Windows process wait status")
				break
			}
		}
	}
	familyErr := stopCommandJob(job)
	if familyErr != nil {
		result.Err = errors.Join(errCommandTerminationUnconfirmed, err, familyErr)
		// KILL_ON_JOB_CLOSE is a final containment fallback, not proof.
		return result
	}
	status, waitErr := windows.WaitForSingleObject(proc.Process, uint32(commandKillGrace.Milliseconds()))
	if waitErr != nil || status != windows.WAIT_OBJECT_0 {
		result.Err = errors.Join(errCommandTerminationUnconfirmed, err, waitErr)
		return result
	}
	result.Confirmed = true
	// Preserve buffered output after exit. A writer duplicated outside the
	// job must not keep the runner blocked or create a successful transcript.
	drainErr := drainClosedCommandPipes(stdout, stderr)
	var code uint32
	codeErr := windows.GetExitCodeProcess(proc.Process, &code)
	if codeErr == nil {
		result.ExitCode = int(int32(code))
	}
	result.Err = errors.Join(err, drainErr, codeErr)
	return result
}

func drainClosedCommandPipes(stdout, stderr *commandPipe) error {
	buf := make([]byte, 64*1024)
	deadline := time.Now().Add(commandKillGrace)
	for !stdout.eof || !stderr.eof {
		a, ea := stdout.drain(buf)
		b, eb := stderr.drain(buf)
		if err := errors.Join(ea, eb); err != nil {
			return err
		}
		if stdout.eof && stderr.eof {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("Windows command output incomplete: pipe EOF unconfirmed")
		}
		if !a && !b {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return nil
}

// Use a native directory handle and explicit flush. Unsupported NTFS or
// filter-driver semantics fail closed; no synthetic durability claim.
func syncOwnedJobDir(dir string) error {
	n, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_WRITE_THROUGH, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("invalid Windows spool directory")
	}
	return windows.FlushFileBuffers(h)
}
func publishOwnedJobStatus(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	// No replacement: only the single-use runner may publish once.
	return windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
}
