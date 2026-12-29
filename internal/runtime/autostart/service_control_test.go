package autostart

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestControlServiceCrossPlatformParsersAndValidation(t *testing.T) {
	t.Run("launchd-disabled-parser", func(t *testing.T) {
		raw := "disabled services = {\n\t\"com.meadeo.ai_home.proxy\" => disabled\n\t\"com.meadeo.ai_home\" => enabled\n\t\"com.other\" => true\n}\n"
		if !parseLaunchdDisabled(raw, "com.meadeo.ai_home.proxy") {
			t.Fatal("expected proxy label to be disabled")
		}
		if parseLaunchdDisabled(raw, "com.meadeo.ai_home") {
			t.Fatal("com.meadeo.ai_home was enabled, must not be reported disabled")
		}
		if parseLaunchdDisabled(raw, "com.unknown") {
			t.Fatal("unlisted label must default to enabled (not disabled)")
		}
	})

	t.Run("schtasks-xml-enabled-parser", func(t *testing.T) {
		if !parseSchtasksEnabledXML("<?xml version=\"1.0\"?><Task><Settings><Enabled>true</Enabled></Settings></Task>") {
			t.Fatal("Enabled=true must be true")
		}
		if parseSchtasksEnabledXML("<?xml version=\"1.0\"?><Task><Settings><Enabled>false</Enabled></Settings></Task>") {
			t.Fatal("Enabled=false must be false")
		}
	})

	t.Run("scm-start-type-locale-independent", func(t *testing.T) {
		if !parseSCMStartTypeAuto("START_TYPE         : 2   AUTO_START") {
			t.Fatal("START_TYPE 2 must be auto")
		}
		if parseSCMStartTypeAuto("        START_TYPE         : 4   DISABLED") {
			t.Fatal("START_TYPE 4 must not be auto")
		}
	})

	t.Run("unit-content-matrix-all-platforms", func(t *testing.T) {
		label := "com.meadeo.ai_home.proxy"
		validPlist := "<plist version=\"1.0\"><dict><key>Label</key><string>" + label + "</string><key>ProgramArguments</key><array><string>/bin/aih-go</string><string>proxy</string></array></dict></plist>"
		if err := validateUnitContentForPlatform("darwin", label, validPlist); err != nil {
			t.Fatalf("valid darwin plist rejected: %v", err)
		}
		wrongLabel := "<plist version=\"1.0\"><dict><key>Label</key><string>com.meadeo.ai_home</string><key>ProgramArguments</key><array><string>/bin/aih-server</string></array></dict></plist>"
		if err := validateUnitContentForPlatform("darwin", label, wrongLabel); !errors.Is(err, ErrUnitContentInvalid) {
			t.Fatalf("hijacking main server Label must be rejected: %v", err)
		}
		noArgs := "<plist><dict><key>Label</key><string>" + label + "</string></dict></plist>"
		if err := validateUnitContentForPlatform("darwin", label, noArgs); !errors.Is(err, ErrUnitContentInvalid) {
			t.Fatalf("missing ProgramArguments must be rejected: %v", err)
		}

		validUnit := "[Unit]\nDescription=AIH proxy\n[Service]\nExecStart=/bin/aih-go proxy serve\n[Install]\nWantedBy=default.target\n"
		if err := validateUnitContentForPlatform("linux", label, validUnit); err != nil {
			t.Fatalf("valid systemd unit rejected: %v", err)
		}
		if err := validateUnitContentForPlatform("linux", label, "[Unit]\nDescription=broken\n"); !errors.Is(err, ErrUnitContentInvalid) {
			t.Fatalf("unit without [Service]/ExecStart must be rejected: %v", err)
		}

		if err := validateUnitContentForPlatform("windows", label, "@echo off\r\n\"C:\\aih-go.exe\" proxy serve --selector auto\r\n"); err != nil {
			t.Fatalf("valid windows script rejected: %v", err)
		}
		if err := validateUnitContentForPlatform("windows", label, "@echo off\r\ndel /q *\r\n"); !errors.Is(err, ErrUnitContentInvalid) {
			t.Fatalf("windows script without proxy serve must be rejected: %v", err)
		}
	})

	t.Run("unit-paths-by-platform", func(t *testing.T) {
		opts, err := normalizeBase(Options{Label: "com.meadeo.ai_home.proxy", Home: filepath.Join(t.TempDir(), ".ai_home"), HostHome: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		dSpec := unitFileSpecForPlatform("darwin", opts)
		if filepath.Base(dSpec.path) != "com.meadeo.ai_home.proxy.plist" || dSpec.format != "xml-plist" {
			t.Fatalf("unexpected darwin spec: %+v", dSpec)
		}
		lSpec := unitFileSpecForPlatform("linux", opts)
		if filepath.Base(lSpec.path) != "com.meadeo.ai_home.proxy.service" || lSpec.format != "ini" {
			t.Fatalf("unexpected linux spec: %+v", lSpec)
		}
		wSpec := unitFileSpecForPlatform("windows", opts)
		if filepath.Ext(wSpec.path) != ".cmd" || wSpec.format != "cmd" {
			t.Fatalf("unexpected windows spec: %+v", wSpec)
		}
	})

	t.Run("startup-script-enable-toggle", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "proxy.vbs")
		if err := os.WriteFile(p, []byte("' launcher"), 0600); err != nil {
			t.Fatal(err)
		}
		if !parseStartupScriptEnabled(p) {
			t.Fatal("existing .vbs must be enabled")
		}
		if err := setStartupScriptEnabled(p, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(".vbs still present after disable")
		}
		if parseStartupScriptEnabled(p) {
			t.Fatal("disabled startup script still reported enabled")
		}
		if err := setStartupScriptEnabled(p, true); err != nil {
			t.Fatal(err)
		}
		if !parseStartupScriptEnabled(p) {
			t.Fatal("re-enabled startup script not detected")
		}
	})

	t.Run("invalid-action-rejected-without-side-effects", func(t *testing.T) {
		dir := t.TempDir()
		_, err := ControlService(context.Background(), Options{
			Label:    "com.meadeo.ai_home.proxy",
			Home:     filepath.Join(dir, ".ai_home"),
			HostHome: dir,
		}, "uninstall-and-delete-everything")
		if !errors.Is(err, ErrInvalidServiceAction) {
			t.Fatalf("expected ErrInvalidServiceAction, got %v", err)
		}
	})
}
