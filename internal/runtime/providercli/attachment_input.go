package providercli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/madou1217/ai_home/contracts/chatattachments"
	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
	"github.com/madou1217/ai_home/internal/runtime/sshbridge"
)

type attachmentInputMode string

const (
	attachmentInputPassthrough attachmentInputMode = "passthrough"
	attachmentInputBridge      attachmentInputMode = "clipboard_bridge"
	attachmentInputSSHFrames   attachmentInputMode = "ssh_frames"
	attachmentInputPane        attachmentInputMode = "tmux_pane"
)

// attachmentInputFacts describes the actual launch, not model-level image
// capability or account credentials. A provider may require different handling
// depending on its platform and projected environment.
type attachmentInputFacts struct {
	platform  string
	hostSSH   bool
	childSSH  bool
	sshFrames bool
}

type providerAttachmentRegistration struct {
	adapter attachmentruntime.ImageInputAdapter
	decide  func(attachmentInputFacts) (attachmentInputMode, string)
}

// The execution registry only registers verified CLI input contracts. No
// provider without an adapter is intercepted; it retains original native I/O.
// Chat model vision capability is a separate concern.
var providerAttachmentRegistry = map[string]providerAttachmentRegistration{
	"agy":      {adapter: bracketedImagePathInput{}, decide: agyClipboardDecision},
	"codex":    {adapter: bracketedImagePathInput{}, decide: nativeClipboardDecision},
	"claude":   {adapter: bracketedImagePathInput{}, decide: nativeClipboardDecision},
	"gemini":   {adapter: bracketedImagePathInput{}, decide: nativeClipboardDecision},
	"opencode": {adapter: bracketedImagePathInput{}, decide: nativeClipboardDecision},
}

// AttachmentInputCapability is a resolved launch-time capability. Passthrough
// means AIH does not manage the CLI paste path, not that images are unsupported.
type AttachmentInputCapability struct {
	ProviderID    string `json:"providerId"`
	Mode          string `json:"mode"`
	Reason        string `json:"reason"`
	MaxImageBytes int    `json:"maxImageBytes,omitempty"`
}

func hasSSHMarker(env []string) bool {
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if value, _ := environmentValue(env, key); strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// ResolveAttachmentInputCapability exposes the same decision used by launch,
// without probing the user's clipboard or starting a provider process.
func ResolveAttachmentInputCapability(providerID, platform string, hostEnv, childEnv []string) AttachmentInputCapability {
	id := strings.ToLower(strings.TrimSpace(providerID))
	result := AttachmentInputCapability{ProviderID: id, Mode: string(attachmentInputPassthrough), Reason: "no_managed_adapter"}
	entry, ok := providerAttachmentRegistry[id]
	if !ok {
		return result
	}
	endpoint, _ := environmentValue(hostEnv, sshbridge.PaneEndpointEnv)
	pane, _ := environmentValue(hostEnv, "TMUX_PANE")
	wrapped, _ := environmentValue(hostEnv, "AIH_TMUX_WRAPPED")
	if sshbridge.SupportsNegotiatedProvider(id) && endpoint != "" && pane != "" && wrapped == "1" && (platform == "darwin" || platform == "linux") {
		result.Mode, result.Reason, result.MaxImageBytes = string(attachmentInputPane), "explicit_persistent_pane_transport", chatattachments.MaxImageBytes
		return result
	}
	childSSH, _ := environmentValue(childEnv, "SSH_CONNECTION")
	transport, _ := environmentValue(hostEnv, "AIH_SSH_CLIPBOARD")
	tmux, _ := environmentValue(hostEnv, "TMUX")
	mode, reason := entry.decide(attachmentInputFacts{platform: platform, hostSSH: hasSSHMarker(hostEnv), childSSH: strings.TrimSpace(childSSH) != "", sshFrames: transport == "frames" && strings.TrimSpace(tmux) == ""})
	result.Mode, result.Reason = string(mode), reason
	if mode == attachmentInputBridge || mode == attachmentInputSSHFrames {
		result.MaxImageBytes = chatattachments.MaxImageBytes
	}
	return result
}

type providerInputBridge interface {
	Wrap(io.Writer) io.Writer
	Close() error
}

func newProviderClipboardInput(ctx context.Context, providerID, platform string, hostEnv, childEnv []string, stdout, stderr io.Writer) providerInputBridge {
	capability := ResolveAttachmentInputCapability(providerID, platform, hostEnv, childEnv)
	entry, ok := providerAttachmentRegistry[capability.ProviderID]
	if !ok {
		return nil
	}
	prefix := "aih-" + capability.ProviderID + "-image-"
	switch attachmentInputMode(capability.Mode) {
	case attachmentInputBridge:
		return attachmentruntime.NewInputBridge(ctx, clipboardio.NewSystem(), entry.adapter, prefix)
	case attachmentInputPane:
		endpoint, _ := environmentValue(hostEnv, sshbridge.PaneEndpointEnv)
		pane, _ := environmentValue(hostEnv, "TMUX_PANE")
		return sshbridge.NewPaneInput(ctx, endpoint, pane, entry.adapter, func(err error) {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "\r\n[aih clipboard] %v\r\n", err)
			}
		})
	case attachmentInputSSHFrames:
		receiver := sshbridge.NewFrameReceiver(ctx, entry.adapter, prefix, func(err error) {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "\r\n[aih clipboard] %v\r\n", err)
			}
		})
		receiver.SetReadyOutput(stdout)
		return receiver
	default:
		return nil
	}
}
