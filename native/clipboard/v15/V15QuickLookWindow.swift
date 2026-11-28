import AppKit
import CoreGraphics
import Foundation
import QuartzCore

// MARK: - V15 Quick Look Source & Exact Peek Modal Tokens

/// Identifies which surface invoked Quick Look so the primary footer action and focus
/// restoration follow `paste-lumen-v15.html` (`showPeek`) and `README-Lumen-V15.md` (§3.3 / §7 / §13.1):
/// - `.library`: primary action is `"复制"` (stays open, shows `.check` + `"已复制"` for ~1.1s).
/// - `.orbit`: primary action is `"粘贴"` (copies to OS clipboard, shows brief confirmation, then dismisses Quick Look + Orbit to hand off focus).
enum V15QuickLookSource {
  case library
  case orbit
}

/// Verbatim visual & motion tokens for the V15 Quick Look peek modal shell.
/// Sources:
/// - `docs/design/v15/paste-lumen-v15.html` (`.modal`, `.peek-modal`, `.detail-preview`, `.modal-actions`, `.secondary`, `.primary`, `body` / `body.dark`)
/// - `docs/design/v15/README-Lumen-V15.md` (§3.3, §5.1, §7, §8, §13.1, §13.3, §14.3, §19.2)
private enum V15QLTokens {

  struct Palette {
    /// `--surface`: `#ffffff` (light) / `#1c293c` (dark)
    let surface: NSColor
    /// `--base`: `#f5f7fb` (light) / `#141e2d` (dark)
    let base: NSColor
    /// `--line`: `#e6ebf2` (light) / `#2c3c52` (dark)
    let line: NSColor
    /// `--ink`: `#17243a` (light) / `#e3ebfa` (dark)
    let ink: NSColor
    /// `--muted`: `#738198` (light) / `#91a1bc` (dark)
    let muted: NSColor
    /// Subtle hairline border in dark mode so the floating card edge separates cleanly from dark wallpapers
    let cardRimBorder: NSColor?
    /// `.secondary:hover`: `#dce6f43d` (light) / `#ffffff14` (dark)
    let secondaryHoverBg: NSColor
    /// `.primary` / `.primary:hover`
    let primaryBg: NSColor
    let primaryHoverBg: NSColor
    /// `.nicon:hover` / active tint
    let navHoverBg: NSColor
    let navActiveFg: NSColor
    /// §13.1 danger text (`#b34759` / `#f0a0ab`) for explicit inline failure feedback
    let danger: NSColor
  }

  static let light = Palette(
    surface: V15Color.hex("#ffffff"),
    base: V15Color.hex("#f5f7fb"),
    line: V15Color.hex("#e6ebf2"),
    ink: V15Color.hex("#17243a"),
    muted: V15Color.hex("#738198"),
    cardRimBorder: nil,
    secondaryHoverBg: V15Color.hex("#dce6f43d"),
    primaryBg: V15Color.hex("#5279df"),
    primaryHoverBg: V15Color.hex("#3e65cf"),
    navHoverBg: V15Color.hex("#8192bf20"),
    navActiveFg: V15Color.hex("#5273cf"),
    danger: V15Color.hex("#b34759")
  )

  static let dark = Palette(
    surface: V15Color.hex("#1c293c"),
    base: V15Color.hex("#141e2d"),
    line: V15Color.hex("#2c3c52"),
    ink: V15Color.hex("#e3ebfa"),
    muted: V15Color.hex("#91a1bc"),
    cardRimBorder: V15Color.hex("#ffffff1c"),
    secondaryHoverBg: V15Color.hex("#ffffff14"),
    primaryBg: V15Color.hex("#5279df"),
    primaryHoverBg: V15Color.hex("#3e65cf"),
    navHoverBg: V15Color.hex("#8192bf24"),
    navActiveFg: V15Color.hex("#92a7ff"),
    danger: V15Color.hex("#f0a0ab")
  )

  static func palette(isDark: Bool) -> Palette {
    isDark ? dark : light
  }

  // Container geometry (`.modal` + `.peek-modal .modal`)
  static let defaultCardWidth: CGFloat = 640
  static let maxScreenWidthRatio: CGFloat = 0.90
  static let minCardWidth: CGFloat = 420
  static let minCardHeight: CGFloat = 279 // chrome(144) + contentMinHeight(135)
  static let cardCornerRadius: CGFloat = 19
  static let cardPadding: CGFloat = 23
  static let cardShadow = V15ShadowSpec(
    offsetX: 0,
    offsetY: 24,
    blurRadius: 85,
    color: V15Color.hex("#07182c55")
  )

  // Transparent shadow gutter around the floating card inside the borderless panel so
  // `0 24px 85px #07182c55` and entrance scale never clip.
  static let shadowGutterLeft: CGFloat = 56
  static let shadowGutterRight: CGFloat = 56
  static let shadowGutterTop: CGFloat = 34
  static let shadowGutterBottom: CGFloat = 78

  // Title row (`h2` + optional multi-item `‹ 2 / 5 ›`)
  static let titleRowHeight: CGFloat = 32
  static let titleFontSize: CGFloat = 20
  static let titleKern: CGFloat = -0.80 // -0.04em * 20pt
  static let titleBottomMargin: CGFloat = 15
  static let navHitSize: CGFloat = 32
  static let navGlyphSize: CGFloat = 18
  static let navCornerRadius: CGFloat = 9
  static let navGap: CGFloat = 4

  // Content well (`.detail-preview`)
  static let contentCornerRadius: CGFloat = 12
  static let contentPadding: CGFloat = 14
  static let contentMinHeight: CGFloat = 135
  /// Compact content ceiling matching prototype `.detail-preview { max-height: 240px }` (text / code / generic file).
  static let contentCompactHeight: CGFloat = 240
  /// Documented native Quick Look expansion ceiling for real interactive previews
  /// (media / PDF / Office / archive / folder / URL / image / CSV / color / collection).
  static let contentRichHeight: CGFloat = 420

  // Bottom action row (`.modal-actions`)
  static let footerTopMargin: CGFloat = 15
  static let footerRowHeight: CGFloat = 34
  static let footerGap: CGFloat = 8

  static let secondaryPaddingV: CGFloat = 9
  static let secondaryPaddingH: CGFloat = 12
  static let secondaryCornerRadius: CGFloat = 9
  static let secondaryFontSize: CGFloat = 12

  static let primaryPaddingV: CGFloat = 9
  static let primaryPaddingH: CGFloat = 14
  static let primaryCornerRadius: CGFloat = 10
  static let primaryFontSize: CGFloat = 12
  static let primaryGap: CGFloat = 7
  static let primaryIconSize: CGFloat = 15
  static let primaryShadow = V15ShadowSpec(
    offsetX: 0,
    offsetY: 4,
    blurRadius: 10,
    color: V15Color.hex("#5379de25")
  )
  static let primaryHoverShadow = V15ShadowSpec(
    offsetX: 0,
    offsetY: 7,
    blurRadius: 18,
    color: V15Color.hex("#5379de40")
  )

  static let focusRingColor = V15Color.hex("#6c9eff")

  // Motion timings (`appIn` 0.25s -> native 220ms fade + slight scale, interruptible)
  static let enterDuration: TimeInterval = 0.22
  static let enterScaleFrom: CGFloat = 0.972
  static let exitDuration: TimeInterval = 0.16
  static let exitScaleTo: CGFloat = 0.980
  static let switchDuration: TimeInterval = 0.19
  static let copyConfirmedDuration: TimeInterval = 1.1
  static let orbitPasteDismissDelay: TimeInterval = 0.22
  static let errorDisplayDuration: TimeInterval = 4.2
}

// MARK: - V15 Quick Look Self-Contained Vector Glyphs (24×24 Optical Grid)

private enum V15QLGlyph: String {
  case chevronLeft   // HTML `paths.left`:  M14.5 6.75 L9.25 12 L14.5 17.25
  case chevronRight  // HTML `paths.right`: M9.5 6.75 L14.75 12 L9.5 17.25
  case copy          // HTML V12 `paths.copy`
  case check         // HTML `paths.check`
}

private enum V15QLGlyphs {
  private static let cache = NSCache<NSString, NSImage>()

  static func image(
    _ glyph: V15QLGlyph,
    size: CGFloat,
    color: NSColor,
    strokeWidth: CGFloat = 1.65
  ) -> NSImage {
    let rgb = color.usingColorSpace(.sRGB) ?? color
    let ck = String(
      format: "%02x%02x%02x%02x",
      Int(round(rgb.redComponent * 255)),
      Int(round(rgb.greenComponent * 255)),
      Int(round(rgb.blueComponent * 255)),
      Int(round(rgb.alphaComponent * 255))
    )
    let key = "ql:\(glyph.rawValue):\(Int(round(size * 10))):\(Int(round(strokeWidth * 100))):\(ck)" as NSString
    if let cached = cache.object(forKey: key) {
      return cached
    }
    let img = NSImage(size: NSSize(width: size, height: size), flipped: true) { _ in
      guard let ctx = NSGraphicsContext.current?.cgContext else { return false }
      let s = size / 24.0
      ctx.saveGState()
      ctx.scaleBy(x: s, y: s)
      ctx.setStrokeColor(color.cgColor)
      ctx.setFillColor(color.cgColor)
      ctx.setLineWidth(strokeWidth)
      ctx.setLineCap(.round)
      ctx.setLineJoin(.round)
      switch glyph {
      case .chevronLeft:
        ctx.move(to: CGPoint(x: 14.5, y: 6.75))
        ctx.addLine(to: CGPoint(x: 9.25, y: 12.0))
        ctx.addLine(to: CGPoint(x: 14.5, y: 17.25))
        ctx.strokePath()
      case .chevronRight:
        ctx.move(to: CGPoint(x: 9.5, y: 6.75))
        ctx.addLine(to: CGPoint(x: 14.75, y: 12.0))
        ctx.addLine(to: CGPoint(x: 9.5, y: 17.25))
        ctx.strokePath()
      case .copy:
        ctx.addPath(CGPath(roundedRect: CGRect(x: 8.25, y: 8.25, width: 11.5, height: 11.5), cornerWidth: 2.65, cornerHeight: 2.65, transform: nil))
        ctx.move(to: CGPoint(x: 15.75, y: 5.6))
        ctx.addLine(to: CGPoint(x: 15.75, y: 5.2))
        ctx.addArc(tangent1End: CGPoint(x: 15.75, y: 3.25), tangent2End: CGPoint(x: 13.8, y: 3.25), radius: 1.95)
        ctx.addLine(to: CGPoint(x: 5.6, y: 3.25))
        ctx.addArc(tangent1End: CGPoint(x: 3.25, y: 3.25), tangent2End: CGPoint(x: 3.25, y: 5.6), radius: 2.35)
        ctx.addLine(to: CGPoint(x: 3.25, y: 13.8))
        ctx.addArc(tangent1End: CGPoint(x: 3.25, y: 15.75), tangent2End: CGPoint(x: 5.2, y: 15.75), radius: 1.95)
        ctx.addLine(to: CGPoint(x: 5.6, y: 15.75))
        ctx.strokePath()
      case .check:
        ctx.move(to: CGPoint(x: 5, y: 12))
        ctx.addLine(to: CGPoint(x: 9, y: 16))
        ctx.addLine(to: CGPoint(x: 19, y: 6))
        ctx.strokePath()
      }
      ctx.restoreGState()
      return true
    }
    cache.setObject(img, forKey: key)
    return img
  }
}

// MARK: - V15 Quick Look Interactive Controls

/// Compact `32×32` navigation arrow button (`18×18` chevron icon, `9` corner radius, hover/press/focus/tooltip).
private final class V15QLNavIconButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { isEnabled && !isHidden }

  private let bgLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()

  private let glyph: V15QLGlyph
  private let tooltipText: String
  private var isDark = false
  private var isHovered = false
  private var isPressed = false
  private var isEnabled = true

  var onAction: (() -> Void)?

  init(glyph: V15QLGlyph, tooltip: String, accessibleName: String) {
    self.glyph = glyph
    self.tooltipText = tooltip
    let s = V15QLTokens.navHitSize
    super.init(frame: NSRect(x: 0, y: 0, width: s, height: s))
    wantsLayer = true
    layer?.masksToBounds = false

    bgLayer.cornerRadius = V15QLTokens.navCornerRadius
    bgLayer.cornerCurve = .continuous
    layer?.addSublayer(bgLayer)

    focusLayer.cornerRadius = V15QLTokens.navCornerRadius + 1
    focusLayer.cornerCurve = .continuous
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15QLTokens.focusRingColor.cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    setAccessibilityElement(true)
    setAccessibilityRole(.button)
    setAccessibilityLabel(accessibleName)
    setAccessibilityHelp(tooltip)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    layoutParts()
    applyVisualState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    layoutParts()
  }

  private func layoutParts() {
    let gs = V15QLTokens.navGlyphSize
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    iconView.frame = NSRect(
      x: floor((bounds.width - gs) * 0.5),
      y: floor((bounds.height - gs) * 0.5),
      width: gs,
      height: gs
    )
    CATransaction.commit()
  }

  func setEnabled(_ enabled: Bool) {
    isEnabled = enabled
    setAccessibilityEnabled(enabled)
    if !enabled {
      isHovered = false
      isPressed = false
      V15LibraryTooltipController.shared.hide(for: self)
    }
    applyVisualState(animated: false)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    applyVisualState(animated: false)
  }

  override func becomeFirstResponder() -> Bool {
    let ok = super.becomeFirstResponder()
    if ok {
      focusLayer.opacity = 1
      V15LibraryTooltipController.shared.schedule(text: tooltipText, for: self)
    }
    return ok
  }

  override func resignFirstResponder() -> Bool {
    let ok = super.resignFirstResponder()
    focusLayer.opacity = 0
    V15LibraryTooltipController.shared.hide(for: self)
    return ok
  }

  override func keyDown(with event: NSEvent) {
    if isEnabled && (event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76) {
      onAction?()
      return
    }
    super.keyDown(with: event)
  }

  override func mouseEntered(with event: NSEvent) {
    guard isEnabled else { return }
    isHovered = true
    applyVisualState(animated: true)
    V15LibraryTooltipController.shared.schedule(text: tooltipText, for: self)
  }

  override func mouseExited(with event: NSEvent) {
    isHovered = false
    isPressed = false
    applyVisualState(animated: true)
    V15LibraryTooltipController.shared.hide(for: self)
  }

  override func mouseDown(with event: NSEvent) {
    guard isEnabled else { return }
    isPressed = true
    V15LibraryTooltipController.shared.hide(for: self)
    applyVisualState(animated: true)
  }

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyVisualState(animated: true)
    guard isEnabled, wasPressed else { return }
    if bounds.contains(convert(event.locationInWindow, from: nil)) {
      onAction?()
    }
  }

  override func accessibilityPerformPress() -> Bool {
    guard isEnabled else { return false }
    onAction?()
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15QLTokens.palette(isDark: isDark)
    let bg: NSColor = (isEnabled && isHovered) ? p.navHoverBg : .clear
    let fg: NSColor = !isEnabled
      ? p.muted.withAlphaComponent(0.35)
      : (isHovered ? p.navActiveFg : p.muted)

    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    bgLayer.backgroundColor = bg.cgColor
    if let l = layer {
      let scale: CGFloat = isPressed ? 0.91 : 1.0
      var t = CATransform3DIdentity
      if abs(scale - 1.0) > 0.001 {
        t = CATransform3DTranslate(t, bounds.midX, bounds.midY, 0)
        t = CATransform3DScale(t, scale, scale, 1)
        t = CATransform3DTranslate(t, -bounds.midX, -bounds.midY, 0)
      }
      l.transform = t
    }
    CATransaction.commit()

    iconView.image = V15QLGlyphs.image(glyph, size: V15QLTokens.navGlyphSize, color: fg, strokeWidth: 1.65)
    alphaValue = isEnabled ? 1.0 : 0.7
  }
}

/// Secondary button verbatim matching `.secondary`:
/// `background: var(--surface); border: 1px solid var(--line); padding: 9px 12px; border-radius: 9px; font-size: 12px`
private final class V15QLSecondaryButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isHidden }

  private let bgLayer = CALayer()
  private let focusLayer = CALayer()
  private let titleLabel = NSTextField(labelWithString: "")

  private var isDark = false
  private var isHovered = false
  private var isPressed = false

  var onAction: (() -> Void)?

  init(title: String, accessibleName: String) {
    super.init(frame: NSRect(x: 0, y: 0, width: 64, height: V15QLTokens.footerRowHeight))
    wantsLayer = true
    layer?.masksToBounds = false

    bgLayer.cornerRadius = V15QLTokens.secondaryCornerRadius
    bgLayer.cornerCurve = .continuous
    bgLayer.borderWidth = 1
    layer?.addSublayer(bgLayer)

    focusLayer.cornerRadius = V15QLTokens.secondaryCornerRadius + 1
    focusLayer.cornerCurve = .continuous
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15QLTokens.focusRingColor.cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    titleLabel.stringValue = title
    titleLabel.font = .systemFont(ofSize: V15QLTokens.secondaryFontSize, weight: .regular)
    titleLabel.alignment = .center
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    addSubview(titleLabel)

    setAccessibilityElement(true)
    setAccessibilityRole(.button)
    setAccessibilityLabel(accessibleName)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyVisualState(animated: false)
    layoutParts()
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize {
    titleLabel.sizeToFit()
    let textW = ceil(titleLabel.frame.width)
    let textH = ceil(titleLabel.frame.height)
    let w = max(56, textW + V15QLTokens.secondaryPaddingH * 2)
    let h = max(V15QLTokens.footerRowHeight, textH + V15QLTokens.secondaryPaddingV * 2)
    return NSSize(width: w, height: h)
  }

  override func layout() {
    super.layout()
    layoutParts()
  }

  private func layoutParts() {
    titleLabel.sizeToFit()
    let th = ceil(titleLabel.frame.height)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    CATransaction.commit()
    titleLabel.frame = NSRect(
      x: V15QLTokens.secondaryPaddingH,
      y: floor((bounds.height - th) * 0.5),
      width: max(20, bounds.width - V15QLTokens.secondaryPaddingH * 2),
      height: th
    )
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
    if event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76 {
      onAction?()
      return
    }
    super.keyDown(with: event)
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
    if wasPressed, bounds.contains(convert(event.locationInWindow, from: nil)) {
      onAction?()
    }
  }

  override func accessibilityPerformPress() -> Bool {
    onAction?()
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15QLTokens.palette(isDark: isDark)
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    bgLayer.backgroundColor = (isHovered ? p.secondaryHoverBg : p.surface).cgColor
    bgLayer.borderColor = p.line.cgColor
    if let l = layer {
      let scale: CGFloat = isPressed ? 0.95 : 1.0
      var t = CATransform3DIdentity
      if abs(scale - 1.0) > 0.001 {
        t = CATransform3DTranslate(t, bounds.midX, bounds.midY, 0)
        t = CATransform3DScale(t, scale, scale, 1)
        t = CATransform3DTranslate(t, -bounds.midX, -bounds.midY, 0)
      }
      l.transform = t
    }
    CATransaction.commit()
    titleLabel.textColor = p.ink
  }
}

/// Primary action button verbatim matching `.primary`:
/// `background: #5279df; color: white; padding: 9px 14px; border-radius: 10px; font: 12px/600; gap: 7px; box-shadow: 0 4px 10px #5379de25`
private final class V15QLPrimaryButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { !isHidden }

  private let shadowLayer = CALayer()
  private let bgLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()
  private let titleLabel = NSTextField(labelWithString: "")

  private var glyph: V15QLGlyph = .copy
  private var isDark = false
  private var isHovered = false
  private var isPressed = false
  private var isConfirmed = false

  var onAction: (() -> Void)?

  init(title: String, glyph: V15QLGlyph = .copy) {
    self.glyph = glyph
    super.init(frame: NSRect(x: 0, y: 0, width: 88, height: V15QLTokens.footerRowHeight))
    wantsLayer = true
    layer?.masksToBounds = false

    shadowLayer.backgroundColor = NSColor.clear.cgColor
    layer?.addSublayer(shadowLayer)

    bgLayer.cornerRadius = V15QLTokens.primaryCornerRadius
    bgLayer.cornerCurve = .continuous
    layer?.addSublayer(bgLayer)

    focusLayer.cornerRadius = V15QLTokens.primaryCornerRadius + 1
    focusLayer.cornerCurve = .continuous
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15QLTokens.focusRingColor.cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    titleLabel.stringValue = title
    titleLabel.font = .systemFont(ofSize: V15QLTokens.primaryFontSize, weight: .semibold)
    titleLabel.textColor = .white
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    addSubview(titleLabel)

    setAccessibilityElement(true)
    setAccessibilityRole(.button)
    setAccessibilityLabel(title)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
    applyVisualState(animated: false)
    layoutParts()
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize {
    titleLabel.sizeToFit()
    let textW = ceil(titleLabel.frame.width)
    let textH = ceil(titleLabel.frame.height)
    let w = max(
      76,
      V15QLTokens.primaryPaddingH * 2 + V15QLTokens.primaryIconSize + V15QLTokens.primaryGap + textW
    )
    let h = max(V15QLTokens.footerRowHeight, textH + V15QLTokens.primaryPaddingV * 2)
    return NSSize(width: w, height: h)
  }

  override func layout() {
    super.layout()
    layoutParts()
  }

  private func layoutParts() {
    titleLabel.sizeToFit()
    let iconS = V15QLTokens.primaryIconSize
    let gap = V15QLTokens.primaryGap
    let textW = ceil(titleLabel.frame.width)
    let textH = ceil(titleLabel.frame.height)
    let contentW = iconS + gap + textW
    let startX = floor((bounds.width - contentW) * 0.5)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    shadowLayer.frame = bounds
    bgLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    V15Materials.applyShadow(
      to: shadowLayer,
      spec: isHovered ? V15QLTokens.primaryHoverShadow : V15QLTokens.primaryShadow,
      cornerRadius: V15QLTokens.primaryCornerRadius
    )
    CATransaction.commit()

    iconView.frame = NSRect(
      x: startX,
      y: floor((bounds.height - iconS) * 0.5),
      width: iconS,
      height: iconS
    )
    titleLabel.frame = NSRect(
      x: startX + iconS + gap,
      y: floor((bounds.height - textH) * 0.5),
      width: textW,
      height: textH
    )
  }

  func configure(title: String, glyph: V15QLGlyph, confirmed: Bool, animated: Bool = true) {
    titleLabel.stringValue = title
    self.glyph = glyph
    self.isConfirmed = confirmed
    setAccessibilityLabel(title)
    applyVisualState(animated: animated)
    layoutParts()
    if confirmed && animated && V15Motion.isEnabled, let l = layer {
      let pop = CAKeyframeAnimation(keyPath: "transform.scale")
      pop.values = [1.0, 1.045, 1.0]
      pop.keyTimes = [0.0, 0.42, 1.0]
      pop.duration = 0.22
      pop.timingFunction = CAMediaTimingFunction(controlPoints: 0.2, 0.8, 0.2, 1.0)
      l.add(pop, forKey: "v15QLConfirmPop")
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
    if event.keyCode == 36 || event.keyCode == 49 || event.keyCode == 76 {
      onAction?()
      return
    }
    super.keyDown(with: event)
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
    if wasPressed, bounds.contains(convert(event.locationInWindow, from: nil)) {
      onAction?()
    }
  }

  override func accessibilityPerformPress() -> Bool {
    onAction?()
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15QLTokens.palette(isDark: isDark)
    let fill = (isHovered || isConfirmed) ? p.primaryHoverBg : p.primaryBg
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    bgLayer.backgroundColor = fill.cgColor
    V15Materials.applyShadow(
      to: shadowLayer,
      spec: isHovered ? V15QLTokens.primaryHoverShadow : V15QLTokens.primaryShadow,
      cornerRadius: V15QLTokens.primaryCornerRadius
    )
    if let l = layer {
      let scale: CGFloat = isPressed ? 0.95 : 1.0
      var t = CATransform3DIdentity
      if abs(scale - 1.0) > 0.001 {
        t = CATransform3DTranslate(t, bounds.midX, bounds.midY, 0)
        t = CATransform3DScale(t, scale, scale, 1)
        t = CATransform3DTranslate(t, -bounds.midX, -bounds.midY, 0)
      }
      l.transform = t
    }
    CATransaction.commit()
    iconView.image = V15QLGlyphs.image(glyph, size: V15QLTokens.primaryIconSize, color: .white, strokeWidth: 1.75)
  }
}

// MARK: - Borderless Floating Panel & Resizable Peek Card Host

private final class V15QuickLookPanel: NSPanel {
  var onKeyEvent: ((NSEvent) -> Bool)?

  override var canBecomeKey: Bool { true }
  override var canBecomeMain: Bool { false }

  override func sendEvent(_ event: NSEvent) {
    if event.type == .keyDown, let handler = onKeyEvent, handler(event) {
      return
    }
    super.sendEvent(event)
  }
}

/// Transparent flipped container view that provides:
/// - Exact outer shadow gutter for `0 24px 85px #07182c55` without clipping
/// - Smooth border-edge / corner resizing right on the visible `19pt` card perimeter
/// - Window dragging from the card header / padding chrome
/// - Drag-and-drop local file preview
private final class V15QuickLookHostView: NSView {
  override var isFlipped: Bool { true }

  struct ResizeEdges: OptionSet {
    let rawValue: Int
    static let left   = ResizeEdges(rawValue: 1 << 0)
    static let right  = ResizeEdges(rawValue: 1 << 1)
    static let top    = ResizeEdges(rawValue: 1 << 2)
    static let bottom = ResizeEdges(rawValue: 1 << 3)
  }

  let cardWrapperView = V15QLFlippedView()
  private let cardShadowLayer = CALayer()
  let cardSurfaceView = V15QLFlippedView()

  var onLayoutCard: ((NSSize) -> Void)?
  var onResizeCardToFrame: ((NSRect) -> Void)?
  var onDropFileURLs: (([URL]) -> Void)?
  var canDragWindowAtCardPoint: ((NSPoint) -> Bool)?

  private var activeResizeEdges: ResizeEdges = []
  private var resizeStartMouseScreen: NSPoint = .zero
  private var resizeStartPanelFrame: NSRect = .zero
  private let edgeHitBand: CGFloat = 7

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true
    layer?.masksToBounds = false
    registerForDraggedTypes([.fileURL])

    cardWrapperView.wantsLayer = true
    cardWrapperView.layer?.masksToBounds = false
    addSubview(cardWrapperView)

    cardShadowLayer.backgroundColor = NSColor.clear.cgColor
    cardWrapperView.layer?.addSublayer(cardShadowLayer)

    cardSurfaceView.wantsLayer = true
    cardSurfaceView.layer?.cornerRadius = V15QLTokens.cardCornerRadius
    cardSurfaceView.layer?.cornerCurve = .continuous
    cardSurfaceView.layer?.masksToBounds = true
    cardWrapperView.addSubview(cardSurfaceView)

    addTrackingArea(NSTrackingArea(
      rect: .zero,
      options: [.mouseMoved, .mouseEnteredAndExited, .activeAlways, .inVisibleRect],
      owner: self,
      userInfo: nil
    ))
  }

  required init?(coder: NSCoder) { nil }

  var cardRectInHost: NSRect {
    let w = max(120, bounds.width - V15QLTokens.shadowGutterLeft - V15QLTokens.shadowGutterRight)
    let h = max(120, bounds.height - V15QLTokens.shadowGutterTop - V15QLTokens.shadowGutterBottom)
    return NSRect(x: V15QLTokens.shadowGutterLeft, y: V15QLTokens.shadowGutterTop, width: w, height: h)
  }

  override func layout() {
    super.layout()
    let rect = cardRectInHost
    cardWrapperView.frame = rect

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    cardShadowLayer.frame = cardWrapperView.bounds
    V15Materials.applyShadow(
      to: cardShadowLayer,
      spec: V15QLTokens.cardShadow,
      cornerRadius: V15QLTokens.cardCornerRadius
    )
    CATransaction.commit()

    cardSurfaceView.frame = cardWrapperView.bounds
    onLayoutCard?(cardSurfaceView.bounds.size)
  }

  func applyTheme(isDark: Bool) {
    let p = V15QLTokens.palette(isDark: isDark)
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    cardSurfaceView.layer?.backgroundColor = p.surface.cgColor
    if let rim = p.cardRimBorder {
      cardSurfaceView.layer?.borderWidth = 0.5
      cardSurfaceView.layer?.borderColor = rim.cgColor
    } else {
      cardSurfaceView.layer?.borderWidth = 0
      cardSurfaceView.layer?.borderColor = nil
    }
    CATransaction.commit()
  }

  override func hitTest(_ point: NSPoint) -> NSView? {
    let local = convert(point, from: superview)
    // Intercept edge/corner hits directly on hostView so resizing takes priority over subviews near the rim
    if !resizeEdges(at: local).isEmpty {
      return self
    }
    guard cardRectInHost.contains(local) else {
      return nil
    }
    return super.hitTest(point)
  }

  private func resizeEdges(at point: NSPoint) -> ResizeEdges {
    let r = cardRectInHost
    let outer = r.insetBy(dx: -edgeHitBand, dy: -edgeHitBand)
    guard outer.contains(point) else { return [] }
    let inner = r.insetBy(dx: edgeHitBand, dy: edgeHitBand)
    if inner.contains(point) { return [] }

    var edges: ResizeEdges = []
    if point.x <= r.minX + edgeHitBand { edges.insert(.left) }
    if point.x >= r.maxX - edgeHitBand { edges.insert(.right) }
    if point.y <= r.minY + edgeHitBand { edges.insert(.top) }
    if point.y >= r.maxY - edgeHitBand { edges.insert(.bottom) }
    return edges
  }

  private func updateCursor(for edges: ResizeEdges) {
    if edges.isEmpty {
      NSCursor.arrow.set()
      return
    }
    let horiz = edges.contains(.left) || edges.contains(.right)
    let vert = edges.contains(.top) || edges.contains(.bottom)
    if horiz && !vert {
      NSCursor.resizeLeftRight.set()
    } else if vert && !horiz {
      NSCursor.resizeUpDown.set()
    } else {
      NSCursor.crosshair.set()
    }
  }

  override func mouseMoved(with event: NSEvent) {
    let pt = convert(event.locationInWindow, from: nil)
    updateCursor(for: resizeEdges(at: pt))
  }

  override func mouseExited(with event: NSEvent) {
    if activeResizeEdges.isEmpty {
      NSCursor.arrow.set()
    }
  }

  override func mouseDown(with event: NSEvent) {
    let pt = convert(event.locationInWindow, from: nil)
    let edges = resizeEdges(at: pt)
    if !edges.isEmpty, let win = window {
      activeResizeEdges = edges
      resizeStartMouseScreen = NSEvent.mouseLocation
      resizeStartPanelFrame = win.frame
      updateCursor(for: edges)
      return
    }
    let cardPt = cardSurfaceView.convert(event.locationInWindow, from: nil)
    if cardSurfaceView.bounds.contains(cardPt), canDragWindowAtCardPoint?(cardPt) == true {
      window?.performDrag(with: event)
      return
    }
    super.mouseDown(with: event)
  }

  override func mouseDragged(with event: NSEvent) {
    guard !activeResizeEdges.isEmpty else {
      super.mouseDragged(with: event)
      return
    }
    let now = NSEvent.mouseLocation
    let dx = now.x - resizeStartMouseScreen.x
    let dy = now.y - resizeStartMouseScreen.y // AppKit screen Y grows upward

    let gutterW = V15QLTokens.shadowGutterLeft + V15QLTokens.shadowGutterRight
    let gutterH = V15QLTokens.shadowGutterTop + V15QLTokens.shadowGutterBottom
    let vis = window?.screen?.visibleFrame ?? NSScreen.main?.visibleFrame
    let minW = V15QLTokens.minCardWidth + gutterW
    let minH = V15QLTokens.minCardHeight + gutterH
    let maxW = max(minW, (vis?.width ?? 1440) * 0.94 + gutterW)
    let maxH = max(minH, (vis?.height ?? 900) * 0.90 + gutterH)

    var next = resizeStartPanelFrame
    if activeResizeEdges.contains(.right) {
      next.size.width = max(minW, min(maxW, resizeStartPanelFrame.width + dx))
    }
    if activeResizeEdges.contains(.left) {
      let proposedW = max(minW, min(maxW, resizeStartPanelFrame.width - dx))
      next.origin.x = resizeStartPanelFrame.maxX - proposedW
      next.size.width = proposedW
    }
    // Note: In flipped view coords `.top` is visual top edge (maxY in AppKit screen coords)
    if activeResizeEdges.contains(.top) {
      next.size.height = max(minH, min(maxH, resizeStartPanelFrame.height + dy))
    }
    if activeResizeEdges.contains(.bottom) {
      let proposedH = max(minH, min(maxH, resizeStartPanelFrame.height - dy))
      next.origin.y = resizeStartPanelFrame.maxY - proposedH
      next.size.height = proposedH
    }
    onResizeCardToFrame?(next)
  }

  override func mouseUp(with event: NSEvent) {
    if !activeResizeEdges.isEmpty {
      activeResizeEdges = []
      let pt = convert(event.locationInWindow, from: nil)
      updateCursor(for: resizeEdges(at: pt))
      return
    }
    super.mouseUp(with: event)
  }

  override func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
    sender.draggingPasteboard.canReadObject(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) ? .copy : []
  }

  override func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
    guard let urls = sender.draggingPasteboard.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL],
          !urls.isEmpty else {
      return false
    }
    onDropFileURLs?(urls)
    return true
  }
}

private final class V15QLFlippedView: NSView {
  override var isFlipped: Bool { true }
}

/// Non-scrolling stack-based renderers (`LumenAudioRendererView`, `LumenColorRendererView`)
/// need a lightweight transparent scroll host so they remain 100% reachable without clipping
/// even if the modal is kept at default 420pt rich height or resized shorter.
private final class V15QLStackScrollHost: NSScrollView {
  private let docContainer = V15QLFlippedView()
  private weak var hostedView: NSView?
  private let minContentHeight: CGFloat

  init(wrapping view: NSView, minContentHeight: CGFloat) {
    self.hostedView = view
    self.minContentHeight = minContentHeight
    super.init(frame: .zero)
    drawsBackground = false
    borderType = .noBorder
    hasVerticalScroller = true
    hasHorizontalScroller = false
    autohidesScrollers = true
    automaticallyAdjustsContentInsets = false

    docContainer.addSubview(view)
    documentView = docContainer
  }

  required init?(coder: NSCoder) { nil }

  override func layout() {
    super.layout()
    let clipSize = contentView.bounds.size
    let docW = max(100, clipSize.width)
    let docH = max(clipSize.height, minContentHeight)
    docContainer.frame = NSRect(x: 0, y: 0, width: docW, height: docH)
    hostedView?.frame = docContainer.bounds
  }
}

// MARK: - V15 Quick Look Window Controller (Strict Peek Modal Shell)

/// Strict-mode V15 Quick Look peek modal shell shared by V15 Library and V15 Orbit.
/// - Reuses ONLY the existing content renderers (`LumenPreviewRegistry` + PDF/Office/ZIP/URL/Folder/Media/Code/CSV/Text/Color/Image)
///   via a focused adapter boundary; contains ZERO V7 window/toolbar/chrome view reuse.
/// - Owns an isolated per-session `LumenPreviewCache` released on close/switch alongside `renderer.teardown()`.
final class V15QuickLookWindow: NSObject, NSWindowDelegate {
  static let shared = V15QuickLookWindow()

  private let panel: V15QuickLookPanel
  private let hostView = V15QuickLookHostView()

  // Title row (`h2` + optional multi-item `‹ 2 / 5 ›`)
  private let titleLabel = NSTextField(labelWithString: "")
  private let prevButton = V15QLNavIconButton(
    glyph: .chevronLeft,
    tooltip: "上一项 (←)",
    accessibleName: "上一项"
  )
  private let counterLabel = NSTextField(labelWithString: "")
  private let nextButton = V15QLNavIconButton(
    glyph: .chevronRight,
    tooltip: "下一项 (→)",
    accessibleName: "下一项"
  )

  // Content well (`.detail-preview`: bg `--base`, radius 12, padding 14, min-height 135)
  private let contentWellView = V15QLFlippedView()
  private let stageContainer = V15QLFlippedView()

  // Bottom action row (`.modal-actions`: right-aligned `.secondary` 关闭 + `.primary` 复制/粘贴)
  private let footerMetaLabel = NSTextField(labelWithString: "")
  private let closeButton = V15QLSecondaryButton(title: "关闭", accessibleName: "关闭预览")
  private let primaryButton = V15QLPrimaryButton(title: "复制", glyph: .copy)

  // Isolated preview session cache (released on close/switch without evicting Orbit/Library thumbnails)
  private let sessionCache = LumenPreviewCache()

  private var queue: [LumenPreviewItem] = []
  private var activeIndex = 0
  private var activeRendererView: LumenPreviewRendererView?
  private var activeStageChild: NSView?
  private(set) var currentSource: V15QuickLookSource = .library

  private var hasUserResized = false
  private var isClosing = false
  private var transitionToken = 0
  private var renderEpoch = 0
  private var primaryResetWork: DispatchWorkItem?
  private var errorResetWork: DispatchWorkItem?
  private var orbitDismissWork: DispatchWorkItem?
  private var activeErrorMessage: String?
  private var themeObserverID: UUID?

  private var onToastCallback: ((String) -> Void)?
  private var onOrbitPasteSucceededCallback: ((String) -> Void)?
  private var onDismissRestoreFocusCallback: (() -> Void)?

  var isVisible: Bool { panel.isVisible }

  private override init() {
    let initW = V15QLTokens.defaultCardWidth + V15QLTokens.shadowGutterLeft + V15QLTokens.shadowGutterRight
    let initH: CGFloat = 384 + V15QLTokens.shadowGutterTop + V15QLTokens.shadowGutterBottom
    panel = V15QuickLookPanel(
      contentRect: NSRect(x: 0, y: 0, width: initW, height: initH),
      styleMask: [.borderless],
      backing: .buffered,
      defer: false
    )
    super.init()

    panel.isOpaque = false
    panel.backgroundColor = .clear
    panel.hasShadow = false
    panel.isReleasedWhenClosed = false
    panel.hidesOnDeactivate = false
    panel.acceptsMouseMovedEvents = true
    // Float strictly above Orbit (`.floating`), strictly below floating tooltips (`.statusBar`).
    panel.level = NSWindow.Level(rawValue: NSWindow.Level.floating.rawValue + 2)
    panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
    panel.delegate = self
    panel.onKeyEvent = { [weak self] event in self?.handleKeyEvent(event) ?? false }
    panel.contentView = hostView

    buildHierarchy()
    bindHandlers()
    applyTheme(reloadRenderer: false)

    themeObserverID = LumenClipboardStore.shared.addObserver { [weak self] event in
      if case .preferencesUpdated = event {
        self?.applyTheme(reloadRenderer: true)
      }
    }
  }

  deinit {
    cancelTransientTimers()
    teardownActiveRenderer(clearSessionCache: true)
    if let id = themeObserverID {
      LumenClipboardStore.shared.removeObserver(id)
    }
  }

  // MARK: Public Entry Points

  func open(
    clipboardItems: [LumenClipboardItem],
    initialID: String? = nil,
    source: V15QuickLookSource,
    onToast: ((String) -> Void)? = nil,
    onOrbitPasteSucceeded: ((String) -> Void)? = nil,
    onDismissRestoreFocus: (() -> Void)? = nil
  ) {
    let flattened = LumenPreviewItem.flatten(clipboardItems)
    guard !flattened.isEmpty else { return }
    let startIdx: Int
    if let initialID,
       let found = flattened.firstIndex(where: { $0.id == initialID || $0.clipboardItem?.id == initialID }) {
      startIdx = found
    } else {
      startIdx = 0
    }
    currentSource = source
    onToastCallback = onToast
    onOrbitPasteSucceededCallback = onOrbitPasteSucceeded
    onDismissRestoreFocusCallback = onDismissRestoreFocus
    present(queue: flattened, startIndex: startIdx)
  }

  func presentLocalFiles(_ urls: [URL]) {
    let items = LumenPreviewItem.fromLocalURLs(urls)
    guard !items.isEmpty else { return }
    present(queue: items, startIndex: 0)
  }

  func closeAnimated(restoreSourceFocus: Bool = true) {
    V15LibraryTooltipController.shared.hide()
    cancelTransientTimers()
    teardownActiveRenderer(clearSessionCache: true)

    let restoreCallback = restoreSourceFocus ? onDismissRestoreFocusCallback : nil
    onDismissRestoreFocusCallback = nil
    onOrbitPasteSucceededCallback = nil
    onToastCallback = nil

    guard panel.isVisible else {
      restoreCallback?()
      return
    }

    transitionToken += 1
    let token = transitionToken
    isClosing = true

    let finishClose: () -> Void = { [weak self] in
      guard let self, self.transitionToken == token else { return }
      self.isClosing = false
      self.panel.orderOut(nil)
      self.panel.alphaValue = 1
      self.resetCardLayerTransform()
      restoreCallback?()
    }

    guard V15Motion.isEnabled else {
      finishClose()
      return
    }

    if let cardLayer = hostView.cardWrapperView.layer {
      animateCardScale(
        on: cardLayer,
        from: 1.0,
        to: V15QLTokens.exitScaleTo,
        duration: V15QLTokens.exitDuration,
        timing: CAMediaTimingFunction(name: .easeIn)
      )
    }

    NSAnimationContext.runAnimationGroup({ ctx in
      ctx.duration = V15QLTokens.exitDuration
      ctx.timingFunction = CAMediaTimingFunction(name: .easeIn)
      self.panel.animator().alphaValue = 0
    }, completionHandler: finishClose)
  }

  // MARK: Hierarchy & Layout

  private func buildHierarchy() {
    let surface = hostView.cardSurfaceView

    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    titleLabel.lineBreakMode = .byTruncatingTail
    titleLabel.maximumNumberOfLines = 1
    surface.addSubview(titleLabel)

    counterLabel.isBordered = false
    counterLabel.drawsBackground = false
    counterLabel.isEditable = false
    counterLabel.isSelectable = false
    counterLabel.font = .monospacedDigitSystemFont(ofSize: 12, weight: .medium)
    counterLabel.alignment = .center
    surface.addSubview(prevButton)
    surface.addSubview(counterLabel)
    surface.addSubview(nextButton)

    contentWellView.wantsLayer = true
    contentWellView.layer?.cornerRadius = V15QLTokens.contentCornerRadius
    contentWellView.layer?.cornerCurve = .continuous
    contentWellView.layer?.masksToBounds = true
    surface.addSubview(contentWellView)

    stageContainer.wantsLayer = true
    stageContainer.layer?.masksToBounds = true
    contentWellView.addSubview(stageContainer)

    footerMetaLabel.isBordered = false
    footerMetaLabel.drawsBackground = false
    footerMetaLabel.isEditable = false
    footerMetaLabel.isSelectable = false
    footerMetaLabel.lineBreakMode = .byTruncatingTail
    footerMetaLabel.maximumNumberOfLines = 1
    surface.addSubview(footerMetaLabel)

    surface.addSubview(closeButton)
    surface.addSubview(primaryButton)
  }

  private func bindHandlers() {
    hostView.onLayoutCard = { [weak self] size in
      self?.layoutCardContents(in: size)
    }
    hostView.onResizeCardToFrame = { [weak self] nextFrame in
      guard let self else { return }
      self.hasUserResized = true
      self.panel.setFrame(nextFrame, display: true)
    }
    hostView.onDropFileURLs = { [weak self] urls in
      self?.presentLocalFiles(urls)
    }
    hostView.canDragWindowAtCardPoint = { [weak self] pt in
      guard let self else { return false }
      // Allow dragging from the title row / outer card padding, not from inside the interactive content well or footer buttons.
      if self.contentWellView.frame.contains(pt) { return false }
      if self.closeButton.frame.contains(pt) || self.primaryButton.frame.contains(pt) { return false }
      if !self.prevButton.isHidden && (self.prevButton.frame.contains(pt) || self.nextButton.frame.contains(pt)) {
        return false
      }
      return true
    }

    prevButton.onAction = { [weak self] in self?.stepQueue(-1) }
    nextButton.onAction = { [weak self] in self?.stepQueue(1) }
    closeButton.onAction = { [weak self] in self?.closeAnimated(restoreSourceFocus: true) }
    primaryButton.onAction = { [weak self] in self?.performPrimaryAction() }
  }

  private func layoutCardContents(in size: NSSize) {
    let w = size.width
    let h = size.height
    let pad = V15QLTokens.cardPadding
    let innerW = max(120, w - pad * 2)

    // 1. Title row (`h2` 20pt/-0.04em + right-aligned `‹ 2 / 5 ›` only when multi-item)
    let titleRowY = pad
    let titleRowH = V15QLTokens.titleRowHeight
    let showPager = queue.count > 1
    prevButton.isHidden = !showPager
    counterLabel.isHidden = !showPager
    nextButton.isHidden = !showPager

    let titleMaxX: CGFloat
    if showPager {
      let navS = V15QLTokens.navHitSize
      let navGap = V15QLTokens.navGap
      counterLabel.sizeToFit()
      let counterW = max(34, ceil(counterLabel.frame.width) + 6)
      let counterH = ceil(counterLabel.frame.height)

      let nextX = w - pad - navS
      let counterX = nextX - navGap - counterW
      let prevX = counterX - navGap - navS

      nextButton.frame = NSRect(x: nextX, y: titleRowY, width: navS, height: navS)
      counterLabel.frame = NSRect(
        x: counterX,
        y: titleRowY + floor((titleRowH - counterH) * 0.5),
        width: counterW,
        height: counterH
      )
      prevButton.frame = NSRect(x: prevX, y: titleRowY, width: navS, height: navS)
      titleMaxX = prevX - 10
    } else {
      titleMaxX = w - pad
    }

    let titleH: CGFloat = 25
    titleLabel.frame = NSRect(
      x: pad,
      y: titleRowY + floor((titleRowH - titleH) * 0.5),
      width: max(80, titleMaxX - pad),
      height: titleH
    )

    // 3. Bottom action row (`.modal-actions`: right-aligned 关闭 + 复制/粘贴, left inline status/error)
    let primarySize = primaryButton.intrinsicContentSize
    let closeSize = closeButton.intrinsicContentSize
    let footerH = max(V15QLTokens.footerRowHeight, max(primarySize.height, closeSize.height))
    let footerY = h - pad - footerH

    let primaryX = w - pad - primarySize.width
    primaryButton.frame = NSRect(
      x: primaryX,
      y: footerY + floor((footerH - primarySize.height) * 0.5),
      width: primarySize.width,
      height: primarySize.height
    )
    let closeX = primaryX - V15QLTokens.footerGap - closeSize.width
    closeButton.frame = NSRect(
      x: closeX,
      y: footerY + floor((footerH - closeSize.height) * 0.5),
      width: closeSize.width,
      height: closeSize.height
    )

    let metaW = max(0, closeX - 12 - pad)
    let metaH: CGFloat = 17
    footerMetaLabel.isHidden = metaW < 48
    footerMetaLabel.frame = NSRect(
      x: pad,
      y: footerY + floor((footerH - metaH) * 0.5),
      width: metaW,
      height: metaH
    )

    // 2. Content well (`.detail-preview`: bg var(--base), radius 12, padding 14, min-height 135)
    let wellY = titleRowY + titleRowH + V15QLTokens.titleBottomMargin
    let wellBottom = footerY - V15QLTokens.footerTopMargin
    let wellH = max(V15QLTokens.contentMinHeight, wellBottom - wellY)
    contentWellView.frame = NSRect(x: pad, y: wellY, width: innerW, height: wellH)

    let inset = V15QLTokens.contentPadding
    stageContainer.frame = NSRect(
      x: inset,
      y: inset,
      width: max(40, contentWellView.bounds.width - inset * 2),
      height: max(40, contentWellView.bounds.height - inset * 2)
    )
    activeStageChild?.frame = stageContainer.bounds
  }

  // MARK: Presentation, Sizing & Interruptible Entrance

  private func present(queue nextQueue: [LumenPreviewItem], startIndex: Int) {
    V15LibraryTooltipController.shared.hide()
    cancelTransientTimers()
    activeErrorMessage = nil
    hasUserResized = false

    teardownActiveRenderer(clearSessionCache: true)

    queue = nextQueue
    activeIndex = max(0, min(nextQueue.count - 1, startIndex))
    resetPrimaryButtonToIdle(animated: false)
    applyTheme(reloadRenderer: false)

    let initialItem = queue[activeIndex]
    let wasVisiblyOpen = panel.isVisible && !isClosing
    isClosing = false
    if !wasVisiblyOpen {
      positionCentered(for: initialItem)
    } else {
      resizeKeepingCenter(for: initialItem, animated: V15Motion.isEnabled)
    }

    // Opening Quick Look NEVER auto-plays audio or video (§7.2 / Q06 / Q08 / A13)
    mountActiveRenderer(animated: false, autoPlay: false)
    showAnimated(wasAlreadyVisible: wasVisiblyOpen)
  }

  private func showAnimated(wasAlreadyVisible: Bool) {
    transitionToken += 1
    let token = transitionToken
    isClosing = false

    if !wasAlreadyVisible && V15Motion.isEnabled {
      if !panel.isVisible {
        panel.alphaValue = 0
      }
    } else {
      panel.alphaValue = 1
      resetCardLayerTransform()
    }

    panel.makeKeyAndOrderFront(nil)
    panel.orderFrontRegardless()
    panel.makeKey()
    NSApp.activate(ignoringOtherApps: true)
    // Reset firstResponder to the panel so Space / Esc / ← / → route cleanly until user tabs/clicks a control.
    panel.makeFirstResponder(nil)

    guard !wasAlreadyVisible, V15Motion.isEnabled else { return }

    if let cardLayer = hostView.cardWrapperView.layer {
      animateCardScale(
        on: cardLayer,
        from: V15QLTokens.enterScaleFrom,
        to: 1.0,
        duration: V15QLTokens.enterDuration,
        timing: CAMediaTimingFunction(controlPoints: 0.2, 0.8, 0.2, 1.0)
      )
    }

    NSAnimationContext.runAnimationGroup({ ctx in
      ctx.duration = V15QLTokens.enterDuration
      ctx.timingFunction = CAMediaTimingFunction(controlPoints: 0.2, 0.8, 0.2, 1.0)
      self.panel.animator().alphaValue = 1
    }, completionHandler: { [weak self] in
      guard let self, self.transitionToken == token else { return }
      self.panel.alphaValue = 1
      self.resetCardLayerTransform()
    })
  }

  private func animateCardScale(
    on layer: CALayer,
    from startScale: CGFloat,
    to endScale: CGFloat,
    duration: TimeInterval,
    timing: CAMediaTimingFunction
  ) {
    layer.removeAnimation(forKey: "v15QLCardScale")
    let cx = layer.bounds.midX
    let cy = layer.bounds.midY
    var fromT = CATransform3DIdentity
    fromT = CATransform3DTranslate(fromT, cx, cy, 0)
    fromT = CATransform3DScale(fromT, startScale, startScale, 1)
    fromT = CATransform3DTranslate(fromT, -cx, -cy, 0)

    var toT = CATransform3DIdentity
    if abs(endScale - 1.0) > 0.0005 {
      toT = CATransform3DTranslate(toT, cx, cy, 0)
      toT = CATransform3DScale(toT, endScale, endScale, 1)
      toT = CATransform3DTranslate(toT, -cx, -cy, 0)
    }

    let anim = CABasicAnimation(keyPath: "transform")
    anim.fromValue = NSValue(caTransform3D: fromT)
    anim.toValue = NSValue(caTransform3D: toT)
    anim.duration = duration
    anim.timingFunction = timing
    layer.transform = toT
    layer.add(anim, forKey: "v15QLCardScale")
  }

  private func resetCardLayerTransform() {
    guard let cardLayer = hostView.cardWrapperView.layer else { return }
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    cardLayer.removeAnimation(forKey: "v15QLCardScale")
    cardLayer.transform = CATransform3DIdentity
    CATransaction.commit()
  }

  private func activeScreen() -> NSScreen? {
    let pointer = NSEvent.mouseLocation
    return NSApp.keyWindow?.screen
      ?? NSScreen.screens.first(where: { NSMouseInRect(pointer, $0.frame, false) })
      ?? NSScreen.main
      ?? NSScreen.screens.first
  }

  /// Determines target `.detail-preview` well height:
  /// - Compact items (text / code / generic non-folder file): `240pt` (exact HTML `.detail-preview` ceiling).
  /// - Rich / media / interactive renderers (audio / video / image / PDF / Office / ZIP / folder / URL / CSV / color / collection):
  ///   `420pt` (documented native deviation per README so real previews remain legible & usable).
  private func preferredContentHeight(for item: LumenPreviewItem) -> CGFloat {
    if item.identity.subtype == "folder" || item.identity.subtype == "package" {
      return V15QLTokens.contentRichHeight
    }
    if let url = item.localURL {
      var isDir: ObjCBool = false
      if FileManager.default.fileExists(atPath: url.path, isDirectory: &isDir), isDir.boolValue {
        return V15QLTokens.contentRichHeight
      }
    }
    switch item.kind {
    case .text, .code, .file:
      return V15QLTokens.contentCompactHeight
    case .audio, .video, .image, .pdf, .office, .csv, .archive, .link, .color, .collection:
      return V15QLTokens.contentRichHeight
    }
  }

  private func defaultCardSize(for item: LumenPreviewItem, visibleFrame: NSRect) -> NSSize {
    let cardW = min(V15QLTokens.defaultCardWidth, floor(visibleFrame.width * V15QLTokens.maxScreenWidthRatio))
    let chromeH = V15QLTokens.cardPadding * 2
      + V15QLTokens.titleRowHeight
      + V15QLTokens.titleBottomMargin
      + V15QLTokens.footerTopMargin
      + V15QLTokens.footerRowHeight
    let desiredH = chromeH + preferredContentHeight(for: item)
    let maxH = max(V15QLTokens.minCardHeight, floor(visibleFrame.height * 0.86))
    let cardH = max(V15QLTokens.minCardHeight, min(maxH, desiredH))
    return NSSize(width: max(V15QLTokens.minCardWidth, cardW), height: cardH)
  }

  private func panelFrame(forCardSize cardSize: NSSize, centeredAt center: NSPoint, clampedTo visible: NSRect?) -> NSRect {
    let gutterW = V15QLTokens.shadowGutterLeft + V15QLTokens.shadowGutterRight
    let gutterH = V15QLTokens.shadowGutterTop + V15QLTokens.shadowGutterBottom
    let totalW = cardSize.width + gutterW
    let totalH = cardSize.height + gutterH
    // Center the visible card rect itself around `center` (accounting for asymmetric top/bottom shadow gutters)
    var cardOriginX = round(center.x - cardSize.width * 0.5)
    var cardOriginY = round(center.y - cardSize.height * 0.5)
    if let vis = visible {
      let margin: CGFloat = 12
      let minX = vis.minX + margin
      let maxX = max(minX, vis.maxX - margin - cardSize.width)
      let minY = vis.minY + margin
      let maxY = max(minY, vis.maxY - margin - cardSize.height)
      cardOriginX = max(minX, min(maxX, cardOriginX))
      cardOriginY = max(minY, min(maxY, cardOriginY))
    }
    return NSRect(
      x: cardOriginX - V15QLTokens.shadowGutterLeft,
      y: cardOriginY - V15QLTokens.shadowGutterBottom,
      width: totalW,
      height: totalH
    )
  }

  private func positionCentered(for item: LumenPreviewItem) {
    guard let visible = activeScreen()?.visibleFrame else {
      panel.center()
      return
    }
    let cardSize = defaultCardSize(for: item, visibleFrame: visible)
    let frame = panelFrame(forCardSize: cardSize, centeredAt: NSPoint(x: visible.midX, y: visible.midY), clampedTo: visible)
    panel.setFrame(frame, display: false)
    hostView.needsLayout = true
    hostView.layoutSubtreeIfNeeded()
  }

  private func resizeKeepingCenter(for item: LumenPreviewItem, animated: Bool) {
    guard !hasUserResized else { return }
    let visible = panel.screen?.visibleFrame ?? activeScreen()?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
    let cardSize = defaultCardSize(for: item, visibleFrame: visible)
    let cur = panel.frame
    let curCardCenterX = cur.minX + V15QLTokens.shadowGutterLeft + (cur.width - V15QLTokens.shadowGutterLeft - V15QLTokens.shadowGutterRight) * 0.5
    let curCardCenterY = cur.minY + V15QLTokens.shadowGutterBottom + (cur.height - V15QLTokens.shadowGutterTop - V15QLTokens.shadowGutterBottom) * 0.5
    let target = panelFrame(forCardSize: cardSize, centeredAt: NSPoint(x: curCardCenterX, y: curCardCenterY), clampedTo: visible)
    if abs(target.width - cur.width) < 1 && abs(target.height - cur.height) < 1 { return }
    panel.setFrame(target, display: true, animate: animated)
  }

  // MARK: Theme & Header/Footer Sync

  private func applyTheme(reloadRenderer: Bool) {
    let isDark = V15Motion.isDarkTheme
    let p = V15QLTokens.palette(isDark: isDark)

    panel.appearance = NSAppearance(named: isDark ? .darkAqua : .aqua)
    hostView.applyTheme(isDark: isDark)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    contentWellView.layer?.backgroundColor = p.base.cgColor
    CATransaction.commit()

    counterLabel.textColor = p.muted
    prevButton.applyTheme(isDark: isDark)
    nextButton.applyTheme(isDark: isDark)
    closeButton.applyTheme(isDark: isDark)
    primaryButton.applyTheme(isDark: isDark)

    if activeIndex >= 0, activeIndex < queue.count {
      updateTitleAndMeta(for: queue[activeIndex])
      if reloadRenderer && panel.isVisible {
        teardownActiveRenderer(clearSessionCache: false)
        mountActiveRenderer(animated: false, autoPlay: false)
      }
    }
  }

  private func updateTitleAndMeta(for item: LumenPreviewItem) {
    let p = V15QLTokens.palette(isDark: V15Motion.isDarkTheme)

    titleLabel.attributedStringValue = NSAttributedString(
      string: item.title,
      attributes: [
        .font: NSFont.systemFont(ofSize: V15QLTokens.titleFontSize, weight: .bold),
        .foregroundColor: p.ink,
        .kern: V15QLTokens.titleKern
      ]
    )

    let showPager = queue.count > 1
    counterLabel.stringValue = showPager ? "\(activeIndex + 1) / \(queue.count)" : ""
    prevButton.setEnabled(showPager && activeIndex > 0)
    nextButton.setEnabled(showPager && activeIndex < queue.count - 1)

    updateFooterMetaLabel(for: item)
    layoutCardContents(in: hostView.cardSurfaceView.bounds.size)
  }

  private func updateFooterMetaLabel(for item: LumenPreviewItem) {
    let p = V15QLTokens.palette(isDark: V15Motion.isDarkTheme)
    if let err = activeErrorMessage, !err.isEmpty {
      footerMetaLabel.attributedStringValue = NSAttributedString(
        string: err,
        attributes: [
          .font: NSFont.systemFont(ofSize: 11.5, weight: .medium),
          .foregroundColor: p.danger
        ]
      )
      return
    }
    var parts: [String] = [item.identity.displayName]
    if let clip = item.clipboardItem,
       LumenClipboardStore.shared.preferences.showSource,
       !clip.sourceLabel.isEmpty {
      parts.append(clip.sourceLabel)
    }
    let sizeStr = item.sizeLabel
    if !sizeStr.isEmpty && sizeStr != "未知" {
      parts.append(sizeStr)
    }
    footerMetaLabel.attributedStringValue = NSAttributedString(
      string: parts.joined(separator: " · "),
      attributes: [
        .font: NSFont.monospacedDigitSystemFont(ofSize: 11, weight: .regular),
        .foregroundColor: p.muted
      ]
    )
  }

  // MARK: Renderer Mounting, Queue Navigation & Teardown

  private func teardownActiveRenderer(clearSessionCache: Bool) {
    renderEpoch += 1
    activeRendererView?.teardown()
    activeRendererView = nil
    activeStageChild?.removeFromSuperview()
    activeStageChild = nil
    if clearSessionCache {
      sessionCache.clearAll()
    }
  }

  private func mountActiveRenderer(animated: Bool, autoPlay: Bool = false) {
    guard activeIndex >= 0, activeIndex < queue.count else { return }
    let item = queue[activeIndex]
    let epoch = renderEpoch + 1
    renderEpoch = epoch

    activeErrorMessage = nil
    errorResetWork?.cancel()
    errorResetWork = nil
    updateTitleAndMeta(for: item)

    // Focused adapter boundary for existing untouched content renderers (`LumenPreviewRegistry`).
    let rendererPalette = LumenPalette.current()
    let ctx = LumenPreviewContext(
      store: LumenClipboardStore.shared,
      cache: sessionCache,
      palette: rendererPalette,
      queueCount: queue.count,
      queueIndex: activeIndex,
      onStepQueue: { [weak self] delta, shouldAutoPlay in
        self?.stepQueue(delta, autoPlay: shouldAutoPlay)
      },
      onSelectQueueIndex: { [weak self] idx in
        self?.selectQueueIndex(idx, autoPlay: false)
      },
      onToast: { [weak self] msg in
        guard let self, self.renderEpoch == epoch else { return }
        self.handleRendererToast(msg)
      },
      onCopyItem: { [weak self] previewItem in
        guard let self, self.renderEpoch == epoch else { return }
        self.executeCopy(for: previewItem)
      }
    )

    // Continuous audio collection playback (§7.1 / §7.2 / A13): reuse the single audio player
    // across tracks while `loadTrack` releases the previous track's decoder immediately.
    if item.kind == .audio, let existingAudio = activeRendererView as? LumenAudioRendererView {
      existingAudio.loadTrack(item: item, context: ctx, autoPlay: autoPlay)
      return
    }

    // Switching away from any non-continuous renderer: stop playback, cancel pending parses,
    // clear ZIP secrets / WebView, and release session cache for non-audio transitions.
    let shouldClearCache = (item.kind != .audio)
    teardownActiveRenderer(clearSessionCache: shouldClearCache)
    renderEpoch = epoch

    let rendererView = LumenPreviewRegistry.shared.makeView(for: item, context: ctx)
    styleRendererSurfaceForWell(rendererView)

    let stageChild: NSView
    if rendererView is LumenAudioRendererView {
      stageChild = V15QLStackScrollHost(wrapping: rendererView, minContentHeight: 468)
    } else if rendererView is LumenColorRendererView {
      stageChild = V15QLStackScrollHost(wrapping: rendererView, minContentHeight: 382)
    } else {
      stageChild = rendererView
    }

    stageChild.translatesAutoresizingMaskIntoConstraints = true
    stageChild.autoresizingMask = [.width, .height]
    stageChild.frame = stageContainer.bounds
    stageContainer.addSubview(stageChild)

    activeRendererView = rendererView
    activeStageChild = stageChild

    if animated && V15Motion.isEnabled {
      stageChild.wantsLayer = true
      if let layer = stageChild.layer {
        let group = CAAnimationGroup()
        group.duration = V15QLTokens.switchDuration
        group.timingFunction = CAMediaTimingFunction(controlPoints: 0.2, 0.8, 0.2, 1.0)
        let fade = CABasicAnimation(keyPath: "opacity")
        fade.fromValue = 0.25
        fade.toValue = 1.0
        let slide = CABasicAnimation(keyPath: "transform.translation.y")
        slide.fromValue = 6.0
        slide.toValue = 0.0
        group.animations = [fade, slide]
        layer.add(group, forKey: "v15QLStageSwap")
      }
    }
  }

  /// Ensures embedded renderers sit seamlessly inside the `var(--base)` `12pt`-rounded well
  /// without double-framed seams, while preserving dark code surfaces with crisp `8pt` inset corners.
  private func styleRendererSurfaceForWell(_ view: LumenPreviewRendererView) {
    view.wantsLayer = true
    if view is LumenCodeRendererView {
      view.layer?.cornerRadius = 8
      view.layer?.cornerCurve = .continuous
      view.layer?.masksToBounds = true
      return
    }
    if view is LumenTextRendererView
      || view is LumenColorRendererView
      || view is LumenAudioRendererView
      || view is LumenImageRendererView
      || view is LumenFileFallbackRendererView
      || view is LumenCollectionRendererView {
      view.layer?.backgroundColor = NSColor.clear.cgColor
    }
  }

  private func selectQueueIndex(_ idx: Int, autoPlay: Bool = false) {
    guard idx >= 0, idx < queue.count, idx != activeIndex else { return }
    V15LibraryTooltipController.shared.hide()
    primaryResetWork?.cancel()
    primaryResetWork = nil
    resetPrimaryButtonToIdle(animated: false)

    activeIndex = idx
    let nextItem = queue[idx]
    resizeKeepingCenter(for: nextItem, animated: V15Motion.isEnabled)
    mountActiveRenderer(animated: true, autoPlay: autoPlay)
  }

  private func stepQueue(_ delta: Int, autoPlay: Bool = false) {
    let next = activeIndex + delta
    guard next >= 0, next < queue.count else { return }
    selectQueueIndex(next, autoPlay: autoPlay)
  }

  // MARK: Primary Action (Copy in Library / Paste in Orbit) & Explicit Feedback

  private var idlePrimaryTitle: String {
    currentSource == .orbit ? "粘贴" : "复制"
  }

  private func resetPrimaryButtonToIdle(animated: Bool) {
    primaryButton.configure(title: idlePrimaryTitle, glyph: .copy, confirmed: false, animated: animated)
    layoutCardContents(in: hostView.cardSurfaceView.bounds.size)
  }

  private func flashPrimaryConfirmed() {
    primaryResetWork?.cancel()
    activeErrorMessage = nil
    if activeIndex >= 0, activeIndex < queue.count {
      updateFooterMetaLabel(for: queue[activeIndex])
    }
    primaryButton.configure(title: "已复制", glyph: .check, confirmed: true, animated: true)
    layoutCardContents(in: hostView.cardSurfaceView.bounds.size)

    let work = DispatchWorkItem { [weak self] in
      self?.resetPrimaryButtonToIdle(animated: true)
    }
    primaryResetWork = work
    DispatchQueue.main.asyncAfter(deadline: .now() + V15QLTokens.copyConfirmedDuration, execute: work)
  }

  private func showInlineError(_ message: String) {
    errorResetWork?.cancel()
    activeErrorMessage = message
    if activeIndex >= 0, activeIndex < queue.count {
      updateFooterMetaLabel(for: queue[activeIndex])
    }
    onToastCallback?(message)

    let work = DispatchWorkItem { [weak self] in
      guard let self else { return }
      self.activeErrorMessage = nil
      if self.activeIndex >= 0, self.activeIndex < self.queue.count {
        self.updateFooterMetaLabel(for: self.queue[self.activeIndex])
      }
    }
    errorResetWork = work
    DispatchQueue.main.asyncAfter(deadline: .now() + V15QLTokens.errorDisplayDuration, execute: work)
  }

  private func handleRendererToast(_ msg: String) {
    if msg.hasPrefix("已复制") {
      flashPrimaryConfirmed()
      onToastCallback?(msg)
    } else if msg.contains("失败") || msg.contains("错误") || msg.contains("无法") {
      showInlineError(msg)
    } else {
      onToastCallback?(msg)
    }
  }

  private func performPrimaryAction() {
    guard activeIndex >= 0, activeIndex < queue.count else { return }
    let item = queue[activeIndex]

    // In Orbit mode, primary action is "粘贴": write the active clipboard item to OS clipboard,
    // confirm briefly, and hand off to Orbit for dismissal + target-app focus restoration.
    if currentSource == .orbit {
      executeOrbitPaste(for: item)
      return
    }

    // In Library mode, delegate through the active renderer (supports ZIP member text, folder file, etc.).
    if let renderer = activeRendererView {
      renderer.copyPrimaryContent()
    } else {
      executeCopy(for: item)
    }
  }

  private func executeCopy(for item: LumenPreviewItem) {
    if let clip = item.clipboardItem {
      let epoch = renderEpoch
      LumenClipboardStore.shared.copyToOSClipboard(id: clip.id) { [weak self] result in
        guard let self, self.renderEpoch == epoch else { return }
        switch result {
        case .success:
          self.flashPrimaryConfirmed()
          self.onToastCallback?("已复制到剪贴板")
        case .failure(let err):
          self.showInlineError("复制失败：\(err.localizedDescription)")
        }
      }
      return
    }
    if let url = item.localURL {
      let pb = NSPasteboard.general
      pb.clearContents()
      if pb.writeObjects([url as NSURL]) {
        flashPrimaryConfirmed()
        onToastCallback?("已复制文件引用")
      } else {
        showInlineError("复制失败：无法写入系统剪贴板")
      }
      return
    }
    if let text = item.inlineText, !text.isEmpty {
      let pb = NSPasteboard.general
      pb.clearContents()
      if pb.setString(text, forType: .string) {
        flashPrimaryConfirmed()
        onToastCallback?("已复制到剪贴板")
      } else {
        showInlineError("复制失败：无法写入系统剪贴板")
      }
      return
    }
    showInlineError("复制失败：当前内容不可用")
  }

  private func executeOrbitPaste(for item: LumenPreviewItem) {
    if let clip = item.clipboardItem {
      let epoch = renderEpoch
      LumenClipboardStore.shared.copyToOSClipboard(id: clip.id) { [weak self] result in
        guard let self, self.renderEpoch == epoch else { return }
        switch result {
        case .success:
          let onPaste = self.onOrbitPasteSucceededCallback
          self.flashPrimaryConfirmed()
          let delay = V15Motion.isEnabled ? V15QLTokens.orbitPasteDismissDelay : 0
          let work = DispatchWorkItem { [weak self] in
            guard let self else { return }
            self.closeAnimated(restoreSourceFocus: false)
            onPaste?(clip.id)
          }
          self.orbitDismissWork?.cancel()
          self.orbitDismissWork = work
          if delay <= 0 {
            work.perform()
          } else {
            DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
          }
        case .failure(let err):
          self.showInlineError("粘贴失败：\(err.localizedDescription)")
        }
      }
      return
    }
    executeCopy(for: item)
  }

  private func cancelTransientTimers() {
    primaryResetWork?.cancel()
    primaryResetWork = nil
    errorResetWork?.cancel()
    errorResetWork = nil
    orbitDismissWork?.cancel()
    orbitDismissWork = nil
  }

  // MARK: Keyboard Handling (§3.3 / §7.2 / Requirement 5)

  private func isEditableTextResponder(_ responder: NSResponder?) -> Bool {
    if let tv = responder as? NSTextView, tv.isEditable {
      return true
    }
    if let tf = responder as? NSTextField, tf.isEditable {
      return true
    }
    return false
  }

  private func isInteractiveControlResponder(_ responder: NSResponder?) -> Bool {
    if responder is NSControl { return true }
    if responder is V15QLNavIconButton
      || responder is V15QLSecondaryButton
      || responder is V15QLPrimaryButton {
      return true
    }
    return false
  }

  private func handleKeyEvent(_ event: NSEvent) -> Bool {
    let responder = panel.firstResponder

    // Esc ALWAYS closes Quick Look and returns focus/scroll cleanly to its source.
    if event.keyCode == 53 {
      closeAnimated(restoreSourceFocus: true)
      return true
    }

    // Editable inputs (e.g. ZIP password field) own all text/arrow/Space/Enter keys.
    if isEditableTextResponder(responder) {
      return false
    }

    let mods = event.modifierFlags.intersection([.command, .option, .control, .shift])

    switch event.keyCode {
    case 123: // Left arrow
      if responder is NSSlider { return false }
      if queue.count > 1 {
        stepQueue(-1)
        return true
      }
      return activeRendererView?.stepPage(-1) ?? false

    case 124: // Right arrow
      if responder is NSSlider { return false }
      if queue.count > 1 {
        stepQueue(1)
        return true
      }
      return activeRendererView?.stepPage(1) ?? false

    case 49: // Space: respect focused control; else play/pause media; else toggle Quick Look closed
      if isInteractiveControlResponder(responder) {
        return false
      }
      if activeRendererView?.togglePlayPause() == true {
        return true
      }
      closeAnimated(restoreSourceFocus: true)
      return true

    case 116, 33: // PageUp / [
      return activeRendererView?.stepPage(-1) ?? false

    case 121, 30: // PageDown / ]
      return activeRendererView?.stepPage(1) ?? false

    case 24 where mods == .command: // Cmd +
      activeRendererView?.zoomIn()
      return true

    case 27 where mods == .command: // Cmd -
      activeRendererView?.zoomOut()
      return true

    case 29 where mods == .command: // Cmd 0
      activeRendererView?.resetZoom()
      return true

    case 8 where mods == .command: // Cmd C
      if responder is NSTextView { return false }
      performPrimaryAction()
      return true

    case 36, 76: // Return / Enter
      if isInteractiveControlResponder(responder) {
        return false
      }
      performPrimaryAction()
      return true

    default:
      return false
    }
  }

  // MARK: NSWindowDelegate

  func windowShouldClose(_ sender: NSWindow) -> Bool {
    closeAnimated(restoreSourceFocus: true)
    return false
  }

  func windowWillClose(_ notification: Notification) {
    V15LibraryTooltipController.shared.hide()
    cancelTransientTimers()
    teardownActiveRenderer(clearSessionCache: true)
  }
}
