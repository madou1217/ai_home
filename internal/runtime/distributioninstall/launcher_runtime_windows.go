//go:build windows

package distributioninstall

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func ensureLauncherRuntime(ctx context.Context, o Options, b Build) error {
	// Microsoft-supported Evergreen runtime detection and setup.
	const script = `
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
function Test-WebView {
 foreach($path in @('HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}','HKCU:\Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}')){
  $v=(Get-ItemProperty -LiteralPath $path -Name pv -ErrorAction SilentlyContinue).pv
  if($v -and $v -ne '0.0.0.0'){return $true}
 }
 return $false
}
if(Test-WebView){Write-Output '[aih] WebView2 runtime: present';exit 0}
Write-Output '[aih] WebView2 runtime missing; installing bundled Microsoft Evergreen Standalone'
$f=$env:AIH_WEBVIEW2_INSTALLER
if(!(Test-Path -LiteralPath $f -PathType Leaf)){throw 'Bundled runtime installer missing'}
$sig=Get-AuthenticodeSignature -LiteralPath $f
if($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch '(^|,\s*)O=Microsoft Corporation(,|$)'){throw 'Microsoft installer signature validation failed'}
$p=Start-Process -FilePath $f -ArgumentList '/silent','/install' -Wait -PassThru
if(!(Test-WebView)){throw ('WebView2 setup did not install runtime, exit='+$p.ExitCode)}
Write-Output '[aih] WebView2 runtime installed and verified'
`
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	c.Env = append(os.Environ(), "AIH_WEBVIEW2_INSTALLER="+filepath.Join(o.PackageRoot, filepath.FromSlash(b.GoCore.WebView2.Binary)))
	c.Stdout = o.Output
	c.Stderr = o.Output
	if e := c.Run(); e != nil {
		return fmt.Errorf("WebView2 runtime installation failed: %w", e)
	}
	return nil
}
