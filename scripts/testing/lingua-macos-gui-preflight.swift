import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

struct Report: Codable {
    let generatedAt: String
    let host: String
    let uid: Int
    let consoleUser: String
    let sessionOnConsole: Bool
    let loginDone: Bool
    let displayActive: Bool
    let displayWidth: Int
    let displayHeight: Int
    let frontmostApplication: String?
    let linguaRunning: Bool
    let linguaProcessIds: [Int32]
    let linguaWindowCount: Int
    let runnerAccessibilityTrusted: Bool
    let clipboardHasTextType: Bool
    let clipboardTypeCount: Int
    let status: String
    let notes: [String]
}

func boolValue(_ value: Any?) -> Bool {
    (value as? NSNumber)?.boolValue ?? false
}

let session = CGSessionCopyCurrentDictionary() as? [String: Any] ?? [:]
let sessionOnConsole = boolValue(session[kCGSessionOnConsoleKey as String])
let loginDone = boolValue(session[kCGSessionLoginDoneKey as String])
let displayID = CGMainDisplayID()
let displayActive = CGDisplayIsActive(displayID) != 0
let displayWidth = Int(CGDisplayPixelsWide(displayID))
let displayHeight = Int(CGDisplayPixelsHigh(displayID))
let frontmost = NSWorkspace.shared.frontmostApplication
let linguaApps = NSWorkspace.shared.runningApplications.filter {
    $0.bundleIdentifier == "com.meadeo.translation"
}
let linguaPids = linguaApps.map(\.processIdentifier)
let windows = (CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]]) ?? []
let linguaWindowCount = windows.filter {
    guard let ownerPID = ($0[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value else { return false }
    return linguaPids.contains(ownerPID)
}.count
let pasteboard = NSPasteboard.general
let pasteboardTypes = pasteboard.types ?? []
let clipboardHasTextType = pasteboardTypes.contains(.string)
let runnerAXTrusted = AXIsProcessTrusted()
let consoleUser = (session[kCGSessionUserNameKey as String] as? String) ?? "unknown"
let uid = Int(getuid())
var notes: [String] = []

if !sessionOnConsole { notes.append("当前进程不在活动控制台会话中。请从已登录 macOS 桌面的终端或用户级 LaunchAgent 启动。") }
if !loginDone { notes.append("macOS 登录会话尚未完成初始化。") }
if !displayActive || displayWidth == 0 || displayHeight == 0 { notes.append("未检测到活动显示器；不能验收窗口呈现。") }
if linguaApps.isEmpty { notes.append("未检测到 bundle id 为 com.meadeo.translation 的运行中应用。") }
if linguaWindowCount == 0 && !linguaApps.isEmpty { notes.append("应用进程存在，但当前屏幕列表中没有可见窗口；需要检查主窗口或浮窗。") }
if !runnerAXTrusted { notes.append("当前 Runner 自身未获得辅助功能授权。此项不代表 Lingua 应用的授权状态。") }
if !clipboardHasTextType { notes.append("剪贴板当前没有纯文本类型；探针仅读取类型元数据，不读取内容。") }

let guiReady = sessionOnConsole && loginDone && displayActive && displayWidth > 0 && displayHeight > 0
let status = guiReady && !linguaApps.isEmpty && linguaWindowCount > 0 ? "ready_for_manual_acceptance" : "blocked_no_interactive_gui"
let iso = ISO8601DateFormatter().string(from: Date())
let report = Report(
    generatedAt: iso,
    host: Host.current().localizedName ?? "unknown",
    uid: uid,
    consoleUser: consoleUser,
    sessionOnConsole: sessionOnConsole,
    loginDone: loginDone,
    displayActive: displayActive,
    displayWidth: displayWidth,
    displayHeight: displayHeight,
    frontmostApplication: frontmost?.localizedName,
    linguaRunning: !linguaApps.isEmpty,
    linguaProcessIds: linguaPids,
    linguaWindowCount: linguaWindowCount,
    runnerAccessibilityTrusted: runnerAXTrusted,
    clipboardHasTextType: clipboardHasTextType,
    clipboardTypeCount: pasteboardTypes.count,
    status: status,
    notes: notes
)

let encoder = JSONEncoder()
encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
let data = try encoder.encode(report)
let outputPath = CommandLine.arguments.dropFirst().first ?? "/tmp/lingua-macos-gui-preflight.json"
try data.write(to: URL(fileURLWithPath: outputPath), options: .atomic)

print("Lingua macOS GUI preflight")
print("status: \(status)")
print("console session: \(sessionOnConsole), login complete: \(loginDone)")
print("display: \(displayActive) \(displayWidth)x\(displayHeight)")
print("Lingua app: \(!linguaApps.isEmpty), visible windows: \(linguaWindowCount)")
print("runner Accessibility permission: \(runnerAXTrusted) (not the app's TCC state)")
print("clipboard: text-type=\(clipboardHasTextType), types=\(pasteboardTypes.count) (metadata-only)")
print("report: \(outputPath)")
for note in notes { print("NOTE: \(note)") }

exit(guiReady && !linguaApps.isEmpty && linguaWindowCount > 0 ? 0 : 2)
