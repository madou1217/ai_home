//go:build windows

package workspaceconnector

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

const nativeCommandFamilyProof = true

const commandJobListAttribute = 0x0002000D
const commandJobProcessLimit = 64

var (
	commandKernel     = windows.NewLazySystemDLL("kernel32.dll")
	commandPeekPipe   = commandKernel.NewProc("PeekNamedPipe")
	commandIsInJob    = commandKernel.NewProc("IsProcessInJob")
	commandOpenJob    = commandKernel.NewProc("OpenJobObjectW")
	commandSetLastErr = commandKernel.NewProc("SetLastError")
)

const commandJobObjectQuery = 0x0004

type runnerProcessIdentity struct {
	Version int
	PID     int
	Created uint64
}

func writeRunnerClaim(dir string, protocolVersion int) error {
	if protocolVersion != 1 {
		return durableJobMarker(dir, runnerClaimName, false)
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &kernel, &user); err != nil {
		return err
	}
	created := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	if created == 0 {
		return errors.New("invalid runner process creation time")
	}
	return writeDurableRunnerJSON(dir, runnerClaimName, runnerProcessIdentity{Version: 1, PID: os.Getpid(), Created: created})
}

func readWindowsRunnerIdentity(dir string) (runnerProcessIdentity, error) {
	path := filepath.Join(dir, runnerClaimName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return runnerProcessIdentity{}, errors.New("runner process identity claim is unavailable")
	}
	if err = journal.ValidatePrivateFile(path); err != nil {
		return runnerProcessIdentity{}, err
	}
	raw, err := os.ReadFile(path)
	var identity runnerProcessIdentity
	if err != nil || len(raw) == 0 || len(raw) > 4096 || json.Unmarshal(raw, &identity) != nil || identity.Version != 1 || identity.PID <= 0 || identity.Created == 0 {
		return runnerProcessIdentity{}, errors.New("runner process identity claim is invalid")
	}
	pidPath := filepath.Join(dir, "runner.pid")
	if pidInfo, pidErr := os.Lstat(pidPath); pidErr == nil {
		if !pidInfo.Mode().IsRegular() || journal.ValidatePrivateFile(pidPath) != nil || readRunnerPID(dir) != identity.PID {
			return runnerProcessIdentity{}, errors.New("runner PID marker conflicts with process identity")
		}
	} else if !errors.Is(pidErr, os.ErrNotExist) {
		return runnerProcessIdentity{}, pidErr
	}
	return identity, nil
}

func windowsRunnerExited(dir string, identity runnerProcessIdentity) (bool, error) {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(identity.PID))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(process)
	var creation, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(process, &creation, &exit, &kernel, &user); err != nil {
		return false, err
	}
	current := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	if current != identity.Created {
		return true, nil
	} // PID has been reused by another process.
	wait, err := windows.WaitForSingleObject(process, 0)
	if err != nil {
		return false, err
	}
	if wait == windows.WAIT_OBJECT_0 {
		return true, nil
	}
	if wait == uint32(windows.WAIT_TIMEOUT) {
		return false, nil
	}
	return false, errors.New("unexpected runner process wait state")
}

// terminateWindowsRunner is used only after an explicit interrupt request has
// been durably recorded and the graceful cancellation window has expired.
// The creation-time check prevents a stale PID file from killing a reused PID.
func terminateWindowsRunner(dir string) (bool, error) {
	identity, err := readWindowsRunnerIdentity(dir)
	if err != nil {
		return false, err
	}
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(identity.PID))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(process)
	var creation, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(process, &creation, &exit, &kernel, &user); err != nil {
		return false, err
	}
	current := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	if current != identity.Created {
		return false, nil
	}
	wait, err := windows.WaitForSingleObject(process, 0)
	if err != nil {
		return false, err
	}
	if wait == windows.WAIT_OBJECT_0 {
		return false, nil
	}
	if wait != uint32(windows.WAIT_TIMEOUT) {
		return false, errors.New("unexpected runner process wait state")
	}
	if err = windows.TerminateProcess(process, 1); err != nil {
		// The process may have exited between the wait and TerminateProcess.
		wait, waitErr := windows.WaitForSingleObject(process, uint32(jobInterruptWait.Milliseconds()))
		if waitErr == nil && wait == windows.WAIT_OBJECT_0 {
			return false, nil
		}
		return false, errors.Join(err, waitErr)
	}
	wait, err = windows.WaitForSingleObject(process, uint32(jobInterruptWait.Milliseconds()))
	if err != nil {
		return false, err
	}
	if wait != windows.WAIT_OBJECT_0 {
		return false, errCommandTerminationUnconfirmed
	}
	return true, nil
}

func createNamedCommandJobObject(name string) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	commandSetLastErr.Call(0)
	job, err := windows.CreateJobObject(nil, ptr)
	lastErr := windows.GetLastError()
	if err != nil {
		return 0, err
	}
	if errors.Is(lastErr, windows.ERROR_ALREADY_EXISTS) {
		_ = windows.CloseHandle(job)
		return 0, errors.New("command job object name already exists")
	}
	if lastErr != nil {
		_ = windows.CloseHandle(job)
		return 0, lastErr
	}
	return job, nil
}

func newCommandJobObject(jobID string) (windows.Handle, string, error) {
	if !validJobID(jobID) {
		return 0, "", errors.New("invalid command job identity")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, "", err
	}
	suffix := jobID + "-" + hex.EncodeToString(nonce[:])
	// CreateJobObject reports ERROR_ALREADY_EXISTS through the thread's last
	// error even when it returns a valid handle. Pin the OS thread and clear
	// that slot so an existing object can never be reused accidentally.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	globalName := "Global\\AIH-Workspace-" + suffix
	job, err := createNamedCommandJobObject(globalName)
	if err == nil {
		return job, globalName, nil
	}
	// Non-elevated user sessions lack SeCreateGlobalPrivilege and receive
	// ERROR_ACCESS_DENIED on the Global\ namespace; fall back to Local\.
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		localName := "Local\\AIH-Workspace-" + suffix
		job, localErr := createNamedCommandJobObject(localName)
		if localErr != nil {
			return 0, "", localErr
		}
		return job, localName, nil
	}
	return 0, "", err
}

func validWindowsCommandJobName(jobID, name string) bool {
	for _, prefix := range []string{"Global\\AIH-Workspace-" + jobID + "-", "Local\\AIH-Workspace-" + jobID + "-"} {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		nonce := strings.TrimPrefix(name, prefix)
		if len(nonce) != 32 {
			return false
		}
		for _, c := range nonce {
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return false
			}
		}
		return true
	}
	return false
}

func applyCommandJobUIRestrictions(job windows.Handle) error {
	ui := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{
		UIRestrictionsClass: windows.JOB_OBJECT_UILIMIT_HANDLES |
			windows.JOB_OBJECT_UILIMIT_DESKTOP |
			windows.JOB_OBJECT_UILIMIT_GLOBALATOMS,
	}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectBasicUIRestrictions, uintptr(unsafe.Pointer(&ui)), uint32(unsafe.Sizeof(ui)))
	return err
}

func buildWindowsEnvBlock(env []string) ([]uint16, error) {
	if env == nil {
		return nil, nil
	}
	type envPair struct {
		key   string
		entry string
	}
	dedup := make(map[string]envPair, len(env))
	for _, entry := range env {
		if strings.ContainsRune(entry, 0) {
			return nil, errors.New("Windows command environment contains NUL byte")
		}
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			return nil, errors.New("Windows command environment entry must be KEY=VALUE")
		}
		lowerKey := strings.ToLower(entry[:idx])
		dedup[lowerKey] = envPair{key: lowerKey, entry: entry}
	}
	pairs := make([]envPair, 0, len(dedup))
	for _, p := range dedup {
		pairs = append(pairs, p)
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].key < pairs[j].key
	})
	if len(pairs) == 0 {
		return []uint16{0, 0}, nil
	}
	var block []uint16
	for _, p := range pairs {
		block = append(block, utf16.Encode([]rune(p.entry))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return block, nil
}

func openCommandJobObject(name string) (windows.Handle, bool, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, false, err
	}
	h, _, callErr := commandOpenJob.Call(commandJobObjectQuery, 0, uintptr(unsafe.Pointer(ptr)))
	if h == 0 {
		if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) {
			return 0, false, nil
		}
		if callErr == windows.ERROR_SUCCESS {
			callErr = windows.GetLastError()
		}
		if callErr == windows.ERROR_SUCCESS || callErr == nil {
			callErr = errors.New("OpenJobObjectW failed without an error code")
		}
		return 0, false, callErr
	}
	return windows.Handle(h), true, nil
}

func syncRunnerOutput(path string) (int64, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > jobSpoolBytes {
		return 0, errors.New("invalid runner output spool")
	}
	if err = journal.ValidatePrivateFile(path); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	actual, statErr := f.Stat()
	if statErr != nil || !os.SameFile(info, actual) {
		_ = f.Close()
		return 0, errors.New("runner output spool changed")
	}
	err = errors.Join(f.Sync(), f.Close())
	return info.Size(), err
}

// recoverWindowsRunnerCrash acquires the durable runner lease before examining
// claim and family evidence. KILL_ON_JOB_CLOSE turns runner death into
// kernel-owned family termination; the named Job Object remains queryable
// until its members exit.
func recoverWindowsRunnerCrash(meta jobMeta, dir string) (bool, bool, error) {
	if meta.Backend != "" || meta.RunnerProtocolVersion != 1 || (!validJobID(meta.ID)) {
		return false, false, nil
	}
	if status, found := readJSONStatus(filepath.Join(dir, "status.json")); found {
		if !confirmedRunnerJobStatus(meta, status) || syncOwnedJobDir(dir) != nil {
			return false, false, errors.New("runner terminal receipt is not durable")
		}
		return false, false, nil
	}
	release, err := acquireRunnerLease(dir, true)
	if errors.Is(err, errRunnerLeaseHeld) {
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	defer release()
	claim := filepath.Join(dir, runnerClaimName)
	info, err := os.Lstat(claim)
	if errors.Is(err, os.ErrNotExist) {
		if _, evidenceErr := os.Lstat(filepath.Join(dir, "runner.family.json")); !errors.Is(evidenceErr, os.ErrNotExist) {
			return false, false, errors.New("runner family exists without admission claim")
		}
		heartbeatPath := filepath.Join(dir, "heartbeat")
		heartbeat, heartbeatErr := os.Lstat(heartbeatPath)
		if heartbeatErr != nil || !heartbeat.Mode().IsRegular() || heartbeat.Size() != 0 || journal.ValidatePrivateFile(heartbeatPath) != nil {
			return false, false, errors.New("runner startup heartbeat is invalid")
		}
		if time.Since(heartbeat.ModTime()) >= jobHeartbeat {
			recovered, recoverErr := recoverNativeNoLaunch(meta, dir, true)
			return recovered, false, recoverErr
		}
		return false, false, nil // Runner may still be pending OS scheduling.
	}
	if err != nil {
		return false, false, err
	}
	if info.IsDir() {
		return false, false, nil // The no-launch cancellation fence owns this path.
	}
	if !info.Mode().IsRegular() {
		return false, false, errors.New("invalid runner admission claim")
	}
	identity, identityErr := readWindowsRunnerIdentity(dir)
	if identityErr != nil {
		return false, false, identityErr
	}
	exited, err := windowsRunnerExited(dir, identity)
	if err != nil {
		return false, false, err
	}
	if !exited {
		return false, true, nil
	}
	familyPath := filepath.Join(dir, "runner.family.json")
	family, familyErr := os.Lstat(familyPath)
	launched := familyErr == nil
	if familyErr != nil && !errors.Is(familyErr, os.ErrNotExist) {
		return false, false, familyErr
	}
	if launched {
		if !family.Mode().IsRegular() || journal.ValidatePrivateFile(familyPath) != nil {
			return false, false, errors.New("invalid runner family record")
		}
		var record runnerFamilyRecord
		raw, readErr := os.ReadFile(familyPath)
		if readErr != nil || len(raw) == 0 || len(raw) > 4096 || json.Unmarshal(raw, &record) != nil || record.Version != 1 || record.Policy != "kill-on-job-close" ||
			!validWindowsCommandJobName(meta.ID, record.Name) {
			return false, false, errors.New("runner family identity is invalid")
		}
		job, exists, openErr := openCommandJobObject(record.Name)
		if openErr != nil {
			return false, false, openErr
		}
		if exists {
			defer windows.CloseHandle(job)
			deadline := time.Now().Add(jobInterruptWait)
			for {
				empty, queryErr := commandJobEmpty(job)
				if queryErr != nil {
					return false, false, queryErr
				}
				if empty {
					break
				}
				if !time.Now().Before(deadline) {
					return false, false, errCommandTerminationUnconfirmed
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
	}
	stdoutBytes, err := syncRunnerOutput(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return false, false, err
	}
	stderrBytes, err := syncRunnerOutput(filepath.Join(dir, "stderr.log"))
	if err != nil {
		return false, false, err
	}
	state := remoteconnector.JobFailed
	cancelled, cancelErr := structuredCancellation(dir)
	if cancelErr != nil {
		return false, false, cancelErr
	}
	if cancelled {
		state = remoteconnector.JobInterrupted
	}
	status := jobStatus{FamilyConfirmed: true, State: state, ExitCode: -1, StartedAt: meta.CreatedAt,
		EndedAt: max(meta.CreatedAt, time.Now().UnixMilli()), StdoutBytes: stdoutBytes, StderrBytes: stderrBytes,
		StdoutTruncated: launched || stdoutBytes > 0, StderrTruncated: launched || stderrBytes > 0}
	if err = publishStructuredStatus(dir, status); err != nil {
		existing, ok := readJSONStatus(filepath.Join(dir, "status.json"))
		if !ok || existing != status || !confirmedRunnerJobStatus(meta, existing) {
			return false, false, err
		}
	}
	return true, false, nil
}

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
	return runCommandProcessWithFamily(ctx, cmd, "", "")
}

func runJobCommandProcess(ctx context.Context, cmd *exec.Cmd, jobID, dir string) commandCompletion {
	return runCommandProcessWithFamily(ctx, cmd, jobID, dir)
}

func runCommandProcessWithFamily(ctx context.Context, cmd *exec.Cmd, jobID, dir string) commandCompletion {
	rejected := func(err error) commandCompletion { return commandCompletion{Confirmed: true, ExitCode: -1, Err: err} }
	if err := ctx.Err(); err != nil {
		return rejected(err)
	}
	if cmd == nil || cmd.Stdin != nil || cmd.SysProcAttr != nil {
		return rejected(errors.New("unsupported Windows command launch configuration"))
	}
	envBlock, err := buildWindowsEnvBlock(cmd.Env)
	if err != nil {
		return rejected(err)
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
	var job windows.Handle
	jobName := ""
	if jobID != "" {
		job, jobName, err = newCommandJobObject(jobID)
	} else {
		job, err = windows.CreateJobObject(nil, nil)
	}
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
	if err = applyCommandJobUIRestrictions(job); err != nil {
		return rejected(err)
	}
	if jobID != "" {
		if err = writeRunnerFamilyRecord(dir, runnerFamilyRecord{Version: 1, Name: jobName, Policy: "kill-on-job-close"}); err != nil {
			return rejected(err)
		}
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
	var envPtr *uint16
	if len(envBlock) > 0 {
		flags |= windows.CREATE_UNICODE_ENVIRONMENT
		envPtr = &envBlock[0]
	}
	err = windows.CreateProcess(exe, &args[0], nil, nil, true, flags, envPtr, cwd, &info.StartupInfo, &proc)
	runtime.KeepAlive(envBlock)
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

func runnerProtocolVersionForBackend(string) int { return 1 }
func preflightLinuxRunnerCgroup() error {
	return errors.New("Linux cgroup backend is unavailable on Windows")
}
