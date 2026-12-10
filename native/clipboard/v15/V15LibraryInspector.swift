import AppKit
import CoreGraphics
import Foundation
import PDFKit
import QuartzCore

// MARK: - V15 Compact Right-Aligned Inspector Copy Button (.v11-copy, 88×34)

/// Content-width Copy button strictly following `README-Lumen-V15.md` §13.1 & `paste-lumen-v15.html` `.v11-copy`:
/// - `min-width: 88`, `max-width: 112`, `height: 34`, `border-radius: 9`, `glyph: 16`, label `"复制"` only.
/// - Never stretches (`flex: 0 0 auto`), right-aligned beside `Enter` keycap hint.
/// - Shows real checkmark confirmation for `1.1s` ONLY after verified copy success; explicit failure state on error.
final class V15InspectorCopyButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { isEnabled && !isHidden }

  enum FeedbackState {
    case idle
    case success
    case failure
  }

  private let bgGradient = CAGradientLayer()
  private let borderLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()
  private let label = NSTextField(labelWithString: "复制")

  private var isHovered = false
  private var isPressed = false
  private var isEnabled = true
  private var feedback: FeedbackState = .idle
  private var resetWork: DispatchWorkItem?

  var onCopy: (() -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(
      x: 0,
      y: 0,
      width: V15LibTokens.Inspector.copyMinWidth,
      height: V15LibTokens.Inspector.copyHeight
    ))
    wantsLayer = true
    layer?.masksToBounds = false

    let pts = V15Materials.gradientPoints(cssDegrees: 180, isFlipped: true)
    bgGradient.startPoint = pts.0
    bgGradient.endPoint = pts.1
    bgGradient.cornerRadius = V15LibTokens.Inspector.copyCornerRadius
    bgGradient.masksToBounds = true
    layer?.addSublayer(bgGradient)

    borderLayer.cornerRadius = V15LibTokens.Inspector.copyCornerRadius
    borderLayer.borderWidth = 1
    borderLayer.borderColor = V15Color.hex("#ffffff20").cgColor
    borderLayer.backgroundColor = NSColor.clear.cgColor
    layer?.addSublayer(borderLayer)

    focusLayer.cornerRadius = V15LibTokens.Inspector.copyCornerRadius + 2
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    label.font = .systemFont(ofSize: V15LibTokens.Inspector.copyFontSize, weight: .medium)
    label.textColor = .white
    label.alignment = .center
    label.isBordered = false
    label.drawsBackground = false
    label.isEditable = false
    label.isSelectable = false
    addSubview(label)

    setAccessibilityRole(.button)
    setAccessibilityElement(true)
    setAccessibilityLabel("复制当前记录 (Enter)")

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  deinit {
    resetWork?.cancel()
  }

  override var intrinsicContentSize: NSSize {
    label.sizeToFit()
    let contentW = V15LibTokens.Inspector.copyPaddingH * 2
      + V15LibTokens.Inspector.copyGlyphSize
      + V15LibTokens.Inspector.copyGap
      + ceil(label.frame.width)
    let w = max(V15LibTokens.Inspector.copyMinWidth, min(V15LibTokens.Inspector.copyMaxWidth, contentW))
    return NSSize(width: w, height: V15LibTokens.Inspector.copyHeight)
  }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isHidden, isEnabled else { return nil }
    return frame.contains(point) ? self : nil
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgGradient.frame = bounds
    borderLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    V15Materials.applyShadow(
      to: bgGradient,
      spec: V15ShadowSpec(
        offsetX: 0,
        offsetY: isHovered ? 3 : 2,
        blurRadius: isHovered ? 10 : 6,
        color: isHovered ? V15Color.hex("#5265ba36") : V15Color.hex("#384b9b24")
      ),
      cornerRadius: V15LibTokens.Inspector.copyCornerRadius
    )
    CATransaction.commit()

    label.sizeToFit()
    let iconS = V15LibTokens.Inspector.copyGlyphSize
    let gap = V15LibTokens.Inspector.copyGap
    let textW = ceil(label.frame.width)
    let totalW = iconS + gap + textW
    let startX = floor((bounds.width - totalW) * 0.5)
    iconView.frame = NSRect(x: startX, y: floor((bounds.height - iconS) * 0.5), width: iconS, height: iconS)
    label.frame = NSRect(x: startX + iconS + gap, y: floor((bounds.height - label.frame.height) * 0.5), width: textW, height: ceil(label.frame.height))
  }

  func setEnabled(_ enabled: Bool) {
    isEnabled = enabled
    setAccessibilityEnabled(enabled)
    alphaValue = enabled ? 1.0 : 0.45
  }

  func showSuccess() {
    resetWork?.cancel()
    feedback = .success
    label.stringValue = "已复制"
    invalidateIntrinsicContentSize()
    needsLayout = true
    applyState(animated: true)
    if V15Motion.isEnabled, let l = layer {
      let pop = CAKeyframeAnimation(keyPath: "transform.scale")
      pop.values = [1.0, 1.04, 1.0]
      pop.keyTimes = [0.0, 0.45, 1.0]
      pop.duration = 0.26
      pop.timingFunction = CAMediaTimingFunction(controlPoints: 0.20, 0.85, 0.25, 1.0)
      l.add(pop, forKey: "v15CopySuccessPop")
    }
    scheduleReset()
  }

  func showFailure() {
    resetWork?.cancel()
    feedback = .failure
    label.stringValue = "复制失败"
    invalidateIntrinsicContentSize()
    needsLayout = true
    applyState(animated: true)
    scheduleReset()
  }

  func resetImmediate() {
    resetWork?.cancel()
    resetWork = nil
    feedback = .idle
    label.stringValue = "复制"
    invalidateIntrinsicContentSize()
    needsLayout = true
    applyState(animated: false)
  }

  private func scheduleReset() {
    let work = DispatchWorkItem { [weak self] in
      guard let self else { return }
      self.feedback = .idle
      self.label.stringValue = "复制"
      self.invalidateIntrinsicContentSize()
      self.needsLayout = true
      self.applyState(animated: true)
    }
    resetWork = work
    DispatchQueue.main.asyncAfter(deadline: .now() + V15LibTokens.Inspector.copyFeedbackResetDelay, execute: work)
  }

  override func becomeFirstResponder() -> Bool {
    let ok = super.becomeFirstResponder()
    if ok {
      focusLayer.opacity = 1
      V15LibraryTooltipController.shared.schedule(text: "复制到剪贴板 (Enter)", for: self)
    }
    return ok
  }

  override func resignFirstResponder() -> Bool {
    let ok = super.resignFirstResponder()
    focusLayer.opacity = 0
    V15LibraryTooltipController.shared.hideImmediate(for: self)
    return ok
  }

  override func mouseEntered(with event: NSEvent) {
    guard isEnabled else { return }
    isHovered = true
    applyState(animated: true)
    V15LibraryTooltipController.shared.schedule(text: "复制到剪贴板 (Enter)", for: self)
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    applyState(animated: true)
    V15LibraryTooltipController.shared.hideImmediate(for: self)
  }

  override func mouseDown(with event: NSEvent) {
    guard isEnabled else { return }
    isPressed = true
    V15LibraryTooltipController.shared.hideImmediate(for: self)
    applyState(animated: true)
  }

  override func mouseDragged(with event: NSEvent) {}

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyState(animated: true)
    guard isEnabled, wasPressed else { return }
    if bounds.insetBy(dx: -4, dy: -4).contains(convert(event.locationInWindow, from: nil)) {
      onCopy?()
    }
  }

  override func keyDown(with event: NSEvent) {
    if isEnabled && (event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76) {
      onCopy?()
      return
    }
    super.keyDown(with: event)
  }

  override func accessibilityPerformPress() -> Bool {
    guard isEnabled else { return false }
    onCopy?()
    return true
  }

  private func applyState(animated: Bool) {
    let colors: [CGColor]
    let glyph: V15LibGlyph
    switch feedback {
    case .success:
      colors = [V15LibTokens.Inspector.copySuccessBg.cgColor, V15LibTokens.Inspector.copySuccessBg.cgColor]
      glyph = .check
    case .failure:
      colors = [V15LibTokens.Inspector.copyErrorBg.cgColor, V15LibTokens.Inspector.copyErrorBg.cgColor]
      glyph = .close
    case .idle:
      colors = isHovered
        ? [V15LibTokens.Inspector.copyHoverGradStart.cgColor, V15LibTokens.Inspector.copyHoverGradEnd.cgColor]
        : [V15LibTokens.Inspector.copyGradStart.cgColor, V15LibTokens.Inspector.copyGradEnd.cgColor]
      glyph = .copy
    }

    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    bgGradient.colors = colors
    let scale: CGFloat = isPressed ? V15LibTokens.Toolbar.pressScale : 1.0
    if let l = layer {
      var t = CATransform3DIdentity
      if abs(scale - 1.0) > 0.001 {
        t = CATransform3DTranslate(t, bounds.midX, bounds.midY, 0)
        t = CATransform3DScale(t, scale, scale, 1)
        t = CATransform3DTranslate(t, -bounds.midX, -bounds.midY, 0)
      }
      l.transform = t
    }
    CATransaction.commit()

    iconView.image = V15LibraryGlyphs.image(glyph, size: V15LibTokens.Inspector.copyGlyphSize, color: .white, strokeWidth: 1.7)
  }
}

// MARK: - V15 Color Format Copy Chip (HEX / RGB / HSL)

private final class V15ColorFormatChip: NSView {
  override var isFlipped: Bool { true }

  private let bgLayer = CALayer()
  private let label = NSTextField(labelWithString: "")
  private let value: String
  private var isDark = false
  private var isHovered = false
  var onCopyText: ((String) -> Void)?

  init(title: String, value: String, isDark: Bool) {
    self.value = value
    self.isDark = isDark
    super.init(frame: .zero)
    wantsLayer = true
    bgLayer.cornerRadius = 7
    bgLayer.borderWidth = 1
    layer?.addSublayer(bgLayer)

    label.stringValue = "\(title)  \(value)"
    label.font = .monospacedSystemFont(ofSize: 11, weight: .medium)
    label.lineBreakMode = .byTruncatingTail
    label.isBordered = false
    label.drawsBackground = false
    label.isEditable = false
    label.isSelectable = false
    addSubview(label)

    setAccessibilityRole(.button)
    setAccessibilityElement(true)
    setAccessibilityLabel("复制 \(title) \(value)")

    addTrackingArea(NSTrackingArea(rect: .zero, options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect], owner: self, userInfo: nil))
    applyStyle()
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize {
    label.sizeToFit()
    return NSSize(width: ceil(label.frame.width) + 18, height: 26)
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    CATransaction.commit()
    label.sizeToFit()
    label.frame = NSRect(x: 9, y: floor((bounds.height - label.frame.height) * 0.5), width: max(20, bounds.width - 18), height: ceil(label.frame.height))
  }

  override func mouseEntered(with event: NSEvent) { isHovered = true; applyStyle() }
  override func mouseExited(with event: NSEvent) { isHovered = false; applyStyle() }
  override func mouseUp(with event: NSEvent) {
    if bounds.contains(convert(event.locationInWindow, from: nil)) {
      onCopyText?(value)
    }
  }

  private func applyStyle() {
    let p = V15LibTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.backgroundColor = (isHovered ? p.iconHoverBg : p.panel).cgColor
    bgLayer.borderColor = (isHovered ? p.accent.withAlphaComponent(0.5) : p.line).cgColor
    CATransaction.commit()
    label.textColor = isHovered ? p.accent : p.ink
  }
}

// MARK: - V15 Cardless Native Inspector (.inspector, no card chrome)

/// Cardless Native Library Inspector strictly matching `lumen-v15-exact-tokens.md` & `README-Lumen-V15.md` §13.1 / §17.3 / §18.3:
/// - Background `var(--a-bg)`, zero card border/radius, `padding: 0`.
/// - Top `48pt` toolbar: `32×32` buttons, `18pt` glyphs, `5pt` gap, `9pt` radius, order `[Preview, Pin, Edit, Delete]`.
/// - Bottom right-aligned compact `88×34` Copy button (`"复制"`) + `Enter` hint; `1.1s` checkmark feedback on real success.
/// - Single source line, minimal necessary metadata (`"未知"` for unknown file size), inline text editing that
///   NEVER mutates non-text binary/file records.
/// - Fixed internal width container during `380ms` collapse so content clips & shifts without text squashing.
final class V15LibraryInspectorView: NSView {
  override var isFlipped: Bool { true }

  private let innerHost = V15FlippedContainerView()

  // Top 48pt toolbar
  private let toolbarView = V15FlippedContainerView()
  private let toolbarLineLayer = CALayer()
  private let typeIconView = NSImageView()
  private let typeLabel = NSTextField(labelWithString: "")
  private let previewButton = V15LibraryIconButton(
    glyph: .eye,
    glyphSize: V15LibTokens.Inspector.toolbarGlyphSize,
    size: NSSize(width: V15LibTokens.Inspector.toolbarButtonSize, height: V15LibTokens.Inspector.toolbarButtonSize),
    cornerRadius: V15LibTokens.Inspector.toolbarButtonRadius,
    tooltip: "完整预览 (Space)"
  )
  private let pinButton = V15LibraryIconButton(
    glyph: .pin,
    glyphSize: V15LibTokens.Inspector.toolbarGlyphSize,
    size: NSSize(width: V15LibTokens.Inspector.toolbarButtonSize, height: V15LibTokens.Inspector.toolbarButtonSize),
    cornerRadius: V15LibTokens.Inspector.toolbarButtonRadius,
    tooltip: "固定 / 取消固定"
  )
  private let editButton = V15LibraryIconButton(
    glyph: .edit,
    glyphSize: V15LibTokens.Inspector.toolbarGlyphSize,
    size: NSSize(width: V15LibTokens.Inspector.toolbarButtonSize, height: V15LibTokens.Inspector.toolbarButtonSize),
    cornerRadius: V15LibTokens.Inspector.toolbarButtonRadius,
    tooltip: "编辑文本"
  )
  private let deleteButton = V15LibraryIconButton(
    glyph: .trash,
    glyphSize: V15LibTokens.Inspector.toolbarGlyphSize,
    size: NSSize(width: V15LibTokens.Inspector.toolbarButtonSize, height: V15LibTokens.Inspector.toolbarButtonSize),
    cornerRadius: V15LibTokens.Inspector.toolbarButtonRadius,
    tooltip: "移除记录 (Delete)",
    isDanger: true
  )

  // Scrollable content body
  private let scrollView = NSScrollView()
  private let contentDoc = V15FlippedContainerView()
  private let captionTitleLabel = NSTextField(wrappingLabelWithString: "")
  private let sourceRow = V15FlippedContainerView()
  private let sourceIconView = NSImageView()
  private let sourceMetaLabel = NSTextField(labelWithString: "")
  private let previewStage = V15FlippedContainerView()
  private let metaGridView = V15FlippedContainerView()

  // Inline text editor
  private let editorContainer = V15FlippedContainerView()
  private let editorScroll = NSScrollView()
  private let editorTextView = NSTextView()
  private let editorSaveButton = NSButton(title: "保存 (⌘↵)", target: nil, action: nil)
  private let editorCancelButton = NSButton(title: "取消", target: nil, action: nil)

  // Multi-select & Empty overlays
  private let statusOverlay = V15FlippedContainerView()
  private let statusIconView = NSImageView()
  private let statusTitleLabel = NSTextField(labelWithString: "")
  private let statusSubLabel = NSTextField(labelWithString: "")
  private let bulkPreviewBtn = NSButton(title: "批量预览", target: nil, action: nil)
  private let bulkPinBtn = NSButton(title: "固定所选", target: nil, action: nil)
  private let bulkDeleteBtn = NSButton(title: "移除所选", target: nil, action: nil)

  // Bottom right-aligned Copy bar
  private let bottomBar = V15FlippedContainerView()
  private let bottomLineLayer = CALayer()
  private let enterKeycapView = V15FlippedContainerView()
  private let enterKeycapLabel = NSTextField(labelWithString: "Enter")
  let copyButton = V15InspectorCopyButton()

  private var currentItem: LumenClipboardItem?
  private var selectedItems: [LumenClipboardItem] = []
  private var isDark = false
  private var showSource = true
  private var isCollapsed = false
  private(set) var isEditingText = false
  private var lockedLayoutWidth: CGFloat = V15LibTokens.Layout.inspectorMinWidth
  private var hydrationToken: Int = 0

  var onPreview: (([LumenClipboardItem]) -> Void)?
  var onTogglePin: (([LumenClipboardItem]) -> Void)?
  var onDelete: (([LumenClipboardItem]) -> Void)?
  var onCopyItem: ((LumenClipboardItem) -> Void)?
  var onMaterializeItem: ((LumenClipboardItem) -> Void)?
  var onCopyRawString: ((String) -> Void)?
  var onSaveEditedText: ((String, String) -> Void)?
  var onToast: ((String) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true
    layer?.masksToBounds = true

    innerHost.wantsLayer = true
    innerHost.layer?.masksToBounds = false
    addSubview(innerHost)

    buildToolbar()
    buildScrollBody()
    buildInlineEditor()
    buildStatusOverlay()
    buildBottomBar()
    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isCollapsed, bounds.width > 12 else { return nil }
    return super.hitTest(point)
  }

  func setLockedLayoutWidth(_ width: CGFloat) {
    lockedLayoutWidth = max(V15LibTokens.Layout.inspectorMinWidth, width)
  }

  override func layout() {
    super.layout()
    let hostW = max(lockedLayoutWidth, bounds.width)
    let h = bounds.height
    innerHost.frame = NSRect(x: 0, y: 0, width: hostW, height: h)

    let topH = V15LibTokens.Inspector.toolbarHeight
    let botH = V15LibTokens.Inspector.bottomBarHeight
    toolbarView.frame = NSRect(x: 0, y: 0, width: hostW, height: topH)
    layoutToolbar(width: hostW, height: topH)

    bottomBar.frame = NSRect(x: 0, y: max(topH, h - botH), width: hostW, height: botH)
    layoutBottomBar(width: hostW, height: botH)

    let midRect = NSRect(x: 0, y: topH, width: hostW, height: max(60, h - topH - botH))
    scrollView.frame = midRect
    statusOverlay.frame = midRect
    layoutStatusOverlay(in: midRect.size)
    layoutContentDocument(width: hostW, minHeight: midRect.height)
  }

  // MARK: Hierarchy Construction

  private func buildToolbar() {
    toolbarView.wantsLayer = true
    toolbarView.layer?.addSublayer(toolbarLineLayer)
    innerHost.addSubview(toolbarView)

    typeIconView.imageScaling = .scaleProportionallyDown
    toolbarView.addSubview(typeIconView)

    typeLabel.font = .systemFont(ofSize: V15LibTokens.Inspector.toolbarTypeFontSize, weight: .semibold)
    typeLabel.lineBreakMode = .byTruncatingTail
    typeLabel.maximumNumberOfLines = 1
    typeLabel.isBordered = false
    typeLabel.drawsBackground = false
    typeLabel.isEditable = false
    typeLabel.isSelectable = false
    toolbarView.addSubview(typeLabel)

    previewButton.onAction = { [weak self] in
      guard let self, !self.selectedItems.isEmpty else { return }
      self.onPreview?(self.selectedItems)
    }
    pinButton.onAction = { [weak self] in
      guard let self, !self.selectedItems.isEmpty else { return }
      self.onTogglePin?(self.selectedItems)
    }
    editButton.onAction = { [weak self] in
      self?.beginInlineEdit()
    }
    deleteButton.onAction = { [weak self] in
      guard let self, !self.selectedItems.isEmpty else { return }
      self.onDelete?(self.selectedItems)
    }

    // Strict left-to-right order: Preview, Pin, Edit, Delete (§13.1)
    toolbarView.addSubview(previewButton)
    toolbarView.addSubview(pinButton)
    toolbarView.addSubview(editButton)
    toolbarView.addSubview(deleteButton)
  }

  private func layoutToolbar(width w: CGFloat, height h: CGFloat) {
    let padH = V15LibTokens.Inspector.toolbarPaddingH
    let gap = V15LibTokens.Inspector.toolbarGap
    let btnS = V15LibTokens.Inspector.toolbarButtonSize
    let cy = h * 0.5

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    toolbarLineLayer.frame = CGRect(x: 0, y: max(0, h - 1), width: w, height: 1)
    CATransaction.commit()

    var rightX = w - padH
    for btn in [deleteButton, editButton, pinButton, previewButton] {
      btn.frame = NSRect(x: rightX - btnS, y: floor(cy - btnS * 0.5), width: btnS, height: btnS)
      rightX -= btnS + gap
    }

    let glyphS = V15LibTokens.Inspector.toolbarTypeGlyphSize
    typeIconView.frame = NSRect(x: padH, y: floor(cy - glyphS * 0.5), width: glyphS, height: glyphS)
    let titleX = padH + glyphS + 8
    typeLabel.frame = NSRect(x: titleX, y: floor(cy - 8), width: max(40, rightX - titleX - 6), height: 16)
  }

  private func buildScrollBody() {
    scrollView.hasVerticalScroller = true
    scrollView.hasHorizontalScroller = false
    scrollView.autohidesScrollers = true
    scrollView.drawsBackground = false
    scrollView.borderType = .noBorder
    scrollView.documentView = contentDoc
    innerHost.addSubview(scrollView)

    captionTitleLabel.font = .systemFont(ofSize: V15LibTokens.Inspector.titleFontSize, weight: .semibold)
    captionTitleLabel.lineBreakMode = .byWordWrapping
    captionTitleLabel.maximumNumberOfLines = 3
    captionTitleLabel.isBordered = false
    captionTitleLabel.drawsBackground = false
    captionTitleLabel.isEditable = false
    captionTitleLabel.isSelectable = true
    contentDoc.addSubview(captionTitleLabel)

    contentDoc.addSubview(sourceRow)
    sourceIconView.imageScaling = .scaleProportionallyUpOrDown
    sourceIconView.wantsLayer = true
    sourceIconView.layer?.cornerRadius = 4
    sourceIconView.layer?.masksToBounds = true
    sourceRow.addSubview(sourceIconView)

    sourceMetaLabel.font = .systemFont(ofSize: V15LibTokens.Inspector.subtitleFontSize, weight: .regular)
    sourceMetaLabel.lineBreakMode = .byTruncatingTail
    sourceMetaLabel.maximumNumberOfLines = 1
    sourceMetaLabel.isBordered = false
    sourceMetaLabel.drawsBackground = false
    sourceMetaLabel.isEditable = false
    sourceMetaLabel.isSelectable = false
    sourceRow.addSubview(sourceMetaLabel)

    contentDoc.addSubview(previewStage)
    contentDoc.addSubview(metaGridView)
  }

  private func buildInlineEditor() {
    editorContainer.wantsLayer = true
    editorContainer.isHidden = true
    contentDoc.addSubview(editorContainer)

    editorScroll.hasVerticalScroller = true
    editorScroll.autohidesScrollers = true
    editorScroll.borderType = .noBorder
    editorScroll.wantsLayer = true
    editorScroll.layer?.cornerRadius = 10
    editorScroll.layer?.borderWidth = 1

    editorTextView.isRichText = false
    editorTextView.isAutomaticQuoteSubstitutionEnabled = false
    editorTextView.isAutomaticDashSubstitutionEnabled = false
    editorTextView.isAutomaticTextReplacementEnabled = false
    editorTextView.textContainerInset = NSSize(width: 10, height: 10)
    editorTextView.isVerticallyResizable = true
    editorTextView.isHorizontallyResizable = false
    editorTextView.autoresizingMask = [.width]
    editorScroll.documentView = editorTextView
    editorContainer.addSubview(editorScroll)

    editorSaveButton.bezelStyle = .rounded
    editorSaveButton.keyEquivalent = "\r"
    editorSaveButton.keyEquivalentModifierMask = [.command]
    editorSaveButton.target = self
    editorSaveButton.action = #selector(handleSaveEdit)
    editorContainer.addSubview(editorSaveButton)

    editorCancelButton.bezelStyle = .rounded
    editorCancelButton.target = self
    editorCancelButton.action = #selector(handleCancelEdit)
    editorContainer.addSubview(editorCancelButton)
  }

  private func buildStatusOverlay() {
    statusOverlay.isHidden = true
    innerHost.addSubview(statusOverlay)

    statusIconView.imageScaling = .scaleProportionallyDown
    statusOverlay.addSubview(statusIconView)

    statusTitleLabel.font = .systemFont(ofSize: 18, weight: .semibold)
    statusTitleLabel.alignment = .center
    statusTitleLabel.isBordered = false
    statusTitleLabel.drawsBackground = false
    statusTitleLabel.isEditable = false
    statusTitleLabel.isSelectable = false
    statusOverlay.addSubview(statusTitleLabel)

    statusSubLabel.font = .systemFont(ofSize: 12, weight: .regular)
    statusSubLabel.alignment = .center
    statusSubLabel.isBordered = false
    statusSubLabel.drawsBackground = false
    statusSubLabel.isEditable = false
    statusSubLabel.isSelectable = false
    statusOverlay.addSubview(statusSubLabel)

    bulkPreviewBtn.bezelStyle = .rounded
    bulkPreviewBtn.target = self
    bulkPreviewBtn.action = #selector(handleBulkPreview)
    statusOverlay.addSubview(bulkPreviewBtn)

    bulkPinBtn.bezelStyle = .rounded
    bulkPinBtn.target = self
    bulkPinBtn.action = #selector(handleBulkPin)
    statusOverlay.addSubview(bulkPinBtn)

    bulkDeleteBtn.bezelStyle = .rounded
    bulkDeleteBtn.target = self
    bulkDeleteBtn.action = #selector(handleBulkDelete)
    statusOverlay.addSubview(bulkDeleteBtn)
  }

  private func layoutStatusOverlay(in size: NSSize) {
    let cx = size.width * 0.5
    let cy = size.height * 0.44
    statusIconView.frame = NSRect(x: cx - 28, y: cy - 64, width: 56, height: 56)
    statusTitleLabel.frame = NSRect(x: 20, y: cy + 4, width: max(40, size.width - 40), height: 26)
    statusSubLabel.frame = NSRect(x: 20, y: cy + 34, width: max(40, size.width - 40), height: 18)

    let showBulk = selectedItems.count > 1
    bulkPreviewBtn.isHidden = !showBulk
    bulkPinBtn.isHidden = !showBulk
    bulkDeleteBtn.isHidden = !showBulk
    if showBulk {
      let btnW: CGFloat = 86
      let gap: CGFloat = 8
      let totalW = btnW * 3 + gap * 2
      let startX = floor(cx - totalW * 0.5)
      let y = cy + 68
      bulkPreviewBtn.frame = NSRect(x: startX, y: y, width: btnW, height: 28)
      bulkPinBtn.frame = NSRect(x: startX + btnW + gap, y: y, width: btnW, height: 28)
      bulkDeleteBtn.frame = NSRect(x: startX + (btnW + gap) * 2, y: y, width: btnW, height: 28)
    }
  }

  private func buildBottomBar() {
    bottomBar.wantsLayer = true
    bottomBar.layer?.addSublayer(bottomLineLayer)
    innerHost.addSubview(bottomBar)

    enterKeycapView.wantsLayer = true
    enterKeycapView.layer?.cornerRadius = 5
    enterKeycapView.layer?.borderWidth = 1
    bottomBar.addSubview(enterKeycapView)

    enterKeycapLabel.font = .systemFont(ofSize: 10.5, weight: .regular)
    enterKeycapLabel.alignment = .center
    enterKeycapLabel.isBordered = false
    enterKeycapLabel.drawsBackground = false
    enterKeycapLabel.isEditable = false
    enterKeycapLabel.isSelectable = false
    enterKeycapView.addSubview(enterKeycapLabel)

    copyButton.onCopy = { [weak self] in
      guard let self, let item = self.currentItem else { return }
      self.onCopyItem?(item)
    }
    bottomBar.addSubview(copyButton)
  }

  private func layoutBottomBar(width w: CGFloat, height h: CGFloat) {
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bottomLineLayer.frame = CGRect(x: 0, y: 0, width: w, height: 1)
    CATransaction.commit()

    // Source: `paste-lumen-v15.html` line 112 `.native-bottom { padding: 12px 18px 13px; min-height: 56px }`
    let padRight: CGFloat = 18
    let copySize = copyButton.intrinsicContentSize
    let cy = h * 0.5
    copyButton.frame = NSRect(
      x: w - padRight - copySize.width,
      y: floor(cy - copySize.height * 0.5),
      width: copySize.width,
      height: copySize.height
    )

    enterKeycapLabel.sizeToFit()
    let capW = ceil(enterKeycapLabel.frame.width) + 12
    let capH: CGFloat = 20
    enterKeycapView.frame = NSRect(
      x: copyButton.frame.minX - 10 - capW,
      y: floor(cy - capH * 0.5),
      width: capW,
      height: capH
    )
    enterKeycapLabel.frame = NSRect(
      x: 6,
      y: floor((capH - enterKeycapLabel.frame.height) * 0.5),
      width: ceil(enterKeycapLabel.frame.width),
      height: ceil(enterKeycapLabel.frame.height)
    )
  }

  // MARK: Data Binding

  func updateSelection(_ items: [LumenClipboardItem], isDark: Bool, showSource: Bool) {
    let previousID = currentItem?.id
    self.selectedItems = items
    self.isDark = isDark
    self.showSource = showSource

    if items.count != 1 {
      cancelInlineEditIfNeeded()
      currentItem = nil
      copyButton.resetImmediate()
      renderNonSingleState(items: items)
      return
    }

    let item = items[0]
    let itemChanged = item.id != previousID
    if itemChanged {
      cancelInlineEditIfNeeded()
      copyButton.resetImmediate()
    }
    currentItem = item
    renderSingleItem(item, hydrateIfNeeded: itemChanged)
  }

  func reclaimIdleMemory() {
    guard window?.isVisible != true else { return }
    hydrationToken += 1
    updateSelection([], isDark: isDark, showSource: showSource)
    editorTextView.string = ""
    editorTextView.undoManager?.removeAllActions()
    captionTitleLabel.stringValue = ""
    sourceMetaLabel.stringValue = ""
    sourceIconView.image = nil
    for view in previewStage.subviews { view.removeFromSuperview() }
    for view in metaGridView.subviews { view.removeFromSuperview() }
  }

  private func renderNonSingleState(items: [LumenClipboardItem]) {
    let p = V15LibTokens.palette(isDark: isDark)
    scrollView.isHidden = true
    statusOverlay.isHidden = false

    let hasSelection = !items.isEmpty
    previewButton.setGlyph(.eye)
    previewButton.setEnabled(hasSelection)
    pinButton.setEnabled(hasSelection)
    pinButton.setActive(hasSelection && items.allSatisfy(\.pinned), animated: false)
    editButton.setEnabled(false)
    deleteButton.setEnabled(hasSelection)
    copyButton.setEnabled(false)
    enterKeycapView.isHidden = true

    if items.isEmpty {
      typeIconView.image = V15LibraryGlyphs.image(.allItems, size: 17, color: p.muted, strokeWidth: 1.5)
      typeLabel.stringValue = "未选择记录"
      statusIconView.image = V15LibraryGlyphs.image(.allItems, size: 52, color: p.muted.withAlphaComponent(0.45), strokeWidth: 1.1)
      statusTitleLabel.stringValue = "选择一条记录以查看详情"
      statusSubLabel.stringValue = "支持 ↑↓ 导航、Space 完整预览、Enter 复制"
    } else {
      typeIconView.image = V15LibraryGlyphs.image(.allItems, size: 17, color: p.accent, strokeWidth: 1.65)
      typeLabel.stringValue = "已选择 \(items.count) 项"
      statusIconView.image = V15LibraryGlyphs.image(.allItems, size: 54, color: p.accent.withAlphaComponent(0.85), strokeWidth: 1.2)
      statusTitleLabel.stringValue = "已选择 \(items.count) 条记录"
      statusSubLabel.stringValue = "可批量预览、固定或移除（不删除原文件）"
      bulkPinBtn.title = items.allSatisfy(\.pinned) ? "取消固定" : "固定所选"
    }
    needsLayout = true
  }

  private func renderSingleItem(_ item: LumenClipboardItem, hydrateIfNeeded: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let identity = item.contentIdentity

    scrollView.isHidden = false
    statusOverlay.isHidden = true

    typeIconView.image = V15Glyphs.identityImage(for: identity, size: V15LibTokens.Inspector.toolbarTypeGlyphSize, isDark: isDark)
    typeLabel.stringValue = identity.displayName
    typeLabel.textColor = p.ink

    previewButton.setGlyph(.eye)
    previewButton.setEnabled(true)
    pinButton.setEnabled(true)
    pinButton.setActive(item.pinned, animated: false)
    pinButton.setTooltip(item.pinned ? "取消固定" : "固定记录")

    // §6 / §13.1: Text-editable items only; non-text binary/file items keep Edit disabled so original data is never damaged
    let editable = isTextEditable(item)
    editButton.setEnabled(editable)
    editButton.setTooltip(editable ? "编辑文本" : "非文本记录不可直接编辑（保留原始数据）")
    deleteButton.setEnabled(true)
    copyButton.setEnabled(true)
    enterKeycapView.isHidden = false

    captionTitleLabel.stringValue = item.displayTitle
    captionTitleLabel.textColor = p.ink

    // Single source & time line (§5.1: source appears ONLY ONCE in Inspector)
    if showSource {
      sourceIconView.isHidden = false
      if let appIcon = LumenSourceAppIconCache.shared.icon(for: item, size: 16) {
        sourceIconView.image = appIcon
        sourceIconView.layer?.cornerRadius = 0
        sourceIconView.layer?.backgroundColor = NSColor.clear.cgColor
      } else {
        sourceIconView.image = V15Glyphs.actionImage(.more, size: 11, color: p.muted, strokeWidth: 1.7)
        sourceIconView.layer?.cornerRadius = 4
        sourceIconView.layer?.backgroundColor = p.panel.cgColor
      }
      sourceMetaLabel.stringValue = "\(item.sourceLabel) · \(item.relativeTime)"
    } else {
      sourceIconView.isHidden = true
      sourceMetaLabel.stringValue = item.relativeTime
    }
    sourceMetaLabel.textColor = p.secondaryText

    rebuildPreviewStage(for: item, identity: identity, palette: p)
    rebuildMetadataGrid(for: item, identity: identity, palette: p)

    if hydrateIfNeeded && (item.text == nil || item.kind == "image") {
      hydrateItemAsync(item)
    }

    needsLayout = true
  }

  private func isTextEditable(_ item: LumenClipboardItem) -> Bool {
    item.kind == "text" || item.kind == "link"
  }

  private func hydrateItemAsync(_ item: LumenClipboardItem) {
    hydrationToken += 1
    let token = hydrationToken
    let id = item.id

    if item.kind == "image" {
      if LumenPreviewCache.shared.image(for: "clip:\(id)") == nil {
        LumenClipboardStore.shared.api.fetchItemContent(id: id) { [weak self] result in
          guard let self, self.hydrationToken == token, self.currentItem?.id == id else { return }
          if case .success(let (data, _)) = result, let img = NSImage(data: data) {
            LumenPreviewCache.shared.storeImage(img, for: "clip:\(id)")
            self.renderSingleItem(self.currentItem ?? item, hydrateIfNeeded: false)
          }
        }
      }
      return
    }

    LumenClipboardStore.shared.hydrateItemDetail(id: id) { [weak self] detailed in
      guard let self, let detailed, self.hydrationToken == token, self.currentItem?.id == id else { return }
      self.currentItem = detailed
      self.renderSingleItem(detailed, hydrateIfNeeded: false)
    }
  }

  // MARK: Rich Preview Stage

  private func rebuildPreviewStage(for item: LumenClipboardItem, identity: LumenContentIdentity, palette p: V15LibTokens.Palette) {
    for sub in previewStage.subviews {
      sub.removeFromSuperview()
    }
    previewStage.isHidden = isEditingText
    editorContainer.isHidden = !isEditingText

    let stageW = max(240, max(lockedLayoutWidth, bounds.width) - V15LibTokens.Inspector.contentPaddingH * 2)

    if identity.family == .color, let color = LumenColorMath.parseAnyColor(item.effectiveText) {
      let swatch = V15FlippedContainerView(frame: NSRect(x: 0, y: 0, width: stageW, height: 118))
      swatch.autoresizingMask = [.width]
      swatch.wantsLayer = true
      swatch.layer?.backgroundColor = color.cgColor
      swatch.layer?.cornerRadius = 11
      swatch.layer?.borderWidth = 1
      swatch.layer?.borderColor = p.line.cgColor
      previewStage.addSubview(swatch)

      let hexStr = LumenColorMath.hexString(from: color)
      let rgbStr = LumenColorMath.rgbString(from: color)
      let hslStr = LumenColorMath.hslString(from: color)
      let chipsData = [("HEX", hexStr), ("RGB", rgbStr), ("HSL", hslStr)]

      var cx: CGFloat = 0
      var cy: CGFloat = 128
      for (k, v) in chipsData {
        let chip = V15ColorFormatChip(title: k, value: v, isDark: isDark)
        chip.onCopyText = { [weak self] raw in
          self?.onCopyRawString?(raw)
        }
        let sz = chip.intrinsicContentSize
        if cx > 0 && cx + sz.width > stageW {
          cx = 0
          cy += sz.height + 6
        }
        chip.frame = NSRect(x: cx, y: cy, width: min(stageW, sz.width), height: sz.height)
        previewStage.addSubview(chip)
        cx += sz.width + 6
      }
      previewStage.frame = NSRect(x: 0, y: 0, width: stageW, height: cy + 32)
      return
    }

    if identity.family == .image {
      let well = V15FlippedContainerView(frame: NSRect(x: 0, y: 0, width: stageW, height: 220))
      well.autoresizingMask = [.width]
      well.wantsLayer = true
      well.layer?.backgroundColor = p.previewWellBg.cgColor
      well.layer?.cornerRadius = 11
      well.layer?.borderWidth = 1
      well.layer?.borderColor = p.line.cgColor
      well.layer?.masksToBounds = true

      if let img = LumenPreviewCache.shared.image(for: "clip:\(item.id)") ?? item.decodedThumbnailImage() {
        let iv = NSImageView(frame: well.bounds.insetBy(dx: 8, dy: 8))
        iv.image = img
        iv.imageScaling = .scaleProportionallyDown
        iv.autoresizingMask = [.width, .height]
        well.addSubview(iv)
      } else if let path = item.primaryFilePath, FileManager.default.fileExists(atPath: path) {
        let placeholder = NSTextField(labelWithString: "正在加载图片预览…")
        placeholder.font = .systemFont(ofSize: 12)
        placeholder.textColor = p.muted
        placeholder.alignment = .center
        placeholder.frame = NSRect(x: 16, y: 100, width: stageW - 32, height: 20)
        well.addSubview(placeholder)

        let token = hydrationToken
        let targetID = item.id
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
          let img = NSImage(contentsOfFile: path)
          DispatchQueue.main.async {
            guard let self, self.hydrationToken == token, self.currentItem?.id == targetID else { return }
            if let img {
              LumenPreviewCache.shared.storeImage(img, for: "clip:\(targetID)")
              placeholder.removeFromSuperview()
              let iv = NSImageView(frame: well.bounds.insetBy(dx: 8, dy: 8))
              iv.image = img
              iv.imageScaling = .scaleProportionallyDown
              iv.autoresizingMask = [.width, .height]
              well.addSubview(iv)
            } else {
              placeholder.stringValue = "无法读取该图片文件"
            }
          }
        }
      } else {
        let placeholder = NSTextField(labelWithString: "正在加载图片预览…")
        placeholder.font = .systemFont(ofSize: 12)
        placeholder.textColor = p.muted
        placeholder.alignment = .center
        placeholder.frame = NSRect(x: 16, y: 100, width: stageW - 32, height: 20)
        well.addSubview(placeholder)
      }
      previewStage.addSubview(well)
      previewStage.frame = NSRect(x: 0, y: 0, width: stageW, height: 220)
      return
    }

    if identity.family == .code {
      let codeScroll = NSScrollView(frame: NSRect(x: 0, y: 0, width: stageW, height: 240))
      codeScroll.autoresizingMask = [.width]
      codeScroll.hasVerticalScroller = true
      codeScroll.hasHorizontalScroller = true
      codeScroll.autohidesScrollers = true
      codeScroll.drawsBackground = true
      codeScroll.backgroundColor = p.codeWellBg
      codeScroll.borderType = .noBorder
      codeScroll.wantsLayer = true
      codeScroll.layer?.cornerRadius = 11

      let tv = NSTextView(frame: NSRect(x: 0, y: 0, width: stageW, height: 240))
      tv.isEditable = false
      tv.isSelectable = true
      tv.drawsBackground = true
      tv.backgroundColor = p.codeWellBg
      tv.textContainerInset = NSSize(width: 12, height: 12)
      tv.isVerticallyResizable = true
      tv.isHorizontallyResizable = true
      tv.textContainer?.widthTracksTextView = false
      tv.textContainer?.containerSize = NSSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
      let langID = identity.language ?? "unknown"
      let initialCode = item.effectiveText
      if item.kind == "file", initialCode.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
         let path = item.primaryFilePath, FileManager.default.fileExists(atPath: path) {
        let cacheKey = "v15inspectorcode:\(path)"
        if let cached = LumenPreviewCache.shared.text(for: cacheKey) {
          tv.textStorage?.setAttributedString(V15LibraryCodeHighlighter.attributedCode(
            raw: cached,
            language: langID,
            fontSize: V15LibTokens.Inspector.codeFontSize,
            lineHeightMultiple: V15LibTokens.Inspector.codeLineHeightMultiple,
            showLineNumbers: true
          ))
        } else {
          let token = hydrationToken
          let targetID = item.id
          DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            guard let handle = FileHandle(forReadingAtPath: path) else { return }
            defer { try? handle.close() }
            let chunk = handle.readData(ofLength: 65_536)
            guard let loaded = String(data: chunk, encoding: .utf8), !loaded.isEmpty else { return }
            DispatchQueue.main.async {
              guard let self, self.hydrationToken == token, self.currentItem?.id == targetID else { return }
              LumenPreviewCache.shared.storeText(loaded, for: cacheKey)
              tv.textStorage?.setAttributedString(V15LibraryCodeHighlighter.attributedCode(
                raw: loaded,
                language: langID,
                fontSize: V15LibTokens.Inspector.codeFontSize,
                lineHeightMultiple: V15LibTokens.Inspector.codeLineHeightMultiple,
                showLineNumbers: true
              ))
            }
          }
        }
      } else {
        let attr = V15LibraryCodeHighlighter.attributedCode(
          raw: initialCode,
          language: langID,
          fontSize: V15LibTokens.Inspector.codeFontSize,
          lineHeightMultiple: V15LibTokens.Inspector.codeLineHeightMultiple,
          showLineNumbers: true
        )
        tv.textStorage?.setAttributedString(attr)
      }
      codeScroll.documentView = tv
      previewStage.addSubview(codeScroll)
      previewStage.frame = NSRect(x: 0, y: 0, width: stageW, height: 240)
      return
    }

    if identity.family == .link {
      let urlStr = item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines)
      let box = V15FlippedContainerView(frame: NSRect(x: 0, y: 0, width: stageW, height: 96))
      box.autoresizingMask = [.width]
      box.wantsLayer = true
      box.layer?.backgroundColor = p.previewWellBg.cgColor
      box.layer?.cornerRadius = 11
      box.layer?.borderWidth = 1
      box.layer?.borderColor = p.line.cgColor

      let urlLabel = NSTextField(wrappingLabelWithString: urlStr)
      urlLabel.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
      urlLabel.textColor = p.accent
      urlLabel.isSelectable = true
      urlLabel.frame = NSRect(x: 12, y: 12, width: stageW - 24, height: 44)
      box.addSubview(urlLabel)

      let openBtn = NSButton(title: "在浏览器打开", target: self, action: #selector(handleOpenExternalURL))
      openBtn.bezelStyle = .rounded
      openBtn.controlSize = .small
      openBtn.frame = NSRect(x: 12, y: 62, width: 104, height: 24)
      box.addSubview(openBtn)

      previewStage.addSubview(box)
      previewStage.frame = NSRect(x: 0, y: 0, width: stageW, height: 96)
      return
    }

    if item.kind == "file" {
      var y: CGFloat = 0
      // Real first-page PDF thumbnail if local PDF exists (§7)
      if identity.subtype == "pdf", let path = item.primaryFilePath, FileManager.default.fileExists(atPath: path) {
        let thumbKey = "v15libpdf:\(path)"
        let thumbImg: NSImage?
        if let cached = LumenPreviewCache.shared.image(for: thumbKey) {
          thumbImg = cached
        } else if let doc = PDFDocument(url: URL(fileURLWithPath: path)), let page = doc.page(at: 0) {
          let rendered = page.thumbnail(of: NSSize(width: 360, height: 480), for: .mediaBox)
          LumenPreviewCache.shared.storeImage(rendered, for: thumbKey)
          thumbImg = rendered
        } else {
          thumbImg = nil
        }
        if let thumbImg {
          let pdfWell = V15FlippedContainerView(frame: NSRect(x: 0, y: y, width: stageW, height: 210))
          pdfWell.autoresizingMask = [.width]
          pdfWell.wantsLayer = true
          pdfWell.layer?.backgroundColor = p.previewWellBg.cgColor
          pdfWell.layer?.cornerRadius = 11
          let iv = NSImageView(frame: pdfWell.bounds.insetBy(dx: 10, dy: 10))
          iv.image = thumbImg
          iv.imageScaling = .scaleProportionallyDown
          pdfWell.addSubview(iv)
          previewStage.addSubview(pdfWell)
          y += 220
        }
      }

      let listWell = V15FlippedContainerView()
      listWell.autoresizingMask = [.width]
      listWell.wantsLayer = true
      listWell.layer?.backgroundColor = p.previewWellBg.cgColor
      listWell.layer?.cornerRadius = 11
      listWell.layer?.borderWidth = 1
      listWell.layer?.borderColor = p.line.cgColor

      var rowY: CGFloat = 10
      let isRemoteStub = !item.materialized
      let shownFiles = Array(item.files.prefix(8))
      for path in shownFiles {
        let memberId = LumenContentIdentityRegistry.shared.identity(forFilePath: path)
        let iv = NSImageView(frame: NSRect(x: 12, y: rowY + 2, width: 16, height: 16))
        iv.image = V15Glyphs.identityImage(for: memberId, size: 16, isDark: isDark)
        listWell.addSubview(iv)

        let nameStr = LumenFormatters.crossPlatformFileName(path)
        if isRemoteStub {
          let lbl = NSTextField(labelWithString: "\(nameStr)（远端文件 · 待拉取）")
          lbl.font = .systemFont(ofSize: 12, weight: .medium)
          lbl.textColor = p.accent
          lbl.lineBreakMode = .byTruncatingMiddle
          lbl.toolTip = path
          lbl.frame = NSRect(x: 34, y: rowY + 1, width: max(60, stageW - 46), height: 17)
          listWell.addSubview(lbl)
          rowY += 20

          let pathLbl = NSTextField(labelWithString: "来源路径：\(path)")
          pathLbl.font = .monospacedSystemFont(ofSize: 10.5, weight: .regular)
          pathLbl.textColor = p.muted
          pathLbl.lineBreakMode = .byTruncatingMiddle
          pathLbl.toolTip = path
          pathLbl.frame = NSRect(x: 34, y: rowY, width: max(60, stageW - 46), height: 15)
          listWell.addSubview(pathLbl)
          rowY += 20
        } else {
          let exists = FileManager.default.fileExists(atPath: path)
          let lbl = NSTextField(labelWithString: exists ? nameStr : "\(nameStr)（本地文件已移动或缺失）")
          lbl.font = .systemFont(ofSize: 12, weight: .regular)
          lbl.textColor = exists ? p.ink : p.danger
          lbl.lineBreakMode = .byTruncatingMiddle
          lbl.toolTip = path
          lbl.frame = NSRect(x: 34, y: rowY + 2, width: max(60, stageW - 46), height: 17)
          listWell.addSubview(lbl)
          rowY += 24
        }
      }
      if isRemoteStub {
        let pullBtn = NSButton(title: "通过 Lumen 拉取到本地", target: self, action: #selector(handleMaterializeCurrentItem))
        pullBtn.bezelStyle = .rounded
        pullBtn.controlSize = .small
        pullBtn.frame = NSRect(x: 34, y: rowY + 2, width: 156, height: 24)
        listWell.addSubview(pullBtn)
        rowY += 30
      }
      if item.files.count > shownFiles.count {
        let more = NSTextField(labelWithString: "其余 \(item.files.count - shownFiles.count) 项，按 Space 在 Quick Look 查看全部")
        more.font = .systemFont(ofSize: 11)
        more.textColor = p.muted
        more.frame = NSRect(x: 12, y: rowY + 2, width: max(60, stageW - 24), height: 16)
        listWell.addSubview(more)
        rowY += 22
      }
      let wellH = max(44, rowY + 8)
      listWell.frame = NSRect(x: 0, y: y, width: stageW, height: wellH)
      previewStage.addSubview(listWell)
      previewStage.frame = NSRect(x: 0, y: 0, width: stageW, height: y + wellH)
      return
    }

    // Default text preview (selectable, scrollable, preserves line breaks)
    let textScroll = NSScrollView(frame: NSRect(x: 0, y: 0, width: stageW, height: 220))
    textScroll.autoresizingMask = [.width]
    textScroll.hasVerticalScroller = true
    textScroll.autohidesScrollers = true
    textScroll.drawsBackground = true
    textScroll.backgroundColor = p.previewWellBg
    textScroll.borderType = .noBorder
    textScroll.wantsLayer = true
    textScroll.layer?.cornerRadius = 11

    let para = NSMutableParagraphStyle()
    para.lineHeightMultiple = 1.52

    let tv = NSTextView(frame: NSRect(x: 0, y: 0, width: stageW, height: 220))
    tv.isEditable = false
    tv.isSelectable = true
    tv.drawsBackground = true
    tv.backgroundColor = p.previewWellBg
    tv.textContainerInset = NSSize(width: 12, height: 12)
    tv.isVerticallyResizable = true
    tv.isHorizontallyResizable = false
    tv.autoresizingMask = [.width]
    tv.textStorage?.setAttributedString(NSAttributedString(
      string: item.effectiveText,
      attributes: [
        .font: NSFont.systemFont(ofSize: V15LibTokens.Inspector.bodyTextFontSize, weight: .regular),
        .foregroundColor: p.ink,
        .paragraphStyle: para
      ]
    ))
    textScroll.documentView = tv
    previewStage.addSubview(textScroll)
    previewStage.frame = NSRect(x: 0, y: 0, width: stageW, height: 220)
  }

  // MARK: Minimal Necessary Metadata Grid (§13.1: No duplicate type/pinned/source, unknown size -> "未知")

  private func rebuildMetadataGrid(for item: LumenClipboardItem, identity: LumenContentIdentity, palette p: V15LibTokens.Palette) {
    for sub in metaGridView.subviews {
      sub.removeFromSuperview()
    }

    var pairs: [(String, String)] = []
    // Size (strictly "未知" when unknown; never file path byte length)
    let sizeText = item.formattedSize.isEmpty ? "未知" : item.formattedSize
    pairs.append(("大小", sizeText))

    switch identity.family {
    case .image:
      if item.width > 0 && item.height > 0 {
        pairs.append(("尺寸", "\(item.width)×\(item.height)"))
      }
    case .code:
      // Type/language is already shown in the Inspector toolbar header (§13.1: do not repeat in metadata).
      let raw = item.effectiveText.replacingOccurrences(of: "\r\n", with: "\n")
      if !raw.isEmpty {
        let lines = max(1, raw.split(separator: "\n", omittingEmptySubsequences: false).count)
        pairs.append(("统计", "\(lines) 行 · \(raw.count) 字符"))
      }
    case .text:
      let raw = item.effectiveText.replacingOccurrences(of: "\r\n", with: "\n")
      let lines = max(1, raw.split(separator: "\n", omittingEmptySubsequences: false).count)
      pairs.append(("统计", "\(lines) 行 · \(raw.count) 字符"))
    case .collection:
      pairs.append(("条目", "\(item.files.count) 项"))
    default:
      if !item.mime.isEmpty {
        pairs.append(("格式", item.mime))
      }
    }

    let df = DateFormatter()
    df.locale = Locale(identifier: "zh_CN")
    df.dateFormat = "yyyy/MM/dd HH:mm"
    pairs.append(("时间", df.string(from: item.timestampDate)))

    if let dev = item.sourceDeviceLabel, !dev.isEmpty {
      pairs.append(("来源设备", dev))
    }

    let gridW = max(240, max(lockedLayoutWidth, bounds.width) - V15LibTokens.Inspector.contentPaddingH * 2)
    let colW = floor((gridW - 16) * 0.5)
    var maxY: CGFloat = 0

    for (idx, (k, v)) in pairs.enumerated() {
      let col = idx % 2
      let row = idx / 2
      let x = CGFloat(col) * (colW + 16)
      let y = CGFloat(row) * 44

      let kLabel = NSTextField(labelWithString: k)
      kLabel.font = .systemFont(ofSize: V15LibTokens.Inspector.metaLabelFontSize, weight: .regular)
      kLabel.textColor = p.muted
      kLabel.frame = NSRect(x: x, y: y, width: colW, height: 14)
      metaGridView.addSubview(kLabel)

      let vLabel = NSTextField(labelWithString: v)
      vLabel.font = .monospacedDigitSystemFont(ofSize: V15LibTokens.Inspector.metaValueFontSize, weight: .medium)
      vLabel.textColor = p.ink
      vLabel.lineBreakMode = .byTruncatingMiddle
      vLabel.frame = NSRect(x: x, y: y + 17, width: colW, height: 17)
      metaGridView.addSubview(vLabel)

      maxY = max(maxY, y + 40)
    }

    metaGridView.frame = NSRect(x: 0, y: 0, width: gridW, height: maxY)
  }

  private func layoutContentDocument(width w: CGFloat, minHeight: CGFloat) {
    let padH = V15LibTokens.Inspector.contentPaddingH
    let innerW = max(220, w - padH * 2)
    var y: CGFloat = 17

    captionTitleLabel.preferredMaxLayoutWidth = innerW
    let titleSize = captionTitleLabel.sizeThatFits(NSSize(width: innerW, height: 96))
    let titleH = max(24, ceil(titleSize.height))
    captionTitleLabel.frame = NSRect(x: padH, y: y, width: innerW, height: titleH)
    y += titleH + 7

    sourceRow.frame = NSRect(x: padH, y: y, width: innerW, height: 18)
    if showSource && !sourceIconView.isHidden {
      sourceIconView.frame = NSRect(x: 0, y: 1, width: 15, height: 15)
      sourceMetaLabel.frame = NSRect(x: 21, y: 1, width: max(40, innerW - 21), height: 16)
    } else {
      sourceMetaLabel.frame = NSRect(x: 0, y: 1, width: innerW, height: 16)
    }
    y += 18 + 16

    if isEditingText {
      let editorH: CGFloat = 240
      editorContainer.frame = NSRect(x: padH, y: y, width: innerW, height: editorH + 38)
      editorScroll.frame = NSRect(x: 0, y: 0, width: innerW, height: editorH)
      editorSaveButton.frame = NSRect(x: innerW - 98, y: editorH + 8, width: 98, height: 28)
      editorCancelButton.frame = NSRect(x: innerW - 170, y: editorH + 8, width: 64, height: 28)
      y += editorContainer.frame.height + 16
    } else {
      let stageH = max(44, previewStage.frame.height)
      previewStage.frame = NSRect(x: padH, y: y, width: innerW, height: stageH)
      y += stageH + 18
    }

    let metaH = metaGridView.frame.height
    metaGridView.frame = NSRect(x: padH, y: y, width: innerW, height: metaH)
    let colW = floor((innerW - 16) * 0.5)
    let subs = metaGridView.subviews
    var pairIdx = 0
    while pairIdx * 2 + 1 < subs.count {
      let col = pairIdx % 2
      let row = pairIdx / 2
      let x = CGFloat(col) * (colW + 16)
      let rowY = CGFloat(row) * 44
      subs[pairIdx * 2].frame = NSRect(x: x, y: rowY, width: colW, height: 14)
      subs[pairIdx * 2 + 1].frame = NSRect(x: x, y: rowY + 17, width: colW, height: 17)
      pairIdx += 1
    }
    y += metaH + 20

    contentDoc.frame = NSRect(x: 0, y: 0, width: w, height: max(minHeight, y))
  }

  // MARK: Inline Text Editor Actions

  func beginInlineEdit() {
    guard let item = currentItem, isTextEditable(item) else {
      onToast?("非文本记录不支持直接编辑，已保护原始数据")
      return
    }
    let p = V15LibTokens.palette(isDark: isDark)
    isEditingText = true
    previewStage.isHidden = true
    editorContainer.isHidden = false
    editorScroll.layer?.borderColor = p.accent.withAlphaComponent(0.55).cgColor
    editorTextView.backgroundColor = p.panel
    editorTextView.textColor = p.ink
    editorTextView.insertionPointColor = p.accent
    editorTextView.font = item.contentIdentity.family == .code
      ? NSFont.monospacedSystemFont(ofSize: 12.5, weight: .regular)
      : NSFont.systemFont(ofSize: 13, weight: .regular)
    editorTextView.string = item.effectiveText
    needsLayout = true
    layoutSubtreeIfNeeded()
    window?.makeFirstResponder(editorTextView)
  }

  func cancelInlineEditIfNeeded() {
    guard isEditingText else { return }
    isEditingText = false
    editorContainer.isHidden = true
    previewStage.isHidden = false
    needsLayout = true
  }

  @objc private func handleSaveEdit() {
    guard let item = currentItem, isEditingText else { return }
    let nextText = editorTextView.string
    guard !nextText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
      onToast?("内容不能为空")
      return
    }
    isEditingText = false
    editorContainer.isHidden = true
    previewStage.isHidden = false
    onSaveEditedText?(item.id, nextText)
  }

  @objc private func handleCancelEdit() {
    cancelInlineEditIfNeeded()
  }

  @objc private func handleMaterializeCurrentItem() {
    guard let item = currentItem else { return }
    onMaterializeItem?(item)
  }

  @objc private func handleOpenExternalURL() {
    guard let item = currentItem else { return }
    let raw = item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines)
    guard let url = URL(string: raw),
          let scheme = url.scheme?.lowercased(),
          scheme == "http" || scheme == "https" else {
      onToast?("无效的 HTTP/HTTPS 链接")
      return
    }
    NSWorkspace.shared.open(url)
  }

  @objc private func handleBulkPreview() {
    guard !selectedItems.isEmpty else { return }
    onPreview?(selectedItems)
  }

  @objc private func handleBulkPin() {
    guard !selectedItems.isEmpty else { return }
    onTogglePin?(selectedItems)
  }

  @objc private func handleBulkDelete() {
    guard !selectedItems.isEmpty else { return }
    onDelete?(selectedItems)
  }

  // MARK: Collapse Presentation & Theme

  /// Smooth visual progress during `380ms` continuous collapse (`1.0` = open, `0.0` = collapsed).
  func setCollapsePresentation(progress: CGFloat) {
    let clamped = max(0, min(1, progress))
    let shiftX = (1.0 - clamped) * V15LibTokens.Layout.paneCollapseShiftX
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    innerHost.layer?.opacity = Float(clamped)
    innerHost.layer?.transform = CATransform3DMakeTranslation(shiftX, 0, 0)
    CATransaction.commit()
  }

  /// Removes Inspector controls from focus/accessibility when collapsed (§17.3).
  func setCollapsedAccessibility(_ collapsed: Bool) {
    isCollapsed = collapsed
    setAccessibilityExpanded(!collapsed)
    let active = !collapsed && !selectedItems.isEmpty
    previewButton.setEnabled(active)
    pinButton.setEnabled(active)
    editButton.setEnabled(active && (currentItem.map(isTextEditable) ?? false))
    deleteButton.setEnabled(active)
    copyButton.setEnabled(!collapsed && currentItem != nil)
    if collapsed {
      cancelInlineEditIfNeeded()
    }
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    layer?.backgroundColor = p.bg.cgColor
    toolbarLineLayer.backgroundColor = p.line.cgColor
    bottomLineLayer.backgroundColor = p.line.cgColor
    enterKeycapView.layer?.borderColor = p.line.cgColor
    CATransaction.commit()

    enterKeycapLabel.textColor = p.secondaryText
    statusTitleLabel.textColor = p.ink
    statusSubLabel.textColor = p.muted

    previewButton.applyTheme(isDark: isDark)
    pinButton.applyTheme(isDark: isDark)
    editButton.applyTheme(isDark: isDark)
    deleteButton.applyTheme(isDark: isDark)

    if let item = currentItem {
      renderSingleItem(item, hydrateIfNeeded: false)
    } else {
      renderNonSingleState(items: selectedItems)
    }
  }
}
