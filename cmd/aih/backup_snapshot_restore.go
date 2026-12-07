package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/drbackup"
)

const restoreSnapshotUsage = "aih backup restore-snapshot --dir <dir> [--target-home <aiHome> | --target <aiHome>] [--dry-run] [--json]"

type snapshotRestoreOptions struct {
	dir, target  string
	dryRun, json bool
}

func parseSnapshotRestoreOptions(args []string) (snapshotRestoreOptions, error) {
	var opts snapshotRestoreOptions
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		flag, value, assigned := strings.Cut(token, "=")
		switch {
		case token == "--dry-run":
			opts.dryRun = true
		case token == "--json":
			opts.json = true
		case flag == "--dir" || flag == "--target" || flag == "--target-home":
			if !assigned && i+1 < len(args) {
				i++
				value = args[i]
			}
			value = strings.TrimSpace(value)
			if value == "" || strings.HasPrefix(value, "--") {
				return opts, fmt.Errorf("%s 需要一个路径", flag)
			}
			path := &opts.target
			if flag == "--dir" {
				path = &opts.dir
			}
			if *path != "" {
				return opts, fmt.Errorf("重复指定路径：%s", flag)
			}
			*path = value
		default:
			if strings.HasPrefix(token, "-") {
				return opts, fmt.Errorf("未知选项：%s", token)
			}
			if token == "" || opts.dir != "" {
				return opts, errors.New(restoreSnapshotUsage)
			}
			opts.dir = token
		}
	}
	if opts.dir == "" {
		return opts, errors.New(restoreSnapshotUsage)
	}
	return opts, nil
}

func backupRestoreSnapshot(ctx context.Context, home string, args []string, runtime commandRuntime) error {
	opts, err := parseSnapshotRestoreOptions(args)
	if err != nil {
		return err
	}
	if opts.target == "" {
		opts.target = home
	}
	restore := drbackup.RestoreSnapshot
	if opts.dryRun {
		restore = drbackup.PreviewSnapshotRestore
	}
	res, err := restore(ctx, opts.dir, opts.target)
	if err != nil {
		return err
	}
	if opts.json {
		return writeJSONDocument(runtime.stdout, res)
	}
	if opts.dryRun {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] DR 恢复预演：目标 %s，计划恢复 %d 个文件。\n", res.TargetAIHome, len(res.PlannedFiles))
		return nil
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] DR 快照已恢复至 %s（共 %d 个文件，恢复前备份保留于 %s）\n",
		res.TargetAIHome, len(res.RestoredFiles), res.PreRestoreBackupDir)
	return nil
}
