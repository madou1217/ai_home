import AppKit
import CoreGraphics
import Foundation
import QuartzCore

// MARK: - V15 Library Search Input Box (.search)

/// Search input matching `paste-lumen-v15.html` `.search`:
/// `background: var(--surface); border: 1px solid var(--line); border-radius: 10px;`
/// `padding: 9px 11px; width: 218px; gap: 8px; icon: #8292aa; placeholder: "搜索剪贴板…";`
/// right `<kbd>/</kbd>` (`#8a98ad` on `#edf1f7`, dark `#a2b3cf` on `#2b3a51`).
private final class V15LibrarySearchBox: NSView, NSTextFieldDelegate {
  override var isFlipped: Bool { true }

  private let bgLayer = CALayer()
  private let focusRingLayer = CALayer()
  private let iconView = NSImageView()
  let textField = NSTextField()
  private let clearButton = V15LibraryIconButton(
    glyph: .close,
    glyphSize: 12,
    size: NSSize(width: 20, height: 20),
    cornerRadius: 5,
    tooltip: "清除搜索"
  )
  private let kbdPill = V15FlippedContainerView()
  private let kbdLabel = NSTextField(labelWithString: "/")

  private var isDark = false
  private var isFocused = false

  var onQueryChanged: ((String) -> Void)?
  var onEscapePressed: (() -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(
      x: 0,
      y: 0,
      width: V15LibTokens.Toolbar.searchWidth,
      height: V15LibTokens.Toolbar.searchHeight
    ))
    wantsLayer = true
    layer?.masksToBounds = false

    focusRingLayer.cornerRadius = V15LibTokens.Toolbar.searchCornerRadius + 2
    focusRingLayer.borderWidth = 2
    focusRingLayer.borderColor = V15LibTokens.Toolbar.searchFocusRing.cgColor
    focusRingLayer.backgroundColor = NSColor.clear.cgColor
    focusRingLayer.opacity = 0
    layer?.addSublayer(focusRingLayer)

    bgLayer.cornerRadius = V15LibTokens.Toolbar.searchCornerRadius
    bgLayer.borderWidth = 1
    layer?.addSublayer(bgLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    textField.isBordered = false
    textField.drawsBackground = false
    textField.focusRingType = .none
    textField.font = .systemFont(ofSize: 12, weight: .regular)
    textField.placeholderString = "搜索剪贴板…"
    textField.lineBreakMode = .byTruncatingTail
    textField.usesSingleLineMode = true
    textField.delegate = self
    textField.setAccessibilityLabel("搜索剪贴板")
    addSubview(textField)

    clearButton.isHidden = true
    clearButton.onAction = { [weak self] in
      self?.setQuery("", notify: true)
    }
    addSubview(clearButton)

    kbdPill.wantsLayer = true
    kbdPill.layer?.cornerRadius = V15LibTokens.Toolbar.searchKbdCornerRadius
    addSubview(kbdPill)

    kbdLabel.font = .monospacedSystemFont(ofSize: V15LibTokens.Toolbar.searchKbdFontSize, weight: .regular)
    kbdLabel.alignment = .center
    kbdLabel.isBordered = false
    kbdLabel.drawsBackground = false
    kbdLabel.isEditable = false
    kbdLabel.isSelectable = false
    kbdPill.addSubview(kbdLabel)

    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    focusRingLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    CATransaction.commit()

    let padH = V15LibTokens.Toolbar.searchPaddingH
    let gap = V15LibTokens.Toolbar.searchGap
    let iconSize: CGFloat = 15
    iconView.frame = NSRect(x: padH, y: floor((bounds.height - iconSize) * 0.5), width: iconSize, height: iconSize)

    let hasText = !textField.stringValue.isEmpty
    clearButton.isHidden = !hasText
    kbdPill.isHidden = hasText || isFocused

    let kbdW: CGFloat = 19
    let kbdH: CGFloat = 20
    let trailingW: CGFloat = hasText ? 20 : (kbdPill.isHidden ? 0 : kbdW)
    let fieldX = padH + iconSize + gap
    let fieldW = max(40, bounds.width - fieldX - padH - trailingW - (trailingW > 0 ? gap : 0))
    let fieldH: CGFloat = 18
    textField.frame = NSRect(x: fieldX, y: floor((bounds.height - fieldH) * 0.5), width: fieldW, height: fieldH)

    clearButton.frame = NSRect(x: bounds.width - padH - 20, y: floor((bounds.height - 20) * 0.5), width: 20, height: 20)
    kbdPill.frame = NSRect(x: bounds.width - padH - kbdW, y: floor((bounds.height - kbdH) * 0.5), width: kbdW, height: kbdH)
    kbdLabel.frame = NSRect(x: 0, y: floor((kbdH - 14) * 0.5), width: kbdW, height: 14)
  }

  func focusSearch() {
    window?.makeFirstResponder(textField)
    if let editor = textField.currentEditor() {
      editor.selectAll(nil)
    }
  }

  func setQuery(_ query: String, notify: Bool) {
    textField.stringValue = query
    needsLayout = true
    if notify {
      onQueryChanged?(query)
    }
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.backgroundColor = p.searchBg.cgColor
    bgLayer.borderColor = (isFocused ? V15LibTokens.Toolbar.searchFocusBorder : p.searchBorder).cgColor
    focusRingLayer.opacity = isFocused ? 1 : 0
    kbdPill.layer?.backgroundColor = p.searchKbdBg.cgColor
    CATransaction.commit()

    iconView.image = V15LibraryGlyphs.image(.search, size: 15, color: p.searchIconColor, strokeWidth: 1.65)
    textField.textColor = p.ink
    textField.placeholderAttributedString = NSAttributedString(
      string: "搜索剪贴板…",
      attributes: [
        .font: NSFont.systemFont(ofSize: 12, weight: .regular),
        .foregroundColor: p.muted
      ]
    )
    kbdLabel.textColor = p.searchKbdFg
    clearButton.applyTheme(isDark: isDark)
  }

  func controlTextDidBeginEditing(_ obj: Notification) {
    isFocused = true
    applyTheme(isDark: isDark)
    needsLayout = true
  }

  func controlTextDidEndEditing(_ obj: Notification) {
    isFocused = false
    applyTheme(isDark: isDark)
    needsLayout = true
  }

  func controlTextDidChange(_ obj: Notification) {
    needsLayout = true
    onQueryChanged?(textField.stringValue)
  }

  func control(_ control: NSControl, textView: NSTextView, doCommandBy commandSelector: Selector) -> Bool {
    if commandSelector == #selector(NSResponder.cancelOperation(_:)) {
      if !textField.stringValue.isEmpty {
        setQuery("", notify: true)
      } else {
        window?.makeFirstResponder(nil)
        onEscapePressed?()
      }
      return true
    }
    return false
  }
}

// MARK: - V15 Primary Action Button (.primary "新建记录")

/// Primary CTA button matching `paste-lumen-v15.html` `.primary`:
/// `background: #5279df` (hover `#3e65cf`), white text, `padding: 9px 14px`, `border-radius: 10px`,
/// `font-size: 12px`, weight `600`, `gap: 7px`, `box-shadow: 0 4px 10px #5379de25`.
private final class V15PrimaryActionButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isHidden }

  private let bgLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()
  private let label = NSTextField(labelWithString: "新建记录")

  private var isHovered = false
  private var isPressed = false

  var onAction: (() -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: 102, height: V15LibTokens.Toolbar.primaryHeight))
    wantsLayer = true
    layer?.masksToBounds = false

    bgLayer.cornerRadius = V15LibTokens.Toolbar.primaryCornerRadius
    layer?.addSublayer(bgLayer)

    focusLayer.cornerRadius = V15LibTokens.Toolbar.primaryCornerRadius + 2
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    iconView.image = V15LibraryGlyphs.image(
      .plus,
      size: V15LibTokens.Toolbar.primaryGlyphSize,
      color: .white,
      strokeWidth: 1.85
    )
    addSubview(iconView)

    label.font = .systemFont(ofSize: V15LibTokens.Toolbar.primaryFontSize, weight: .semibold)
    label.textColor = .white
    label.isBordered = false
    label.drawsBackground = false
    label.isEditable = false
    label.isSelectable = false
    addSubview(label)

    setAccessibilityRole(.button)
    setAccessibilityElement(true)
    setAccessibilityLabel("新建记录 (⌘N)")

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyVisualState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize {
    label.sizeToFit()
    let w = V15LibTokens.Toolbar.primaryPaddingH * 2
      + V15LibTokens.Toolbar.primaryGlyphSize
      + V15LibTokens.Toolbar.primaryGap
      + ceil(label.frame.width)
    return NSSize(width: ceil(w), height: V15LibTokens.Toolbar.primaryHeight)
  }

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
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    V15Materials.applyShadow(
      to: bgLayer,
      spec: isHovered ? V15LibTokens.Toolbar.primaryHoverShadow : V15LibTokens.Toolbar.primaryShadow,
      cornerRadius: V15LibTokens.Toolbar.primaryCornerRadius
    )
    CATransaction.commit()

    let iconS = V15LibTokens.Toolbar.primaryGlyphSize
    let gap = V15LibTokens.Toolbar.primaryGap
    label.sizeToFit()
    let textW = ceil(label.frame.width)
    let totalW = iconS + gap + textW
    let startX = floor((bounds.width - totalW) * 0.5)
    iconView.frame = NSRect(x: startX, y: floor((bounds.height - iconS) * 0.5), width: iconS, height: iconS)
    label.frame = NSRect(x: startX + iconS + gap, y: floor((bounds.height - label.frame.height) * 0.5), width: textW, height: ceil(label.frame.height))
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
    if wasPressed && bounds.contains(convert(event.locationInWindow, from: nil)) {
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
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    bgLayer.backgroundColor = (isHovered ? V15LibTokens.Toolbar.primaryHoverBg : V15LibTokens.Toolbar.primaryBg).cgColor
    V15Materials.applyShadow(
      to: bgLayer,
      spec: isHovered ? V15LibTokens.Toolbar.primaryHoverShadow : V15LibTokens.Toolbar.primaryShadow,
      cornerRadius: V15LibTokens.Toolbar.primaryCornerRadius
    )
    let scale: CGFloat = isPressed ? 0.96 : 1.0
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
  }
}

// MARK: - V15 Library App-Top Header (.app-top)

/// Top workspace page header strictly matching V15 native mode (`paste-lumen-v15.html` `.app-top`):
/// - `padding: 23 27 18`, `gap: 12`
/// - Left: `<h1>` (`23px`, weight `650`, `letter-spacing: -.055em`, `line-height: 1.1`), ZERO marketing tagline.
/// - Right (`.actions`, `gap: 9px`, hidden on Settings): ONLY `.search` (`218px`, placeholder `"搜索剪贴板…"`,
///   `<kbd>/</kbd>`) + `.primary` (`"新建记录"`).
/// - Zero extra unapproved toolbar buttons (theme/Orbit/settings stay in menu, shortcuts & sidebar).
final class V15LibraryAppTopView: NSView {
  override var isFlipped: Bool { true }

  private let titleLabel = NSTextField(labelWithString: "")
  private let searchBox = V15LibrarySearchBox()
  private let newRecordButton = V15PrimaryActionButton()

  private var currentSection: V15LibraryNavSection = .all
  private var isDark = false

  var onSearchChanged: ((String) -> Void)?
  var onNewText: (() -> Void)?

  static let preferredHeight: CGFloat = V15LibTokens.Toolbar.paddingTop
    + 34 // vertically aligned with 34pt primary button / search box (no tagline)
    + V15LibTokens.Toolbar.paddingBottom // total 75pt

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true
    layer?.masksToBounds = false

    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    titleLabel.lineBreakMode = .byTruncatingTail
    titleLabel.maximumNumberOfLines = 1
    addSubview(titleLabel)

    searchBox.onQueryChanged = { [weak self] q in self?.onSearchChanged?(q) }
    addSubview(searchBox)

    newRecordButton.onAction = { [weak self] in self?.onNewText?() }
    addSubview(newRecordButton)

    setSection(.all)
    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    let padTop = V15LibTokens.Toolbar.paddingTop
    let padRight = V15LibTokens.Toolbar.paddingRight
    let padLeft = V15LibTokens.Toolbar.paddingLeft
    let padBottom = V15LibTokens.Toolbar.paddingBottom
    let isSettings = (currentSection == .settings)

    searchBox.isHidden = isSettings
    newRecordButton.isHidden = isSettings

    let contentMidY = padTop + (bounds.height - padTop - padBottom) * 0.5
    var titleMaxX = bounds.width - padRight

    if !isSettings {
      let btnSize = newRecordButton.intrinsicContentSize
      let btnX = bounds.width - padRight - btnSize.width
      newRecordButton.frame = NSRect(
        x: btnX,
        y: floor(contentMidY - btnSize.height * 0.5),
        width: btnSize.width,
        height: btnSize.height
      )

      let actionsGap = V15LibTokens.Toolbar.actionsGap
      let maxSearchSpace = max(V15LibTokens.Toolbar.searchMinWidth, btnX - actionsGap - padLeft - 140)
      let searchW = min(V15LibTokens.Toolbar.searchWidth, maxSearchSpace)
      let searchH = V15LibTokens.Toolbar.searchHeight
      searchBox.frame = NSRect(
        x: btnX - actionsGap - searchW,
        y: floor(contentMidY - searchH * 0.5),
        width: searchW,
        height: searchH
      )
      titleMaxX = searchBox.frame.minX - V15LibTokens.Toolbar.gap
    }

    let titleW = max(80, titleMaxX - padLeft)
    let titleH: CGFloat = 28
    titleLabel.frame = NSRect(x: padLeft, y: floor(contentMidY - titleH * 0.5), width: titleW, height: titleH)
  }

  func setSection(_ section: V15LibraryNavSection) {
    currentSection = section
    updateTitleAttributedString()
    needsLayout = true
  }

  func setSearchQuery(_ query: String) {
    searchBox.setQuery(query, notify: false)
  }

  func focusSearch() {
    searchBox.focusSearch()
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    updateTitleAttributedString()
    searchBox.applyTheme(isDark: isDark)
  }

  private func updateTitleAttributedString() {
    let p = V15LibTokens.palette(isDark: isDark)
    let para = NSMutableParagraphStyle()
    para.lineHeightMultiple = V15LibTokens.Toolbar.titleLineHeightMultiple
    para.lineBreakMode = .byTruncatingTail
    // Source: `paste-lumen-v15.html` `.app-top h1`: 23px / weight 650 / letter-spacing -0.055em / line-height 1.1
    titleLabel.attributedStringValue = NSAttributedString(
      string: currentSection.pageTitle,
      attributes: [
        .font: NSFont.systemFont(ofSize: V15LibTokens.Toolbar.titleFontSize, weight: .semibold),
        .foregroundColor: p.ink,
        .kern: V15LibTokens.Toolbar.titleKern,
        .paragraphStyle: para
      ]
    )
  }
}

// MARK: - V15 History Section Head (.section-head + .viewtools)

/// Section header mounted directly above the List / Gallery (`paste-lumen-v15.html` `.section-head`):
/// - `display: flex; justify-content: space-between; gap: 9px; margin: 0 0 12px`
/// - Left: `<h2>` (`14px`, `letter-spacing: -.02em`) + `<small>` (`11px`, `var(--muted)`, `margin-left: 6px`)
/// - Right (`.viewtools`, `gap: 5px`): transparent borderless sort `<select>` (`11px`, `var(--muted)`,
///   `max-width: 100px`, options: 最新优先 / 最早优先 / 按标题) + Grid & List `30×30` `.iconbtn` toggles.
final class V15LibrarySectionHeadView: NSView {
  override var isFlipped: Bool { true }

  private let headingLabel = NSTextField(labelWithString: "")
  private let countLabel = NSTextField(labelWithString: "")
  private let sortPopup = NSPopUpButton(frame: .zero, pullsDown: false)
  private let gridButton = V15LibraryIconButton(
    glyph: .grid,
    glyphSize: V15LibTokens.Toolbar.viewToolsIconGlyphSize,
    size: NSSize(width: V15LibTokens.Toolbar.viewToolsIconBtnSize, height: V15LibTokens.Toolbar.viewToolsIconBtnSize),
    cornerRadius: V15LibTokens.Toolbar.viewToolsIconBtnRadius,
    tooltip: "卡片视图",
    isPillSegment: true
  )
  private let listButton = V15LibraryIconButton(
    glyph: .list,
    glyphSize: V15LibTokens.Toolbar.viewToolsIconGlyphSize,
    size: NSSize(width: V15LibTokens.Toolbar.viewToolsIconBtnSize, height: V15LibTokens.Toolbar.viewToolsIconBtnSize),
    cornerRadius: V15LibTokens.Toolbar.viewToolsIconBtnRadius,
    tooltip: "列表视图",
    isPillSegment: true
  )

  private var headingText: String = "全部内容"
  private var isDark = false

  var onSortChanged: ((V15LibrarySortMode) -> Void)?
  var onViewModeChanged: ((V15LibraryViewMode) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: 480, height: V15LibTokens.Toolbar.sectionHeadHeight))
    wantsLayer = true

    headingLabel.isBordered = false
    headingLabel.drawsBackground = false
    headingLabel.isEditable = false
    headingLabel.isSelectable = false
    headingLabel.lineBreakMode = .byTruncatingTail
    headingLabel.maximumNumberOfLines = 1
    addSubview(headingLabel)

    countLabel.font = .monospacedDigitSystemFont(ofSize: V15LibTokens.Toolbar.sectionCountFontSize, weight: .regular)
    countLabel.isBordered = false
    countLabel.drawsBackground = false
    countLabel.isEditable = false
    countLabel.isSelectable = false
    countLabel.lineBreakMode = .byClipping
    countLabel.maximumNumberOfLines = 1
    addSubview(countLabel)

    sortPopup.isBordered = false
    sortPopup.font = .systemFont(ofSize: V15LibTokens.Toolbar.viewToolsSortFontSize, weight: .regular)
    sortPopup.controlSize = .small
    sortPopup.target = self
    sortPopup.action = #selector(handleSortChange)
    sortPopup.setAccessibilityLabel("排序")
    for mode in V15LibrarySortMode.allCases {
      sortPopup.addItem(withTitle: mode.label)
    }
    addSubview(sortPopup)

    gridButton.onAction = { [weak self] in self?.onViewModeChanged?(.gallery) }
    listButton.onAction = { [weak self] in self?.onViewModeChanged?(.list) }
    addSubview(gridButton)
    addSubview(listButton)

    setViewMode(.list)
    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    let cy = bounds.height * 0.5
    let btnS = V15LibTokens.Toolbar.viewToolsIconBtnSize
    let toolGap = V15LibTokens.Toolbar.viewToolsGap

    // Right `.viewtools`: [sort select] [grid iconbtn] [list iconbtn]
    var rightX = bounds.width
    listButton.frame = NSRect(x: rightX - btnS, y: floor(cy - btnS * 0.5), width: btnS, height: btnS)
    rightX -= btnS + toolGap

    gridButton.frame = NSRect(x: rightX - btnS, y: floor(cy - btnS * 0.5), width: btnS, height: btnS)
    rightX -= btnS + toolGap

    let sortW = min(V15LibTokens.Toolbar.viewToolsSortMaxWidth, max(72, ceil(sortPopup.fittingSize.width) + 4))
    sortPopup.frame = NSRect(x: rightX - sortW, y: floor(cy - 11), width: sortW, height: 22)
    rightX -= sortW + V15LibTokens.Toolbar.sectionHeadGap

    // Left: `<h2>` + `<small>` (`margin-left: 6`)
    countLabel.sizeToFit()
    let countW = ceil(countLabel.frame.width) + 2
    let countGap = V15LibTokens.Toolbar.sectionCountMarginLeft

    headingLabel.sizeToFit()
    let maxHeadingW = max(40, rightX - countGap - countW)
    let headW = min(maxHeadingW, ceil(headingLabel.frame.width) + 2)
    headingLabel.frame = NSRect(x: 0, y: floor(cy - 9), width: headW, height: 18)
    countLabel.frame = NSRect(x: headW + countGap, y: floor(cy - 7), width: countW, height: 15)
  }

  func configure(heading: String, count: Int) {
    headingText = heading
    updateHeadingAttributedString()
    countLabel.stringValue = "\(count) 条"
    needsLayout = true
  }

  func setSortMode(_ mode: V15LibrarySortMode) {
    if let idx = V15LibrarySortMode.allCases.firstIndex(of: mode) {
      sortPopup.selectItem(at: idx)
    }
  }

  func setViewMode(_ mode: V15LibraryViewMode) {
    gridButton.setActive(mode == .gallery, animated: true)
    listButton.setActive(mode == .list, animated: true)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    updateHeadingAttributedString()
    countLabel.textColor = p.muted
    sortPopup.contentTintColor = p.muted
    gridButton.applyTheme(isDark: isDark)
    listButton.applyTheme(isDark: isDark)
  }

  private func updateHeadingAttributedString() {
    let p = V15LibTokens.palette(isDark: isDark)
    // Source: `paste-lumen-v15.html` `.section-head h2`: 14px / letter-spacing -0.02em
    headingLabel.attributedStringValue = NSAttributedString(
      string: headingText,
      attributes: [
        .font: NSFont.systemFont(ofSize: V15LibTokens.Toolbar.sectionH2FontSize, weight: .semibold),
        .foregroundColor: p.ink,
        .kern: V15LibTokens.Toolbar.sectionH2Kern
      ]
    )
  }

  @objc private func handleSortChange() {
    let idx = sortPopup.indexOfSelectedItem
    guard idx >= 0 && idx < V15LibrarySortMode.allCases.count else { return }
    onSortChanged?(V15LibrarySortMode.allCases[idx])
  }
}

// MARK: - V15 Batch Selection Bar (Mounted Above List/Gallery, Never Overlaying Rows)

/// Compact inline multi-selection bar shown above the list/gallery when > 1 item is selected.
/// Provides Preview, Pin/Unpin, Batch Copy, Remove, and Clear Selection without occluding rows.
final class V15LibraryBatchBarView: NSView {
  override var isFlipped: Bool { true }

  private let bgLayer = CALayer()
  private let countLabel = NSTextField(labelWithString: "")
  private let previewBtn = V15BatchActionButton(glyph: .eye, title: "预览")
  private let pinBtn = V15BatchActionButton(glyph: .pin, title: "固定")
  private let copyBtn = V15BatchActionButton(glyph: .copy, title: "复制")
  private let deleteBtn = V15BatchActionButton(glyph: .trash, title: "移除", isDanger: true)
  private let clearBtn = V15LibraryIconButton(
    glyph: .close,
    glyphSize: 13,
    size: NSSize(width: 24, height: 24),
    cornerRadius: 6,
    tooltip: "取消多选"
  )

  private var isDark = false

  var onPreview: (() -> Void)?
  var onTogglePin: (() -> Void)?
  var onBatchCopy: (() -> Void)?
  var onDelete: (() -> Void)?
  var onClearSelection: (() -> Void)?

  static let barHeight: CGFloat = 40

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true
    layer?.masksToBounds = true

    bgLayer.cornerRadius = 9
    bgLayer.borderWidth = 1
    layer?.addSublayer(bgLayer)

    countLabel.font = .monospacedDigitSystemFont(ofSize: 12, weight: .semibold)
    countLabel.isBordered = false
    countLabel.drawsBackground = false
    countLabel.isEditable = false
    countLabel.isSelectable = false
    addSubview(countLabel)

    previewBtn.onAction = { [weak self] in self?.onPreview?() }
    pinBtn.onAction = { [weak self] in self?.onTogglePin?() }
    copyBtn.onAction = { [weak self] in self?.onBatchCopy?() }
    deleteBtn.onAction = { [weak self] in self?.onDelete?() }
    clearBtn.onAction = { [weak self] in self?.onClearSelection?() }

    addSubview(previewBtn)
    addSubview(pinBtn)
    addSubview(copyBtn)
    addSubview(deleteBtn)
    addSubview(clearBtn)

    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    let insetH: CGFloat = 15
    let pillRect = NSRect(x: insetH, y: 2, width: max(40, bounds.width - insetH * 2), height: max(28, bounds.height - 8))
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = pillRect
    CATransaction.commit()

    let cy = pillRect.midY
    countLabel.sizeToFit()
    countLabel.frame = NSRect(x: pillRect.minX + 12, y: cy - 8, width: ceil(countLabel.frame.width) + 4, height: 16)

    var rightX = pillRect.maxX - 8
    clearBtn.frame = NSRect(x: rightX - 24, y: cy - 12, width: 24, height: 24)
    rightX -= 28

    for btn in [deleteBtn, copyBtn, pinBtn, previewBtn] {
      let sz = btn.intrinsicContentSize
      btn.frame = NSRect(x: rightX - sz.width, y: cy - sz.height * 0.5, width: sz.width, height: sz.height)
      rightX -= sz.width + 6
    }
  }

  func configure(count: Int, allPinned: Bool) {
    countLabel.stringValue = "已选择 \(count) 项"
    pinBtn.setTitle(allPinned ? "取消固定" : "固定")
    needsLayout = true
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.backgroundColor = p.panel.cgColor
    bgLayer.borderColor = p.line.cgColor
    CATransaction.commit()

    countLabel.textColor = p.accent
    previewBtn.applyTheme(isDark: isDark)
    pinBtn.applyTheme(isDark: isDark)
    copyBtn.applyTheme(isDark: isDark)
    deleteBtn.applyTheme(isDark: isDark)
    clearBtn.applyTheme(isDark: isDark)
  }
}

private final class V15BatchActionButton: NSView {
  override var isFlipped: Bool { true }

  private let bgLayer = CALayer()
  private let iconView = NSImageView()
  private let label = NSTextField(labelWithString: "")
  private let glyph: V15LibGlyph
  private let isDanger: Bool
  private var isDark = false
  private var isHovered = false
  private var isPressed = false

  var onAction: (() -> Void)?

  init(glyph: V15LibGlyph, title: String, isDanger: Bool = false) {
    self.glyph = glyph
    self.isDanger = isDanger
    super.init(frame: .zero)
    wantsLayer = true
    bgLayer.cornerRadius = 7
    layer?.addSublayer(bgLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    label.stringValue = title
    label.font = .systemFont(ofSize: 11.5, weight: .medium)
    label.isBordered = false
    label.drawsBackground = false
    label.isEditable = false
    label.isSelectable = false
    addSubview(label)

    setAccessibilityRole(.button)
    setAccessibilityElement(true)
    setAccessibilityLabel(title)

    addTrackingArea(NSTrackingArea(rect: .zero, options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect], owner: self, userInfo: nil))
    applyState()
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize {
    label.sizeToFit()
    return NSSize(width: ceil(label.frame.width) + 34, height: 24)
  }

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
    CATransaction.commit()
    iconView.frame = NSRect(x: 8, y: floor((bounds.height - 14) * 0.5), width: 14, height: 14)
    label.sizeToFit()
    label.frame = NSRect(x: 26, y: floor((bounds.height - label.frame.height) * 0.5), width: ceil(label.frame.width), height: ceil(label.frame.height))
  }

  func setTitle(_ title: String) {
    label.stringValue = title
    setAccessibilityLabel(title)
    invalidateIntrinsicContentSize()
    needsLayout = true
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    applyState()
  }

  override func mouseEntered(with event: NSEvent) { isHovered = true; applyState() }
  override func mouseExited(with event: NSEvent) { isHovered = false; isPressed = false; applyState() }
  override func mouseDown(with event: NSEvent) { isPressed = true; applyState() }
  override func mouseUp(with event: NSEvent) {
    let was = isPressed
    isPressed = false
    applyState()
    if was && bounds.contains(convert(event.locationInWindow, from: nil)) {
      onAction?()
    }
  }

  override func accessibilityPerformPress() -> Bool {
    onAction?()
    return true
  }

  private func applyState() {
    let p = V15LibTokens.palette(isDark: isDark)
    let fg: NSColor
    let bg: NSColor
    if isDanger {
      fg = isHovered || isPressed ? p.danger : p.secondaryText
      bg = isPressed ? p.dangerPressBg : (isHovered ? p.dangerHoverBg : .clear)
    } else {
      fg = isHovered ? p.accent : p.ink
      bg = isHovered ? p.iconHoverBg : .clear
    }
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.backgroundColor = bg.cgColor
    CATransaction.commit()
    label.textColor = fg
    iconView.image = V15LibraryGlyphs.image(glyph, size: 14, color: fg, strokeWidth: 1.65)
  }
}

// MARK: - V15 History Row View (.native-row, height 52, NO left vertical bar)

/// Single Native Library list row matching `lumen-v15-exact-tokens.md` `.native-row`:
/// - `height: 52`, `gap: 7`, `padding: 6 9`, `border-radius: 8`, `1px` transparent border
/// - Selected: `linear-gradient(105deg, #8295e529, #8194e119)` (dark `#8295e52e → #8194e118`) + `#8194e145` border
/// - Strictly ZERO left vertical colored accent bar (`AGENTS.md` UI Visual Constraints)
/// - Thumbnail `28×28` semantic glyph / image thumbnail+badge / color swatch
/// - Title `13/600`, Subtitle `11/400`, compact Source column (collapses to icon+tooltip in narrow width),
///   tabular-nums right-aligned Time `11pt`.
private final class V15LibraryRowView: NSView {
  override var isFlipped: Bool { true }

  private let bgLayer = CALayer()
  private let selectedGradientLayer = CAGradientLayer()
  private let thumbContainer = V15FlippedContainerView()
  private let thumbImageView = NSImageView()
  private let thumbBadgeView = NSImageView()
  private let titleLabel = NSTextField(labelWithString: "")
  private let subtitleLabel = NSTextField(labelWithString: "")

  private let sourceContainer = V15FlippedContainerView()
  private let sourceIconView = NSImageView()
  private let sourceNameLabel = NSTextField(labelWithString: "")

  private let pinIconView = NSImageView()
  private let timeLabel = NSTextField(labelWithString: "")

  private(set) var itemID: String = ""
  private var item: LumenClipboardItem?
  private var isDark = false
  private var isSelected = false
  private var isHovered = false
  private var showSource = true

  var onClick: ((String, NSEvent.ModifierFlags, Int) -> Void)?
  var onContextMenu: ((String, NSEvent) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: 480, height: V15LibTokens.History.rowHeight))
    wantsLayer = true
    layer?.masksToBounds = true

    bgLayer.cornerRadius = V15LibTokens.History.rowCornerRadius
    bgLayer.borderWidth = V15LibTokens.History.rowBorderWidth
    bgLayer.borderColor = NSColor.clear.cgColor
    bgLayer.masksToBounds = true
    layer?.addSublayer(bgLayer)

    let selPts = V15Materials.gradientPoints(cssDegrees: V15LibTokens.History.rowSelectedGradientDegrees, isFlipped: true)
    selectedGradientLayer.startPoint = selPts.0
    selectedGradientLayer.endPoint = selPts.1
    selectedGradientLayer.opacity = 0
    bgLayer.addSublayer(selectedGradientLayer)

    thumbContainer.wantsLayer = true
    thumbContainer.layer?.cornerRadius = V15LibTokens.History.rowThumbCornerRadius
    thumbContainer.layer?.masksToBounds = true
    addSubview(thumbContainer)

    thumbImageView.imageScaling = .scaleProportionallyUpOrDown
    thumbContainer.addSubview(thumbImageView)

    thumbBadgeView.wantsLayer = true
    thumbBadgeView.layer?.cornerRadius = 3
    thumbBadgeView.imageScaling = .scaleProportionallyDown
    thumbBadgeView.isHidden = true
    thumbContainer.addSubview(thumbBadgeView)

    titleLabel.font = .systemFont(ofSize: V15LibTokens.History.rowTitleFontSize, weight: .semibold)
    titleLabel.lineBreakMode = .byTruncatingTail
    titleLabel.maximumNumberOfLines = 1
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    addSubview(titleLabel)

    subtitleLabel.font = .systemFont(ofSize: V15LibTokens.History.rowSubtitleFontSize, weight: .regular)
    subtitleLabel.lineBreakMode = .byTruncatingTail
    subtitleLabel.maximumNumberOfLines = 1
    subtitleLabel.isBordered = false
    subtitleLabel.drawsBackground = false
    subtitleLabel.isEditable = false
    subtitleLabel.isSelectable = false
    addSubview(subtitleLabel)

    addSubview(sourceContainer)
    sourceIconView.imageScaling = .scaleProportionallyUpOrDown
    sourceIconView.wantsLayer = true
    sourceIconView.layer?.cornerRadius = 4
    sourceIconView.layer?.masksToBounds = true
    sourceContainer.addSubview(sourceIconView)

    sourceNameLabel.font = .systemFont(ofSize: V15LibTokens.History.rowSourceFontSize, weight: .regular)
    sourceNameLabel.lineBreakMode = .byTruncatingTail
    sourceNameLabel.maximumNumberOfLines = 1
    sourceNameLabel.isBordered = false
    sourceNameLabel.drawsBackground = false
    sourceNameLabel.isEditable = false
    sourceNameLabel.isSelectable = false
    sourceContainer.addSubview(sourceNameLabel)

    pinIconView.imageScaling = .scaleProportionallyDown
    pinIconView.isHidden = true
    addSubview(pinIconView)

    timeLabel.font = .monospacedDigitSystemFont(ofSize: V15LibTokens.History.rowTimeFontSize, weight: .regular)
    timeLabel.alignment = .right
    timeLabel.lineBreakMode = .byClipping
    timeLabel.maximumNumberOfLines = 1
    timeLabel.isBordered = false
    timeLabel.drawsBackground = false
    timeLabel.isEditable = false
    timeLabel.isSelectable = false
    addSubview(timeLabel)

    setAccessibilityRole(.row)
    setAccessibilityElement(true)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    selectedGradientLayer.frame = bounds
    CATransaction.commit()

    let padH = V15LibTokens.History.rowPaddingH
    let gap = V15LibTokens.History.rowGap
    let thumbS = V15LibTokens.History.rowThumbSize
    let cy = bounds.height * 0.5

    thumbContainer.frame = NSRect(x: padH, y: floor(cy - thumbS * 0.5), width: thumbS, height: thumbS)
    if thumbBadgeView.isHidden {
      let iconS = V15LibTokens.History.rowThumbIconSize
      thumbImageView.frame = NSRect(x: floor((thumbS - iconS) * 0.5), y: floor((thumbS - iconS) * 0.5), width: iconS, height: iconS)
    } else {
      thumbImageView.frame = thumbContainer.bounds
      thumbBadgeView.frame = NSRect(x: thumbS - 12, y: thumbS - 12, width: 11, height: 11)
    }

    // Right edge: time (tabular-nums) + optional pin icon
    timeLabel.sizeToFit()
    let timeW = max(44, min(72, ceil(timeLabel.frame.width) + 2))
    let timeX = bounds.width - padH - timeW
    timeLabel.frame = NSRect(x: timeX, y: floor(cy - 7), width: timeW, height: 14)

    var rightBound = timeX - gap
    if !pinIconView.isHidden {
      let pinS: CGFloat = 12
      pinIconView.frame = NSRect(x: rightBound - pinS, y: floor(cy - pinS * 0.5), width: pinS, height: pinS)
      rightBound -= pinS + gap
    }

    // Compact source column (§5.1: icon + name; narrow width collapses to icon-only + tooltip)
    let narrowMode = bounds.width < V15LibTokens.History.rowNarrowSourceCollapseWidth
    sourceContainer.isHidden = !showSource
    if showSource {
      let srcIconS = V15LibTokens.History.rowSourceIconSize
      if narrowMode {
        let colW = srcIconS + 2
        sourceContainer.frame = NSRect(x: rightBound - colW, y: floor(cy - srcIconS * 0.5), width: colW, height: srcIconS)
        sourceIconView.frame = NSRect(x: 0, y: 0, width: srcIconS, height: srcIconS)
        sourceNameLabel.isHidden = true
        rightBound -= colW + gap
      } else {
        let colW: CGFloat = min(98, max(72, bounds.width * 0.16))
        sourceContainer.frame = NSRect(x: rightBound - colW, y: floor(cy - 9), width: colW, height: 18)
        sourceIconView.frame = NSRect(x: 0, y: 1, width: srcIconS, height: srcIconS)
        sourceNameLabel.isHidden = false
        sourceNameLabel.frame = NSRect(x: srcIconS + 5, y: 2, width: max(20, colW - srcIconS - 5), height: 14)
        rightBound -= colW + gap
      }
    }

    // Title + Subtitle stack
    let textX = padH + thumbS + gap + 2
    let textW = max(60, rightBound - textX)
    titleLabel.frame = NSRect(x: textX, y: 8, width: textW, height: 18)
    subtitleLabel.frame = NSRect(x: textX, y: 28, width: textW, height: 15)
  }

  func configure(item: LumenClipboardItem, selected: Bool, isDark: Bool, showSource: Bool) {
    self.item = item
    self.itemID = item.id
    self.isSelected = selected
    self.isDark = isDark
    self.showSource = showSource

    let p = V15LibTokens.palette(isDark: isDark)
    let identity = item.contentIdentity

    titleLabel.stringValue = item.displayTitle
    titleLabel.textColor = p.ink

    // Subtitle (§18.3): type + concise size/host/lines, never duplicating filename
    subtitleLabel.stringValue = Self.buildSubtitle(for: item, identity: identity)
    subtitleLabel.textColor = p.secondaryText

    timeLabel.stringValue = item.relativeTime
    timeLabel.textColor = p.muted

    pinIconView.isHidden = !item.pinned
    pinIconView.image = V15LibraryGlyphs.image(.pin, size: 12, color: p.accent, strokeWidth: 1.7, filled: true)

    // Thumbnail (`28×28`): real image thumbnail + badge, color swatch, or semantic glyph
    configureThumbnail(item: item, identity: identity, palette: p)

    // Source column
    let srcName = item.sourceLabel
    sourceNameLabel.stringValue = srcName
    sourceNameLabel.textColor = p.muted
    if let appIcon = LumenSourceAppIconCache.shared.icon(for: item, size: 16) {
      sourceIconView.image = appIcon
      sourceIconView.layer?.cornerRadius = 0
      sourceIconView.layer?.backgroundColor = NSColor.clear.cgColor
    } else {
      sourceIconView.image = V15Glyphs.actionImage(.more, size: 11, color: p.muted, strokeWidth: 1.7)
      sourceIconView.layer?.cornerRadius = 4
      sourceIconView.layer?.backgroundColor = p.panel.cgColor
    }

    setAccessibilityLabel("\(identity.displayName)，\(item.displayTitle)，来源 \(srcName)，\(item.relativeTime)")
    setAccessibilitySelected(selected)

    applyBackground(animated: false)
    needsLayout = true
  }

  private func configureThumbnail(item: LumenClipboardItem, identity: LumenContentIdentity, palette p: V15LibTokens.Palette) {
    thumbBadgeView.isHidden = true
    thumbContainer.layer?.borderWidth = 0
    thumbContainer.layer?.backgroundColor = NSColor.clear.cgColor

    if identity.family == .image {
      let thumb = LumenPreviewCache.shared.image(for: "clip:\(item.id)") ?? item.decodedThumbnailImage()
      if let thumb {
        thumbImageView.imageScaling = .scaleProportionallyUpOrDown
        thumbImageView.image = thumb
        thumbContainer.layer?.borderWidth = 0.5
        thumbContainer.layer?.borderColor = p.line.cgColor
        // Small semantic badge on image thumbnail (§18.2)
        thumbBadgeView.isHidden = false
        thumbBadgeView.layer?.backgroundColor = (isDark ? V15Color.hex("#171b25d9") : V15Color.hex("#ffffffde")).cgColor
        thumbBadgeView.image = V15Glyphs.identityImage(for: identity, size: 9, isDark: isDark)
        return
      }
    }

    if identity.family == .color, let color = LumenColorMath.parseAnyColor(item.effectiveText) {
      thumbImageView.image = nil
      thumbContainer.layer?.backgroundColor = color.cgColor
      thumbContainer.layer?.borderWidth = 1
      thumbContainer.layer?.borderColor = p.line.cgColor
      thumbBadgeView.isHidden = false
      let badgeTint: NSColor = V15Color.relativeLuminance(of: color) > 0.5 ? V15Color.hex("#202634") : .white
      thumbBadgeView.layer?.backgroundColor = NSColor.clear.cgColor
      thumbBadgeView.image = V15Glyphs.identityImage(for: identity, size: 10, isDark: isDark, overrideColor: badgeTint)
      return
    }

    thumbImageView.imageScaling = .scaleProportionallyDown
    thumbImageView.image = V15Glyphs.identityImage(
      for: identity,
      size: V15LibTokens.History.rowThumbIconSize,
      isDark: isDark
    )
  }

  /// Builds concise `"类型 · 元数据"` secondary row metadata (`README-Lumen-V15.md` §18.3,
  /// `paste-lumen-v15.html` line 710 `v14RowMeta`), strictly NEVER repeating `displayTitle`.
  private static func buildSubtitle(for item: LumenClipboardItem, identity: LumenContentIdentity) -> String {
    let title = item.displayTitle
    var parts: [String] = [identity.displayName]

    switch identity.family {
    case .image:
      if item.width > 0 && item.height > 0 {
        let dims = "\(item.width)×\(item.height)"
        if !title.contains(dims) && !title.contains("\(item.width) × \(item.height)") {
          parts.append(dims)
        }
      }
      if item.byteSize > 0 {
        parts.append(LumenFormatters.byteCount(item.byteSize))
      } else if item.kind == "file" {
        let sz = item.formattedSize
        if !sz.isEmpty { parts.append(sz) }
      }

    case .link:
      let raw = item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines)
      if let url = URL(string: raw) {
        if let host = url.host, !host.isEmpty,
           !title.lowercased().contains(host.lowercased()) {
          parts.append(host)
        } else if let scheme = url.scheme?.uppercased(), !scheme.isEmpty {
          parts.append(scheme)
        }
      }

    case .color:
      if let c = LumenColorMath.parseAnyColor(item.effectiveText) {
        let trimmed = item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let alt = trimmed.hasPrefix("#")
          ? LumenColorMath.rgbString(from: c)
          : LumenColorMath.hexString(from: c)
        if alt.caseInsensitiveCompare(title) != .orderedSame {
          parts.append(alt)
        }
      }

    case .code:
      if item.kind == "file" && item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
        let sz = item.formattedSize
        if !sz.isEmpty { parts.append(sz) }
      } else {
        let text = item.effectiveText.replacingOccurrences(of: "\r\n", with: "\n")
        let lineCount = max(1, text.split(separator: "\n", omittingEmptySubsequences: false).count)
        parts.append("\(lineCount) 行")
      }

    case .text:
      if item.kind == "file" {
        let sz = item.formattedSize
        if !sz.isEmpty { parts.append(sz) }
      } else {
        let text = item.effectiveText.replacingOccurrences(of: "\r\n", with: "\n")
        let lineCount = max(1, text.split(separator: "\n", omittingEmptySubsequences: false).count)
        if lineCount > 1 {
          parts.append("\(lineCount) 行")
        }
        parts.append("\(text.count) 字符")
      }

    case .collection:
      parts.append("\(item.files.count) 项")

    default:
      if item.files.count > 1 {
        parts.append("\(item.files.count) 项")
      } else {
        let sizeStr = item.formattedSize
        if !sizeStr.isEmpty && !title.contains(sizeStr) {
          parts.append(sizeStr)
        }
      }
    }
    return parts.joined(separator: " · ")
  }

  private func applyBackground(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    selectedGradientLayer.colors = [p.rowSelectedGradStart.cgColor, p.rowSelectedGradEnd.cgColor]
    if isSelected {
      selectedGradientLayer.opacity = 1
      bgLayer.backgroundColor = NSColor.clear.cgColor
      bgLayer.borderColor = p.rowSelectedBorder.cgColor
    } else if isHovered {
      selectedGradientLayer.opacity = 0
      bgLayer.backgroundColor = p.rowHoverBg.cgColor
      bgLayer.borderColor = NSColor.clear.cgColor
    } else {
      selectedGradientLayer.opacity = 0
      bgLayer.backgroundColor = NSColor.clear.cgColor
      bgLayer.borderColor = NSColor.clear.cgColor
    }
    CATransaction.commit()
  }

  override func mouseEntered(with event: NSEvent) {
    isHovered = true
    applyBackground(animated: true)
    if let item {
      let narrow = bounds.width < V15LibTokens.History.rowNarrowSourceCollapseWidth
      let local = convert(event.locationInWindow, from: nil)
      if narrow && showSource && sourceContainer.frame.insetBy(dx: -4, dy: -4).contains(local) {
        V15LibraryTooltipController.shared.schedule(text: "来源：\(item.sourceLabel)", for: sourceContainer)
      } else if item.displayTitle.count > 26 {
        V15LibraryTooltipController.shared.schedule(text: item.displayTitle, for: self)
      }
    }
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    applyBackground(animated: true)
    V15LibraryTooltipController.shared.hide(for: self)
    V15LibraryTooltipController.shared.hide(for: sourceContainer)
  }

  override func mouseDown(with event: NSEvent) {
    V15LibraryTooltipController.shared.hide()
    onClick?(itemID, event.modifierFlags, event.clickCount)
  }

  override func rightMouseDown(with event: NSEvent) {
    V15LibraryTooltipController.shared.hide()
    onContextMenu?(itemID, event)
  }
}

// MARK: - V15 Time-Grouped List View

final class V15LibraryListView: NSView {
  override var isFlipped: Bool { true }

  private let scrollView = NSScrollView()
  private let docView = V15FlippedContainerView()

  private var rowViewsByID: [String: V15LibraryRowView] = [:]
  private var groupHeaders: [NSTextField] = []
  private var orderedIDs: [String] = []
  private var pendingScrollOffsetY: CGFloat?
  private var currentItems: [LumenClipboardItem] = []
  private var selectedIDs: Set<String> = []
  private var groupByTime = true
  private var isDark = false
  private var showSource = true

  var onItemClick: ((String, NSEvent.ModifierFlags, Int) -> Void)?
  var onItemContextMenu: ((String, NSEvent) -> Void)?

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
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    scrollView.frame = bounds
    relayoutRows()
  }

  func update(
    items: [LumenClipboardItem],
    selectedIDs: Set<String>,
    groupByTime: Bool,
    isDark: Bool,
    showSource: Bool
  ) {
    if scrollView.frame.size != bounds.size && bounds.width > 1 {
      scrollView.frame = bounds
      scrollView.tile()
    }
    let savedY = pendingScrollOffsetY ?? scrollView.contentView.bounds.origin.y
    self.currentItems = items
    self.selectedIDs = selectedIDs
    self.groupByTime = groupByTime
    self.isDark = isDark
    self.showSource = showSource
    self.orderedIDs = items.map(\.id)

    let activeSet = Set(orderedIDs)
    for (id, row) in rowViewsByID where !activeSet.contains(id) {
      row.removeFromSuperview()
      rowViewsByID.removeValue(forKey: id)
    }

    for item in items {
      let row: V15LibraryRowView
      if let existing = rowViewsByID[item.id] {
        row = existing
      } else {
        row = V15LibraryRowView()
        row.onClick = { [weak self] id, flags, clicks in
          self?.onItemClick?(id, flags, clicks)
        }
        row.onContextMenu = { [weak self] id, event in
          self?.onItemContextMenu?(id, event)
        }
        rowViewsByID[item.id] = row
        docView.addSubview(row)
      }
      row.configure(item: item, selected: selectedIDs.contains(item.id), isDark: isDark, showSource: showSource)
    }

    relayoutRows()

    let maxScroll = max(0, docView.frame.height - scrollView.contentView.bounds.height)
    let clampedY = max(0, min(maxScroll, savedY))
    scrollView.contentView.scroll(to: NSPoint(x: 0, y: clampedY))
    scrollView.reflectScrolledClipView(scrollView.contentView)
    pendingScrollOffsetY = nil
  }

  func reclaimIdleMemory() {
    if pendingScrollOffsetY == nil {
      pendingScrollOffsetY = scrollView.contentView.bounds.origin.y
    }
    for view in docView.subviews { view.removeFromSuperview() }
    rowViewsByID.removeAll(keepingCapacity: false)
    groupHeaders.removeAll(keepingCapacity: false)
    orderedIDs.removeAll(keepingCapacity: false)
    currentItems.removeAll(keepingCapacity: false)
    selectedIDs.removeAll(keepingCapacity: false)
    relayoutRows()
  }

  func scrollToItem(id: String) {
    guard let row = rowViewsByID[id] else { return }
    let targetRect = row.frame.insetBy(dx: 0, dy: -8)
    docView.scrollToVisible(targetRect)
  }

  var currentScrollFraction: CGFloat {
    let maxScroll = max(0, docView.frame.height - scrollView.contentView.bounds.height)
    guard maxScroll > 1 else { return 0 }
    return max(0, min(1, scrollView.contentView.bounds.origin.y / maxScroll))
  }

  func applyScrollFraction(_ fraction: CGFloat) {
    let maxScroll = max(0, docView.frame.height - scrollView.contentView.bounds.height)
    let y = max(0, min(maxScroll, round(maxScroll * max(0, min(1, fraction)))))
    scrollView.contentView.scroll(to: NSPoint(x: 0, y: y))
    scrollView.reflectScrolledClipView(scrollView.contentView)
  }

  private func relayoutRows() {
    let p = V15LibTokens.palette(isDark: isDark)
    for header in groupHeaders {
      header.removeFromSuperview()
    }
    groupHeaders.removeAll()

    let availW = max(120, scrollView.contentView.bounds.width)
    let padH: CGFloat = 7
    let rowW = max(100, availW - padH * 2)
    let rowH = V15LibTokens.History.rowHeight
    var y: CGFloat = 4

    func addGroupHeader(_ title: String) {
      let lbl = NSTextField(labelWithString: title)
      lbl.font = .systemFont(ofSize: V15LibTokens.History.groupHeaderFontSize, weight: .semibold)
      lbl.textColor = p.muted
      lbl.isBordered = false
      lbl.drawsBackground = false
      lbl.isEditable = false
      lbl.isSelectable = false
      lbl.frame = NSRect(x: padH + 9, y: y + 6, width: rowW - 18, height: 16)
      docView.addSubview(lbl)
      groupHeaders.append(lbl)
      y += V15LibTokens.History.groupHeaderHeight
    }

    if groupByTime {
      let groups: [(String, [LumenClipboardItem])] = [
        ("今天", currentItems.filter { $0.isToday }),
        ("昨天", currentItems.filter { !$0.isToday && $0.isYesterday }),
        ("更早", currentItems.filter { !$0.isToday && !$0.isYesterday })
      ]
      for (title, bucket) in groups where !bucket.isEmpty {
        addGroupHeader(title)
        for item in bucket {
          if let row = rowViewsByID[item.id] {
            row.frame = NSRect(x: padH, y: y, width: rowW, height: rowH)
            y += rowH + 2
          }
        }
        y += 6
      }
    } else {
      for item in currentItems {
        if let row = rowViewsByID[item.id] {
          row.frame = NSRect(x: padH, y: y, width: rowW, height: rowH)
          y += rowH + 2
        }
      }
    }

    let docH = max(scrollView.contentView.bounds.height, y + 12)
    docView.frame = NSRect(x: 0, y: 0, width: availW, height: docH)
  }
}

// MARK: - V15 Gallery Card & Keyed FLIP Grid View (220–330ms, §8 / §17.3 / A53)

private final class V15LibraryGalleryCardView: NSView {
  override var isFlipped: Bool { true }

  private let bgLayer = CAGradientLayer()
  private let borderLayer = CALayer()
  private let typeIconView = NSImageView()
  private let typeLabel = NSTextField(labelWithString: "")
  private let timeLabel = NSTextField(labelWithString: "")

  private let bodyHost = V15FlippedContainerView()
  private let imagePreview = NSImageView()
  private let colorSwatch = V15FlippedContainerView()
  private let colorCodeLabel = NSTextField(labelWithString: "")
  private let bodyTitleLabel = NSTextField(labelWithString: "")
  private let bodyTextLabel = NSTextField(wrappingLabelWithString: "")

  private let sourceIconView = NSImageView()
  private let sourceLabel = NSTextField(labelWithString: "")
  private let pinIconView = NSImageView()

  private(set) var itemID: String = ""
  private var isDark = false
  private var isSelected = false
  private var isHovered = false
  private var showSource = true

  var onClick: ((String, NSEvent.ModifierFlags, Int) -> Void)?
  var onContextMenu: ((String, NSEvent) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: 170, height: V15LibTokens.History.galleryCardHeight))
    wantsLayer = true
    layer?.masksToBounds = false

    let pts = V15Materials.gradientPoints(cssDegrees: 155, isFlipped: true)
    bgLayer.startPoint = pts.0
    bgLayer.endPoint = pts.1
    bgLayer.cornerRadius = V15LibTokens.History.galleryCornerRadius
    bgLayer.masksToBounds = true
    layer?.addSublayer(bgLayer)

    borderLayer.cornerRadius = V15LibTokens.History.galleryCornerRadius
    borderLayer.borderWidth = 1
    borderLayer.backgroundColor = NSColor.clear.cgColor
    layer?.addSublayer(borderLayer)

    typeIconView.imageScaling = .scaleProportionallyDown
    addSubview(typeIconView)

    typeLabel.font = .systemFont(ofSize: 10.5, weight: .medium)
    typeLabel.lineBreakMode = .byTruncatingTail
    typeLabel.maximumNumberOfLines = 1
    typeLabel.isBordered = false
    typeLabel.drawsBackground = false
    typeLabel.isEditable = false
    typeLabel.isSelectable = false
    addSubview(typeLabel)

    timeLabel.font = .monospacedDigitSystemFont(ofSize: 10, weight: .regular)
    timeLabel.alignment = .right
    timeLabel.lineBreakMode = .byClipping
    timeLabel.maximumNumberOfLines = 1
    timeLabel.isBordered = false
    timeLabel.drawsBackground = false
    timeLabel.isEditable = false
    timeLabel.isSelectable = false
    addSubview(timeLabel)

    bodyHost.wantsLayer = true
    bodyHost.layer?.cornerRadius = 7
    bodyHost.layer?.masksToBounds = true
    addSubview(bodyHost)

    imagePreview.imageScaling = .scaleProportionallyUpOrDown
    bodyHost.addSubview(imagePreview)

    colorSwatch.wantsLayer = true
    colorSwatch.layer?.cornerRadius = 7
    bodyHost.addSubview(colorSwatch)

    colorCodeLabel.font = .monospacedSystemFont(ofSize: 11.5, weight: .semibold)
    colorCodeLabel.alignment = .center
    colorCodeLabel.isBordered = false
    colorCodeLabel.drawsBackground = false
    colorCodeLabel.isEditable = false
    colorCodeLabel.isSelectable = false
    colorSwatch.addSubview(colorCodeLabel)

    bodyTitleLabel.font = .systemFont(ofSize: 12, weight: .semibold)
    bodyTitleLabel.lineBreakMode = .byTruncatingTail
    bodyTitleLabel.maximumNumberOfLines = 2
    bodyTitleLabel.isBordered = false
    bodyTitleLabel.drawsBackground = false
    bodyTitleLabel.isEditable = false
    bodyTitleLabel.isSelectable = false
    bodyHost.addSubview(bodyTitleLabel)

    bodyTextLabel.font = .systemFont(ofSize: 11.5, weight: .regular)
    bodyTextLabel.lineBreakMode = .byTruncatingTail
    bodyTextLabel.maximumNumberOfLines = 4
    bodyTextLabel.isBordered = false
    bodyTextLabel.drawsBackground = false
    bodyTextLabel.isEditable = false
    bodyTextLabel.isSelectable = false
    bodyHost.addSubview(bodyTextLabel)

    sourceIconView.imageScaling = .scaleProportionallyUpOrDown
    sourceIconView.wantsLayer = true
    sourceIconView.layer?.cornerRadius = 3
    sourceIconView.layer?.masksToBounds = true
    addSubview(sourceIconView)

    sourceLabel.font = .systemFont(ofSize: 10, weight: .regular)
    sourceLabel.lineBreakMode = .byTruncatingTail
    sourceLabel.maximumNumberOfLines = 1
    sourceLabel.isBordered = false
    sourceLabel.drawsBackground = false
    sourceLabel.isEditable = false
    sourceLabel.isSelectable = false
    addSubview(sourceLabel)

    pinIconView.imageScaling = .scaleProportionallyDown
    pinIconView.isHidden = true
    addSubview(pinIconView)

    setAccessibilityRole(.button)
    setAccessibilityElement(true)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    borderLayer.frame = bounds
    V15Materials.applyShadow(
      to: bgLayer,
      spec: V15ShadowSpec(offsetX: 0, offsetY: 2, blurRadius: 7, color: V15Color.hex("#18274b0d")),
      cornerRadius: V15LibTokens.History.galleryCornerRadius
    )
    CATransaction.commit()

    let pad: CGFloat = 10
    typeIconView.frame = NSRect(x: pad, y: 9, width: 14, height: 14)
    timeLabel.sizeToFit()
    let timeW = min(56, max(32, ceil(timeLabel.frame.width) + 2))
    timeLabel.frame = NSRect(x: bounds.width - pad - timeW, y: 10, width: timeW, height: 13)
    typeLabel.frame = NSRect(x: pad + 19, y: 9, width: max(24, timeLabel.frame.minX - (pad + 24)), height: 14)

    let footY = bounds.height - 24
    let bodyH = max(40, footY - 30 - 6)
    bodyHost.frame = NSRect(x: pad, y: 30, width: max(40, bounds.width - pad * 2), height: bodyH)
    if !bodyTitleLabel.isHidden {
      // Semantic file/doc/media tile: centered glyph above 2-line title with zero overlap
      let iconAreaH = max(34, bodyH - 42)
      imagePreview.frame = NSRect(x: 8, y: 6, width: max(24, bodyHost.bounds.width - 16), height: iconAreaH)
      bodyTitleLabel.alignment = .center
      bodyTitleLabel.frame = NSRect(x: 6, y: bodyH - 34, width: max(20, bodyHost.bounds.width - 12), height: 30)
    } else {
      imagePreview.frame = bodyHost.bounds
      bodyTitleLabel.alignment = .left
      bodyTitleLabel.frame = NSRect(x: 2, y: 2, width: max(20, bodyHost.bounds.width - 4), height: 32)
    }
    colorSwatch.frame = bodyHost.bounds
    colorCodeLabel.frame = NSRect(x: 6, y: floor((bodyH - 16) * 0.5), width: max(20, bodyHost.bounds.width - 12), height: 16)
    bodyTextLabel.frame = NSRect(x: 2, y: 4, width: max(20, bodyHost.bounds.width - 4), height: max(24, bodyH - 8))

    sourceIconView.isHidden = !showSource
    sourceLabel.isHidden = !showSource
    if showSource {
      sourceIconView.frame = NSRect(x: pad, y: footY + 2, width: 13, height: 13)
      let pinSpace: CGFloat = pinIconView.isHidden ? 0 : 18
      sourceLabel.frame = NSRect(x: pad + 17, y: footY + 2, width: max(20, bounds.width - pad * 2 - 17 - pinSpace), height: 13)
    }
    if !pinIconView.isHidden {
      pinIconView.frame = NSRect(x: bounds.width - pad - 12, y: footY + 2, width: 12, height: 12)
    }
  }

  func configure(item: LumenClipboardItem, selected: Bool, isDark: Bool, showSource: Bool) {
    self.itemID = item.id
    self.isSelected = selected
    self.isDark = isDark
    self.showSource = showSource

    let p = V15LibTokens.palette(isDark: isDark)
    let identity = item.contentIdentity

    typeIconView.image = V15Glyphs.identityImage(for: identity, size: 14, isDark: isDark)
    typeLabel.stringValue = identity.displayName
    typeLabel.textColor = p.secondaryText
    timeLabel.stringValue = item.relativeTime
    timeLabel.textColor = p.muted

    imagePreview.isHidden = true
    colorSwatch.isHidden = true
    bodyTitleLabel.isHidden = true
    bodyTextLabel.isHidden = true
    bodyHost.layer?.backgroundColor = NSColor.clear.cgColor

    if identity.family == .image {
      let resolvedImg = LumenPreviewCache.shared.image(for: "clip:\(item.id)")
        ?? item.decodedThumbnailImage()
        ?? item.primaryFilePath.flatMap { path -> NSImage? in
          guard FileManager.default.fileExists(atPath: path) else { return nil }
          return NSImage(contentsOfFile: path)
        }
      if let img = resolvedImg {
        imagePreview.isHidden = false
        imagePreview.imageScaling = .scaleProportionallyUpOrDown
        imagePreview.image = img
      } else {
        bodyHost.layer?.backgroundColor = p.panel.withAlphaComponent(0.65).cgColor
        bodyTitleLabel.isHidden = false
        bodyTitleLabel.textColor = p.ink
        bodyTitleLabel.stringValue = item.displayTitle
        imagePreview.isHidden = false
        imagePreview.imageScaling = .scaleProportionallyDown
        imagePreview.image = V15Glyphs.identityImage(for: identity, size: 32, isDark: isDark)
      }
    } else if identity.family == .color, let color = LumenColorMath.parseAnyColor(item.effectiveText) {
      colorSwatch.isHidden = false
      colorSwatch.layer?.backgroundColor = color.cgColor
      let raw = item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines)
      colorCodeLabel.stringValue = raw.hasPrefix("#") ? raw.uppercased() : LumenColorMath.hexString(from: color)
      colorCodeLabel.textColor = V15Color.relativeLuminance(of: color) > 0.5 ? V15Color.hex("#202634") : .white
    } else if identity.family == .code {
      let codeText: String
      if item.kind == "file", item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
         let path = item.primaryFilePath, let cached = LumenPreviewCache.shared.text(for: "v15codepreview:\(path)") {
        codeText = cached
      } else {
        codeText = item.effectiveText
      }
      if !codeText.isEmpty {
        bodyHost.layer?.backgroundColor = p.codeWellBg.cgColor
        bodyTextLabel.isHidden = false
        bodyTextLabel.attributedStringValue = V15LibraryCodeHighlighter.attributedCode(
          raw: codeText,
          language: identity.language ?? "unknown",
          fontSize: 10.5,
          lineHeightMultiple: 1.45,
          maxLines: 5,
          showLineNumbers: false
        )
      } else {
        bodyHost.layer?.backgroundColor = p.panel.withAlphaComponent(0.65).cgColor
        bodyTitleLabel.isHidden = false
        bodyTitleLabel.textColor = p.ink
        bodyTitleLabel.stringValue = item.displayTitle
        imagePreview.isHidden = false
        imagePreview.imageScaling = .scaleProportionallyDown
        imagePreview.image = V15Glyphs.identityImage(for: identity, size: 32, isDark: isDark)
      }
    } else if identity.family == .link {
      bodyTextLabel.isHidden = false
      bodyTextLabel.font = .systemFont(ofSize: 12, weight: .semibold)
      bodyTextLabel.textColor = p.ink
      bodyTextLabel.stringValue = item.displayTitle
    } else if identity.family == .text {
      bodyTextLabel.isHidden = false
      bodyTextLabel.font = .systemFont(ofSize: 12, weight: .regular)
      bodyTextLabel.textColor = p.ink
      bodyTextLabel.stringValue = String(item.effectiveText.trimmingCharacters(in: .whitespacesAndNewlines).prefix(180))
    } else {
      bodyHost.layer?.backgroundColor = p.panel.withAlphaComponent(0.65).cgColor
      bodyTitleLabel.isHidden = false
      bodyTitleLabel.textColor = p.ink
      bodyTitleLabel.stringValue = item.displayTitle
      imagePreview.isHidden = false
      imagePreview.imageScaling = .scaleProportionallyDown
      imagePreview.image = V15Glyphs.identityImage(for: identity, size: 32, isDark: isDark)
    }

    sourceLabel.stringValue = item.sourceLabel
    sourceLabel.textColor = p.muted
    if let appIcon = LumenSourceAppIconCache.shared.icon(for: item, size: 16) {
      sourceIconView.image = appIcon
      sourceIconView.layer?.cornerRadius = 0
      sourceIconView.layer?.backgroundColor = NSColor.clear.cgColor
    } else {
      sourceIconView.image = V15Glyphs.actionImage(.more, size: 10, color: p.muted, strokeWidth: 1.7)
      sourceIconView.layer?.cornerRadius = 3
      sourceIconView.layer?.backgroundColor = p.panel.cgColor
    }

    pinIconView.isHidden = !item.pinned
    pinIconView.image = V15LibraryGlyphs.image(.pin, size: 12, color: p.accent, strokeWidth: 1.7, filled: true)

    setAccessibilityLabel("\(identity.displayName)，\(item.displayTitle)，来源 \(item.sourceLabel)")
    setAccessibilityValue(selected ? 1 : 0)

    applySurface(animated: false)
    needsLayout = true
  }

  private func applySurface(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.18)
    bgLayer.colors = [p.galleryCardGradStart.cgColor, p.galleryCardGradEnd.cgColor]
    borderLayer.borderWidth = isSelected ? 2 : 1
    borderLayer.borderColor = (isSelected ? p.galleryCardSelectedBorder : p.galleryCardBorder).cgColor
    let liftY: CGFloat = isHovered ? -2 : 0
    layer?.transform = CATransform3DMakeTranslation(0, liftY, 0)
    CATransaction.commit()
  }

  override func mouseEntered(with event: NSEvent) {
    isHovered = true
    applySurface(animated: true)
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    applySurface(animated: true)
  }

  override func mouseDown(with event: NSEvent) {
    V15LibraryTooltipController.shared.hide()
    onClick?(itemID, event.modifierFlags, event.clickCount)
  }

  override func rightMouseDown(with event: NSEvent) {
    V15LibraryTooltipController.shared.hide()
    onContextMenu?(itemID, event)
  }
}

/// Responsive Gallery Grid sharing the exact data source & selection of List View,
/// performing keyed FLIP position transitions (`260ms`, within `220–330ms` spec) when
/// columns reflow during window resize, panel collapse, or filter/sort changes (§8 / §17.3 / A53).
final class V15LibraryGalleryView: NSView {
  override var isFlipped: Bool { true }

  private let scrollView = NSScrollView()
  private let docView = V15FlippedContainerView()

  private var cardViewsByID: [String: V15LibraryGalleryCardView] = [:]
  private var pendingScrollOffsetY: CGFloat?
  private var currentItems: [LumenClipboardItem] = []
  private var selectedIDs: Set<String> = []
  private var isDark = false
  private var showSource = true
  private var lastLayoutWidth: CGFloat = 0
  private(set) var columnCount: Int = 2

  var onItemClick: ((String, NSEvent.ModifierFlags, Int) -> Void)?
  var onItemContextMenu: ((String, NSEvent) -> Void)?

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
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    scrollView.frame = bounds
    let w = scrollView.contentView.bounds.width
    let shouldFlip = abs(w - lastLayoutWidth) > 2 && lastLayoutWidth > 0
    lastLayoutWidth = w
    relayoutCards(animateFLIP: shouldFlip)
  }

  func update(
    items: [LumenClipboardItem],
    selectedIDs: Set<String>,
    isDark: Bool,
    showSource: Bool,
    animateFLIP: Bool
  ) {
    if scrollView.frame.size != bounds.size && bounds.width > 1 {
      scrollView.frame = bounds
      scrollView.tile()
    }
    if bounds.width > 1 {
      lastLayoutWidth = bounds.width
    }
    let savedY = pendingScrollOffsetY ?? scrollView.contentView.bounds.origin.y
    self.currentItems = items
    self.selectedIDs = selectedIDs
    self.isDark = isDark
    self.showSource = showSource

    let activeSet = Set(items.map(\.id))
    for (id, card) in cardViewsByID where !activeSet.contains(id) {
      card.removeFromSuperview()
      cardViewsByID.removeValue(forKey: id)
    }

    for item in items {
      let card: V15LibraryGalleryCardView
      if let existing = cardViewsByID[item.id] {
        card = existing
      } else {
        card = V15LibraryGalleryCardView()
        card.onClick = { [weak self] id, flags, clicks in
          self?.onItemClick?(id, flags, clicks)
        }
        card.onContextMenu = { [weak self] id, event in
          self?.onItemContextMenu?(id, event)
        }
        cardViewsByID[item.id] = card
        docView.addSubview(card)
      }
      card.configure(item: item, selected: selectedIDs.contains(item.id), isDark: isDark, showSource: showSource)
    }

    relayoutCards(animateFLIP: animateFLIP)

    let maxScroll = max(0, docView.frame.height - scrollView.contentView.bounds.height)
    let clampedY = max(0, min(maxScroll, savedY))
    scrollView.contentView.scroll(to: NSPoint(x: 0, y: clampedY))
    scrollView.reflectScrolledClipView(scrollView.contentView)
    pendingScrollOffsetY = nil
  }

  func reclaimIdleMemory() {
    if pendingScrollOffsetY == nil {
      pendingScrollOffsetY = scrollView.contentView.bounds.origin.y
    }
    for view in docView.subviews { view.removeFromSuperview() }
    cardViewsByID.removeAll(keepingCapacity: false)
    currentItems.removeAll(keepingCapacity: false)
    selectedIDs.removeAll(keepingCapacity: false)
    relayoutCards(animateFLIP: false)
  }

  func scrollToItem(id: String) {
    guard let card = cardViewsByID[id] else { return }
    docView.scrollToVisible(card.frame.insetBy(dx: 0, dy: -10))
  }

  var currentScrollFraction: CGFloat {
    let maxScroll = max(0, docView.frame.height - scrollView.contentView.bounds.height)
    guard maxScroll > 1 else { return 0 }
    return max(0, min(1, scrollView.contentView.bounds.origin.y / maxScroll))
  }

  func applyScrollFraction(_ fraction: CGFloat) {
    let maxScroll = max(0, docView.frame.height - scrollView.contentView.bounds.height)
    let y = max(0, min(maxScroll, round(maxScroll * max(0, min(1, fraction)))))
    scrollView.contentView.scroll(to: NSPoint(x: 0, y: y))
    scrollView.reflectScrolledClipView(scrollView.contentView)
  }

  private func relayoutCards(animateFLIP: Bool) {
    let availW = max(180, scrollView.contentView.bounds.width)
    let padH = V15LibTokens.History.galleryPaddingH
    let gap = V15LibTokens.History.galleryGap
    let minCardW = V15LibTokens.History.galleryMinCardWidth
    let cardH = V15LibTokens.History.galleryCardHeight

    let innerW = max(minCardW, availW - padH * 2)
    let cols = max(1, Int(floor((innerW + gap) / (minCardW + gap))))
    columnCount = cols
    let cardW = floor((innerW - CGFloat(cols - 1) * gap) / CGFloat(cols))

    // Capture FIRST positions (keyed FLIP)
    var prevFrames: [String: NSRect] = [:]
    if animateFLIP && V15Motion.isEnabled {
      for (id, card) in cardViewsByID where card.frame.width > 1 {
        prevFrames[id] = card.frame
      }
    }

    // Apply LAST positions
    var maxY: CGFloat = 8
    for (idx, item) in currentItems.enumerated() {
      guard let card = cardViewsByID[item.id] else { continue }
      let col = idx % cols
      let row = idx / cols
      let x = padH + CGFloat(col) * (cardW + gap)
      let y = 8 + CGFloat(row) * (cardH + gap)
      let targetFrame = NSRect(x: x, y: y, width: cardW, height: cardH)
      card.frame = targetFrame
      maxY = max(maxY, targetFrame.maxY)

      // INVERT & PLAY (`260ms`, within `220–330ms` spec)
      if let oldFrame = prevFrames[item.id], let layer = card.layer {
        let dx = oldFrame.origin.x - targetFrame.origin.x
        let dy = oldFrame.origin.y - targetFrame.origin.y
        if abs(dx) > 1.0 || abs(dy) > 1.0 {
          let animX = CABasicAnimation(keyPath: "transform.translation.x")
          animX.fromValue = Double(dx)
          animX.toValue = 0.0
          let animY = CABasicAnimation(keyPath: "transform.translation.y")
          animY.fromValue = Double(dy)
          animY.toValue = 0.0
          let group = CAAnimationGroup()
          group.animations = [animX, animY]
          group.duration = V15LibTokens.History.galleryFlipDuration
          group.timingFunction = V15LibTokens.History.galleryFlipCurve.timingFunction
          layer.removeAnimation(forKey: "v15GalleryFLIP")
          layer.add(group, forKey: "v15GalleryFLIP")
        }
      }
    }

    let docH = max(scrollView.contentView.bounds.height, maxY + V15LibTokens.History.galleryPaddingBottom)
    docView.frame = NSRect(x: 0, y: 0, width: availW, height: docH)
  }
}

// MARK: - V15 Library History Content Container (SectionHead + BatchBar + List/Gallery + Empty)

final class V15LibraryHistoryContainerView: NSView {
  override var isFlipped: Bool { true }

  let sectionHead = V15LibrarySectionHeadView()
  let batchBar = V15LibraryBatchBarView()
  let listView = V15LibraryListView()
  let galleryView = V15LibraryGalleryView()

  private let emptyContainer = V15FlippedContainerView()
  private let emptyIconView = NSImageView()
  private let emptyTitleLabel = NSTextField(labelWithString: "暂无匹配记录")
  private let emptySubLabel = NSTextField(labelWithString: "复制内容或按 ⌘N 新建一条记录")

  private var viewMode: V15LibraryViewMode = .list
  private var showBatchBar = false
  private var isEmpty = false
  private var isDark = false

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true
    layer?.masksToBounds = true

    addSubview(sectionHead)
    addSubview(batchBar)
    addSubview(listView)
    addSubview(galleryView)
    addSubview(emptyContainer)

    batchBar.isHidden = true
    galleryView.isHidden = true
    emptyContainer.isHidden = true

    emptyIconView.imageScaling = .scaleProportionallyDown
    emptyContainer.addSubview(emptyIconView)

    emptyTitleLabel.font = .systemFont(ofSize: 15, weight: .semibold)
    emptyTitleLabel.alignment = .center
    emptyTitleLabel.isBordered = false
    emptyTitleLabel.drawsBackground = false
    emptyTitleLabel.isEditable = false
    emptyTitleLabel.isSelectable = false
    emptyContainer.addSubview(emptyTitleLabel)

    emptySubLabel.font = .systemFont(ofSize: 12, weight: .regular)
    emptySubLabel.alignment = .center
    emptySubLabel.isBordered = false
    emptySubLabel.drawsBackground = false
    emptySubLabel.isEditable = false
    emptySubLabel.isSelectable = false
    emptyContainer.addSubview(emptySubLabel)

    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    let w = bounds.width
    let h = bounds.height

    // `.section-head`: aligned cleanly with content padding, `margin: 0 0 12`
    let headInsetH: CGFloat = 16
    let headH = V15LibTokens.Toolbar.sectionHeadHeight
    sectionHead.frame = NSRect(x: headInsetH, y: 0, width: max(80, w - headInsetH * 2), height: headH)

    var contentY = headH + V15LibTokens.Toolbar.sectionHeadMarginBottom
    if showBatchBar {
      let bh = V15LibraryBatchBarView.barHeight
      batchBar.frame = NSRect(x: 0, y: contentY - 6, width: w, height: bh)
      contentY += bh
    }

    let bodyRect = NSRect(x: 0, y: contentY, width: w, height: max(40, h - contentY))
    listView.frame = bodyRect
    galleryView.frame = bodyRect
    emptyContainer.frame = bodyRect

    let cx = bodyRect.width * 0.5
    let cy = bodyRect.height * 0.44
    emptyIconView.frame = NSRect(x: cx - 22, y: cy - 42, width: 44, height: 44)
    emptyTitleLabel.frame = NSRect(x: 24, y: cy + 12, width: max(40, bodyRect.width - 48), height: 22)
    emptySubLabel.frame = NSRect(x: 24, y: cy + 38, width: max(40, bodyRect.width - 48), height: 18)
  }

  func updateDisplay(
    items: [LumenClipboardItem],
    selectedIDs: Set<String>,
    viewMode: V15LibraryViewMode,
    sortMode: V15LibrarySortMode,
    isDark: Bool,
    showSource: Bool,
    animateGalleryFLIP: Bool
  ) {
    let previousMode = self.viewMode
    let modeChanged = (previousMode != viewMode)
    let outgoingScrollFraction: CGFloat = modeChanged
      ? (previousMode == .list ? listView.currentScrollFraction : galleryView.currentScrollFraction)
      : 0
    self.viewMode = viewMode
    self.isDark = isDark
    self.isEmpty = items.isEmpty
    self.showBatchBar = selectedIDs.count > 1

    let selectedItems = items.filter { selectedIDs.contains($0.id) }
    let allPinned = !selectedItems.isEmpty && selectedItems.allSatisfy(\.pinned)
    batchBar.isHidden = !showBatchBar
    if showBatchBar {
      batchBar.configure(count: selectedIDs.count, allPinned: allPinned)
    }

    emptyContainer.isHidden = !isEmpty
    listView.isHidden = isEmpty || viewMode != .list
    galleryView.isHidden = isEmpty || viewMode != .gallery

    let groupByTime = (sortMode == .newest || sortMode == .oldest)
    if !isEmpty {
      if viewMode == .list {
        listView.update(
          items: items,
          selectedIDs: selectedIDs,
          groupByTime: groupByTime,
          isDark: isDark,
          showSource: showSource
        )
        if modeChanged {
          listView.applyScrollFraction(outgoingScrollFraction)
        }
      } else {
        galleryView.update(
          items: items,
          selectedIDs: selectedIDs,
          isDark: isDark,
          showSource: showSource,
          animateFLIP: animateGalleryFLIP && !modeChanged
        )
        if modeChanged {
          galleryView.applyScrollFraction(outgoingScrollFraction)
        }
      }
    }

    if modeChanged && !isEmpty && V15Motion.isEnabled {
      let incoming: NSView = (viewMode == .list) ? listView : galleryView
      incoming.wantsLayer = true
      if let layer = incoming.layer {
        layer.removeAnimation(forKey: "v15ViewModeSwap")
        let fade = CABasicAnimation(keyPath: "opacity")
        fade.fromValue = 0.0
        fade.toValue = 1.0
        let glide = CABasicAnimation(keyPath: "transform.translation.y")
        glide.fromValue = 8.0
        glide.toValue = 0.0
        let group = CAAnimationGroup()
        group.animations = [fade, glide]
        group.duration = V15LibTokens.History.galleryFlipDuration
        group.timingFunction = V15LibTokens.History.galleryFlipCurve.timingFunction
        layer.add(group, forKey: "v15ViewModeSwap")
      }
    }

    needsLayout = true
  }

  func reclaimIdleMemory() {
    guard window?.isVisible != true else { return }
    listView.reclaimIdleMemory()
    galleryView.reclaimIdleMemory()
  }

  func scrollToItem(id: String) {
    if viewMode == .list {
      listView.scrollToItem(id: id)
    } else {
      galleryView.scrollToItem(id: id)
    }
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    layer?.backgroundColor = p.bg.cgColor
    CATransaction.commit()

    sectionHead.applyTheme(isDark: isDark)
    batchBar.applyTheme(isDark: isDark)
    emptyIconView.image = V15LibraryGlyphs.image(.allItems, size: 42, color: p.muted.withAlphaComponent(0.55), strokeWidth: 1.2)
    emptyTitleLabel.textColor = p.ink
    emptySubLabel.textColor = p.muted
  }
}
