package providercli

import (
	"context"
	"strings"

	"github.com/madou1217/ai_home/contracts/chatattachments"
	"github.com/madou1217/ai_home/internal/runtime/attachmentruntime"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
)

type attachmentInputMode string

const (
	attachmentInputPassthrough attachmentInputMode = "passthrough"
	attachmentInputBridge      attachmentInputMode = "clipboard_bridge"
)

// attachmentInputFacts describes the actual launch, not model-level image
// capability or account credentials. A provider may require different handling
// depending on its platform and projected environment.
type attachmentInputFacts struct {
	platform string
	hostSSH  bool
	childSSH bool
}

type providerAttachmentRegistration struct {
	adapter attachmentruntime.ImageInputAdapter
	decide  func(attachmentInputFacts) (attachmentInputMode, string)
}

// The execution registry only registers verified CLI input contracts. No
// provider without an adapter is intercepted; it retains original native I/O.
// Chat model vision capability is a separate concern.
var providerAttachmentRegistry = map[string]providerAttachmentRegistration{
	"agy": {adapter: agyImageInput{}, decide: agyClipboardDecision},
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
	childSSH, _ := environmentValue(childEnv, "SSH_CONNECTION")
	mode, reason := entry.decide(attachmentInputFacts{platform: platform, hostSSH: hasSSHMarker(hostEnv), childSSH: strings.TrimSpace(childSSH) != ""})
	result.Mode, result.Reason = string(mode), reason
	if mode == attachmentInputBridge {
		result.MaxImageBytes = chatattachments.MaxImageBytes
	}
	return result
}

func newProviderClipboardInput(ctx context.Context, providerID, platform string, hostEnv, childEnv []string) *attachmentruntime.InputBridge {
	capability := ResolveAttachmentInputCapability(providerID, platform, hostEnv, childEnv)
	if capability.Mode != string(attachmentInputBridge) {
		return nil
	}
	entry := providerAttachmentRegistry[capability.ProviderID]
	return attachmentruntime.NewInputBridge(ctx, clipboardio.NewSystem(), entry.adapter, "aih-"+capability.ProviderID+"-image-")
}
