package requirementruntime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

var denialID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var denialProcess = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)

// A read-only sandbox rejection can omit CommandExecution altogether. A
// function output alone (even a nonzero exit) is insufficient. Require two
// independent native log events within that exact call's time window. Never
// follow a caller-selected database or return log text to the board.
func (d *WorkDispatcher) planDenialLookup(home string) codexrollout.DenialLookup {
	return func(ctx context.Context, q codexrollout.PlanDenial) (string, string, error) {
		bad := codexrollout.ErrStageContext
		if !filepath.IsAbs(d.HostHomeDir) || !denialID.MatchString(q.Thread) || !denialID.MatchString(q.Turn) || !denialID.MatchString(q.Call) || q.Start <= 0 || q.End < q.Start || q.End-q.Start > 60000 {
			return "", "", bad
		}
		host, err := filepath.EvalSymlinks(d.HostHomeDir)
		if err != nil {
			return "", "", err
		}
		name := "logs_2.sqlite"
		path := filepath.Join(host, providerroot.ConfigDir("codex"), name)
		resolve := func() (os.FileInfo, error) {
			for _, suffix := range []string{"", "-wal", "-shm"} {
				resolved, err := filepath.EvalSymlinks(filepath.Join(home, name+suffix))
				if err != nil {
					return nil, err
				}
				if resolved != path+suffix {
					return nil, bad
				}
				fi, err := os.Lstat(resolved)
				if err != nil {
					return nil, err
				}
				if !fi.Mode().IsRegular() || fi.Mode().Perm()&0022 != 0 {
					return nil, bad
				}
			}
			return os.Stat(path)
		}
		before, err := resolve()
		if err != nil {
			return "", "", err
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		db, err := sql.Open("sqlite", sqlitefile.URL(path).String()+"?mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)")
		if err != nil {
			return "", "", err
		}
		defer db.Close()
		rows, err := db.QueryContext(ctx, `SELECT ts,ts_nanos,target,process_uuid,feedback_log_body FROM logs INDEXED BY idx_logs_thread_id_ts
			WHERE thread_id=? AND ts BETWEEN ? AND ? AND target=module_path AND target IN ('codex_sandboxing::violation','codex_core::tools::parallel')
			AND instr(feedback_log_body,?)>0 ORDER BY ts,ts_nanos,id LIMIT 3`, q.Thread, q.Start/1000, q.End/1000, `call_id="`+q.Call+`"`)
		if err != nil {
			return "", "", err
		}
		defer rows.Close()
		process, receipt, err := readDenialPair(rows, q)
		if err != nil {
			return "", "", err
		}
		after, err := resolve()
		if err != nil {
			return "", "", err
		}
		if !os.SameFile(before, after) {
			return "", "", bad
		}
		return process, receipt, ctx.Err()
	}
}

func readDenialPair(rows *sql.Rows, q codexrollout.PlanDenial) (string, string, error) {
	bad := codexrollout.ErrStageContext
	span := ` conversation.id=` + q.Thread + ` turn.id=` + q.Turn + ` turn_id=` + q.Turn + ` tool_source="direct" call_id="` + q.Call + `" codex.tool.phase="dispatch" aborted=false}:`
	denied := span + `dispatch_tool_call_with_state:unified_exec.exec_command{conversation.id=` + q.Thread + ` turn_id="` + q.Turn + `" call_id="` + q.Call + `" unified_exec_process_id=`
	const tail = ` mode="resumable"}:unified_exec.open_session: recorded sandbox violation: resource=filesystem backend=seatbelt reason=operation_not_permitted path=unknown`
	finished := span + ` tool call completed event.name="codex.tool_call" trace_id= conversation.id=` + q.Thread + ` turn_id=` + q.Turn + ` tool_name=exec_command call_id=` + q.Call + ` tool_source="direct" execution_started=true `
	var pid, logger string
	var n int
	h := sha256.New()
	for rows.Next() {
		var ts, ns int64
		var kind, source, body string
		if err := rows.Scan(&ts, &ns, &kind, &source, &body); err != nil {
			return "", "", err
		}
		ms := ts*1000 + ns/1e6
		if ns < 0 || ns >= 1e9 || ms < q.Start || ms > q.End || source == "" || len(body) > 16384 || strings.Count(body, span) != 1 {
			return "", "", bad
		}
		switch n {
		case 0:
			_, rest, ok := strings.Cut(body, denied)
			if !ok || kind != "codex_sandboxing::violation" || !strings.HasSuffix(rest, tail) {
				return "", "", bad
			}
			pid, logger = strings.TrimSuffix(rest, tail), source
			if !denialProcess.MatchString(pid) {
				return "", "", bad
			}
		case 1:
			if kind != "codex_core::tools::parallel" || source != logger || !strings.Contains(body, finished) {
				return "", "", bad
			}
		default:
			return "", "", bad
		}
		fmt.Fprintf(h, "%d.%09d\x00%s\x00%s\x00%x\n", ts, ns, source, kind, sha256.Sum256([]byte(body)))
		n++
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	if n != 2 {
		return "", "", bad
	}
	return pid, hex.EncodeToString(h.Sum(nil)), nil
}
