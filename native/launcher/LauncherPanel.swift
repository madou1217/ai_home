import AppKit
import ApplicationServices
import CoreGraphics
import Darwin
import Foundation
import QuartzCore

/// C-convention CGEventTap callback forwarding directly to the owning LauncherPanel.
private let launcherEventTapCallback: CGEventTapCallBack = { proxy, type, event, refcon in
  guard let refcon else { return Unmanaged.passUnretained(event) }
  let owner = Unmanaged<LauncherPanel>.fromOpaque(refcon).takeUnretainedValue()
  return owner.handleTapEvent(proxy: proxy, type: type, event: event)
}

/// Native macOS application launcher panel (⌥Space) backed by `/v1/management/launcher/*`.
/// Installs a CGEventTap to swallow ⌥Space (preventing NBSP leaks into active text inputs)
/// and falls back gracefully to ShortcutRegistry global monitoring if tap creation fails.
final class LauncherPanel: NSObject, NSWindowDelegate {
  private static let panelWidth: CGFloat = 744
  private static let panelHeight: CGFloat = 556
  private static let cacheTTL: TimeInterval = 300
  private static let singletonRetryInterval: TimeInterval = 0.25
  private static let singletonRetryWindow: TimeInterval = 5.0

  private let emit: ([String: Any]) -> Void
  let panel = LauncherHostPanel(
    contentRect: NSRect(x: 0, y: 0, width: LauncherPanel.panelWidth, height: LauncherPanel.panelHeight),
    styleMask: [.titled, .fullSizeContentView, .nonactivatingPanel],
    backing: .buffered,
    defer: true
  )

  private var porcelain: LauncherPorcelainView?
  private var porcelainFailed = false
  private let porcelainIdleTimer = IdleTeardownTimer()
  private var porcelainSize = NSSize(width: 744, height: 556)
  private var porcelainOpening = false
  private var upgradeQuery: String?
  private let client = LauncherClient()

  private enum SingletonLockResult {
    case acquired
    case occupied
    case failed(String)
  }

  private var enabled = false
  private var singletonLockFD: Int32 = -1
  private(set) var isSingletonBlocked = false
  private var singletonRetryExhausted = false
  private var singletonRetryWorkItem: DispatchWorkItem?
  private var singletonRetryGeneration = 0
  private var singletonRetryDeadline: TimeInterval = 0
  var onSingletonAcquired: (() -> Void)?
  private var configuredShortcut = ShortcutRegistry.defaultLauncherShortcut
  private var tapKeyCode: UInt16 = 49
  private var tapModifiers: CGEventFlags = .maskAlternate
  private var hasValidTapShortcut = true
  private var eventTap: CFMachPort?
  private var eventTapSource: CFRunLoopSource?
  private(set) var isEventTapActive = false
  private var reportedTapFallback = false

  private var cachedApps: [LauncherApp] = []
  private var lastFetchedAt: Date?
  private var isFetching = false
  private var fetchGeneration = 0

  private var previousApp: NSRunningApplication?
  private var outsideClickMonitor: Any?
  private var visibilityGeneration = 0
  private var isHiding = false
  private var transientStatusWorkItem: DispatchWorkItem?

  init(emit: @escaping ([String: Any]) -> Void) {
    self.emit = emit
    super.init()
    panel.title = "AIH Launch"
    panel.appearance = NSAppearance(named: .aqua)
    panel.titleVisibility = .hidden
    panel.titlebarAppearsTransparent = true
    panel.isOpaque = false
    panel.backgroundColor = .clear
    panel.hasShadow = true
    panel.isMovableByWindowBackground = false
    panel.delegate = self
    panel.level = .floating
    panel.hidesOnDeactivate = false
    panel.isReleasedWhenClosed = false
    panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
    for buttonType: NSWindow.ButtonType in [.closeButton, .miniaturizeButton, .zoomButton] {
      panel.standardWindowButton(buttonType)?.isHidden = true
    }
    panel.onKeyEvent = { [weak self] event in self?.handlePanelKey(event) ?? false }
    panel.onCancel = { [weak self] in self?.hide(restoreFocus: true) }
    // Porcelain WKWebView is created lazily on first show() and reclaimed after
    // idle hiding so startup spawns zero WebKit WebContent processes.
  }

  deinit {
    shutdown()
  }

  func shutdown() {
    porcelainIdleTimer.cancel()
    tearDownPorcelainIfIdle(force: true)
    cancelSingletonRetry()
    destroyEventTap()
    removeOutsideClickMonitor()
    releaseSingletonLock()
  }

  // MARK: Configuration & Singleton Lock

  var isAvailable: Bool {
    enabled && client.isConfigured && !porcelainFailed && LauncherPorcelainView.hasResources && singletonLockFD >= 0 && !isSingletonBlocked
  }

  var isSingletonRetrying: Bool {
    singletonRetryWorkItem != nil
  }

  private func acquireSingletonLock() -> SingletonLockResult {
    if singletonLockFD >= 0 {
      return .acquired
    }
    let dirURL = FileManager.default.homeDirectoryForCurrentUser
      .appendingPathComponent("Library/Application Support/AIH", isDirectory: true)
    do {
      try FileManager.default.createDirectory(
        at: dirURL,
        withIntermediateDirectories: true,
        attributes: [.posixPermissions: NSNumber(value: 0o700)]
      )
    } catch {
      return .failed(error.localizedDescription)
    }
    _ = dirURL.path.withCString { Darwin.chmod($0, mode_t(0o700)) }

    let lockPath = dirURL.appendingPathComponent("launcher.lock", isDirectory: false).path
    let fd = lockPath.withCString { Darwin.open($0, O_CREAT | O_RDWR | O_CLOEXEC, mode_t(0o600)) }
    if fd < 0 {
      let err = errno
      let rawError: UnsafeMutablePointer<CChar>? = Darwin.strerror(err)
      let message = rawError.map { String(cString: $0) } ?? "errno=\(err)"
      return .failed(message)
    }
    _ = Darwin.fchmod(fd, mode_t(0o600))

    // Darwin imports both the C function and the `struct flock` as `flock`;
    // use fcntl(F_SETLK) with an explicit record lock instead.
    var record = Darwin.flock()
    record.l_type = Int16(F_WRLCK)
    record.l_whence = Int16(SEEK_SET)
    record.l_start = 0
    record.l_len = 0
    var rc: Int32 = -1
    repeat {
      rc = Darwin.fcntl(fd, F_SETLK, &record)
    } while rc != 0 && errno == EINTR

    if rc == 0 {
      singletonLockFD = fd
      return .acquired
    }
    let err = errno
    _ = Darwin.close(fd)
    if err == EWOULDBLOCK || err == EAGAIN || err == EACCES {
      return .occupied
    }
    let rawError: UnsafeMutablePointer<CChar>? = Darwin.strerror(err)
    let message = rawError.map { String(cString: $0) } ?? "errno=\(err)"
    return .failed(message)
  }

  func releaseSingletonLock() {
    guard singletonLockFD >= 0 else { return }
    let fd = singletonLockFD
    singletonLockFD = -1
    var record = Darwin.flock()
    record.l_type = Int16(F_UNLCK)
    record.l_whence = Int16(SEEK_SET)
    _ = Darwin.fcntl(fd, F_SETLK, &record)
    _ = Darwin.close(fd)
  }

  private func startSingletonRetry() {
    cancelSingletonRetry()
    singletonRetryDeadline = ProcessInfo.processInfo.systemUptime + Self.singletonRetryWindow
    scheduleNextSingletonRetry()
  }

  private func cancelSingletonRetry() {
    singletonRetryGeneration += 1
    singletonRetryWorkItem?.cancel()
    singletonRetryWorkItem = nil
    singletonRetryDeadline = 0
  }

  private func scheduleNextSingletonRetry() {
    let gen = singletonRetryGeneration
    let work = DispatchWorkItem { [weak self] in
      guard let self, self.singletonRetryGeneration == gen else { return }
      self.singletonRetryWorkItem = nil
      self.handleSingletonRetryTick()
    }
    singletonRetryWorkItem = work
    DispatchQueue.main.asyncAfter(deadline: .now() + Self.singletonRetryInterval, execute: work)
  }

  private func handleSingletonRetryTick() {
    guard enabled && client.isConfigured else {
      cancelSingletonRetry()
      return
    }
    switch acquireSingletonLock() {
    case .acquired:
      cancelSingletonRetry()
      isSingletonBlocked = false
      singletonRetryExhausted = false
      activateConfiguredShortcut(shortcutChanged: true)
      onSingletonAcquired?()
    case .occupied:
      if ProcessInfo.processInfo.systemUptime < singletonRetryDeadline {
        scheduleNextSingletonRetry()
      } else {
        cancelSingletonRetry()
        isSingletonBlocked = true
        singletonRetryExhausted = true
        destroyEventTap()
        reportedTapFallback = false
        hide(restoreFocus: false)
        emit([
          "type": "status",
          "trusted": AXIsProcessTrusted(),
          "detail": "启动器已在另一个 AIH 桌面实例中运行（单例）"
        ])
      }
    case .failed(let reason):
      cancelSingletonRetry()
      isSingletonBlocked = true
      singletonRetryExhausted = true
      destroyEventTap()
      reportedTapFallback = false
      hide(restoreFocus: false)
      emit([
        "type": "status",
        "trusted": AXIsProcessTrusted(),
        "detail": "启动器单例锁获取失败（\(reason)），已禁用本实例启动器"
      ])
    }
  }

  private func activateConfiguredShortcut(shortcutChanged: Bool) {
    if let parsed = Self.parseShortcut(configuredShortcut) {
      tapKeyCode = parsed.keyCode
      tapModifiers = parsed.modifiers
      hasValidTapShortcut = true
    } else {
      hasValidTapShortcut = false
      destroyEventTap()
      emit([
        "type": "status",
        "trusted": AXIsProcessTrusted(),
        "detail": "启动器快捷键「\(configuredShortcut)」缺少修饰键或不受支持，已停用 CGEventTap（防止吞噬普通按键）"
      ])
    }

    if hasValidTapShortcut && (shortcutChanged || !isEventTapActive) {
      reconcileEventTap()
    }
  }

  func configure(origin nextOrigin: String, managementKey nextKey: String, shortcut nextShortcut: String, enabled nextEnabled: Bool) {
    let endpointChanged = client.configure(origin: nextOrigin, managementKey: nextKey)
    let normalizedShortcut = nextShortcut.trimmingCharacters(in: .whitespacesAndNewlines)
    let resolvedShortcut = normalizedShortcut.isEmpty ? ShortcutRegistry.defaultLauncherShortcut : normalizedShortcut
    let shortcutChanged = resolvedShortcut != configuredShortcut
    if shortcutChanged { setShortcutOwnership(false) }
    configuredShortcut = resolvedShortcut
    enabled = nextEnabled


    if endpointChanged {
      cachedApps = []
      lastFetchedAt = nil
      porcelain?.clearArtwork()
      porcelain?.sendCatalog([])
    }

    if !enabled || !client.isConfigured {
      cancelSingletonRetry()
      isSingletonBlocked = false
      singletonRetryExhausted = false
      releaseSingletonLock()
      destroyEventTap()
      reportedTapFallback = false
      hide(restoreFocus: false)
      tearDownPorcelainIfIdle(force: true)
      return
    }

    switch acquireSingletonLock() {
    case .acquired:
      cancelSingletonRetry()
      isSingletonBlocked = false
      singletonRetryExhausted = false
    case .occupied:
      destroyEventTap()
      reportedTapFallback = false
      hide(restoreFocus: false)
      if isSingletonRetrying {
        // Initial 5s handoff retry window already active; keep retrying until deadline.
        return
      }
      if !singletonRetryExhausted {
        isSingletonBlocked = false
        startSingletonRetry()
        return
      }
      isSingletonBlocked = true
      emit([
        "type": "status",
        "trusted": AXIsProcessTrusted(),
        "detail": "启动器已在另一个 AIH 桌面实例中运行（单例）"
      ])
      return
    case .failed(let reason):
      cancelSingletonRetry()
      isSingletonBlocked = true
      singletonRetryExhausted = true
      destroyEventTap()
      reportedTapFallback = false
      hide(restoreFocus: false)
      emit([
        "type": "status",
        "trusted": AXIsProcessTrusted(),
        "detail": "启动器单例锁获取失败（\(reason)），已禁用本实例启动器"
      ])
      return
    }

    activateConfiguredShortcut(shortcutChanged: shortcutChanged)
    if panel.isVisible && endpointChanged {
      refreshAppsInBackground(force: true)
    }
  }

  // MARK: CGEventTap (swallows ⌥Space so NBSP is never typed into active inputs)

  private var ownsConfiguredShortcut = false

  func setShortcutOwnership(_ owned: Bool) {
    ownsConfiguredShortcut = owned
    reconcileEventTap()
  }

  func reconcileEventTap() {
    guard ownsConfiguredShortcut, isAvailable, hasValidTapShortcut else {
      destroyEventTap()
      return
    }
    if isEventTapActive, let tap = eventTap {
      CGEvent.tapEnable(tap: tap, enable: true)
      return
    }
    destroyEventTap()
    let mask = CGEventMask(1) << CGEventMask(CGEventType.keyDown.rawValue)
    guard let tap = CGEvent.tapCreate(
      tap: .cgSessionEventTap,
      place: .headInsertEventTap,
      options: .defaultTap,
      eventsOfInterest: mask,
      callback: launcherEventTapCallback,
      userInfo: Unmanaged.passUnretained(self).toOpaque()
    ) else {
      isEventTapActive = false
      if !reportedTapFallback {
        reportedTapFallback = true
        emit([
          "type": "status",
          "trusted": AXIsProcessTrusted(),
          "detail": "启动器 CGEventTap 创建失败，已回退全局监听（\(configuredShortcut) 可能输入空格）"
        ])
      }
      return
    }
    guard let source = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0) else {
      CFMachPortInvalidate(tap)
      isEventTapActive = false
      return
    }
    CFRunLoopAddSource(CFRunLoopGetMain(), source, .commonModes)
    CGEvent.tapEnable(tap: tap, enable: true)
    eventTap = tap
    eventTapSource = source
    isEventTapActive = true
    reportedTapFallback = false
  }

  func destroyEventTap() {
    if let tap = eventTap {
      CGEvent.tapEnable(tap: tap, enable: false)
      CFMachPortInvalidate(tap)
    }
    if let source = eventTapSource {
      CFRunLoopRemoveSource(CFRunLoopGetMain(), source, .commonModes)
    }
    eventTapSource = nil
    eventTap = nil
    isEventTapActive = false
  }

  fileprivate func handleTapEvent(proxy: CGEventTapProxy, type: CGEventType, event: CGEvent) -> Unmanaged<CGEvent>? {
    return autoreleasepool {
      if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput {
        if let tap = eventTap {
          CGEvent.tapEnable(tap: tap, enable: true)
        }
        return Unmanaged.passUnretained(event)
      }
      guard type == .keyDown, isAvailable else {
        return Unmanaged.passUnretained(event)
      }
      let rawKeyCode = event.getIntegerValueField(.keyboardEventKeycode)
      guard rawKeyCode >= 0 && rawKeyCode <= Int64(UInt16.max) else {
        return Unmanaged.passUnretained(event)
      }
      let keyCode = UInt16(rawKeyCode)
      let relevant: CGEventFlags = [.maskCommand, .maskAlternate, .maskControl, .maskShift]
      let flags = event.flags.intersection(relevant)
      guard keyCode == tapKeyCode && flags == tapModifiers else {
        return Unmanaged.passUnretained(event)
      }
      let isRepeat = event.getIntegerValueField(.keyboardEventAutorepeat) != 0
      if !isRepeat {
        DispatchQueue.main.async { [weak self] in
          self?.toggle()
        }
      }
      // Returning nil swallows the keyDown so Option+Space never inserts NBSP.
      return nil
    }
  }

  private static func parseShortcut(_ value: String) -> (keyCode: UInt16, modifiers: CGEventFlags)? {
    let normalized = value.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !normalized.isEmpty else { return nil }
    var modifiers: CGEventFlags = []
    var rest = ""
    for scalar in normalized.unicodeScalars {
      switch scalar {
      case "⌘": modifiers.insert(.maskCommand)
      case "⌥": modifiers.insert(.maskAlternate)
      case "⌃": modifiers.insert(.maskControl)
      case "⇧": modifiers.insert(.maskShift)
      default: rest.append(String(scalar))
      }
    }
    let tokens = rest.lowercased().split(separator: "+").map(String.init)
    let keyToken = tokens.last?.trimmingCharacters(in: .whitespacesAndNewlines) ?? rest.lowercased()
    for token in tokens.dropLast() {
      switch token.trimmingCharacters(in: .whitespacesAndNewlines) {
      case "cmd", "command": modifiers.insert(.maskCommand)
      case "alt", "option", "opt": modifiers.insert(.maskAlternate)
      case "ctrl", "control": modifiers.insert(.maskControl)
      case "shift": modifiers.insert(.maskShift)
      default: break
      }
    }
    // Reject modifier-less shortcuts (e.g. bare "space") so CGEventTap never swallows normal typing.
    guard !modifiers.isEmpty, let keyCode = Self.keyCodeMap[keyToken] else { return nil }
    return (keyCode, modifiers)
  }

  private static let keyCodeMap: [String: UInt16] = [
    "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8,
    "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
    "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "=": 24, "9": 25,
    "7": 26, "-": 27, "8": 28, "0": 29, "]": 30, "o": 31, "u": 32, "[": 33,
    "i": 34, "p": 35, "l": 37, "j": 38, "k": 40, ",": 43, "n": 45, "m": 46,
    "space": 49
  ]

  // MARK: Visibility & Animations

  func toggle() {
    if panel.isVisible && !isHiding {
      hide(restoreFocus: true)
    } else if isAvailable {
      show()
    }
  }

  func show() {
    guard isAvailable, let view = ensurePorcelain() else { return }
    porcelainIdleTimer.cancel()
    if panel.isVisible && !isHiding {
      panel.makeKeyAndOrderFront(nil)
      panel.orderFrontRegardless()
      panel.makeKey()
      NSApp.activate(ignoringOtherApps: true)
      _ = NSRunningApplication.current.activate(options: [.activateAllWindows, .activateIgnoringOtherApps])
      if view.ready { panel.makeFirstResponder(view.webView); view.send(["type": "focus"]) }
      return
    }
    visibilityGeneration += 1
    isHiding = false
    clearTransientStatus()

    if !panel.isVisible {
      let front = NSWorkspace.shared.frontmostApplication
      if front?.processIdentifier != ProcessInfo.processInfo.processIdentifier {
        previousApp = front
      }
    }

    positionOnMouseScreen()

    let needsRefresh = cachedApps.isEmpty
      || lastFetchedAt == nil
      || Date().timeIntervalSince(lastFetchedAt ?? .distantPast) > Self.cacheTTL
    if needsRefresh {
      refreshAppsInBackground(force: false)
    }

    panel.alphaValue = 0
    panel.makeKeyAndOrderFront(nil)
    panel.orderFrontRegardless()
    panel.makeKey()
    NSApp.activate(ignoringOtherApps: true)
    _ = NSRunningApplication.current.activate(options: [.activateAllWindows, .activateIgnoringOtherApps])
    panel.layoutIfNeeded()
    installOutsideClickMonitor()
    if view.ready { showPorcelain(view) }
  }

  func hide(restoreFocus: Bool = true) {
    guard panel.isVisible, !isHiding else { return }
    removeOutsideClickMonitor()
    clearTransientStatus()
    isHiding = true
    visibilityGeneration += 1
    let gen = visibilityGeneration
    porcelainOpening = false
    porcelain?.send(["type": "hide"])

    NSAnimationContext.runAnimationGroup({ context in
      context.duration = 0.145
      context.timingFunction = CAMediaTimingFunction(name: .easeIn)
      self.panel.animator().alphaValue = 0
    }, completionHandler: { [weak self] in
      guard let self, self.visibilityGeneration == gen else { return }
      self.isHiding = false
      self.panel.orderOut(nil)
      self.panel.alphaValue = 1
      self.schedulePorcelainIdleTeardown()
      let appToRestore = self.previousApp
      self.previousApp = nil
      if restoreFocus, let app = appToRestore, !app.isTerminated {
        _ = app.activate(options: [.activateIgnoringOtherApps])
      }
    })
  }

  /// Escape belongs to the active IME composition session when marked text is present.
  func shouldLetEscapeThrough() -> Bool {
    guard panel.isKeyWindow else { return false }
    if let porcelain { return porcelain.ready } // WebKit handles IME and Escape together.
    return (panel.firstResponder as? NSTextInputClient)?.hasMarkedText() == true
  }

  /// Claims Escape from the global/local monitor when the launcher panel is key.
  func handleGlobalEscape() -> Bool {
    guard !shouldLetEscapeThrough(), panel.isKeyWindow else { return false }
    hide(restoreFocus: true)
    return true
  }

  private func positionOnMouseScreen() {
    let mouse = NSEvent.mouseLocation
    let screen = NSScreen.screens.first(where: { NSMouseInRect(mouse, $0.frame, false) })
      ?? NSScreen.main
      ?? NSScreen.screens.first
    guard let screen else {
      panel.center()
      return
    }
    let visible = screen.visibleFrame
    let size = porcelainSize
    let x = round(visible.midX - size.width / 2)
    let topOffset = round(visible.height * 0.18)
    let y = round(max(visible.minY + 24, visible.maxY - topOffset - size.height))
    panel.setFrame(NSRect(x: x, y: y, width: size.width, height: size.height), display: false)
  }

  private func installOutsideClickMonitor() {
    removeOutsideClickMonitor()
    outsideClickMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] _ in
      guard let self, self.panel.isVisible else { return }
      let point = NSEvent.mouseLocation
      if !NSMouseInRect(point, self.panel.frame, false) {
        self.hide(restoreFocus: false)
      }
    }
  }

  private func removeOutsideClickMonitor() {
    if let monitor = outsideClickMonitor {
      NSEvent.removeMonitor(monitor)
      outsideClickMonitor = nil
    }
  }

  // MARK: Porcelain renderer

  private func ensurePorcelain() -> LauncherPorcelainView? {
    porcelainIdleTimer.cancel()
    if let existing = porcelain { return existing }
    guard !porcelainFailed else { return nil }
    installPorcelain()
    return porcelain
  }

  private func schedulePorcelainIdleTeardown() {
    guard porcelain != nil, !panel.isVisible else { return }
    porcelainIdleTimer.schedule { [weak self] in
      self?.tearDownPorcelainIfIdle(force: false)
    }
  }

  private func tearDownPorcelainIfIdle(force: Bool) {
    guard force || (!panel.isVisible && !isHiding) else { return }
    porcelainIdleTimer.cancel()
    guard let view = porcelain else { return }
    porcelain = nil
    panel.contentView = nil
    view.teardown()
    cachedApps = []
    lastFetchedAt = nil
  }

  private func installPorcelain() {
    guard let view = LauncherPorcelainView.make() else {
      porcelainFailed = true
      emit(["type": "status", "trusted": AXIsProcessTrusted(), "detail": "Porcelain resources missing; launcher unavailable"])
      return
    }
    porcelain = view
    panel.contentView = view
    panel.appearance = NSAppearance(named: .aqua)
    view.onMessage = { [weak self] message in self?.handlePorcelain(message) }
    view.onFailure = { [weak self] message in self?.rendererFailed(message) }
    DispatchQueue.main.asyncAfter(deadline: .now() + 8) { [weak self, weak view] in
      guard let self, let view, self.porcelain === view, !view.ready else { return }
      self.rendererFailed("Porcelain renderer did not become ready")
    }
  }

  private func showPorcelain(_ view: LauncherPorcelainView) {
    view.sendCatalog(cachedApps)
    view.send(["type": "loading", "active": isFetching])
    view.send(["type": "show", "layout": "focus"])
    if let query = upgradeQuery {
      upgradeQuery = nil
      view.send(["type": "handoff-in", "query": query])
    }
    panel.alphaValue = 1
    panel.makeFirstResponder(view.webView)
    view.send(["type": "focus"])
  }

  private func handlePorcelain(_ message: [String: Any]) {
    guard let view = porcelain, let type = message["type"] as? String else { return }
    if type == "font-error" { rendererFailed("Porcelain bundled fonts failed to load"); return }
    if type == "ready" {
      view.markReady()
      if panel.isVisible && !isHiding { showPorcelain(view) }
      return
    }
    guard view.ready else { return }
    switch type {
    case "about":
      DesktopRelease.shared.about("AIH Launcher")
    case "resize":
      guard let width = message["width"] as? Double, let height = message["height"] as? Double,
            width.isFinite, height.isFinite, width >= 640, width <= 750, height >= 150, height <= 590 else { return }
      let size = NSSize(width: width, height: height)
      if size == porcelainSize { return }
      porcelainSize = size
      if panel.isVisible && !isHiding {
        let old = panel.frame
        panel.setFrame(NSRect(x: old.midX - size.width / 2, y: old.maxY - size.height,
                              width: size.width, height: size.height), display: true)
      }
    case "icons":
      guard let ids = message["ids"] as? [String], ids.count <= 16 else { return }
      let wanted = Set(ids)
      for app in cachedApps where wanted.contains(app.id) { view.sendArtwork(for: app) }
    case "close":
      if panel.isVisible { hide() }
    case "open":
      guard panel.isVisible, !isHiding, !porcelainOpening,
            let id = message["id"] as? String, let app = cachedApps.first(where: { $0.id == id }) else { return }
      porcelainOpening = true
      openApp(app)
    default: break
    }
  }

  private func rendererFailed(_ message: String) {
    porcelainIdleTimer.cancel()
    porcelainFailed = true
    porcelainOpening = false
    hide(restoreFocus: true)
    let failedView = porcelain
    porcelain = nil
    panel.contentView = nil
    failedView?.teardown()
    emit(["type": "status", "trusted": AXIsProcessTrusted(), "detail": message])
  }

  func captureUpgradeState(_ completion: @escaping (Bool, String) -> Void) {
    guard panel.isVisible && !isHiding, let view = porcelain, view.ready else { completion(false, ""); return }
    view.webView.evaluateJavaScript("document.querySelector('#query').value") { value, _ in
      completion(true, String((value as? String ?? "").prefix(512)))
    }
  }

  func resumeAfterUpgrade(query: String) {
    upgradeQuery = query
    if isAvailable { show() }
  }

  /// Retire the active UI before releasing the process singleton.
  func retireForUpgrade(_ completion: @escaping () -> Void) {
    destroyEventTap()
    guard panel.isVisible else { completion(); return }
    porcelain?.send(["type": "handoff-out"])
    DispatchQueue.main.asyncAfter(deadline: .now() + 0.23) { [weak self] in
      self?.panel.orderOut(nil)
      completion()
    }
  }

  // MARK: Data & Filtering

  private func refreshAppsInBackground(force: Bool) {
    guard client.isConfigured else {
      porcelain?.send(["type": "status", "message": "本机 Server 未连接", "error": true])
      return
    }
    if isFetching && !force { return }
    isFetching = true
    porcelain?.send(["type": "loading", "active": true])
    fetchGeneration += 1
    let gen = fetchGeneration
    client.fetchApps(refresh: force) { [weak self] result in
      guard let self, self.fetchGeneration == gen else { return }
      self.isFetching = false
      self.porcelain?.send(["type": "loading", "active": false])
      switch result {
      case .success(let payload):
        self.cachedApps = payload.apps
        self.lastFetchedAt = Date()
        self.porcelain?.sendCatalog(payload.apps)
      case .failure:
        self.porcelain?.send(["type": "status", "message": self.cachedApps.isEmpty ? "应用目录加载失败" : "刷新失败，已显示缓存", "error": self.cachedApps.isEmpty])
      }
    }
  }

  private func openApp(_ app: LauncherApp) {
    client.openApp(id: app.id) { [weak self] result in
      guard let self else { return }
      switch result {
      case .success:
        // Invalidate TTL on next show so updated usage recency is reflected promptly.
        self.lastFetchedAt = nil
        self.hide(restoreFocus: false)
      case .failure:
        self.openFallbackLocally(app)
      }
    }
  }

  private func openFallbackLocally(_ app: LauncherApp) {
    guard !app.path.isEmpty, FileManager.default.fileExists(atPath: app.path) else {
      showTransientError("无法打开 \(app.name)")
      return
    }
    let url = URL(fileURLWithPath: app.path)
    let config = NSWorkspace.OpenConfiguration()
    NSWorkspace.shared.openApplication(at: url, configuration: config) { [weak self] _, error in
      DispatchQueue.main.async {
        guard let self else { return }
        if error != nil {
          self.showTransientError("无法打开 \(app.name)")
        } else {
          self.hide(restoreFocus: false)
        }
      }
    }
  }

  private func showTransientError(_ message: String) {
    clearTransientStatus()
    porcelainOpening = false
    porcelain?.send(["type": "status", "message": message, "error": true])
    let work = DispatchWorkItem { [weak self] in
      self?.porcelain?.send(["type": "status", "message": "本地应用", "error": false])
    }
    transientStatusWorkItem = work
    DispatchQueue.main.asyncAfter(deadline: .now() + 1.8, execute: work)
  }

  private func clearTransientStatus() {
    transientStatusWorkItem?.cancel()
    transientStatusWorkItem = nil
  }

  private func handlePanelKey(_ event: NSEvent) -> Bool {
    if porcelain?.ready == true { return false }
    if event.keyCode == 53 { hide(); return true }
    return false
  }

  // MARK: NSWindowDelegate

  func windowDidResignKey(_ notification: Notification) {
    if panel.isVisible && !isHiding {
      hide(restoreFocus: false)
    }
  }

  func windowShouldClose(_ sender: NSWindow) -> Bool {
    hide(restoreFocus: true)
    return false
  }
}
