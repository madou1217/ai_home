import AppKit
import Foundation
import QuartzCore

// MARK: - V15 Native Library Preferences View (.native-settings)

/// Native Library preferences pane strictly matching `paste-lumen-v15.html` line 330 (`renderSettings`)
/// and CSS line 33 (`.native-settings`, `.settings-tabs`, `.theme-tiles`, `.settings-group`):
/// - `max-width: 720`, 3 segmented tabs: `Orbit` / `外观` / `数据与隐私`.
/// - Tab 1 (`Orbit`): `快捷浮层` + 5 exact V15 rows (`呼出快捷键`, `高光粒子`, `动态光感`, `流畅动效`, `类型光点`).
/// - Tab 2 (`外观`): `窗口外观` + interactive `.theme-tiles` (`冰川玻璃` / `深海玻璃`).
/// - Tab 3 (`数据与隐私`): real native privacy, retention, sync & clear-history controls (zero prototype/demo copy).
/// - In-place sliding `V15LibraryToggleSwitch` controls (never rebuilt on toggle, A55).
/// - Zero large alert/banner blocks and zero thick left colored vertical bars (`AGENTS.md`).
final class V15LibrarySettingsView: NSView {
  override var isFlipped: Bool { true }

  enum SettingsTab: Int, CaseIterable {
    case orbit = 0
    case appearance = 1
    case sync = 2
    case data = 3

    var title: String {
      switch self {
      case .orbit: return "Orbit"
      case .appearance: return "外观"
      case .sync: return "同步与网络"
      case .data: return "数据与隐私"
      }
    }

    var glyph: V15LibGlyph {
      switch self {
      case .orbit: return .orbit
      case .appearance: return .sun
      case .sync: return .sync
      case .data: return .shield
      }
    }
  }

  private let scrollView = NSScrollView()
  private let docView = V15FlippedContainerView()
  private let centerColumn = V15FlippedContainerView()

  // `.settings-tabs` segmented bar
  private let aboutButton = DesktopRelease.shared.button("Lumen")
  private let tabsBar = V15FlippedContainerView()
  private var tabButtons: [SettingsTab: V15SettingsTabButton] = [:]
  private var activeTab: SettingsTab = .orbit

  // Per-tab content containers (preserved in memory so toggles slide in-place, A55)
  private let tabContentHost = V15FlippedContainerView()
  private let orbitPane = V15FlippedContainerView()
  private let appearancePane = V15FlippedContainerView()
  private let syncPane = V15FlippedContainerView()
  private let dataPane = V15FlippedContainerView()

  // Headings & subtitles
  private let orbitHeading = NSTextField(labelWithString: "快捷浮层")
  private let orbitSubtitle = NSTextField(wrappingLabelWithString: "跨屏连续显示 · 自动连接最下方的屏幕，不使用镜像。")
  private var orbitGroupBox: V15SettingsGroupBox!

  private let appearanceHeading = NSTextField(labelWithString: "窗口外观")
  private let appearanceSubtitle = NSTextField(wrappingLabelWithString: "管理窗口和 Orbit 共享主题。")
  private let lightThemeTile = V15ThemePreviewTile(title: "冰川玻璃", isNightTile: false)
  private let darkThemeTile = V15ThemePreviewTile(title: "深海玻璃", isNightTile: true)

  private let syncHeading = NSTextField(labelWithString: "跨设备同步与多路传输")
  private let syncSubtitle = NSTextField(wrappingLabelWithString: "接入 Network Fabric P2P（LAN / QUIC / Tailscale / WireGuard / 打洞 / SSH 隧道 / 中继），自动优选通道并展示实时速率。")
  private var syncGroupBox: V15SettingsGroupBox!

  private let dataHeading = NSTextField(labelWithString: "数据与隐私")
  private let dataSubtitle = NSTextField(wrappingLabelWithString: "剪贴板记录保存在本机；仅在你主动开启同步时连接服务端。")
  private var dataGroupBox: V15SettingsGroupBox!

  // Live controls updated in-place (A55)
  private let screenshotButton = NSButton(title: "截屏  ⌃⌥S", target: LumenScreenshot.shared, action: #selector(LumenScreenshot.take))
  private let hotkeyPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let particlesSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "高光粒子")
  private let glowSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "动态光感")
  private let motionSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "流畅动效")
  private let opticalDotsAutoLabel = NSTextField(labelWithString: "自动")

  private let showSourceSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "显示复制来源")
  private let captureSwitch = V15LibraryToggleSwitch(isOn: false, accessibilityLabel: "自动采集系统剪贴板")
  private let excludeField = NSTextField()
  private let excludeAddButton = NSButton(title: "添加", target: nil, action: nil)
  private let excludedChipsContainer = V15FlippedContainerView()

  private let retentionPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let maxItemsPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let syncSwitch = V15LibraryToggleSwitch(isOn: false, accessibilityLabel: "跨设备剪贴板同步")
  private let syncNowButton = NSButton(title: "立即同步", target: nil, action: nil)
  private let syncStatusLabel = NSTextField(wrappingLabelWithString: "尚未同步")
  private let targetServerPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let refreshServersButton = NSButton(title: "刷新", target: nil, action: nil)
  private let preferredTransportPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let transferLanesPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let keyFingerprintLabel = NSTextField(labelWithString: "未生成")
  private let copyKeyFpButton = NSButton(title: "复制指纹", target: nil, action: nil)
  private let fabricStatusLabel = NSTextField(wrappingLabelWithString: "Fabric P2P 探测中…")
  private let probeTransportsButton = NSButton(title: "探测路径", target: nil, action: nil)
  private let transportPathsPanel = V15TransportPathsPanel()
  private let clearHistoryButton = NSButton(title: "清空记录", target: nil, action: nil)

  private let retentionOptions: [Int] = [7, 30, 90, 365]
  private let maxItemsOptions: [Int] = [100, 500, 1000, 5000]
  private let laneOptions: [Int] = [1, 2, 4, 8]
  private let transportOptions: [(label: String, value: String)] = [
    ("自动优选 (推荐)", "auto"),
    ("LAN 直连", "lan-direct"),
    ("QUIC P2P", "quic-p2p"),
    ("Tailscale", "tailscale"),
    ("WireGuard", "wireguard"),
    ("Rendezvous 打洞", "rendezvous"),
    ("SSH 隧道", "ssh-tunnel"),
    ("Fabric 中继", "fabric-relay"),
    ("Server Relay", "server-relay")
  ]
  private var serverOptionIDs: [String] = [""]
  private let hotkeyOptions: [String] = V15LibraryPrefs.supportedOrbitHotkeys
  private var liveStatusTimer: Timer?
  private var lastSyncErrorNonEmpty = false

  private var isDark = false

  var onClearAllHistory: (() -> Void)?
  var onOrbitHotkeyChanged: ((String) -> Void)?
  var onToast: ((String) -> Void)?

  override var isHidden: Bool {
    didSet {
      updateLiveStatusPolling()
      if !isHidden {
        LumenClipboardStore.shared.refreshServers()
        LumenClipboardStore.shared.refreshStatus()
      }
    }
  }

  override func viewDidMoveToWindow() {
    super.viewDidMoveToWindow()
    updateLiveStatusPolling()
  }

  deinit {
    liveStatusTimer?.invalidate()
  }

  private func updateLiveStatusPolling() {
    let shouldRun = !isHidden && window != nil
    if shouldRun {
      if liveStatusTimer == nil {
        liveStatusTimer = Timer.scheduledTimer(withTimeInterval: 2.5, repeats: true) { [weak self] _ in
          guard let self, !self.isHidden, self.window != nil else { return }
          LumenClipboardStore.shared.refreshStatus()
        }
      }
    } else {
      liveStatusTimer?.invalidate()
      liveStatusTimer = nil
    }
  }

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true

    scrollView.hasVerticalScroller = true
    scrollView.hasHorizontalScroller = false
    scrollView.autohidesScrollers = true
    scrollView.drawsBackground = false
    scrollView.borderType = .noBorder
    scrollView.documentView = docView
    addSubview(scrollView)

    docView.addSubview(centerColumn)

    buildControls()
    buildTabsAndPanes()
    selectTab(.orbit, animated: false)
    syncFromStore(animated: false)
    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    scrollView.frame = bounds
    layoutDocument(
      viewportWidth: scrollView.contentView.bounds.width,
      viewportHeight: scrollView.contentView.bounds.height
    )
  }

  // MARK: Controls & Tab Panes

  private func buildControls() {
    hotkeyPopup.addItems(withTitles: hotkeyOptions)
    hotkeyPopup.target = self
    hotkeyPopup.action = #selector(handleHotkeyPopup)

    particlesSwitch.onToggle = { enabled in
      LumenClipboardStore.shared.updatePreferences { $0.particles = enabled }
    }
    glowSwitch.onToggle = { enabled in
      LumenClipboardStore.shared.updatePreferences { $0.glow = enabled }
    }
    motionSwitch.onToggle = { enabled in
      LumenClipboardStore.shared.updatePreferences { $0.motion = enabled }
    }

    opticalDotsAutoLabel.font = .systemFont(ofSize: 12, weight: .regular)
    opticalDotsAutoLabel.alignment = .right
    opticalDotsAutoLabel.isBordered = false
    opticalDotsAutoLabel.drawsBackground = false
    opticalDotsAutoLabel.isEditable = false
    opticalDotsAutoLabel.isSelectable = false

    lightThemeTile.onSelect = {
      LumenClipboardStore.shared.updatePreferences { $0.theme = .light }
    }
    darkThemeTile.onSelect = {
      LumenClipboardStore.shared.updatePreferences { $0.theme = .dark }
    }

    showSourceSwitch.onToggle = { enabled in
      V15LibraryPrefs.showSource = enabled
    }
    captureSwitch.onToggle = { [weak self] enabled in
      LumenClipboardStore.shared.patchSettings(["captureEnabled": enabled]) { result in
        if case .failure(let err) = result {
          self?.onToast?("更新采集设置失败：\(err.localizedDescription)")
          self?.syncFromStore(animated: true)
        }
      }
    }

    excludeField.placeholderString = "应用名称或 Bundle ID（如 1Password）"
    excludeField.font = .systemFont(ofSize: 12)
    excludeField.bezelStyle = .roundedBezel

    excludeAddButton.bezelStyle = .rounded
    excludeAddButton.controlSize = .small
    excludeAddButton.target = self
    excludeAddButton.action = #selector(handleAddExcludedApp)

    for days in retentionOptions {
      retentionPopup.addItem(withTitle: "\(days) 天")
    }
    retentionPopup.target = self
    retentionPopup.action = #selector(handleRetentionPopup)

    for cap in maxItemsOptions {
      maxItemsPopup.addItem(withTitle: "\(cap) 条")
    }
    maxItemsPopup.target = self
    maxItemsPopup.action = #selector(handleMaxItemsPopup)

    syncSwitch.onToggle = { [weak self] enabled in
      LumenClipboardStore.shared.patchSettings(["syncEnabled": enabled]) { result in
        if case .failure(let err) = result {
          self?.onToast?("更新同步开关失败：\(err.localizedDescription)")
          self?.syncFromStore(animated: true)
        }
      }
    }

    syncNowButton.bezelStyle = .rounded
    syncNowButton.controlSize = .small
    syncNowButton.target = self
    syncNowButton.action = #selector(handleTriggerSync)

    syncStatusLabel.font = .systemFont(ofSize: 11, weight: .regular)
    syncStatusLabel.isBordered = false
    syncStatusLabel.drawsBackground = false
    syncStatusLabel.isEditable = false
    syncStatusLabel.isSelectable = true

    targetServerPopup.controlSize = .small
    targetServerPopup.target = self
    targetServerPopup.action = #selector(handleTargetServerPopup)

    refreshServersButton.bezelStyle = .rounded
    refreshServersButton.controlSize = .small
    refreshServersButton.target = self
    refreshServersButton.action = #selector(handleRefreshServers)

    preferredTransportPopup.controlSize = .small
    for opt in transportOptions {
      preferredTransportPopup.addItem(withTitle: opt.label)
    }
    preferredTransportPopup.target = self
    preferredTransportPopup.action = #selector(handlePreferredTransportPopup)

    transferLanesPopup.controlSize = .small
    for lane in laneOptions {
      transferLanesPopup.addItem(withTitle: "\(lane) 路")
    }
    transferLanesPopup.target = self
    transferLanesPopup.action = #selector(handleTransferLanesPopup)

    keyFingerprintLabel.font = .monospacedSystemFont(ofSize: 11.5, weight: .medium)
    keyFingerprintLabel.alignment = .right
    keyFingerprintLabel.isBordered = false
    keyFingerprintLabel.drawsBackground = false
    keyFingerprintLabel.isEditable = false
    keyFingerprintLabel.isSelectable = true

    copyKeyFpButton.bezelStyle = .rounded
    copyKeyFpButton.controlSize = .small
    copyKeyFpButton.target = self
    copyKeyFpButton.action = #selector(handleCopyKeyFingerprint)

    fabricStatusLabel.font = .monospacedSystemFont(ofSize: 10.5, weight: .regular)
    fabricStatusLabel.isBordered = false
    fabricStatusLabel.drawsBackground = false
    fabricStatusLabel.isEditable = false
    fabricStatusLabel.isSelectable = true

    probeTransportsButton.bezelStyle = .rounded
    probeTransportsButton.controlSize = .small
    probeTransportsButton.target = self
    probeTransportsButton.action = #selector(handleProbeTransports)

    clearHistoryButton.bezelStyle = .rounded
    clearHistoryButton.controlSize = .small
    clearHistoryButton.contentTintColor = V15LibTokens.light.danger
    clearHistoryButton.target = self
    clearHistoryButton.action = #selector(handleClearHistoryClicked)
  }

  private func buildTabsAndPanes() {
    tabsBar.wantsLayer = true
    tabsBar.layer?.cornerRadius = 10
    centerColumn.addSubview(aboutButton)
    centerColumn.addSubview(tabsBar)

    for tab in SettingsTab.allCases {
      let btn = V15SettingsTabButton(title: tab.title, glyph: tab.glyph)
      btn.onAction = { [weak self] in
        self?.selectTab(tab, animated: true)
      }
      tabsBar.addSubview(btn)
      tabButtons[tab] = btn
    }

    tabContentHost.wantsLayer = true
    centerColumn.addSubview(tabContentHost)

    // Configure section headings & subtitles (`.native-settings h2` 18pt / `p` 12pt)
    for h in [orbitHeading, appearanceHeading, syncHeading, dataHeading] {
      h.font = .systemFont(ofSize: 18, weight: .semibold)
      h.isBordered = false
      h.drawsBackground = false
      h.isEditable = false
      h.isSelectable = false
    }
    for sub in [orbitSubtitle, appearanceSubtitle, syncSubtitle, dataSubtitle] {
      sub.font = .systemFont(ofSize: 12, weight: .regular)
      sub.isBordered = false
      sub.drawsBackground = false
      sub.isEditable = false
      sub.isSelectable = false
    }

    // Tab 1: Orbit (`paste-lumen-v15.html` line 330 + line 549 exact rows & copy)
    orbitGroupBox = V15SettingsGroupBox(rows: [
      V15SettingsRowSpec(
        title: "呼出快捷键",
        subtitle: "全局呼出与收起 Orbit 快捷浮层；macOS 默认 ⌘⌥V，支持重绑。",
        control: hotkeyPopup,
        controlWidth: 112
      ),
      V15SettingsRowSpec(
        title: "区域截屏",
        subtitle: "拖选后复制，按 Esc 取消。",
        control: screenshotButton,
        controlWidth: 112
      ),
      V15SettingsRowSpec(
        title: "高光粒子",
        subtitle: "漂浮光点与移除粒子。",
        control: particlesSwitch,
        controlWidth: 38
      ),
      V15SettingsRowSpec(
        title: "动态光感",
        subtitle: "焦点光晕及镜面反馈。",
        control: glowSwitch,
        controlWidth: 38
      ),
      V15SettingsRowSpec(
        title: "流畅动效",
        subtitle: "尊重系统减少动态效果设置。",
        control: motionSwitch,
        controlWidth: 38
      ),
      V15SettingsRowSpec(
        title: "类型光点",
        subtitle: "最多 5 个低亮光点；悬停唤醒、光点尺寸与亮度的方向性传递。光点滚轮 / 点击或 Shift + 滚轮切类型。",
        control: opticalDotsAutoLabel,
        controlWidth: 44
      )
    ])
    orbitPane.addSubview(orbitHeading)
    orbitPane.addSubview(orbitSubtitle)
    orbitPane.addSubview(orbitGroupBox)
    tabContentHost.addSubview(orbitPane)

    // Tab 2: 外观 (`paste-lumen-v15.html` line 330 `.theme-tiles`: 冰川玻璃 / 深海玻璃)
    appearancePane.addSubview(appearanceHeading)
    appearancePane.addSubview(appearanceSubtitle)
    appearancePane.addSubview(lightThemeTile)
    appearancePane.addSubview(darkThemeTile)
    tabContentHost.addSubview(appearancePane)

    // Tab 3: 同步与网络 (real target server, sync status/error, key fingerprint, Fabric P2P & live rate)
    let syncControls = V15FlippedContainerView()
    syncControls.addSubview(syncNowButton)
    syncControls.addSubview(syncSwitch)
    syncNowButton.frame = NSRect(x: 0, y: 0, width: 76, height: 24)
    syncSwitch.frame = NSRect(x: 84, y: 1, width: 38, height: 22)

    let serverControls = V15FlippedContainerView()
    serverControls.addSubview(targetServerPopup)
    serverControls.addSubview(refreshServersButton)
    targetServerPopup.frame = NSRect(x: 0, y: 0, width: 204, height: 24)
    refreshServersButton.frame = NSRect(x: 210, y: 0, width: 52, height: 24)

    let keyFpControls = V15FlippedContainerView()
    keyFpControls.addSubview(keyFingerprintLabel)
    keyFpControls.addSubview(copyKeyFpButton)
    keyFingerprintLabel.frame = NSRect(x: 0, y: 3, width: 152, height: 18)
    copyKeyFpButton.frame = NSRect(x: 158, y: 0, width: 74, height: 24)

    syncGroupBox = V15SettingsGroupBox(rows: [
      V15SettingsRowSpec(
        title: "跨设备剪贴板同步",
        subtitle: "通过受信任的 AIH 服务端或直连通道同步剪贴板历史与大文件。",
        control: syncControls,
        controlWidth: 122,
        extraBody: syncStatusLabel
      ),
      V15SettingsRowSpec(
        title: "目标 Server",
        subtitle: "选择已配置的远端或本地隧道 AIH 服务端作为同步目标。",
        control: serverControls,
        controlWidth: 262
      ),
      V15SettingsRowSpec(
        title: "传输优选策略",
        subtitle: "自动优选会综合延迟与吞吐量在 LAN / QUIC P2P / Tailscale / WireGuard / SSH 隧道间切换。",
        control: preferredTransportPopup,
        controlWidth: 162
      ),
      V15SettingsRowSpec(
        title: "大文件并行分片通道",
        subtitle: "文件包超过 24 MB 时自动切分并行加密传输，减少大压缩包耗时。",
        control: transferLanesPopup,
        controlWidth: 96
      ),
      V15SettingsRowSpec(
        title: "端到端加密密钥 (KEY FP)",
        subtitle: "同步双方需保持一致的 AES-256-GCM 密钥指纹；Fabric P2P 会自动完成节点配对。",
        control: keyFpControls,
        controlWidth: 232,
        extraBody: fabricStatusLabel
      ),
      V15SettingsRowSpec(
        title: "传输路径与实时速率",
        subtitle: "展示全部候选网络通道的探测延迟、命中状态与实时/最近传输速率。",
        control: probeTransportsButton,
        controlWidth: 84,
        extraBody: transportPathsPanel
      )
    ])
    syncPane.addSubview(syncHeading)
    syncPane.addSubview(syncSubtitle)
    syncPane.addSubview(syncGroupBox)
    tabContentHost.addSubview(syncPane)

    // Tab 4: 数据与隐私 (real native settings, zero prototype/demo copy)
    let excludeInputRow = V15FlippedContainerView()
    excludeInputRow.addSubview(excludeField)
    excludeInputRow.addSubview(excludeAddButton)
    excludeField.frame = NSRect(x: 0, y: 0, width: 204, height: 24)
    excludeAddButton.frame = NSRect(x: 210, y: 0, width: 52, height: 24)

    dataGroupBox = V15SettingsGroupBox(rows: [
      V15SettingsRowSpec(
        title: "显示复制来源",
        subtitle: "卡片、列表及快速预览显示来源应用；关闭仅隐藏标识。",
        control: showSourceSwitch,
        controlWidth: 38
      ),
      V15SettingsRowSpec(
        title: "自动采集系统剪贴板",
        subtitle: "记录外部应用复制的文本、代码、链接、图片与文件集合。",
        control: captureSwitch,
        controlWidth: 38
      ),
      V15SettingsRowSpec(
        title: "隐私排除应用",
        subtitle: "来自排除列表的敏感内容不纳入剪贴板历史。",
        control: excludeInputRow,
        controlWidth: 262,
        extraBody: excludedChipsContainer
      ),
      V15SettingsRowSpec(
        title: "历史保留",
        subtitle: "超出保留期限的非固定记录将按策略自动清理。",
        control: retentionPopup,
        controlWidth: 112
      ),
      V15SettingsRowSpec(
        title: "最大历史记录数",
        subtitle: "控制本地资料库容量上限（固定记录优先保留）。",
        control: maxItemsPopup,
        controlWidth: 112
      ),
      V15SettingsRowSpec(
        title: "清空历史",
        subtitle: "清空当前全部历史记录，绝不删除磁盘上的原始文件。",
        control: clearHistoryButton,
        controlWidth: 92
      )
    ])
    dataPane.addSubview(dataHeading)
    dataPane.addSubview(dataSubtitle)
    dataPane.addSubview(dataGroupBox)
    tabContentHost.addSubview(dataPane)

    rebuildExcludedChips()
  }

  private func selectTab(_ next: SettingsTab, animated: Bool) {
    let changed = (activeTab != next)
    activeTab = next
    for (tab, btn) in tabButtons {
      btn.setSelected(tab == next, animated: animated)
    }
    orbitPane.isHidden = (next != .orbit)
    appearancePane.isHidden = (next != .appearance)
    syncPane.isHidden = (next != .sync)
    dataPane.isHidden = (next != .data)
    if next == .sync {
      LumenClipboardStore.shared.refreshServers()
      LumenClipboardStore.shared.refreshStatus()
    }

    needsLayout = true
    layoutSubtreeIfNeeded()

    if changed && animated && V15Motion.isEnabled, let layer = tabContentHost.layer {
      layer.removeAnimation(forKey: "v15SettingsTabSwap")
      let fade = CABasicAnimation(keyPath: "opacity")
      fade.fromValue = 0.55
      fade.toValue = 1.0
      let slide = CABasicAnimation(keyPath: "transform.translation.y")
      slide.fromValue = 6.0
      slide.toValue = 0.0
      let group = CAAnimationGroup()
      group.animations = [fade, slide]
      group.duration = 0.25
      group.timingFunction = CAMediaTimingFunction(controlPoints: 0.20, 0.80, 0.20, 1.0)
      layer.add(group, forKey: "v15SettingsTabSwap")
    }
  }

  // MARK: Layout

  private func layoutDocument(viewportWidth vw: CGFloat, viewportHeight vh: CGFloat) {
    let colW = min(720, max(360, vw - 36))
    let colX = floor((vw - colW) * 0.5)
    var y: CGFloat = 20

    // 1. `.settings-tabs` (`padding: 5`, `gap: 5`, `margin-bottom: 20`)
    let tabsH: CGFloat = 44
    tabsBar.frame = NSRect(x: 0, y: y, width: colW, height: tabsH)
    let tabPad: CGFloat = 5
    let tabGap: CGFloat = 5
    let count = SettingsTab.allCases.count
    let tabW = floor((colW - tabPad * 2 - tabGap * CGFloat(count - 1)) / CGFloat(count))
    for (idx, tab) in SettingsTab.allCases.enumerated() {
      let x = tabPad + CGFloat(idx) * (tabW + tabGap)
      let width = idx == count - 1 ? max(tabW, colW - tabPad - x) : tabW
      tabButtons[tab]?.frame = NSRect(x: x, y: tabPad, width: width, height: tabsH - tabPad * 2)
    }
    y += tabsH + 20

    layoutExcludedChips(maxWidth: colW - 32)

    // 2. Active tab content height
    let contentH: CGFloat
    switch activeTab {
    case .orbit:
      let subH = layoutHeader(heading: orbitHeading, subtitle: orbitSubtitle, width: colW)
      let boxH = orbitGroupBox.layoutHeight(forWidth: colW)
      orbitGroupBox.frame = NSRect(x: 0, y: subH, width: colW, height: boxH)
      contentH = subH + boxH
      orbitPane.frame = NSRect(x: 0, y: 0, width: colW, height: contentH)

    case .appearance:
      let subH = layoutHeader(heading: appearanceHeading, subtitle: appearanceSubtitle, width: colW)
      let tileGap: CGFloat = 12
      let tileW = floor((colW - tileGap) * 0.5)
      let tileH: CGFloat = 114
      lightThemeTile.frame = NSRect(x: 0, y: subH, width: tileW, height: tileH)
      darkThemeTile.frame = NSRect(x: tileW + tileGap, y: subH, width: max(tileW, colW - tileW - tileGap), height: tileH)
      contentH = subH + tileH + 18
      appearancePane.frame = NSRect(x: 0, y: 0, width: colW, height: contentH)

    case .sync:
      _ = transportPathsPanel.layoutForWidth(colW - 32)
      let subH = layoutHeader(heading: syncHeading, subtitle: syncSubtitle, width: colW)
      let boxH = syncGroupBox.layoutHeight(forWidth: colW)
      syncGroupBox.frame = NSRect(x: 0, y: subH, width: colW, height: boxH)
      contentH = subH + boxH
      syncPane.frame = NSRect(x: 0, y: 0, width: colW, height: contentH)

    case .data:
      let subH = layoutHeader(heading: dataHeading, subtitle: dataSubtitle, width: colW)
      let boxH = dataGroupBox.layoutHeight(forWidth: colW)
      dataGroupBox.frame = NSRect(x: 0, y: subH, width: colW, height: boxH)
      contentH = subH + boxH
      dataPane.frame = NSRect(x: 0, y: 0, width: colW, height: contentH)
    }

    tabContentHost.frame = NSRect(x: 0, y: y, width: colW, height: contentH)
    aboutButton.frame = NSRect(x: 0, y: y + contentH + 12, width: 104, height: 28)
    let totalH = y + contentH + 54
    centerColumn.frame = NSRect(x: colX, y: 0, width: colW, height: totalH)
    docView.frame = NSRect(x: 0, y: 0, width: vw, height: max(vh, totalH))
  }

  private func layoutHeader(heading: NSTextField, subtitle: NSTextField, width colW: CGFloat) -> CGFloat {
    heading.frame = NSRect(x: 0, y: 0, width: colW, height: 24)
    subtitle.preferredMaxLayoutWidth = colW
    let subSz = subtitle.sizeThatFits(NSSize(width: colW, height: 48))
    let subH = max(16, ceil(subSz.height))
    subtitle.frame = NSRect(x: 0, y: 29, width: colW, height: subH)
    return 29 + subH + 15
  }

  private func rebuildExcludedChips() {
    for sub in excludedChipsContainer.subviews {
      sub.removeFromSuperview()
    }
    let p = V15LibTokens.palette(isDark: isDark)
    let apps = V15LibraryPrefs.excludedApps
    if apps.isEmpty {
      let empty = NSTextField(labelWithString: "未配置排除应用")
      empty.font = .systemFont(ofSize: 11)
      empty.textColor = p.muted
      empty.sizeToFit()
      excludedChipsContainer.addSubview(empty)
    } else {
      for app in apps {
        let chip = V15ExcludedAppChip(name: app, isDark: isDark)
        chip.onRemove = { [weak self] target in
          var list = V15LibraryPrefs.excludedApps
          list.removeAll { $0.caseInsensitiveCompare(target) == .orderedSame }
          V15LibraryPrefs.excludedApps = list
          self?.rebuildExcludedChips()
          self?.needsLayout = true
        }
        excludedChipsContainer.addSubview(chip)
      }
    }
    needsLayout = true
  }

  private func layoutExcludedChips(maxWidth: CGFloat) {
    var x: CGFloat = 0
    var y: CGFloat = 0
    let rowH: CGFloat = 24
    for sub in excludedChipsContainer.subviews {
      let sz = sub.intrinsicContentSize.width > 0 ? sub.intrinsicContentSize : sub.frame.size
      let w = min(maxWidth, max(44, ceil(sz.width)))
      if x > 0 && x + w > maxWidth {
        x = 0
        y += rowH + 6
      }
      sub.frame = NSRect(x: x, y: y, width: w, height: rowH)
      x += w + 6
    }
    excludedChipsContainer.frame = NSRect(x: 0, y: 0, width: maxWidth, height: max(rowH, y + rowH))
  }

  // MARK: Sync & Theme

  func syncFromStore(animated: Bool) {
    let prefs = LumenClipboardStore.shared.preferences
    let settings = LumenClipboardStore.shared.settings
    let status = LumenClipboardStore.shared.status
    let servers = LumenClipboardStore.shared.servers

    lightThemeTile.setSelected(prefs.theme != .dark, animated: animated)
    darkThemeTile.setSelected(prefs.theme == .dark, animated: animated)

    motionSwitch.setOn(prefs.motion, animated: animated)
    glowSwitch.setOn(prefs.glow, animated: animated)
    particlesSwitch.setOn(prefs.particles, animated: animated)

    showSourceSwitch.setOn(V15LibraryPrefs.showSource, animated: animated)
    captureSwitch.setOn(settings.captureEnabled, animated: animated)
    syncSwitch.setOn(settings.syncEnabled, animated: animated)
    syncNowButton.isEnabled = settings.syncEnabled && !settings.syncTargetProfileId.isEmpty

    // Target server dropdown
    targetServerPopup.removeAllItems()
    serverOptionIDs = [""]
    targetServerPopup.addItem(withTitle: "不同步")
    for s in servers {
      serverOptionIDs.append(s.id)
      let title = (!s.label.isEmpty && s.label != s.endpoint) ? "\(s.label) (\(s.endpoint))" : s.endpoint
      targetServerPopup.addItem(withTitle: title)
    }
    let currentTarget = settings.syncTargetProfileId
    if !currentTarget.isEmpty && !serverOptionIDs.contains(currentTarget) {
      serverOptionIDs.append(currentTarget)
      targetServerPopup.addItem(withTitle: "\(currentTarget) (未找到)")
    }
    if let idx = serverOptionIDs.firstIndex(of: currentTarget) {
      targetServerPopup.selectItem(at: idx)
    } else {
      targetServerPopup.selectItem(at: 0)
    }

    // Preferred transport strategy & lanes
    if let tIdx = transportOptions.firstIndex(where: { $0.value == settings.preferredTransport }) {
      preferredTransportPopup.selectItem(at: tIdx)
    } else {
      preferredTransportPopup.selectItem(at: 0)
    }
    let currentLanes = settings.transferLanes > 0 ? settings.transferLanes : (status?.transfer?.activeLanes ?? 4)
    if let lIdx = laneOptions.firstIndex(of: currentLanes) {
      transferLanesPopup.selectItem(at: lIdx)
    } else {
      transferLanesPopup.selectItem(at: 2)
    }

    // Sync status / error inline label (zero alert blocks)
    let p = V15LibTokens.palette(isDark: isDark)
    if let lastErr = status?.sync.lastError, !lastErr.isEmpty {
      lastSyncErrorNonEmpty = true
      syncStatusLabel.stringValue = "同步异常：\(lastErr)"
      syncStatusLabel.textColor = p.danger
    } else {
      lastSyncErrorNonEmpty = false
      if !settings.syncEnabled {
        syncStatusLabel.stringValue = "状态：同步已关闭"
      } else if currentTarget.isEmpty {
        syncStatusLabel.stringValue = "状态：请选择一个目标 Server 以开始跨设备同步"
      } else if let lastMs = status?.sync.lastSyncAtMs, lastMs > 0 {
        let targetName = status?.sync.targetProfileName ?? currentTarget
        syncStatusLabel.stringValue = "状态：正常 · 上次同步 \(LumenFormatters.relativeTime(fromMs: lastMs)) · 目标 \(targetName)"
      } else {
        syncStatusLabel.stringValue = "状态：等待首次同步…"
      }
      syncStatusLabel.textColor = p.secondaryText
    }

    // Key fingerprint & Fabric P2P node summary
    let fp = status?.keyFingerprint ?? ""
    keyFingerprintLabel.stringValue = fp.isEmpty ? "未生成" : fp
    copyKeyFpButton.isEnabled = !fp.isEmpty

    if let tf = status?.transfer {
      var fabricParts: [String] = []
      if tf.fabricP2pEnabled == true {
        fabricParts.append(tf.fabricPaired == true ? "Fabric P2P 已配对" : "Fabric P2P 就绪")
      } else {
        fabricParts.append("Fabric P2P 未启用")
      }
      if let nid = tf.fabricNodeId, !nid.isEmpty {
        fabricParts.append("本机 \(nid.prefix(12))")
      }
      if let pid = tf.fabricPeerNodeId, !pid.isEmpty {
        fabricParts.append("对端 \(pid.prefix(12))")
      }
      fabricStatusLabel.stringValue = fabricParts.joined(separator: "  ·  ")
    } else {
      fabricStatusLabel.stringValue = "Fabric P2P 状态加载中…"
    }

    // Live transport paths & throughput panel
    transportPathsPanel.update(status: status, isDark: isDark)

    screenshotButton.toolTip = LumenScreenshot.shared.status
    screenshotButton.title = LumenScreenshot.shared.status.contains("拖选") ? "截屏  ⌃⌥S" : "截屏 · 键位不可用"
    if let hkIdx = hotkeyOptions.firstIndex(of: V15LibraryPrefs.orbitHotkey) {
      hotkeyPopup.selectItem(at: hkIdx)
    } else {
      hotkeyPopup.selectItem(at: 0)
    }
    if let rIdx = retentionOptions.firstIndex(of: settings.retentionDays) {
      retentionPopup.selectItem(at: rIdx)
    }
    if let mIdx = maxItemsOptions.firstIndex(of: settings.maxItems) {
      maxItemsPopup.selectItem(at: mIdx)
    }
    needsLayout = true
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    layer?.backgroundColor = p.bg.cgColor
    tabsBar.layer?.backgroundColor = p.panel.cgColor
    CATransaction.commit()

    for (_, btn) in tabButtons {
      btn.applyTheme(isDark: isDark)
    }

    for h in [orbitHeading, appearanceHeading, syncHeading, dataHeading] {
      h.textColor = p.ink
    }
    for sub in [orbitSubtitle, appearanceSubtitle, syncSubtitle, dataSubtitle] {
      sub.textColor = p.muted
    }
    opticalDotsAutoLabel.textColor = p.muted
    clearHistoryButton.contentTintColor = p.danger
    keyFingerprintLabel.textColor = p.ink
    fabricStatusLabel.textColor = p.muted

    orbitGroupBox.applyTheme(isDark: isDark)
    syncGroupBox.applyTheme(isDark: isDark)
    dataGroupBox.applyTheme(isDark: isDark)
    syncStatusLabel.textColor = lastSyncErrorNonEmpty ? p.danger : p.secondaryText
    transportPathsPanel.applyTheme(isDark: isDark)
    lightThemeTile.applyTheme(isDark: isDark)
    darkThemeTile.applyTheme(isDark: isDark)
    lightThemeTile.setSelected(!isDark, animated: false)
    darkThemeTile.setSelected(isDark, animated: false)

    motionSwitch.applyTheme(isDark: isDark)
    glowSwitch.applyTheme(isDark: isDark)
    particlesSwitch.applyTheme(isDark: isDark)
    showSourceSwitch.applyTheme(isDark: isDark)
    captureSwitch.applyTheme(isDark: isDark)
    syncSwitch.applyTheme(isDark: isDark)
    rebuildExcludedChips()
  }

  // MARK: Actions

  @objc private func handleHotkeyPopup() {
    let idx = hotkeyPopup.indexOfSelectedItem
    guard idx >= 0 && idx < hotkeyOptions.count else { return }
    let nextHotkey = hotkeyOptions[idx]
    V15LibraryPrefs.orbitHotkey = nextHotkey
    onOrbitHotkeyChanged?(nextHotkey)
    onToast?("Orbit 呼出快捷键已生效：\(nextHotkey)")
  }

  @objc private func handleAddExcludedApp() {
    let val = excludeField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !val.isEmpty else { return }
    var list = V15LibraryPrefs.excludedApps
    if !list.contains(where: { $0.caseInsensitiveCompare(val) == .orderedSame }) {
      list.append(val)
      V15LibraryPrefs.excludedApps = list
    }
    excludeField.stringValue = ""
    rebuildExcludedChips()
    needsLayout = true
  }

  @objc private func handleRetentionPopup() {
    let idx = retentionPopup.indexOfSelectedItem
    guard idx >= 0 && idx < retentionOptions.count else { return }
    let days = retentionOptions[idx]
    LumenClipboardStore.shared.patchSettings(["retentionDays": days]) { [weak self] result in
      switch result {
      case .success: self?.onToast?("历史保留期限已更新为 \(days) 天")
      case .failure(let err): self?.onToast?("更新失败：\(err.localizedDescription)")
      }
    }
  }

  @objc private func handleMaxItemsPopup() {
    let idx = maxItemsPopup.indexOfSelectedItem
    guard idx >= 0 && idx < maxItemsOptions.count else { return }
    let cap = maxItemsOptions[idx]
    LumenClipboardStore.shared.patchSettings(["maxItems": cap]) { [weak self] result in
      switch result {
      case .success: self?.onToast?("最大历史条数已更新为 \(cap) 条")
      case .failure(let err): self?.onToast?("更新失败：\(err.localizedDescription)")
      }
    }
  }

  @objc private func handleTriggerSync() {
    LumenClipboardStore.shared.api.triggerSync { [weak self] result in
      switch result {
      case .success:
        self?.onToast?("已触发剪贴板同步")
        LumenClipboardStore.shared.refreshAll()
      case .failure(let err):
        self?.onToast?("同步失败：\(err.localizedDescription)")
        LumenClipboardStore.shared.refreshStatus()
      }
    }
  }

  @objc private func handleTargetServerPopup() {
    let idx = targetServerPopup.indexOfSelectedItem
    guard idx >= 0 && idx < serverOptionIDs.count else { return }
    let targetID = serverOptionIDs[idx]
    LumenClipboardStore.shared.patchSettings(["syncTargetProfileId": targetID]) { [weak self] result in
      switch result {
      case .success:
        self?.onToast?(targetID.isEmpty ? "已清除同步目标" : "已切换同步目标并开始探测")
        LumenClipboardStore.shared.probeTransports()
      case .failure(let err):
        self?.onToast?("更新同步目标失败：\(err.localizedDescription)")
        self?.syncFromStore(animated: true)
      }
    }
  }

  @objc private func handleRefreshServers() {
    LumenClipboardStore.shared.refreshServers()
    LumenClipboardStore.shared.refreshStatus()
    onToast?("已刷新目标 Server 列表")
  }

  @objc private func handlePreferredTransportPopup() {
    let idx = preferredTransportPopup.indexOfSelectedItem
    guard idx >= 0 && idx < transportOptions.count else { return }
    let chosen = transportOptions[idx]
    LumenClipboardStore.shared.patchSettings(["preferredTransport": chosen.value]) { [weak self] result in
      switch result {
      case .success:
        self?.onToast?("传输策略已更新为：\(chosen.label)")
        LumenClipboardStore.shared.probeTransports()
      case .failure(let err):
        self?.onToast?("更新传输策略失败：\(err.localizedDescription)")
        self?.syncFromStore(animated: true)
      }
    }
  }

  @objc private func handleTransferLanesPopup() {
    let idx = transferLanesPopup.indexOfSelectedItem
    guard idx >= 0 && idx < laneOptions.count else { return }
    let lanes = laneOptions[idx]
    LumenClipboardStore.shared.patchSettings(["transferLanes": lanes]) { [weak self] result in
      switch result {
      case .success:
        self?.onToast?("并行分片通道已更新为 \(lanes) 路")
      case .failure(let err):
        self?.onToast?("更新并行通道失败：\(err.localizedDescription)")
        self?.syncFromStore(animated: true)
      }
    }
  }

  @objc private func handleCopyKeyFingerprint() {
    guard let fp = LumenClipboardStore.shared.status?.keyFingerprint, !fp.isEmpty else { return }
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(fp, forType: .string)
    onToast?("已复制加密密钥指纹 \(fp)")
  }

  @objc private func handleProbeTransports() {
    probeTransportsButton.isEnabled = false
    probeTransportsButton.title = "探测中…"
    LumenClipboardStore.shared.probeTransports { [weak self] result in
      guard let self else { return }
      self.probeTransportsButton.isEnabled = true
      self.probeTransportsButton.title = "探测路径"
      switch result {
      case .success:
        self.onToast?("多通道路径探测完成")
      case .failure(let err):
        self.onToast?("路径探测失败：\(err.localizedDescription)")
      }
    }
  }

  @objc private func handleClearHistoryClicked() {
    let alert = NSAlert()
    alert.alertStyle = .warning
    alert.messageText = "确认清空全部剪贴板历史？"
    alert.informativeText = "此操作将移除当前所有历史记录（不会删除磁盘上的原始文件）。"
    alert.addButton(withTitle: "清空全部")
    alert.addButton(withTitle: "取消")
    let runConfirmation: (NSApplication.ModalResponse) -> Void = { [weak self] resp in
      if resp == .alertFirstButtonReturn {
        self?.onClearAllHistory?()
      }
    }
    if let win = window {
      alert.beginSheetModal(for: win, completionHandler: runConfirmation)
    } else {
      runConfirmation(alert.runModal())
    }
  }
}

// MARK: - Segmented Settings Tab Button (.settings-tabs button)

private final class V15SettingsTabButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isHidden }

  private let bgLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()
  private let titleLabel = NSTextField(labelWithString: "")

  private let glyph: V15LibGlyph
  private var isDark = false
  private var isSelected = false
  private var isHovered = false
  private var isPressed = false

  var onAction: (() -> Void)?

  init(title: String, glyph: V15LibGlyph) {
    self.glyph = glyph
    super.init(frame: .zero)
    wantsLayer = true
    layer?.masksToBounds = false

    bgLayer.cornerRadius = 7
    bgLayer.masksToBounds = false
    layer?.addSublayer(bgLayer)

    focusLayer.cornerRadius = 8
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    titleLabel.stringValue = title
    titleLabel.font = .systemFont(ofSize: 12, weight: .medium)
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    addSubview(titleLabel)

    setAccessibilityElement(true)
    setAccessibilityRole(.radioButton)
    setAccessibilityLabel(title)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyVisualState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isHidden else { return nil }
    return frame.contains(point) ? self : nil
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -1, dy: -1)
    CATransaction.commit()

    titleLabel.sizeToFit()
    let icoS: CGFloat = 16
    let gap: CGFloat = 6
    let textW = ceil(titleLabel.frame.width)
    let textH = ceil(titleLabel.frame.height)
    let totalW = icoS + gap + textW
    let startX = floor((bounds.width - totalW) * 0.5)
    iconView.frame = NSRect(x: startX, y: floor((bounds.height - icoS) * 0.5), width: icoS, height: icoS)
    titleLabel.frame = NSRect(x: startX + icoS + gap, y: floor((bounds.height - textH) * 0.5), width: textW, height: textH)
  }

  func setSelected(_ selected: Bool, animated: Bool) {
    isSelected = selected
    setAccessibilityValue(selected ? 1 : 0)
    applyVisualState(animated: animated)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    applyVisualState(animated: false)
  }

  override func becomeFirstResponder() -> Bool {
    let ok = super.becomeFirstResponder()
    if ok { focusLayer.opacity = 1 }
    return ok
  }

  override func resignFirstResponder() -> Bool {
    let ok = super.resignFirstResponder()
    focusLayer.opacity = 0
    return ok
  }

  override func mouseEntered(with event: NSEvent) {
    isHovered = true
    applyVisualState(animated: true)
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    isPressed = false
    applyVisualState(animated: true)
  }

  override func mouseDown(with event: NSEvent) {
    isPressed = true
    applyVisualState(animated: true)
  }

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyVisualState(animated: true)
    guard wasPressed else { return }
    if bounds.insetBy(dx: -4, dy: -4).contains(convert(event.locationInWindow, from: nil)) {
      onAction?()
    }
  }

  override func keyDown(with event: NSEvent) {
    if event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76 {
      onAction?()
      return
    }
    super.keyDown(with: event)
  }

  override func accessibilityPerformPress() -> Bool {
    onAction?()
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    if isSelected {
      bgLayer.backgroundColor = p.bg.cgColor
      V15Materials.applyShadow(
        to: bgLayer,
        spec: V15ShadowSpec(offsetX: 0, offsetY: 2, blurRadius: 8, color: V15Color.hex("#1e2c4a13")),
        cornerRadius: 7
      )
    } else {
      bgLayer.backgroundColor = (isHovered ? p.navHoverBg : NSColor.clear).cgColor
      V15Materials.clearShadow(on: bgLayer)
    }
    CATransaction.commit()

    let fg = isSelected ? p.accent : (isHovered ? p.ink : p.muted)
    titleLabel.font = .systemFont(ofSize: 12, weight: isSelected ? .semibold : .medium)
    titleLabel.textColor = fg
    iconView.image = V15LibraryGlyphs.image(glyph, size: 16, color: fg, strokeWidth: 1.65)
  }
}

// MARK: - Theme Preview Tile (.theme-tile: 冰川玻璃 / 深海玻璃)

private final class V15ThemePreviewTile: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isHidden }

  private let borderLayer = CALayer()
  private let focusLayer = CALayer()
  private let mockHost = V15FlippedContainerView()
  private let mockSidebar = CALayer()
  private let mockBody = CALayer()
  private var mockRowLines: [CALayer] = []
  private let titleLabel = NSTextField(labelWithString: "")

  private let isNightTile: Bool
  private var isDark = false
  private var isSelected = false
  private var isHovered = false
  private var isPressed = false

  var onSelect: (() -> Void)?

  init(title: String, isNightTile: Bool) {
    self.isNightTile = isNightTile
    super.init(frame: .zero)
    wantsLayer = true
    layer?.masksToBounds = false

    borderLayer.cornerRadius = 10
    borderLayer.borderWidth = 1
    layer?.addSublayer(borderLayer)

    focusLayer.cornerRadius = 11
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    // `.theme-tile .mock` (`height: 76`, `border-radius: 6`, sidebar `27%` + striped rows)
    mockHost.wantsLayer = true
    mockHost.layer?.cornerRadius = 6
    mockHost.layer?.masksToBounds = true
    mockSidebar.backgroundColor = (isNightTile ? V15Color.hex("#30394a") : V15Color.hex("#dfe4ee")).cgColor
    mockBody.backgroundColor = (isNightTile ? V15Color.hex("#1a202d") : V15Color.hex("#f9fafc")).cgColor
    mockHost.layer?.addSublayer(mockSidebar)
    mockHost.layer?.addSublayer(mockBody)

    let stripeColor = (isNightTile ? V15Color.hex("#313c50") : V15Color.hex("#e6e9f0")).cgColor
    for _ in 0..<5 {
      let line = CALayer()
      line.backgroundColor = stripeColor
      mockBody.addSublayer(line)
      mockRowLines.append(line)
    }
    addSubview(mockHost)

    titleLabel.stringValue = title
    titleLabel.font = .systemFont(ofSize: 12, weight: .medium)
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    addSubview(titleLabel)

    setAccessibilityElement(true)
    setAccessibilityRole(.radioButton)
    setAccessibilityLabel(title)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyVisualState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isHidden else { return nil }
    return frame.contains(point) ? self : nil
  }

  override func layout() {
    super.layout()
    let pad: CGFloat = 8
    let mockW = max(40, bounds.width - pad * 2)
    let mockH: CGFloat = 76
    mockHost.frame = NSRect(x: pad, y: pad, width: mockW, height: mockH)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    borderLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    let sideW = floor(mockW * 0.27)
    mockSidebar.frame = CGRect(x: 0, y: 0, width: sideW, height: mockH)
    mockBody.frame = CGRect(x: sideW, y: 0, width: mockW - sideW, height: mockH)
    for (idx, line) in mockRowLines.enumerated() {
      line.frame = CGRect(x: 0, y: CGFloat(idx + 1) * 13, width: mockBody.frame.width, height: 1)
    }
    CATransaction.commit()

    titleLabel.frame = NSRect(x: pad, y: pad + mockH + 7, width: mockW, height: 16)
  }

  func setSelected(_ selected: Bool, animated: Bool) {
    isSelected = selected
    setAccessibilityValue(selected ? 1 : 0)
    applyVisualState(animated: animated)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    applyVisualState(animated: false)
  }

  override func becomeFirstResponder() -> Bool {
    let ok = super.becomeFirstResponder()
    if ok { focusLayer.opacity = 1 }
    return ok
  }

  override func resignFirstResponder() -> Bool {
    let ok = super.resignFirstResponder()
    focusLayer.opacity = 0
    return ok
  }

  override func mouseEntered(with event: NSEvent) {
    isHovered = true
    applyVisualState(animated: true)
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    isPressed = false
    applyVisualState(animated: true)
  }

  override func mouseDown(with event: NSEvent) {
    isPressed = true
    applyVisualState(animated: true)
  }

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyVisualState(animated: true)
    guard wasPressed else { return }
    if bounds.insetBy(dx: -4, dy: -4).contains(convert(event.locationInWindow, from: nil)) {
      onSelect?()
    }
  }

  override func keyDown(with event: NSEvent) {
    if event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76 {
      onSelect?()
      return
    }
    super.keyDown(with: event)
  }

  override func accessibilityPerformPress() -> Bool {
    onSelect?()
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    borderLayer.backgroundColor = (isHovered && !isSelected ? p.panel.withAlphaComponent(0.55) : p.bg).cgColor
    borderLayer.borderWidth = isSelected ? 2 : 1
    borderLayer.borderColor = (isSelected ? p.accent : p.line).cgColor
    CATransaction.commit()

    titleLabel.font = .systemFont(ofSize: 12, weight: isSelected ? .semibold : .medium)
    titleLabel.textColor = isSelected ? p.accent : p.ink
  }
}

// MARK: - Settings Helper Views

private struct V15SettingsRowSpec {
  let title: String
  let subtitle: String
  let control: NSView?
  let controlWidth: CGFloat
  var extraBody: NSView? = nil
}

private final class V15SettingsGroupBox: NSView {
  override var isFlipped: Bool { true }

  private struct RowEntry {
    let spec: V15SettingsRowSpec
    let titleLabel: NSTextField
    let subtitleLabel: NSTextField
    let divider: CALayer?
  }

  private var entries: [RowEntry] = []

  init(rows: [V15SettingsRowSpec]) {
    super.init(frame: .zero)
    wantsLayer = true
    layer?.cornerRadius = 10
    layer?.borderWidth = 1

    for (idx, spec) in rows.enumerated() {
      let titleLbl = NSTextField(labelWithString: spec.title)
      titleLbl.font = .systemFont(ofSize: 13, weight: .semibold)
      titleLbl.isBordered = false
      titleLbl.drawsBackground = false
      titleLbl.isEditable = false
      titleLbl.isSelectable = false
      addSubview(titleLbl)

      let subLbl = NSTextField(wrappingLabelWithString: spec.subtitle)
      subLbl.font = .systemFont(ofSize: 11, weight: .regular)
      subLbl.isBordered = false
      subLbl.drawsBackground = false
      subLbl.isEditable = false
      subLbl.isSelectable = false
      addSubview(subLbl)

      if let ctrl = spec.control {
        addSubview(ctrl)
      }
      if let extra = spec.extraBody {
        addSubview(extra)
      }

      let div: CALayer?
      if idx < rows.count - 1 {
        let d = CALayer()
        layer?.addSublayer(d)
        div = d
      } else {
        div = nil
      }

      entries.append(RowEntry(spec: spec, titleLabel: titleLbl, subtitleLabel: subLbl, divider: div))
    }
  }

  required init?(coder: NSCoder) { nil }

  func layoutHeight(forWidth w: CGFloat) -> CGFloat {
    let padH: CGFloat = 16
    var y: CGFloat = 0

    for entry in entries {
      let ctrlW = entry.spec.controlWidth
      let textW = max(140, w - padH * 2 - (ctrlW > 0 ? ctrlW + 16 : 0))
      let rowStart = y
      y += 12

      entry.titleLabel.frame = NSRect(x: padH, y: y, width: textW, height: 18)
      y += 20

      entry.subtitleLabel.preferredMaxLayoutWidth = textW
      let subSize = entry.subtitleLabel.sizeThatFits(NSSize(width: textW, height: 60))
      let subH = max(15, ceil(subSize.height))
      entry.subtitleLabel.frame = NSRect(x: padH, y: y, width: textW, height: subH)
      y += subH + 10

      if let ctrl = entry.spec.control {
        let ctrlH = max(22, ctrl.intrinsicContentSize.height > 0 ? ctrl.intrinsicContentSize.height : 24)
        let rowMid = rowStart + max(60, y - rowStart) * 0.5
        ctrl.frame = NSRect(x: w - padH - ctrlW, y: floor(rowMid - ctrlH * 0.5), width: ctrlW, height: ctrlH)
      }

      if let extra = entry.spec.extraBody {
        let extraW = max(160, w - padH * 2)
        let extraH: CGFloat
        if let tf = extra as? NSTextField {
          tf.preferredMaxLayoutWidth = extraW
          extraH = max(18, ceil(tf.sizeThatFits(NSSize(width: extraW, height: 60)).height))
        } else {
          extraH = max(24, extra.frame.height)
        }
        extra.frame = NSRect(x: padH, y: y, width: extraW, height: extraH)
        y += extraH + 12
      } else {
        y = max(y, rowStart + 60)
      }

      if let div = entry.divider {
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        div.frame = CGRect(x: padH, y: y - 1, width: max(0, w - padH * 2), height: 1)
        CATransaction.commit()
      }
    }
    return y
  }

  func applyTheme(isDark: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    layer?.backgroundColor = p.bg.cgColor
    layer?.borderColor = p.line.cgColor
    for entry in entries {
      entry.divider?.backgroundColor = p.line.cgColor
    }
    CATransaction.commit()

    for entry in entries {
      entry.titleLabel.textColor = p.ink
      entry.subtitleLabel.textColor = p.muted
      if let tf = entry.spec.extraBody as? NSTextField {
        tf.textColor = p.secondaryText
      }
    }
  }
}

private final class V15ExcludedAppChip: NSView {
  override var isFlipped: Bool { true }

  private let bgLayer = CALayer()
  private let label = NSTextField(labelWithString: "")
  private let removeBtn = NSButton(title: "×", target: nil, action: nil)
  private let name: String

  var onRemove: ((String) -> Void)?

  init(name: String, isDark: Bool) {
    self.name = name
    super.init(frame: .zero)
    wantsLayer = true

    let p = V15LibTokens.palette(isDark: isDark)
    bgLayer.cornerRadius = 6
    bgLayer.backgroundColor = p.panel.cgColor
    bgLayer.borderWidth = 1
    bgLayer.borderColor = p.line.cgColor
    layer?.addSublayer(bgLayer)

    label.stringValue = name
    label.font = .systemFont(ofSize: 11, weight: .medium)
    label.textColor = p.ink
    label.isBordered = false
    label.drawsBackground = false
    label.isEditable = false
    label.isSelectable = false
    addSubview(label)

    removeBtn.isBordered = false
    removeBtn.font = .systemFont(ofSize: 12, weight: .semibold)
    removeBtn.contentTintColor = p.muted
    removeBtn.target = self
    removeBtn.action = #selector(handleRemove)
    removeBtn.setAccessibilityLabel("从排除列表移除 \(name)")
    addSubview(removeBtn)
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize {
    label.sizeToFit()
    return NSSize(width: ceil(label.frame.width) + 28, height: 24)
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    CATransaction.commit()
    label.sizeToFit()
    label.frame = NSRect(x: 8, y: floor((bounds.height - label.frame.height) * 0.5), width: ceil(label.frame.width), height: ceil(label.frame.height))
    removeBtn.frame = NSRect(x: bounds.width - 18, y: 2, width: 16, height: 20)
  }

  @objc private func handleRemove() {
    onRemove?(name)
  }
}
