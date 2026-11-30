import AppKit
import Darwin
import ApplicationServices
import Foundation

// Native integration probe: compile the unchanged production tray class, display
// actual NSPanel windows, and deliver events within this process. No AX permission
// prompts, global keyboard injection, or production-helper lifecycle changes.
let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let output = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
let previousApp = NSWorkspace.shared.frontmostApplication
var opened = 0
var quit = 0
let tray = LauncherTrayPopover(open: { opened += 1 }, quit: { quit += 1 })
var records: [[String: Any]] = []
let screens = NSScreen.screens
var candidates: [(NSScreen, NSRect, String)] = []
var index = 0
func later(_ action: @escaping () -> Void) {
  DispatchQueue.main.asyncAfter(deadline: .now() + 0.2, execute: action)
}
func finish(_ message: String, _ code: Int32) {
  print(message)
  tray.remove()
  if NSWorkspace.shared.frontmostApplication?.processIdentifier == getpid() {
    previousApp?.activate(options: [])
  }
  exit(code)
}
func require(_ condition: Bool, _ message: String) {
  if !condition { finish("FAIL " + message, 1) }
}
func card() -> NSPanel {
  guard let panel = app.windows.compactMap({ $0 as? NSPanel }).first(where: {
    $0.isVisible && abs($0.frame.width - 260) < 0.1 && abs($0.frame.height - 184) < 0.1
  }) else { finish("FAIL native panel missing", 1); fatalError() }
  return panel
}
func key(_ panel: NSPanel, _ code: UInt16, _ modifiers: NSEvent.ModifierFlags = []) {
  let event = NSEvent.keyEvent(with: .keyDown, location: .zero,
    modifierFlags: modifiers, timestamp: ProcessInfo.processInfo.systemUptime,
    windowNumber: panel.windowNumber, context: nil, characters: "",
    charactersIgnoringModifiers: "", isARepeat: false, keyCode: code)!
  app.sendEvent(event)
}
func saveRendering(_ panel: NSPanel, _ label: String) {
  guard let view = panel.contentView,
        let bitmap = view.bitmapImageRepForCachingDisplay(in: view.bounds) else {
    finish("FAIL native bitmap allocation", 1); return
  }
  view.cacheDisplay(in: view.bounds, to: bitmap)
  require(bitmap.pixelsWide == Int((260 * panel.backingScaleFactor).rounded()), "backing width")
  require(bitmap.pixelsHigh == Int((184 * panel.backingScaleFactor).rounded()), "backing height")
  let url = output.appendingPathComponent(label + "-native-backing.png")
  try! bitmap.representation(using: .png, properties: [:])!.write(to: url)
  if CGPreflightScreenCaptureAccess() {
    let process = Process()
    process.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
    process.arguments = ["-x", "-o", "-l", String(panel.windowNumber),
      output.appendingPathComponent(label + "-window.png").path]
    try? process.run(); process.waitUntilExit()
    print("SCREENSHOT native_window status=\(process.terminationStatus) label=\(label)")
  } else {
    print("SCREENSHOT native_backing_only; screen-capture access unavailable, no prompt requested")
  }
  records.append(["screen": panel.screen?.localizedName ?? "unknown",
    "frame": NSStringFromRect(panel.frame), "scale": panel.backingScaleFactor,
    "backingWidth": bitmap.pixelsWide, "backingHeight": bitmap.pixelsHigh])
}
func showPrimary() -> NSPanel {
  let screen = screens[0], a = screen.visibleFrame
  tray.present(anchor: NSRect(x: a.maxX - 30, y: a.maxY - 22, width: 22, height: 22), screen: screen)
  return card()
}
func interactions() {
  let panel = showPrimary()
  later {
    key(panel, 53)
    later {
      require(!panel.isVisible, "Escape dismissal")
      print("PASS native event Escape dismisses")
      let focusPanel = showPrimary()
      later {
        let other = NSPanel(contentRect: NSRect(x: 100, y: 100, width: 150, height: 50),
          styleMask: [.titled, .nonactivatingPanel], backing: .buffered, defer: false)
        other.isReleasedWhenClosed = false
        other.makeKeyAndOrderFront(nil)
        later {
          require(!focusPanel.isVisible, "window resign-key dismissal")
          other.orderOut(nil)
          print("PASS native window focus transfer dismisses")
          let openPanel = showPrimary()
          later {
            key(openPanel, 36)
            later {
              require(opened == 1 && !openPanel.isVisible, "Open event callback")
              print("PASS native Enter opens once and dismisses")
              let quitPanel = showPrimary()
              later {
                key(quitPanel, 48)
                key(quitPanel, 36)
                later {
                  require(quit == 1 && !quitPanel.isVisible, "Tab then Enter quit callback")
                  print("PASS native Tab/Enter quits once and dismisses")
                  let reverse = showPrimary()
                  later {
                    key(reverse, 48, [.shift]); key(reverse, 36)
                    later {
                      require(quit == 2 && !reverse.isVisible, "Shift-Tab reverse navigation")
                      print("PASS native Shift-Tab reverse navigation")
                      let data = try! JSONSerialization.data(withJSONObject: records, options: [.prettyPrinted, .sortedKeys])
                      try! data.write(to: output.appendingPathComponent("native-appkit-screens.json"))
                      finish("PASS_COMPLETE native AppKit architecture=\(architecture)", 0)
                    }
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}
func placement() {
  guard index < candidates.count else { interactions(); return }
  let (screen, anchor, label) = candidates[index]
  tray.present(anchor: anchor, screen: screen)
  let panel = card()
  later {
    require(screen.visibleFrame.insetBy(dx: 3, dy: 3).contains(panel.frame), "panel clipped on \(label)")
    require(panel.screen == screen, "wrong monitor on \(label)")
    require(panel.backingScaleFactor == screen.backingScaleFactor, "wrong backing scale on \(label)")
    print("PASS native placement \(label) frame=\(panel.frame) scale=\(panel.backingScaleFactor)")
    if label.hasSuffix("-top-right") { saveRendering(panel, label) }
    tray.dismiss(); index += 1; later { placement() }
  }
}
#if arch(arm64)
let architecture = "arm64"
#elseif arch(x86_64)
let architecture = "x86_64"
#else
let architecture = "unknown"
#endif
var operatingSystem = utsname()
require(uname(&operatingSystem) == 0, "read OS machine architecture")
let osMachine: String = withUnsafeBytes(of: operatingSystem.machine) { bytes in
  String(decoding: bytes.prefix { $0 != 0 }, as: UTF8.self)
}
var translated: Int32 = 0
var translationSize = MemoryLayout<Int32>.size
errno = 0
let translationStatus = sysctlbyname("sysctl.proc_translated", &translated, &translationSize, nil, 0)
let translationError = errno
// Apple documents ENOENT as a native process on systems without this flag.
require(translationStatus == 0 || (translationStatus == -1 && translationError == ENOENT),
  "read Rosetta translation status")
if translationStatus == -1 { translated = 0 }
let identity: [String: Any] = ["process": architecture, "osMachine": osMachine,
  "translated": translated, "translationQueryStatus": translationStatus,
  "translationQueryErrno": translationStatus == 0 ? 0 : translationError]
let identityData = try! JSONSerialization.data(withJSONObject: identity, options: [.prettyPrinted, .sortedKeys])
try! identityData.write(to: output.appendingPathComponent("native-architecture.json"))
print("ARCHITECTURE process=\(architecture) os=\(osMachine) translated=\(translated) queryStatus=\(translationStatus)")
require(architecture != "unknown" && osMachine == architecture, "process and OS architectures match")
require(translated == 0, "native process executes without Rosetta")
print("PASS native process and OS architecture; no Rosetta translation")
require(!screens.isEmpty, "no WindowServer display")
for (i, screen) in screens.enumerated() {
  let a = screen.visibleFrame
  print("DISPLAY index=\(i) name=\(screen.localizedName) frame=\(screen.frame) scale=\(screen.backingScaleFactor)")
  candidates += [
    (screen, NSRect(x: a.maxX - 22, y: a.maxY - 22, width: 22, height: 22), "screen-\(i)-top-right"),
    (screen, NSRect(x: a.minX, y: a.maxY - 22, width: 22, height: 22), "screen-\(i)-top-left"),
    (screen, NSRect(x: a.maxX - 22, y: a.minY, width: 22, height: 22), "screen-\(i)-bottom-right"),
    (screen, NSRect(x: a.minX, y: a.minY, width: 22, height: 22), "screen-\(i)-bottom-left")]
}
later { placement() }
DispatchQueue.main.asyncAfter(deadline: .now() + 45) { finish("FAIL native probe timeout", 1) }
app.run()
