package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/doctor"
)

const doctorUsage = `AIH Doctor - Unified production readiness & runtime diagnostics

Usage:
  aih doctor [--home DIR] [--json] [--strict] [--timeout 10s]

Interaction:
  TTY: live checks, Tab status filter, arrows/mouse selection, Enter details.
  / filter, r recheck after completion; q cancels unfinished checks (exit 130).
  JSON and pipes remain non-interactive. AIH_PAGER=0 uses the ordinary report.

Checks:
  1. Host OS/arch, Go version, open FD (ulimit -n) headroom, disk space
  2. Local AIH server reachability/version and resident autostart services
  3. Network Fabric identity DB, clipboard TLS certificates, outbound interface
  4. Workspace Connector / FUSE / sandbox readiness (APFS, /dev/fuse+bwrap, WinFsp)
  5. Plugin trust store integrity and signed-only policy status
  6. Primary SQLite database integrity (PRAGMA quick_check) and backup freshness

Exit Codes:
  0  healthy (including non-critical warnings unless --strict is supplied)
  1  critical failure detected (or warning present with --strict)
`

func runDoctorCommand(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "doctor" {
		return false, nil
	}
	fs := flag.NewFlagSet("aih doctor", flag.ContinueOnError)
	ofFlagUsage(fs, "")
	fs.SetOutput(runtime.stderr)
	fs.Usage = func() {
		helpOut, helpDone := ofHelpOutput(runtime.stdout)
		_, _ = fmt.Fprint(helpOut, doctorUsage)
		helpDone()
	}
	home := fs.String("home", readEnv(runtime.lookupEnv, "AIH_HOME_DIR"), "AIH data directory")
	asJSON := fs.Bool("json", false, "output structured JSON report")
	strict := fs.Bool("strict", false, "exit non-zero on warnings as well as critical failures")
	timeout := fs.Duration("timeout", 10*time.Second, "overall diagnostic timeout")
	if err := fs.Parse(arguments[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, nil
		}
		return true, err
	}
	if fs.NArg() != 0 {
		return true, fmt.Errorf("unexpected doctor arguments: %s", strings.Join(fs.Args(), " "))
	}

	hostHome, _ := runtime.userHomeDir()
	if envHome := strings.TrimSpace(readEnv(runtime.lookupEnv, "HOME")); envHome != "" {
		hostHome = envHome
	}

	options := doctor.Options{
		AIHomeDir: strings.TrimSpace(*home), HostHome: hostHome,
		LookupEnv: runtime.lookupEnv, Timeout: *timeout,
		OnProgress: doctorProgressObserver(runtime, *asJSON),
	}
	var report doctor.Report
	interactive := false
	if !*asJSON && isInteractiveLS(runtime) && readEnv(runtime.lookupEnv, "AIH_PAGER") != "0" {
		var err error
		report, interactive, err = runDoctorScreen(ctx, runtime, options)
		if err != nil {
			return true, err
		}
	}
	if !interactive {
		report = doctor.Run(ctx, options)
	}

	if err := ctx.Err(); err != nil {
		return true, err
	}

	if *asJSON {
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return true, err
		}
	} else if !interactive && !renderDoctorHUD(runtime, report) {
		writeDoctorTable(runtime.stdout, report)
	}

	if report.Summary.Fail > 0 || (*strict && report.Summary.Warn > 0) {
		return true, &cliExitCode{code: 1}
	}
	return true, nil
}

func writeDoctorTable(out io.Writer, report doctor.Report) {
	_, _ = fmt.Fprintf(out, "AIH Doctor (%s/%s, %s, AIH_HOME=%s)\n\n",
		report.Host.GOOS, report.Host.GOARCH, report.Host.GoVersion, report.Host.AIHomeDir)
	_, _ = fmt.Fprintf(out, "%-6s %-28s %s\n", "STATE", "CHECK", "SUMMARY")
	_, _ = fmt.Fprintf(out, "%s\n", strings.Repeat("-", 88))
	for _, check := range report.Checks {
		tag := strings.ToUpper(string(check.Status))
		_, _ = fmt.Fprintf(out, "[%-4s] %-28s %s\n", tag, check.ID, check.Summary)
		if check.Status != doctor.StatusPass && strings.TrimSpace(check.Remediation) != "" {
			_, _ = fmt.Fprintf(out, "       -> fix: %s\n", check.Remediation)
		}
	}
	_, _ = fmt.Fprintf(out, "\nSummary: %d pass, %d warn, %d fail (healthy=%t)\n",
		report.Summary.Pass, report.Summary.Warn, report.Summary.Fail, report.Healthy)
}
