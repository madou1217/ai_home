//go:build linux

package workspaceconnector

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"golang.org/x/sys/unix"
)

const linuxCgroupRootEnv = "AIH_RUNNER_CGROUP_ROOT"
const linuxCgroupPidsMaxEnv = "AIH_RUNNER_CGROUP_PIDS_MAX"
const linuxCgroupMemoryMaxEnv = "AIH_RUNNER_CGROUP_MEMORY_MAX"
const defaultLinuxCgroupPidsMax = 256
const linuxCgroup2Magic = 0x63677270

type linuxRunnerIdentity struct {
	Version    int
	PID        int
	StartTicks uint64
	BootID     string
}
type linuxJobCgroup struct {
	path   string
	record runnerFamilyRecord
}

func runnerProtocolVersionForBackend(backend string) int {
	if backend == "" {
		return 2
	}
	return 1
}

func linuxBootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(raw))
	if len(v) != 36 {
		return ""
	}
	return v
}

func linuxStartTicks(pid int) (uint64, byte, error) {
	if pid <= 0 {
		return 0, 0, fs.ErrInvalid
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, 0, err
	}
	end := strings.LastIndexByte(string(raw), ')')
	if end < 0 || end+2 >= len(raw) {
		return 0, 0, errors.New("malformed Linux process stat")
	}
	fields := strings.Fields(string(raw[end+1:]))
	if len(fields) <= 19 || len(fields[0]) != 1 {
		return 0, 0, errors.New("incomplete Linux process stat")
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || ticks == 0 {
		return 0, 0, errors.New("invalid Linux process start ticks")
	}
	return ticks, fields[0][0], nil
}

func readLinuxRunnerIdentity(dir string) (linuxRunnerIdentity, error) {
	path := filepath.Join(dir, runnerClaimName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || journal.ValidatePrivateFile(path) != nil {
		return linuxRunnerIdentity{}, errors.New("Linux runner identity claim unavailable")
	}
	raw, err := os.ReadFile(path)
	var id linuxRunnerIdentity
	if err != nil || len(raw) == 0 || len(raw) > 4096 || json.Unmarshal(raw, &id) != nil || id.Version != 2 || id.PID <= 0 || id.StartTicks == 0 || len(id.BootID) != 36 {
		return linuxRunnerIdentity{}, errors.New("Linux runner identity claim invalid")
	}
	pidPath := filepath.Join(dir, "runner.pid")
	if pidInfo, pidErr := os.Lstat(pidPath); pidErr == nil {
		if !pidInfo.Mode().IsRegular() || journal.ValidatePrivateFile(pidPath) != nil || readRunnerPID(dir) != id.PID {
			return linuxRunnerIdentity{}, errors.New("Linux runner PID marker conflicts with identity")
		}
	} else if !errors.Is(pidErr, fs.ErrNotExist) {
		return linuxRunnerIdentity{}, pidErr
	}
	return id, nil
}

func linuxRunnerExited(id linuxRunnerIdentity) (bool, error) {
	currentBoot := linuxBootID()
	if currentBoot == "" {
		return false, errors.New("Linux boot identity unavailable")
	}
	if currentBoot != id.BootID {
		return true, nil
	}
	ticks, state, err := linuxStartTicks(id.PID)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if ticks != id.StartTicks {
		return true, nil
	}
	return state == 'Z' || state == 'X', nil
}

func discoverLinuxRunnerCgroupRoot() (string, error) {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) != 3 || fields[0] != "0" || fields[1] != "" {
			continue
		}
		rel := strings.TrimPrefix(fields[2], "/")
		if rel == "" {
			return "/sys/fs/cgroup", nil
		}
		return filepath.Join("/sys/fs/cgroup", filepath.FromSlash(rel)), nil
	}
	return "", errors.New("current process has no unified cgroup-v2 membership")
}

func validateLinuxRunnerCgroupRoot(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("Linux cgroup root is empty")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || resolved != abs {
		return "", errors.New("Linux cgroup root must be canonical and contain no symlink")
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("Linux cgroup root is not a real directory")
	}
	var st unix.Statfs_t
	if err = unix.Statfs(abs, &st); err != nil || uint64(st.Type) != linuxCgroup2Magic {
		return "", errors.New("Linux runner requires a cgroup-v2 filesystem")
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0 {
		return "", errors.New("Linux cgroup root must be delegated privately to the runner user")
	}
	return abs, nil
}

func linuxRunnerCgroupRoot() (string, error) {
	raw := strings.TrimSpace(os.Getenv(linuxCgroupRootEnv))
	if raw == "" {
		discovered, err := discoverLinuxRunnerCgroupRoot()
		if err != nil {
			return "", err
		}
		raw = discovered
	}
	return validateLinuxRunnerCgroupRoot(raw)
}

func preflightLinuxRunnerCgroup() (retErr error) {
	root, err := linuxRunnerCgroupRoot()
	if err != nil {
		return err
	}
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	path := filepath.Join(root, ".aih-preflight-"+hex.EncodeToString(nonce[:]))
	if err = os.Mkdir(path, 0700); err != nil {
		return errors.Join(errors.New("cannot create delegated Linux job cgroup"), err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return errors.Join(errors.New("created Linux preflight cgroup cannot be inspected"), errCommandTerminationUnconfirmed, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.Join(errors.New("Linux preflight cgroup identity unavailable"), errCommandTerminationUnconfirmed)
	}
	identity := runnerFamilyRecord{Device: uint64(st.Dev), Inode: st.Ino}
	defer func() {
		verifyErr := linuxVerifyCgroupIdentity(path, identity)
		if verifyErr != nil {
			retErr = errors.Join(retErr, errCommandTerminationUnconfirmed, verifyErr)
			return
		}
		populated, popErr := linuxCgroupPopulated(path)
		if popErr != nil || populated {
			retErr = errors.Join(retErr, errCommandTerminationUnconfirmed, popErr)
			return
		}
		retErr = errors.Join(retErr, os.Remove(path))
	}()
	pinned, err := openLinuxOwnedCgroup(path, identity)
	if err != nil {
		return err
	}
	defer pinned.Close()
	if err = writePinnedCgroupControl(pinned, "cgroup.kill", "1\n"); err != nil {
		return errors.Join(errors.New("Linux cgroup.kill is not writable"), err)
	}
	f, err := linuxCgroupControlAt(pinned, "cgroup.procs", unix.O_WRONLY)
	if err != nil {
		return errors.Join(errors.New("Linux cgroup.procs is not writable"), err)
	}
	if err = f.Close(); err != nil {
		return err
	}
	gateRead, gateWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	probe := exec.Command("/bin/sh", "-c", "IFS= read -r _ <&3 || exit 125")
	probe.ExtraFiles = []*os.File{gateRead}
	probe.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err = probe.Start(); err != nil {
		_ = gateRead.Close()
		_ = gateWrite.Close()
		return errors.Join(errors.New("Linux gated cgroup probe could not start"), err)
	}
	_ = gateRead.Close()
	if err = linuxAttachProcessToPinnedCgroup(probe.Process.Pid, pinned, path, identity); err != nil {
		_ = gateWrite.Close()
		_ = probe.Process.Kill()
		return errors.Join(errors.New("Linux delegated cgroup cannot admit a gated process"), err, probe.Wait())
	}
	if _, err = gateWrite.Write([]byte("\n")); err != nil {
		_ = gateWrite.Close()
		_ = probe.Process.Kill()
		return errors.Join(err, probe.Wait())
	}
	if err = gateWrite.Close(); err != nil {
		_ = probe.Process.Kill()
		return errors.Join(err, probe.Wait())
	}
	if err = probe.Wait(); err != nil {
		return errors.Join(errors.New("Linux gated cgroup probe did not exit cleanly"), err)
	}
	if populated, e := linuxCgroupPopulatedAt(pinned); e != nil || populated {
		return errors.Join(errors.New("Linux cgroup preflight did not retire"), e)
	}
	return nil
}

// linuxAttachProcessToPinnedCgroup moves a gated helper into a delegated cgroup
// before the command gate is released. Unlike clone3(CLONE_INTO_CGROUP), this
// works on kernels or sandboxes that allow cgroup.procs writes but kill or
// reject CLONE_INTO_CGROUP. The child can execute only the shell's blocking
// read until its PID is confirmed inside the exact cgroup.
func linuxAttachProcessToPinnedCgroup(pid int, cgroupDir *os.File, cgroupPath string, identity runnerFamilyRecord) error {
	before, state, err := linuxStartTicks(pid)
	if err != nil || state == 'Z' || state == 'X' {
		return errors.Join(errors.New("Linux gated process is not alive"), err)
	}
	control, err := linuxCgroupControlAt(cgroupDir, "cgroup.procs", unix.O_WRONLY)
	if err != nil {
		return err
	}
	value := strconv.Itoa(pid) + "\n"
	n, writeErr := control.Write([]byte(value))
	if writeErr == nil && n != len(value) {
		writeErr = io.ErrShortWrite
	}
	if err = errors.Join(writeErr, control.Close()); err != nil {
		return err
	}
	after, state, err := linuxStartTicks(pid)
	if err != nil || after != before || state == 'Z' || state == 'X' {
		return errors.Join(errors.New("Linux gated process identity changed during cgroup admission"), err)
	}
	inCgroup, err := linuxProcessInCgroup(pid, cgroupPath)
	if err != nil {
		return err
	}
	if !inCgroup {
		return errors.New("Linux gated process was not admitted to the requested cgroup")
	}
	populated, err := linuxCgroupPopulatedAt(cgroupDir)
	if err != nil || !populated {
		return errors.Join(errors.New("Linux pinned cgroup does not contain the gated process"), err)
	}
	if err = linuxVerifyCgroupIdentity(cgroupPath, identity); err != nil {
		return err
	}
	return nil
}

func linuxProcessInCgroup(pid int, cgroupPath string) (bool, error) {
	rel, err := filepath.Rel("/sys/fs/cgroup", filepath.Clean(cgroupPath))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false, errors.New("Linux cgroup path is outside the unified hierarchy")
	}
	want := "/" + filepath.ToSlash(rel)
	if rel == "." {
		want = "/"
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) == 3 && fields[0] == "0" && fields[1] == "" {
			return filepath.Clean(fields[2]) == filepath.Clean(want), nil
		}
	}
	return false, errors.New("process has no unified cgroup membership")
}

func writeCgroupControl(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	n, werr := f.Write([]byte(value))
	if werr == nil && n != len(value) {
		werr = errors.New("short cgroup control write")
	}
	return errors.Join(werr, f.Close())
}

func linuxCgroupPopulated(path string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join(path, "cgroup.events"))
	if err != nil {
		return false, err
	}
	return parseLinuxCgroupEvents(raw)
}

func parseLinuxCgroupEvents(raw []byte) (bool, error) {
	found := false
	var populated bool
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "populated" {
			continue
		}
		if found || len(fields) != 2 || (fields[1] != "0" && fields[1] != "1") {
			return false, errors.New("malformed cgroup populated state")
		}
		found = true
		populated = fields[1] == "1"
	}
	if !found {
		return false, errors.New("cgroup.events lacks populated state")
	}
	return populated, nil
}

func linuxCgroupRecordPath(record runnerFamilyRecord) (string, error) {
	configured := strings.TrimSpace(os.Getenv(linuxCgroupRootEnv))
	var root string
	var err error
	if configured != "" {
		root, err = linuxRunnerCgroupRoot()
	} else {
		root, err = validateLinuxRunnerCgroupRoot(record.Root)
	}
	if err != nil {
		return "", err
	}
	if root != record.Root {
		return "", errors.New("Linux cgroup root changed since launch")
	}
	if filepath.Base(record.Name) != record.Name || !strings.HasPrefix(record.Name, "aih-") {
		return "", errors.New("invalid Linux cgroup name")
	}
	suffix := record.Name[strings.LastIndex(record.Name, "-")+1:]
	if len(suffix) != 32 {
		return "", errors.New("invalid Linux cgroup nonce")
	}
	for _, c := range suffix {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", errors.New("invalid Linux cgroup nonce")
		}
	}
	return filepath.Join(root, record.Name), nil
}

func linuxVerifyCgroupIdentity(path string, record runnerFamilyRecord) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Linux job cgroup is unavailable")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || uint64(st.Dev) != record.Device || st.Ino != record.Inode {
		return errors.New("Linux job cgroup identity changed")
	}
	return nil
}

// Pin the directory itself, not a pathname that can be substituted between
// validation and a control-file write. All destructive controls use openat.
func openLinuxOwnedCgroup(path string, record runnerFamilyRecord) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	var fsst unix.Statfs_t
	if err = unix.Fstat(fd, &st); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err = unix.Fstatfs(fd, &fsst); err != nil {
		_ = f.Close()
		return nil, err
	}
	if uint64(fsst.Type) != linuxCgroup2Magic || uint64(st.Dev) != record.Device || st.Ino != record.Inode {
		_ = f.Close()
		return nil, errors.New("Linux job cgroup handle identity changed")
	}
	return f, nil
}

func linuxCgroupControlAt(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func writePinnedCgroupControl(dir *os.File, name, value string) error {
	f, err := linuxCgroupControlAt(dir, name, unix.O_WRONLY)
	if err != nil {
		return err
	}
	n, werr := f.Write([]byte(value))
	if werr == nil && n != len(value) {
		werr = io.ErrShortWrite
	}
	return errors.Join(werr, f.Close())
}

// applyLinuxCgroupResourceLimits writes safe default resource caps into a
// per-job cgroup. Controllers that are not delegated or enabled in the parent
// cgroup.subtree_control are skipped best-effort so job admission never fails.
func applyLinuxCgroupResourceLimits(dir *os.File) {
	if dir == nil {
		return
	}
	pidsMax := defaultLinuxCgroupPidsMax
	if raw := strings.TrimSpace(os.Getenv(linuxCgroupPidsMaxEnv)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			pidsMax = parsed
		}
	}
	_ = writePinnedCgroupControl(dir, "pids.max", strconv.Itoa(pidsMax)+"\n")

	if raw := strings.TrimSpace(os.Getenv(linuxCgroupMemoryMaxEnv)); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			_ = writePinnedCgroupControl(dir, "memory.max", strconv.FormatInt(parsed, 10)+"\n")
		}
	}
}

func linuxCgroupPopulatedAt(dir *os.File) (bool, error) {
	f, err := linuxCgroupControlAt(dir, "cgroup.events", unix.O_RDONLY)
	if err != nil {
		return false, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	err = errors.Join(err, f.Close())
	if err != nil {
		return false, err
	}
	if len(raw) > 4096 {
		return false, errors.New("oversized cgroup.events")
	}
	return parseLinuxCgroupEvents(raw)
}

func linuxKillPinnedCgroup(dir *os.File, timeout time.Duration) error {
	populated, err := linuxCgroupPopulatedAt(dir)
	if err != nil || !populated {
		return err
	}
	f, err := linuxCgroupControlAt(dir, "cgroup.kill", unix.O_WRONLY)
	if err != nil {
		return err
	}
	n, werr := f.Write([]byte("1\n"))
	if werr == nil && n != 2 {
		werr = io.ErrShortWrite
	}
	if err = errors.Join(werr, f.Close()); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		populated, err = linuxCgroupPopulatedAt(dir)
		if err != nil || !populated {
			return err
		}
		if !time.Now().Before(deadline) {
			return errCommandTerminationUnconfirmed
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func linuxKillOwnedCgroup(path string, record runnerFamilyRecord, timeout time.Duration) error {
	dir, err := openLinuxOwnedCgroup(path, record)
	if err != nil {
		return err
	}
	defer dir.Close()
	return linuxKillPinnedCgroup(dir, timeout)
}

func linuxKillCgroup(path string, timeout time.Duration) error {
	populated, err := linuxCgroupPopulated(path)
	if err != nil {
		return err
	}
	if !populated {
		return nil
	}
	if err = writeCgroupControl(filepath.Join(path, "cgroup.kill"), "1\n"); err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		populated, err = linuxCgroupPopulated(path)
		if err != nil {
			return err
		}
		if !populated {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errCommandTerminationUnconfirmed
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func replaceDurableRunnerJSON(dir, name string, value any) error {
	if filepath.Base(name) != name || name == "." || name == ".." {
		return fs.ErrInvalid
	}
	path := filepath.Join(dir, name)
	if err := journal.ValidatePrivateFile(path); err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".runner-family-")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if err = f.Chmod(0600); err != nil {
		return errors.Join(err, f.Close())
	}
	n, werr := f.Write(raw)
	if werr != nil || n != len(raw) {
		return errors.Join(werr, f.Close(), errors.New("short Linux family receipt write"))
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(temp, path); err != nil {
		return err
	}
	if err = syncOwnedJobDir(dir); err != nil {
		return err
	}
	return journal.ValidatePrivateFile(path)
}

func createLinuxJobCgroup(dir, jobID string) (linuxJobCgroup, error) {
	var out linuxJobCgroup
	root, err := linuxRunnerCgroupRoot()
	if err != nil {
		return out, err
	}
	boot := linuxBootID()
	if boot == "" {
		return out, errors.New("Linux boot identity unavailable")
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return out, err
	}
	name := "aih-" + jobID + "-" + hex.EncodeToString(nonce[:])
	record := runnerFamilyRecord{Version: 2, Name: name, Policy: "cgroup-v2-kill", Backend: "cgroup-v2", Root: root, BootID: boot, Phase: "reserved"}
	if err = writeDurableRunnerJSON(dir, "runner.family.json", record); err != nil {
		return out, err
	}
	path := filepath.Join(root, name)
	if err = os.Mkdir(path, 0700); err != nil {
		return out, err
	}
	removeUnlaunched := func(cause error) (linuxJobCgroup, error) {
		if record.Device == 0 || record.Inode == 0 {
			return out, errors.Join(cause, errCommandTerminationUnconfirmed)
		}
		if verifyErr := linuxVerifyCgroupIdentity(path, record); verifyErr != nil {
			return out, errors.Join(cause, errCommandTerminationUnconfirmed, verifyErr)
		}
		populated, populatedErr := linuxCgroupPopulated(path)
		if populatedErr != nil || populated {
			return out, errors.Join(cause, errCommandTerminationUnconfirmed, populatedErr)
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return out, errors.Join(cause, errCommandTerminationUnconfirmed, removeErr)
		}
		return out, cause
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return out, errors.Join(errors.New("created Linux cgroup cannot be inspected"), errCommandTerminationUnconfirmed, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return removeUnlaunched(errors.New("Linux cgroup identity unavailable"))
	}
	record.Device = uint64(st.Dev)
	record.Inode = st.Ino
	record.Phase = "prepared"
	if err = replaceDurableRunnerJSON(dir, "runner.family.json", record); err != nil {
		return removeUnlaunched(err)
	}
	for _, file := range []string{"cgroup.kill", "cgroup.procs", "cgroup.events"} {
		if _, err = os.Stat(filepath.Join(path, file)); err != nil {
			return removeUnlaunched(err)
		}
	}
	if pinned, pinErr := openLinuxOwnedCgroup(path, record); pinErr == nil {
		applyLinuxCgroupResourceLimits(pinned)
		_ = pinned.Close()
	}
	return linuxJobCgroup{path: path, record: record}, nil
}

func finishLinuxJobCgroup(dir string, cgroup linuxJobCgroup) error {
	if err := linuxVerifyCgroupIdentity(cgroup.path, cgroup.record); err != nil {
		return err
	}
	if err := linuxKillOwnedCgroup(cgroup.path, cgroup.record, commandKillGrace); err != nil {
		return err
	}
	cgroup.record.Phase = "closed"
	if err := replaceDurableRunnerJSON(dir, "runner.family.json", cgroup.record); err != nil {
		return err
	}
	if err := linuxVerifyCgroupIdentity(cgroup.path, cgroup.record); err != nil {
		return err
	}
	return os.Remove(cgroup.path)
}
