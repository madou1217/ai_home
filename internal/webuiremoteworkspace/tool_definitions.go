package webuiremoteworkspace

// ToolDefinitions describes the SSH workspace operations shared by MCP and Codex.
func ToolDefinitions() []map[string]any {
	return []map[string]any{
		map[string]any{
			"name":        "read_file",
			"description": "读取远程工作区内的文本文件。返回带行号的内容和 version（写回时作为 expected_version，防止覆盖别人的修改）。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":   map[string]any{"type": "string", "description": "相对工作区根目录的路径"},
					"offset": map[string]any{"type": "integer", "description": "起始行（从 1 开始，可选）"},
					"limit":  map[string]any{"type": "integer", "description": "最多读取的行数（可选）"},
				},
				"required": []any{"path"},
			},
		},
		map[string]any{
			"name":        "write_file",
			"description": "写入（覆盖或新建）远程工作区内的文件，先校验版本再替换。修改已有文件时必须传 read_file 返回的 expected_version；新建文件传空字符串。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":             map[string]any{"type": "string"},
					"content":          map[string]any{"type": "string"},
					"expected_version": map[string]any{"type": "string", "description": "read_file 返回的 version；新建文件传空字符串"},
				},
				"required": []any{"path", "content", "expected_version"},
			},
		},
		map[string]any{
			"name":        "edit_file",
			"description": "在远程文件中把 old_string 精确替换为 new_string（old_string 必须唯一，除非 replace_all=true）。自动做版本校验。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":        map[string]any{"type": "string"},
					"old_string":  map[string]any{"type": "string"},
					"new_string":  map[string]any{"type": "string"},
					"replace_all": map[string]any{"type": "boolean"},
				},
				"required": []any{"path", "old_string", "new_string"},
			},
		},
		map[string]any{
			"name":        "list_directory",
			"description": "列出远程工作区内某个目录的条目（目录在前）。",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string", "description": "相对路径，根目录用空字符串"}},
			},
		},
		map[string]any{
			"name":        "search",
			"description": "在远程工作区内按正则搜索文件内容（远端 rg 优先，否则 grep），返回 path:line:text。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern":     map[string]any{"type": "string"},
					"max_results": map[string]any{"type": "integer"},
				},
				"required": []any{"pattern"},
			},
		},
		map[string]any{
			"name":        "run_command",
			"description": "在远程工作区根目录执行一条 shell 命令（POSIX sh），返回退出码与输出。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command":    map[string]any{"type": "string"},
					"timeout_ms": map[string]any{"type": "integer"},
				},
				"required": []any{"command"},
			},
		},
	}
}
