import AppKit
import CoreGraphics
import Foundation
import QuartzCore

// MARK: - V15 Native macOS Library Host Window

private final class V15LibraryRootView: NSView {
  override var isFlipped: Bool { true }
  var onLayout: (() -> Void)?

  override func layout() {
    super.layout()
    onLayout?()
  }
}

/// Real AppKit window with genuine macOS system titlebar & traffic lights (§16.5 / §19.2).
/// Routes window-scoped keyboard shortcuts cleanly while respecting active text editors.
private final class V15LibraryHostWindow: NSWindow {
  var onKeyEvent: ((NSEvent) -> Bool)?

  override func sendEvent(_ event: NSEvent) {
    if event.type == .keyDown, let handler = onKeyEvent, handler(event) {
      return
    }
    super.sendEvent(event)
  }
}

// MARK: - V15 5px Draggable Column Splitter (.splitter)

/// 5 DIP vertical splitter between Content and Inspector (`lumen-v15-exact-tokens.md` line 228).
/// Dragging tracks pointer synchronously with ZERO easing lag; releasing restores pane animations (§17.3 / A53).
/// Also keyboard-focusable (`←`/`→` adjust Inspector width in 20pt steps).
private final class V15LibrarySplitterView: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isCollapsedOut }

  private let lineLayer = CALayer()
  private let focusLayer = CALayer()

  private var isDark = false
  private var isHovered = false
  private var isDragging = false
  private var isCollapsedOut = false
  private var dragStartScreenX: CGFloat = 0

  var onDragBegan: (() -> Void)?
  var onDragDeltaX: ((CGFloat) -> Void)?
  var onDragEnded: (() -> Void)?
  var onKeyboardStep: ((CGFloat) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: V15LibTokens.Layout.splitterWidth, height: 400))
    wantsLayer = true
    layer?.masksToBounds = false

    focusLayer.backgroundColor = V15Color.hex("#6c9eff30").cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    layer?.addSublayer(lineLayer)

    setAccessibilityRole(.splitter)
    setAccessibilityElement(true)
    setAccessibilityLabel("调整预览面板宽度")

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyStyle()
  }

  required init?(coder: NSCoder) { nil }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isCollapsedOut, bounds.width > 0.5 else { return nil }
    return super.hitTest(point)
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    focusLayer.frame = bounds
    let lineW: CGFloat = (isHovered || isDragging) ? 2 : 1
    lineLayer.frame = CGRect(x: floor((bounds.width - lineW) * 0.5), y: 0, width: lineW, height: bounds.height)
    CATransaction.commit()
  }

  override func resetCursorRects() {
    super.resetCursorRects()
    if !isCollapsedOut {
      addCursorRect(bounds, cursor: .resizeLeftRight)
    }
  }

  func setCollapsedOut(_ collapsed: Bool) {
    isCollapsedOut = collapsed
    setAccessibilityElement(!collapsed)
    if collapsed {
      isHovered = false
      isDragging = false
    }
    window?.invalidateCursorRects(for: self)
  }

  func setOpacity(_ alpha: CGFloat) {
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    layer?.opacity = Float(max(0, min(1, alpha)))
    CATransaction.commit()
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    applyStyle()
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
    guard !isCollapsedOut else { return }
    isHovered = true
    applyStyle()
    NSCursor.resizeLeftRight.set()
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    if !isDragging {
      applyStyle()
      NSCursor.arrow.set()
    }
  }

  override func mouseDown(with event: NSEvent) {
    guard !isCollapsedOut else { return }
    isDragging = true
    dragStartScreenX = NSEvent.mouseLocation.x
    applyStyle()
    NSCursor.resizeLeftRight.push()
    onDragBegan?()
  }

  override func mouseDragged(with event: NSEvent) {
    guard isDragging else { return }
    let deltaX = NSEvent.mouseLocation.x - dragStartScreenX
    onDragDeltaX?(deltaX)
  }

  override func mouseUp(with event: NSEvent) {
    guard isDragging else { return }
    isDragging = false
    NSCursor.pop()
    applyStyle()
    onDragEnded?()
  }

  override func keyDown(with event: NSEvent) {
    if !isCollapsedOut {
      if event.keyCode == 123 { // Left arrow -> widen inspector
        onKeyboardStep?(20)
        return
      }
      if event.keyCode == 124 { // Right arrow -> narrow inspector
        onKeyboardStep?(-20)
        return
      }
    }
    super.keyDown(with: event)
  }

  private func applyStyle() {
    let p = V15LibTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    lineLayer.backgroundColor = (isHovered || isDragging) ? p.accent.cgColor : p.line.cgColor
    CATransaction.commit()
    needsLayout = true
  }
}

// MARK: - V15 New Text Modal Sheet (⌘N)

private final class V15NewTextSheetPanel: NSPanel {
  override var canBecomeKey: Bool { true }
}

private final class V15NewTextSheetController: NSObject {
  private let panel: V15NewTextSheetPanel
  private let textView = NSTextView()
  private var onCommit: ((String) -> Void)?
  private weak var hostWindow: NSWindow?

  init(isDark: Bool, onCommit: @escaping (String) -> Void) {
    self.onCommit = onCommit
    panel = V15NewTextSheetPanel(
      contentRect: NSRect(x: 0, y: 0, width: 460, height: 280),
      styleMask: [.titled, .closable],
      backing: .buffered,
      defer: true
    )
    super.init()
    panel.title = "新建剪贴板文本"
    panel.appearance = NSAppearance(named: isDark ? .darkAqua : .aqua)
    let p = V15LibTokens.palette(isDark: isDark)

    let root = V15FlippedContainerView(frame: NSRect(x: 0, y: 0, width: 460, height: 280))
    root.wantsLayer = true
    root.layer?.backgroundColor = p.bg.cgColor
    panel.contentView = root

    let hint = NSTextField(labelWithString: "输入文本、代码片段、链接或色值（不会覆盖现有记录）")
    hint.font = .systemFont(ofSize: 11.5)
    hint.textColor = p.muted
    hint.frame = NSRect(x: 20, y: 16, width: 420, height: 16)
    root.addSubview(hint)

    let scroll = NSScrollView(frame: NSRect(x: 20, y: 40, width: 420, height: 184))
    scroll.hasVerticalScroller = true
    scroll.autohidesScrollers = true
    scroll.borderType = .noBorder
    scroll.wantsLayer = true
    scroll.layer?.cornerRadius = 9
    scroll.layer?.borderWidth = 1
    scroll.layer?.borderColor = p.line.cgColor

    textView.frame = NSRect(x: 0, y: 0, width: 420, height: 184)
    textView.isRichText = false
    textView.isAutomaticQuoteSubstitutionEnabled = false
    textView.isAutomaticDashSubstitutionEnabled = false
    textView.isAutomaticTextReplacementEnabled = false
    textView.backgroundColor = p.panel
    textView.textColor = p.ink
    textView.insertionPointColor = p.accent
    textView.font = .systemFont(ofSize: 13)
    textView.textContainerInset = NSSize(width: 10, height: 10)
    textView.isVerticallyResizable = true
    textView.isHorizontallyResizable = false
    textView.autoresizingMask = [.width]
    scroll.documentView = textView
    root.addSubview(scroll)

    let cancelBtn = NSButton(title: "取消", target: self, action: #selector(handleCancel))
    cancelBtn.bezelStyle = .rounded
    cancelBtn.keyEquivalent = "\u{1b}"
    cancelBtn.frame = NSRect(x: 280, y: 236, width: 72, height: 28)
    root.addSubview(cancelBtn)

    let saveBtn = NSButton(title: "创建", target: self, action: #selector(handleCreate))
    saveBtn.bezelStyle = .rounded
    saveBtn.keyEquivalent = "\r"
    saveBtn.keyEquivalentModifierMask = [.command]
    saveBtn.frame = NSRect(x: 360, y: 236, width: 80, height: 28)
    root.addSubview(saveBtn)
  }

  func present(over parent: NSWindow) {
    hostWindow = parent
    parent.beginSheet(panel) { _ in }
    panel.makeFirstResponder(textView)
  }

  @objc private func handleCancel() {
    dismiss()
  }

  @objc private func handleCreate() {
    let text = textView.string
    guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
      NSSound.beep()
      return
    }
    let commit = onCommit
    dismiss()
    commit?(text)
  }

  private func dismiss() {
    if let host = hostWindow {
      host.endSheet(panel)
    } else {
      panel.orderOut(nil)
    }
    onCommit = nil
  }
}

// MARK: - V15 Interruptible Continuous Pane Width Animator (§17.3)

/// Monotonic-clock (`CACurrentMediaTime`) frame-driven pane transition state supporting
/// mid-flight interruption & reversal from the exact live rendered width over
/// `380ms cubic-bezier(.28, .58, .26, 1)`.
private struct V15PaneTrackAnimation {
  var isRunning = false
  var startTime: CFTimeInterval = 0
  var duration: CFTimeInterval = V15LibTokens.Layout.paneCollapseDuration
  var fromWidth: CGFloat = 0
  var toWidth: CGFloat = 0
  var fromProgress: CGFloat = 1
  var toProgress: CGFloat = 1
  var targetExpanded: Bool = true
}

// MARK: - V15 Custom macOS Titlebar (.native-title under data-platform=mac)

/// Non-interactive titlebar text field (`pointer-events: none`) so dragging or double-clicking
/// over `"Lumen"` passes straight through to `V15LibraryTitlebarView`.
private final class V15TitlebarPassthroughLabel: NSTextField {
  override func hitTest(_ point: NSPoint) -> NSView? { nil }
}

/// Single macOS traffic light control (`12×12` circle, `1px` `#00000018` border, `9×9` vector glyph
/// hidden by default and revealed when the traffic light group is hovered or focused).
/// Source: `docs/design/v15/paste-lumen-v15.html` L129, L307, L573.
private final class V15MacTrafficLightButton: NSView {
  enum Kind {
    case close
    case minimize
    case zoom

    var activeColor: NSColor {
      switch self {
      case .close: return V15LibTokens.Titlebar.lightCloseColor
      case .minimize: return V15LibTokens.Titlebar.lightMinColor
      case .zoom: return V15LibTokens.Titlebar.lightMaxColor
      }
    }

    var accessibilityLabelText: String {
      switch self {
      case .close: return "关闭"
      case .minimize: return "最小化"
      case .zoom: return "缩放"
      }
    }

    var accessibilitySubroleValue: NSAccessibility.Subrole {
      switch self {
      case .close: return .closeButton
      case .minimize: return .minimizeButton
      case .zoom: return .zoomButton
      }
    }
  }

  override var isFlipped: Bool { true }
  override var mouseDownCanMoveWindow: Bool { false }
  override var acceptsFirstResponder: Bool { true }

  let kind: Kind
  private let circleLayer = CALayer()
  private let glyphLayer = CAShapeLayer()
  private let focusLayer = CALayer()

  private var isDark = false
  private var isWindowKey = true
  private var isGlyphVisible = false
  private var isPressed = false

  var onAction: (() -> Void)?
  var onFocusChanged: ((Bool) -> Void)?

  static let hitSize: CGFloat = 16
  static let hitInset: CGFloat = 2 // (16 - 12) / 2 -> renders exact 12×12 circle

  init(kind: Kind) {
    self.kind = kind
    super.init(frame: NSRect(x: 0, y: 0, width: Self.hitSize, height: Self.hitSize))
    wantsLayer = true
    layer?.masksToBounds = false

    let d = V15LibTokens.Titlebar.lightDiameter
    let inset = Self.hitInset

    focusLayer.frame = CGRect(x: inset - 2, y: inset - 2, width: d + 4, height: d + 4)
    focusLayer.cornerRadius = (d + 4) * 0.5
    focusLayer.borderWidth = 1.5
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    circleLayer.frame = CGRect(x: inset, y: inset, width: d, height: d)
    circleLayer.cornerRadius = d * 0.5
    circleLayer.borderWidth = 1
    circleLayer.borderColor = V15LibTokens.Titlebar.lightBorderColor.cgColor
    circleLayer.backgroundColor = kind.activeColor.cgColor
    layer?.addSublayer(circleLayer)

    let glyphS = V15LibTokens.Titlebar.lightGlyphSize
    let glyphOrigin = (d - glyphS) * 0.5
    let scale = glyphS / 24.0
    glyphLayer.frame = CGRect(x: glyphOrigin, y: glyphOrigin, width: glyphS, height: glyphS)
    glyphLayer.path = Self.makeGlyphPath(for: kind, scale: scale)
    glyphLayer.strokeColor = V15LibTokens.Titlebar.lightGlyphColor.cgColor
    glyphLayer.fillColor = NSColor.clear.cgColor
    glyphLayer.lineWidth = V15LibTokens.Titlebar.lightGlyphStrokeWidth * scale
    glyphLayer.lineCap = .round
    glyphLayer.lineJoin = .round
    glyphLayer.opacity = 0
    let backingScale = NSScreen.main?.backingScaleFactor ?? 2.0
    focusLayer.contentsScale = backingScale
    circleLayer.contentsScale = backingScale
    glyphLayer.contentsScale = backingScale
    circleLayer.addSublayer(glyphLayer)

    setAccessibilityRole(.button)
    setAccessibilitySubrole(kind.accessibilitySubroleValue)
    setAccessibilityElement(true)
    setAccessibilityLabel(kind.accessibilityLabelText)
  }

  required init?(coder: NSCoder) { nil }

  override func viewDidChangeBackingProperties() {
    super.viewDidChangeBackingProperties()
    let backingScale = window?.backingScaleFactor ?? NSScreen.main?.backingScaleFactor ?? 2.0
    focusLayer.contentsScale = backingScale
    circleLayer.contentsScale = backingScale
    glyphLayer.contentsScale = backingScale
  }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func hitTest(_ point: NSPoint) -> NSView? {
    frame.contains(point) ? self : nil
  }

  override func becomeFirstResponder() -> Bool {
    let ok = super.becomeFirstResponder()
    if ok {
      focusLayer.opacity = 1
      onFocusChanged?(true)
    }
    return ok
  }

  override func resignFirstResponder() -> Bool {
    let ok = super.resignFirstResponder()
    focusLayer.opacity = 0
    onFocusChanged?(false)
    return ok
  }

  override func keyDown(with event: NSEvent) {
    if event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76 {
      onAction?()
      return
    }
    super.keyDown(with: event)
  }

  override func mouseDown(with event: NSEvent) {
    V15LibraryTooltipController.shared.hideImmediate()
    isPressed = true
    applyVisualState(animated: true)
  }

  override func mouseDragged(with event: NSEvent) {}

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyVisualState(animated: true)
    guard wasPressed else { return }
    let local = convert(event.locationInWindow, from: nil)
    if bounds.insetBy(dx: -3, dy: -3).contains(local) {
      onAction?()
    }
  }

  override func accessibilityPerformPress() -> Bool {
    onAction?()
    return true
  }

  func updateAppearance(isDark: Bool, isWindowKey: Bool, showGlyph: Bool, animated: Bool) {
    self.isDark = isDark
    self.isWindowKey = isWindowKey
    self.isGlyphVisible = showGlyph
    applyVisualState(animated: animated)
  }

  func resetPressedState() {
    guard isPressed else { return }
    isPressed = false
    applyVisualState(animated: false)
  }

  private func applyVisualState(animated: Bool) {
    let showColor = isWindowKey || isGlyphVisible || isPressed
    let baseFill: NSColor = showColor
      ? kind.activeColor
      : (isDark ? V15LibTokens.Titlebar.lightInactiveDarkColor : V15LibTokens.Titlebar.lightInactiveLightColor)
    let fill = isPressed ? V15Color.mix(baseFill, with: .black, ratio: 0.14) : baseFill

    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(V15LibTokens.Titlebar.lightGlyphFadeDuration)
    circleLayer.backgroundColor = fill.cgColor
    glyphLayer.opacity = isGlyphVisible ? 1.0 : 0.0
    let scale: CGFloat = isPressed ? V15LibTokens.Titlebar.lightPressScale : 1.0
    circleLayer.transform = abs(scale - 1.0) > 0.001
      ? CATransform3DMakeScale(scale, scale, 1)
      : CATransform3DIdentity
    CATransaction.commit()
  }

  private static func makeGlyphPath(for kind: Kind, scale s: CGFloat) -> CGPath {
    let path = CGMutablePath()
    switch kind {
    case .close:
      // `paste-lumen-v15.html` L573 `paths.close`: M7 7 L17 17 M17 7 L7 17
      path.move(to: CGPoint(x: 7 * s, y: 7 * s))
      path.addLine(to: CGPoint(x: 17 * s, y: 17 * s))
      path.move(to: CGPoint(x: 17 * s, y: 7 * s))
      path.addLine(to: CGPoint(x: 7 * s, y: 17 * s))
    case .minimize:
      // `paste-lumen-v15.html` L307 `paths.min`: M5 12 H19
      path.move(to: CGPoint(x: 5 * s, y: 12 * s))
      path.addLine(to: CGPoint(x: 19 * s, y: 12 * s))
    case .zoom:
      // `paste-lumen-v15.html` L307 `paths.max`: <rect x="5" y="5" width="14" height="14" rx="2"/>
      path.addRoundedRect(
        in: CGRect(x: 5 * s, y: 5 * s, width: 14 * s, height: 14 * s),
        cornerWidth: 2 * s,
        cornerHeight: 2 * s
      )
    }
    return path
  }
}

/// Whole traffic-lights hover group (`body[data-platform=mac] .window-actions`).
/// Hovering or focusing any button reveals all 3 `9px` glyphs together (`opacity 0 → 1`, `160ms`).
private final class V15MacTrafficLightsView: NSView {
  override var isFlipped: Bool { true }
  override var mouseDownCanMoveWindow: Bool { false }

  private let closeButton = V15MacTrafficLightButton(kind: .close)
  private let minButton = V15MacTrafficLightButton(kind: .minimize)
  private let maxButton = V15MacTrafficLightButton(kind: .zoom)

  private var isDark = false
  private var isWindowKey = true
  private var isGroupHovered = false
  private var focusedCount = 0

  var onClose: (() -> Void)?
  var onMinimize: (() -> Void)?
  var onZoom: (() -> Void)?

  static var visualWidth: CGFloat {
    V15LibTokens.Titlebar.lightDiameter * 3 + V15LibTokens.Titlebar.lightGap * 2
  }

  static var containerSize: NSSize {
    NSSize(
      width: visualWidth + V15MacTrafficLightButton.hitInset * 2,
      height: V15LibTokens.Titlebar.lightDiameter + V15MacTrafficLightButton.hitInset * 2
    )
  }

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(origin: .zero, size: Self.containerSize))
    wantsLayer = true
    layer?.masksToBounds = false

    let step = V15LibTokens.Titlebar.lightDiameter + V15LibTokens.Titlebar.lightGap
    let hitS = V15MacTrafficLightButton.hitSize
    closeButton.frame = NSRect(x: 0, y: 0, width: hitS, height: hitS)
    minButton.frame = NSRect(x: step, y: 0, width: hitS, height: hitS)
    maxButton.frame = NSRect(x: step * 2, y: 0, width: hitS, height: hitS)

    closeButton.onAction = { [weak self] in self?.onClose?() }
    minButton.onAction = { [weak self] in self?.onMinimize?() }
    maxButton.onAction = { [weak self] in self?.onZoom?() }

    let focusHandler: (Bool) -> Void = { [weak self] focused in
      guard let self else { return }
      self.focusedCount = max(0, self.focusedCount + (focused ? 1 : -1))
      self.updateButtons(animated: true)
    }
    closeButton.onFocusChanged = focusHandler
    minButton.onFocusChanged = focusHandler
    maxButton.onFocusChanged = focusHandler

    addSubview(closeButton)
    addSubview(minButton)
    addSubview(maxButton)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    updateButtons(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func mouseEntered(with event: NSEvent) {
    isGroupHovered = true
    updateButtons(animated: true)
  }

  override func mouseExited(with event: NSEvent) {
    isGroupHovered = false
    updateButtons(animated: true)
  }

  override func mouseDown(with event: NSEvent) {
    // Absorb clicks in the 8px gap between traffic lights so aiming for a dot never drags the window.
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    updateButtons(animated: false)
  }

  func setWindowKeyState(_ isKey: Bool) {
    guard isWindowKey != isKey else { return }
    isWindowKey = isKey
    updateButtons(animated: false)
  }

  func resetInteractionState() {
    isGroupHovered = false
    focusedCount = 0
    closeButton.resetPressedState()
    minButton.resetPressedState()
    maxButton.resetPressedState()
    updateButtons(animated: false)
  }

  private func updateButtons(animated: Bool) {
    let showGlyph = isGroupHovered || focusedCount > 0
    closeButton.updateAppearance(isDark: isDark, isWindowKey: isWindowKey, showGlyph: showGlyph, animated: animated)
    minButton.updateAppearance(isDark: isDark, isWindowKey: isWindowKey, showGlyph: showGlyph, animated: animated)
    maxButton.updateAppearance(isDark: isDark, isWindowKey: isWindowKey, showGlyph: showGlyph, animated: animated)
  }
}

/// Custom 48px macOS Library titlebar:
/// - Visual order: traffic lights (`order: -3`, leftmost) → `"Lumen"` wordmark (no `.mark` square) → sidebar toggle (`28×28`, radius `9`)
/// - Center & right side: strictly empty (no visible centered title text, zero right-side buttons)
/// - Native drag via `window.performDrag(with:)` and macOS double-click zoom (`AppleActionOnDoubleClick`).
private final class V15LibraryTitlebarView: NSView {
  override var isFlipped: Bool { true }
  override var mouseDownCanMoveWindow: Bool { false }

  private let gradientLayer = CAGradientLayer()
  private let bottomBorderLayer = CALayer()
  private let trafficLightsView = V15MacTrafficLightsView()
  private let wordmarkLabel = V15TitlebarPassthroughLabel(labelWithString: "")

  let sidebarToggleButton = V15LibraryIconButton(
    glyph: .sidebarToggle,
    glyphSize: V15LibTokens.Titlebar.sidebarGlyphSize,
    size: NSSize(width: V15LibTokens.Titlebar.sidebarButtonSize, height: V15LibTokens.Titlebar.sidebarButtonSize),
    cornerRadius: V15LibTokens.Titlebar.sidebarButtonRadius,
    tooltip: "切换侧边栏 (⌘⌥S)"
  )

  private var isDark = false

  var onCloseWindow: (() -> Void)? {
    get { trafficLightsView.onClose }
    set { trafficLightsView.onClose = newValue }
  }
  var onMinimizeWindow: (() -> Void)? {
    get { trafficLightsView.onMinimize }
    set { trafficLightsView.onMinimize = newValue }
  }
  var onZoomWindow: (() -> Void)? {
    get { trafficLightsView.onZoom }
    set { trafficLightsView.onZoom = newValue }
  }

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: 960, height: V15LibTokens.Titlebar.height))
    wantsLayer = true
    layer?.masksToBounds = false

    // Exact CSS `linear-gradient(90deg, start, var(--a-bg))` (left → right)
    gradientLayer.startPoint = CGPoint(x: 0, y: 0.5)
    gradientLayer.endPoint = CGPoint(x: 1, y: 0.5)
    layer?.addSublayer(gradientLayer)

    layer?.addSublayer(bottomBorderLayer)

    // macOS titlebar keeps only: traffic lights (leftmost) → "Lumen" wordmark → sidebar toggle
    wordmarkLabel.isBordered = false
    wordmarkLabel.drawsBackground = false
    wordmarkLabel.isEditable = false
    wordmarkLabel.isSelectable = false
    wordmarkLabel.maximumNumberOfLines = 1
    wordmarkLabel.lineBreakMode = .byClipping
    addSubview(wordmarkLabel)

    addSubview(sidebarToggleButton)
    addSubview(trafficLightsView)

    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    gradientLayer.frame = bounds
    bottomBorderLayer.frame = CGRect(x: 0, y: bounds.height - 1, width: bounds.width, height: 1)
    CATransaction.commit()

    let padH = V15LibTokens.Titlebar.paddingH
    let gap = V15LibTokens.Titlebar.gap
    let hitInset = V15MacTrafficLightButton.hitInset
    let lightD = V15LibTokens.Titlebar.lightDiameter
    let lightsSize = V15MacTrafficLightsView.containerSize

    // 1. Traffic lights (`order: -3`): visual circles start at `x = 15`, vertically centered (`y = 18`)
    trafficLightsView.frame = NSRect(
      x: padH - hitInset,
      y: floor((bounds.height - lightD) * 0.5) - hitInset,
      width: lightsSize.width,
      height: lightsSize.height
    )

    // 2. Wordmark ("Lumen", no `.mark` logo square on mac): right of traffic lights by `margin-right(5) + gap(13)`
    wordmarkLabel.sizeToFit()
    let wordmarkX = padH + V15MacTrafficLightsView.visualWidth + V15LibTokens.Titlebar.lightGroupMarginRight + gap
    let wordmarkW = ceil(wordmarkLabel.frame.width)
    let wordmarkH = ceil(wordmarkLabel.frame.height)
    wordmarkLabel.frame = NSRect(
      x: wordmarkX,
      y: floor((bounds.height - wordmarkH) * 0.5),
      width: wordmarkW,
      height: wordmarkH
    )

    // 3. Sidebar toggle button (`28×28`, radius `9`) immediately right of wordmark (`gap: 13`)
    let btnS = V15LibTokens.Titlebar.sidebarButtonSize
    let sideBtnX = wordmarkX + wordmarkW + gap
    sidebarToggleButton.frame = NSRect(
      x: sideBtnX,
      y: floor((bounds.height - btnS) * 0.5),
      width: btnS,
      height: btnS
    )
  }

  override func mouseDown(with event: NSEvent) {
    V15LibraryTooltipController.shared.hideImmediate()
    guard let win = window else { return }
    if event.clickCount == 2 {
      let pref = UserDefaults.standard.string(forKey: "AppleActionOnDoubleClick") ?? "Maximize"
      switch pref {
      case "Minimize":
        win.miniaturize(nil)
      case "None":
        break
      default:
        win.zoom(nil)
      }
      return
    }
    win.performDrag(with: event)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    let gradStart = isDark ? V15LibTokens.Titlebar.darkGradStart : V15LibTokens.Titlebar.lightGradStart

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    gradientLayer.colors = [gradStart.cgColor, p.bg.cgColor]
    bottomBorderLayer.backgroundColor = p.line.cgColor
    CATransaction.commit()

    wordmarkLabel.attributedStringValue = NSAttributedString(
      string: V15LibTokens.Titlebar.wordmarkText,
      attributes: [
        .font: NSFont.systemFont(
          ofSize: V15LibTokens.Titlebar.wordmarkFontSize,
          weight: V15LibTokens.Titlebar.wordmarkFontWeight
        ),
        .foregroundColor: p.ink,
        .kern: V15LibTokens.Titlebar.wordmarkKern
      ]
    )

    trafficLightsView.applyTheme(isDark: isDark)
    sidebarToggleButton.applyTheme(isDark: isDark)
    needsLayout = true
  }

  func setWindowKeyState(_ isKey: Bool) {
    trafficLightsView.setWindowKeyState(isKey)
  }

  func resetInteractionState() {
    trafficLightsView.resetInteractionState()
  }
}

// MARK: - V15 Native Library Window Controller (Strict V15 Phase B Rewrite)

/// Strict Paste Lumen V15 macOS Native Library (App Management Window).
/// Zero reuse of V7 view implementations (`ClipboardWorkspaceWindow`, `LumenWorkspaceViews`, `LumenTheme`).
/// Reuses only the data & capability layer (`LumenClipboardStore`, `LumenClipboardAPI`, `LumenModels`,
/// `LumenContentIdentity`, `LumenFormatters`, `LumenClassifier`, and `V15QuickLookWindow`).
final class V15LibraryWindow: NSObject, NSWindowDelegate {
  let window: NSWindow
  var onOpenOrbit: (() -> Void)?
  var onQuickOrbitPositionChanged: ((String) -> Void)?
  var onOrbitHotkeyChanged: ((String) -> Void)?
  var onWindowDidClose: (() -> Void)?
  private var lastReportedOrbitPosition: String?

  private let hostWindow: V15LibraryHostWindow
  private let rootView = V15LibraryRootView()
  private let titlebarView = V15LibraryTitlebarView()
  private let sidebarView = V15LibrarySidebarView()
  private let appTopView = V15LibraryAppTopView()
  private let historyView = V15LibraryHistoryContainerView()
  private let settingsView = V15LibrarySettingsView()
  private let splitterView = V15LibrarySplitterView()
  private let inspectorView = V15LibraryInspectorView()
  private let toastView = V15ToastBannerView()

  private var sidebarToggleButton: V15LibraryIconButton { titlebarView.sidebarToggleButton }
  private var didInstallViewMenu = false
  private var viewMenuOrbitItem: NSMenuItem?
  private var viewMenuSidebarItem: NSMenuItem?
  private var viewMenuInspectorItem: NSMenuItem?

  private let store = LumenClipboardStore.shared
  private var storeObserverID: UUID?
  private var prefsObserver: NSObjectProtocol?
  private var iconResolveObserver: NSObjectProtocol?
  private var iconRefreshWork: DispatchWorkItem?
  private var activeSheet: V15NewTextSheetController?

  // Navigation, filter, sort, selection state
  private var activeSection: V15LibraryNavSection = .all
  private var lastLibrarySection: V15LibraryNavSection = .all
  private var searchQuery: String = ""
  private var sortMode: V15LibrarySortMode = V15LibraryPrefs.sortMode
  private var viewMode: V15LibraryViewMode = V15LibraryPrefs.viewMode
  private var visibleItems: [LumenClipboardItem] = []
  private var isRestoringIdleContent = false
  private var pendingScrollItemID: String?
  private var selectedIDs: Set<String> = []
  private var primarySelectedID: String?
  private var selectionAnchorID: String?

  // 3-pane geometry & continuous interruptible collapse state (§17.3)
  private var isSidebarExpanded = true
  private var isInspectorExpanded = true
  private var sidebarWidthCurrent: CGFloat = V15LibTokens.Layout.sidebarWidth
  private var sidebarProgressCurrent: CGFloat = 1.0
  private var inspectorWidthCurrent: CGFloat = 440
  private var inspectorProgressCurrent: CGFloat = 1.0
  private var preferredInspectorWidth: CGFloat? = V15LibraryPrefs.savedInspectorWidth
  private var isDraggingSplitter = false
  private var dragStartInspectorWidth: CGFloat = 440

  private var sidebarAnim = V15PaneTrackAnimation()
  private var inspectorAnim = V15PaneTrackAnimation()
  private var paneTimer: Timer?

  private var isEnabled = true
  private var isDark: Bool { V15Motion.isDarkTheme }

  override init() {
    // Full-size content view lets our exact 48px `.native-title` span the full top chrome
    // while keeping native macOS window framing, drag, double-click zoom, and resizing.
    hostWindow = V15LibraryHostWindow(
      contentRect: NSRect(
        x: 0,
        y: 0,
        width: V15LibTokens.Layout.defaultWindowWidth,
        height: V15LibTokens.Layout.defaultWindowHeight
      ),
      styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
      backing: .buffered,
      defer: true
    )
    window = hostWindow
    super.init()

    hostWindow.title = V15LibTokens.Titlebar.windowTitle
    hostWindow.titleVisibility = .hidden
    hostWindow.titlebarAppearsTransparent = true
    hostWindow.titlebarSeparatorStyle = .none
    hostWindow.toolbar = nil
    hostWindow.isMovableByWindowBackground = false
    hostWindow.isReleasedWhenClosed = false
    hostWindow.minSize = NSSize(
      width: V15LibTokens.Layout.minWindowWidth,
      height: V15LibTokens.Layout.minWindowHeight
    )
    hostWindow.delegate = self
    hostWindow.onKeyEvent = { [weak self] event in
      self?.handleKeyEvent(event) ?? false
    }
    hideSystemWindowButtons()
    hostWindow.center()

    rootView.wantsLayer = true
    rootView.layer?.masksToBounds = true
    rootView.onLayout = { [weak self] in
      self?.layoutPanes()
    }
    hostWindow.contentView = rootView

    rootView.addSubview(titlebarView)
    rootView.addSubview(sidebarView)
    rootView.addSubview(appTopView)
    rootView.addSubview(historyView)
    rootView.addSubview(settingsView)
    rootView.addSubview(splitterView)
    rootView.addSubview(inspectorView)
    rootView.addSubview(toastView)

    settingsView.isHidden = true
    toastView.translatesAutoresizingMaskIntoConstraints = false
    NSLayoutConstraint.activate([
      toastView.centerXAnchor.constraint(equalTo: rootView.centerXAnchor),
      toastView.topAnchor.constraint(equalTo: rootView.topAnchor, constant: V15LibTokens.Titlebar.height + 14)
    ])

    let initialBodyW = max(600, hostWindow.contentRect(forFrameRect: hostWindow.frame).width - sidebarWidthCurrent)
    inspectorWidthCurrent = V15LibTokens.Layout.clampedInspectorWidth(
      preferred: preferredInspectorWidth,
      availableBodyWidth: initialBodyW
    )
    inspectorView.setLockedLayoutWidth(inspectorWidthCurrent)

    sidebarToggleButton.setExpandedState(true)

    bindCallbacks()
    bindObservers()

    historyView.sectionHead.setViewMode(viewMode)
    historyView.sectionHead.setSortMode(sortMode)
    appTopView.setSection(activeSection)
    applyTheme()
    layoutPanes()
    rebuildDataAndUI(animateGalleryFLIP: false)
  }

  deinit {
    store.deactivateSurface("library")
    stopPaneTimer()
    iconRefreshWork?.cancel()
    if let id = storeObserverID {
      store.removeObserver(id)
    }
    if let obs = prefsObserver {
      NotificationCenter.default.removeObserver(obs)
    }
    if let obs = iconResolveObserver {
      NotificationCenter.default.removeObserver(obs)
    }
  }

  // MARK: Public Entry Points (main.swift & helper contract)

  var isAvailable: Bool {
    guard isEnabled else { return false }
    if !store.isConfigured {
      store.ensureConfiguredFromLocalConfig()
    }
    return store.isConfigured
  }

  var isKeyWindow: Bool { hostWindow.isVisible && hostWindow.isKeyWindow }

  func configure(origin: String, managementKey: String, enabled: Bool) {
    isEnabled = enabled
    if !enabled || LumenInstance.shared.isLocal(LumenOpenIntent(kind: .prepare)) {
      LumenScreenshot.shared.configure(enabled: enabled)
    }
    if !origin.isEmpty || !managementKey.isEmpty {
      store.configure(origin: origin, managementKey: managementKey, deferNetwork: !hostWindow.isVisible)
    } else if enabled {
      store.ensureConfiguredFromLocalConfig()
    }
  }

  func show() {
    show(selectingItemID: nil)
  }

  func show(selectingItemID targetID: String?) {
    guard isEnabled || LumenInstance.shared.isOpeningExplicitly, LumenInstance.shared.isLocal(LumenOpenIntent(kind: .workspace, selection: targetID)) else { return }
    store.ensureConfiguredFromLocalConfig()
    store.activateSurface("library")
    store.refreshItems()
    store.refreshSettings()
    store.refreshStatus()

    if let targetID, !targetID.isEmpty {
      if isRestoringIdleContent { pendingScrollItemID = targetID }
      if activeSection == .settings {
        selectSection(lastLibrarySection)
      }
      selectSingleItem(id: targetID, scrollVisible: true)
    }

    installViewMenuIfNeeded()
    hideSystemWindowButtons()
    applyTheme()
    layoutPanes()
    rebuildDataAndUI(animateGalleryFLIP: false)
    hostWindow.makeKeyAndOrderFront(nil)
    titlebarView.setWindowKeyState(true)
    NSApp.activate(ignoringOtherApps: true)
  }

  /// Keeps AppKit's default 28px-zone traffic lights hidden so our 48px `.native-title` traffic light
  /// group sits at exact `x = 15, y = 18` without duplicate dots while keeping `⌘W` / `⌘M` enabled.
  private func hideSystemWindowButtons() {
    for type: NSWindow.ButtonType in [.closeButton, .miniaturizeButton, .zoomButton] {
      if let button = hostWindow.standardWindowButton(type) {
        button.isEnabled = true
        button.isHidden = true
        button.alphaValue = 0
      }
    }
  }

  private func installViewMenuIfNeeded() {
    guard !didInstallViewMenu, let mainMenu = NSApp.mainMenu else { return }
    didInstallViewMenu = true
    let viewItem = NSMenuItem()
    let viewMenu = NSMenu(title: "视图")
    viewMenu.autoenablesItems = false

    let orbitItem = NSMenuItem(title: "打开 Orbit 轨道", action: #selector(handleMenuOpenOrbit), keyEquivalent: "v")
    orbitItem.target = self
    viewMenuOrbitItem = orbitItem
    syncOrbitMenuShortcut()
    viewMenu.addItem(orbitItem)

    let themeItem = NSMenuItem(title: "切换浅色/深色主题", action: #selector(handleMenuToggleTheme), keyEquivalent: "D")
    themeItem.keyEquivalentModifierMask = [.command, .shift]
    themeItem.target = self
    viewMenu.addItem(themeItem)

    viewMenu.addItem(.separator())

    let sideItem = NSMenuItem(title: "切换侧边栏", action: #selector(handleMenuToggleSidebar), keyEquivalent: "s")
    sideItem.keyEquivalentModifierMask = [.command, .option]
    sideItem.target = self
    viewMenuSidebarItem = sideItem
    viewMenu.addItem(sideItem)

    let inspItem = NSMenuItem(title: "切换预览面板", action: #selector(handleMenuToggleInspector), keyEquivalent: "i")
    inspItem.keyEquivalentModifierMask = [.command, .option]
    inspItem.target = self
    viewMenuInspectorItem = inspItem
    viewMenu.addItem(inspItem)

    viewMenu.addItem(.separator())

    let settingsItem = NSMenuItem(title: "偏好设置…", action: #selector(handleMenuOpenSettings), keyEquivalent: ",")
    settingsItem.keyEquivalentModifierMask = [.command]
    settingsItem.target = self
    viewMenu.addItem(settingsItem)

    viewItem.submenu = viewMenu
    mainMenu.addItem(viewItem)
    syncViewMenuStates()
  }

  private func syncViewMenuStates() {
    viewMenuSidebarItem?.state = isSidebarExpanded ? .on : .off
    let canUseInspector = (activeSection != .settings)
    viewMenuInspectorItem?.isEnabled = canUseInspector
    viewMenuInspectorItem?.state = (canUseInspector && isInspectorExpanded) ? .on : .off
  }

  private func syncOrbitMenuShortcut() {
    guard let item = viewMenuOrbitItem else { return }
    let parsed = V15LibraryPrefs.parseOrbitHotkey()
    item.keyEquivalent = parsed.keyEquivalent
    item.keyEquivalentModifierMask = parsed.modifiers
  }

  @objc private func handleMenuOpenOrbit() {
    V15LibraryTooltipController.shared.hide()
    onOpenOrbit?()
  }

  @objc private func handleMenuToggleTheme() { toggleTheme() }
  @objc private func handleMenuToggleSidebar() { toggleSidebar() }
  @objc private func handleMenuToggleInspector() { toggleInspector() }
  @objc private func handleMenuOpenSettings() { selectSection(.settings) }

  // MARK: Callbacks & Reactive Store Wiring

  private func bindCallbacks() {
    sidebarView.onSelectSection = { [weak self] section in
      self?.selectSection(section)
    }

    sidebarToggleButton.onAction = { [weak self] in
      self?.toggleSidebar()
    }
    titlebarView.onCloseWindow = { [weak self] in
      guard let self else { return }
      if self.hostWindow.delegate?.windowShouldClose?(self.hostWindow) ?? true {
        self.hostWindow.close()
      }
    }
    titlebarView.onMinimizeWindow = { [weak self] in
      self?.hostWindow.miniaturize(nil)
    }
    titlebarView.onZoomWindow = { [weak self] in
      self?.hostWindow.zoom(nil)
    }

    appTopView.onSearchChanged = { [weak self] query in
      guard let self else { return }
      self.searchQuery = query
      self.rebuildDataAndUI(animateGalleryFLIP: true)
    }
    appTopView.onNewText = { [weak self] in
      self?.openNewTextSheet()
    }

    historyView.sectionHead.onSortChanged = { [weak self] mode in
      guard let self else { return }
      self.sortMode = mode
      V15LibraryPrefs.sortMode = mode
      self.rebuildDataAndUI(animateGalleryFLIP: true)
    }
    historyView.sectionHead.onViewModeChanged = { [weak self] mode in
      self?.switchViewMode(mode)
    }

    historyView.batchBar.onPreview = { [weak self] in self?.previewSelectedItems() }
    historyView.batchBar.onTogglePin = { [weak self] in self?.togglePinSelectedItems() }
    historyView.batchBar.onBatchCopy = { [weak self] in self?.batchCopySelectedItems() }
    historyView.batchBar.onDelete = { [weak self] in self?.deleteSelectedItems() }
    historyView.batchBar.onClearSelection = { [weak self] in
      guard let self else { return }
      if let primary = self.primarySelectedID {
        self.selectedIDs = [primary]
      } else {
        self.selectedIDs.removeAll()
      }
      self.syncSelectionToViews()
    }

    let handleItemClick: (String, NSEvent.ModifierFlags, Int) -> Void = { [weak self] id, flags, clicks in
      self?.handleRowOrCardClick(id: id, modifiers: flags, clickCount: clicks)
    }
    let handleItemContextMenu: (String, NSEvent) -> Void = { [weak self] id, event in
      self?.presentContextMenu(forItemID: id, event: event)
    }
    historyView.listView.onItemClick = handleItemClick
    historyView.listView.onItemContextMenu = handleItemContextMenu
    historyView.galleryView.onItemClick = handleItemClick
    historyView.galleryView.onItemContextMenu = handleItemContextMenu

    inspectorView.onPreview = { [weak self] items in
      guard let self, !items.isEmpty else { return }
      if items.count > 1 {
        self.openQuickLook(items: items, initialID: self.primarySelectedID ?? items.first?.id)
      } else {
        let targetID = items.first?.id ?? self.primarySelectedID
        let queue = self.visibleItems.isEmpty ? items : self.visibleItems
        self.openQuickLook(items: queue, initialID: targetID)
      }
    }
    inspectorView.onTogglePin = { [weak self] items in
      self?.togglePin(items: items)
    }
    inspectorView.onDelete = { [weak self] items in
      self?.delete(items: items)
    }
    inspectorView.onCopyItem = { [weak self] item in
      self?.copyItem(item)
    }
    inspectorView.onMaterializeItem = { [weak self] item in
      self?.materializeRemoteItem(item)
    }
    inspectorView.onCopyRawString = { [weak self] raw in
      self?.copyRawTextToClipboard(raw)
    }
    inspectorView.onSaveEditedText = { [weak self] id, newText in
      self?.saveEditedText(itemID: id, newText: newText)
    }
    inspectorView.onToast = { [weak self] msg in
      self?.showToast(msg, showUndo: false)
    }

    splitterView.onDragBegan = { [weak self] in
      guard let self else { return }
      self.inspectorAnim.isRunning = false
      self.isDraggingSplitter = true
      self.dragStartInspectorWidth = self.inspectorWidthCurrent
    }
    splitterView.onDragDeltaX = { [weak self] deltaX in
      guard let self, self.isDraggingSplitter else { return }
      let bodyW = max(320, self.rootView.bounds.width - self.sidebarWidthCurrent)
      let target = self.dragStartInspectorWidth - deltaX
      let clamped = V15LibTokens.Layout.clampedInspectorWidth(preferred: target, availableBodyWidth: bodyW)
      self.inspectorWidthCurrent = clamped
      self.preferredInspectorWidth = clamped
      self.inspectorView.setLockedLayoutWidth(clamped)
      self.layoutPanes()
    }
    splitterView.onDragEnded = { [weak self] in
      guard let self else { return }
      self.isDraggingSplitter = false
      V15LibraryPrefs.savedInspectorWidth = self.inspectorWidthCurrent
    }
    splitterView.onKeyboardStep = { [weak self] delta in
      guard let self, self.isInspectorExpanded, self.activeSection != .settings else { return }
      let bodyW = max(320, self.rootView.bounds.width - self.sidebarWidthCurrent)
      let next = V15LibTokens.Layout.clampedInspectorWidth(
        preferred: self.inspectorWidthCurrent + delta,
        availableBodyWidth: bodyW
      )
      self.preferredInspectorWidth = next
      V15LibraryPrefs.savedInspectorWidth = next
      self.animateInspectorWidth(to: next, expanded: true)
    }

    settingsView.onClearAllHistory = { [weak self] in
      self?.clearAllHistory()
    }
    settingsView.onOrbitHotkeyChanged = { [weak self] shortcut in
      self?.syncOrbitMenuShortcut()
      self?.onOrbitHotkeyChanged?(shortcut)
    }
    settingsView.onToast = { [weak self] msg in
      self?.showToast(msg, showUndo: false)
    }

    toastView.onUndo = { [weak self] in
      self?.undoLastDelete()
    }
  }

  private func bindObservers() {
    storeObserverID = store.addObserver { [weak self] event in
      guard let self else { return }
      switch event {
      case .itemsUpdated, .itemsCaptured, .itemRestored:
        guard self.hostWindow.isVisible else { return }
        self.rebuildDataAndUI(animateGalleryFLIP: false, itemsRefreshed: true)
      case .settingsUpdated:
        guard self.hostWindow.isVisible else {
          let pos = self.store.settings.quickOrbitPosition
          if !pos.isEmpty && pos != self.lastReportedOrbitPosition {
            self.lastReportedOrbitPosition = pos
            self.onQuickOrbitPositionChanged?(pos)
          }
          return
        }
        self.settingsView.syncFromStore(animated: true)
        let pos = self.store.settings.quickOrbitPosition
        if !pos.isEmpty && pos != self.lastReportedOrbitPosition {
          self.lastReportedOrbitPosition = pos
          self.onQuickOrbitPositionChanged?(pos)
        }
      case .statusUpdated:
        guard self.hostWindow.isVisible else { return }
        self.settingsView.syncFromStore(animated: true)
      case .preferencesUpdated:
        guard self.hostWindow.isVisible else { return }
        self.applyTheme()
        self.settingsView.syncFromStore(animated: true)
      case .connectionUpdated:
        break
      case .idleMemoryReclaimed:
        guard !self.hostWindow.isVisible else { return }
        self.isRestoringIdleContent = true
        self.visibleItems.removeAll(keepingCapacity: false)
        self.historyView.reclaimIdleMemory()
        self.inspectorView.reclaimIdleMemory()
      case .error(let msg):
        if self.hostWindow.isVisible {
          self.showToast(msg, showUndo: false)
        }
      }
    }

    prefsObserver = NotificationCenter.default.addObserver(
      forName: V15LibraryPrefs.didChangeNotification,
      object: nil,
      queue: .main
    ) { [weak self] _ in
      guard let self else { return }
      self.syncOrbitMenuShortcut()
      guard self.hostWindow.isVisible else { return }
      self.settingsView.syncFromStore(animated: true)
      self.rebuildDataAndUI(animateGalleryFLIP: false)
    }

    iconResolveObserver = NotificationCenter.default.addObserver(
      forName: LumenSourceAppIconCache.didResolveIconNotification,
      object: nil,
      queue: .main
    ) { [weak self] _ in
      guard let self, self.hostWindow.isVisible else { return }
      self.iconRefreshWork?.cancel()
      let work = DispatchWorkItem { [weak self] in
        guard let self, self.hostWindow.isVisible else { return }
        self.syncSelectionToViews(animateGalleryFLIP: false)
      }
      self.iconRefreshWork = work
      DispatchQueue.main.asyncAfter(deadline: .now() + 0.06, execute: work)
    }
  }

  // MARK: NSWindowDelegate

  func windowDidResize(_ notification: Notification) {
    hideSystemWindowButtons()
    if !isDraggingSplitter && !inspectorAnim.isRunning && isInspectorExpanded && activeSection != .settings {
      let bodyW = max(320, rootView.bounds.width - sidebarWidthCurrent)
      inspectorWidthCurrent = V15LibTokens.Layout.clampedInspectorWidth(
        preferred: preferredInspectorWidth,
        availableBodyWidth: bodyW
      )
      inspectorView.setLockedLayoutWidth(inspectorWidthCurrent)
    }
    layoutPanes()
  }

  func windowDidBecomeKey(_ notification: Notification) {
    hideSystemWindowButtons()
    titlebarView.setWindowKeyState(true)
  }

  func windowDidResignKey(_ notification: Notification) {
    hideSystemWindowButtons()
    titlebarView.setWindowKeyState(false)
  }

  func windowDidEndSheet(_ notification: Notification) {
    hideSystemWindowButtons()
  }

  func windowWillMiniaturize(_ notification: Notification) {
    V15LibraryTooltipController.shared.hideImmediate()
    titlebarView.resetInteractionState()
  }

  func windowDidExitFullScreen(_ notification: Notification) {
    hideSystemWindowButtons()
    layoutPanes()
  }

  func windowWillClose(_ notification: Notification) {
    V15LibraryTooltipController.shared.hideImmediate()
    titlebarView.resetInteractionState()
    if V15QuickLookWindow.shared.isVisible && V15QuickLookWindow.shared.currentSource == .library {
      V15QuickLookWindow.shared.closeAnimated(restoreSourceFocus: false)
    }
    inspectorView.cancelInlineEditIfNeeded()
    stopPaneTimer()
    store.deactivateSurface("library")
    onWindowDidClose?()
  }

  // MARK: 3-Pane Layout & Interruptible Continuous Collapse (380ms cubic-bezier(.28,.58,.26,1))

  private func toggleSidebar() {
    V15LibraryTooltipController.shared.hide()
    let targetExpanded = !isSidebarExpanded
    isSidebarExpanded = targetExpanded

    // §17.3: Focus exits collapsed pane cleanly to its toggle button
    if !targetExpanded, let first = hostWindow.firstResponder as? NSView, first.isDescendant(of: sidebarView) {
      hostWindow.makeFirstResponder(sidebarToggleButton)
    }
    sidebarView.setCollapsedAccessibility(!targetExpanded)
    sidebarToggleButton.setExpandedState(isSidebarExpanded)
    syncViewMenuStates()

    let targetW: CGFloat = targetExpanded ? V15LibTokens.Layout.sidebarWidth : 0
    let targetProgress: CGFloat = targetExpanded ? 1.0 : 0.0

    if !V15Motion.isEnabled {
      sidebarAnim.isRunning = false
      sidebarWidthCurrent = targetW
      sidebarProgressCurrent = targetProgress
      sidebarView.setCollapsePresentation(progress: targetProgress)
      layoutPanes()
      return
    }

    let fullRange = max(1, V15LibTokens.Layout.sidebarWidth)
    let remainingFraction = abs(targetW - sidebarWidthCurrent) / fullRange
    sidebarAnim = V15PaneTrackAnimation(
      isRunning: true,
      startTime: CACurrentMediaTime(),
      duration: max(0.12, V15LibTokens.Layout.paneCollapseDuration * Double(max(0.35, remainingFraction))),
      fromWidth: sidebarWidthCurrent,
      toWidth: targetW,
      fromProgress: sidebarProgressCurrent,
      toProgress: targetProgress,
      targetExpanded: targetExpanded
    )
    ensurePaneTimerRunning()
  }

  private func toggleInspector() {
    guard activeSection != .settings else { return }
    V15LibraryTooltipController.shared.hide()
    let targetExpanded = !isInspectorExpanded
    isInspectorExpanded = targetExpanded

    if !targetExpanded, let first = hostWindow.firstResponder as? NSView, first.isDescendant(of: inspectorView) {
      hostWindow.makeFirstResponder(historyView)
    }
    inspectorView.setCollapsedAccessibility(!targetExpanded)
    splitterView.setCollapsedOut(!targetExpanded)
    syncViewMenuStates()

    let bodyW = max(320, rootView.bounds.width - sidebarWidthCurrent)
    let expandedTargetW = V15LibTokens.Layout.clampedInspectorWidth(
      preferred: preferredInspectorWidth,
      availableBodyWidth: bodyW
    )
    inspectorView.setLockedLayoutWidth(expandedTargetW)
    animateInspectorWidth(to: targetExpanded ? expandedTargetW : 0, expanded: targetExpanded)
  }

  private func animateInspectorWidth(to targetW: CGFloat, expanded: Bool) {
    let targetProgress: CGFloat = expanded ? 1.0 : 0.0
    if !V15Motion.isEnabled {
      inspectorAnim.isRunning = false
      inspectorWidthCurrent = targetW
      inspectorProgressCurrent = targetProgress
      inspectorView.setCollapsePresentation(progress: targetProgress)
      splitterView.setOpacity(targetProgress)
      layoutPanes()
      return
    }

    let referenceW = max(V15LibTokens.Layout.inspectorMinWidth, max(targetW, inspectorWidthCurrent))
    let remainingFraction = abs(targetW - inspectorWidthCurrent) / referenceW
    inspectorAnim = V15PaneTrackAnimation(
      isRunning: true,
      startTime: CACurrentMediaTime(),
      duration: max(0.12, V15LibTokens.Layout.paneCollapseDuration * Double(max(0.35, remainingFraction))),
      fromWidth: inspectorWidthCurrent,
      toWidth: targetW,
      fromProgress: inspectorProgressCurrent,
      toProgress: targetProgress,
      targetExpanded: expanded
    )
    ensurePaneTimerRunning()
  }

  private func ensurePaneTimerRunning() {
    guard paneTimer == nil else { return }
    let timer = Timer(timeInterval: 1.0 / 120.0, repeats: true) { [weak self] _ in
      self?.stepPaneAnimations()
    }
    RunLoop.main.add(timer, forMode: .common)
    paneTimer = timer
  }

  private func stopPaneTimer() {
    paneTimer?.invalidate()
    paneTimer = nil
  }

  private func stepPaneAnimations() {
    let now = CACurrentMediaTime()
    var anyActive = false

    if sidebarAnim.isRunning {
      let t = min(1.0, max(0.0, (now - sidebarAnim.startTime) / max(0.001, sidebarAnim.duration)))
      let eased = CGFloat(V15LibTokens.Layout.paneCollapseCurve.evaluate(t))
      sidebarWidthCurrent = sidebarAnim.fromWidth + (sidebarAnim.toWidth - sidebarAnim.fromWidth) * eased
      sidebarProgressCurrent = sidebarAnim.fromProgress + (sidebarAnim.toProgress - sidebarAnim.fromProgress) * eased
      sidebarView.setCollapsePresentation(progress: sidebarProgressCurrent)
      if t >= 1.0 {
        sidebarAnim.isRunning = false
        sidebarWidthCurrent = sidebarAnim.toWidth
        sidebarProgressCurrent = sidebarAnim.toProgress
        sidebarView.setCollapsePresentation(progress: sidebarProgressCurrent)
      } else {
        anyActive = true
      }
    }

    if inspectorAnim.isRunning {
      let t = min(1.0, max(0.0, (now - inspectorAnim.startTime) / max(0.001, inspectorAnim.duration)))
      let eased = CGFloat(V15LibTokens.Layout.paneCollapseCurve.evaluate(t))
      inspectorWidthCurrent = inspectorAnim.fromWidth + (inspectorAnim.toWidth - inspectorAnim.fromWidth) * eased
      inspectorProgressCurrent = inspectorAnim.fromProgress + (inspectorAnim.toProgress - inspectorAnim.fromProgress) * eased
      inspectorView.setCollapsePresentation(progress: inspectorProgressCurrent)
      splitterView.setOpacity(inspectorProgressCurrent)
      if t >= 1.0 {
        inspectorAnim.isRunning = false
        inspectorWidthCurrent = inspectorAnim.toWidth
        inspectorProgressCurrent = inspectorAnim.toProgress
        inspectorView.setCollapsePresentation(progress: inspectorProgressCurrent)
        splitterView.setOpacity(inspectorProgressCurrent)
      } else {
        anyActive = true
      }
    }

    layoutPanes()

    if !anyActive {
      stopPaneTimer()
    }
  }

  private func layoutPanes() {
    hideSystemWindowButtons()
    let totalW = rootView.bounds.width
    let totalH = rootView.bounds.height
    guard totalW > 0, totalH > 0 else { return }

    // 48px macOS `.native-title` spans full window width (`grid-column: 1 / -1; grid-template-rows: 48px minmax(0,1fr)`)
    let titleH = V15LibTokens.Titlebar.height
    titlebarView.frame = NSRect(x: 0, y: 0, width: totalW, height: titleH)
    let contentH = max(80, totalH - titleH)

    let sideW = max(0, min(V15LibTokens.Layout.sidebarWidth, round(sidebarWidthCurrent)))
    sidebarView.frame = NSRect(x: 0, y: titleH, width: sideW, height: contentH)
    sidebarView.isHidden = (sideW <= 0.5 && !sidebarAnim.isRunning)

    let remainingW = max(120, totalW - sideW)
    // Workspace `.app-top` spans full workspace width above `.app-body` (history|splitter|inspector) and `.settings`
    let topH = V15LibraryAppTopView.preferredHeight
    appTopView.frame = NSRect(x: sideW, y: titleH, width: remainingW, height: topH)
    let bodyY = titleH + topH
    let bodyH = max(80, totalH - bodyY)

    if activeSection == .settings {
      historyView.isHidden = true
      splitterView.isHidden = true
      inspectorView.isHidden = true
      settingsView.isHidden = false
      settingsView.frame = NSRect(x: sideW, y: bodyY, width: remainingW, height: bodyH)
      return
    }

    settingsView.isHidden = true
    historyView.isHidden = false

    let maxInsp = max(0, remainingW - V15LibTokens.Layout.contentMinWidth)
    let inspW = max(0, min(maxInsp, round(inspectorWidthCurrent)))
    let splitW: CGFloat = (inspW > 0.5 || inspectorAnim.isRunning) ? round(V15LibTokens.Layout.splitterWidth * inspectorProgressCurrent) : 0
    let contentW = max(120, remainingW - inspW - splitW)

    historyView.frame = NSRect(x: sideW, y: bodyY, width: contentW, height: bodyH)
    splitterView.frame = NSRect(x: sideW + contentW, y: bodyY, width: splitW, height: bodyH)
    splitterView.isHidden = (splitW <= 0.5 && !inspectorAnim.isRunning)

    inspectorView.frame = NSRect(x: sideW + contentW + splitW, y: bodyY, width: inspW, height: bodyH)
    inspectorView.isHidden = (inspW <= 0.5 && !inspectorAnim.isRunning)
  }

  // MARK: Navigation, Filtering, Sorting & Selection

  private func selectSection(_ section: V15LibraryNavSection) {
    V15LibraryTooltipController.shared.hide()
    inspectorView.cancelInlineEditIfNeeded()
    let prevWasSettings = (activeSection == .settings)
    activeSection = section
    if section != .settings {
      lastLibrarySection = section
    }
    sidebarView.setActiveSection(section, animated: true)
    appTopView.setSection(section)
    syncViewMenuStates()

    if section == .settings {
      settingsView.syncFromStore(animated: false)
      layoutPanes()
      return
    }

    if prevWasSettings {
      layoutPanes()
    }
    rebuildDataAndUI(animateGalleryFLIP: true)
  }

  private func switchViewMode(_ mode: V15LibraryViewMode) {
    guard viewMode != mode else { return }
    V15LibraryTooltipController.shared.hideImmediate()
    viewMode = mode
    V15LibraryPrefs.viewMode = mode
    historyView.sectionHead.setViewMode(mode)
    rebuildDataAndUI(animateGalleryFLIP: true)
    historyView.layoutSubtreeIfNeeded()
    if let id = primarySelectedID {
      historyView.scrollToItem(id: id)
    }
  }

  private func rebuildDataAndUI(animateGalleryFLIP: Bool, itemsRefreshed: Bool = false) {
    let allItems = store.items
    // Keep navigation and selection until the first asynchronous refresh settles.
    if isRestoringIdleContent && allItems.isEmpty && !itemsRefreshed { return }
    isRestoringIdleContent = false
    updateSidebarCounts(from: allItems)

    // Filter by active section
    var filtered: [LumenClipboardItem]
    switch activeSection {
    case .all, .settings:
      filtered = allItems
    case .pinned:
      filtered = allItems.filter(\.pinned)
    case .recent:
      let cutoff = Date().addingTimeInterval(-86400)
      filtered = allItems.filter { $0.isToday || $0.timestampDate >= cutoff }
    case .category(let cat):
      filtered = cat == .all ? allItems : allItems.filter { $0.logicalCategory == cat }
    }

    // Filter by search query (content + source, §5.1 / §6)
    let q = searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    if !q.isEmpty {
      filtered = filtered.filter { item in
        if item.displayTitle.lowercased().contains(q) { return true }
        if item.effectiveText.lowercased().contains(q) { return true }
        if item.sourceLabel.lowercased().contains(q) { return true }
        if item.sourceApp.lowercased().contains(q) { return true }
        if item.contentIdentity.displayName.lowercased().contains(q) { return true }
        if item.files.contains(where: { $0.lowercased().contains(q) }) { return true }
        return false
      }
    }

    // Sort (`paste-lumen-v15.html` `.viewtools select`: 最新优先 / 最早优先 / 按标题)
    switch sortMode {
    case .newest:
      filtered.sort { ($0.lastSeenAtMs > 0 ? $0.lastSeenAtMs : $0.createdAtMs) > ($1.lastSeenAtMs > 0 ? $1.lastSeenAtMs : $1.createdAtMs) }
    case .oldest:
      filtered.sort { ($0.lastSeenAtMs > 0 ? $0.lastSeenAtMs : $0.createdAtMs) < ($1.lastSeenAtMs > 0 ? $1.lastSeenAtMs : $1.createdAtMs) }
    case .titleAsc:
      filtered.sort { $0.displayTitle.localizedStandardCompare($1.displayTitle) == .orderedAscending }
    }

    visibleItems = filtered
    let validIDs = Set(visibleItems.map(\.id))
    selectedIDs = selectedIDs.intersection(validIDs)
    if let p = primarySelectedID, !validIDs.contains(p) {
      primarySelectedID = nil
    }
    if selectedIDs.isEmpty, let first = visibleItems.first {
      selectedIDs = [first.id]
      primarySelectedID = first.id
      selectionAnchorID = first.id
    } else if primarySelectedID == nil, let any = visibleItems.first(where: { selectedIDs.contains($0.id) }) {
      primarySelectedID = any.id
    }

    appTopView.setSection(activeSection)
    historyView.sectionHead.configure(heading: activeSection.sectionHeading, count: visibleItems.count)
    syncSelectionToViews(animateGalleryFLIP: animateGalleryFLIP)
    if let id = pendingScrollItemID {
      historyView.layoutSubtreeIfNeeded()
      historyView.scrollToItem(id: id)
      pendingScrollItemID = nil
    }
  }

  private func updateSidebarCounts(from allItems: [LumenClipboardItem]) {
    let pinnedCount = allItems.filter(\.pinned).count
    let cutoff = Date().addingTimeInterval(-86400)
    let recentCount = allItems.filter { $0.isToday || $0.timestampDate >= cutoff }.count
    var byCat: [LumenLogicalCategory: Int] = [:]
    for item in allItems {
      byCat[item.logicalCategory, default: 0] += 1
    }
    sidebarView.updateCounts(
      all: allItems.count,
      pinned: pinnedCount,
      recent: recentCount,
      byCategory: byCat
    )
  }

  private func syncSelectionToViews(animateGalleryFLIP: Bool = false) {
    let showSrc = V15LibraryPrefs.showSource
    historyView.updateDisplay(
      items: visibleItems,
      selectedIDs: selectedIDs,
      viewMode: viewMode,
      sortMode: sortMode,
      isDark: isDark,
      showSource: showSrc,
      animateGalleryFLIP: animateGalleryFLIP
    )

    let selectedModels = visibleItems.filter { selectedIDs.contains($0.id) }
    inspectorView.updateSelection(selectedModels, isDark: isDark, showSource: showSrc)
  }

  private func selectSingleItem(id: String, scrollVisible: Bool) {
    if !visibleItems.contains(where: { $0.id == id }) {
      activeSection = .all
      lastLibrarySection = .all
      searchQuery = ""
      appTopView.setSearchQuery("")
      sidebarView.setActiveSection(.all, animated: false)
      appTopView.setSection(.all)
      rebuildDataAndUI(animateGalleryFLIP: false)
    }
    guard visibleItems.contains(where: { $0.id == id }) || isRestoringIdleContent else { return }
    selectedIDs = [id]
    primarySelectedID = id
    selectionAnchorID = id
    syncSelectionToViews()
    if scrollVisible {
      historyView.scrollToItem(id: id)
    }
  }

  private func handleRowOrCardClick(id: String, modifiers: NSEvent.ModifierFlags, clickCount: Int) {
    if modifiers.contains(.shift),
       let anchorID = selectionAnchorID ?? primarySelectedID,
       let anchorIdx = visibleItems.firstIndex(where: { $0.id == anchorID }),
       let targetIdx = visibleItems.firstIndex(where: { $0.id == id }) {
      let lo = min(anchorIdx, targetIdx)
      let hi = max(anchorIdx, targetIdx)
      selectedIDs = Set(visibleItems[lo...hi].map(\.id))
      primarySelectedID = id
    } else if modifiers.contains(.command) {
      if selectedIDs.contains(id) {
        selectedIDs.remove(id)
        if primarySelectedID == id {
          primarySelectedID = visibleItems.first(where: { selectedIDs.contains($0.id) })?.id
        }
      } else {
        selectedIDs.insert(id)
        primarySelectedID = id
        selectionAnchorID = id
      }
    } else {
      selectedIDs = [id]
      primarySelectedID = id
      selectionAnchorID = id
    }

    syncSelectionToViews()

    if clickCount == 2, let item = visibleItems.first(where: { $0.id == id }) {
      copyItem(item)
    }
  }

  // MARK: Context Menu

  private func presentContextMenu(forItemID id: String, event: NSEvent) {
    if !selectedIDs.contains(id) {
      selectedIDs = [id]
      primarySelectedID = id
      selectionAnchorID = id
      syncSelectionToViews()
    }
    let items = visibleItems.filter { selectedIDs.contains($0.id) }
    guard !items.isEmpty else { return }

    let menu = NSMenu(title: "记录操作")
    let copyItem = NSMenuItem(title: items.count > 1 ? "批量复制 (\(items.count))" : "复制", action: #selector(handleMenuCopy), keyEquivalent: "")
    copyItem.target = self
    menu.addItem(copyItem)

    let previewItem = NSMenuItem(title: "完整预览 (Space)", action: #selector(handleMenuPreview), keyEquivalent: "")
    previewItem.target = self
    menu.addItem(previewItem)

    let allPinned = items.allSatisfy(\.pinned)
    let pinItem = NSMenuItem(title: allPinned ? "取消固定" : "固定", action: #selector(handleMenuPin), keyEquivalent: "")
    pinItem.target = self
    menu.addItem(pinItem)

    if items.count == 1 && (items[0].kind == "text" || items[0].kind == "link") {
      let editItem = NSMenuItem(title: "编辑文本", action: #selector(handleMenuEdit), keyEquivalent: "")
      editItem.target = self
      menu.addItem(editItem)
    }

    menu.addItem(.separator())
    let delItem = NSMenuItem(title: items.count > 1 ? "移除所选 (\(items.count))" : "移除记录", action: #selector(handleMenuDelete), keyEquivalent: "")
    delItem.target = self
    menu.addItem(delItem)

    NSMenu.popUpContextMenu(menu, with: event, for: historyView)
  }

  @objc private func handleMenuCopy() {
    if selectedIDs.count > 1 {
      batchCopySelectedItems()
    } else if let primary = primarySelectedItem() {
      copyItem(primary)
    }
  }

  @objc private func handleMenuPreview() { previewSelectedItems() }
  @objc private func handleMenuPin() { togglePinSelectedItems() }
  @objc private func handleMenuEdit() { inspectorView.beginInlineEdit() }
  @objc private func handleMenuDelete() { deleteSelectedItems() }

  // MARK: Item Operations (Copy, Batch Copy, Pin, Delete + Undo, Create, Edit, Preview)

  private func primarySelectedItem() -> LumenClipboardItem? {
    if let id = primarySelectedID, let item = visibleItems.first(where: { $0.id == id }) {
      return item
    }
    return visibleItems.first(where: { selectedIDs.contains($0.id) })
  }

  private func materializeRemoteItem(_ item: LumenClipboardItem) {
    showToast("正在通过 Lumen 多路通道拉取远端文件…", showUndo: false)
    store.materializeItem(id: item.id) { [weak self] result in
      guard let self else { return }
      switch result {
      case .success(let ready):
        if ready {
          self.showToast("远端文件已拉取到本地", showUndo: false)
        } else {
          self.showToast("已发起 Lumen 多路拉取，可在「同步与网络」查看实时通道与速率", showUndo: false)
        }
      case .failure(let err):
        self.showToast("发起拉取失败：\(err.localizedDescription)", showUndo: false)
      }
    }
  }

  private func copyItem(_ item: LumenClipboardItem) {
    store.copyToOSClipboard(
      id: item.id,
      onMaterializing: { [weak self] in
        self?.showToast("正在通过 Lumen 多路通道拉取远端文件，完成后自动写入剪贴板…", showUndo: false)
      }
    ) { [weak self] result in
      guard let self else { return }
      switch result {
      case .success:
        if self.primarySelectedID == item.id {
          self.inspectorView.copyButton.showSuccess()
        }
        self.showToast(item.materialized ? "已复制到剪贴板" : "已拉取并复制到剪贴板，可直接 ⌘V 粘贴", showUndo: false)
      case .failure(let err):
        if self.primarySelectedID == item.id {
          self.inspectorView.copyButton.showFailure()
        }
        self.showToast("复制失败：\(err.localizedDescription)", showUndo: false)
      }
    }
  }

  private func copyRawTextToClipboard(_ text: String) {
    store.markSelfClipboardWrite()
    let pb = NSPasteboard.general
    pb.clearContents()
    if pb.setString(text, forType: .string) {
      showToast("已复制 \(text)", showUndo: false)
    } else {
      showToast("写入系统剪贴板失败", showUndo: false)
    }
  }

  private func batchCopySelectedItems() {
    let items = visibleItems.filter { selectedIDs.contains($0.id) }
    guard !items.isEmpty else { return }
    if items.count == 1 {
      copyItem(items[0])
      return
    }

    // §6: Preserve native file list semantics if all selected records are existing files;
    // never concatenate raw paths as a fake file clipboard.
    if items.allSatisfy({ $0.kind == "file" && !$0.files.isEmpty }) {
      let urls = items.flatMap(\.files)
        .filter { FileManager.default.fileExists(atPath: $0) }
        .map { URL(fileURLWithPath: $0) as NSURL }
      guard !urls.isEmpty else {
        let hasRemote = items.contains { !$0.materialized }
        showToast(hasRemote ? "所选记录包含尚未拉取的远端文件，请单项复制以通过 Lumen 拉取" : "所选本地文件已不存在，无法批量复制", showUndo: false)
        return
      }
      store.markSelfClipboardWrite()
      let pb = NSPasteboard.general
      pb.clearContents()
      if pb.writeObjects(urls) {
        showToast("已复制 \(urls.count) 个文件到剪贴板", showUndo: false)
      } else {
        showToast("批量复制文件失败", showUndo: false)
      }
      return
    }

    if items.allSatisfy({ $0.kind == "text" || $0.kind == "link" }) {
      let joined = items.map(\.effectiveText).joined(separator: "\n")
      store.markSelfClipboardWrite()
      let pb = NSPasteboard.general
      pb.clearContents()
      if pb.setString(joined, forType: .string) {
        showToast("已合并复制 \(items.count) 条文本", showUndo: false)
      } else {
        showToast("批量复制文本失败", showUndo: false)
      }
      return
    }

    showToast("混合类型不支持直接合并写入剪贴板，请单项复制或批量预览", showUndo: false)
  }

  private func previewSelectedItems() {
    let selected = visibleItems.filter { selectedIDs.contains($0.id) }
    guard !selected.isEmpty else { return }
    let queue = selected.count > 1 ? selected : visibleItems
    let initialID = primarySelectedID ?? selected.first?.id
    openQuickLook(items: queue, initialID: initialID)
  }

  private func openQuickLook(items: [LumenClipboardItem], initialID: String? = nil) {
    guard !items.isEmpty else { return }
    V15LibraryTooltipController.shared.hide()
    weak var priorFirstResponder: NSResponder? = hostWindow.firstResponder
    V15QuickLookWindow.shared.open(
      clipboardItems: items,
      initialID: initialID ?? primarySelectedID ?? items.first?.id,
      source: .library,
      onToast: { [weak self] msg in
        self?.showToast(msg, showUndo: false)
      },
      onDismissRestoreFocus: { [weak self] in
        guard let self, self.hostWindow.isVisible else { return }
        self.hostWindow.makeKeyAndOrderFront(nil)
        if let responder = priorFirstResponder {
          self.hostWindow.makeFirstResponder(responder)
        }
      }
    )
  }

  private func togglePinSelectedItems() {
    let items = visibleItems.filter { selectedIDs.contains($0.id) }
    togglePin(items: items)
  }

  private func togglePin(items: [LumenClipboardItem]) {
    guard !items.isEmpty else { return }
    let nextPinned = !items.allSatisfy(\.pinned)
    if items.count == 1 {
      store.setPinned(id: items[0].id, pinned: nextPinned) { [weak self] result in
        if case .success = result {
          self?.showToast(nextPinned ? "已固定记录" : "已取消固定", showUndo: false)
        }
      }
    } else {
      store.batchSetPinned(ids: items.map(\.id), pinned: nextPinned) { [weak self] in
        self?.showToast(nextPinned ? "已固定 \(items.count) 条记录" : "已取消固定 \(items.count) 条记录", showUndo: false)
      }
    }
  }

  private func deleteSelectedItems() {
    let items = visibleItems.filter { selectedIDs.contains($0.id) }
    delete(items: items)
  }

  private func delete(items: [LumenClipboardItem]) {
    guard !items.isEmpty else { return }
    let deleteSet = Set(items.map(\.id))

    // Focus transfer rule (§3.4): prefer next item at original index, else previous
    let firstRemovedIdx = visibleItems.firstIndex(where: { deleteSet.contains($0.id) }) ?? 0
    let remaining = visibleItems.filter { !deleteSet.contains($0.id) }
    let nextFocusID: String? = remaining.isEmpty
      ? nil
      : remaining[min(firstRemovedIdx, remaining.count - 1)].id

    selectedIDs = nextFocusID.map { [$0] } ?? []
    primarySelectedID = nextFocusID
    selectionAnchorID = nextFocusID

    if items.count == 1 {
      store.deleteItem(id: items[0].id, optimistic: true) { [weak self] result in
        if case .failure(let err) = result {
          self?.showToast("移除失败：\(err.localizedDescription)", showUndo: false)
        }
      }
      showToast("已移除记录（未删除原文件）", showUndo: true)
    } else {
      store.batchDelete(ids: items.map(\.id)) { [weak self] result in
        if case .failure(let err) = result {
          self?.showToast("批量移除失败：\(err.localizedDescription)", showUndo: false)
        }
      }
      showToast("已移除 \(items.count) 条记录", showUndo: true)
    }
  }

  private func undoLastDelete() {
    guard store.canUndoDelete else {
      showToast("没有可撤销的删除记录", showUndo: false)
      return
    }
    store.undoLastDelete { [weak self] result in
      guard let self else { return }
      switch result {
      case .success(let restored):
        self.rebuildDataAndUI(animateGalleryFLIP: true)
        if self.visibleItems.contains(where: { $0.id == restored.id }) {
          self.selectedIDs = [restored.id]
          self.primarySelectedID = restored.id
          self.selectionAnchorID = restored.id
          self.syncSelectionToViews()
          self.historyView.scrollToItem(id: restored.id)
        }
        self.showToast("已恢复移除的记录", showUndo: false)
      case .failure(let err):
        self.showToast("撤销失败：\(err.localizedDescription)", showUndo: false)
      }
    }
  }

  private func clearAllHistory() {
    let ids = store.items.map(\.id)
    guard !ids.isEmpty else {
      showToast("历史记录已为空", showUndo: false)
      return
    }
    store.batchDelete(ids: ids) { [weak self] result in
      switch result {
      case .success(let deleted):
        self?.showToast("已清空 \(deleted) 条历史记录", showUndo: false)
      case .failure(let err):
        self?.showToast("清空失败：\(err.localizedDescription)", showUndo: false)
      }
    }
  }

  private func openNewTextSheet() {
    V15LibraryTooltipController.shared.hide()
    let sheet = V15NewTextSheetController(isDark: isDark) { [weak self] text in
      guard let self else { return }
      self.activeSheet = nil
      self.store.createTextItem(text: text) { [weak self] result in
        guard let self else { return }
        switch result {
        case .success(let created):
          if self.activeSection == .settings {
            self.selectSection(.all)
          }
          self.selectSingleItem(id: created.id, scrollVisible: true)
          self.showToast("已新建剪贴板记录", showUndo: false)
        case .failure(let err):
          self.showToast("新建失败：\(err.localizedDescription)", showUndo: false)
        }
      }
    }
    activeSheet = sheet
    sheet.present(over: hostWindow)
  }

  private func saveEditedText(itemID: String, newText: String) {
    store.updateTextItem(id: itemID, newText: newText) { [weak self] result in
      guard let self else { return }
      switch result {
      case .success(let updated):
        self.selectedIDs = [updated.id]
        self.primarySelectedID = updated.id
        self.selectionAnchorID = updated.id
        self.rebuildDataAndUI(animateGalleryFLIP: false)
        self.showToast("文本已保存", showUndo: false)
      case .failure(let err):
        self.showToast("保存失败：\(err.localizedDescription)", showUndo: false)
      }
    }
  }

  private func toggleTheme() {
    store.updatePreferences { prefs in
      prefs.theme = (prefs.theme == .dark) ? .light : .dark
    }
  }

  private func showToast(_ message: String, showUndo: Bool) {
    toastView.show(message: message, showUndo: showUndo && store.canUndoDelete)
  }

  // MARK: Keyboard Event Routing

  private func handleKeyEvent(_ event: NSEvent) -> Bool {
    let flags = event.modifierFlags.intersection([.command, .option, .control, .shift])
    let chars = event.charactersIgnoringModifiers?.lowercased() ?? ""

    // Global window-level shortcuts valid even when search has focus
    if flags == [.command] && chars == "f" {
      if activeSection == .settings {
        selectSection(lastLibrarySection)
      }
      appTopView.focusSearch()
      return true
    }
    if flags == [.command] && chars == "n" {
      openNewTextSheet()
      return true
    }
    if flags == [.command] && chars == "," {
      selectSection(.settings)
      return true
    }
    if flags == [.command, .shift] && chars == "d" {
      toggleTheme()
      return true
    }
    if flags == [.command, .option] && chars == "s" {
      toggleSidebar()
      return true
    }
    if flags == [.command, .option] && chars == "i" {
      toggleInspector()
      return true
    }
    if V15LibraryPrefs.matchesOrbitHotkey(event) {
      V15LibraryTooltipController.shared.hide()
      onOpenOrbit?()
      return true
    }

    // Esc: dismiss tooltip -> cancel inline edit -> clear search -> clear multi-select
    if event.keyCode == 53 {
      V15LibraryTooltipController.shared.hide()
      if inspectorView.isEditingText {
        inspectorView.cancelInlineEditIfNeeded()
        return true
      }
      if isTextInputFocused() {
        return false
      }
      if !searchQuery.isEmpty {
        searchQuery = ""
        appTopView.setSearchQuery("")
        rebuildDataAndUI(animateGalleryFLIP: true)
        return true
      }
      if selectedIDs.count > 1, let p = primarySelectedID {
        selectedIDs = [p]
        syncSelectionToViews()
        return true
      }
      return false
    }

    // Respect text editors (search box, inline editor, settings text field)
    if isTextInputFocused() {
      return false
    }

    if activeSection == .settings {
      return false
    }

    // `/` shortcut (`<kbd>/</kbd>` in `.search`) focuses search box
    if flags.isEmpty && chars == "/" {
      appTopView.focusSearch()
      return true
    }

    if flags == [.command] && chars == "a" {
      selectedIDs = Set(visibleItems.map(\.id))
      if primarySelectedID == nil {
        primarySelectedID = visibleItems.first?.id
      }
      syncSelectionToViews()
      return true
    }

    if flags == [.command] && chars == "z" {
      undoLastDelete()
      return true
    }

    // Space -> Quick Look preview
    if event.keyCode == 49 && flags.isEmpty {
      previewSelectedItems()
      return true
    }

    // Enter / Return -> Copy
    if (event.keyCode == 36 || event.keyCode == 76) && flags.isEmpty {
      if selectedIDs.count > 1 {
        batchCopySelectedItems()
      } else if let primary = primarySelectedItem() {
        copyItem(primary)
      }
      return true
    }

    // Delete / Forward Delete -> Remove
    if (event.keyCode == 51 || event.keyCode == 117) && flags.isEmpty {
      deleteSelectedItems()
      return true
    }

    // Arrow key navigation
    if flags.isEmpty || flags == [.shift] {
      let step: Int?
      switch event.keyCode {
      case 126: step = viewMode == .gallery ? -historyView.galleryView.columnCount : -1 // Up
      case 125: step = viewMode == .gallery ? historyView.galleryView.columnCount : 1   // Down
      case 123 where viewMode == .gallery: step = -1                                     // Left
      case 124 where viewMode == .gallery: step = 1                                      // Right
      default: step = nil
      }
      if let delta = step {
        navigateSelection(by: delta, extendSelection: flags.contains(.shift))
        return true
      }
    }

    return false
  }

  private func navigateSelection(by delta: Int, extendSelection: Bool) {
    guard !visibleItems.isEmpty else { return }
    let currentIdx = primarySelectedID.flatMap { id in visibleItems.firstIndex(where: { $0.id == id }) } ?? 0
    let nextIdx = max(0, min(visibleItems.count - 1, currentIdx + delta))
    let targetID = visibleItems[nextIdx].id

    if extendSelection, let anchorID = selectionAnchorID,
       let anchorIdx = visibleItems.firstIndex(where: { $0.id == anchorID }) {
      let lo = min(anchorIdx, nextIdx)
      let hi = max(anchorIdx, nextIdx)
      selectedIDs = Set(visibleItems[lo...hi].map(\.id))
      primarySelectedID = targetID
    } else {
      selectedIDs = [targetID]
      primarySelectedID = targetID
      selectionAnchorID = targetID
    }
    syncSelectionToViews()
    historyView.scrollToItem(id: targetID)
  }

  private func isTextInputFocused() -> Bool {
    guard let first = hostWindow.firstResponder else { return false }
    if first is NSTextView || first is NSTextField {
      return true
    }
    return false
  }

  // MARK: Theme Application

  private func applyTheme() {
    let dark = isDark
    let p = V15LibTokens.palette(isDark: dark)
    hostWindow.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
    hostWindow.backgroundColor = p.bg

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    rootView.layer?.backgroundColor = p.bg.cgColor
    CATransaction.commit()

    titlebarView.applyTheme(isDark: dark)
    sidebarView.applyTheme(isDark: dark)
    appTopView.applyTheme(isDark: dark)
    historyView.applyTheme(isDark: dark)
    splitterView.applyTheme(isDark: dark)
    inspectorView.applyTheme(isDark: dark)
    settingsView.applyTheme(isDark: dark)
    syncSelectionToViews()
  }
}
