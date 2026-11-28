import AppKit
import CoreGraphics
import Foundation
import QuartzCore

// MARK: - V15 Sidebar Navigation Button (.nav button)

/// Single sidebar navigation row matching `lumen-v15-exact-tokens.md` `.nav button`:
/// - `height: 39`, `gap: 10`, `padding: 0 10`, `border-radius: 9`, `font-size: 12`
/// - Light default: `#65738a`; Selected: `#dfe7fa` / `#3f65c5` / weight `650` / `inset 0 1px 0 #fff9`
/// - Dark default: `#9cacc5`; Selected: `#263e64` / `#c0d2ff`
/// - Strictly no left vertical colored bar (`AGENTS.md` UI Visual Constraints).
private final class V15SidebarNavButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isCollapsedOut }

  enum IconKind {
    case libGlyph(V15LibGlyph)
    case category(LumenLogicalCategory)
  }

  let section: V15LibraryNavSection
  private let iconKind: IconKind
  private let titleText: String

  private let bgLayer = CALayer()
  private let topInsetHighlightLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()
  private let titleLabel = NSTextField(labelWithString: "")
  private let countLabel = NSTextField(labelWithString: "")

  private var isSelected = false
  private var isHovered = false
  private var isPressed = false
  private var isDark = false
  private var isCollapsedOut = false
  private var countValue: Int?

  var onSelect: ((V15LibraryNavSection) -> Void)?

  init(section: V15LibraryNavSection, title: String, iconKind: IconKind) {
    self.section = section
    self.titleText = title
    self.iconKind = iconKind
    super.init(frame: NSRect(x: 0, y: 0, width: 160, height: V15LibTokens.Sidebar.buttonHeight))

    wantsLayer = true
    layer?.masksToBounds = false

    bgLayer.cornerRadius = V15LibTokens.Sidebar.buttonCornerRadius
    bgLayer.masksToBounds = true
    layer?.addSublayer(bgLayer)

    // Light selected `box-shadow: inset 0 1px 0 #fff9` (`lumen-v15-exact-tokens.md` line 201)
    topInsetHighlightLayer.opacity = 0
    bgLayer.addSublayer(topInsetHighlightLayer)

    focusLayer.cornerRadius = V15LibTokens.Sidebar.buttonCornerRadius + 1
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    iconView.translatesAutoresizingMaskIntoConstraints = false
    addSubview(iconView)

    titleLabel.stringValue = title
    titleLabel.lineBreakMode = .byTruncatingTail
    titleLabel.maximumNumberOfLines = 1
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    titleLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
    titleLabel.setContentHuggingPriority(.defaultLow, for: .horizontal)
    titleLabel.translatesAutoresizingMaskIntoConstraints = false
    addSubview(titleLabel)

    countLabel.font = .monospacedDigitSystemFont(ofSize: V15LibTokens.Sidebar.countFontSize, weight: .regular)
    countLabel.alignment = .right
    countLabel.lineBreakMode = .byClipping
    countLabel.maximumNumberOfLines = 1
    countLabel.isBordered = false
    countLabel.drawsBackground = false
    countLabel.isEditable = false
    countLabel.isSelectable = false
    countLabel.setContentCompressionResistancePriority(.required, for: .horizontal)
    countLabel.setContentHuggingPriority(.required, for: .horizontal)
    countLabel.translatesAutoresizingMaskIntoConstraints = false
    addSubview(countLabel)

    let padH = V15LibTokens.Sidebar.buttonPaddingH
    let gap = V15LibTokens.Sidebar.buttonGap
    let iconSize = V15LibTokens.Sidebar.buttonIconSize

    NSLayoutConstraint.activate([
      heightAnchor.constraint(equalToConstant: V15LibTokens.Sidebar.buttonHeight),

      iconView.leadingAnchor.constraint(equalTo: leadingAnchor, constant: padH),
      iconView.centerYAnchor.constraint(equalTo: centerYAnchor),
      iconView.widthAnchor.constraint(equalToConstant: iconSize),
      iconView.heightAnchor.constraint(equalToConstant: iconSize),

      titleLabel.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: gap),
      titleLabel.centerYAnchor.constraint(equalTo: centerYAnchor),
      titleLabel.trailingAnchor.constraint(lessThanOrEqualTo: countLabel.leadingAnchor, constant: -6),

      countLabel.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -padH),
      countLabel.centerYAnchor.constraint(equalTo: centerYAnchor)
    ])

    setAccessibilityRole(.button)
    setAccessibilityElement(true)
    setAccessibilityLabel(title)

    let tracking = NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeInKeyWindow, .inVisibleRect],
      owner: self,
      userInfo: nil
    )
    addTrackingArea(tracking)
    applyVisualState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    topInsetHighlightLayer.frame = CGRect(x: 0, y: 0, width: bounds.width, height: 1)
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    CATransaction.commit()
  }

  func setSelected(_ selected: Bool, animated: Bool) {
    guard isSelected != selected else { return }
    isSelected = selected
    setAccessibilityValue(selected ? 1 : 0)
    applyVisualState(animated: animated)
  }

  func setCount(_ count: Int?) {
    countValue = count
    if let c = count {
      countLabel.stringValue = "\(c)"
      countLabel.isHidden = false
      setAccessibilityLabel("\(titleText)，\(c) 条")
    } else {
      countLabel.stringValue = ""
      countLabel.isHidden = true
      setAccessibilityLabel(titleText)
    }
  }

  func setCollapsedOut(_ collapsed: Bool) {
    isCollapsedOut = collapsed
    setAccessibilityElement(!collapsed)
    setAccessibilityEnabled(!collapsed)
    if collapsed {
      isHovered = false
      isPressed = false
    }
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

  override func keyDown(with event: NSEvent) {
    if !isCollapsedOut && (event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76) {
      onSelect?(section)
      return
    }
    super.keyDown(with: event)
  }

  override func mouseEntered(with event: NSEvent) {
    guard !isCollapsedOut else { return }
    isHovered = true
    applyVisualState(animated: true)
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    isPressed = false
    applyVisualState(animated: true)
  }

  override func mouseDown(with event: NSEvent) {
    guard !isCollapsedOut else { return }
    isPressed = true
    applyVisualState(animated: true)
  }

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyVisualState(animated: true)
    guard !isCollapsedOut, wasPressed else { return }
    let local = convert(event.locationInWindow, from: nil)
    if bounds.contains(local) {
      onSelect?(section)
    }
  }

  override func accessibilityPerformPress() -> Bool {
    guard !isCollapsedOut else { return false }
    onSelect?(section)
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let bg: NSColor
    let fg: NSColor
    if isSelected {
      bg = p.navSelectedBg
      fg = p.navSelectedText
    } else if isHovered {
      bg = p.navHoverBg
      fg = p.ink
    } else {
      bg = .clear
      fg = p.navText
    }

    // Weight 650 (semibold) when selected, regular when default (`lumen-v15-exact-tokens.md` lines 199–200)
    titleLabel.font = .systemFont(
      ofSize: V15LibTokens.Sidebar.buttonFontSize,
      weight: isSelected ? .semibold : .regular
    )
    titleLabel.textColor = fg
    countLabel.textColor = isSelected ? fg.withAlphaComponent(0.85) : p.navCountText

    let iconSize = V15LibTokens.Sidebar.buttonIconSize
    switch iconKind {
    case .libGlyph(let g):
      iconView.image = V15LibraryGlyphs.image(
        g,
        size: iconSize,
        color: isSelected ? fg : p.navText,
        strokeWidth: 1.65,
        filled: (g == .pin && isSelected)
      )
    case .category(let cat):
      if cat == .all {
        iconView.image = V15LibraryGlyphs.image(
          .allItems,
          size: iconSize,
          color: isSelected ? fg : p.navText,
          strokeWidth: 1.65
        )
      } else {
        let identity = LumenContentIdentityRegistry.shared.identity(forCategory: cat)
        // Preserve semantic identity tint when unselected, accent tint when selected (`paste-lumen-v15.html` `.nav .on .v14-glyph`)
        iconView.image = V15Glyphs.identityImage(
          for: identity,
          size: iconSize,
          isDark: isDark,
          overrideColor: isSelected ? fg : nil
        )
      }
    }

    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.18)
    bgLayer.backgroundColor = bg.cgColor
    if isSelected, let topHi = p.navSelectedTopHighlight {
      topInsetHighlightLayer.backgroundColor = topHi.cgColor
      topInsetHighlightLayer.opacity = 1
    } else {
      topInsetHighlightLayer.opacity = 0
    }
    if let l = layer {
      let scale: CGFloat = isPressed ? 0.98 : 1.0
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

// MARK: - V15 Library Sidebar View (.sidebar)

/// Native Library left navigation sidebar (`width: 192`).
/// Strictly implements:
/// - `padding: 23 15 15 17` (`lumen-v15-exact-tokens.md` line 188)
/// - Light `linear-gradient(155deg, #ecf1fa, #f6f8fc 70%)` / Dark `linear-gradient(145deg, #18263a, #121b2a)`
/// - Group 1 ("资料库"): 所有 / 已固定 / 最近 (`gap: 3`, bottom margin `25`)
/// - Group 2 ("内容类型"): all 10 `LumenLogicalCategory` items with semantic icons & counts
/// - Bottom pinned: ONLY "偏好设置" entry (strictly NO "本地资料库 · xx 条记录" or global footer, A54)
/// - Fixed-width `192` inner content container clipped by outer bounds so `380ms` continuous width
///   collapse shifts & fades cleanly without wrapping or squashing text (§17.3 / A52).
final class V15LibrarySidebarView: NSView {
  override var isFlipped: Bool { true }

  private let gradientLayer = CAGradientLayer()
  private let rightSeparatorLayer = CALayer()
  private let innerHost = V15FlippedContainerView()
  private let scrollView = NSScrollView()
  private let scrollDocView = V15FlippedContainerView()
  private let topStack = NSStackView()
  private let bottomArea = V15FlippedContainerView()

  private var libraryGroupLabel: NSTextField!
  private var typesGroupLabel: NSTextField!
  private var navButtons: [V15LibraryNavSection: V15SidebarNavButton] = [:]
  private var settingsButton: V15SidebarNavButton!

  private(set) var activeSection: V15LibraryNavSection = .all
  private var isDark = false
  private var isCollapsed = false

  var onSelectSection: ((V15LibraryNavSection) -> Void)?

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true
    layer?.masksToBounds = true

    let lightPts = V15Materials.gradientPoints(cssDegrees: V15LibTokens.light.sidebarGradDegrees, isFlipped: true)
    gradientLayer.startPoint = lightPts.0
    gradientLayer.endPoint = lightPts.1
    layer?.addSublayer(gradientLayer)

    rightSeparatorLayer.zPosition = 20
    layer?.addSublayer(rightSeparatorLayer)

    innerHost.wantsLayer = true
    innerHost.layer?.masksToBounds = false
    addSubview(innerHost)

    buildNavigation()
    applyTheme(isDark: V15Motion.isDarkTheme)
  }

  required init?(coder: NSCoder) { nil }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isCollapsed, bounds.width > 8 else { return nil }
    return super.hitTest(point)
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    gradientLayer.frame = bounds
    rightSeparatorLayer.frame = CGRect(x: max(0, bounds.width - 1), y: 0, width: 1, height: bounds.height)
    CATransaction.commit()

    // Keep innerHost locked at full 192pt width so text NEVER wraps or squeezes during collapse (§17.3)
    let fixedW = V15LibTokens.Layout.sidebarWidth
    innerHost.frame = NSRect(x: 0, y: 0, width: fixedW, height: bounds.height)

    let padTop = V15LibTokens.Sidebar.paddingTop
    let padRight = V15LibTokens.Sidebar.paddingRight
    let padBottom = V15LibTokens.Sidebar.paddingBottom
    let padLeft = V15LibTokens.Sidebar.paddingLeft
    let bottomH = V15LibTokens.Sidebar.buttonHeight + 10 + padBottom

    let scrollH = max(40, bounds.height - padTop - bottomH)
    scrollView.frame = NSRect(x: 0, y: padTop, width: fixedW, height: scrollH)

    let contentW = max(80, fixedW - padLeft - padRight)
    topStack.layoutSubtreeIfNeeded()
    let stackSize = topStack.fittingSize
    let docH = max(scrollH, ceil(stackSize.height) + 4)
    scrollDocView.frame = NSRect(x: 0, y: 0, width: fixedW, height: docH)
    topStack.frame = NSRect(x: padLeft, y: 0, width: contentW, height: ceil(stackSize.height))

    bottomArea.frame = NSRect(x: 0, y: max(padTop, bounds.height - bottomH), width: fixedW, height: bottomH)
    settingsButton.frame = NSRect(
      x: padLeft,
      y: 10,
      width: contentW,
      height: V15LibTokens.Sidebar.buttonHeight
    )
  }

  private func buildNavigation() {
    scrollView.hasVerticalScroller = true
    scrollView.hasHorizontalScroller = false
    scrollView.autohidesScrollers = true
    scrollView.drawsBackground = false
    scrollView.borderType = .noBorder
    scrollView.documentView = scrollDocView
    innerHost.addSubview(scrollView)

    topStack.orientation = .vertical
    topStack.alignment = .leading
    topStack.spacing = 0
    scrollDocView.addSubview(topStack)

    // Group 1: 资料库 (所有 / 已固定 / 最近)
    libraryGroupLabel = makeGroupLabel("资料库")
    topStack.addArrangedSubview(libraryGroupLabel)
    libraryGroupLabel.widthAnchor.constraint(equalTo: topStack.widthAnchor).isActive = true
    topStack.setCustomSpacing(V15LibTokens.Sidebar.groupLabelPaddingBottom, after: libraryGroupLabel)

    let libraryGroup = NSStackView()
    libraryGroup.orientation = .vertical
    libraryGroup.alignment = .leading
    libraryGroup.spacing = V15LibTokens.Sidebar.navGap

    let libraryEntries: [(V15LibraryNavSection, String, V15LibGlyph)] = [
      (.all, "所有", .allItems),
      (.pinned, "已固定", .pin),
      (.recent, "最近", .clock)
    ]
    for (sec, title, glyph) in libraryEntries {
      let btn = makeNavButton(section: sec, title: title, iconKind: .libGlyph(glyph))
      libraryGroup.addArrangedSubview(btn)
      btn.widthAnchor.constraint(equalTo: libraryGroup.widthAnchor).isActive = true
    }
    topStack.addArrangedSubview(libraryGroup)
    libraryGroup.widthAnchor.constraint(equalTo: topStack.widthAnchor).isActive = true
    topStack.setCustomSpacing(V15LibTokens.Sidebar.navGroupBottomSpacing, after: libraryGroup)

    // Group 2: 内容类型 (10 logical categories with semantic icons & counts)
    typesGroupLabel = makeGroupLabel("内容类型")
    topStack.addArrangedSubview(typesGroupLabel)
    typesGroupLabel.widthAnchor.constraint(equalTo: topStack.widthAnchor).isActive = true
    topStack.setCustomSpacing(V15LibTokens.Sidebar.groupLabelPaddingBottom, after: typesGroupLabel)

    let typesGroup = NSStackView()
    typesGroup.orientation = .vertical
    typesGroup.alignment = .leading
    typesGroup.spacing = V15LibTokens.Sidebar.navGap

    for category in LumenLogicalCategory.allCases {
      let sec = V15LibraryNavSection.category(category)
      let btn = makeNavButton(section: sec, title: category.label, iconKind: .category(category))
      typesGroup.addArrangedSubview(btn)
      btn.widthAnchor.constraint(equalTo: typesGroup.widthAnchor).isActive = true
    }
    topStack.addArrangedSubview(typesGroup)
    typesGroup.widthAnchor.constraint(equalTo: topStack.widthAnchor).isActive = true

    // Bottom pinned: ONLY 偏好设置 (strictly zero status block / footer, A54)
    innerHost.addSubview(bottomArea)
    settingsButton = makeNavButton(section: .settings, title: "偏好设置", iconKind: .libGlyph(.settings))
    settingsButton.setCount(nil)
    bottomArea.addSubview(settingsButton)

    setActiveSection(.all, animated: false)
  }

  private func makeGroupLabel(_ text: String) -> NSTextField {
    let field = NSTextField(labelWithString: "")
    field.isBordered = false
    field.drawsBackground = false
    field.isEditable = false
    field.isSelectable = false
    field.lineBreakMode = .byTruncatingTail
    field.maximumNumberOfLines = 1
    field.translatesAutoresizingMaskIntoConstraints = false

    let container = field
    updateGroupLabelText(container, text: text)
    return container
  }

  private func updateGroupLabelText(_ field: NSTextField, text: String) {
    let p = V15LibTokens.palette(isDark: isDark)
    // Source: `lumen-v15-exact-tokens.md` `.navlabel` -> `10px #8a98ad weight 600 uppercase letter-spacing .08em padding 0 10 8`
    let para = NSMutableParagraphStyle()
    para.firstLineHeadIndent = V15LibTokens.Sidebar.groupLabelPaddingH
    para.paragraphSpacing = V15LibTokens.Sidebar.groupLabelPaddingBottom
    field.attributedStringValue = NSAttributedString(
      string: text.uppercased(),
      attributes: [
        .font: NSFont.systemFont(ofSize: V15LibTokens.Sidebar.groupLabelFontSize, weight: .semibold),
        .foregroundColor: p.navGroupLabel,
        .kern: V15LibTokens.Sidebar.groupLabelKern,
        .paragraphStyle: para
      ]
    )
  }

  private func makeNavButton(
    section: V15LibraryNavSection,
    title: String,
    iconKind: V15SidebarNavButton.IconKind
  ) -> V15SidebarNavButton {
    let btn = V15SidebarNavButton(section: section, title: title, iconKind: iconKind)
    btn.onSelect = { [weak self] chosen in
      self?.onSelectSection?(chosen)
    }
    navButtons[section] = btn
    return btn
  }

  // MARK: Public State Updates

  func setActiveSection(_ section: V15LibraryNavSection, animated: Bool = true) {
    activeSection = section
    for (sec, btn) in navButtons {
      btn.setSelected(sec == section, animated: animated)
    }
  }

  func updateCounts(all: Int, pinned: Int, recent: Int, byCategory: [LumenLogicalCategory: Int]) {
    navButtons[.all]?.setCount(all)
    navButtons[.pinned]?.setCount(pinned)
    navButtons[.recent]?.setCount(recent)
    for cat in LumenLogicalCategory.allCases {
      let c = cat == .all ? all : (byCategory[cat] ?? 0)
      navButtons[.category(cat)]?.setCount(c)
    }
  }

  /// Updates smooth visual progress during `380ms` continuous collapse (`progress`: `1.0` = fully open, `0.0` = collapsed).
  func setCollapsePresentation(progress: CGFloat) {
    let clamped = max(0, min(1, progress))
    let shiftX = -(1.0 - clamped) * V15LibTokens.Layout.paneCollapseShiftX
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    innerHost.layer?.opacity = Float(clamped)
    innerHost.layer?.transform = CATransform3DMakeTranslation(shiftX, 0, 0)
    rightSeparatorLayer.opacity = Float(clamped)
    CATransaction.commit()
  }

  /// Marks sidebar collapsed for accessibility & removes all controls from keyboard focus (§17.3).
  func setCollapsedAccessibility(_ collapsed: Bool) {
    isCollapsed = collapsed
    setAccessibilityElement(false)
    setAccessibilityExpanded(!collapsed)
    for btn in navButtons.values {
      btn.setCollapsedOut(collapsed)
    }
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    let pts = V15Materials.gradientPoints(cssDegrees: p.sidebarGradDegrees, isFlipped: true)
    gradientLayer.startPoint = pts.0
    gradientLayer.endPoint = pts.1
    gradientLayer.colors = [p.sidebarGradStart.cgColor, p.sidebarGradEnd.cgColor]
    gradientLayer.locations = [0.0, NSNumber(value: Double(p.sidebarGradEndLocation))]
    rightSeparatorLayer.backgroundColor = p.line.cgColor
    CATransaction.commit()

    updateGroupLabelText(libraryGroupLabel, text: "资料库")
    updateGroupLabelText(typesGroupLabel, text: "内容类型")
    for btn in navButtons.values {
      btn.applyTheme(isDark: isDark)
    }
  }
}
