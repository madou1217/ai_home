package proxyserve

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProxyFlagsFromUnitFile(t *testing.T) {
	dir := t.TempDir()

	plistPath := filepath.Join(dir, "proxy.plist")
	plistContent := "<?xml version=\"1.0\"?><plist><dict><key>Label</key><string>com.meadeo.ai_home.proxy</string><key>ProgramArguments</key><array><string>/x/aih-launch</string><string>--</string><string>/x/aih-go</string><string>proxy</string><string>serve</string><string>--selector</string><string>us</string><string>--http-port</string><string>16152</string><string>--socks-port</string><string>16153</string></array></dict></plist>"
	if err := os.WriteFile(plistPath, []byte(plistContent), 0600); err != nil {
		t.Fatal(err)
	}
	sel, hp, sp, ns, found := proxyFlagsFromUnitFile(plistPath)
	if !found || sel != "us" || hp != 16152 || sp != 16153 || ns {
		t.Fatalf("plist parse mismatch: sel=%q hp=%d sp=%d ns=%v found=%v", sel, hp, sp, ns, found)
	}

	unitPath := filepath.Join(dir, "proxy.service")
	unitContent := "[Service]\nExecStart=\"/x/aih-launch\" -- \"/x/aih-go\" proxy serve --selector auto --http-port 6152 --no-socks\n"
	if err := os.WriteFile(unitPath, []byte(unitContent), 0600); err != nil {
		t.Fatal(err)
	}
	sel2, hp2, _, ns2, found2 := proxyFlagsFromUnitFile(unitPath)
	if !found2 || sel2 != "auto" || hp2 != 6152 || !ns2 {
		t.Fatalf("systemd parse mismatch: sel=%q hp=%d ns=%v", sel2, hp2, ns2)
	}

	cmdPath := filepath.Join(dir, "proxy.cmd")
	cmdContent := "@echo off\r\n\"C:\\aih-go.exe\" proxy serve --selector=hk --http-port=17001 --socks-port=17002\r\n"
	if err := os.WriteFile(cmdPath, []byte(cmdContent), 0600); err != nil {
		t.Fatal(err)
	}
	sel3, hp3, sp3, _, found3 := proxyFlagsFromUnitFile(cmdPath)
	if !found3 || sel3 != "hk" || hp3 != 17001 || sp3 != 17002 {
		t.Fatalf("cmd parse mismatch: sel=%q hp=%d sp=%d", sel3, hp3, sp3)
	}
}
