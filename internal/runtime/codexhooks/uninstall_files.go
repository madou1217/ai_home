package codexhooks

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
	"github.com/madou1217/ai_home/internal/runtime/fileexchange"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
)

// Unlike best-effort installation discovery, uninstall must not interpret
// an unreadable extension directory as an empty one.
func hookDirectory(path string) ([]os.DirEntry, error) {
	real, err := installpath.Resolve(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || real != path {
		return nil, fmt.Errorf("无法安全核对 VS Code 扩展目录：%s", path)
	}
	return os.ReadDir(path)
}

type hookFile struct {
	path string
	info os.FileInfo
	body string
}

func ownedHookFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !privateHookFile(path, info) {
		return nil, fmt.Errorf("文件类型、权限或所有者不可信：%s", path)
	}
	if real, err := installpath.Resolve(path); err != nil || real != path {
		return nil, fmt.Errorf("Codex Hook 路径包含链接：%s", path)
	}
	return info, nil
}

func (p *hookRemoval) inspect(path, marker string) (hookFile, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return hookFile{}, nil
	}
	if err != nil {
		return hookFile{}, err
	}
	bound := path == p.cliLauncher || path == p.desktopLauncher || path == p.cli.TargetBinaryPath || path == p.desktop.TargetBinaryPath
	// PATH often contains third-party symlinks. Do not dereference them,
	// or an intervening directory symlink, as uninstall candidates.
	real, err := installpath.Resolve(path)
	if !info.Mode().IsRegular() || err != nil || real != path || !p.inHome(path) {
		if bound || real == p.cliLauncher || real == p.desktopLauncher {
			return hookFile{}, fmt.Errorf("Codex Hook 入口已变为链接或非常规文件：%s", path)
		}
		return hookFile{}, nil
	}
	prefix, err := readFilePrefix(path, maxMarkerProbeBytes)
	if err != nil {
		return hookFile{}, err
	}
	body := string(prefix)
	if !strings.Contains(body, marker) && !(strings.Contains(body, p.home) && (strings.Contains(body, "__codex-") || strings.Contains(body, "AIH_GO_CLI"))) {
		return hookFile{}, nil // genuinely unwrapped or replaced by the vendor
	}
	current, err := ownedHookFile(path)
	if err != nil || !os.SameFile(info, current) || info.Size() != int64(len(prefix)) ||
		runtime.GOOS != "windows" && info.Mode().Perm() != 0755 {
		return hookFile{}, fmt.Errorf("无法核对 Codex 包装器：%s", path)
	}
	return hookFile{path, info, body}, nil
}

func (f hookFile) matches(path string) bool {
	info, err := ownedHookFile(path)
	if err != nil || !os.SameFile(info, f.info) || info.Mode() != f.info.Mode() || info.Size() != int64(len(f.body)) {
		return false
	}
	b, err := readFilePrefix(path, maxMarkerProbeBytes)
	return err == nil && string(b) == f.body
}

type hookBackup struct {
	path   string
	info   os.FileInfo
	digest [sha256.Size]byte
}

// Snapshot the exact adjacent backup, not an executable chosen from PATH or
// from a mutable state field. Older hooks did not store a content digest.
func (p *hookRemoval) restore(f hookFile, aliasTarget *hookFile) error {
	path := BuildBackupPath(f.path)
	info, err := ownedHookFile(path)
	if err != nil || info.Size() < 8 || info.Size() > 1<<30 || !backupPredatesHook(path, info, f.info) ||
		os.SameFile(info, f.info) || runtime.GOOS != "windows" && info.Mode().Perm()&0100 == 0 {
		return fmt.Errorf("Codex 原件缺失、已变化或不可执行，请手动恢复：%s", path)
	}
	if f.path == p.desktop.TargetBinaryPath && p.desktop.UpstreamFingerprint != nil &&
		!sameFingerprint(p.desktop.UpstreamFingerprint, readFileFingerprint(path)) {
		return fmt.Errorf("Codex Desktop 原件指纹不匹配：%s", path)
	}
	isCLI := aliasTarget != nil || HasCLIWrapperMarkerLine(f.body)
	if !codexruntime.NativeExecutable(path) && !(isCLI && standaloneScript(path, info)) {
		return fmt.Errorf("Codex 原件不是可识别的独立入口：%s", path)
	}
	backup := hookBackup{path: path, info: info}
	backup.digest, err = backup.copyTo(io.Discard)
	if err != nil {
		return err
	}
	p.steps = append(p.steps, UninstallStep{"恢复 Codex 入口 " + f.path + "（保留原件 " + path + "）", func() error {
		if aliasTarget != nil && !aliasTarget.matches(aliasTarget.path) {
			return fmt.Errorf("Codex 别名目标已变化：%s", f.path)
		}
		return f.retire(&backup)
	}})
	return nil
}

func standaloneScript(path string, info os.FileInfo) bool {
	// Do not restore a truncated script or another AIH redirect. A native
	// Desktop or extension payload must not be replaced by a shell script.
	if info.Size() > configsnapshot.MaxBytes {
		return false
	}
	data, err := readFilePrefix(path, configsnapshot.MaxBytes)
	if err != nil || int64(len(data)) != info.Size() || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	text := strings.ToLower(string(data))
	if strings.Contains(text, "aih-codex-") || strings.Contains(text, "__codex-") || strings.Contains(text, "aih_go_cli") || strings.Contains(text, "aih-go") {
		return false
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".cmd", ".bat":
			return strings.HasPrefix(text, "@echo ") || strings.HasPrefix(text, "@if ")
		case ".ps1":
			return strings.HasPrefix(text, "#!") || strings.Contains(text, "$basedir")
		}
	}
	return strings.HasPrefix(text, "#!/") && strings.Contains(text, "\n")
}

func (b hookBackup) unchanged(info os.FileInfo) bool {
	return os.SameFile(info, b.info) && info.Mode() == b.info.Mode() && info.Size() == b.info.Size() && info.ModTime().Equal(b.info.ModTime())
}

func (b hookBackup) copyTo(dst io.Writer) (sum [sha256.Size]byte, err error) {
	if info, err := ownedHookFile(b.path); err != nil || !b.unchanged(info) {
		return sum, fmt.Errorf("Codex 备份已变化：%s", b.path)
	}
	in, err := os.Open(b.path)
	if err != nil {
		return sum, err
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil || !b.unchanged(info) {
		return sum, fmt.Errorf("Codex 备份已变化：%s", b.path)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(in, b.info.Size()+1))
	if err != nil {
		return sum, err
	}
	if info, err := ownedHookFile(b.path); err != nil || !b.unchanged(info) || n != info.Size() {
		return sum, fmt.Errorf("Codex 备份已变化：%s", b.path)
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func (b hookBackup) stage(path string) (os.FileInfo, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sum, err := b.copyTo(file)
	if err != nil || sum != b.digest {
		return nil, fmt.Errorf("Codex 备份内容已变化：%s", b.path)
	}
	if err = file.Chmod(b.info.Mode().Perm()); err != nil {
		return nil, err
	}
	if err = file.Sync(); err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	return info, file.Close()
}

// Never overwrite an unknown file. Exchange keeps a concurrent installer's
// displaced inode available for recovery. The original backup is never moved.
func (f hookFile) retire(backup *hookBackup) error {
	if !f.matches(f.path) {
		return fmt.Errorf("Codex 包装器已变化：%s", f.path)
	}
	dir, err := os.MkdirTemp(filepath.Dir(f.path), ".aih-restore-")
	if err != nil {
		return err
	}
	defer os.Remove(dir) // only if empty
	stage := filepath.Join(dir, "entry")
	var prepared os.FileInfo
	displaced := stage
	if backup == nil {
		if !f.matches(f.path) {
			return fmt.Errorf("Codex 启动器已变化：%s", f.path)
		}
		err = fileexchange.MoveAside(f.path, stage)
	} else {
		prepared, err = backup.stage(stage)
		if err != nil {
			return fmt.Errorf("暂存 Codex 原件失败，请核对 %s：%w", dir, err)
		}
		if !f.matches(f.path) {
			return fmt.Errorf("Codex 入口已变化，保留恢复副本：%s", stage)
		}
		displaced, err = fileexchange.Exchange(stage, f.path)
	}
	if err != nil {
		if displaced != "" && displaced != stage {
			// Windows may have completed only the first no-replace move.
			_ = fileexchange.MoveAside(displaced, f.path)
		}
		return fmt.Errorf("无法安全移除包装器，请核对 %s：%w", dir, err)
	}
	current, statErr := os.Lstat(f.path)
	if !f.matches(displaced) {
		// The last instant before publication was won by another writer.
		// Put its entry back only when our own output still occupies the slot.
		if backup == nil && os.IsNotExist(statErr) {
			_ = fileexchange.MoveAside(displaced, f.path)
		} else if backup != nil && statErr == nil && os.SameFile(prepared, current) {
			_, _ = fileexchange.Exchange(displaced, f.path)
		}
		return fmt.Errorf("Codex 入口发生并发修改，请核对 %s 和 %s", f.path, dir)
	}
	if backup == nil && !os.IsNotExist(statErr) || backup != nil && (statErr != nil || !os.SameFile(prepared, current)) {
		return fmt.Errorf("Codex 入口发生并发修改，已保留现场：%s", dir)
	}
	if err := os.Remove(displaced); err != nil {
		return fmt.Errorf("已还原入口，请核对残留包装器 %s：%w", displaced, err)
	}
	return nil
}
