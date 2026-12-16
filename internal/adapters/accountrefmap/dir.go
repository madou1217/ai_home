package accountrefmap

import (
	"context"
	"database/sql"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// Dir 从 AIH 数据根目录读取 Node/Go 账号引用映射表。
type Dir struct {
	AIHomeDir string
	reader    *sql.DB
}

// WithReader borrows the host's query-only connection for this data root.
// No account references are cached across requests.
func (dir Dir) WithReader(reader *sql.DB) Dir {
	dir.reader = reader
	return dir
}

// LoadTable 读取当前映射表；无记录时返回空映射。
func (dir Dir) LoadTable(ctx context.Context) (Table, error) {
	if strings.TrimSpace(dir.AIHomeDir) == "" {
		return Table{}, nil
	}
	if dir.reader != nil {
		return decodeTable(appstate.ReadRawKV(ctx, dir.reader, SyncStateKey))
	}
	return Load(ctx, dir.AIHomeDir)
}
