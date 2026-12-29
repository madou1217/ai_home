//go:build darwin || linux

// Command requirements-publication inspects a published card from the local
// read-only DB. Retention is opt-in; it never deletes branches or worktrees.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/adapters/requirementstore"
	"github.com/madou1217/ai_home/internal/runtime/requirementruntime"
)

func main() {
	home := flag.String("home", "", "本机 AIH 数据目录绝对路径（必填）")
	id := flag.String("id", "", "已发布的本机需求 ID（必填）")
	repo := flag.String("repository", "", "原工作树对应的主仓库绝对路径，写入保留记录时必填")
	op := flag.String("retain", "", "显式确认首次只读核对输出的 operationId，与 --repository 同用")
	flag.Parse()
	if flag.NArg() != 0 || *id == "" || !filepath.IsAbs(*home) || (*op == "") != (*repo == "") || (*repo != "" && !filepath.IsAbs(*repo)) {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*home, *id, *repo, *op); err != nil {
		fmt.Fprintln(os.Stderr, "需求源码核对失败:", err)
		os.Exit(1)
	}
}

func run(home, id, repo, op string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := requirementstore.OpenReadOnly(home)
	if err != nil {
		return err
	}
	defer db.Close()
	card, err := db.GetRequirement(ctx, id)
	if err != nil {
		return err
	}
	if card.ID != id || card.Publication == nil || card.WorkspaceKind != requirements.WorkspaceKindLocal || card.Publication.PublishedAt <= 0 {
		return requirements.ErrConflict
	}
	var actual, oid string
	submitter := requirementruntime.NewCheckpointSubmitter(home, "").ObservePublicationReads(func(root, tag string) { actual, oid = root, tag })
	service := requirements.NewService(db, nil, nil)
	service.SetSubmitter(submitter)
	check := func() error {
		actual, oid = "", ""
		plan, err := service.PlanPublication(ctx, id)
		if err != nil {
			return err
		}
		if plan != *card.Publication || actual == "" {
			return requirements.ErrConflict
		}
		return nil
	}
	if err = check(); err != nil {
		// Pure read-only inspection never bypasses verification. Explicit admin
		// retention (--retain + --repository) may repair a card whose unretained
		// ephemeral worktree no longer resolves; RetainPublication and the
		// mandatory post-retention check verify the immutable receipt in full.
		if op == "" {
			return err
		}
	}
	if op != "" {
		if err = submitter.RetainPublication(ctx, card, repo, op); err != nil {
			return err
		}
		if err = check(); err != nil {
			return err
		}
		if actual != repo || oid == "" {
			return requirements.ErrConflict
		}
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"verified": true, "requirementId": id, "commit": card.CommitSHA, "operationId": card.Publication.OperationID, "retentionConfirmed": oid != "", "repository": actual, "receiptOid": oid})
}
