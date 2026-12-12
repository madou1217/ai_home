import AppKit
import ApplicationServices
import Darwin

func emit(_ event: [String: Any]) {
  guard let bytes = try? JSONSerialization.data(withJSONObject: event), let text = String(data: bytes, encoding: .utf8) else { return }
  print(text)
  fflush(stdout)
}


// A real stdin-only mode: branch before constructing NSApplication, panels,
// SelectionReader, Services, shortcuts or permission/accessibility observers.
// configure is acknowledged but never applied to desktop resources or echoed.
func runTranslationProtocolOnly() {
  var greeted = false
  var configured = false
  let fullApp = CommandLine.arguments.contains("--full-app")
  func fail(_ code: String) {
    emit(["version": 1, "type": "error", "code": code, "message": code, "retryable": false])
  }
  func status() {
    emit(["version": 1, "type": "status", "platform": "darwin", "protocolOnly": true,
          "mode": fullApp ? "full-app" : "helper", "trusted": false, "permission": "none",
          "captureModes": [String](), "configured": configured,
          "detail": "protocol-only; desktop capture and permissions disabled"])
  }
  func receive(_ line: Data) -> Bool {
    guard !line.isEmpty else { return true }
    guard let event = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any],
          let type = event["type"] as? String else {
      fail("desktop_protocol_invalid"); return true
    }
    if let rawVersion = event["version"] {
      guard let version = rawVersion as? NSNumber,
            CFGetTypeID(version) != CFBooleanGetTypeID(), version.doubleValue == 1 else {
        fail("desktop_protocol_version_unsupported"); return true
      }
    }
    if type == "shutdown" {
      emit(["version": 1, "type": "shutdown", "protocolOnly": true]); return false
    }
    if type == "hello" {
      greeted = true
      emit(["version": 1, "type": "ready", "protocolOnly": true])
      status(); return true
    }
    guard greeted else { fail("desktop_protocol_handshake_required"); return true }
    switch type {
    case "configure": configured = true; status()
    case "status": status()
    default: fail("desktop_protocol_only_unsupported")
    }
    return true
  }
  var line = Data()
  var oversized = false
  var buffer = [UInt8](repeating: 0, count: 4096)
  while true {
    // POSIX read returns available pipe bytes; Foundation's read(upToCount:) can
    // wait for the full count/EOF and deadlock hello/ready while stdin stays open.
    let count = buffer.withUnsafeMutableBytes { bytes in
      Darwin.read(STDIN_FILENO, bytes.baseAddress!, bytes.count)
    }
    if count == 0 { break }
    if count < 0 {
      if errno == EINTR { continue }
      fail("desktop_protocol_read_failed")
      return
    }
    for byte in buffer.prefix(count) {
      if byte == 10 {
        if oversized { fail("desktop_protocol_too_large") }
        else if !receive(line) { return }
        line.removeAll(keepingCapacity: true)
        oversized = false
      } else if !oversized {
        if line.count >= 100_000 {
          line.removeAll(keepingCapacity: true); oversized = true
        } else { line.append(byte) }
      }
    }
  }
  if oversized { fail("desktop_protocol_too_large") }
  else if !line.isEmpty { _ = receive(line) }
}

// Finder and ordinary desktop launches have no protocol input. The supervisor
// supplies a pipe; a redirected regular file can also carry protocol messages.
private let interactiveTranslationLaunch: Bool = {
  if CommandLine.arguments.contains("--full-app") { return true }
  var info = stat()
  if fstat(STDIN_FILENO, &info) != 0 { return true }
  return (info.st_mode & S_IFMT) == S_IFCHR
}()

final class TranslationApp: NSObject, NSApplicationDelegate {
  let fullApp = interactiveTranslationLaunch
  let reader = SelectionReader()
  let panel = TranslationPanel(emit: emit)
  // ChatPanel、QuickChatWindow、Lumen Orbit / Library 全部按需懒加载，并在空闲后自动回收。
  private var _chatPanel: ChatPanel?
  // ⌘⌥C / 「AIH Chat 选中内容」打开的是 WebUI chat/work 的快捷唤起壳；旧的原生
  // ChatPanel 仅在拿不到本机 server 地址时兜底。
  private var _quickChat: QuickChatWindow?
  var quickChatAvailable = false
  private var quickChatOrigin = ""
  private var quickChatKey = ""
  private var _quickOrbit: V15OrbitController?
  private var _workspaceWindow: V15LibraryWindow?
  private let workspaceIdleTimer = IdleTeardownTimer()
  let launcherPanel = LauncherPanel(emit: emit)
  private var launcherOrigin = ""
  private var launcherKey = ""
  private var launcherEnabled = false
  private var lastConfigureEvent: [String: Any]?
  private lazy var launcherTray = LauncherTrayPopover(open: { [weak self] in
    self?.launcherPanel.show()
  }, quit: {
    emit(["version": 1, "type": "error", "code": "desktop_helper_user_exit", "message": "用户从托盘退出桌面助手", "retryable": false])
    NSApp.terminate(nil)
  })

  private enum DesktopModule: String {
    case translation
    case chat
    case clipboard
    case launcher

    var displayName: String {
      switch self {
      case .translation: return "AIH 划词翻译"
      case .chat: return "AIH Quick Chat"
      case .clipboard: return "Lumen 剪贴板"
      case .launcher: return "AIH 启动器"
      }
    }
  }
  private enum PendingClipboardAction { case orbit, workspace }
  private static let suppressedPromptsDefaultsKey = "aih.desktop.suppressedDisabledShortcutPrompts"
  private var suppressedDisabledPrompts: Set<String> = Set(
    UserDefaults.standard.stringArray(forKey: "aih.desktop.suppressedDisabledShortcutPrompts") ?? []
  )
  private var pendingClipboardOpen: PendingClipboardAction?
  private var pendingLauncherOpen = false
  private var isPresentingEnablePrompt = false

  var helperLease: DesktopHelperLease?
  private var restoredLauncherHandoff = false
  private var clipboardOrigin = ""
  private var clipboardKey = ""
  private var clipboardEnabled = false
  private var quickOrbitPosition = "bottom"
  private struct ShortcutConfig {
    var translation = ShortcutRegistry.defaultTranslationShortcut
    var chat = ShortcutRegistry.defaultChatShortcut
    var translationEnabled = true
    var chatEnabled = true
    var clipboard = V15LibraryPrefs.orbitHotkey
    var clipboardEnabled = false
    var launcher = ShortcutRegistry.defaultLauncherShortcut
    var launcherEnabled = false
  }
  private var lastShortcutConfig = ShortcutConfig()
  private var statusItem: NSStatusItem?
  private var orbitToggleMenuItem: NSMenuItem?
  private var positionMenuItems: [String: NSMenuItem] = [:]
  lazy var shortcutRegistry = ShortcutRegistry { [weak self] message in
    guard let self = self else { return }
    emit(["type": "status", "trusted": AXIsProcessTrusted(), "detail": message])
    self.panel.content.showShortcutStatus(message)
  }
  var monitors: [Any] = []
  private var globalKeyMonitor: Any?
  var lastTrusted: Bool?
  var selectionToken = 0
  private var selectionMouseDown: CGPoint?
  private var selectionDragged = false
  // Set at mouse-down when the gesture began on a menu / button / toolbar etc.
  private var selectionStartedOnControl = false
  var selectionApplicationPID: pid_t = 0
  var activationObserver: NSObjectProtocol?
  var contextSelection: SelectedText?
  let contextMenu = NSMenu()

  private func ensureChatPanel() -> ChatPanel {
    if let existing = _chatPanel { return existing }
    let created = ChatPanel(emit: emit)
    if let event = lastConfigureEvent {
      created.configure(event)
    }
    _chatPanel = created
    return created
  }

  private func ensureQuickChat() -> QuickChatWindow {
    if let existing = _quickChat { return existing }
    let created = QuickChatWindow()
    created.configure(origin: quickChatOrigin, managementKey: quickChatKey)
    _quickChat = created
    return created
  }

  private func ensureQuickOrbit() -> V15OrbitController {
    if let existing = _quickOrbit { return existing }
    let created = V15OrbitController()
    created.onOpenWorkspace = { [weak self] in
      self?.ensureWorkspaceWindow().show()
    }
    created.onOpenWorkspaceWithSelection = { [weak self] itemID in
      self?.ensureWorkspaceWindow().show(selectingItemID: itemID)
    }
    created.configure(
      origin: clipboardOrigin,
      managementKey: clipboardKey,
      enabled: clipboardEnabled,
      position: quickOrbitPosition
    )
    _quickOrbit = created
    return created
  }

  private func ensureWorkspaceWindow() -> V15LibraryWindow {
    workspaceIdleTimer.cancel()
    if let existing = _workspaceWindow { return existing }
    let created = V15LibraryWindow()
    created.onOpenOrbit = { [weak self] in
      self?.ensureQuickOrbit().show()
    }
    created.onQuickOrbitPositionChanged = { [weak self] nextPos in
      guard let self else { return }
      self.quickOrbitPosition = nextPos
      self.updatePositionMenuChecks()
      self._quickOrbit?.configure(
        origin: self.clipboardOrigin,
        managementKey: self.clipboardKey,
        enabled: self.clipboardEnabled,
        position: nextPos
      )
    }
    created.onOrbitHotkeyChanged = { [weak self] nextShortcut in
      guard let self else { return }
      let trimmed = nextShortcut.trimmingCharacters(in: .whitespacesAndNewlines)
      guard !trimmed.isEmpty else { return }
      self.orbitToggleMenuItem?.title = "Quick Orbit \(trimmed)"
      let cfg = self.lastShortcutConfig
      self.registerShortcuts(
        translation: cfg.translation,
        chat: cfg.chat,
        translationEnabled: cfg.translationEnabled,
        chatEnabled: cfg.chatEnabled,
        clipboard: trimmed,
        clipboardEnabled: cfg.clipboardEnabled,
        launcher: cfg.launcher,
        launcherEnabled: cfg.launcherEnabled
      )
    }
    created.onWindowDidClose = { [weak self] in
      self?.scheduleWorkspaceIdleTeardown()
    }
    created.configure(
      origin: clipboardOrigin,
      managementKey: clipboardKey,
      enabled: clipboardEnabled
    )
    _workspaceWindow = created
    return created
  }

  private func scheduleWorkspaceIdleTeardown() {
    guard _workspaceWindow != nil else { return }
    workspaceIdleTimer.schedule { [weak self] in
      guard let self, let win = self._workspaceWindow, !win.window.isVisible else { return }
      self._workspaceWindow = nil
    }
  }

  private var isClipboardReady: Bool {
    clipboardEnabled && (LumenClipboardStore.shared.isConfigured || !clipboardOrigin.isEmpty)
  }

  // Reopening the bundle is an explicit user action, unlike the server-owned
  // background launch. Give the hidden helper a discoverable window entry.
  func applicationWillTerminate(_ notification: Notification) {
    workspaceIdleTimer.cancel()
    removeGlobalKeyMonitor()
    launcherTray.remove()
    launcherPanel.shutdown()
  }

  func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
    if fullApp { panel.openSettings() }
    else if isClipboardReady { ensureWorkspaceWindow().show() }
    else if quickChatAvailable { ensureQuickChat().show() }
    else { ensureChatPanel().openFromShortcut() }
    return true
  }

  private func installApplicationMenu() {
    // Accessory apps still need menu key equivalents for the native text
    // responder chain (copy/paste/undo); editable NSTextViews alone are not enough.
    let menu = NSMenu()
    let appItem = NSMenuItem()
    let appMenu = NSMenu(title: "AIH")
    let services = NSMenu(title: "Services")
    let servicesItem = NSMenuItem(title: "Services", action: nil, keyEquivalent: "")
    servicesItem.submenu = services
    appMenu.addItem(DesktopRelease.shared.menuItem("AIH Translation"))
    DesktopRelease.shared.start("AIH Translation")
    appMenu.addItem(servicesItem)
    NSApp.servicesMenu = services
    appItem.submenu = appMenu
    menu.addItem(appItem)
    let editItem = NSMenuItem()
    let edit = NSMenu(title: "Edit")
    for (title, action, key) in [
      ("Undo", "undo:", "z"), ("Redo", "redo:", "Z"),
      ("Cut", "cut:", "x"), ("Copy", "copy:", "c"),
      ("Paste", "pasteAsPlainText:", "v"), ("Select All", "selectAll:", "a")
    ] {
      edit.addItem(withTitle: title, action: NSSelectorFromString(action), keyEquivalent: key)
    }
    editItem.submenu = edit
    menu.addItem(editItem)
    NSApp.mainMenu = menu
  }

  private func installClipboardStatusItem() {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    if let button = item.button {
      let image = NSImage(systemSymbolName: "doc.on.clipboard", accessibilityDescription: "AIH 剪贴板")
      image?.isTemplate = true
      button.image = image
      button.toolTip = "AIH 剪贴板"
    }
    let menu = NSMenu(title: "AIH 剪贴板")
    let openWorkspace = NSMenuItem(title: "打开剪贴板工作区", action: #selector(openClipboardWorkspaceFromMenu), keyEquivalent: "")
    openWorkspace.target = self
    menu.addItem(openWorkspace)

    let toggleOrbit = NSMenuItem(title: "Quick Orbit \(V15LibraryPrefs.orbitHotkey)", action: #selector(toggleQuickOrbitFromMenu), keyEquivalent: "")
    toggleOrbit.target = self
    orbitToggleMenuItem = toggleOrbit
    menu.addItem(toggleOrbit)

    let openRemoteDesktop = NSMenuItem(title: "远程桌面 (Apollo / Moonlight)", action: #selector(openRemoteDesktopFromMenu), keyEquivalent: "")
    openRemoteDesktop.target = self
    menu.addItem(openRemoteDesktop)

    menu.addItem(NSMenuItem.separator())

    let positionRoot = NSMenuItem(title: "位置", action: nil, keyEquivalent: "")
    let positionMenu = NSMenu(title: "位置")
    positionMenuItems = [:]
    for (value, label) in [("bottom", "底部"), ("left", "左侧"), ("right", "右侧")] {
      let posItem = NSMenuItem(title: label, action: #selector(selectQuickOrbitPositionFromMenu(_:)), keyEquivalent: "")
      posItem.target = self
      posItem.representedObject = value
      posItem.state = (value == quickOrbitPosition) ? .on : .off
      positionMenu.addItem(posItem)
      positionMenuItems[value] = posItem
    }
    positionRoot.submenu = positionMenu
    menu.addItem(positionRoot)

    menu.addItem(.separator())
    menu.addItem(DesktopRelease.shared.menuItem("Lumen"))
    menu.addItem(.separator())
    let quitItem = NSMenuItem(title: "退出 Lumen / 桌面助手", action: #selector(quitDesktopHelperFromMenu), keyEquivalent: "q")
    quitItem.target = self
    menu.addItem(quitItem)
    item.menu = menu
    statusItem = item
  }

  @objc private func openRemoteDesktopFromMenu() {
    let origin = LumenLocalConfigLoader.resolve().origin
    let base = origin.isEmpty ? "http://127.0.0.1:9527" : origin.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
    if let url = URL(string: "\(base)/ui/plugins?plugin=remote-desktop.apps") {
      NSWorkspace.shared.open(url)
    }
  }

  @objc private func quitDesktopHelperFromMenu() {
    emit(["version": 1, "type": "error", "code": "desktop_helper_user_exit", "message": "用户从顶部菜单栏退出桌面助手", "retryable": false])
    NSApp.terminate(nil)
  }

  private func updatePositionMenuChecks() {
    for (value, item) in positionMenuItems {
      item.state = (value == quickOrbitPosition) ? .on : .off
    }
  }

  @objc private func openClipboardWorkspaceFromMenu() {
    if clipboardEnabled {
      ensureWorkspaceWindow().show()
    } else {
      promptEnableAndOpen(module: .clipboard, openClipboardWorkspace: true)
    }
  }

  @objc private func toggleQuickOrbitFromMenu() {
    if clipboardEnabled {
      ensureQuickOrbit().toggle()
    } else {
      promptEnableAndOpen(module: .clipboard, openClipboardWorkspace: false)
    }
  }

  @objc private func selectQuickOrbitPositionFromMenu(_ sender: NSMenuItem) {
    guard let nextPosition = sender.representedObject as? String else { return }
    patchQuickOrbitPosition(nextPosition)
  }

  private func patchQuickOrbitPosition(_ nextPosition: String) {
    let normalized: String
    switch nextPosition.lowercased() {
    case "left": normalized = "left"
    case "right": normalized = "right"
    default: normalized = "bottom"
    }
    guard !clipboardOrigin.isEmpty,
          let url = URL(string: "\(clipboardOrigin)/v1/management/webui/clipboard/settings"),
          let body = try? JSONSerialization.data(withJSONObject: ["quickOrbitPosition": normalized]) else {
      return
    }
    var request = URLRequest(url: url)
    request.httpMethod = "PATCH"
    request.timeoutInterval = 6
    request.setValue("application/json", forHTTPHeaderField: "Content-Type")
    request.setValue("application/json", forHTTPHeaderField: "Accept")
    if !clipboardKey.isEmpty {
      request.setValue("Bearer \(clipboardKey)", forHTTPHeaderField: "Authorization")
    }
    request.httpBody = body
    URLSession.shared.dataTask(with: request) { [weak self] _, response, error in
      guard error == nil, (response as? HTTPURLResponse)?.statusCode == 200 else { return }
      DispatchQueue.main.async {
        guard let self = self else { return }
        self.quickOrbitPosition = normalized
        self.updatePositionMenuChecks()
        self._quickOrbit?.configure(
          origin: self.clipboardOrigin,
          managementKey: self.clipboardKey,
          enabled: self.clipboardEnabled,
          position: normalized
        )
      }
    }.resume()
  }

  func applicationDidFinishLaunching(_ notification: Notification) {
    NSApp.setActivationPolicy(fullApp ? .regular : .accessory)
    installApplicationMenu()
    installClipboardStatusItem()
    panel.onGlobalKeyMonitorDemandChanged = { [weak self] needed in
      self?.reconcileGlobalKeyMonitor(needed: needed)
    }
    LumenInstance.shared.bind(
      workspace: { [weak self] in self?.ensureWorkspaceWindow() },
      orbit: { [weak self] in self?.ensureQuickOrbit() }
    )
    helperLease?.monitor(launcherPanel) { [weak self] in self?.panel.openSettings() }
    if fullApp {
      panel.configure([
        "target": "zh-Hans",
        "autoCopy": false,
        "executionTarget": "direct-provider",
        "languages": [["label": "简体中文", "code": "zh-Hans"]],
        "serverTargets": []
      ])
      panel.openSettings()
    }
    launcherPanel.onSingletonAcquired = { [weak self] in
      guard let self else { return }
      let cfg = self.lastShortcutConfig
      self.launcherTray.configure(enabled: cfg.launcherEnabled && self.launcherPanel.isAvailable, shortcut: cfg.launcher)
      self.registerShortcuts(
        translation: cfg.translation,
        chat: cfg.chat,
        translationEnabled: cfg.translationEnabled,
        chatEnabled: cfg.chatEnabled,
        clipboard: cfg.clipboard,
        clipboardEnabled: cfg.clipboardEnabled,
        launcher: cfg.launcher,
        launcherEnabled: cfg.launcherEnabled
      )
    }
    registerShortcuts()
    // Register the same action as a macOS Services provider. This makes
    // “AIH 翻译选中内容” available from Services in TextEdit, browsers and
    // other AX-aware apps, while the global monitor below keeps the compact
    // contextual menu available when the host app exposes no Services UI.
    NSApp.servicesProvider = self
    // Register the provider explicitly as well as assigning the app-level
    // provider.  The helper is a dynamically built, hidden app under AIH's
    // run directory; explicit registration makes the Services daemon bind the
    // provider name to this live process instead of relying only on the bundle
    // metadata discovered by LaunchServices.
    // The legacy registration API uses a provider *name*, not the bundle
    // identifier. Use the same human-readable name that LaunchServices shows
    // for this helper so older Services hosts can resolve it as well.
    NSRegisterServicesProvider(self, "AIH Translation")
    NSUpdateDynamicServices()
    contextMenu.autoenablesItems = false
    if !fullApp { updateTrust() }
    activationObserver = NSWorkspace.shared.notificationCenter.addObserver(
      forName: NSWorkspace.didActivateApplicationNotification, object: nil, queue: .main
    ) { [weak self] notification in
      guard let self = self else { return }
      let active = notification.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication
      if active?.processIdentifier != self.selectionApplicationPID {
        self.selectionToken += 1
        self.panel.hideTrigger()
      }
    }
    Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in
      if self?.fullApp != true && getppid() == 1 { NSApp.terminate(nil) }
      if self?.fullApp != true { self?.updateTrust() }
    }
    DispatchQueue.global(qos: .utility).async { [weak self] in
      while let line = readLine() {
        guard line.utf8.count < 100000, let bytes = line.data(using: .utf8), let event = (try? JSONSerialization.jsonObject(with: bytes)) as? [String: Any] else { continue }
        DispatchQueue.main.async { self?.receive(event) }
      }
      // A standalone app is not owned by a pipe. EOF only terminates the
      // helper; the full app keeps its settings shell alive.
      if self?.fullApp != true { DispatchQueue.main.async { NSApp.terminate(nil) } }
    }
  }

  private func triggerTranslationFromShortcut() {
    let application = NSWorkspace.shared.frontmostApplication
    if let selection = reader.read(explicit: true, application: application) {
      panel.offer(selection, explicit: true)
    }
    emit(["type": "selection-state", "outcome": reader.lastOutcome, "application": reader.lastApplication])
  }

  private func triggerChatFromShortcut() {
    if quickChatAvailable {
      ensureQuickChat().toggle()
    } else {
      ensureChatPanel().openFromShortcut()
    }
  }

  private func normalizedShortcutKey(_ raw: String) -> String {
    raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
  }

  private func persistSuppressedPrompts() {
    UserDefaults.standard.set(Array(suppressedDisabledPrompts), forKey: Self.suppressedPromptsDefaultsKey)
  }

  /// Plan 1 UX: when a module is disabled in settings and the user presses its
  /// shortcut (or clicks its menu item), ask before enabling & opening it.
  /// Enabled modules never show a prompt — they silently lazy-load on demand.
  private func promptEnableAndOpen(module: DesktopModule, openClipboardWorkspace: Bool = false) {
    guard !isPresentingEnablePrompt else { return }
    isPresentingEnablePrompt = true
    defer { isPresentingEnablePrompt = false }

    let alert = NSAlert()
    alert.alertStyle = .informational
    alert.messageText = "「\(module.displayName)」当前未启用"
    alert.informativeText = "是否立即启用并打开 \(module.displayName)？空闲 3 分钟未用时会自动释放窗口与 WebView 内存。"
    alert.addButton(withTitle: "启用并打开")
    alert.addButton(withTitle: "取消")
    alert.addButton(withTitle: "不再拦截此快捷键")
    NSApp.activate(ignoringOtherApps: true)
    let response = alert.runModal()

    if response == .alertThirdButtonReturn {
      suppressedDisabledPrompts.insert(module.rawValue)
      persistSuppressedPrompts()
      let cfg = lastShortcutConfig
      registerShortcuts(
        translation: cfg.translation,
        chat: cfg.chat,
        translationEnabled: cfg.translationEnabled,
        chatEnabled: cfg.chatEnabled,
        clipboard: cfg.clipboard,
        clipboardEnabled: cfg.clipboardEnabled,
        launcher: cfg.launcher,
        launcherEnabled: cfg.launcherEnabled
      )
      return
    }
    guard response == .alertFirstButtonReturn else { return }

    suppressedDisabledPrompts.remove(module.rawValue)
    persistSuppressedPrompts()
    emit(["type": "module-enable", "module": module.rawValue])

    let cfg = lastShortcutConfig
    switch module {
    case .translation:
      registerShortcuts(
        translation: cfg.translation,
        chat: cfg.chat,
        translationEnabled: true,
        chatEnabled: cfg.chatEnabled,
        clipboard: cfg.clipboard,
        clipboardEnabled: cfg.clipboardEnabled,
        launcher: cfg.launcher,
        launcherEnabled: cfg.launcherEnabled
      )
      triggerTranslationFromShortcut()
    case .chat:
      registerShortcuts(
        translation: cfg.translation,
        chat: cfg.chat,
        translationEnabled: cfg.translationEnabled,
        chatEnabled: true,
        clipboard: cfg.clipboard,
        clipboardEnabled: cfg.clipboardEnabled,
        launcher: cfg.launcher,
        launcherEnabled: cfg.launcherEnabled
      )
      triggerChatFromShortcut()
    case .clipboard:
      pendingClipboardOpen = openClipboardWorkspace ? .workspace : .orbit
      if LumenClipboardStore.shared.isConfigured {
        clipboardEnabled = true
        registerShortcuts(
          translation: cfg.translation,
          chat: cfg.chat,
          translationEnabled: cfg.translationEnabled,
          chatEnabled: cfg.chatEnabled,
          clipboard: cfg.clipboard,
          clipboardEnabled: true,
          launcher: cfg.launcher,
          launcherEnabled: cfg.launcherEnabled
        )
        let action = pendingClipboardOpen
        pendingClipboardOpen = nil
        if action == .workspace { ensureWorkspaceWindow().show() }
        else { ensureQuickOrbit().show() }
      }
    case .launcher:
      pendingLauncherOpen = true
      if !launcherOrigin.isEmpty && !launcherKey.isEmpty {
        launcherEnabled = true
        launcherPanel.configure(origin: launcherOrigin, managementKey: launcherKey, shortcut: cfg.launcher, enabled: true)
        registerShortcuts(
          translation: cfg.translation,
          chat: cfg.chat,
          translationEnabled: cfg.translationEnabled,
          chatEnabled: cfg.chatEnabled,
          clipboard: cfg.clipboard,
          clipboardEnabled: cfg.clipboardEnabled,
          launcher: cfg.launcher,
          launcherEnabled: true
        )
        if launcherPanel.isAvailable {
          pendingLauncherOpen = false
          launcherPanel.show()
        }
      }
    }
  }

  func registerShortcuts(translation: String = ShortcutRegistry.defaultTranslationShortcut,
                         chat: String = ShortcutRegistry.defaultChatShortcut,
                         translationEnabled: Bool = true,
                         chatEnabled: Bool = true,
                         clipboard: String = V15LibraryPrefs.orbitHotkey,
                         clipboardEnabled: Bool = false,
                         launcher: String = ShortcutRegistry.defaultLauncherShortcut,
                         launcherEnabled: Bool = false) {
    lastShortcutConfig = ShortcutConfig(
      translation: translation,
      chat: chat,
      translationEnabled: translationEnabled,
      chatEnabled: chatEnabled,
      clipboard: clipboard,
      clipboardEnabled: clipboardEnabled,
      launcher: launcher,
      launcherEnabled: launcherEnabled
    )

    var descriptors: [ShortcutDescriptor] = [
      ShortcutDescriptor(id: "settings", label: "翻译设置", shortcut: "⌘,", global: false) { [weak self] in
        self?.panel.openSettings()
      }
    ]
    var claimedGlobalShortcuts = Set<String>()

    let translationActive = translationEnabled
    let chatActive = chatEnabled
    let clipboardActive = clipboardEnabled && isClipboardReady
    let launcherActive = launcherEnabled && launcherPanel.isAvailable

    if translationActive {
      claimedGlobalShortcuts.insert(normalizedShortcutKey(translation))
    }
    if chatActive {
      claimedGlobalShortcuts.insert(normalizedShortcutKey(chat))
    }
    if clipboardActive {
      claimedGlobalShortcuts.insert(normalizedShortcutKey(clipboard))
    }
    if launcherActive {
      claimedGlobalShortcuts.insert(normalizedShortcutKey(launcher))
    }

    func canRegisterStandby(module: DesktopModule, shortcut: String) -> Bool {
      let key = normalizedShortcutKey(shortcut)
      guard !key.isEmpty,
            !suppressedDisabledPrompts.contains(module.rawValue),
            !claimedGlobalShortcuts.contains(key) else {
        return false
      }
      claimedGlobalShortcuts.insert(key)
      return true
    }

    if translationActive {
      descriptors.append(ShortcutDescriptor(id: "translation", label: "翻译", shortcut: translation, enabled: true) { [weak self] in
        self?.triggerTranslationFromShortcut()
      })
    } else if canRegisterStandby(module: .translation, shortcut: translation) {
      descriptors.append(ShortcutDescriptor(id: "translation.standby", label: "翻译", shortcut: translation, enabled: true) { [weak self] in
        self?.promptEnableAndOpen(module: .translation)
      })
    }

    if chatActive {
      descriptors.append(ShortcutDescriptor(id: "chat", label: "Chat", shortcut: chat, enabled: true) { [weak self] in
        self?.triggerChatFromShortcut()
      })
    } else if canRegisterStandby(module: .chat, shortcut: chat) {
      descriptors.append(ShortcutDescriptor(id: "chat.standby", label: "Chat", shortcut: chat, enabled: true) { [weak self] in
        self?.promptEnableAndOpen(module: .chat)
      })
    }

    if clipboardActive {
      descriptors.append(ShortcutDescriptor(id: "clipboard", label: "剪贴板", shortcut: clipboard, enabled: true) { [weak self] in
        self?.ensureQuickOrbit().toggle()
      })
    } else if !clipboardEnabled, canRegisterStandby(module: .clipboard, shortcut: clipboard) {
      descriptors.append(ShortcutDescriptor(id: "clipboard.standby", label: "剪贴板", shortcut: clipboard, enabled: true) { [weak self] in
        self?.promptEnableAndOpen(module: .clipboard, openClipboardWorkspace: false)
      })
    }

    if launcherActive {
      descriptors.append(ShortcutDescriptor(id: "launcher", label: "启动器", shortcut: launcher, enabled: true) { [weak self] in
        guard let self, !self.launcherPanel.isEventTapActive else { return }
        self.launcherPanel.toggle()
      })
    } else if !launcherEnabled, !launcherPanel.isSingletonBlocked,
              canRegisterStandby(module: .launcher, shortcut: launcher) {
      descriptors.append(ShortcutDescriptor(id: "launcher.standby", label: "启动器", shortcut: launcher, enabled: true) { [weak self] in
        self?.promptEnableAndOpen(module: .launcher)
      })
    }

    _ = shortcutRegistry.update(descriptors)
    launcherPanel.setShortcutOwnership(launcherActive && shortcutRegistry.owns(launcher, action: "launcher"))
  }

  func updateTrust() {
    let trusted = AXIsProcessTrusted()
    if trusted != lastTrusted {
      lastTrusted = trusted
      emit(["type": "status", "trusted": trusted])
      monitors.forEach { NSEvent.removeMonitor($0) }
      monitors = []
      removeGlobalKeyMonitor()
      if trusted {
        installMonitors()
        reconcileGlobalKeyMonitor(needed: panel.needsGlobalKeyMonitor)
        launcherPanel.reconcileEventTap()
      } else {
        launcherPanel.destroyEventTap()
        panel.close()
      }
    }
  }

  private func removeGlobalKeyMonitor() {
    if let monitor = globalKeyMonitor {
      NSEvent.removeMonitor(monitor)
      globalKeyMonitor = nil
    }
  }

  /// Install the global `.keyDown` monitor only while TranslationPanel is visible
  /// or holds an undoable AX replacement, avoiding continuous per-keystroke OS
  /// event bridging while the helper sits idle.
  private func reconcileGlobalKeyMonitor(needed: Bool) {
    guard needed, AXIsProcessTrusted() else {
      removeGlobalKeyMonitor()
      return
    }
    guard globalKeyMonitor == nil else { return }
    globalKeyMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.keyDown]) { [weak self] event in
      autoreleasepool {
        guard let self else { return }
        if event.keyCode == 53 {
          self.selectionToken += 1
          self.panel.close()
        } else if event.keyCode == 6,
                  event.modifierFlags.contains(.command) || event.modifierFlags.contains(.control) {
          let pid = NSWorkspace.shared.frontmostApplication?.processIdentifier ?? 0
          self.panel.undoReplacementAfterHostShortcut(frontmostPID: pid)
        }
      }
    }
  }

  func installMonitors() {
    if let monitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .leftMouseDragged, .leftMouseUp, .rightMouseDown, .rightMouseUp, .scrollWheel], handler: { [weak self] event in
      autoreleasepool {
      guard let self = self else { return }
      if event.type == .leftMouseDown {
        self.selectionToken += 1
        self.selectionMouseDown = event.cgEvent?.location
        self.selectionDragged = false
        // Choosing a menu item is press-drag-release: the drag would otherwise count as a
        // text selection, and by mouse-up the menu is gone. Decide at the gesture's start.
        self.selectionStartedOnControl = event.cgEvent.map { self.reader.gestureStartsOnControl(at: $0.location) } ?? false
        self.panel.outsideClick()
      } else if event.type == .leftMouseDragged {
        if let start = self.selectionMouseDown, let point = event.cgEvent?.location {
          self.selectionDragged = self.selectionDragged || hypot(point.x - start.x, point.y - start.y) >= 4
        }
      } else if event.type == .leftMouseUp {
        let directTranslation = event.modifierFlags.contains(.control)
          && !event.modifierFlags.contains(.command) && !event.modifierFlags.contains(.option)
          && !self.selectionDragged
        let selectionGesture = directTranslation || self.selectionDragged || event.clickCount >= 2
        let startedOnControl = self.selectionStartedOnControl
        self.selectionMouseDown = nil
        self.selectionDragged = false
        self.selectionStartedOnControl = false
        guard selectionGesture, directTranslation || !startedOnControl else { return }
        emit(["type": "selection-state", "outcome": "mouse-up"])
        let token = self.selectionToken
        // 全局监听副本的 eventTargetUnixProcessID 指向本 helper，不能用来定位选词应用。
        let point = event.cgEvent?.location
        let application = self.reader.applicationAt(point)
        // Web pages own this explicit chord through the browser extension.
        // The host descriptor avoids duplicate native and webpage requests.
        if directTranslation, let application = application,
           let bundleURL = NSWorkspace.shared.urlForApplication(withBundleIdentifier: application.bundleIdentifier ?? ""),
           let types = Bundle(url: bundleURL)?.object(forInfoDictionaryKey: "CFBundleURLTypes") as? [[String: Any]],
           types.contains(where: { (($0["CFBundleURLSchemes"] as? [String]) ?? []).contains(where: { $0 == "http" || $0 == "https" }) }) {
          return
        }
        self.selectionApplicationPID = application?.processIdentifier ?? 0
        // CGEvent/AX 使用屏幕左上原点；AppKit 面板位置使用主屏左下原点。
        let primaryTop = NSScreen.screens.first?.frame.maxY ?? 0
        let panelPoint = point.map { NSPoint(x: $0.x, y: primaryTop - $0.y) }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) {
          guard token == self.selectionToken, AXIsProcessTrusted() else { return }
          if let selection = self.reader.read(explicit: false, application: application, point: point) {
            self.panel.offer(selection, explicit: directTranslation, point: panelPoint)
          }
          emit(["type": "selection-state", "outcome": self.reader.lastOutcome, "application": self.reader.lastApplication,
                "hitPID": self.reader.lastHitPID, "focusPID": self.reader.lastFocusedPID,
                "x": self.reader.lastPoint.x, "y": self.reader.lastPoint.y])
        }
      } else if event.type == .rightMouseDown {
        self.selectionMouseDown = nil
        self.selectionDragged = false
        self.selectionToken += 1
        self.panel.hideTrigger()
      } else if event.type == .rightMouseUp {
        // Never replace the host application's right-click menu. Translation
        // is exposed through Services and the explicit shortcut instead.
        self.contextSelection = nil
      } else if event.type == .scrollWheel {
        self.selectionToken += 1
        self.panel.hideTrigger()
      }
      }
    }) { monitors.append(monitor) }
    if let monitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .leftMouseDown, .rightMouseDown], handler: { [weak self] event in
      if event.type == .keyDown && event.keyCode == 53 {
        if self?.launcherTray.handleEscape() == true { return nil }
        if self?.launcherPanel.shouldLetEscapeThrough() == true { return event }
        if self?.launcherPanel.handleGlobalEscape() == true { return nil }
        if V15QuickLookWindow.shared.isVisible {
          V15QuickLookWindow.shared.closeAnimated()
          return nil
        }
        if self?._quickOrbit?.isVisibleAndKey == true {
          self?._quickOrbit?.hide()
          return nil
        }
        if self?._workspaceWindow?.isKeyWindow == true {
          return event
        }
        self?.selectionToken += 1
        self?.panel.close()
        return nil
      }
      return event
    }) { monitors.append(monitor) }
    emit(["type": "selection-state", "outcome": "monitors-\(monitors.count)"])
  }


  /// macOS Services entry point. The pasteboard is the authoritative text
  /// payload; AX is only used to retain an editable range when the source app
  /// exposes one, so Services can still work in apps with a partial AX tree.
  @objc func translateSelectedText(_ pboard: NSPasteboard, userData: String, error: AutoreleasingUnsafeMutablePointer<NSString?>) {
    guard let raw = pboard.string(forType: .string)?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
      error.pointee = "AIH 未收到可翻译的选中文本" as NSString
      return
    }
    let application = NSWorkspace.shared.frontmostApplication
    let observed = reader.read(explicit: true, application: application)
    // Services owns the payload. AX may still expose an older selection; use
    // it only to retain a replacement target when its text matches exactly.
    let selection = observed?.text == raw
      ? observed!
      : SelectedText(text: raw, editable: false, element: nil, fullValue: raw, selectedRange: nil)
    contextSelection = selection
    DispatchQueue.main.async { [weak self] in
      guard let self = self else { return }
      self.contextSelection = nil
      self.panel.offer(selection, explicit: true)
    }
  }

  /// macOS Services entry point for Chat. The pasteboard carries only the
  /// selected text; ChatPanel owns the JSONL request/session identity.
  @objc func chatSelectedText(_ pboard: NSPasteboard, userData: String, error: AutoreleasingUnsafeMutablePointer<NSString?>) {
    guard let raw = pboard.string(forType: .string)?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
      error.pointee = "AIH 未收到可发送到 Chat 的选中文本" as NSString
      return
    }
    DispatchQueue.main.async { [weak self] in
      guard let self else { return }
      if self.quickChatAvailable { self.ensureQuickChat().reference(text: raw, source: "macos-service") }
      else { self.ensureChatPanel().openFromService(text: raw) }
    }
  }

  func receive(_ event: [String: Any]) {
    switch event["type"] as? String {
    case "hello":
      let version = event["version"] as? Int ?? 1
      if version == 1 {
        emit(["version": 1, "type": "ready"])
      } else {
        emit(["version": 1, "type": "error", "code": "desktop_protocol_version_unsupported", "message": "桌面协议版本不受支持", "retryable": false])
      }
    case "configure":
      lastConfigureEvent = event
      panel.configure(event)
      _chatPanel?.configure(event)
      let quickOrigin = event["quickChatOrigin"] as? String ?? ""
      let quickKey = event["quickChatKey"] as? String ?? ""
      quickChatOrigin = quickOrigin
      quickChatKey = quickKey
      quickChatAvailable = !quickOrigin.isEmpty
      _quickChat?.configure(origin: quickOrigin, managementKey: quickKey)
      let clipOrigin = (event["clipboardOrigin"] as? String ?? "")
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .trimmingCharacters(in: CharacterSet(charactersIn: "/"))
      let clipKey = event["clipboardKey"] as? String ?? ""
      let clipEnabled = event["clipboardEnabled"] as? Bool ?? false
      let rawPos = (event["quickOrbitPosition"] as? String ?? "bottom").lowercased()
      let clipPos = (rawPos == "left" || rawPos == "right") ? rawPos : "bottom"
      clipboardOrigin = clipOrigin
      clipboardKey = clipKey
      clipboardEnabled = clipEnabled
      quickOrbitPosition = clipPos
      updatePositionMenuChecks()
      if !clipEnabled || LumenInstance.shared.isLocal(LumenOpenIntent(kind: .prepare)) {
        LumenScreenshot.shared.configure(enabled: clipEnabled)
      }
      if clipEnabled {
        if !clipOrigin.isEmpty || !clipKey.isEmpty {
          LumenClipboardStore.shared.configure(origin: clipOrigin, managementKey: clipKey, deferNetwork: true)
        } else {
          LumenClipboardStore.shared.ensureConfiguredFromLocalConfig()
        }
      } else {
        LumenClipboardStore.shared.reclaimIdleMemory()
      }
      _quickOrbit?.configure(
        origin: clipOrigin,
        managementKey: clipKey,
        enabled: clipEnabled,
        position: clipPos
      )
      _workspaceWindow?.configure(
        origin: clipOrigin,
        managementKey: clipKey,
        enabled: clipEnabled
      )
      let launcherShortcut = event["launcherShortcut"] as? String ?? ShortcutRegistry.defaultLauncherShortcut
      let nextLauncherOrigin = event["launcherOrigin"] as? String ?? ""
      let nextLauncherKey = event["launcherKey"] as? String ?? ""
      let nextLauncherEnabled = event["launcherEnabled"] as? Bool ?? false
      launcherOrigin = nextLauncherOrigin
      launcherKey = nextLauncherKey
      launcherEnabled = nextLauncherEnabled
      launcherPanel.configure(
        origin: nextLauncherOrigin,
        managementKey: nextLauncherKey,
        shortcut: launcherShortcut,
        enabled: nextLauncherEnabled
      )
      let configuredClipShortcut = (event["clipboardShortcut"] as? String)?
        .trimmingCharacters(in: .whitespacesAndNewlines)
      let activeClipShortcut = (configuredClipShortcut?.isEmpty == false)
        ? configuredClipShortcut!
        : V15LibraryPrefs.orbitHotkey
      orbitToggleMenuItem?.title = "Quick Orbit \(activeClipShortcut)"
      let nextTranslationEnabled = event["shortcutEnabled"] as? Bool ?? true
      let nextChatEnabled = event["chatShortcutEnabled"] as? Bool ?? true
      var suppressedChanged = false
      if nextTranslationEnabled && suppressedDisabledPrompts.remove(DesktopModule.translation.rawValue) != nil { suppressedChanged = true }
      if nextChatEnabled && suppressedDisabledPrompts.remove(DesktopModule.chat.rawValue) != nil { suppressedChanged = true }
      if clipEnabled && suppressedDisabledPrompts.remove(DesktopModule.clipboard.rawValue) != nil { suppressedChanged = true }
      if nextLauncherEnabled && suppressedDisabledPrompts.remove(DesktopModule.launcher.rawValue) != nil { suppressedChanged = true }
      if suppressedChanged { persistSuppressedPrompts() }
      registerShortcuts(
        translation: event["shortcut"] as? String ?? ShortcutRegistry.defaultTranslationShortcut,
        chat: event["chatShortcut"] as? String ?? ShortcutRegistry.defaultChatShortcut,
        translationEnabled: nextTranslationEnabled,
        chatEnabled: nextChatEnabled,
        clipboard: activeClipShortcut,
        clipboardEnabled: clipEnabled,
        launcher: launcherShortcut,
        launcherEnabled: nextLauncherEnabled
      )
      launcherTray.configure(enabled: nextLauncherEnabled && launcherPanel.isAvailable, shortcut: launcherShortcut)
      if clipEnabled, let pending = pendingClipboardOpen {
        pendingClipboardOpen = nil
        if pending == .workspace { ensureWorkspaceWindow().show() }
        else { ensureQuickOrbit().show() }
      }
      if nextLauncherEnabled, pendingLauncherOpen, launcherPanel.isAvailable {
        pendingLauncherOpen = false
        launcherPanel.show()
      }
      if !restoredLauncherHandoff, let state = helperLease?.restored, nextLauncherEnabled {
        restoredLauncherHandoff = true
        if state.visible { launcherPanel.resumeAfterUpgrade(query: state.query) }
      }
      reader.serverPort = event["port"] as? Int ?? reader.serverPort
    case "webui-focus":
      reader.webUIFocusUntil = event["until"] as? Double ?? 0
      // 心跳并非原生焦点的权威：后台/自动化页面仍可能上报聚焦。
      // 取词前由真实 AX 窗口 URL/title 判断是否交还 WebUI。
    case "request-permission":
      _ = AXIsProcessTrustedWithOptions([kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary)
      // macOS 13+ uses the settings extension URL; the legacy preference-pane URL is the
      // fallback. A freshly signed (ad-hoc) helper is not listed automatically on macOS 27,
      // so also reveal the app bundle in Finder for drag-and-drop into the list.
      let paneURLs = ["x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?Privacy_Accessibility",
                      "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"]
      if let url = paneURLs.compactMap(URL.init(string:)).first { NSWorkspace.shared.open(url) }
      NSWorkspace.shared.activateFileViewerSelecting([Bundle.main.bundleURL])
    case "host-translate":
      guard fullApp,
            let text = event["text"] as? String,
            let id = event["id"] as? String else { return }
      panel.beginHostTranslation(text: text, target: event["target"] as? String ?? "zh-Hans", id: id)
    case "chat.open", "chat.submit", "chat.stop", "chat.close", "chat.event", "chat.error":
      ensureChatPanel().receive(event)
    case "clipboard.open":
      if clipboardEnabled {
        ensureQuickOrbit().toggle()
      } else {
        promptEnableAndOpen(module: .clipboard, openClipboardWorkspace: false)
      }
    case "clipboard-pasted":
      break
    case "launcher-show":
      if launcherPanel.isAvailable {
        launcherPanel.show()
      } else {
        let detail: String
        if launcherPanel.isSingletonBlocked {
          detail = "启动器已在另一个 AIH 桌面实例中运行（单例）"
        } else if launcherPanel.isSingletonRetrying {
          detail = "启动器正在等待前序实例释放单例锁，暂无法显示面板"
        } else {
          detail = "启动器未启用或本机管理密钥未就绪，无法显示面板"
        }
        emit(["type": "status", "trusted": AXIsProcessTrusted(), "detail": detail])
      }
    default: panel.receive(event)
    }
  }
}

/// A user-session lease with an immutable release revision. The OS lock is
/// the ownership authority; JSON records only coordinate a cooperative upgrade.
/// Never signal or kill a PID read from disk. A legacy lock owner is not evicted.
final class DesktopHelperLease {
  // Bump this source revision for every distinct development/release build.
  // A later committed bundle revision also participates in the ordering.
  static let releaseFloor: Int64 = 20261208203000

  struct Owner: Codable {
    let pid: Int32
    let revision: Int64
    let versionKey: String?
    let token: String
  }
  struct Request: Codable {
    let candidate: Owner
    let ownerToken: String
    let expiresAt: TimeInterval
  }
  struct Activation: Codable {
    let ownerToken: String
    let expiresAt: TimeInterval
  }
  struct Reservation: Codable {
    let request: Request
    let visible: Bool
    let query: String
  }

  let identity: Owner
  let restored: Reservation?
  private let directory: URL
  private let fd: Int32
  private var timer: Timer?
  private var retiring = false
  private static var current: DesktopHelperLease?

  private init(directory: URL, fd: Int32, identity: Owner, restored: Reservation?) {
    self.directory = directory
    self.fd = fd
    self.identity = identity
    self.restored = restored
  }

  private static func read<T: Decodable>(_ type: T.Type, _ url: URL) -> T? {
    guard let data = try? Data(contentsOf: url), data.count <= 16384 else { return nil }
    return try? JSONDecoder().decode(type, from: data)
  }
  private static func write<T: Encodable>(_ value: T, _ url: URL) throws {
    try JSONEncoder().encode(value).write(to: url, options: .atomic)
    _ = chmod(url.path, 0o600)
  }
  private static func alive(_ pid: Int32) -> Bool {
    pid > 1 && (Darwin.kill(pid, 0) == 0 || errno == EPERM)
  }
  private static func revision() -> Int64 {
    let raw = Bundle.main.infoDictionary?["CFBundleVersion"] as? String ?? ""
    let pieces = raw.split(separator: ".")
    if pieces.count == 2, pieces[0].count == 8,
       (pieces[1].count == 4 || pieces[1].count == 6),
       let n = Int64(String(pieces[0]) + String(pieces[1]) + (pieces[1].count == 4 ? "00" : "")) {
      return max(releaseFloor, n)
    }
    return releaseFloor
  }

  private static func versionKey() -> String? {
    let args = CommandLine.arguments
    let raw: String?
    if let i = args.firstIndex(of: "--launcher-release-key"), i + 1 < args.count {
      raw = args[i + 1]
    } else {
      raw = Bundle.main.infoDictionary?["AIHDesktopVersionKey"] as? String
    }
    guard let raw, (39...230).contains(raw.utf8.count),
          raw.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) || $0 == 33 }) else { return nil }
    return raw
  }

  private static func newer(_ candidate: Owner, than owner: Owner) -> Bool {
    guard let a = candidate.versionKey, let b = owner.versionKey else { return false }
    return b.utf8.lexicographicallyPrecedes(a.utf8)
  }

  static func acquire() -> DesktopHelperLease? {
    let dir = URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent(".ai_home/run/desktop-translation", isDirectory: true)
    do { try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700]) }
    catch { return nil }
    let fd = Darwin.open(dir.appendingPathComponent("helper.lock").path, O_CREAT | O_RDWR | O_CLOEXEC | O_NOFOLLOW, 0o600)
    guard fd >= 0 else { return nil }
    let identity = Owner(pid: getpid(), revision: revision(), versionKey: versionKey(), token: UUID().uuidString)
    let ownerURL = dir.appendingPathComponent("helper-owner.json")
    let reserveURL = dir.appendingPathComponent("helper-reservation.json")
    let requestURL = dir.appendingPathComponent("helper-request-\(identity.token).json")
    let deadline = Date().timeIntervalSince1970 + 4.0
    var acquired = false
    var requestedToken: String?
    defer {
      try? FileManager.default.removeItem(at: requestURL)
      if !acquired { Darwin.close(fd) }
    }

    while Date().timeIntervalSince1970 < deadline {
      if flock(fd, LOCK_EX | LOCK_NB) == 0 {
        let reservation = read(Reservation.self, reserveURL)
        let active = reservation.flatMap { r in
          r.request.expiresAt > Date().timeIntervalSince1970 && alive(r.request.candidate.pid) ? r : nil
        }
        // Do not let a restarted old supervisor or another candidate steal a
        // lock reserved for the agreed successor during the exit/entry gap.
        if let active, active.request.candidate.token != identity.token {
          _ = flock(fd, LOCK_UN)
          if !newer(identity, than: active.request.candidate) { return nil }
          Thread.sleep(forTimeInterval: 0.05)
          continue
        }
        do {
          try write(identity, ownerURL)
          if active != nil || reservation != nil { try? FileManager.default.removeItem(at: reserveURL) }
        } catch {
          _ = flock(fd, LOCK_UN)
          return nil
        }
        acquired = true
        let lease = DesktopHelperLease(directory: dir, fd: fd, identity: identity, restored: active)
        current = lease
        return lease
      }
      guard errno == EWOULDBLOCK || errno == EAGAIN else { return nil }
      if let owner = read(Owner.self, ownerURL), alive(owner.pid) {
        guard newer(identity, than: owner) else { return nil }
        // Never ask a healthy owner to retire when this candidate lacks the
        // complete versioned renderer/font set.
        guard LauncherPorcelainView.hasResources else { return nil }
        if requestedToken != owner.token {
          let request = Request(candidate: identity, ownerToken: owner.token, expiresAt: deadline)
          do { try write(request, requestURL) } catch { return nil }
          requestedToken = owner.token
        }
      }
      // Missing metadata may be an owner still publishing it, or a legacy
      // owner. Wait briefly, but never forcibly evict an unrecognized process.
      Thread.sleep(forTimeInterval: 0.05)
    }
    return nil
  }

  // A supervisor still receives the original protocol rejection. An interactive
  // caller instead waits until the running UI has actually handled its request.
  static func activateTranslation() -> Bool {
    let dir = URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent(".ai_home/run/desktop-translation")
    guard let owner = read(Owner.self, dir.appendingPathComponent("helper-owner.json")), alive(owner.pid) else { return false }
    let url = dir.appendingPathComponent("helper-activate-\(UUID().uuidString).json")
    let ack = url.appendingPathExtension("ack")
    let until = Date().timeIntervalSince1970 + 3
    defer {
      try? FileManager.default.removeItem(at: url)
      try? FileManager.default.removeItem(at: ack)
    }
    do { try write(Activation(ownerToken: owner.token, expiresAt: until), url) } catch { return false }
    repeat {
      if FileManager.default.fileExists(atPath: ack.path) { return true }
      Thread.sleep(forTimeInterval: 0.05)
    } while Date().timeIntervalSince1970 < until
    return false
  }

  func monitor(_ launcher: LauncherPanel, activateTranslation: @escaping () -> Void) {
    timer = Timer.scheduledTimer(withTimeInterval: 0.1, repeats: true) { [weak self, weak launcher] _ in
      guard let self, let launcher, !self.retiring else { return }
      let now = Date().timeIntervalSince1970
      let files = (try? FileManager.default.contentsOfDirectory(at: self.directory, includingPropertiesForKeys: nil)) ?? []
      for url in files where url.lastPathComponent.hasPrefix("helper-activate-") && url.pathExtension == "json" {
        guard let request = Self.read(Activation.self, url) else { continue }
        if request.expiresAt > now && request.ownerToken == self.identity.token {
          activateTranslation()
          try? Self.write(true, url.appendingPathExtension("ack"))
        }
        try? FileManager.default.removeItem(at: url)
      }
      var candidates: [Request] = []
      for url in files where url.lastPathComponent.hasPrefix("helper-request-") && url.pathExtension == "json" {
        guard let request = Self.read(Request.self, url) else { continue }
        if request.expiresAt <= now || !Self.alive(request.candidate.pid) {
          try? FileManager.default.removeItem(at: url)
          continue
        }
        if request.ownerToken == self.identity.token && Self.newer(request.candidate, than: self.identity) {
          candidates.append(request)
        }
      }
      guard let request = candidates.sorted(by: {
        if Self.newer($0.candidate, than: $1.candidate) { return true }
        if Self.newer($1.candidate, than: $0.candidate) { return false }
        return $0.candidate.token < $1.candidate.token
      }).first else { return }
      self.retiring = true
      launcher.captureUpgradeState { [weak self, weak launcher] visible, query in
        guard let self, let launcher else { return }
        guard request.expiresAt > Date().timeIntervalSince1970 + 0.4, Self.alive(request.candidate.pid) else {
          self.retiring = false
          return
        }
        let reservation = Reservation(request: request, visible: visible, query: query)
        do { try Self.write(reservation, self.directory.appendingPathComponent("helper-reservation.json")) }
        catch { self.retiring = false; return }
        launcher.retireForUpgrade {
          // The kernel releases the lease only when this process has exited.
          // The new process cannot register global shortcuts before acquiring it.
          emit(["version": 1, "type": "error", "code": "desktop_helper_superseded", "message": "已由较新桌面实例接管", "retryable": false])
          NSApp.terminate(nil)
        }
      }
    }
  }
}

private func installStandaloneLumenMenu() {
  let menu = NSMenu()
  let appItem = NSMenuItem()
  let appMenu = NSMenu(title: "Lumen")
  appMenu.addItem(DesktopRelease.shared.menuItem("Lumen"))
  DesktopRelease.shared.start("Lumen")
  appMenu.addItem(withTitle: "退出 Lumen", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
  appItem.submenu = appMenu
  menu.addItem(appItem)

  let editItem = NSMenuItem()
  let edit = NSMenu(title: "Edit")
  for (title, action, key) in [
    ("Undo", "undo:", "z"), ("Redo", "redo:", "Z"),
    ("Cut", "cut:", "x"), ("Copy", "copy:", "c"),
    ("Paste", "pasteAsPlainText:", "v"), ("Select All", "selectAll:", "a")
  ] {
    edit.addItem(withTitle: title, action: NSSelectorFromString(action), keyEquivalent: key)
  }
  editItem.submenu = edit
  menu.addItem(editItem)
  NSApp.mainMenu = menu
}

private final class StandaloneLumenHelperDelegate: NSObject, NSApplicationDelegate {
  private let openOrbitFirst: Bool
  private let workspace = V15LibraryWindow()
  private let orbit = V15OrbitController()
  private var statusItem: NSStatusItem?

  init(openOrbitFirst: Bool) {
    self.openOrbitFirst = openOrbitFirst
    super.init()
  }

  private func installStandaloneStatusItem() {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    if let button = item.button {
      let image = NSImage(systemSymbolName: "doc.on.clipboard", accessibilityDescription: "Lumen 剪贴板")
      image?.isTemplate = true
      button.image = image
      button.toolTip = "Lumen 剪贴板"
    }
    let menu = NSMenu(title: "Lumen 剪贴板")
    let openItem = NSMenuItem(title: "打开剪贴板工作区", action: #selector(openStandaloneWorkspaceFromMenu), keyEquivalent: "")
    openItem.target = self
    menu.addItem(openItem)

    let orbitItem = NSMenuItem(title: "Quick Orbit \(V15LibraryPrefs.orbitHotkey)", action: #selector(toggleStandaloneOrbitFromMenu), keyEquivalent: "")
    orbitItem.target = self
    menu.addItem(orbitItem)

    menu.addItem(.separator())
    menu.addItem(DesktopRelease.shared.menuItem("Lumen"))
    menu.addItem(.separator())

    let quitItem = NSMenuItem(title: "退出 Lumen", action: #selector(quitStandaloneLumenFromMenu), keyEquivalent: "q")
    quitItem.target = self
    menu.addItem(quitItem)

    item.menu = menu
    statusItem = item
  }

  @objc private func openStandaloneWorkspaceFromMenu() {
    workspace.show()
  }

  @objc private func toggleStandaloneOrbitFromMenu() {
    orbit.toggle()
  }

  @objc private func quitStandaloneLumenFromMenu() {
    NSApp.terminate(nil)
  }

  func applicationDidFinishLaunching(_ notification: Notification) {
    installStandaloneLumenMenu()
    installStandaloneStatusItem()
    LumenInstance.shared.bind(workspace: { [weak self] in self?.workspace }, orbit: { [weak self] in self?.orbit })
    let config = LumenLocalConfigLoader.resolve()
    let pos = LumenClipboardStore.shared.settings.quickOrbitPosition
    workspace.configure(origin: config.origin, managementKey: config.managementKey, enabled: true)
    orbit.configure(origin: config.origin, managementKey: config.managementKey, enabled: true, position: pos)
    workspace.onOpenOrbit = { [weak self] in self?.orbit.show() }
    orbit.onOpenWorkspace = { [weak self] in self?.workspace.show() }
    orbit.onOpenWorkspaceWithSelection = { [weak self] itemID in
      self?.workspace.show(selectingItemID: itemID)
    }

    LumenInstance.shared.openExplicitly {
      if openOrbitFirst { orbit.show() } else { workspace.show() }
    }
  }

  func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
    workspace.show()
    return true
  }

  func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
    false
  }
}

private func runStandaloneLumenFromHelper(openOrbitFirst: Bool) -> Never {
  let app = NSApplication.shared
  app.setActivationPolicy(.regular)
  let delegate = StandaloneLumenHelperDelegate(openOrbitFirst: openOrbitFirst)
  app.delegate = delegate
  app.run()
  exit(0)
}

if CommandLine.arguments.contains("--protocol-only") {
  runTranslationProtocolOnly()
} else if CommandLine.arguments.contains("--lumen") || CommandLine.arguments.contains("--clipboard") || CommandLine.arguments.contains("--orbit") || CommandLine.arguments.contains("--toggle-orbit") {
  let kind: LumenOpenIntent.Kind = CommandLine.arguments.contains("--toggle-orbit") ? .toggle : CommandLine.arguments.contains("--orbit") ? .orbit : .workspace
  switch LumenInstance.shared.resolve(LumenOpenIntent(kind: kind)) {
  case .local: runStandaloneLumenFromHelper(openOrbitFirst: kind != .workspace)
  case .forwarded: exit(0)
  case .unavailable:
    FileHandle.standardError.write(Data("无法联系现有 Paste Lumen 实例。\n".utf8))
    exit(1)
  }
} else {
  guard let lease = DesktopHelperLease.acquire() else {
    if interactiveTranslationLaunch && DesktopHelperLease.activateTranslation() { exit(0) }
    emit(["version": 1, "type": "error", "code": "desktop_helper_singleton_rejected", "message": "同版本或较新桌面实例已运行，或交接未获批准", "retryable": false])
    exit(0)
  }
  let app = NSApplication.shared
  let delegate = TranslationApp()
  delegate.helperLease = lease
  app.delegate = delegate
  app.run()
}
