package sshbridge

import "github.com/madou1217/ai_home/internal/runtime/attachmentruntime"

func IsAltVClipboardTrigger(data []byte) bool {
	return attachmentruntime.IsAltVClipboardTrigger(data)
}

func IsCtrlVClipboardTrigger(data []byte) bool {
	return attachmentruntime.IsCtrlVClipboardTrigger(data)
}
