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

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func hitTest(_ point: NSPoint) -> NSView? {
    guard !isHidden, !isCollapsedOut else { return nil }
    return frame.contains(point) ? self : nil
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

// MARK: - V15 Sidebar Brand Header (.brand + .mark)

/// Sidebar brand header strictly matching `paste-lumen-v15.html` `.brand` / `.brand .mark`:
/// - `display: flex; align-items: center; gap: 11px; padding: 0 4px 20px`
/// - Mark `29×29`, `border-radius: 13`, gradient `145deg #bce9ff → #8199fa 55% → #b9a0fd`,
///   shadow `0 4px 16px #84b5ff50`, reusing V15 `.logo` vector mark (`V15Glyphs.actionImage(.logo, ...)`).
/// - Title `"Lumen"`: `15px`, weight `660` (`.semibold`), `letter-spacing: -.045em` (`kern: -0.675`).
/// - Tagline `<small>` is `display: none` in final V15 CSS (not rendered).
private final class V15SidebarBrandView: NSView {
  override var isFlipped: Bool { true }

  private let markShadowLayer = CALayer()
  private let markGradientLayer = CAGradientLayer()
  private let markIconView = NSImageView()
  private let titleLabel = NSTextField(labelWithString: "")

  private var isDark = false

  static let totalHeight: CGFloat = V15LibTokens.Sidebar.brandMarkSize + V15LibTokens.Sidebar.brandPaddingBottom

  override init(frame frameRect: NSRect) {
    super.init(frame: NSRect(x: 0, y: 0, width: 160, height: Self.totalHeight))
    wantsLayer = true
    layer?.masksToBounds = false

    markShadowLayer.backgroundColor = NSColor.clear.cgColor
    layer?.addSublayer(markShadowLayer)

    let pts = V15Materials.gradientPoints(cssDegrees: V15LibTokens.Sidebar.brandMarkGradDegrees, isFlipped: true)
    markGradientLayer.startPoint = pts.0
    markGradientLayer.endPoint = pts.1
    markGradientLayer.colors = V15LibTokens.Sidebar.brandMarkGradStops.map { $0.1.cgColor }
    markGradientLayer.locations = V15LibTokens.Sidebar.brandMarkGradStops.map { NSNumber(value: Double($0.0)) }
    markGradientLayer.cornerRadius = V15LibTokens.Sidebar.brandMarkCornerRadius
    markGradientLayer.masksToBounds = true
    layer?.addSublayer(markGradientLayer)

    markIconView.imageScaling = .scaleProportionallyDown
    markIconView.image = V15Glyphs.actionImage(
      .logo,
      size: V15LibTokens.Sidebar.brandMarkGlyphSize,
      color: .white,
      strokeWidth: 1.85
    )
    addSubview(markIconView)

    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    titleLabel.lineBreakMode = .byTruncatingTail
    titleLabel.maximumNumberOfLines = 1
    addSubview(titleLabel)

    applyTheme(isDark: V15Motion.isDarkTheme)
    layoutBrand()
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    layoutBrand()
  }

  private func layoutBrand() {
    let padH = V15LibTokens.Sidebar.brandPaddingH
    let markS = V15LibTokens.Sidebar.brandMarkSize
    let glyphS = V15LibTokens.Sidebar.brandMarkGlyphSize
    let markRect = CGRect(x: padH, y: 0, width: markS, height: markS)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    markShadowLayer.frame = markRect
    markGradientLayer.frame = markRect
    V15Materials.applyShadow(
      to: markShadowLayer,
      spec: V15LibTokens.Sidebar.brandMarkShadow,
      cornerRadius: V15LibTokens.Sidebar.brandMarkCornerRadius
    )
    CATransaction.commit()

    markIconView.frame = NSRect(
      x: markRect.minX + floor((markS - glyphS) * 0.5),
      y: markRect.minY + floor((markS - glyphS) * 0.5),
      width: glyphS,
      height: glyphS
    )

    let textX = markRect.maxX + V15LibTokens.Sidebar.brandGap
    titleLabel.frame = NSRect(
      x: textX,
      y: floor((markS - 19) * 0.5),
      width: max(40, bounds.width - textX - padH),
      height: 19
    )
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    // Source: `paste-lumen-v15.html` `.brand strong`: `15px`, weight `660`, `letter-spacing: -.045em`
    titleLabel.attributedStringValue = NSAttributedString(
      string: "Lumen",
      attributes: [
        .font: NSFont.systemFont(ofSize: V15LibTokens.Sidebar.brandTitleFontSize, weight: .semibold),
        .foregroundColor: p.ink,
        .kern: V15LibTokens.Sidebar.brandTitleKern
      ]
    )
  }
}

// MARK: - V15 Library Sidebar View (.sidebar)

/// Native Library left navigation sidebar (`width: 192`).
/// Strictly implements:
/// - `padding: 23 15 15 17` (`lumen-v15-exact-tokens.md` line 188)
/// - Top `.brand` header (`29×29` radius `13` mark + `"Lumen"` `15pt/660/-0.045em`, `gap: 11`, `padding: 0 4 20`)
/// - Light `linear-gradient(155deg, #ecf1fa, #f6f8fc 70%)` / Dark `linear-gradient(145deg, #18263a, #121b2a)`
/// - Group 1 ("资料库"): 所有记录 / 已固定 / 最近记录 (`gap: 3`, bottom margin `25`)
/// - Group 2 ("内容类型"): 9 concrete `LumenLogicalCategory` items with semantic icons & counts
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
  private let brandView = V15SidebarBrandView()
  private let bottomArea = V15FlippedContainerView()

  private var libraryGroupLabel: NSTextField!
  private var typesGroupLabel: NSTextField!
  private var libraryButtons: [V15SidebarNavButton] = []
  private var typeButtons: [V15SidebarNavButton] = []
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

    let glowMargin: CGFloat = 6
    let scrollH = max(40, bounds.height - (padTop - glowMargin) - bottomH)
    scrollView.frame = NSRect(x: 0, y: padTop - glowMargin, width: fixedW, height: scrollH)

    let contentW = max(80, fixedW - padLeft - padRight)
    let btnH = V15LibTokens.Sidebar.buttonHeight
    let navGap = V15LibTokens.Sidebar.navGap
    let labelH: CGFloat = 14
    let labelGap = V15LibTokens.Sidebar.groupLabelPaddingBottom
    var y: CGFloat = glowMargin

    // Top `.brand` header (`29×29` radius 13 mark + "Lumen" 15/660/-0.045em, padding 0 4 20)
    brandView.frame = NSRect(x: padLeft, y: y, width: contentW, height: V15SidebarBrandView.totalHeight)
    y += V15SidebarBrandView.totalHeight

    // Group 1: 资料库
    libraryGroupLabel.frame = NSRect(x: padLeft, y: y, width: contentW, height: labelH)
    y += labelH + labelGap
    for (idx, btn) in libraryButtons.enumerated() {
      btn.frame = NSRect(x: padLeft, y: y, width: contentW, height: btnH)
      y += btnH + (idx < libraryButtons.count - 1 ? navGap : 0)
    }
    y += V15LibTokens.Sidebar.navGroupBottomSpacing

    // Group 2: 内容类型 (10 logical categories)
    typesGroupLabel.frame = NSRect(x: padLeft, y: y, width: contentW, height: labelH)
    y += labelH + labelGap
    for (idx, btn) in typeButtons.enumerated() {
      btn.frame = NSRect(x: padLeft, y: y, width: contentW, height: btnH)
      y += btnH + (idx < typeButtons.count - 1 ? navGap : 0)
    }

    let docH = max(scrollH, y + 8)
    scrollDocView.frame = NSRect(x: 0, y: 0, width: fixedW, height: docH)

    bottomArea.frame = NSRect(x: 0, y: max(padTop, bounds.height - bottomH), width: fixedW, height: bottomH)
    settingsButton.frame = NSRect(
      x: padLeft,
      y: 10,
      width: contentW,
      height: btnH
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

    // Top `.brand` header
    scrollDocView.addSubview(brandView)

    // Group 1: 资料库 (所有记录 / 已固定 / 最近记录)
    libraryGroupLabel = makeGroupLabel("资料库")
    scrollDocView.addSubview(libraryGroupLabel)

    let libraryEntries: [(V15LibraryNavSection, String, V15LibGlyph)] = [
      (.all, "所有记录", .allItems),
      (.pinned, "已固定", .pin),
      (.recent, "最近记录", .clock)
    ]
    for (sec, title, glyph) in libraryEntries {
      let btn = makeNavButton(section: sec, title: title, iconKind: .libGlyph(glyph))
      scrollDocView.addSubview(btn)
      libraryButtons.append(btn)
    }

    // Group 2: 内容类型 (`paste-lumen-v15.html` `orbitTypes.slice(1)` -> 9 concrete categories, excluding 全部)
    typesGroupLabel = makeGroupLabel("内容类型")
    scrollDocView.addSubview(typesGroupLabel)

    for category in LumenLogicalCategory.filterableCategories {
      let sec = V15LibraryNavSection.category(category)
      let btn = makeNavButton(section: sec, title: category.label, iconKind: .category(category))
      scrollDocView.addSubview(btn)
      typeButtons.append(btn)
    }

    // Bottom pinned: ONLY 偏好设置 (`paste-lumen-v15.html` line 313, strictly zero status block / footer, A54)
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
    updateGroupLabelText(field, text: text)
    return field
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
    for cat in LumenLogicalCategory.filterableCategories {
      navButtons[.category(cat)]?.setCount(byCategory[cat] ?? 0)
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

    brandView.applyTheme(isDark: isDark)
    updateGroupLabelText(libraryGroupLabel, text: "资料库")
    updateGroupLabelText(typesGroupLabel, text: "内容类型")
    for btn in navButtons.values {
      btn.applyTheme(isDark: isDark)
    }
  }
}
