import AppKit
import CoreGraphics
import Foundation
import QuartzCore

// MARK: - V15 Native Library Shared Enums & Local Preferences

enum V15LibraryNavSection: Equatable, Hashable {
  case all
  case pinned
  case recent
  case category(LumenLogicalCategory)
  case settings

  /// Source: `paste-lumen-v15.html` `$('appTop')` `<h1>` page title (`libName`)
  var pageTitle: String {
    switch self {
    case .all: return "剪贴板历史"
    case .pinned: return "已固定"
    case .recent: return "最近记录"
    case .category(let cat): return cat.label
    case .settings: return "偏好设置"
    }
  }

  /// V15 native mode removes V5 marketing taglines (no tagline under `<h1>`).
  var pageSubtitle: String { "" }

  /// Source: `paste-lumen-v15.html` `.section-head h2`
  var sectionHeading: String {
    switch self {
    case .all: return "全部内容"
    case .pinned: return "固定收藏"
    case .recent: return "近期内容"
    case .category(let cat): return cat.label
    case .settings: return "偏好设置"
    }
  }
}

enum V15LibraryViewMode: String {
  case list
  case gallery
}

/// Source: `paste-lumen-v15.html` `.section-head .viewtools select`
enum V15LibrarySortMode: String, CaseIterable {
  case newest
  case oldest
  case titleAsc

  var label: String {
    switch self {
    case .newest: return "最新优先"
    case .oldest: return "最早优先"
    case .titleAsc: return "按标题"
    }
  }
}

/// Local UI preferences specific to Native Library (display toggles, privacy exclusions, splitter persistence).
/// Does not mutate server schema; complements `LumenClipboardStore.shared.preferences` & `.settings`.
enum V15LibraryPrefs {
  static let didChangeNotification = Notification.Name("V15LibraryPrefsDidChange")

  private enum Keys {
    static let showSource = "lumen.v15.library.showSource"
    static let orbitHotkey = "lumen.v15.library.orbitHotkey"
    static let excludedApps = "lumen.v15.library.excludedApps"
    static let inspectorWidth = "lumen.v15.library.inspectorWidth"
    static let viewMode = "lumen.v15.library.viewMode"
    static let sortMode = "lumen.v15.library.sortMode"
  }

  static var showSource: Bool {
    get {
      let ud = UserDefaults.standard
      return ud.object(forKey: Keys.showSource) == nil ? true : ud.bool(forKey: Keys.showSource)
    }
    set {
      UserDefaults.standard.set(newValue, forKey: Keys.showSource)
      NotificationCenter.default.post(name: didChangeNotification, object: nil)
    }
  }

  static let defaultOrbitHotkey = "⌘⌥V"
  static let supportedOrbitHotkeys: [String] = ["⌘⌥V", "⌃⇧V", "⌘⇧V", "⌥V"]

  static var orbitHotkey: String {
    get {
      let saved = UserDefaults.standard.string(forKey: Keys.orbitHotkey)?
        .trimmingCharacters(in: .whitespacesAndNewlines)
      return (saved?.isEmpty == false) ? saved! : defaultOrbitHotkey
    }
    set {
      let cleaned = newValue.trimmingCharacters(in: .whitespacesAndNewlines)
      UserDefaults.standard.set(cleaned.isEmpty ? defaultOrbitHotkey : cleaned, forKey: Keys.orbitHotkey)
      NotificationCenter.default.post(name: didChangeNotification, object: nil)
    }
  }

  /// Parses a macOS shortcut display string (e.g. `"⌘⌥V"`, `"⌃⇧V"`, `"⌘⇧V"`, `"⌥V"`)
  /// into key equivalent, virtual keyCode, and modifier flags matching `ShortcutRegistry`.
  static func parseOrbitHotkey(_ raw: String = orbitHotkey) -> (keyEquivalent: String, keyCode: UInt16, modifiers: NSEvent.ModifierFlags) {
    var mods: NSEvent.ModifierFlags = []
    var keyPart = ""
    for scalar in raw.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars {
      switch scalar {
      case "⌘": mods.insert(.command)
      case "⌥": mods.insert(.option)
      case "⌃": mods.insert(.control)
      case "⇧": mods.insert(.shift)
      default: keyPart.append(String(scalar))
      }
    }
    let tokens = keyPart.lowercased().split(separator: "+").map(String.init)
    let keyToken = (tokens.last ?? keyPart.lowercased()).trimmingCharacters(in: .whitespacesAndNewlines)
    for token in tokens.dropLast() {
      switch token {
      case "cmd", "command": mods.insert(.command)
      case "alt", "option", "opt": mods.insert(.option)
      case "ctrl", "control": mods.insert(.control)
      case "shift": mods.insert(.shift)
      default: break
      }
    }
    let keyCodes: [String: UInt16] = [
      "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8,
      "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
      "o": 31, "u": 32, "i": 34, "p": 35, "l": 37, "j": 38, "k": 40, "n": 45, "m": 46,
      "space": 49
    ]
    if let code = keyCodes[keyToken], !mods.isEmpty {
      return (keyToken == "space" ? " " : keyToken, code, mods)
    }
    // Safe macOS default: ⌘⌥V (keyCode 9 = V)
    return ("v", 9, [.command, .option])
  }

  static func matchesOrbitHotkey(_ event: NSEvent) -> Bool {
    let parsed = parseOrbitHotkey()
    let relevant: NSEvent.ModifierFlags = [.command, .option, .control, .shift]
    return event.keyCode == parsed.keyCode && event.modifierFlags.intersection(relevant) == parsed.modifiers
  }

  static var excludedApps: [String] {
    get {
      UserDefaults.standard.stringArray(forKey: Keys.excludedApps) ?? ["1Password", "Keychain Access"]
    }
    set {
      let cleaned = Array(NSOrderedSet(array: newValue.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })) as? [String] ?? []
      UserDefaults.standard.set(cleaned, forKey: Keys.excludedApps)
      NotificationCenter.default.post(name: didChangeNotification, object: nil)
    }
  }

  static var savedInspectorWidth: CGFloat? {
    get {
      let val = UserDefaults.standard.double(forKey: Keys.inspectorWidth)
      return val > 0 ? CGFloat(val) : nil
    }
    set {
      if let v = newValue {
        UserDefaults.standard.set(Double(v), forKey: Keys.inspectorWidth)
      } else {
        UserDefaults.standard.removeObject(forKey: Keys.inspectorWidth)
      }
    }
  }

  static var viewMode: V15LibraryViewMode {
    get {
      guard let raw = UserDefaults.standard.string(forKey: Keys.viewMode),
            let mode = V15LibraryViewMode(rawValue: raw) else {
        return .list
      }
      return mode
    }
    set {
      UserDefaults.standard.set(newValue.rawValue, forKey: Keys.viewMode)
    }
  }

  static var sortMode: V15LibrarySortMode {
    get {
      guard let raw = UserDefaults.standard.string(forKey: Keys.sortMode),
            let mode = V15LibrarySortMode(rawValue: raw) else {
        return .newest
      }
      return mode
    }
    set {
      UserDefaults.standard.set(newValue.rawValue, forKey: Keys.sortMode)
    }
  }
}

// MARK: - Exact macOS Library Visual Tokens

/// Verbatim visual tokens for Paste Lumen V15 Native Library (macOS content baseline).
/// Sources:
/// - `docs/architecture/lumen-v15-exact-tokens.md` ("Library (App Management Window) — macOS content tokens")
/// - `docs/design/v15/paste-lumen-v15.html` (`body[data-platform=mac]`, `.sidebar`, `.nav`, `.native-row`, `.app-top`, `.detail-*`, `.v11-*`, `.v13-*`)
/// - `docs/design/v15/README-Lumen-V15.md` (§5, §6, §13.1, §17.3, §18.3, §19.2)
enum V15LibTokens {

  struct Palette {
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `--a-bg` (`#f8f9fc` / `#171b25`)
    let bg: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `--a-panel` (`#edf0f6` / `#202531`)
    let panel: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `--a-ink` (`#202634` / `#e9edf7`)
    let ink: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `--a-muted` (`#7a8190` / `#8d98aa`)
    let muted: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `--a-line` (`#e2e6ee` / `#303746`)
    let line: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `--a-accent` (`#5273cf` / `#92a7ff`)
    let accent: NSColor
    /// Source: `README-Lumen-V15.md` §13.1 & `paste-lumen-v15.html` `--v11-muted` (`#586b83` / `#a5b7cd`)
    let secondaryText: NSColor
    /// Source: `README-Lumen-V15.md` §13.1 & `paste-lumen-v15.html` `--v11-danger` (`#b34759` / `#f0a0ab`)
    let danger: NSColor
    /// Source: `paste-lumen-v15.html` `.detail-toolbar .nicon.danger:hover` (`#b94c6014` / `#f0a0ab1f`)
    let dangerHoverBg: NSColor
    /// Source: `paste-lumen-v15.html` `.detail-toolbar .nicon.danger:active` (`#b94c6026`)
    let dangerPressBg: NSColor
    /// Source: `paste-lumen-v15.html` `.nicon:hover` (`#8192bf20`)
    let iconHoverBg: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `.sidebar` light (`#ecf1fa → #f6f8fc 70%`) / dark (`#18263a → #121b2a`)
    let sidebarGradStart: NSColor
    let sidebarGradEnd: NSColor
    let sidebarGradDegrees: CGFloat
    let sidebarGradEndLocation: CGFloat
    /// Source: `lumen-v15-exact-tokens.md` `.nav button` (`#65738a` / `#9cacc5`)
    let navText: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `.nav button.on` (`#dfe7fa`/`#3f65c5` light; `#263e64`/`#c0d2ff` dark)
    let navSelectedBg: NSColor
    let navSelectedText: NSColor
    let navSelectedTopHighlight: NSColor?
    /// Source: `paste-lumen-v15.html` `.nav button:hover:not(.on)` (`#dce5f280` / `#8192bf13`)
    let navHoverBg: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `.navlabel` (`#8a98ad`)
    let navGroupLabel: NSColor
    /// Source: `paste-lumen-v15.html` `.nav button .count` (`#93a0b5` / `#8d98aa`)
    let navCountText: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `.native-row.selected` (`105deg #8295e529 → #8194e119`, dark `#8295e52e → #8194e118`)
    let rowSelectedGradStart: NSColor
    let rowSelectedGradEnd: NSColor
    /// Source: `lumen-v15-exact-tokens.md` `.native-row.selected` (`border-color: #8194e145`)
    let rowSelectedBorder: NSColor
    /// Source: `paste-lumen-v15.html` `.native-row:hover` (`#8095bc12`)
    let rowHoverBg: NSColor
    /// Source: `paste-lumen-v15.html` `.native-gallery .clip` surface
    let galleryCardGradStart: NSColor
    let galleryCardGradEnd: NSColor
    let galleryCardBorder: NSColor
    let galleryCardSelectedBorder: NSColor
    /// Source: `paste-lumen-v15.html` `.detail-preview` / code container
    let previewWellBg: NSColor
    let codeWellBg: NSColor
    let codeText: NSColor
    let codeLineNumber: NSColor
    /// Source: `paste-lumen-v15.html` `.search` (`--surface` `#fff`/`#1c293c`, `--line` `#e6ebf2`/`#2c3c52`, icon `#8292aa`, `kbd` `#edf1f7`/`#8a98ad` dark `#2b3a51`/`#a2b3cf`)
    let searchBg: NSColor
    let searchBorder: NSColor
    let searchIconColor: NSColor
    let searchKbdBg: NSColor
    let searchKbdFg: NSColor
    /// Source: `paste-lumen-v15.html` `.viewtools .iconbtn.on` (light `#dfe7fa`/`#5276ce`, dark `#2b4166`/`#b2c7ff`)
    let viewToolOnBg: NSColor
    let viewToolOnFg: NSColor
  }

  static let light = Palette(
    bg: V15Color.hex("#f8f9fc"),
    panel: V15Color.hex("#edf0f6"),
    ink: V15Color.hex("#202634"),
    muted: V15Color.hex("#7a8190"),
    line: V15Color.hex("#e2e6ee"),
    accent: V15Color.hex("#5273cf"),
    secondaryText: V15Color.hex("#586b83"),
    danger: V15Color.hex("#b34759"),
    dangerHoverBg: V15Color.hex("#b94c6014"),
    dangerPressBg: V15Color.hex("#b94c6026"),
    iconHoverBg: V15Color.hex("#8192bf20"),
    sidebarGradStart: V15Color.hex("#ecf1fa"),
    sidebarGradEnd: V15Color.hex("#f6f8fc"),
    sidebarGradDegrees: 155,
    sidebarGradEndLocation: 0.70,
    navText: V15Color.hex("#65738a"),
    navSelectedBg: V15Color.hex("#dfe7fa"),
    navSelectedText: V15Color.hex("#3f65c5"),
    navSelectedTopHighlight: V15Color.hex("#ffffff99"),
    navHoverBg: V15Color.hex("#dce5f280"),
    navGroupLabel: V15Color.hex("#8a98ad"),
    navCountText: V15Color.hex("#93a0b5"),
    rowSelectedGradStart: V15Color.hex("#8295e529"),
    rowSelectedGradEnd: V15Color.hex("#8194e119"),
    rowSelectedBorder: V15Color.hex("#8194e145"),
    rowHoverBg: V15Color.hex("#8095bc12"),
    galleryCardGradStart: V15Color.hex("#ffffff"),
    galleryCardGradEnd: V15Color.hex("#f2f5fb"),
    galleryCardBorder: V15Color.hex("#e2e6ee"),
    galleryCardSelectedBorder: V15Color.hex("#8194e1"),
    previewWellBg: V15Color.hex("#edf0f6"),
    codeWellBg: V15Color.hex("#1b2537"),
    codeText: V15Color.hex("#e2ecff"),
    codeLineNumber: V15Color.hex("#6a7d9d"),
    searchBg: V15Color.hex("#ffffff"),
    searchBorder: V15Color.hex("#e6ebf2"),
    searchIconColor: V15Color.hex("#8292aa"),
    searchKbdBg: V15Color.hex("#edf1f7"),
    searchKbdFg: V15Color.hex("#8a98ad"),
    viewToolOnBg: V15Color.hex("#dfe7fa"),
    viewToolOnFg: V15Color.hex("#5276ce")
  )

  static let dark = Palette(
    bg: V15Color.hex("#171b25"),
    panel: V15Color.hex("#202531"),
    ink: V15Color.hex("#e9edf7"),
    muted: V15Color.hex("#8d98aa"),
    line: V15Color.hex("#303746"),
    accent: V15Color.hex("#92a7ff"),
    secondaryText: V15Color.hex("#a5b7cd"),
    danger: V15Color.hex("#f0a0ab"),
    dangerHoverBg: V15Color.hex("#f0a0ab1f"),
    dangerPressBg: V15Color.hex("#f0a0ab33"),
    iconHoverBg: V15Color.hex("#8192bf24"),
    sidebarGradStart: V15Color.hex("#18263a"),
    sidebarGradEnd: V15Color.hex("#121b2a"),
    sidebarGradDegrees: 145,
    sidebarGradEndLocation: 1.00,
    navText: V15Color.hex("#9cacc5"),
    navSelectedBg: V15Color.hex("#263e64"),
    navSelectedText: V15Color.hex("#c0d2ff"),
    navSelectedTopHighlight: nil,
    navHoverBg: V15Color.hex("#8192bf13"),
    navGroupLabel: V15Color.hex("#8a98ad"),
    navCountText: V15Color.hex("#8d98aa"),
    rowSelectedGradStart: V15Color.hex("#8295e52e"),
    rowSelectedGradEnd: V15Color.hex("#8194e118"),
    rowSelectedBorder: V15Color.hex("#8194e145"),
    rowHoverBg: V15Color.hex("#8095bc18"),
    galleryCardGradStart: V15Color.hex("#232b3c"),
    galleryCardGradEnd: V15Color.hex("#1c2331"),
    galleryCardBorder: V15Color.hex("#303746"),
    galleryCardSelectedBorder: V15Color.hex("#92a7ff"),
    previewWellBg: V15Color.hex("#202531"),
    codeWellBg: V15Color.hex("#121927"),
    codeText: V15Color.hex("#e2ecff"),
    codeLineNumber: V15Color.hex("#6a7d9d"),
    searchBg: V15Color.hex("#1c293c"),
    searchBorder: V15Color.hex("#2c3c52"),
    searchIconColor: V15Color.hex("#8292aa"),
    searchKbdBg: V15Color.hex("#2b3a51"),
    searchKbdFg: V15Color.hex("#a2b3cf"),
    viewToolOnBg: V15Color.hex("#2b4166"),
    viewToolOnFg: V15Color.hex("#b2c7ff")
  )

  static func palette(isDark: Bool) -> Palette {
    isDark ? dark : light
  }

  // MARK: Window & 3-Pane Layout Geometry

  enum Layout {
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `grid-template-rows: 48px minmax(0, 1fr)`
    static let titleRowHeight: CGFloat = 48
    /// Source: `lumen-v15-exact-tokens.md` `body[data-platform=mac]` -> `border-radius: 15px`
    static let windowCornerRadius: CGFloat = 15
    /// Source: `lumen-v15-exact-tokens.md` `--side-w: 192px`
    static let sidebarWidth: CGFloat = 192
    /// Source: `lumen-v15-exact-tokens.md` `--detail-w: clamp(330px, 48%, 620px)`
    static let inspectorMinWidth: CGFloat = 330
    static let inspectorMaxWidth: CGFloat = 620
    static let inspectorDefaultRatio: CGFloat = 0.48
    /// Source: `lumen-v15-exact-tokens.md` `.splitter { width: 5px }`
    static let splitterWidth: CGFloat = 5
    /// Minimum main content area width to prevent squeezing
    static let contentMinWidth: CGFloat = 320
    /// Default & minimum window dimensions
    static let defaultWindowWidth: CGFloat = 1140
    static let defaultWindowHeight: CGFloat = 740
    static let minWindowWidth: CGFloat = 760
    static let minWindowHeight: CGFloat = 520

    /// Source: `README-Lumen-V15.md` §17.3 -> continuous pane collapse `380ms cubic-bezier(.28,.58,.26,1)`
    static let paneCollapseDuration: TimeInterval = 0.38
    static let paneCollapseCurve = V15CubicBezier(x1: 0.28, y1: 0.58, x2: 0.26, y2: 1.0)
    /// Source: `paste-lumen-v15.html` `.no-detail .inspector { translate: 12px 0 }`
    static let paneCollapseShiftX: CGFloat = 12

    static func clampedInspectorWidth(preferred: CGFloat?, availableBodyWidth: CGFloat) -> CGFloat {
      let maxByBody = max(inspectorMinWidth, availableBodyWidth - contentMinWidth - splitterWidth)
      let ceiling = min(inspectorMaxWidth, maxByBody)
      let raw = preferred ?? round(availableBodyWidth * inspectorDefaultRatio)
      return max(inspectorMinWidth, min(ceiling, raw))
    }
  }

  // MARK: macOS Custom Titlebar Tokens (.native-title under data-platform=mac)

  /// Exact 1:1 visual tokens from `docs/design/v15/paste-lumen-v15.html` L29 & L127–L129:
  /// `body[data-platform=mac] .native-title` / `.wordmark` / `.title-center` / `.window-actions`.
  enum Titlebar {
    static let height: CGFloat = 48
    static let paddingH: CGFloat = 15
    static let gap: CGFloat = 13

    /// Light: `linear-gradient(90deg, #e5eaf3, var(--a-bg))`
    static let lightGradStart = V15Color.hex("#e5eaf3")
    /// Dark: `linear-gradient(90deg, #293242, var(--a-bg))`
    static let darkGradStart = V15Color.hex("#293242")

    /// `.native-title .wordmark`: mac hides `.mark`, text `"Lumen"` 14px / weight 720 / -0.04em
    static let wordmarkText = "Lumen"
    static let wordmarkFontSize: CGFloat = 14
    static let wordmarkFontWeight = NSFont.Weight(rawValue: 0.43) // CSS 720 on SF Pro
    static let wordmarkKern: CGFloat = -0.56 // -0.04em * 14pt

    /// Sidebar toggle button (`panel` icon) placed immediately right of wordmark
    static let sidebarButtonSize: CGFloat = 28
    static let sidebarButtonRadius: CGFloat = 9
    static let sidebarGlyphSize: CGFloat = 17

    /// `.native-title .title-center`: centered `"剪贴板资料库"` 11px / weight 600 / +0.03em / var(--a-ink)
    static let centerTitleText = "剪贴板资料库"
    static let centerTitleFontSize: CGFloat = 11
    static let centerTitleKern: CGFloat = 0.33 // 0.03em * 11pt

    /// `body[data-platform=mac] .window-actions` traffic lights (`order: -3; gap: 8px; margin-right: 5px`)
    static let lightDiameter: CGFloat = 12
    static let lightGap: CGFloat = 8
    static let lightGroupMarginRight: CGFloat = 5
    static let lightBorderColor = V15Color.hex("#00000018")
    static let lightCloseColor = V15Color.hex("#ff6059")
    static let lightMinColor = V15Color.hex("#ffbd44")
    static let lightMaxColor = V15Color.hex("#28c840")
    static let lightInactiveLightColor = V15Color.hex("#d3d8e2")
    static let lightInactiveDarkColor = V15Color.hex("#3b4252")
    static let lightGlyphSize: CGFloat = 9
    static let lightGlyphColor = V15Color.hex("#39251c")
    static let lightGlyphStrokeWidth: CGFloat = 2.2
    static let lightGlyphFadeDuration: TimeInterval = 0.16
    static let lightPressScale: CGFloat = 0.91
  }

  // MARK: Sidebar Tokens

  enum Sidebar {
    /// Source: `lumen-v15-exact-tokens.md` `.sidebar { padding: 23px 15px 15px 17px }`
    static let paddingTop: CGFloat = 23
    static let paddingRight: CGFloat = 15
    static let paddingBottom: CGFloat = 15
    static let paddingLeft: CGFloat = 17
    /// Source: `lumen-v15-exact-tokens.md` `.nav { gap: 3px; margin-bottom: 25px }`
    static let navGap: CGFloat = 3
    static let navGroupBottomSpacing: CGFloat = 25
    /// Source: `lumen-v15-exact-tokens.md` `.nav button { height: 39px; gap: 10px; padding: 0 10px; border-radius: 9px; font-size: 12px }`
    static let buttonHeight: CGFloat = 39
    static let buttonGap: CGFloat = 10
    static let buttonPaddingH: CGFloat = 10
    static let buttonCornerRadius: CGFloat = 9
    static let buttonFontSize: CGFloat = 12
    /// Source: `paste-lumen-v15.html` `.nav button .ico { width: 17px; height: 17px }`
    static let buttonIconSize: CGFloat = 17
    /// Source: `paste-lumen-v15.html` `.nav button .count { font-size: 11px }`
    static let countFontSize: CGFloat = 11
    /// Source: `lumen-v15-exact-tokens.md` `.navlabel { font-size: 10px; font-weight: 600; padding: 0 10px 8px; letter-spacing: .08em }`
    static let groupLabelFontSize: CGFloat = 10
    static let groupLabelPaddingH: CGFloat = 10
    static let groupLabelPaddingBottom: CGFloat = 8
    static let groupLabelKern: CGFloat = 0.8 // 0.08em * 10pt

    /// Source: `paste-lumen-v15.html` `.brand` / `.brand .mark` / `.brand strong`
    /// `.brand { display: flex; gap: 11px; align-items: center; padding: 0 4px 20px }`
    /// `.brand .mark { width: 29px; height: 29px; border-radius: 13px; background: linear-gradient(145deg,#bce9ff,#8199fa 55%,#b9a0fd); box-shadow: 0 4px 16px #84b5ff50 }`
    /// `.brand strong { font-size: 15px; font-weight: 660; letter-spacing: -.045em }` (tagline `.brand small` is `display: none`)
    static let brandMarkSize: CGFloat = 29
    static let brandMarkCornerRadius: CGFloat = 13
    static let brandMarkGlyphSize: CGFloat = 19
    static let brandMarkGradDegrees: CGFloat = 145
    static let brandMarkGradStops: [(CGFloat, NSColor)] = [
      (0.00, V15Color.hex("#bce9ff")),
      (0.55, V15Color.hex("#8199fa")),
      (1.00, V15Color.hex("#b9a0fd"))
    ]
    static let brandMarkShadow = V15ShadowSpec(
      offsetX: 0,
      offsetY: 4,
      blurRadius: 16,
      color: V15Color.hex("#84b5ff50")
    )
    static let brandGap: CGFloat = 11
    static let brandPaddingH: CGFloat = 4
    static let brandPaddingBottom: CGFloat = 20
    static let brandTitleFontSize: CGFloat = 15
    static let brandTitleKern: CGFloat = -0.675 // -0.045em * 15pt
  }

  // MARK: App-Top, Search, Primary Button & Section-Head Tokens

  enum Toolbar {
    /// Source: `paste-lumen-v15.html` `.app-top { padding: 23px 27px 18px; gap: 12px }`
    static let paddingTop: CGFloat = 23
    static let paddingRight: CGFloat = 27
    static let paddingBottom: CGFloat = 18
    static let paddingLeft: CGFloat = 27
    static let gap: CGFloat = 12
    /// Source: `paste-lumen-v15.html` `.app-top .actions { gap: 9px }`
    static let actionsGap: CGFloat = 9

    /// Source: `paste-lumen-v15.html` `.app-top h1` -> final effective `23px`, weight `650`, `letter-spacing: -.055em`, `line-height: 1.1`
    static let titleFontSize: CGFloat = 23
    static let titleKern: CGFloat = -1.265 // -0.055em * 23pt
    static let titleLineHeightMultiple: CGFloat = 1.1
    /// Source: `paste-lumen-v15.html` `.app-top .sub` -> `12px`, `var(--muted)`, `margin-top: 6px`
    static let subFontSize: CGFloat = 12
    static let subMarginTop: CGFloat = 6

    /// Source: `paste-lumen-v15.html` `.search` -> `background: var(--surface); border: 1px solid var(--line); border-radius: 10px; padding: 9px 11px; width: 218px; gap: 8px`
    static let searchWidth: CGFloat = 218
    static let searchMinWidth: CGFloat = 135
    static let searchHeight: CGFloat = 36
    static let searchPaddingV: CGFloat = 9
    static let searchPaddingH: CGFloat = 11
    static let searchGap: CGFloat = 8
    static let searchCornerRadius: CGFloat = 10
    static let searchKbdCornerRadius: CGFloat = 6
    static let searchKbdFontSize: CGFloat = 10.5
    static let searchFocusBorder = V15Color.hex("#8ea1ec")
    static let searchFocusRing = V15Color.hex("#8095ee50")

    /// Source: `paste-lumen-v15.html` `.primary` ("新建记录") ->
    /// `background: #5279df` (hover `#3e65cf`), white text, `padding: 9px 14px`, `border-radius: 10px`,
    /// `font-size: 12px`, weight `600`, `gap: 7px`, `box-shadow: 0 4px 10px #5379de25` (hover `0 7px 18px #5379de40`)
    static let primaryBg = V15Color.hex("#5279df")
    static let primaryHoverBg = V15Color.hex("#3e65cf")
    static let primaryPaddingV: CGFloat = 9
    static let primaryPaddingH: CGFloat = 14
    static let primaryCornerRadius: CGFloat = 10
    static let primaryFontSize: CGFloat = 12
    static let primaryGap: CGFloat = 7
    static let primaryGlyphSize: CGFloat = 15
    static let primaryHeight: CGFloat = 36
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

    /// Source: `paste-lumen-v15.html` `.section-head` & `.viewtools` ->
    /// `display: flex; justify-content: space-between; gap: 9px; margin: 0 0 12px`
    /// `h2: 14px / -0.02em`, `small: 11px / margin-left 6px`
    /// `.viewtools`: `gap: 5px`, `select: 11px / max-width 100px`, `.iconbtn`: `30×30 / radius 9`
    static let sectionHeadGap: CGFloat = 9
    static let sectionHeadMarginBottom: CGFloat = 12
    static let sectionHeadHeight: CGFloat = 30
    static let sectionH2FontSize: CGFloat = 14
    static let sectionH2Kern: CGFloat = -0.28 // -0.02em * 14pt
    static let sectionCountFontSize: CGFloat = 11
    static let sectionCountMarginLeft: CGFloat = 6
    static let viewToolsGap: CGFloat = 5
    static let viewToolsSortFontSize: CGFloat = 11
    static let viewToolsSortMaxWidth: CGFloat = 100
    static let viewToolsIconBtnSize: CGFloat = 30
    static let viewToolsIconBtnRadius: CGFloat = 9
    static let viewToolsIconGlyphSize: CGFloat = 16

    /// Source: `paste-lumen-v15.html` `.nicon` & `README-Lumen-V15.md` §13.1
    static let iconButtonSize: CGFloat = 32
    static let iconButtonRadius: CGFloat = 9
    static let iconGlyphSize: CGFloat = 17
    static let pressScale: CGFloat = 0.91
    static let viewToggleActiveShadow = V15ShadowSpec(
      offsetX: 0,
      offsetY: 1,
      blurRadius: 4,
      color: V15Color.hex("#15284c18")
    )
  }

  // MARK: List Row & Gallery Tokens

  enum History {
    /// Source: `lumen-v15-exact-tokens.md` `.native-row { height: 52px; gap: 7px; padding: 6px 9px; border-radius: 8px; border: 1px solid transparent }`
    static let rowHeight: CGFloat = 52
    static let rowGap: CGFloat = 7
    static let rowPaddingV: CGFloat = 6
    static let rowPaddingH: CGFloat = 9
    static let rowCornerRadius: CGFloat = 8
    static let rowBorderWidth: CGFloat = 1
    /// Source: `lumen-v15-exact-tokens.md` `.native-row.selected` -> `linear-gradient(105deg, ...)`
    static let rowSelectedGradientDegrees: CGFloat = 105
    /// Source: `README-Lumen-V15.md` §18.3 -> list content icon `25–28px`, title `13/600`, subtitle `11/400`, time `11` tabular-nums
    static let rowThumbSize: CGFloat = 28
    static let rowThumbIconSize: CGFloat = 26
    static let rowThumbCornerRadius: CGFloat = 6
    static let rowTitleFontSize: CGFloat = 13
    static let rowSubtitleFontSize: CGFloat = 11
    static let rowTimeFontSize: CGFloat = 11
    static let rowSourceIconSize: CGFloat = 16
    static let rowSourceFontSize: CGFloat = 11
    static let rowNarrowSourceCollapseWidth: CGFloat = 440
    /// Time group header height
    static let groupHeaderHeight: CGFloat = 28
    static let groupHeaderFontSize: CGFloat = 11

    /// Source: `paste-lumen-v15.html` `.native-gallery` & `README-Lumen-V15.md` §8 / §17.3
    static let galleryPaddingH: CGFloat = 15
    static let galleryPaddingBottom: CGFloat = 16
    static let galleryMinCardWidth: CGFloat = 155
    static let galleryCardHeight: CGFloat = 170
    static let galleryGap: CGFloat = 11
    static let galleryCornerRadius: CGFloat = 10
    static let galleryFlipDuration: TimeInterval = 0.26 // within 220–330ms
    static let galleryFlipCurve = V15CubicBezier(x1: 0.22, y1: 0.85, x2: 0.26, y2: 1.0)
  }

  // MARK: Inspector Tokens

  enum Inspector {
    /// Source: `README-Lumen-V15.md` §13.1 & `paste-lumen-v15.html` `.detail-toolbar`
    /// `height: 48px; padding-inline: 17px; gap: 5px; .nicon: 32×32, radius 9, glyph 18`
    static let toolbarHeight: CGFloat = 48
    static let toolbarPaddingH: CGFloat = 17
    static let toolbarGap: CGFloat = 5
    static let toolbarButtonSize: CGFloat = 32
    static let toolbarGlyphSize: CGFloat = 18
    static let toolbarButtonRadius: CGFloat = 9
    static let toolbarTypeGlyphSize: CGFloat = 19
    static let toolbarTypeFontSize: CGFloat = 12.5

    /// Source: `README-Lumen-V15.md` §13.1 & `paste-lumen-v15.html` `.v11-copy`
    /// `min-width: 88px; max-width: 112px; height: 34px; border-radius: 9px; glyph 16; padding 0 13; gap 7`
    static let copyMinWidth: CGFloat = 88
    static let copyMaxWidth: CGFloat = 112
    static let copyHeight: CGFloat = 34
    static let copyCornerRadius: CGFloat = 9
    static let copyGlyphSize: CGFloat = 16
    static let copyFontSize: CGFloat = 12
    static let copyGap: CGFloat = 7
    static let copyPaddingH: CGFloat = 13
    static let copyGradStart = V15Color.hex("#687bd2")
    static let copyGradEnd = V15Color.hex("#5265ba")
    static let copyHoverGradStart = V15Color.hex("#7588db")
    static let copyHoverGradEnd = V15Color.hex("#5c70c5")
    static let copySuccessBg = V15Color.hex("#2f8f63")
    static let copyErrorBg = V15Color.hex("#b34759")
    static let copyFeedbackResetDelay: TimeInterval = 1.1

    /// Source: `paste-lumen-v15.html` `.detail-caption` & `README-Lumen-V15.md` §18.3
    static let contentPaddingH: CGFloat = 20
    static let titleFontSize: CGFloat = 20
    static let subtitleFontSize: CGFloat = 12
    static let bodyTextFontSize: CGFloat = 13.5
    static let codeFontSize: CGFloat = 12.5
    static let codeLineHeightMultiple: CGFloat = 1.75
    static let metaLabelFontSize: CGFloat = 10.5
    static let metaValueFontSize: CGFloat = 12
    /// Source: `paste-lumen-v15.html` line 112 `.native-bottom { min-height: 56px; padding: 12px 18px 13px }`
    static let bottomBarHeight: CGFloat = 56
  }

  // MARK: Tooltip Tokens (§13.1 `.v11-tooltip`)

  enum Tooltip {
    /// Source: `README-Lumen-V15.md` §13.1 & `paste-lumen-v15.html` `.v11-tooltip`
    static let delay: TimeInterval = 0.42
    static let paddingV: CGFloat = 6
    static let paddingH: CGFloat = 9
    static let cornerRadius: CGFloat = 7
    static let fontSize: CGFloat = 11
    static let lightBg = V15Color.hex("#233249f5")
    static let lightFg = V15Color.hex("#f0f5fc")
    static let lightBorder = V15Color.hex("#ffffff26")
    static let darkBg = V15Color.hex("#e5ecf7f5")
    static let darkFg = V15Color.hex("#24374e")
    static let darkBorder = V15Color.hex("#ffffff77")
    static let shadow = V15ShadowSpec(
      offsetX: 0,
      offsetY: 4,
      blurRadius: 15,
      color: V15Color.hex("#18243a35")
    )
  }
}

// MARK: - V15 Library Operation Glyphs (24×24 Grid, stroke-width 1.65, §13.1)

enum V15LibGlyph: String {
  case sidebarToggle
  case inspectorToggle
  case orbit
  case search
  case list
  case grid
  case sort
  case sun
  case moon
  case plus
  case copy
  case trash
  case edit
  case eye
  case pin
  case check
  case settings
  case allItems
  case clock
  case shield
  case undo
  case close
  case external
  case chevronDown
  case folder
  case sync
}

enum V15LibraryGlyphs {
  private static let cache = NSCache<NSString, NSImage>()

  static func image(
    _ glyph: V15LibGlyph,
    size: CGFloat,
    color: NSColor,
    strokeWidth: CGFloat = 1.65,
    filled: Bool = false
  ) -> NSImage {
    let rgb = color.usingColorSpace(.sRGB) ?? color
    let cKey = "\(Int((rgb.redComponent * 255).rounded()))-\(Int((rgb.greenComponent * 255).rounded()))-\(Int((rgb.blueComponent * 255).rounded()))-\(Int((rgb.alphaComponent * 255).rounded()))"
    let key = "lib:\(glyph.rawValue):\(Int(round(size * 10))):\(Int(round(strokeWidth * 100))):\(filled ? 1 : 0):\(cKey)" as NSString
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
      draw(glyph, in: ctx, filled: filled)
      ctx.restoreGState()
      return true
    }
    cache.setObject(img, forKey: key)
    return img
  }

  private static func draw(_ glyph: V15LibGlyph, in ctx: CGContext, filled: Bool) {
    switch glyph {
    case .sidebarToggle:
      // Exact `paste-lumen-v15.html` L307 `paths.panel`:
      // `<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/>`
      ctx.addPath(CGPath(roundedRect: CGRect(x: 3, y: 4, width: 18, height: 16), cornerWidth: 2, cornerHeight: 2, transform: nil))
      ctx.move(to: CGPoint(x: 9, y: 4))
      ctx.addLine(to: CGPoint(x: 9, y: 20))
      ctx.strokePath()

    case .inspectorToggle:
      // Right inspector panel icon (outer frame + right panel divider + right panel indicator)
      ctx.addPath(CGPath(roundedRect: CGRect(x: 3.5, y: 4.5, width: 17, height: 15), cornerWidth: 2.5, cornerHeight: 2.5, transform: nil))
      ctx.move(to: CGPoint(x: 14.5, y: 4.5))
      ctx.addLine(to: CGPoint(x: 14.5, y: 19.5))
      ctx.strokePath()
      if filled {
        ctx.saveGState()
        ctx.setAlpha(0.28)
        ctx.fill(CGRect(x: 15.0, y: 5.4, width: 4.6, height: 13.2))
        ctx.restoreGState()
      }
      ctx.setLineWidth(1.35)
      for y in [8.8, 12.0, 15.2] {
        ctx.move(to: CGPoint(x: 16.3, y: y))
        ctx.addLine(to: CGPoint(x: 18.4, y: y))
      }
      ctx.strokePath()

    case .orbit:
      // Bottom dock / Orbit shelf icon
      ctx.addPath(CGPath(roundedRect: CGRect(x: 3.5, y: 4.5, width: 17, height: 15), cornerWidth: 2.5, cornerHeight: 2.5, transform: nil))
      ctx.move(to: CGPoint(x: 3.5, y: 14.2))
      ctx.addLine(to: CGPoint(x: 20.5, y: 14.2))
      ctx.move(to: CGPoint(x: 7.5, y: 16.8))
      ctx.addLine(to: CGPoint(x: 10.5, y: 16.8))
      ctx.move(to: CGPoint(x: 13.5, y: 16.8))
      ctx.addLine(to: CGPoint(x: 16.5, y: 16.8))
      ctx.strokePath()

    case .search:
      // V12 `paths.search`: circle(10.4, 10.4, 6.15), line (15,15)->(19.8,19.8)
      ctx.strokeEllipse(in: CGRect(x: 4.25, y: 4.25, width: 12.3, height: 12.3))
      ctx.move(to: CGPoint(x: 15.0, y: 15.0))
      ctx.addLine(to: CGPoint(x: 19.8, y: 19.8))
      ctx.strokePath()

    case .list:
      // `paths.list`: M5 6h14 M5 12h14 M5 18h14
      for y in [6.5, 12.0, 17.5] {
        ctx.move(to: CGPoint(x: 5, y: y))
        ctx.addLine(to: CGPoint(x: 19, y: y))
      }
      ctx.strokePath()

    case .grid:
      // `paths.grid`: 4 rounded 7×7 squares
      for (x, y) in [(3.5, 3.5), (13.5, 3.5), (3.5, 13.5), (13.5, 13.5)] {
        ctx.addPath(CGPath(roundedRect: CGRect(x: x, y: y, width: 7, height: 7), cornerWidth: 1.5, cornerHeight: 1.5, transform: nil))
      }
      ctx.strokePath()

    case .sort:
      ctx.move(to: CGPoint(x: 4.5, y: 7))
      ctx.addLine(to: CGPoint(x: 19.5, y: 7))
      ctx.move(to: CGPoint(x: 7.5, y: 12))
      ctx.addLine(to: CGPoint(x: 16.5, y: 12))
      ctx.move(to: CGPoint(x: 10.5, y: 17))
      ctx.addLine(to: CGPoint(x: 13.5, y: 17))
      ctx.strokePath()

    case .sun:
      // `paths.sun`
      ctx.strokeEllipse(in: CGRect(x: 8, y: 8, width: 8, height: 8))
      let rays: [(CGPoint, CGPoint)] = [
        (CGPoint(x: 12, y: 2.5), CGPoint(x: 12, y: 4.5)),
        (CGPoint(x: 12, y: 19.5), CGPoint(x: 12, y: 21.5)),
        (CGPoint(x: 2.5, y: 12), CGPoint(x: 4.5, y: 12)),
        (CGPoint(x: 19.5, y: 12), CGPoint(x: 21.5, y: 12)),
        (CGPoint(x: 5.3, y: 5.3), CGPoint(x: 6.8, y: 6.8)),
        (CGPoint(x: 17.2, y: 17.2), CGPoint(x: 18.7, y: 18.7)),
        (CGPoint(x: 5.3, y: 18.7), CGPoint(x: 6.8, y: 17.2)),
        (CGPoint(x: 17.2, y: 6.8), CGPoint(x: 18.7, y: 5.3))
      ]
      for (a, b) in rays {
        ctx.move(to: a)
        ctx.addLine(to: b)
      }
      ctx.strokePath()

    case .moon:
      // `paths.moon`: crescent arc
      ctx.move(to: CGPoint(x: 19.5, y: 14.5))
      ctx.addCurve(to: CGPoint(x: 9.5, y: 4.5), control1: CGPoint(x: 13.6, y: 15.2), control2: CGPoint(x: 8.8, y: 10.4))
      ctx.addCurve(to: CGPoint(x: 12.2, y: 20.5), control1: CGPoint(x: 3.5, y: 7.4), control2: CGPoint(x: 5.5, y: 19.8))
      ctx.addCurve(to: CGPoint(x: 19.5, y: 14.5), control1: CGPoint(x: 15.8, y: 20.8), control2: CGPoint(x: 18.6, y: 17.8))
      ctx.closePath()
      ctx.strokePath()

    case .plus:
      // V12 `paths.plus`: M12 5.5v13 M5.5 12h13
      ctx.move(to: CGPoint(x: 12, y: 5.5))
      ctx.addLine(to: CGPoint(x: 12, y: 18.5))
      ctx.move(to: CGPoint(x: 5.5, y: 12))
      ctx.addLine(to: CGPoint(x: 18.5, y: 12))
      ctx.strokePath()

    case .copy:
      // V12 `paths.copy`: two overlapping rounded rectangles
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

    case .trash:
      // V12 `paths.trash`: rounded bin with lid & vertical ribs (§13.1)
      ctx.move(to: CGPoint(x: 4.75, y: 6.75))
      ctx.addLine(to: CGPoint(x: 19.25, y: 6.75))
      ctx.move(to: CGPoint(x: 9, y: 6.75))
      ctx.addLine(to: CGPoint(x: 9, y: 5.2))
      ctx.addArc(tangent1End: CGPoint(x: 9, y: 3.5), tangent2End: CGPoint(x: 10.75, y: 3.5), radius: 1.7)
      ctx.addLine(to: CGPoint(x: 13.25, y: 3.5))
      ctx.addArc(tangent1End: CGPoint(x: 15, y: 3.5), tangent2End: CGPoint(x: 15, y: 5.2), radius: 1.7)
      ctx.addLine(to: CGPoint(x: 15, y: 6.75))
      ctx.move(to: CGPoint(x: 6.35, y: 7.1))
      ctx.addLine(to: CGPoint(x: 7.1, y: 17.65))
      ctx.addArc(tangent1End: CGPoint(x: 7.3, y: 20.3), tangent2End: CGPoint(x: 9.95, y: 20.3), radius: 2.65)
      ctx.addLine(to: CGPoint(x: 14.05, y: 20.3))
      ctx.addArc(tangent1End: CGPoint(x: 16.7, y: 20.3), tangent2End: CGPoint(x: 16.9, y: 17.65), radius: 2.65)
      ctx.addLine(to: CGPoint(x: 17.65, y: 7.1))
      ctx.move(to: CGPoint(x: 10, y: 10.75))
      ctx.addLine(to: CGPoint(x: 10, y: 16.15))
      ctx.move(to: CGPoint(x: 14, y: 10.75))
      ctx.addLine(to: CGPoint(x: 14, y: 16.15))
      ctx.strokePath()

    case .edit:
      // V12 `paths.edit`: pencil + baseline
      ctx.move(to: CGPoint(x: 5, y: 15.9))
      ctx.addLine(to: CGPoint(x: 15.7, y: 5.2))
      ctx.addCurve(to: CGPoint(x: 18.8, y: 5.3), control1: CGPoint(x: 16.6, y: 4.3), control2: CGPoint(x: 18.0, y: 4.3))
      ctx.addCurve(to: CGPoint(x: 18.8, y: 8.3), control1: CGPoint(x: 19.6, y: 6.2), control2: CGPoint(x: 19.6, y: 7.5))
      ctx.addLine(to: CGPoint(x: 8.1, y: 19.0))
      ctx.addLine(to: CGPoint(x: 5, y: 19.0))
      ctx.closePath()
      ctx.move(to: CGPoint(x: 13.9, y: 7.0))
      ctx.addLine(to: CGPoint(x: 17.0, y: 10.1))
      ctx.move(to: CGPoint(x: 5, y: 19.0))
      ctx.addLine(to: CGPoint(x: 19, y: 19.0))
      ctx.strokePath()

    case .eye:
      // Preview eye / Quick Look expand
      ctx.move(to: CGPoint(x: 2.8, y: 12))
      ctx.addCurve(to: CGPoint(x: 21.2, y: 12), control1: CGPoint(x: 6.2, y: 6.2), control2: CGPoint(x: 17.8, y: 6.2))
      ctx.addCurve(to: CGPoint(x: 2.8, y: 12), control1: CGPoint(x: 17.8, y: 17.8), control2: CGPoint(x: 6.2, y: 17.8))
      ctx.strokePath()
      ctx.strokeEllipse(in: CGRect(x: 9.2, y: 9.2, width: 5.6, height: 5.6))

    case .pin:
      // V12 `paths.pin`
      ctx.saveGState()
      ctx.translateBy(x: 1.2, y: 1.2)
      ctx.scaleBy(x: 0.9, y: 0.9)
      ctx.move(to: CGPoint(x: 14.7, y: 3.6))
      ctx.addLine(to: CGPoint(x: 20.4, y: 9.3))
      ctx.addLine(to: CGPoint(x: 16.8, y: 10.1))
      ctx.addLine(to: CGPoint(x: 13.7, y: 14.7))
      ctx.addLine(to: CGPoint(x: 11.6, y: 15.35))
      ctx.addLine(to: CGPoint(x: 8.6, y: 12.35))
      ctx.addLine(to: CGPoint(x: 5.6, y: 9.35))
      ctx.addLine(to: CGPoint(x: 6.25, y: 7.25))
      ctx.addLine(to: CGPoint(x: 10.85, y: 4.15))
      ctx.closePath()
      if filled {
        ctx.drawPath(using: .fillStroke)
      } else {
        ctx.strokePath()
      }
      ctx.restoreGState()
      ctx.move(to: CGPoint(x: 10.1, y: 13.9))
      ctx.addLine(to: CGPoint(x: 4.1, y: 19.9))
      ctx.strokePath()

    case .check:
      ctx.move(to: CGPoint(x: 5, y: 12))
      ctx.addLine(to: CGPoint(x: 9.5, y: 16.5))
      ctx.addLine(to: CGPoint(x: 19, y: 6.5))
      ctx.strokePath()

    case .settings:
      // Clean gear wheel
      ctx.strokeEllipse(in: CGRect(x: 8.8, y: 8.8, width: 6.4, height: 6.4))
      ctx.strokeEllipse(in: CGRect(x: 4.5, y: 4.5, width: 15, height: 15))
      for i in 0..<8 {
        let angle = CGFloat(i) * .pi / 4.0
        let x1 = 12 + cos(angle) * 7.6
        let y1 = 12 + sin(angle) * 7.6
        let x2 = 12 + cos(angle) * 9.8
        let y2 = 12 + sin(angle) * 9.8
        ctx.move(to: CGPoint(x: x1, y: y1))
        ctx.addLine(to: CGPoint(x: x2, y: y2))
      }
      ctx.strokePath()

    case .allItems:
      // Stacked library layers
      ctx.move(to: CGPoint(x: 12, y: 4.2))
      ctx.addLine(to: CGPoint(x: 20, y: 8.6))
      ctx.addLine(to: CGPoint(x: 12, y: 13.0))
      ctx.addLine(to: CGPoint(x: 4, y: 8.6))
      ctx.closePath()
      ctx.move(to: CGPoint(x: 4, y: 12.6))
      ctx.addLine(to: CGPoint(x: 12, y: 17.0))
      ctx.addLine(to: CGPoint(x: 20, y: 12.6))
      ctx.move(to: CGPoint(x: 4, y: 16.2))
      ctx.addLine(to: CGPoint(x: 12, y: 20.4))
      ctx.addLine(to: CGPoint(x: 20, y: 16.2))
      ctx.strokePath()

    case .clock:
      // `paths.clock`
      ctx.strokeEllipse(in: CGRect(x: 3.5, y: 3.5, width: 17, height: 17))
      ctx.move(to: CGPoint(x: 12, y: 7.2))
      ctx.addLine(to: CGPoint(x: 12, y: 12.2))
      ctx.addLine(to: CGPoint(x: 15.2, y: 14.2))
      ctx.strokePath()

    case .shield:
      ctx.move(to: CGPoint(x: 12, y: 3.2))
      ctx.addLine(to: CGPoint(x: 19.5, y: 6.2))
      ctx.addLine(to: CGPoint(x: 19.5, y: 11.8))
      ctx.addCurve(to: CGPoint(x: 12, y: 21), control1: CGPoint(x: 19.5, y: 16.5), control2: CGPoint(x: 15.8, y: 19.4))
      ctx.addCurve(to: CGPoint(x: 4.5, y: 11.8), control1: CGPoint(x: 8.2, y: 19.4), control2: CGPoint(x: 4.5, y: 16.5))
      ctx.addLine(to: CGPoint(x: 4.5, y: 6.2))
      ctx.closePath()
      ctx.move(to: CGPoint(x: 8.8, y: 12.1))
      ctx.addLine(to: CGPoint(x: 11.2, y: 14.5))
      ctx.addLine(to: CGPoint(x: 15.6, y: 9.6))
      ctx.strokePath()

    case .undo:
      ctx.move(to: CGPoint(x: 8.5, y: 8.5))
      ctx.addLine(to: CGPoint(x: 4.5, y: 12))
      ctx.addLine(to: CGPoint(x: 8.5, y: 15.5))
      ctx.move(to: CGPoint(x: 5, y: 12))
      ctx.addLine(to: CGPoint(x: 14.5, y: 12))
      ctx.addArc(center: CGPoint(x: 14.5, y: 15.5), radius: 3.5, startAngle: -.pi / 2, endAngle: .pi / 2, clockwise: false)
      ctx.addLine(to: CGPoint(x: 11, y: 19))
      ctx.strokePath()

    case .close:
      ctx.move(to: CGPoint(x: 7, y: 7))
      ctx.addLine(to: CGPoint(x: 17, y: 17))
      ctx.move(to: CGPoint(x: 17, y: 7))
      ctx.addLine(to: CGPoint(x: 7, y: 17))
      ctx.strokePath()

    case .external:
      ctx.move(to: CGPoint(x: 14, y: 5))
      ctx.addLine(to: CGPoint(x: 19, y: 5))
      ctx.addLine(to: CGPoint(x: 19, y: 10))
      ctx.move(to: CGPoint(x: 19, y: 5))
      ctx.addLine(to: CGPoint(x: 10, y: 14))
      ctx.move(to: CGPoint(x: 17, y: 13))
      ctx.addLine(to: CGPoint(x: 17, y: 18))
      ctx.addArc(tangent1End: CGPoint(x: 17, y: 19), tangent2End: CGPoint(x: 16, y: 19), radius: 1)
      ctx.addLine(to: CGPoint(x: 6, y: 19))
      ctx.addArc(tangent1End: CGPoint(x: 5, y: 19), tangent2End: CGPoint(x: 5, y: 18), radius: 1)
      ctx.addLine(to: CGPoint(x: 5, y: 8))
      ctx.addArc(tangent1End: CGPoint(x: 5, y: 7), tangent2End: CGPoint(x: 6, y: 7), radius: 1)
      ctx.addLine(to: CGPoint(x: 11, y: 7))
      ctx.strokePath()

    case .chevronDown:
      ctx.move(to: CGPoint(x: 7, y: 9.5))
      ctx.addLine(to: CGPoint(x: 12, y: 14.5))
      ctx.addLine(to: CGPoint(x: 17, y: 9.5))
      ctx.strokePath()

    case .folder:
      ctx.move(to: CGPoint(x: 3.5, y: 7.5))
      ctx.addArc(tangent1End: CGPoint(x: 3.5, y: 5.5), tangent2End: CGPoint(x: 5.5, y: 5.5), radius: 2)
      ctx.addLine(to: CGPoint(x: 9.2, y: 5.5))
      ctx.addLine(to: CGPoint(x: 11.2, y: 7.8))
      ctx.addLine(to: CGPoint(x: 18.5, y: 7.8))
      ctx.addArc(tangent1End: CGPoint(x: 20.5, y: 7.8), tangent2End: CGPoint(x: 20.5, y: 9.8), radius: 2)
      ctx.addLine(to: CGPoint(x: 20.5, y: 17.5))
      ctx.addArc(tangent1End: CGPoint(x: 20.5, y: 19.5), tangent2End: CGPoint(x: 18.5, y: 19.5), radius: 2)
      ctx.addLine(to: CGPoint(x: 5.5, y: 19.5))
      ctx.addArc(tangent1End: CGPoint(x: 3.5, y: 19.5), tangent2End: CGPoint(x: 3.5, y: 17.5), radius: 2)
      ctx.closePath()
      ctx.strokePath()

    case .sync:
      ctx.addArc(center: CGPoint(x: 12, y: 12), radius: 7, startAngle: -2.4, endAngle: 0.4, clockwise: false)
      ctx.strokePath()
      ctx.addArc(center: CGPoint(x: 12, y: 12), radius: 7, startAngle: 0.74, endAngle: 3.54, clockwise: false)
      ctx.strokePath()
      ctx.move(to: CGPoint(x: 18.2, y: 7.2))
      ctx.addLine(to: CGPoint(x: 18.6, y: 10.6))
      ctx.addLine(to: CGPoint(x: 15.4, y: 9.8))
      ctx.move(to: CGPoint(x: 5.8, y: 16.8))
      ctx.addLine(to: CGPoint(x: 5.4, y: 13.4))
      ctx.addLine(to: CGPoint(x: 8.6, y: 14.2))
      ctx.strokePath()
    }
  }
}

// MARK: - Single Floating Tooltip Overlay (§13.1 `.v11-tooltip`)

/// Single floating tooltip window (`420ms` delay, `6×9` padding, `7` radius, `11pt`).
/// Dismisses cleanly on leave, press, Esc, or page change; never duplicates system tooltips.
final class V15LibraryTooltipController {
  static let shared = V15LibraryTooltipController()

  private let panel: NSPanel
  private let host = V15FlippedContainerView()
  private let pillLayer = CALayer()
  private let label = NSTextField(labelWithString: "")

  private var pendingWork: DispatchWorkItem?
  private weak var currentAnchor: NSView?
  private var isShown = false
  private var activeHitScreenRect: NSRect?
  private var localMouseMonitor: Any?
  private var globalMouseMonitor: Any?
  private let shadowPad: CGFloat = 16

  private init() {
    panel = NSPanel(
      contentRect: NSRect(x: 0, y: 0, width: 120, height: 40),
      styleMask: [.borderless, .nonactivatingPanel],
      backing: .buffered,
      defer: false
    )
    panel.isOpaque = false
    panel.backgroundColor = .clear
    panel.hasShadow = false
    panel.ignoresMouseEvents = true
    panel.isReleasedWhenClosed = false
    panel.hidesOnDeactivate = false
    panel.level = .statusBar
    panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]

    host.wantsLayer = true
    host.layer?.masksToBounds = false
    panel.contentView = host

    pillLayer.cornerRadius = V15LibTokens.Tooltip.cornerRadius
    pillLayer.borderWidth = 1
    host.layer?.addSublayer(pillLayer)

    label.font = .systemFont(ofSize: V15LibTokens.Tooltip.fontSize, weight: .regular)
    label.lineBreakMode = .byTruncatingTail
    label.maximumNumberOfLines = 1
    label.isBordered = false
    label.drawsBackground = false
    label.isEditable = false
    label.isSelectable = false
    host.addSubview(label)
  }

  func schedule(
    text: String,
    for view: NSView,
    verticalVisualOffset: CGFloat = 0,
    preferAbove: Bool = false,
    requirePointerInside: Bool = false
  ) {
    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else {
      hideImmediate()
      return
    }
    pendingWork?.cancel()
    stopPointerBoundaryMonitors()
    currentAnchor = view

    let delay = isShown ? 0.08 : V15LibTokens.Tooltip.delay
    let work = DispatchWorkItem { [weak self, weak view] in
      guard let self, let view, self.currentAnchor === view, view.window?.isVisible == true else { return }
      self.present(
        text: trimmed,
        anchor: view,
        verticalVisualOffset: verticalVisualOffset,
        preferAbove: preferAbove,
        requirePointerInside: requirePointerInside
      )
    }
    pendingWork = work
    DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
  }

  func hideImmediate(for view: NSView? = nil) {
    if let view, currentAnchor !== view { return }
    pendingWork?.cancel()
    pendingWork = nil
    stopPointerBoundaryMonitors()
    currentAnchor = nil
    isShown = false
    NSAnimationContext.runAnimationGroup { ctx in
      ctx.duration = 0
      self.panel.animator().alphaValue = 0
    }
    panel.alphaValue = 0
    panel.orderOut(nil)
  }

  func hide(for view: NSView? = nil) {
    if let view, currentAnchor !== view { return }
    pendingWork?.cancel()
    pendingWork = nil
    stopPointerBoundaryMonitors()
    currentAnchor = nil
    guard isShown || panel.isVisible else { return }
    isShown = false
    if !V15Motion.isEnabled {
      panel.orderOut(nil)
      panel.alphaValue = 0
      return
    }
    NSAnimationContext.runAnimationGroup({ ctx in
      ctx.duration = 0.14
      ctx.timingFunction = CAMediaTimingFunction(name: .easeIn)
      self.panel.animator().alphaValue = 0
    }, completionHandler: { [weak self] in
      guard let self, !self.isShown else { return }
      self.panel.orderOut(nil)
    })
  }

  private func startPointerBoundaryMonitors(hitScreenRect: NSRect) {
    stopPointerBoundaryMonitors()
    activeHitScreenRect = hitScreenRect
    let checkExit: () -> Void = { [weak self] in
      guard let self, self.isShown, let rect = self.activeHitScreenRect else { return }
      if !rect.contains(NSEvent.mouseLocation) {
        self.hideImmediate()
      }
    }
    localMouseMonitor = NSEvent.addLocalMonitorForEvents(
      matching: [.mouseMoved, .leftMouseDown, .rightMouseDown, .scrollWheel]
    ) { [weak self] event in
      if event.type == .mouseMoved {
        checkExit()
      } else {
        self?.hideImmediate()
      }
      return event
    }
    globalMouseMonitor = NSEvent.addGlobalMonitorForEvents(
      matching: [.mouseMoved, .leftMouseDown, .rightMouseDown, .scrollWheel]
    ) { [weak self] event in
      if event.type == .mouseMoved {
        checkExit()
      } else {
        self?.hideImmediate()
      }
    }
  }

  private func stopPointerBoundaryMonitors() {
    activeHitScreenRect = nil
    if let local = localMouseMonitor {
      NSEvent.removeMonitor(local)
      localMouseMonitor = nil
    }
    if let global = globalMouseMonitor {
      NSEvent.removeMonitor(global)
      globalMouseMonitor = nil
    }
  }

  private func present(
    text: String,
    anchor: NSView,
    verticalVisualOffset: CGFloat = 0,
    preferAbove: Bool = false,
    requirePointerInside: Bool = false
  ) {
    guard let win = anchor.window else { return }
    let rectInWindow = anchor.convert(anchor.bounds, to: nil)
    var rectOnScreen = win.convertToScreen(rectInWindow)
    // CSS/flipped Y offset (e.g. -7pt upward lift) maps to +7pt in AppKit bottom-up screen Y.
    rectOnScreen.origin.y -= verticalVisualOffset
    if requirePointerInside && !rectOnScreen.contains(NSEvent.mouseLocation) {
      hideImmediate(for: anchor)
      return
    }

    let isDark = V15Motion.isDarkTheme
    label.stringValue = text
    label.textColor = isDark ? V15LibTokens.Tooltip.darkFg : V15LibTokens.Tooltip.lightFg
    label.sizeToFit()

    let maxTextW: CGFloat = 242
    let textW = min(maxTextW, ceil(label.frame.width))
    let textH = ceil(label.frame.height)
    let pillW = textW + V15LibTokens.Tooltip.paddingH * 2
    let pillH = textH + V15LibTokens.Tooltip.paddingV * 2
    let panelW = pillW + shadowPad * 2
    let panelH = pillH + shadowPad * 2

    let screenFrame = win.screen?.visibleFrame ?? NSScreen.main?.visibleFrame

    var x = rectOnScreen.midX - panelW * 0.5
    var y = preferAbove
      ? (rectOnScreen.maxY + 6 - shadowPad)
      : (rectOnScreen.minY - pillH - 6 - shadowPad)
    if let vis = screenFrame {
      if preferAbove {
        if y + panelH - shadowPad > vis.maxY - 6 {
          y = rectOnScreen.minY - pillH - 6 - shadowPad
        }
      } else if y + shadowPad < vis.minY + 6 {
        y = rectOnScreen.maxY + 6 - shadowPad
      }
      x = max(vis.minX - shadowPad + 6, min(vis.maxX - panelW + shadowPad - 6, x))
      y = max(vis.minY - shadowPad + 6, min(vis.maxY - panelH + shadowPad - 6, y))
    }

    let frame = NSRect(x: round(x), y: round(y), width: panelW, height: panelH)
    let pillRect = CGRect(x: shadowPad, y: shadowPad, width: pillW, height: pillH)

    CATransaction.begin()
    CATransaction.setDisableActions(true)
    host.frame = NSRect(origin: .zero, size: frame.size)
    pillLayer.frame = pillRect
    pillLayer.backgroundColor = (isDark ? V15LibTokens.Tooltip.darkBg : V15LibTokens.Tooltip.lightBg).cgColor
    pillLayer.borderColor = (isDark ? V15LibTokens.Tooltip.darkBorder : V15LibTokens.Tooltip.lightBorder).cgColor
    V15Materials.applyShadow(to: pillLayer, spec: V15LibTokens.Tooltip.shadow, cornerRadius: V15LibTokens.Tooltip.cornerRadius)
    label.frame = NSRect(
      x: pillRect.minX + V15LibTokens.Tooltip.paddingH,
      y: pillRect.minY + floor((pillH - textH) * 0.5),
      width: textW,
      height: textH
    )
    CATransaction.commit()

    let wasShown = isShown
    isShown = true
    if requirePointerInside {
      startPointerBoundaryMonitors(hitScreenRect: rectOnScreen)
    } else {
      stopPointerBoundaryMonitors()
    }
    panel.setFrame(frame, display: true)
    if !wasShown && V15Motion.isEnabled {
      panel.alphaValue = 0
      panel.orderFrontRegardless()
      NSAnimationContext.runAnimationGroup { ctx in
        ctx.duration = 0.14
        ctx.timingFunction = CAMediaTimingFunction(name: .easeOut)
        self.panel.animator().alphaValue = 1
      }
    } else {
      panel.alphaValue = 1
      panel.orderFrontRegardless()
    }
  }
}

// MARK: - V15 Tactile Icon Action Button (.nicon, §13.1 / §13.3)

/// Standardized vector icon button (`32×32`, `9` radius, `17–18` glyph, press `0.91`,
/// hover background/color, keyboard focus ring, single floating Tooltip, accessibility expanded).
final class V15LibraryIconButton: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { isEnabled && !isHidden }

  private let bgLayer = CALayer()
  private let focusLayer = CALayer()
  private let iconView = NSImageView()

  private var glyph: V15LibGlyph
  private let glyphSize: CGFloat
  private let buttonSize: NSSize
  private let cornerRadius: CGFloat
  private let isDanger: Bool

  private var tooltipText: String
  private var isDark = false
  private var isHovered = false
  private var isPressed = false
  private var isActive = false
  private var isEnabled = true
  private var isPillSegment = false

  var onAction: (() -> Void)?

  init(
    glyph: V15LibGlyph,
    glyphSize: CGFloat = V15LibTokens.Toolbar.iconGlyphSize,
    size: NSSize = NSSize(width: V15LibTokens.Toolbar.iconButtonSize, height: V15LibTokens.Toolbar.iconButtonSize),
    cornerRadius: CGFloat = V15LibTokens.Toolbar.iconButtonRadius,
    tooltip: String,
    isDanger: Bool = false,
    isPillSegment: Bool = false
  ) {
    self.glyph = glyph
    self.glyphSize = glyphSize
    self.buttonSize = size
    self.cornerRadius = cornerRadius
    self.tooltipText = tooltip
    self.isDanger = isDanger
    self.isPillSegment = isPillSegment
    super.init(frame: NSRect(origin: .zero, size: size))

    wantsLayer = true
    layer?.masksToBounds = false

    bgLayer.cornerRadius = cornerRadius
    bgLayer.masksToBounds = false
    layer?.addSublayer(bgLayer)

    focusLayer.cornerRadius = cornerRadius + 1
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.backgroundColor = NSColor.clear.cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    iconView.imageScaling = .scaleProportionallyDown
    addSubview(iconView)

    setAccessibilityRole(.button)
    setAccessibilityElement(true)
    setAccessibilityLabel(tooltip)

    let tracking = NSTrackingArea(
      rect: .zero,
      options: [.mouseEnteredAndExited, .activeAlways, .inVisibleRect],
      owner: self,
      userInfo: nil
    )
    addTrackingArea(tracking)
    layoutSublayersAndIcon()
    applyVisualState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize { buttonSize }

  override var mouseDownCanMoveWindow: Bool { false }

  override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

  override func hitTest(_ point: NSPoint) -> NSView? {
    // Capture the entire hit rect directly so child `NSImageView` (`NSControl`) never swallows clicks.
    guard !isHidden, isEnabled else { return nil }
    return frame.contains(point) ? self : nil
  }

  override func layout() {
    super.layout()
    layoutSublayersAndIcon()
  }

  private func layoutSublayersAndIcon() {
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    focusLayer.frame = bounds.insetBy(dx: -2, dy: -2)
    iconView.frame = NSRect(
      x: floor((bounds.width - glyphSize) * 0.5),
      y: floor((bounds.height - glyphSize) * 0.5),
      width: glyphSize,
      height: glyphSize
    )
    CATransaction.commit()
  }

  func setGlyph(_ next: V15LibGlyph) {
    guard glyph != next else { return }
    glyph = next
    applyVisualState(animated: false)
  }

  func setTooltip(_ next: String) {
    tooltipText = next
    setAccessibilityLabel(next)
  }

  func setActive(_ active: Bool, animated: Bool = true) {
    guard isActive != active else { return }
    isActive = active
    setAccessibilityValue(active ? 1 : 0)
    applyVisualState(animated: animated)
  }

  func setExpandedState(_ expanded: Bool) {
    // Source: `paste-lumen-v15.html` L678 `v13PaneState`:
    // `aria-expanded = expanded`, `.nicon.on` active when pane is collapsed (`!expanded`).
    setAccessibilityExpanded(expanded)
    setActive(!expanded, animated: true)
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
    applyVisualState(animated: true)
    V15LibraryTooltipController.shared.hide(for: self)
  }

  override func mouseDown(with event: NSEvent) {
    guard isEnabled else { return }
    isPressed = true
    V15LibraryTooltipController.shared.hideImmediate(for: self)
    applyVisualState(animated: true)
  }

  override func mouseDragged(with event: NSEvent) {}

  override func mouseUp(with event: NSEvent) {
    let wasPressed = isPressed
    isPressed = false
    applyVisualState(animated: true)
    guard isEnabled, wasPressed else { return }
    let local = convert(event.locationInWindow, from: nil)
    if bounds.insetBy(dx: -4, dy: -4).contains(local) {
      onAction?()
    }
  }

  override func accessibilityPerformPress() -> Bool {
    guard isEnabled else { return false }
    onAction?()
    return true
  }

  private func applyVisualState(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let bgColor: NSColor
    let fgColor: NSColor

    if !isEnabled {
      bgColor = .clear
      fgColor = p.muted.withAlphaComponent(0.38)
    } else if isDanger {
      if isPressed {
        bgColor = p.dangerPressBg
        fgColor = p.danger
      } else if isHovered {
        bgColor = p.dangerHoverBg
        fgColor = p.danger
      } else {
        bgColor = .clear
        fgColor = p.secondaryText
      }
    } else if isPillSegment {
      // Source: `paste-lumen-v15.html` `.viewtools .iconbtn` / `.iconbtn.on`
      if isActive {
        bgColor = p.viewToolOnBg
        fgColor = p.viewToolOnFg
      } else if isHovered {
        bgColor = V15Color.hex("#8096bb18")
        fgColor = p.ink
      } else {
        bgColor = .clear
        fgColor = p.muted
      }
    } else {
      if isActive || isHovered {
        bgColor = p.iconHoverBg
        fgColor = p.accent
      } else {
        bgColor = .clear
        fgColor = p.secondaryText
      }
    }

    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.16)
    bgLayer.backgroundColor = bgColor.cgColor
    V15Materials.clearShadow(on: bgLayer)
    let scale: CGFloat = isPressed ? V15LibTokens.Toolbar.pressScale : 1.0
    if let l = layer {
      let cx = bounds.midX
      let cy = bounds.midY
      var t = CATransform3DIdentity
      if abs(scale - 1.0) > 0.001 {
        t = CATransform3DTranslate(t, cx, cy, 0)
        t = CATransform3DScale(t, scale, scale, 1)
        t = CATransform3DTranslate(t, -cx, -cy, 0)
      }
      l.transform = t
    }
    CATransaction.commit()

    iconView.image = V15LibraryGlyphs.image(
      glyph,
      size: glyphSize,
      color: fgColor,
      strokeWidth: 1.65,
      filled: (glyph == .pin || glyph == .sidebarToggle || glyph == .inspectorToggle) && isActive
    )
    alphaValue = isEnabled ? 1.0 : 0.65
  }
}

// MARK: - V15 In-Place Sliding Toggle Switch (§17.4 / A55)

/// Native-feeling toggle switch whose knob slides continuously in place without rebuilding the control.
final class V15LibraryToggleSwitch: NSView {
  override var isFlipped: Bool { true }
  override var acceptsFirstResponder: Bool { true }

  private let trackLayer = CALayer()
  private let knobLayer = CALayer()
  private let focusLayer = CALayer()

  private(set) var isOn = false
  private var isDark = false
  var onToggle: ((Bool) -> Void)?

  private let switchW: CGFloat = 38
  private let switchH: CGFloat = 22
  private let knobD: CGFloat = 18

  init(isOn: Bool = false, accessibilityLabel: String) {
    self.isOn = isOn
    super.init(frame: NSRect(x: 0, y: 0, width: 38, height: 22))
    wantsLayer = true
    layer?.masksToBounds = false

    focusLayer.cornerRadius = 13
    focusLayer.borderWidth = 2
    focusLayer.borderColor = V15Color.hex("#6c9eff").cgColor
    focusLayer.opacity = 0
    layer?.addSublayer(focusLayer)

    trackLayer.cornerRadius = switchH * 0.5
    layer?.addSublayer(trackLayer)

    knobLayer.cornerRadius = knobD * 0.5
    knobLayer.backgroundColor = NSColor.white.cgColor
    V15Materials.applyShadow(
      to: knobLayer,
      spec: V15ShadowSpec(offsetX: 0, offsetY: 1, blurRadius: 3, color: V15Color.hex("#0d1a3038"))
    )
    layer?.addSublayer(knobLayer)

    setAccessibilityRole(.checkBox)
    setAccessibilityElement(true)
    setAccessibilityLabel(accessibilityLabel)
    setAccessibilityValue(isOn ? 1 : 0)

    applyState(animated: false)
  }

  required init?(coder: NSCoder) { nil }

  override var intrinsicContentSize: NSSize { NSSize(width: switchW, height: switchH) }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    trackLayer.frame = CGRect(x: 0, y: 0, width: switchW, height: switchH)
    focusLayer.frame = CGRect(x: -2, y: -2, width: switchW + 4, height: switchH + 4)
    updateKnobFrame()
    CATransaction.commit()
  }

  func setOn(_ next: Bool, animated: Bool) {
    guard isOn != next else { return }
    isOn = next
    setAccessibilityValue(isOn ? 1 : 0)
    applyState(animated: animated)
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    applyState(animated: false)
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

  override func mouseUp(with event: NSEvent) {
    let local = convert(event.locationInWindow, from: nil)
    if bounds.contains(local) {
      toggle()
    }
  }

  override func keyDown(with event: NSEvent) {
    if event.keyCode == 49 || event.keyCode == 36 {
      toggle()
      return
    }
    super.keyDown(with: event)
  }

  override func accessibilityPerformPress() -> Bool {
    toggle()
    return true
  }

  private func toggle() {
    isOn.toggle()
    setAccessibilityValue(isOn ? 1 : 0)
    applyState(animated: true)
    onToggle?(isOn)
  }

  private func updateKnobFrame() {
    let x: CGFloat = isOn ? (switchW - knobD - 2) : 2
    knobLayer.frame = CGRect(x: x, y: 2, width: knobD, height: knobD)
  }

  private func applyState(animated: Bool) {
    let p = V15LibTokens.palette(isDark: isDark)
    let useAnim = animated && V15Motion.isEnabled
    CATransaction.begin()
    CATransaction.setDisableActions(!useAnim)
    CATransaction.setAnimationDuration(0.20)
    CATransaction.setAnimationTimingFunction(CAMediaTimingFunction(controlPoints: 0.2, 0.85, 0.25, 1.0))
    trackLayer.backgroundColor = isOn ? p.accent.cgColor : p.line.cgColor
    updateKnobFrame()
    CATransaction.commit()
  }
}

// MARK: - V15 Library Language-Aware Code Highlighter (§18.2 / §18.3)

enum V15LibraryCodeHighlighter {
  /// Delegates lexical highlighting to the shared 47-language `LumenSyntaxHighlighter`
  /// (strictly neutral for `"unknown"`, zero JS fallback, ligatures disabled).
  static func attributedCode(
    raw: String,
    language: String,
    fontSize: CGFloat = V15LibTokens.Inspector.codeFontSize,
    lineHeightMultiple: CGFloat = V15LibTokens.Inspector.codeLineHeightMultiple,
    maxLines: Int? = nil,
    showLineNumbers: Bool = true
  ) -> NSAttributedString {
    let normalizedSource = raw.replacingOccurrences(of: "\r\n", with: "\n")
    var lines = normalizedSource.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
    if let limit = maxLines, lines.count > limit {
      lines = Array(lines.prefix(limit))
    }
    let snippet = lines.joined(separator: "\n")

    let normLang = LumenContentIdentityRegistry.shared.normalizeLanguageID(language)
    let highlighted = LumenSyntaxHighlighter.highlight(
      snippet,
      language: normLang,
      fontSize: fontSize,
      darkCanvas: true,
      lineHeightMultiple: lineHeightMultiple
    )

    let font = NSFont.monospacedSystemFont(ofSize: fontSize, weight: .regular)
    let paragraph = NSMutableParagraphStyle()
    paragraph.lineHeightMultiple = lineHeightMultiple
    paragraph.lineBreakMode = maxLines != nil ? .byTruncatingTail : .byClipping

    if !showLineNumbers {
      let out = NSMutableAttributedString(attributedString: highlighted)
      let full = NSRange(location: 0, length: out.length)
      out.addAttribute(.paragraphStyle, value: paragraph, range: full)
      out.addAttribute(.ligature, value: 0, range: full)
      return out
    }

    let baseColor = V15Color.hex("#e2ecff")
    let numColor = V15Color.hex("#6a7d9d")
    let gutterWidth = max(2, String(lines.count).count)
    let gutterAttrs: [NSAttributedString.Key: Any] = [
      .font: font,
      .foregroundColor: numColor,
      .paragraphStyle: paragraph,
      .ligature: 0
    ]
    let newlineAttr = NSAttributedString(string: "\n", attributes: [
      .font: font,
      .foregroundColor: baseColor,
      .paragraphStyle: paragraph,
      .ligature: 0
    ])

    let result = NSMutableAttributedString()
    var cursor = 0
    for (idx, line) in lines.enumerated() {
      if idx > 0 {
        result.append(newlineAttr)
      }
      let numStr = String(format: "%\(gutterWidth)d  ", idx + 1)
      result.append(NSAttributedString(string: numStr, attributes: gutterAttrs))

      let lineLen = (line as NSString).length
      if cursor + lineLen <= highlighted.length {
        let sub = NSMutableAttributedString(attributedString: highlighted.attributedSubstring(from: NSRange(location: cursor, length: lineLen)))
        sub.addAttribute(.paragraphStyle, value: paragraph, range: NSRange(location: 0, length: sub.length))
        sub.addAttribute(.ligature, value: 0, range: NSRange(location: 0, length: sub.length))
        result.append(sub)
      } else {
        result.append(NSAttributedString(string: line, attributes: [
          .font: font,
          .foregroundColor: baseColor,
          .paragraphStyle: paragraph,
          .ligature: 0
        ]))
      }
      cursor += lineLen + 1
    }
    return result
  }
}
