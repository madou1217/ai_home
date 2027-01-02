package nativeterminal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CloseAccount closes only entries owned by this lifecycle and matching both
// harness and accountRef. Legacy Node windows remain the caller's responsibility.
func CloseAccount(ctx context.Context, home, provider, accountRef string) (CloseResult, error) {
	result := CloseResult{PIDs: []int{}}
	if ctx == nil || !safePart.MatchString(provider) || !accountRefPattern.MatchString(accountRef) {
		return result, ErrInvalid
	}
	entries, err := ListForAccount(home, provider, accountRef)
	if err != nil {
		return result, err
	}
	var problems []error
	for _, entry := range entries {
		if entry.Provider != provider || entry.AccountRef != accountRef {
			continue
		}
		result.Matched++
		mux, muxErr := recordedMux(ctx, entry, os.Environ())
		if muxErr != nil {
			problems = append(problems, muxErr)
			continue
		}
		entry.CloseRequested = true
		if err = writeEntry(ctx, home, entry, false); err != nil {
			problems = append(problems, err)
			continue
		}
		pid := entry.SupervisorPID
		// A stale registry PID must never kill a reused unrelated process. tmux gives
		// the authoritative pane owner. Non-mux processes observe the close record.
		if mux != nil && mux.alive(ctx, entry) {
			livePID := mux.panePID(ctx, entry)
			if livePID > 0 && livePID == pid {
				_ = requestTermination(pid)
			}
		}
		path, _ := entryPath(home, entry.Socket, entry.Session)
		// 给 supervisor 足够的退出 + 共享资源收敛时间；25s 时清理完成前就会
		// 返回 native_terminal_close_incomplete，让整个删除失败一次、重试又成功。
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			current, _, readErr := readEntry(path)
			if os.IsNotExist(readErr) {
				if pid > 0 {
					result.PIDs = append(result.PIDs, pid)
				}
				break
			}
			if readErr != nil {
				problems = append(problems, readErr)
				break
			}
			if current.CleanupError != "" {
				problems = append(problems, errors.New("native_terminal_cleanup_incomplete"))
				break
			}
			if pid == 0 && current.SupervisorPID > 0 {
				pid = current.SupervisorPID
			}
			if pid > 0 && !processAlive(pid) {
				problems = append(problems, errors.New("native_terminal_owner_exited_before_cleanup"))
				break
			}
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
		if _, _, readErr := readEntry(path); !os.IsNotExist(readErr) {
			problems = append(problems, errors.New("native_terminal_close_incomplete"))
			continue
		}
		if mux != nil {
			_ = mux.kill(context.WithoutCancel(ctx), entry)
		}
	}
	problems = append(problems, removeOrphanOwnerRecords(ctx, home, provider, accountRef))
	return result, errors.Join(problems...)
}

// removeOrphanOwnerRecords 删掉没有 canonical 记录的 Go-native sidecar。
//
// sidecar 只是 canonical 记录的私有字段补充：canonical 被会话回收或账号删除清掉后，
// 它既不会出现在 List 里，又会挡住同名会话重新创建（writeEntry 的 create 分支检查
// sidecar 是否存在），还会把已删账号的名字留在注册表目录。这里只清身份自报匹配的
// Go-native 记录；canonical 仍在的交给上面的循环处理，Node 的记录保持不动。
func removeOrphanOwnerRecords(ctx context.Context, home, provider, accountRef string) error {
	dir := filepath.Join(home, "run", "native-terminal-owners")
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var problems []error
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, file.Name())
		raw, err := readRegistryFile(path)
		if err != nil {
			continue
		}
		var entry Entry
		if json.Unmarshal(raw, &entry) != nil ||
			entry.Owner != Owner ||
			entry.Provider != provider ||
			entry.AccountRef != accountRef ||
			!validEntryAddress(entry) ||
			file.Name() != entry.Socket+"--"+entry.Session+".json" {
			continue
		}
		canonical, err := entryPath(home, entry.Socket, entry.Session)
		if err != nil {
			continue
		}
		if _, statErr := os.Lstat(canonical); statErr == nil {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
