import AppKit
import QuartzCore
import WebKit

enum TranslationPhase { case preflight, waiting, confirmation, streaming, done, stopped, failed }

// 仅负责布局与反馈，窗口和请求生命周期由 TranslationPanel 持有。
final class TranslationPanelContent: NSObject {
  let root = TranslationSurface()
  let sourceLanguage = NSTextField(labelWithString: "自动检测")
  let expand = TranslationAction(title: "", target: nil, action: nil)
  let closeButton = TranslationAction(title: "", target: nil, action: nil)
  let views = NSSegmentedControl(labels: ["原文", "译文", "双语"], trackingMode: .selectOne, target: nil, action: nil)
  private let sourceCard = TranslationSurface(kind: .source)
  private let advanced = NSStackView()
  private var expanded = false
  var onExpand: ((Bool) -> Void)?
  private let sourceDetail = NSTextView()
  private let sourceScroll = NSScrollView()
  let targetMenu = NSPopUpButton()
  let pin = TranslationAction(title: "", target: nil, action: nil)
  let settingsButton = TranslationAction(title: "", target: nil, action: nil)
  let historyButton = TranslationAction(title: "", target: nil, action: nil)
  let modelPicker = NSComboBox()
  let stop = TranslationAction(title: "停止", target: nil, action: nil)
  let copy = TranslationAction(title: "复制", target: nil, action: nil)
  let replace = TranslationAction(title: "替换原文", target: nil, action: nil)
  let retry = TranslationAction(title: "重新翻译", target: nil, action: nil)
  let override = TranslationAction(title: "仍然翻译", target: nil, action: nil)
  let keepOriginal = TranslationAction(title: "保持原文", target: nil, action: nil)
  let textView = NSTextView()
  let source = NSTextField(labelWithString: "")
  let phaseLabel = NSTextField(labelWithString: "准备翻译")
  let elapsed = NSTextField(labelWithString: "")
  let model = NSTextField(labelWithString: "AIH Translation")
  let hint = NSTextField(wrappingLabelWithString: "")
  let spinner = NSProgressIndicator()
  let scroll = NSScrollView()
  private(set) var phase = TranslationPhase.waiting
  private var hasOutput = false
  private var firstOutput = true
  private var copyRevision = 0
  private var serverSwitchPending = false
  private var confirmationAllowsOverride = false
  private var settingsWindow: TranslationSettingsWindow?
  var settingsHandler: (([String: Any]) -> Void)?
  var settingsTarget = "zh-Hans"
  var settingsReadingTheme = "plain"
  var settingsAutoCopy = false
  var settingsExecutionTarget = "aih-server"
  var settingsShortcut = ShortcutRegistry.defaultTranslationShortcut
  var settingsChatShortcut = ShortcutRegistry.defaultChatShortcut
  var settingsShortcutEnabled = true
  var settingsChatShortcutEnabled = true
  var settingsLanguages: [(String, String)] = []
  var settingsServerTargets: [[String: Any]] = []
  var settingsServerTarget: [String: Any]?
  private var pendingShortcutStatus = ""
  var reducedMotion: Bool { NSWorkspace.shared.accessibilityDisplayShouldReduceMotion }

  override init() {
    super.init()
    root.wantsLayer = true
    let stack = NSStackView()
    stack.orientation = .vertical
    stack.alignment = .leading
    stack.spacing = 10
    stack.translatesAutoresizingMaskIntoConstraints = false
    root.addSubview(stack)
    NSLayoutConstraint.activate([
      stack.leadingAnchor.constraint(equalTo: root.leadingAnchor, constant: 12),
      stack.trailingAnchor.constraint(equalTo: root.trailingAnchor, constant: -12),
      stack.topAnchor.constraint(equalTo: root.topAnchor, constant: 7),
      stack.bottomAnchor.constraint(equalTo: root.bottomAnchor, constant: -8)
    ])
    let heading = NSTextField(labelWithString: "→")
    heading.textColor = TranslationPalette.muted
    heading.font = .systemFont(ofSize: 12)
    sourceLanguage.font = .systemFont(ofSize: 13, weight: .medium)
    sourceLanguage.textColor = TranslationPalette.ink
    sourceLanguage.lineBreakMode = .byTruncatingTail
    sourceLanguage.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    targetMenu.controlSize = .small
    targetMenu.isBordered = false
    targetMenu.bezelStyle = .rounded
    targetMenu.font = .systemFont(ofSize: 13, weight: .medium)
    targetMenu.setAccessibilityLabel("目标语言")
    targetMenu.setContentHuggingPriority(.defaultLow, for: .horizontal)
    targetMenu.toolTip = "选择译文目标语言"
    pin.setButtonType(.toggle)
    for button in [pin, historyButton, settingsButton, expand, closeButton] {
      button.bezelStyle = .recessed
      button.isBordered = false
      button.imagePosition = .imageOnly
      button.widthAnchor.constraint(equalToConstant: 28).isActive = true
      button.heightAnchor.constraint(equalToConstant: 28).isActive = true
    }
    updatePin(false)
    settingsButton.image = NSImage(systemSymbolName: "slider.horizontal.3", accessibilityDescription: "翻译设置")
    settingsButton.toolTip = "翻译设置 · ⌘,"
    settingsButton.setAccessibilityLabel("翻译设置")
    historyButton.image = NSImage(systemSymbolName: "clock.arrow.circlepath", accessibilityDescription: "最近翻译")
    historyButton.toolTip = "最近翻译（仅本次运行，保存在内存中）"
    historyButton.setAccessibilityLabel("最近翻译")
    let headerSpacer = NSView()
    headerSpacer.setContentHuggingPriority(NSLayoutConstraint.Priority(1), for: .horizontal)
    let mark = TranslationSurface(kind: .accent)
    mark.widthAnchor.constraint(equalToConstant: 23).isActive = true
    mark.heightAnchor.constraint(equalToConstant: 23).isActive = true
    let glyph = NSImageView(image: NSImage(systemSymbolName: "character.bubble", accessibilityDescription: nil) ?? NSImage())
    glyph.contentTintColor = TranslationPalette.accent
    glyph.symbolConfiguration = .init(pointSize: 13, weight: .semibold)
    glyph.translatesAutoresizingMaskIntoConstraints = false
    mark.addSubview(glyph)
    NSLayoutConstraint.activate([glyph.centerXAnchor.constraint(equalTo: mark.centerXAnchor),glyph.centerYAnchor.constraint(equalTo: mark.centerYAnchor)])
    expand.image = NSImage(systemSymbolName: "arrow.up.left.and.arrow.down.right", accessibilityDescription: nil)
    expand.setAccessibilityLabel("展开")
    expand.target = self
    expand.action = #selector(toggleExpansion)
    closeButton.image = NSImage(systemSymbolName: "xmark", accessibilityDescription: nil)
    closeButton.setAccessibilityLabel("关闭划词浮窗")
    let controls = NSStackView(views: [mark, sourceLanguage, heading, targetMenu, headerSpacer, pin, expand, closeButton])
    controls.spacing = 5
    controls.alignment = .centerY
    controls.heightAnchor.constraint(equalToConstant: 35).isActive = true
    let topLine = TranslationSurface(kind: .divider)
    topLine.heightAnchor.constraint(equalToConstant: 1).isActive = true
    spinner.style = .spinning
    spinner.controlSize = .small
    spinner.isDisplayedWhenStopped = false
    spinner.widthAnchor.constraint(equalToConstant: 14).isActive = true
    spinner.heightAnchor.constraint(equalToConstant: 14).isActive = true
    phaseLabel.font = .systemFont(ofSize: 11, weight: .medium)
    elapsed.font = .monospacedDigitSystemFont(ofSize: 11, weight: .regular)
    elapsed.textColor = .secondaryLabelColor
    source.font = .systemFont(ofSize: 12)
    source.textColor = TranslationPalette.muted
    source.lineBreakMode = .byTruncatingTail
    source.cell?.usesSingleLineMode = false
    source.cell?.wraps = true
    source.maximumNumberOfLines = 3
    source.heightAnchor.constraint(lessThanOrEqualToConstant: 62).isActive = true
    // The preview is allowed to truncate within the chosen window width.
    // Its intrinsic single-line width must never enlarge the NSPanel.
    source.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    source.setContentHuggingPriority(.defaultLow, for: .horizontal)
    hint.font = .systemFont(ofSize: 12)
    hint.textColor = .secondaryLabelColor
    hint.maximumNumberOfLines = 2
    hint.lineBreakMode = .byTruncatingTail
    hint.heightAnchor.constraint(lessThanOrEqualToConstant: 36).isActive = true
    hint.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    textView.isEditable = false
    textView.isSelectable = true
    textView.drawsBackground = false
    textView.font = .systemFont(ofSize: 16)
    textView.textColor = TranslationPalette.ink
    textView.textContainerInset = NSSize(width: 0, height: 5)
    textView.isHorizontallyResizable = false
    textView.isVerticallyResizable = true
    textView.minSize = .zero
    textView.maxSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
    textView.autoresizingMask = [.width]
    textView.textContainer?.containerSize = NSSize(width: 390, height: CGFloat.greatestFiniteMagnitude)
    textView.textContainer?.widthTracksTextView = true
    textView.textContainer?.lineBreakMode = .byWordWrapping
    textView.setAccessibilityLabel("译文")
    scroll.drawsBackground = false
    scroll.hasVerticalScroller = true
    scroll.hasHorizontalScroller = false
    scroll.autohidesScrollers = true
    scroll.scrollerStyle = .overlay
    scroll.verticalScroller?.controlSize = .small
    scroll.borderType = .noBorder
    scroll.documentView = textView
    scroll.heightAnchor.constraint(greaterThanOrEqualToConstant: 52).isActive = true
    scroll.setContentHuggingPriority(.defaultLow, for: .vertical)
    sourceDetail.isEditable = false
    sourceDetail.isSelectable = true
    sourceDetail.drawsBackground = false
    sourceDetail.font = .systemFont(ofSize: 15)
    sourceDetail.textColor = TranslationPalette.ink
    sourceDetail.textContainerInset = NSSize(width: 4, height: 6)
    sourceDetail.isHorizontallyResizable = false
    sourceDetail.isVerticallyResizable = true
    sourceDetail.minSize = .zero
    sourceDetail.maxSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
    sourceDetail.autoresizingMask = [.width]
    sourceDetail.textContainer?.widthTracksTextView = true
    sourceDetail.setAccessibilityLabel("完整原文")
    sourceScroll.drawsBackground = false
    sourceScroll.hasVerticalScroller = true
    sourceScroll.autohidesScrollers = true
    sourceScroll.scrollerStyle = .overlay
    sourceScroll.verticalScroller?.controlSize = .small
    sourceScroll.borderType = .noBorder
    sourceScroll.documentView = sourceDetail
    sourceScroll.heightAnchor.constraint(greaterThanOrEqualToConstant: 52).isActive = true
    sourceScroll.setContentHuggingPriority(.defaultLow, for: .vertical)
    sourceScroll.isHidden = true
    modelPicker.isEditable = true
    modelPicker.completes = true
    modelPicker.numberOfVisibleItems = 8
    modelPicker.placeholderString = "默认模型 · 可输入模型 ID"
    modelPicker.font = .systemFont(ofSize: 12)
    modelPicker.setAccessibilityLabel("翻译模型，可选择或手动输入模型 ID")
    modelPicker.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    modelPicker.setContentHuggingPriority(.defaultLow, for: .horizontal)
    // 模型选择仅在展开状态显示，保留原生输入和下拉语义。
    modelPicker.controlSize = .small
    modelPicker.font = .systemFont(ofSize: 12)
    modelPicker.widthAnchor.constraint(lessThanOrEqualToConstant: 180).isActive = true
    model.font = .systemFont(ofSize: 10)
    model.textColor = .tertiaryLabelColor
    model.lineBreakMode = .byTruncatingMiddle
    model.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    for button in [stop, retry, override, keepOriginal, replace, copy] {
      button.bezelStyle = .rounded
      button.isBordered = false
      button.controlSize = .small
      button.font = .systemFont(ofSize: 12, weight: .medium)
      button.imagePosition = .noImage
      button.heightAnchor.constraint(greaterThanOrEqualToConstant: 26).isActive = true
    }
    stop.image = NSImage(systemSymbolName: "stop.fill", accessibilityDescription: nil)
    retry.image = NSImage(systemSymbolName: "arrow.clockwise", accessibilityDescription: nil)
    copy.image = NSImage(systemSymbolName: "doc.on.doc", accessibilityDescription: nil)
    replace.image = NSImage(systemSymbolName: "arrow.down.doc", accessibilityDescription: nil)
    stop.setAccessibilityLabel("停止翻译")
    retry.setAccessibilityLabel("重新翻译")
    override.setAccessibilityLabel("仍然翻译")
    keepOriginal.setAccessibilityLabel("保持原文")
    replace.setAccessibilityLabel("替换原文")
    replace.title = "替换"
    replace.toolTip = "替换原文；完成后可用 ⌘Z / Ctrl+Z 撤回"
    copy.setAccessibilityLabel("复制译文")
    let actionSpacer = NSView()
    actionSpacer.setContentHuggingPriority(.defaultLow, for: .horizontal)
    // 布局只保留三层：顶部（目标语言 + 工具）、原文摘要与译文、底部一条状态/操作栏。
    // 以前是 8 行竖排（目标、模型、原文、状态、提示、译文、模型名、按钮），视线要上下跳。
    // 模型、历史和设置集中于展开区域；底栏只保留状态与翻译操作。
    copy.primary = true
    let footerLine = TranslationSurface(kind: .divider)
    footerLine.heightAnchor.constraint(equalToConstant: 1).isActive = true
    phaseLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    elapsed.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    let footer = NSStackView(views: [spinner, phaseLabel, elapsed, actionSpacer, stop, retry, override, keepOriginal, replace, copy])
    footer.alignment = .centerY
    footer.heightAnchor.constraint(greaterThanOrEqualToConstant: 30).isActive = true
    footer.spacing = 6
    footer.setCustomSpacing(4, after: spinner)
    footer.setCustomSpacing(8, after: phaseLabel)
    model.isHidden = true
    textView.font = .systemFont(ofSize: 17, weight: .medium)
    source.translatesAutoresizingMaskIntoConstraints = false
    sourceCard.addSubview(source)
    NSLayoutConstraint.activate([
      source.leadingAnchor.constraint(equalTo: sourceCard.leadingAnchor, constant: 10),
      source.trailingAnchor.constraint(equalTo: sourceCard.trailingAnchor, constant: -10),
      source.topAnchor.constraint(equalTo: sourceCard.topAnchor, constant: 8),
      source.bottomAnchor.constraint(equalTo: sourceCard.bottomAnchor, constant: -8),
    ])
    views.selectedSegment = 2
    views.segmentStyle = .rounded
    views.controlSize = .small
    views.selectedSegmentBezelColor = TranslationPalette.accent
    views.target = self
    views.action = #selector(changeView)
    let advancedSpacer = NSView()
    advancedSpacer.setContentHuggingPriority(.defaultLow, for: .horizontal)
    advanced.orientation = .horizontal
    advanced.spacing = 6
    advanced.alignment = .centerY
    for v in [views, advancedSpacer, modelPicker, historyButton, settingsButton] { advanced.addArrangedSubview(v) }
    advanced.heightAnchor.constraint(equalToConstant: 31).isActive = true
    advanced.isHidden = true
    for row in [controls, topLine, sourceCard, hint, scroll, sourceScroll, advanced, footerLine, footer] {
      stack.addArrangedSubview(row)
      row.widthAnchor.constraint(equalTo: stack.widthAnchor).isActive = true
    }
    stack.setCustomSpacing(5, after: controls)
    stack.setCustomSpacing(5, after: footerLine)
    setPhase(.waiting, animated: false)
  }

  @objc private func toggleExpansion() {
    expanded.toggle()
    advanced.isHidden = !expanded
    if !expanded { views.selectedSegment = 2; changeView() }
    expand.image = NSImage(systemSymbolName: expanded ? "arrow.down.right.and.arrow.up.left" : "arrow.up.left.and.arrow.down.right", accessibilityDescription: nil)
    expand.setAccessibilityLabel(expanded ? "收起" : "展开")
    onExpand?(expanded)
  }

  @objc private func changeView() {
    sourceCard.isHidden = views.selectedSegment != 2
    scroll.isHidden = views.selectedSegment == 0
    sourceScroll.isHidden = views.selectedSegment != 0
  }

  func begin(_ text: String) {
    sourceLanguage.stringValue = "自动检测"
    views.selectedSegment = 2
    changeView()
    copyRevision += 1
    confirmationAllowsOverride = false
    source.stringValue = text.replacingOccurrences(of: "\n", with: " ")
    source.toolTip = text
    sourceDetail.string = text
    sourceScroll.contentView.scroll(to: .zero)
    textView.string = ""
    hasOutput = false
    firstOutput = true
    copy.title = "复制"
    copy.image = NSImage(systemSymbolName: "doc.on.doc", accessibilityDescription: nil)
    hint.textColor = .secondaryLabelColor
    model.stringValue = ""
    replace.title = "替换"
    replace.image = NSImage(systemSymbolName: "arrow.down.doc", accessibilityDescription: nil)
    setPhase(.waiting)
    scroll.contentView.scroll(to: .zero)
  }

  /// Reading style for the translation text (same ids as the browser extension's
  /// reading-themes.js). Underlines/backgrounds are text attributes, so they wrap with
  /// every line; frame-only styles fall back to plain here.
  private func readingAttributes(_ paragraph: NSParagraphStyle) -> [NSAttributedString.Key: Any] {
    var attributes: [NSAttributedString.Key: Any] = [
      .font: NSFont.systemFont(ofSize: 17, weight: .medium), .foregroundColor: TranslationPalette.ink, .paragraphStyle: paragraph
    ]
    let underline: NSUnderlineStyle?
    switch settingsReadingTheme {
    case "underline-solid": underline = .single
    case "underline-dashed": underline = [.single, .patternDash]
    case "underline-dotted": underline = [.single, .patternDot]
    case "underline-wavy": underline = [.thick, .patternDashDotDot]
    default: underline = nil
    }
    if let underline = underline {
      attributes[.underlineStyle] = underline.rawValue
      attributes[.underlineColor] = NSColor.controlAccentColor.withAlphaComponent(0.7)
    }
    switch settingsReadingTheme {
    case "soft": attributes[.backgroundColor] = NSColor.labelColor.withAlphaComponent(0.06)
    case "hud":
      attributes[.backgroundColor] = NSColor.systemTeal.withAlphaComponent(0.08)
      attributes[.foregroundColor] = NSColor.labelColor
    case "cyberpunk":
      attributes[.backgroundColor] = NSColor.systemPurple.withAlphaComponent(0.08)
      attributes[.underlineStyle] = NSUnderlineStyle.single.rawValue
      attributes[.underlineColor] = NSColor.systemPink.withAlphaComponent(0.6)
    default: break
    }
    return attributes
  }

  func setOutput(_ text: String) {
    // Append deltas without resetting the reader's selection or scroll position.
    let visibleOrigin = scroll.contentView.bounds.origin
    let selectedRanges = textView.selectedRanges
    let paragraph = NSMutableParagraphStyle()
    paragraph.lineSpacing = 5
    paragraph.paragraphSpacing = 10
    paragraph.lineBreakMode = .byWordWrapping
    let attributes = readingAttributes(paragraph)
    let previous = textView.string
    if text.hasPrefix(previous), let storage = textView.textStorage {
      storage.append(NSAttributedString(string: String(text.dropFirst(previous.count)), attributes: attributes))
    } else {
      textView.textStorage?.setAttributedString(NSAttributedString(string: text, attributes: attributes))
    }
    if !previous.isEmpty {
      let length = (text as NSString).length
      textView.selectedRanges = selectedRanges.filter { NSMaxRange($0.rangeValue) <= length }
      scroll.contentView.scroll(to: visibleOrigin)
      scroll.reflectScrolledClipView(scroll.contentView)
    }
    hasOutput = !text.isEmpty
    if firstOutput && hasOutput {
      firstOutput = false
      fadeIn(textView)
    }
    if hasOutput && copy.isHidden { copy.isHidden = false; fadeIn(copy) }
  }

  private func fadeIn(_ view: NSView) {
    guard !reducedMotion else { view.alphaValue = 1; return }
    view.alphaValue = 0.35
    NSAnimationContext.runAnimationGroup { context in
      context.duration = 0.18
      view.animator().alphaValue = 1
    }
  }

  func setPhase(_ next: TranslationPhase, animated: Bool = true) {
    phase = next
    elapsed.isHidden = next == .preflight || next == .confirmation
    let busy = next == .preflight || next == .waiting || next == .streaming
    let labels: [TranslationPhase: String] = [.preflight: "正在准备翻译", .waiting: "等待模型响应", .confirmation: "需要确认目标语言", .streaming: "正在生成译文", .done: "翻译完成", .stopped: "已停止", .failed: "翻译失败"]
    phaseLabel.stringValue = labels[next] ?? ""
    phaseLabel.textColor = next == .failed ? .systemRed : next == .done ? .secondaryLabelColor : busy ? TranslationPalette.accent : .secondaryLabelColor
    hint.stringValue = next == .preflight ? "正在确认原文与目标语言…" : next == .waiting ? "译文即将出现，生成后会实时显示" : next == .confirmation ? "请选择其它目标语言，或明确选择仍然翻译" : next == .stopped && !hasOutput ? "已停止生成，可以重新翻译" : ""
    hint.isHidden = hint.stringValue.isEmpty
    if busy && !reducedMotion { spinner.startAnimation(nil) } else { spinner.stopAnimation(nil) }
    stop.isHidden = !busy
    retry.isHidden = busy || next == .confirmation
    override.isHidden = next != .confirmation || !confirmationAllowsOverride
    keepOriginal.isHidden = next != .confirmation
    retry.title = "重试"
    copy.isHidden = !hasOutput
    replace.isHidden = true
    if animated { fadeIn(phaseLabel); if !busy { fadeIn(retry) } }
  }

  func setReplacementAvailable(_ available: Bool) {
    replace.isHidden = !available || !hasOutput
    if available { fadeIn(replace) }
  }

  func replacementApplied() {
    replace.title = "撤回替换"
    replace.image = NSImage(systemSymbolName: "arrow.uturn.backward", accessibilityDescription: nil)
    fadeIn(replace)
  }

  func replacementUndone() {
    replace.title = "替换"
    replace.image = NSImage(systemSymbolName: "arrow.down.doc", accessibilityDescription: nil)
    fadeIn(replace)
  }

  func showConfirmation(_ message: String, allowsOverride: Bool) {
    confirmationAllowsOverride = allowsOverride
    // Only a confirmed same-language pair may bypass the guard. Missing or
    // low-confidence language information must be resolved through the target
    // picker; showing an override there would make the panel look ready while
    // the request is still ambiguous.
    setPhase(.confirmation)
    hint.stringValue = message
    hint.textColor = .secondaryLabelColor
    hint.isHidden = false
  }

  func showPreflight(_ message: String = "正在确认原文与目标语言…") {
    setPhase(.preflight)
    hint.stringValue = message
    hint.textColor = .secondaryLabelColor
    hint.isHidden = false
  }

  func serverSwitching(_ label: String) {
    serverSwitchPending = true
    model.stringValue = "正在切换：\(label)"
    model.toolTip = model.stringValue
    hint.stringValue = "正在连接翻译服务…"
    hint.textColor = .secondaryLabelColor
    hint.isHidden = false
  }

  func serverReady(_ label: String) {
    guard serverSwitchPending else { return }
    serverSwitchPending = false
    model.stringValue = "服务：\(label)"
    model.toolTip = model.stringValue
    hint.stringValue = "翻译服务已就绪"
    hint.textColor = .systemGreen
    hint.isHidden = false
    fadeIn(hint)
  }

  func serverFailure(_ message: String) {
    serverSwitchPending = false
    failure(message)
  }

  func updatePin(_ pinned: Bool) {
    pin.image = NSImage(systemSymbolName: pinned ? "pin.fill" : "pin", accessibilityDescription: nil)
    pin.contentTintColor = pinned ? .controlAccentColor : .secondaryLabelColor
    pin.setAccessibilityLabel(pinned ? "取消置顶" : "置顶面板")
    pin.toolTip = pinned ? "已置顶 · 点击取消" : "保持在其他窗口上方，不改变位置"
    fadeIn(pin)
  }

  func updateElapsed(_ seconds: TimeInterval) {
    guard phase != .confirmation && phase != .preflight else { elapsed.stringValue = ""; return }
    elapsed.stringValue = seconds < 1 ? String(format: "%.0f ms", max(0, seconds) * 1000) : String(format: "%.1f s", seconds)
    if phase == .waiting && seconds >= 8 {
      phaseLabel.stringValue = "仍在等待模型响应"
      hint.stringValue = "尚未收到译文。可以停止，或换一个模型重试。"
      hint.textColor = .secondaryLabelColor
      hint.isHidden = false
    }
  }

  func failure(_ message: String) {
    setPhase(.failed)
    hint.stringValue = message
    hint.textColor = .systemRed
    hint.isHidden = false
  }

  func autoCopied() {
    copyRevision += 1
    let revision = copyRevision
    copy.title = "已自动复制"
    copy.image = NSImage(systemSymbolName: "checkmark", accessibilityDescription: nil)
    fadeIn(copy)
    DispatchQueue.main.asyncAfter(deadline: .now() + 1.8) { [weak self] in
      guard let self = self, self.copyRevision == revision else { return }
      self.copy.title = "复制"
      self.copy.image = NSImage(systemSymbolName: "doc.on.doc", accessibilityDescription: nil)
    }
  }

  func copied() {
    copyRevision += 1
    let revision = copyRevision
    copy.title = "已复制"
    copy.image = NSImage(systemSymbolName: "checkmark", accessibilityDescription: nil)
    fadeIn(copy)
    DispatchQueue.main.asyncAfter(deadline: .now() + 1.8) { [weak self] in
      guard let self = self, self.copyRevision == revision else { return }
      self.copy.title = "复制"
      self.copy.image = NSImage(systemSymbolName: "doc.on.doc", accessibilityDescription: nil)
    }
  }

  /// Raises the single native settings window. Configuration is intentionally
  /// passed as value state so this view never needs to open or embed WebUI.
  func showSettings() {
    if let settingsWindow = settingsWindow {
      settingsWindow.present(on: NSScreen.main)
      return
    }
    guard let settingsHandler = settingsHandler else { return }
    let created = TranslationSettingsWindow(
      target: settingsTarget,
      readingTheme: settingsReadingTheme,
      autoCopyEnabled: settingsAutoCopy,
      executionTarget: settingsExecutionTarget,
      shortcut: settingsShortcut,
      chatShortcut: settingsChatShortcut,
      shortcutEnabled: settingsShortcutEnabled,
      chatShortcutEnabled: settingsChatShortcutEnabled,
      shortcutStatus: pendingShortcutStatus,
      languages: settingsLanguages,
      serverTargets: settingsServerTargets,
      selectedServerTarget: settingsServerTarget,
      reducedMotion: reducedMotion,
      emit: settingsHandler,
      onClosed: { [weak self] in self?.settingsWindow = nil }
    )
    settingsWindow = created
    created.setShortcutStatus(pendingShortcutStatus)
    created.present(on: NSScreen.main)
  }

  /// Keep shortcut registration failures visible without stopping the helper
  /// or replacing the host application's menus.
  func showShortcutStatus(_ message: String) {
    pendingShortcutStatus = message
    hint.stringValue = message
    hint.textColor = .systemRed
    hint.isHidden = false
    fadeIn(hint)
    settingsWindow?.setShortcutStatus(message)
  }
}

// A single, AppKit-accessible painted selection action. The browser uses
// the same 84 x 32 geometry, semantic colors and translation glyph.
final class TranslationTriggerButton: NSButton {
  private var hoverTracking: NSTrackingArea?
  private var hovered = false
  override func updateTrackingAreas() {
    super.updateTrackingAreas()
    if let area = hoverTracking { removeTrackingArea(area) }
    let area = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited,.activeAlways,.inVisibleRect], owner: self)
    addTrackingArea(area); hoverTracking = area
  }
  override func mouseEntered(with event: NSEvent) { hovered = true; needsDisplay = true }
  override func mouseExited(with event: NSEvent) { hovered = false; needsDisplay = true }
  override func highlight(_ flag: Bool) { super.highlight(flag); needsDisplay = true }
  override func viewDidChangeEffectiveAppearance() { super.viewDidChangeEffectiveAppearance(); needsDisplay = true }
  override func draw(_ dirtyRect: NSRect) {
    effectiveAppearance.performAsCurrentDrawingAppearance {
      let dark = effectiveAppearance.bestMatch(from: [.darkAqua,.aqua]) == .darkAqua
      let solid = NSWorkspace.shared.accessibilityDisplayShouldReduceTransparency || NSWorkspace.shared.accessibilityDisplayShouldIncreaseContrast
      let shape = NSBezierPath(roundedRect: bounds.insetBy(dx:0.5,dy:0.5),xRadius:15.5,yRadius:15.5)
      let hot = hovered && !isHighlighted
      func rgb(_ value: UInt32, _ alpha: CGFloat = 1) -> NSColor {
        NSColor(srgbRed: CGFloat((value >> 16) & 255)/255, green: CGFloat((value >> 8) & 255)/255, blue: CGFloat(value & 255)/255, alpha: solid ? 1 : alpha)
      }
      let top = dark ? rgb(hot ? 0x565167 : 0x454253,0.97) : rgb(0xffffff,0.98)
      let bottom = dark ? rgb(isHighlighted ? 0x282334 : 0x302c40,0.96) : rgb(isHighlighted ? 0xe0d8f4 : hot ? 0xeee7fc : 0xeceaf5,0.96)
      NSGradient(starting:top,ending:bottom)?.draw(in:shape,angle:-90)
      (dark ? rgb(0xaca4c4,0.55) : rgb(0x9c90bd,0.46)).setStroke()
      shape.lineWidth = 1; shape.stroke()
      if !solid {
        NSGraphicsContext.saveGraphicsState()
        shape.addClip()
        let sheen = NSBezierPath(roundedRect:NSRect(x:4,y:bounds.height-11,width:bounds.width-8,height:8),xRadius:4,yRadius:4)
        NSGradient(starting:NSColor.white.withAlphaComponent(dark ? (hot ? 0.31 : 0.20) : 0.85),ending:NSColor.white.withAlphaComponent(0))?.draw(in:sheen,angle:-90)
        NSGraphicsContext.restoreGraphicsState()
      }
      let inner = NSBezierPath(roundedRect:bounds.insetBy(dx:1.5,dy:1.5),xRadius:14.5,yRadius:14.5)
      NSColor.white.withAlphaComponent(dark ? 0.10 : 0.65).setStroke(); inner.lineWidth = 0.75; inner.stroke()
      let path = NSBezierPath()
      path.lineWidth = 1.25; path.lineCapStyle = .round; path.lineJoinStyle = .round
      // Translation glyph; native coordinate system is bottom-up.
      path.move(to:NSPoint(x:12,y:21));path.line(to:NSPoint(x:21,y:21))
      path.move(to:NSPoint(x:16.5,y:23));path.line(to:NSPoint(x:16.5,y:21))
      path.move(to:NSPoint(x:14,y:21));path.curve(to:NSPoint(x:21,y:13),controlPoint1:NSPoint(x:14,y:17),controlPoint2:NSPoint(x:18,y:14))
      path.move(to:NSPoint(x:19,y:21));path.curve(to:NSPoint(x:12,y:13),controlPoint1:NSPoint(x:19,y:17),controlPoint2:NSPoint(x:15,y:14))
      path.move(to:NSPoint(x:19,y:10));path.line(to:NSPoint(x:23,y:19));path.line(to:NSPoint(x:26,y:10))
      path.move(to:NSPoint(x:20.5,y:13));path.line(to:NSPoint(x:25,y:13))
      let ink = dark ? rgb(0xd8caff) : rgb(0x58429b)
      ink.setStroke();path.stroke()
      let title = NSAttributedString(string:"翻译",attributes:[.font:NSFont.systemFont(ofSize:13,weight:.medium),.foregroundColor:ink])
      title.draw(at:NSPoint(x:34,y:(bounds.height-title.size().height)/2))
    }
  }
}

// The integrated AIH helper uses the same compact V3 tokens as Lingua. AppKit
// still owns window chrome, accessibility, text selection and input.
enum TranslationPalette {
  static func color(_ light: UInt32, _ dark: UInt32) -> NSColor {
    NSColor(name: nil) { appearance in
      let value = appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light
      return NSColor(srgbRed: CGFloat((value >> 16) & 255)/255, green: CGFloat((value >> 8) & 255)/255, blue: CGFloat(value & 255)/255, alpha: 1)
    }
  }
  static let surface = color(0xfcfcff, 0x242431)
  static let ink = color(0x242536, 0xe9e8f2)
  static let muted = color(0x777b8b, 0xa4a1b6)
  static let sub = color(0xf3f2f8, 0x2c2b3a)
  static let line = color(0xe6e5ed, 0x3b394a)
  static let accent = color(0x7152d6, 0xb7a3ff)
  static let tint = color(0xeee9fc, 0x39314f)
  static let hover = color(0xf1eef7, 0x353344)
}
final class TranslationSurface: NSView {
  enum Kind { case surface, source, accent, divider }
  let kind: Kind
  init(kind: Kind = .surface) { self.kind = kind; super.init(frame: .zero); wantsLayer = true }
  required init?(coder: NSCoder) { fatalError("init(coder:) not supported") }
  override var wantsUpdateLayer: Bool { true }
  override func viewDidChangeEffectiveAppearance() { super.viewDidChangeEffectiveAppearance(); needsDisplay = true }
  override func updateLayer() {
    effectiveAppearance.performAsCurrentDrawingAppearance {
      let color: NSColor = kind == .surface ? TranslationPalette.surface : kind == .source ? TranslationPalette.sub : kind == .accent ? TranslationPalette.tint : TranslationPalette.line
      layer?.backgroundColor = color.cgColor
      layer?.cornerRadius = kind == .surface ? 14 : kind == .source ? 8 : kind == .accent ? 7 : 0
      layer?.cornerCurve = .continuous
    }
  }
}
final class TranslationAction: NSButton {
  var primary = false { didSet { needsDisplay = true } }
  private var tracking: NSTrackingArea?
  private var hovered = false
  override func updateTrackingAreas() {
    super.updateTrackingAreas()
    if let tracking { removeTrackingArea(tracking) }
    let area = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited,.activeAlways,.inVisibleRect], owner: self)
    tracking = area; addTrackingArea(area)
  }
  override func mouseEntered(with event: NSEvent) { hovered = true; needsDisplay = true }
  override func mouseExited(with event: NSEvent) { hovered = false; needsDisplay = true }
  override func viewDidChangeEffectiveAppearance() { super.viewDidChangeEffectiveAppearance(); needsDisplay = true }
  override func draw(_ dirtyRect: NSRect) {
    effectiveAppearance.performAsCurrentDrawingAppearance {
      if primary || (hovered && isEnabled) {
        (primary ? TranslationPalette.tint : TranslationPalette.hover).setFill()
        NSBezierPath(roundedRect: bounds.insetBy(dx: 1, dy: 1), xRadius: 7, yRadius: 7).fill()
      }
      if imagePosition == .imageOnly {
        super.draw(dirtyRect)
      } else {
        let attr: [NSAttributedString.Key:Any] = [.font: font ?? NSFont.systemFont(ofSize: 12, weight: .medium), .foregroundColor: isEnabled ? (primary ? TranslationPalette.accent : TranslationPalette.ink) : TranslationPalette.muted]
        let label = NSAttributedString(string: title, attributes: attr)
        let size = label.size()
        label.draw(at: NSPoint(x: (bounds.width-size.width)/2, y: (bounds.height-size.height)/2))
      }
    }
  }
  override var intrinsicContentSize: NSSize {
    if imagePosition == .imageOnly { return NSSize(width: 28, height: 28) }
    let size = super.intrinsicContentSize
    return NSSize(width: max(36,size.width+10),height: max(26,size.height))
  }
}

// The integrated system selection helper and standalone client render exactly
// the same offline V3 files. This class is kept in the existing compilation
// unit for compatibility with already-running desktop builders.
final class TranslationQuickWebView: NSView, WKNavigationDelegate {
  private final class Bridge: NSObject, WKScriptMessageHandlerWithReply {
    weak var owner: TranslationQuickWebView?
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void) {
      guard let owner, message.frameInfo.isMainFrame, message.frameInfo.request.url?.standardizedFileURL == owner.entry.standardizedFileURL,
            let body = message.body as? [String:Any], let command = body["command"] as? String, command.hasPrefix("quick_") || command == "clipboard_write" else {
        replyHandler(nil, "无效浮窗请求"); return
      }
      let result = owner.onInvoke?(command, body["args"] as? [String:Any] ?? [:]) ?? [:] as [String:Any]
      if let error = (result as? [String:Any])?["error"] as? String { replyHandler(nil,error) }
      else { replyHandler(result,nil) }
    }
  }
  let webView: WKWebView
  private let entry: URL
  private let bridge: Bridge
  var onInvoke: ((String,[String:Any]) -> Any)?
  var onFailure: (() -> Void)?
  private var loaded = false
  private var isTornDown = false
  private var refreshPending = false
  private var refreshInFlight = false

  static func make() -> TranslationQuickWebView? {
    let bundled = Bundle.main.resourceURL?.appendingPathComponent("lingua-quick",isDirectory:true)
    let staged = Bundle.main.bundleURL.deletingLastPathComponent().appendingPathComponent("lingua-quick",isDirectory:true)
    let local = Bundle.main.bundleURL.appendingPathComponent("lingua-quick",isDirectory:true)
    for root in [bundled,staged,local].compactMap({$0}) {
      if ["quick.html","quick.js","quick.css","design-tokens.css","typography.css","font-ready.js","fonts/Inter.woff2","fonts/NotoSansSC.woff2"].allSatisfy({FileManager.default.fileExists(atPath:root.appendingPathComponent($0).path)}) {
        return TranslationQuickWebView(root:root)
      }
    }
    return nil
  }

  private init(root: URL) {
    entry = root.appendingPathComponent("quick.html")
    bridge = Bridge()
    let config = SharedLocalWebKit.makeOfflineConfiguration()
    config.userContentController.addScriptMessageHandler(bridge,contentWorld:.page,name:"linguaQuick")
    config.userContentController.addUserScript(WKUserScript(source:"window.LinguaQuickNative={invoke:(command,args={})=>window.webkit.messageHandlers.linguaQuick.postMessage({command,args})};",injectionTime:.atDocumentStart,forMainFrameOnly:true))
    webView = WKWebView(frame:.zero,configuration:config)
    super.init(frame:.zero)
    bridge.owner = self
    webView.navigationDelegate = self
    wantsLayer = true
    layer?.cornerRadius = 14
    layer?.cornerCurve = .continuous
    layer?.masksToBounds = true
    webView.underPageBackgroundColor = .clear
    webView.translatesAutoresizingMaskIntoConstraints = false
    addSubview(webView)
    NSLayoutConstraint.activate([webView.leadingAnchor.constraint(equalTo:leadingAnchor),webView.trailingAnchor.constraint(equalTo:trailingAnchor),webView.topAnchor.constraint(equalTo:topAnchor),webView.bottomAnchor.constraint(equalTo:bottomAnchor)])
    webView.loadFileURL(entry,allowingReadAccessTo:root)
  }
  required init?(coder: NSCoder) { nil }
  deinit { teardown() }

  func teardown() {
    guard !isTornDown else { return }
    isTornDown = true
    onInvoke = nil
    onFailure = nil
    loaded = false
    refreshPending = false
    refreshInFlight = false
    webView.configuration.userContentController.removeScriptMessageHandler(forName: "linguaQuick", contentWorld: .page)
    webView.configuration.userContentController.removeAllUserScripts()
    SharedLocalWebKit.dispose(webView)
  }
  func refresh() {
    refreshPending = true
    guard loaded, !refreshInFlight else { return }
    refreshInFlight = true
    DispatchQueue.main.asyncAfter(deadline: .now() + 0.016) { [weak self] in
      guard let self else { return }
      self.refreshPending = false
      self.webView.evaluateJavaScript("window.LinguaQuick?.refresh()") { [weak self] _,_ in
        guard let self else { return }
        self.refreshInFlight = false
        if self.refreshPending { self.refresh() }
      }
    }
  }
  func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { loaded = true; refresh() }
  func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) { onFailure?() }
  func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) { onFailure?() }
  func webViewWebContentProcessDidTerminate(_ webView: WKWebView) { onFailure?() }
  func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy)->Void) {
    decisionHandler(navigationAction.request.url?.standardizedFileURL == entry.standardizedFileURL ? .allow : .cancel)
  }
}
