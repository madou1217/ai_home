import AppKit
import Foundation
import QuartzCore

// MARK: - V15 Native Library Preferences View (.native-settings)

/// Native Library preferences pane matching `paste-lumen-v15.html` `.native-settings`:
/// - `max-width: 720`, grouped `border-radius: 10`, `1px var(--a-line)`, `min-height: 60` rows.
/// - In-place sliding `V15LibraryToggleSwitch` controls (never rebuilt on toggle, A55).
/// - Zero large alert/banner containers and zero left colored bars (`AGENTS.md`).
/// - Covers Theme, Motion/Glow/Particles, Source visibility, Capture & Privacy exclusions,
///   Shortcuts, Storage retention/limits, Sync, and Clear History with native confirmation.
final class V15LibrarySettingsView: NSView {
  override var isFlipped: Bool { true }

  private let topBar = V15FlippedContainerView()
  private let topLineLayer = CALayer()
  let sidebarToggleButton = V15LibraryIconButton(
    glyph: .sidebarToggle,
    tooltip: "切换侧边栏"
  )
  private let headerTitleLabel = NSTextField(labelWithString: "偏好设置")
  private let backButton = NSButton(title: "返回记录", target: nil, action: nil)

  private let scrollView = NSScrollView()
  private let docView = V15FlippedContainerView()
  private let centerColumn = V15FlippedContainerView()

  private var sectionHeaders: [NSTextField] = []
  private var groupBoxes: [V15SettingsGroupBox] = []

  // Live controls updated in-place (A55)
  private let themePopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let motionSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "动态效果")
  private let glowSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "材质高光")
  private let particlesSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "光学粒子")

  private let showSourceSwitch = V15LibraryToggleSwitch(isOn: true, accessibilityLabel: "显示复制来源")
  private let captureSwitch = V15LibraryToggleSwitch(isOn: false, accessibilityLabel: "自动采集系统剪贴板")
  private let excludeField = NSTextField()
  private let excludeAddButton = NSButton(title: "添加", target: nil, action: nil)
  private let excludedChipsContainer = V15FlippedContainerView()

  private let hotkeyPopup = NSPopUpButton(frame: .zero, pullsDown: false)

  private let retentionPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let maxItemsPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let syncSwitch = V15LibraryToggleSwitch(isOn: false, accessibilityLabel: "跨设备剪贴板同步")
  private let syncNowButton = NSButton(title: "立即同步", target: nil, action: nil)
  private let clearHistoryButton = NSButton(title: "清空历史记录…", target: nil, action: nil)

  private let retentionOptions: [Int] = [7, 30, 90, 365]
  private let maxItemsOptions: [Int] = [100, 500, 1000, 5000]
  private let hotkeyOptions: [String] = ["⌥V", "⌃⇧V", "⌘⇧V"]

  private var isDark = false

  var onToggleSidebar: (() -> Void)?
  var onBackToLibrary: (() -> Void)?
  var onClearAllHistory: (() -> Void)?
  var onToast: ((String) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true

    topBar.wantsLayer = true
    topBar.layer?.addSublayer(topLineLayer)
    addSubview(topBar)

    sidebarToggleButton.onAction = { [weak self] in self?.onToggleSidebar?() }
    topBar.addSubview(sidebarToggleButton)

    headerTitleLabel.font = .systemFont(ofSize: 15, weight: .semibold)
    headerTitleLabel.isBordered = false
    headerTitleLabel.drawsBackground = false
    headerTitleLabel.isEditable = false
    headerTitleLabel.isSelectable = false
    topBar.addSubview(headerTitleLabel)

    backButton.bezelStyle = .rounded
    backButton.controlSize = .small
    backButton.target = self
    backButton.action = #selector(handleBack)
    topBar.addSubview(backButton)

    scrollView.hasVerticalScroller = true
    scrollView.hasHorizontalScroller = false
    scrollView.autohidesScrollers = true
    scrollView.drawsBackground = false
    scrollView.borderType = .noBorder
    scrollView.documentView = docView
    addSubview(scrollView)

    docView.addSubview(centerColumn)

    buildControls()
    buildSections()
    syncFromStore(animated: false)
    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    let w = bounds.width
    let h = bounds.height
    let topH = V15LibraryToolbarView.preferredHeight

    topBar.frame = NSRect(x: 0, y: 0, width: w, height: topH)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    topLineLayer.frame = CGRect(x: 0, y: max(0, topH - 1), width: w, height: 1)
    CATransaction.commit()

    let cy = V15LibTokens.Toolbar.paddingTop + V15LibTokens.Toolbar.searchHeight * 0.5
    let btnS = V15LibTokens.Toolbar.iconButtonSize
    sidebarToggleButton.frame = NSRect(x: V15LibTokens.Toolbar.paddingLeft, y: cy - btnS * 0.5, width: btnS, height: btnS)
    headerTitleLabel.frame = NSRect(x: sidebarToggleButton.frame.maxX + 12, y: cy - 10, width: 160, height: 20)
    backButton.frame = NSRect(x: w - V15LibTokens.Toolbar.paddingRight - 76, y: cy - 12, width: 76, height: 24)

    scrollView.frame = NSRect(x: 0, y: topH, width: w, height: max(80, h - topH))
    layoutDocument(viewportWidth: scrollView.contentView.bounds.width, viewportHeight: scrollView.contentView.bounds.height)
  }

  private func buildControls() {
    themePopup.addItems(withTitles: ["浅色", "深色"])
    themePopup.target = self
    themePopup.action = #selector(handleThemePopup)

    motionSwitch.onToggle = { enabled in
      LumenClipboardStore.shared.updatePreferences { $0.motion = enabled }
    }
    glowSwitch.onToggle = { enabled in
      LumenClipboardStore.shared.updatePreferences { $0.glow = enabled }
    }
    particlesSwitch.onToggle = { enabled in
      LumenClipboardStore.shared.updatePreferences { $0.particles = enabled }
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

    hotkeyPopup.addItems(withTitles: hotkeyOptions)
    hotkeyPopup.target = self
    hotkeyPopup.action = #selector(handleHotkeyPopup)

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

    clearHistoryButton.bezelStyle = .rounded
    clearHistoryButton.controlSize = .small
    clearHistoryButton.contentTintColor = V15LibTokens.light.danger
    clearHistoryButton.target = self
    clearHistoryButton.action = #selector(handleClearHistoryClicked)
  }

  private func buildSections() {
    // Section 1: 外观与动效
    addSection(
      title: "外观与动效",
      rows: [
        V15SettingsRowSpec(
          title: "界面主题",
          subtitle: "在 Orbit 轨道与管理窗口间即时同步浅色 / 深色外观",
          control: themePopup,
          controlWidth: 112
        ),
        V15SettingsRowSpec(
          title: "动态效果",
          subtitle: "启用面板连续折叠、图库重排与粒子过渡（系统“减弱动态效果”优先级更高）",
          control: motionSwitch,
          controlWidth: 38
        ),
        V15SettingsRowSpec(
          title: "光学高光与材质",
          subtitle: "Orbit 指针光泽、顶边高光与选中光带",
          control: glowSwitch,
          controlWidth: 38
        ),
        V15SettingsRowSpec(
          title: "柔光粒子",
          subtitle: "卡片移除解构与实时捕获聚合粒子",
          control: particlesSwitch,
          controlWidth: 38
        )
      ]
    )

    // Section 2: 来源与隐私
    let excludeInputRow = V15FlippedContainerView()
    excludeInputRow.addSubview(excludeField)
    excludeInputRow.addSubview(excludeAddButton)
    excludeField.frame = NSRect(x: 0, y: 0, width: 204, height: 24)
    excludeAddButton.frame = NSRect(x: 210, y: 0, width: 52, height: 24)

    addSection(
      title: "来源与隐私",
      rows: [
        V15SettingsRowSpec(
          title: "显示复制来源",
          subtitle: "在列表、图库、Orbit 与 Inspector 中展示来源应用（仅控制展示，不停止采集）",
          control: showSourceSwitch,
          controlWidth: 38
        ),
        V15SettingsRowSpec(
          title: "自动采集系统剪贴板",
          subtitle: "记录外部应用复制的文本、代码、链接、图片与文件集合",
          control: captureSwitch,
          controlWidth: 38
        ),
        V15SettingsRowSpec(
          title: "隐私排除应用",
          subtitle: "来自排除列表的敏感内容不纳入剪贴板历史",
          control: excludeInputRow,
          controlWidth: 262,
          extraBody: excludedChipsContainer
        )
      ]
    )

    // Section 3: 快捷键
    let shortcutSummary = NSTextField(labelWithString: "⌘F 搜索 · ⌘N 新建 · ⌘A 全选 · ⌘Z 撤销 · Space 预览 · Enter 复制 · Delete 移除")
    shortcutSummary.font = .monospacedSystemFont(ofSize: 11, weight: .regular)
    shortcutSummary.lineBreakMode = .byWordWrapping
    shortcutSummary.maximumNumberOfLines = 2
    shortcutSummary.isBordered = false
    shortcutSummary.drawsBackground = false
    shortcutSummary.isEditable = false
    shortcutSummary.isSelectable = false

    addSection(
      title: "快捷键",
      rows: [
        V15SettingsRowSpec(
          title: "呼出 Orbit 轨道",
          subtitle: "macOS 下 ⌥V 可能与部分输入法的特殊字符冲突，必要时可切换组合键",
          control: hotkeyPopup,
          controlWidth: 112
        ),
        V15SettingsRowSpec(
          title: "管理窗口快捷键",
          subtitle: "输入框激活时自动让出焦点，避免误触发全局动作",
          control: nil,
          controlWidth: 0,
          extraBody: shortcutSummary
        )
      ]
    )

    // Section 4: 存储与同步
    let syncControls = V15FlippedContainerView()
    syncControls.addSubview(syncNowButton)
    syncControls.addSubview(syncSwitch)
    syncNowButton.frame = NSRect(x: 0, y: 0, width: 76, height: 24)
    syncSwitch.frame = NSRect(x: 84, y: 1, width: 38, height: 22)

    addSection(
      title: "存储与同步",
      rows: [
        V15SettingsRowSpec(
          title: "历史保留期限",
          subtitle: "超出期限的非固定记录将按策略自动清理",
          control: retentionPopup,
          controlWidth: 112
        ),
        V15SettingsRowSpec(
          title: "最大历史记录数",
          subtitle: "控制本地资料库容量上限（固定记录优先保留）",
          control: maxItemsPopup,
          controlWidth: 112
        ),
        V15SettingsRowSpec(
          title: "跨设备剪贴板同步",
          subtitle: "通过已配置的 AIH 服务端在受信任设备间同步历史",
          control: syncControls,
          controlWidth: 122
        ),
        V15SettingsRowSpec(
          title: "清空历史记录",
          subtitle: "仅清空剪贴板历史条目，绝不删除磁盘上的原始文件",
          control: clearHistoryButton,
          controlWidth: 116
        )
      ]
    )

    rebuildExcludedChips()
  }

  private func addSection(title: String, rows: [V15SettingsRowSpec]) {
    let header = NSTextField(labelWithString: title)
    header.font = .systemFont(ofSize: 13.5, weight: .semibold)
    header.isBordered = false
    header.drawsBackground = false
    header.isEditable = false
    header.isSelectable = false
    centerColumn.addSubview(header)
    sectionHeaders.append(header)

    let box = V15SettingsGroupBox(rows: rows)
    centerColumn.addSubview(box)
    groupBoxes.append(box)
  }

  private func layoutDocument(viewportWidth vw: CGFloat, viewportHeight vh: CGFloat) {
    let colW = min(720, max(360, vw - 44))
    let colX = floor((vw - colW) * 0.5)
    var y: CGFloat = 20

    layoutExcludedChips(maxWidth: colW - 32)

    for idx in 0..<groupBoxes.count {
      let header = sectionHeaders[idx]
      header.frame = NSRect(x: 2, y: y, width: colW - 4, height: 20)
      y += 26

      let box = groupBoxes[idx]
      let boxH = box.layoutHeight(forWidth: colW)
      box.frame = NSRect(x: 0, y: y, width: colW, height: boxH)
      y += boxH + 22
    }

    centerColumn.frame = NSRect(x: colX, y: 0, width: colW, height: y + 12)
    docView.frame = NSRect(x: 0, y: 0, width: vw, height: max(vh, y + 24))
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

    themePopup.selectItem(at: prefs.theme == .dark ? 1 : 0)
    motionSwitch.setOn(prefs.motion, animated: animated)
    glowSwitch.setOn(prefs.glow, animated: animated)
    particlesSwitch.setOn(prefs.particles, animated: animated)

    showSourceSwitch.setOn(V15LibraryPrefs.showSource, animated: animated)
    captureSwitch.setOn(settings.captureEnabled, animated: animated)
    syncSwitch.setOn(settings.syncEnabled, animated: animated)

    if let hkIdx = hotkeyOptions.firstIndex(of: V15LibraryPrefs.orbitHotkey) {
      hotkeyPopup.selectItem(at: hkIdx)
    }
    if let rIdx = retentionOptions.firstIndex(of: settings.retentionDays) {
      retentionPopup.selectItem(at: rIdx)
    }
    if let mIdx = maxItemsOptions.firstIndex(of: settings.maxItems) {
      maxItemsPopup.selectItem(at: mIdx)
    }
  }

  func setSidebarExpanded(_ expanded: Bool) {
    sidebarToggleButton.setExpandedState(expanded)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    layer?.backgroundColor = p.bg.cgColor
    topLineLayer.backgroundColor = p.line.cgColor
    CATransaction.commit()

    headerTitleLabel.textColor = p.ink
    sidebarToggleButton.applyTheme(isDark: isDark)
    clearHistoryButton.contentTintColor = p.danger

    for h in sectionHeaders {
      h.textColor = p.ink
    }
    for box in groupBoxes {
      box.applyTheme(isDark: isDark)
    }
    motionSwitch.applyTheme(isDark: isDark)
    glowSwitch.applyTheme(isDark: isDark)
    particlesSwitch.applyTheme(isDark: isDark)
    showSourceSwitch.applyTheme(isDark: isDark)
    captureSwitch.applyTheme(isDark: isDark)
    syncSwitch.applyTheme(isDark: isDark)
    rebuildExcludedChips()
  }

  // MARK: Actions

  @objc private func handleBack() {
    onBackToLibrary?()
  }

  @objc private func handleThemePopup() {
    let mode: LumenVisualPreferences.ThemeMode = themePopup.indexOfSelectedItem == 1 ? .dark : .light
    LumenClipboardStore.shared.updatePreferences { $0.theme = mode }
  }

  @objc private func handleHotkeyPopup() {
    let idx = hotkeyPopup.indexOfSelectedItem
    guard idx >= 0 && idx < hotkeyOptions.count else { return }
    V15LibraryPrefs.orbitHotkey = hotkeyOptions[idx]
    onToast?("Orbit 呼出快捷键已记录为 \(hotkeyOptions[idx])")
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
