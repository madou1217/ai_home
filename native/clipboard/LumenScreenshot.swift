import AppKit
import CoreGraphics

final class LumenScreenshot {
  static let shared = LumenScreenshot()
  static let shortcut = "⌃⌥S"
  private let registry = ShortcutRegistry(signature: 0x4c53484b) // LSHK
  private var capture: Process?
  private(set) var status = "拖选区域，松开复制到剪贴板。"

  func configure(enabled: Bool) {
    guard enabled else { registry.unregister(); return }
    let action = ShortcutDescriptor(id: "lumen.screenshot", label: "区域截屏", shortcut: Self.shortcut) { [weak self] in
      self?.take()
    }
    if registry.register([action]) {
      status = "拖选区域，松开复制到剪贴板。"
    } else {
      status = registry.registrationError ?? "快捷键不可用，可点击截屏。"
    }
  }

  @objc func take() {
    guard capture == nil else { return }
    guard CGPreflightScreenCaptureAccess() || CGRequestScreenCaptureAccess() else {
      let alert = NSAlert()
      alert.messageText = "截屏需要屏幕录制权限"
      alert.informativeText = "请在系统设置的隐私与安全性中允许当前 Lumen 宿主截取屏幕。"
      alert.addButton(withTitle: "打开系统设置")
      alert.addButton(withTitle: "取消")
      if alert.runModal() == .alertFirstButtonReturn,
         let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture") {
        NSWorkspace.shared.open(url)
      }
      return
    }
    let process = Process()
    process.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
    process.arguments = ["-i", "-s", "-x", "-c", "-t", "png"]
    process.terminationHandler = { [weak self] _ in DispatchQueue.main.async { self?.capture = nil } }
    do { capture = process; try process.run() }
    catch { capture = nil; NSApp.presentError(error) }
  }
}
