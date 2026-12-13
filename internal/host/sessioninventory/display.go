package sessioninventory

import (
	"os"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionproject"
)

// SortRows 先按项目聚在一起，组内运行中优先、再按最近活动。
// 选择器和非交互列表共用，避免两处顺序不一致。
func SortRows(rows []persistent.SessionRow) {
	if len(rows) < 2 {
		return
	}
	cwd, _ := os.Getwd()
	here := make(map[string]bool)
	for _, row := range rows {
		project := ProjectPath(row)
		if _, ok := here[project]; !ok {
			here[project] = sessionproject.MatchesCwd(project, cwd)
		}
	}
	sort.SliceStable(rows, func(left, right int) bool {
		leftProject, rightProject := ProjectPath(rows[left]), ProjectPath(rows[right])
		if leftProject != rightProject {
			leftHere := here[leftProject]
			rightHere := here[rightProject]
			if leftHere != rightHere {
				return leftHere
			}
			return leftProject < rightProject
		}
		leftRank, rightRank := globalSessionStatusRank(rows[left]), globalSessionStatusRank(rows[right])
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		return ActivityMillis(rows[left]) > ActivityMillis(rows[right])
	})
}

func ProjectPath(row persistent.SessionRow) string {
	project := strings.TrimSpace(row.Path)
	if project == "" {
		project = strings.TrimSpace(row.StartPath)
	}
	if project == "" {
		return "-"
	}
	return project
}

func ActivityMillis(row persistent.SessionRow) int64 {
	if row.LastActivityAtMS != 0 {
		return row.LastActivityAtMS
	}
	if row.LastActiveAtMS != 0 {
		return row.LastActiveAtMS
	}
	return persistent.CreatedAtMillis(row)
}

// Status 把「进程是否存活」和「轮次是否在跑」收敛成一个状态。
// working/waiting 来自 Provider hook；没有 hook 时按 tmux 附着情况退化。
type Status struct {
	Kind  string
	Icon  string
	Label string
}

func State(row persistent.SessionRow) Status {
	// tmux 会话即使没有客户端附着，pane 仍在，可以直接 attach；原生行
	// 没有进程就是已结束，只能 resume。两者不能共用"空闲"。
	if row.PaneDead {
		return Status{Kind: "ended", Icon: "✕", Label: "已结束"}
	}
	alive := row.Live || strings.TrimSpace(row.Socket) != "" || row.PanePID > 0
	if !alive {
		return Status{Kind: "ended", Icon: "✕", Label: "已结束"}
	}
	switch strings.ToLower(strings.TrimSpace(row.TurnState)) {
	case "working":
		return Status{Kind: "running", Icon: "●", Label: "运行中"}
	case "waiting":
		return Status{Kind: "waiting", Icon: "◐", Label: "等待输入"}
	case "completed", "idle":
		return Status{Kind: "idle", Icon: "○", Label: "空闲"}
	}
	if row.Live {
		return Status{Kind: "running", Icon: "●", Label: "运行中"}
	}
	return Status{Kind: "idle", Icon: "○", Label: "空闲"}
}

func globalSessionStatusRank(row persistent.SessionRow) int {
	switch State(row).Kind {
	case "running":
		return 0
	case "waiting":
		return 1
	default:
		return 2
	}
}
