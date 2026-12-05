package providercli

import (
	"bufio"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// IsNodeScriptEntry identifies a package's executable JavaScript entry.
// Windows launches that entry via an interpreter with a separate argv.
func IsNodeScriptEntry(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".cjs", ".mjs":
		return true
	case ".exe", ".cmd", ".bat", ".ps1":
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	first, _ := bufio.NewReader(io.LimitReader(f, 256)).ReadString('\n')
	if !strings.HasPrefix(first, "#!") {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(first[2:]))
	if len(fields) == 0 {
		return false
	}
	name := filepath.Base(fields[0])
	if name == "node" {
		return true
	}
	return name == "env" && len(fields) > 1 && (fields[1] == "node" || (fields[1] == "-S" && len(fields) > 2 && fields[2] == "node"))
}

func launchScriptOrBinary(path, platform, provider, host string) (LaunchBinary, error) {
	if platform != "windows" || !IsNodeScriptEntry(path) {
		return LaunchBinary{Path: path}, nil
	}
	interpreter, err := exec.LookPath("node.exe")
	if err != nil {
		choice, _ := installsource.Read(host, provider, "cli")
		if choice != nil && choice.Method == "bun" {
			interpreter, err = exec.LookPath("bun.exe")
		}
	}
	if err != nil {
		return LaunchBinary{}, err
	}
	return LaunchBinary{Path: interpreter, PrefixArgs: []string{path}}, nil
}
