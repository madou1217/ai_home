//go:build windows

package appsessions

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"github.com/madou1217/ai_home/internal/wintext"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const processQueryTimeout = 15 * time.Second

func listProcesses(ctx context.Context) ([]Process, error) {
	if processes, err := listProcessesWMIC(ctx); err == nil && len(processes) > 0 {
		return processes, nil
	}
	return listProcessesPowerShell(ctx)
}

// listProcessesWMIC is the fast path; wmic is absent on some newer Windows
// builds, where the PowerShell fallback still works.
func listProcessesWMIC(ctx context.Context) ([]Process, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(queryCtx, "wmic", "process", "get", "ProcessId,CreationDate,CommandLine", "/format:csv")
	output, err := command.Output()
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(strings.NewReader(string(output)))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse wmic output: %w", err)
	}
	for len(rows) > 0 && len(rows[0]) == 0 {
		rows = rows[1:]
	}
	if len(rows) < 2 {
		return nil, fmt.Errorf("wmic output is empty")
	}
	header := make(map[string]int, len(rows[0]))
	for index, name := range rows[0] {
		header[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, "\xef\xbb\xbf")))] = index
	}
	commandIndex, okCommand := header["commandline"]
	dateIndex, okDate := header["creationdate"]
	pidIndex, okPID := header["processid"]
	if !okCommand || !okDate || !okPID {
		return nil, fmt.Errorf("wmic output missing columns")
	}
	processes := make([]Process, 0, len(rows)-1)
	for _, row := range rows[1:] {
		if len(row) <= commandIndex || len(row) <= dateIndex || len(row) <= pidIndex {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(row[pidIndex]))
		if err != nil || pid <= 0 || strings.TrimSpace(row[commandIndex]) == "" {
			continue
		}
		processes = append(processes, Process{
			PID:       pid,
			Command:   strings.TrimSpace(row[commandIndex]),
			StartedAt: parseWindowsDate(strings.TrimSpace(row[dateIndex])),
		})
	}
	return processes, nil
}

func listProcessesPowerShell(ctx context.Context) ([]Process, error) {
	queryCtx, cancel := context.WithTimeout(ctx, processQueryTimeout)
	defer cancel()
	command := exec.CommandContext(queryCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		wintext.PowerShell("Get-CimInstance Win32_Process | Select-Object ProcessId,CreationDate,CommandLine | ConvertTo-Json -Compress"))
	output, err := command.Output()
	if err != nil {
		return nil, err
	}
	return parseProcessJSON([]byte(wintext.Decode(output)))
}

type processJSON struct {
	ProcessID    int    `json:"ProcessId"`
	CreationDate string `json:"CreationDate"`
	CommandLine  string `json:"CommandLine"`
}

func parseProcessJSON(raw []byte) ([]Process, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	var entries []processJSON
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		var single processJSON
		if singleErr := json.Unmarshal([]byte(trimmed), &single); singleErr != nil {
			return nil, fmt.Errorf("parse process list: %w", err)
		}
		entries = []processJSON{single}
	}
	processes := make([]Process, 0, len(entries))
	for _, entry := range entries {
		if entry.ProcessID <= 0 || strings.TrimSpace(entry.CommandLine) == "" {
			continue
		}
		processes = append(processes, Process{
			PID:       entry.ProcessID,
			Command:   entry.CommandLine,
			StartedAt: parseWindowsDate(entry.CreationDate),
		})
	}
	return processes, nil
}

// parseWindowsDate accepts CIM's /Date(ms)/ and ISO-ish strings.
func parseWindowsDate(value string) time.Time {
	trimmed := strings.TrimSpace(value)
	if start := strings.Index(trimmed, "Date("); start >= 0 {
		digits := trimmed[start+5:]
		if end := strings.IndexAny(digits, ")/"); end >= 0 {
			digits = digits[:end]
		}
		if milliseconds, err := strconv.ParseInt(digits, 10, 64); err == nil {
			return time.UnixMilli(milliseconds)
		}
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed
	}
	if len(trimmed) >= 14 {
		if parsed, err := time.ParseInLocation("20060102150405", trimmed[:14], time.Local); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func signalProcess(ctx context.Context, pid int, force bool) error {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	return exec.CommandContext(ctx, "taskkill", args...).Run()
}
