import AppKit
import Foundation
import WebKit

/// The production Porcelain surface. It receives only catalog records and artwork;
/// management credentials and native launch actions never enter JavaScript.
final class LauncherPorcelainView: NSView, WKNavigationDelegate {
  private final class Bridge: NSObject, WKScriptMessageHandler {
    weak var owner: LauncherPorcelainView?
    func userContentController(_ userContentController: WKUserContentController,
                               didReceive message: WKScriptMessage) {
      guard message.frameInfo.isMainFrame, let payload = message.body as? [String: Any] else { return }
      owner?.onMessage?(payload)
    }
  }

  let webView: WKWebView
  private let bridge: Bridge
  private let resourceRoot: URL
  var onMessage: (([String: Any]) -> Void)?
  var onFailure: ((String) -> Void)?
  private(set) var ready = false
  private var isTornDown = false
  private let artworkCache = NSCache<NSString, NSDictionary>()
  private let artworkQueue = DispatchQueue(label: "com.meadeo.aih.launcher.porcelain.artwork", qos: .userInitiated)
  private var pendingArtwork = Set<String>()

  static var hasResources: Bool { resourceDirectory() != nil }

  static func make() -> LauncherPorcelainView? {
    resourceDirectory().map { LauncherPorcelainView(root: $0) }
  }

  private static func resourceDirectory() -> URL? {
    let bundled = Bundle.main.resourceURL?.appendingPathComponent("launcher-porcelain", isDirectory: true)
    // Development bridge: the already-running server's older builder does not
    // copy resource directories. A sibling staged by the updated installer is
    // accepted only when the complete offline resource set exists.
    let staged = Bundle.main.bundleURL.deletingLastPathComponent().appendingPathComponent("launcher-porcelain", isDirectory: true)
    for root in [bundled, staged].compactMap({ $0 }) {
      if ["index.html", "fonts/Inter.ttf", "fonts/NotoSansSC.ttf"].allSatisfy({
        FileManager.default.fileExists(atPath: root.appendingPathComponent($0).path)
      }) { return root }
    }
    return nil
  }

  private init(root: URL) {
    resourceRoot = root
    bridge = Bridge()
    let config = SharedLocalWebKit.makeOfflineConfiguration()
    config.userContentController.add(bridge, name: "launcher")
    webView = WKWebView(frame: .zero, configuration: config)
    super.init(frame: .zero)
    bridge.owner = self
    wantsLayer = true
    layer?.cornerRadius = 24
    layer?.cornerCurve = .continuous
    layer?.masksToBounds = true
    let glass = NSVisualEffectView()
    glass.material = .popover
    glass.blendingMode = .behindWindow
    glass.state = .active
    appearance = NSAppearance(named: .aqua)
    glass.appearance = appearance
    webView.appearance = appearance
    webView.navigationDelegate = self
    webView.setValue(false, forKey: "drawsBackground")
    webView.underPageBackgroundColor = .clear
    for view in [glass, webView] as [NSView] {
      view.translatesAutoresizingMaskIntoConstraints = false
      addSubview(view)
      NSLayoutConstraint.activate([
        view.leadingAnchor.constraint(equalTo: leadingAnchor),
        view.trailingAnchor.constraint(equalTo: trailingAnchor),
        view.topAnchor.constraint(equalTo: topAnchor),
        view.bottomAnchor.constraint(equalTo: bottomAnchor)
      ])
    }
    artworkCache.totalCostLimit = 32 * 1024 * 1024
    webView.loadFileURL(root.appendingPathComponent("index.html"), allowingReadAccessTo: root)
  }

  required init?(coder: NSCoder) { nil }

  deinit {
    teardown()
  }

  func teardown() {
    guard !isTornDown else { return }
    isTornDown = true
    ready = false
    onMessage = nil
    onFailure = nil
    clearArtwork()
    webView.configuration.userContentController.removeScriptMessageHandler(forName: "launcher")
    SharedLocalWebKit.dispose(webView)
  }

  func markReady() { ready = true }

  func send(_ message: [String: Any]) {
    guard ready, let data = try? JSONSerialization.data(withJSONObject: message),
          let json = String(data: data, encoding: .utf8) else { return }
    webView.evaluateJavaScript("window.aihLauncher.receive(\(json))", completionHandler: nil)
  }

  func sendCatalog(_ apps: [LauncherApp]) {
    send(["type": "catalog", "apps": apps.map {
      ["id": $0.id, "name": $0.name, "subtitle": $0.subtitle, "path": $0.path,
       "kind": $0.kind, "aliases": $0.aliases, "boost": $0.boost] as [String: Any]
    }])
  }

  func clearArtwork() {
    artworkCache.removeAllObjects()
    pendingArtwork.removeAll()
  }

  func sendArtwork(for app: LauncherApp) {
    let path = app.icon.isEmpty ? app.path : app.icon
    let key = path as NSString
    if let cached = artworkCache.object(forKey: key) as? [String: Any] {
      send(cached.merging(["type": "icon", "id": app.id]) { _, new in new })
      return
    }
    guard pendingArtwork.insert(app.id).inserted else { return }
    artworkQueue.async { [weak self] in
      let result = Self.renderArtwork(path: path)
      DispatchQueue.main.async {
        guard let self else { return }
        self.pendingArtwork.remove(app.id)
        guard let result else { return }
        self.artworkCache.setObject(result as NSDictionary, forKey: key, cost: 112 * 112 * 4)
        self.send(result.merging(["type": "icon", "id": app.id]) { _, new in new })
      }
    }
  }

  /// Rasterize the genuine NSWorkspace artwork at Retina resolution, preserving
  /// transparency and shape. Derive a restrained hue from opaque, saturated pixels.
  private static func renderArtwork(path: String) -> [String: Any]? {
    guard !path.isEmpty else { return nil }
    let image = NSWorkspace.shared.icon(forFile: path)
    let size = 112
    guard let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
        colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0),
        let context = NSGraphicsContext(bitmapImageRep: bitmap) else { return nil }
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = context
    context.imageInterpolation = .high
    NSColor.clear.setFill()
    NSBezierPath(rect: NSRect(x: 0, y: 0, width: size, height: size)).fill()
    image.draw(in: NSRect(x: 0, y: 0, width: size, height: size), from: .zero, operation: .sourceOver, fraction: 1)
    NSGraphicsContext.restoreGraphicsState()
    guard let png = bitmap.representation(using: .png, properties: [:]) else { return nil }
    var r = 0.0, g = 0.0, b = 0.0, weight = 0.0
    for y in stride(from: 4, to: size - 4, by: 4) {
      for x in stride(from: 4, to: size - 4, by: 4) {
        guard let c = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.sRGB), c.alphaComponent > 0.7 else { continue }
        let rr = Double(c.redComponent), gg = Double(c.greenComponent), bb = Double(c.blueComponent)
        let w = max(rr, gg, bb) - min(rr, gg, bb)
        guard w > 0.14 else { continue }
        r += rr * w; g += gg * w; b += bb * w; weight += w
      }
    }
    let base: [Double] = [99.0, 132.0, 185.0]
    var rgb: [Int] = base.map { Int($0) }
    if weight > 1.0 {
      let channels: [Double] = [r, g, b]
      for i in channels.indices {
        let normalized: Double = channels[i] / weight * 255.0
        let blended: Double = normalized * 0.72 + base[i] * 0.28
        let clamped: Double = max(48.0, min(215.0, blended))
        rgb[i] = Int(clamped.rounded())
      }
    }
    return ["url": "data:image/png;base64," + png.base64EncodedString(),
            "tone": rgb.map(String.init).joined(separator: ",")]
  }

  func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
               decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
    let expected = resourceRoot.appendingPathComponent("index.html").standardizedFileURL
    decisionHandler(action.request.url?.standardizedFileURL == expected ? .allow : .cancel)
  }

  func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
    onFailure?(error.localizedDescription)
  }

  func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
    onFailure?("Porcelain renderer terminated")
  }
}

final class LauncherHostPanel: NSPanel {
  var onKeyEvent: ((NSEvent) -> Bool)?
  var onCancel: (() -> Void)?

  override var canBecomeKey: Bool { true }
  override var canBecomeMain: Bool { false }

  override func sendEvent(_ event: NSEvent) {
    if event.type == .keyDown, let handler = onKeyEvent, handler(event) { return }
    super.sendEvent(event)
  }

  override func cancelOperation(_ sender: Any?) {
    onCancel?()
  }
}


// The status item is native; the card is ours, not an NSMenu.
final class LauncherTrayPopover: NSObject {
  private let open: () -> Void
  private let quit: () -> Void
  private var item: NSStatusItem?
  private var panel: TrayPanel?
  private var outsideMonitor: Any?
  private var localMonitor: Any?
  private var focusObservers: [(NotificationCenter, NSObjectProtocol)] = []
  private var shortcut = "⌥Space"
  private var suppressUntil = Date.distantPast
  private static func color(_ r: CGFloat, _ g: CGFloat, _ b: CGFloat) -> NSColor {
    NSColor(srgbRed: r/255, green: g/255, blue: b/255, alpha: 1)
  }
  init(open: @escaping () -> Void, quit: @escaping () -> Void) {
    self.open = open; self.quit = quit
    super.init()
  }
  func configure(enabled: Bool, shortcut: String) {
    self.shortcut = shortcut
    guard enabled else { remove(); return }
    if item != nil { return }
    let status = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    if let button = status.button {
      let image = NSImage(size: NSSize(width: 18, height: 18), flipped: true) { rect in
        NSColor.black.setStroke()
        let p = NSBezierPath()
        p.lineWidth = 1.5; p.lineCapStyle = .round; p.lineJoinStyle = .round
        p.move(to: NSPoint(x: 2, y: 15)); p.line(to: NSPoint(x: 9, y: 2)); p.line(to: NSPoint(x: 16, y: 15))
        p.move(to: NSPoint(x: 5, y: 15)); p.line(to: NSPoint(x: 13, y: 15))
        p.move(to: NSPoint(x: 7, y: 11)); p.line(to: NSPoint(x: 9, y: 7)); p.stroke()
        return true
      }
      image.isTemplate = true
      button.image = image; button.toolTip = "AI Home Launch"
      button.target = self; button.action = #selector(toggle)
      button.sendAction(on: [.leftMouseUp, .rightMouseUp])
    }
    item = status
  }
  @objc private func toggle() {
    if panel?.isVisible == true { dismiss(); return }
    guard Date() >= suppressUntil, let button = item?.button,
          let window = button.window else { return }
    let anchor = window.convertToScreen(button.convert(button.bounds, to: nil))
    present(anchor: anchor, screen: window.screen ?? NSScreen.main)
  }
  // Keep native placement separate from the status-item event adapter. Both
  // paths use AppKit screen points; backing scale is managed by NSWindow.
  func present(anchor: NSRect, screen: NSScreen?) {
    if panel != nil { dismiss() }
    let card = TrayPanel(contentRect: NSRect(x: 0, y: 0, width: 260, height: 184),
                         styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: true)
    card.isReleasedWhenClosed = false; card.isFloatingPanel = true; card.level = .popUpMenu
    card.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
    card.isOpaque = false; card.backgroundColor = .clear; card.hasShadow = true
    card.hidesOnDeactivate = false
    let view = TrayCard(frame: NSRect(x: 0, y: 0, width: 260, height: 184), shortcut: shortcut,
      open: { [weak self] in self?.dismiss(); self?.open() },
      quit: { [weak self] in self?.dismiss(); self?.quit() })
    card.contentView = view
    card.onEscape = { [weak self] in self?.dismiss() }
    card.onNavigate = { [weak view] direction in view?.navigate(direction) }
    card.onConfirm = { [weak view] in view?.confirm() }
    let area = screen?.visibleFrame ?? anchor.insetBy(dx: -300, dy: -300)
    let x = min(max(anchor.midX - 130, area.minX + 4), max(area.minX + 4, area.maxX - 264))
    let y = min(max(anchor.minY - 190, area.minY + 4), max(area.minY + 4, area.maxY - 188))
    card.setFrameOrigin(NSPoint(x: x, y: y))
    panel = card
    card.makeKeyAndOrderFront(nil)
    observeDismissal(for: card)
    outsideMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] _ in
      self?.dismiss()
    }
    localMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] event in
      guard let self else { return event }
      if event.window !== self.panel && event.window !== self.item?.button?.window { self.dismiss() }
      return event
    }
  }
  private func observeDismissal(for card: NSPanel) {
    let local = NotificationCenter.default
    let workspace = NSWorkspace.shared.notificationCenter
    func observe(_ center: NotificationCenter, _ name: Notification.Name, object: Any? = nil) {
      let token = center.addObserver(forName: name, object: object, queue: .main) { [weak self] _ in
        self?.dismiss()
      }
      focusObservers.append((center, token))
    }
    // A nonactivating panel can lose keyboard focus without its owning app
    // deactivating. Mouse monitoring alone misses keyboard/app/Space switches.
    observe(local, NSWindow.didResignKeyNotification, object: card)
    observe(local, NSApplication.didChangeScreenParametersNotification)
    observe(workspace, NSWorkspace.activeSpaceDidChangeNotification)
    observe(workspace, NSWorkspace.sessionDidResignActiveNotification)
    observe(workspace, NSWorkspace.screensDidSleepNotification)
    let token = workspace.addObserver(forName: NSWorkspace.didActivateApplicationNotification,
                                      object: nil, queue: .main) { [weak self] event in
      guard let app = event.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication,
            app.processIdentifier != ProcessInfo.processInfo.processIdentifier else { return }
      self?.dismiss()
    }
    focusObservers.append((workspace, token))
  }
  func handleEscape() -> Bool {
    guard let panel, panel.isVisible, panel.isKeyWindow else { return false }
    dismiss()
    return true
  }
  func dismiss() {
    // Remove observers before ordering out: orderOut can itself resign key.
    let observers = focusObservers
    focusObservers.removeAll()
    observers.forEach { $0.0.removeObserver($0.1) }
    if let outsideMonitor { NSEvent.removeMonitor(outsideMonitor); self.outsideMonitor = nil }
    if let localMonitor { NSEvent.removeMonitor(localMonitor); self.localMonitor = nil }
    panel?.orderOut(nil); panel = nil
    suppressUntil = Date().addingTimeInterval(0.12)
  }
  func remove() {
    dismiss()
    if let item { NSStatusBar.system.removeStatusItem(item); self.item = nil }
  }
  private final class TrayPanel: NSPanel {
    var onEscape: (() -> Void)?
    var onNavigate: ((Int) -> Void)?
    var onConfirm: (() -> Void)?
    override var canBecomeKey: Bool { true }
    override func keyDown(with event: NSEvent) {
      switch event.keyCode {
      case 53: onEscape?()
      case 125: onNavigate?(1)
      case 126: onNavigate?(-1)
      case 48: onNavigate?(event.modifierFlags.contains(.shift) ? -1 : 1)
      case 36, 49, 76: onConfirm?()
      default: super.keyDown(with: event)
      }
    }
  }
  private final class TrayCard: NSView {
    override var isFlipped: Bool { true }
    private var rows: [TrayRow] = []
    private var selected = 0
    init(frame: NSRect, shortcut: String, open: @escaping () -> Void, quit: @escaping () -> Void) {
      super.init(frame: frame)
      wantsLayer = true
      layer?.backgroundColor = color(248,249,251).cgColor
      layer?.cornerRadius = 13; layer?.borderWidth = 1; layer?.borderColor = color(220,223,229).cgColor
      layer?.masksToBounds = true
      let label = NSTextField(labelWithString: "AI Home Launch")
      label.font = .systemFont(ofSize: 15, weight: .semibold); label.textColor = color(24,29,37)
      label.frame = NSRect(x: 51, y: 20, width: 195, height: 24)
      addSubview(label)
      rows = [TrayRow(frame: NSRect(x: 8, y: 70, width: 244, height: 50), title: "打开启动器", shortcut: shortcut, quit: false, action: open),
              TrayRow(frame: NSRect(x: 8, y: 132, width: 244, height: 44), title: "退出 AIH 桌面助手", shortcut: "", quit: true, action: quit)]
      rows.forEach(addSubview)
    }
    required init?(coder: NSCoder) { fatalError("init(coder:) unsupported") }
    override func draw(_ dirtyRect: NSRect) {
      color(229,236,247).setFill()
      NSBezierPath(roundedRect: NSRect(x:17,y:17,width:26,height:26), xRadius:7,yRadius:7).fill()
      color(57,94,155).setStroke()
      let p=NSBezierPath(); p.lineWidth=1.7; p.lineCapStyle = .round; p.lineJoinStyle = .round
      p.move(to:NSPoint(x:22,y:37));p.line(to:NSPoint(x:30,y:22));p.line(to:NSPoint(x:38,y:37))
      p.move(to:NSPoint(x:26,y:37));p.line(to:NSPoint(x:34,y:37))
      p.move(to:NSPoint(x:28,y:33));p.line(to:NSPoint(x:30,y:29));p.stroke()
      color(220,223,229).setFill()
      NSRect(x:9,y:65,width:242,height:1).fill();NSRect(x:9,y:126,width:242,height:1).fill()
    }
    func navigate(_ direction: Int) { selected = (selected + direction + rows.count) % rows.count; for (i,row) in rows.enumerated() { row.keyboardSelected = i == selected } }
    func confirm() { rows[selected].action() }
  }
  private final class TrayRow: NSView {
    override var isFlipped: Bool { true }
    let action: () -> Void
    let title: String
    let shortcut: String
    let quit: Bool
    private var hover = false
    var keyboardSelected = false { didSet { needsDisplay = true } }
    init(frame: NSRect, title: String, shortcut: String, quit: Bool, action: @escaping () -> Void) {
      self.title=title;self.shortcut=shortcut;self.quit=quit;self.action=action;super.init(frame:frame)
      setAccessibilityElement(true);setAccessibilityRole(.button);setAccessibilityLabel(title)
    }
    required init?(coder: NSCoder) { fatalError("init(coder:) unsupported") }
    override func updateTrackingAreas() {
      trackingAreas.forEach(removeTrackingArea)
      addTrackingArea(NSTrackingArea(rect: bounds, options:[.activeAlways,.mouseEnteredAndExited,.inVisibleRect], owner:self,userInfo:nil))
      super.updateTrackingAreas()
    }
    override func mouseEntered(with event:NSEvent) { hover=true;needsDisplay=true;NSCursor.pointingHand.push() }
    override func mouseExited(with event:NSEvent) { hover=false;needsDisplay=true;NSCursor.pop() }
    override func mouseUp(with event:NSEvent) { if bounds.contains(convert(event.locationInWindow,from:nil)) { action() } }
    override func accessibilityPerformPress() -> Bool { action();return true }
    override func draw(_ dirtyRect:NSRect) {
      if hover || keyboardSelected { color(232,238,247).setFill();NSBezierPath(roundedRect:bounds,xRadius:8,yRadius:8).fill() }
      let cy=bounds.midY
      color(78,99,131).setStroke()
      let p=NSBezierPath();p.lineWidth=1.6;p.lineCapStyle = .round;p.lineJoinStyle = .round
      if quit {
        p.move(to:NSPoint(x:15,y:cy-6));p.line(to:NSPoint(x:11,y:cy-6));p.line(to:NSPoint(x:11,y:cy+6));p.line(to:NSPoint(x:15,y:cy+6))
        p.move(to:NSPoint(x:15,y:cy));p.line(to:NSPoint(x:24,y:cy))
        p.move(to:NSPoint(x:20,y:cy-4));p.line(to:NSPoint(x:24,y:cy));p.line(to:NSPoint(x:20,y:cy+4))
      } else {
        p.appendOval(in:NSRect(x:11,y:cy-7,width:10,height:10));p.move(to:NSPoint(x:19,y:cy+1));p.line(to:NSPoint(x:24,y:cy+6))
      }
      p.stroke()
      let style=NSMutableParagraphStyle();style.lineBreakMode = .byTruncatingTail
      (title as NSString).draw(in:NSRect(x:32,y:cy-10,width:shortcut.isEmpty ? 204 : 128,height:22),withAttributes:[.font:NSFont.systemFont(ofSize:14),.foregroundColor:color(24,29,37),.paragraphStyle:style])
      if !shortcut.isEmpty {
        style.alignment = .right
        (shortcut as NSString).draw(in:NSRect(x:160,y:cy-9,width:76,height:20),withAttributes:[.font:NSFont.systemFont(ofSize:12),.foregroundColor:color(98,105,115),.paragraphStyle:style])
      }
    }
  }
}
