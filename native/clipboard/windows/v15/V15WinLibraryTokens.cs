using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text.Json;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Media.Effects;

namespace AihLumenClipboard.V15;

// MARK: - V15 Native Library Navigation, View Mode & Sort Enums

public enum V15WinLibraryNavKind
{
    All,
    Pinned,
    Recent,
    Category,
    Settings
}

public readonly record struct V15WinLibraryNavSection(
    V15WinLibraryNavKind Kind,
    V15WinLogicalCategory Category = V15WinLogicalCategory.All)
{
    public static readonly V15WinLibraryNavSection All = new(V15WinLibraryNavKind.All);
    public static readonly V15WinLibraryNavSection Pinned = new(V15WinLibraryNavKind.Pinned);
    public static readonly V15WinLibraryNavSection Recent = new(V15WinLibraryNavKind.Recent);
    public static readonly V15WinLibraryNavSection Settings = new(V15WinLibraryNavKind.Settings);
    public static V15WinLibraryNavSection ForCategory(V15WinLogicalCategory cat) => new(V15WinLibraryNavKind.Category, cat);

    public string PageTitle => Kind switch
    {
        V15WinLibraryNavKind.All => "剪贴板历史",
        V15WinLibraryNavKind.Pinned => "已固定",
        V15WinLibraryNavKind.Recent => "最近记录",
        V15WinLibraryNavKind.Category => Category.GetLabel(),
        V15WinLibraryNavKind.Settings => "高级设置",
        _ => "剪贴板历史"
    };

    public string PageSubtitle => Kind == V15WinLibraryNavKind.Settings
        ? "让每一次呼出，都符合你的习惯。"
        : "所有灵感，触手可及。";

    public string SectionHeading => Kind switch
    {
        V15WinLibraryNavKind.All => "全部内容",
        V15WinLibraryNavKind.Pinned => "固定收藏",
        V15WinLibraryNavKind.Recent => "近期内容",
        V15WinLibraryNavKind.Category => Category.GetLabel(),
        V15WinLibraryNavKind.Settings => "高级设置",
        _ => "全部内容"
    };
}

public enum V15WinLibraryViewMode
{
    List,
    Gallery
}

public enum V15WinLibrarySortMode
{
    Newest,
    Oldest,
    TitleAsc
}

public static class V15WinLibrarySortModeExtensions
{
    public static readonly V15WinLibrarySortMode[] AllModes =
    {
        V15WinLibrarySortMode.Newest,
        V15WinLibrarySortMode.Oldest,
        V15WinLibrarySortMode.TitleAsc
    };

    public static string GetLabel(this V15WinLibrarySortMode mode) => mode switch
    {
        V15WinLibrarySortMode.Newest => "最新优先",
        V15WinLibrarySortMode.Oldest => "最早优先",
        V15WinLibrarySortMode.TitleAsc => "按标题",
        _ => "最新优先"
    };
}

// MARK: - Local Library UI Preferences (Windows Persistence under ~/.ai_home/)

public sealed class V15WinLibraryPrefsData
{
    public bool ShowSource { get; set; } = true;
    public string OrbitHotkey { get; set; } = "Alt+V";
    public List<string> ExcludedApps { get; set; } = new() { "1Password", "KeePass", "Bitwarden" };
    public double? SavedInspectorWidth { get; set; }
    public string ViewMode { get; set; } = "list";
    public string SortMode { get; set; } = "newest";
}

public static class V15WinLibraryPrefs
{
    public const string DefaultOrbitHotkey = "Alt+V";

    public static readonly string[] SupportedOrbitHotkeys =
    {
        "Alt+V",
        "Ctrl+Alt+V",
        "Ctrl+Shift+V",
        "Alt+Shift+V"
    };

    private static readonly object SyncLock = new();
    private static V15WinLibraryPrefsData? _cached;

    public static event Action? Changed;

    private static string PrefsPath => Path.Combine(LumenLocalConfigLoader.ResolveAiHomeDir(), "lumen-v15-library-prefs.json");

    private static V15WinLibraryPrefsData Current
    {
        get
        {
            lock (SyncLock)
            {
                if (_cached is not null) return _cached;
                try
                {
                    if (File.Exists(PrefsPath))
                    {
                        var json = File.ReadAllText(PrefsPath);
                        var parsed = JsonSerializer.Deserialize<V15WinLibraryPrefsData>(json);
                        if (parsed is not null)
                        {
                            parsed.ExcludedApps ??= new List<string>();
                            if (string.IsNullOrWhiteSpace(parsed.OrbitHotkey)) parsed.OrbitHotkey = DefaultOrbitHotkey;
                            _cached = parsed;
                            return _cached;
                        }
                    }
                }
                catch { }
                _cached = new V15WinLibraryPrefsData();
                return _cached;
            }
        }
    }

    private static void Save(bool raiseChanged)
    {
        lock (SyncLock)
        {
            try
            {
                var path = PrefsPath;
                var dir = Path.GetDirectoryName(path);
                if (!string.IsNullOrEmpty(dir)) Directory.CreateDirectory(dir);
                var json = JsonSerializer.Serialize(Current, new JsonSerializerOptions { WriteIndented = true });
                File.WriteAllText(path, json);
            }
            catch { }
        }
        if (raiseChanged) Changed?.Invoke();
    }

    public static bool ShowSource
    {
        get => Current.ShowSource;
        set
        {
            if (Current.ShowSource == value) return;
            Current.ShowSource = value;
            Save(raiseChanged: true);
        }
    }

    public static string OrbitHotkey
    {
        get => string.IsNullOrWhiteSpace(Current.OrbitHotkey) ? DefaultOrbitHotkey : Current.OrbitHotkey.Trim();
        set
        {
            var cleaned = string.IsNullOrWhiteSpace(value) ? DefaultOrbitHotkey : value.Trim();
            if (string.Equals(Current.OrbitHotkey, cleaned, StringComparison.Ordinal)) return;
            Current.OrbitHotkey = cleaned;
            Save(raiseChanged: true);
        }
    }

    public static IReadOnlyList<string> ExcludedApps => Current.ExcludedApps;

    public static void SetExcludedApps(IEnumerable<string> apps)
    {
        var list = apps
            .Select(a => (a ?? string.Empty).Trim())
            .Where(a => !string.IsNullOrEmpty(a))
            .Distinct(StringComparer.OrdinalIgnoreCase)
            .ToList();
        Current.ExcludedApps = list;
        Save(raiseChanged: true);
    }

    public static double? SavedInspectorWidth
    {
        get => Current.SavedInspectorWidth is > 0 ? Current.SavedInspectorWidth : null;
        set
        {
            Current.SavedInspectorWidth = value is > 0 ? Math.Round(value.Value) : null;
            Save(raiseChanged: false);
        }
    }

    public static V15WinLibraryViewMode ViewMode
    {
        get => string.Equals(Current.ViewMode, "gallery", StringComparison.OrdinalIgnoreCase)
            ? V15WinLibraryViewMode.Gallery
            : V15WinLibraryViewMode.List;
        set
        {
            Current.ViewMode = value == V15WinLibraryViewMode.Gallery ? "gallery" : "list";
            Save(raiseChanged: false);
        }
    }

    public static V15WinLibrarySortMode SortMode
    {
        get => Current.SortMode?.ToLowerInvariant() switch
        {
            "oldest" => V15WinLibrarySortMode.Oldest,
            "title" => V15WinLibrarySortMode.TitleAsc,
            _ => V15WinLibrarySortMode.Newest
        };
        set
        {
            Current.SortMode = value switch
            {
                V15WinLibrarySortMode.Oldest => "oldest",
                V15WinLibrarySortMode.TitleAsc => "title",
                _ => "newest"
            };
            Save(raiseChanged: false);
        }
    }
}

// MARK: - Exact Windows Library Visual Tokens (body[data-platform=win] + V15 Exact Tokens)

public sealed record V15WinLibPalette(
    bool IsDark,
    Color Bg,
    Color Panel,
    Color Surface,
    Color Ink,
    Color Muted,
    Color SecondaryText,
    Color Line,
    Color Accent,
    Color Danger,
    Color DangerHoverBg,
    Color DangerPressBg,
    Color IconHoverBg,
    Color SidebarGradStart,
    Color SidebarGradEnd,
    double SidebarGradDegrees,
    double SidebarGradEndLocation,
    Color NavText,
    Color NavSelectedBg,
    Color NavSelectedText,
    Color? NavSelectedTopHighlight,
    Color NavHoverBg,
    Color NavGroupLabel,
    Color NavCountText,
    Color RowSelectedGradStart,
    Color RowSelectedGradEnd,
    Color RowSelectedBorder,
    Color RowHoverBg,
    Color GalleryCardGradStart,
    Color GalleryCardGradEnd,
    Color GalleryCardBorder,
    Color GalleryCardSelectedBorder,
    Color PreviewWellBg,
    Color CodeWellBg,
    Color CodeText,
    Color CodeLineNumber,
    Color SearchBg,
    Color SearchBorder,
    Color SearchIconColor,
    Color SearchKbdBg,
    Color SearchKbdFg,
    Color ViewToolOnBg,
    Color ViewToolOnFg);

public static class V15WinLibTokens
{
    /// <summary>
    /// Windows light palette: generic `:is(#app,.bridge-app-copy)` (`#f9fafc` / `#f1f3f7` / `#546de1`)
    /// + `body[data-platform=win]` font &amp; geometry overrides (`paste-lumen-v15.html` line 29 &amp; 130).
    /// </summary>
    public static readonly V15WinLibPalette Light = new(
        IsDark: false,
        Bg: V15WinColor.Hex("#f9fafc"),
        Panel: V15WinColor.Hex("#f1f3f7"),
        Surface: V15WinColor.Hex("#ffffff"),
        Ink: V15WinColor.Hex("#202634"),
        Muted: V15WinColor.Hex("#7a8190"),
        SecondaryText: V15WinColor.Hex("#586b83"),
        Line: V15WinColor.Hex("#e2e6ee"),
        Accent: V15WinColor.Hex("#546de1"),
        Danger: V15WinColor.Hex("#b34759"),
        DangerHoverBg: V15WinColor.Hex("#b94c6014"),
        DangerPressBg: V15WinColor.Hex("#b94c6026"),
        IconHoverBg: V15WinColor.Hex("#8192bf20"),
        SidebarGradStart: V15WinColor.Hex("#e8ecf5"),
        SidebarGradEnd: V15WinColor.Hex("#f1f3f7"),
        SidebarGradDegrees: 155.0,
        SidebarGradEndLocation: 0.65,
        NavText: V15WinColor.Hex("#65738a"),
        NavSelectedBg: V15WinColor.Hex("#dfe7fa"),
        NavSelectedText: V15WinColor.Hex("#3f65c5"),
        NavSelectedTopHighlight: V15WinColor.Hex("#ffffff99"),
        NavHoverBg: V15WinColor.Hex("#dce5f280"),
        NavGroupLabel: V15WinColor.Hex("#8a98ad"),
        NavCountText: V15WinColor.Hex("#93a0b5"),
        RowSelectedGradStart: V15WinColor.Hex("#8295e529"),
        RowSelectedGradEnd: V15WinColor.Hex("#8194e119"),
        RowSelectedBorder: V15WinColor.Hex("#8194e145"),
        RowHoverBg: V15WinColor.Hex("#8095bc12"),
        GalleryCardGradStart: V15WinColor.Hex("#ffffff"),
        GalleryCardGradEnd: V15WinColor.Hex("#f2f5fb"),
        GalleryCardBorder: V15WinColor.Hex("#e2e6ee"),
        GalleryCardSelectedBorder: V15WinColor.Hex("#8194e1"),
        PreviewWellBg: V15WinColor.Hex("#f1f3f7"),
        CodeWellBg: V15WinColor.Hex("#1b2537"),
        CodeText: V15WinColor.Hex("#e2ecff"),
        CodeLineNumber: V15WinColor.Hex("#6a7d9d"),
        SearchBg: V15WinColor.Hex("#f1f3f7"),
        SearchBorder: V15WinColor.Hex("#e2e6ee"),
        SearchIconColor: V15WinColor.Hex("#7a8190"),
        SearchKbdBg: V15WinColor.Hex("#e4e9f2"),
        SearchKbdFg: V15WinColor.Hex("#7a8190"),
        ViewToolOnBg: V15WinColor.Hex("#dfe7fa"),
        ViewToolOnFg: V15WinColor.Hex("#5276ce"));

    public static readonly V15WinLibPalette Dark = new(
        IsDark: true,
        Bg: V15WinColor.Hex("#171b25"),
        Panel: V15WinColor.Hex("#202531"),
        Surface: V15WinColor.Hex("#1c293c"),
        Ink: V15WinColor.Hex("#e9edf7"),
        Muted: V15WinColor.Hex("#8d98aa"),
        SecondaryText: V15WinColor.Hex("#a5b7cd"),
        Line: V15WinColor.Hex("#303746"),
        Accent: V15WinColor.Hex("#a0b0ff"),
        Danger: V15WinColor.Hex("#f0a0ab"),
        DangerHoverBg: V15WinColor.Hex("#f0a0ab1f"),
        DangerPressBg: V15WinColor.Hex("#f0a0ab33"),
        IconHoverBg: V15WinColor.Hex("#8192bf24"),
        SidebarGradStart: V15WinColor.Hex("#18263a"),
        SidebarGradEnd: V15WinColor.Hex("#121b2a"),
        SidebarGradDegrees: 145.0,
        SidebarGradEndLocation: 1.00,
        NavText: V15WinColor.Hex("#9cacc5"),
        NavSelectedBg: V15WinColor.Hex("#263e64"),
        NavSelectedText: V15WinColor.Hex("#c0d2ff"),
        NavSelectedTopHighlight: null,
        NavHoverBg: V15WinColor.Hex("#8192bf13"),
        NavGroupLabel: V15WinColor.Hex("#8a98ad"),
        NavCountText: V15WinColor.Hex("#8d98aa"),
        RowSelectedGradStart: V15WinColor.Hex("#8295e52e"),
        RowSelectedGradEnd: V15WinColor.Hex("#8194e118"),
        RowSelectedBorder: V15WinColor.Hex("#8194e145"),
        RowHoverBg: V15WinColor.Hex("#8095bc18"),
        GalleryCardGradStart: V15WinColor.Hex("#232b3c"),
        GalleryCardGradEnd: V15WinColor.Hex("#1c2331"),
        GalleryCardBorder: V15WinColor.Hex("#303746"),
        GalleryCardSelectedBorder: V15WinColor.Hex("#a0b0ff"),
        PreviewWellBg: V15WinColor.Hex("#202531"),
        CodeWellBg: V15WinColor.Hex("#121927"),
        CodeText: V15WinColor.Hex("#e2ecff"),
        CodeLineNumber: V15WinColor.Hex("#6a7d9d"),
        SearchBg: V15WinColor.Hex("#202531"),
        SearchBorder: V15WinColor.Hex("#303746"),
        SearchIconColor: V15WinColor.Hex("#8d98aa"),
        SearchKbdBg: V15WinColor.Hex("#2b3a51"),
        SearchKbdFg: V15WinColor.Hex("#a2b3cf"),
        ViewToolOnBg: V15WinColor.Hex("#2b4166"),
        ViewToolOnFg: V15WinColor.Hex("#b2c7ff"));

    public static V15WinLibPalette Palette(bool isDark) => isDark ? Dark : Light;

    public static class Layout
    {
        // Windows platform overrides (`body[data-platform=win]`, paste-lumen-v15.html line 130)
        public const double WindowCornerRadius = 9.0;
        public const double TitleRowHeight = 42.0;

        // 3-pane geometry (`lumen-v15-exact-tokens.md`)
        public const double SidebarWidth = 192.0;
        public const double InspectorMinWidth = 330.0;
        public const double InspectorMaxWidth = 620.0;
        public const double InspectorDefaultRatio = 0.48;
        public const double SplitterWidth = 5.0;
        public const double ContentMinWidth = 320.0;

        public const double DefaultWindowWidth = 1160.0;
        public const double DefaultWindowHeight = 760.0;
        public const double MinWindowWidth = 780.0;
        public const double MinWindowHeight = 520.0;

        // Continuous pane collapse (`README-Lumen-V15.md` §17.3)
        public const double PaneCollapseDurationMs = 380.0;
        public static readonly V15WinCubicBezier PaneCollapseCurve = new(0.28, 0.58, 0.26, 1.00);
        public const double PaneCollapseShiftX = 12.0;

        public static double ClampedInspectorWidth(double? preferred, double availableBodyWidth)
        {
            var maxByBody = Math.Max(InspectorMinWidth, availableBodyWidth - ContentMinWidth - SplitterWidth);
            var ceiling = Math.Min(InspectorMaxWidth, maxByBody);
            var raw = preferred ?? Math.Round(availableBodyWidth * InspectorDefaultRatio);
            return Math.Clamp(raw, InspectorMinWidth, Math.Max(InspectorMinWidth, ceiling));
        }
    }

    public static class Sidebar
    {
        // Compact vertical rhythm guarantees Brand + 3 library items + all 9 content categories
        // + bottom-pinned 高级设置 fit completely at 760 DIP height while preserving 39 DIP nav rows.
        public const double PaddingTop = 12.0;
        public const double PaddingRight = 10.0;
        public const double PaddingBottom = 10.0;
        public const double PaddingLeft = 10.0;

        public const double NavGap = 1.0;
        public const double NavGroupBottomSpacing = 10.0;
        public const double ButtonHeight = 39.0;
        public const double ButtonGap = 10.0;
        public const double ButtonPaddingH = 10.0;
        public const double ButtonCornerRadius = 9.0;
        public const double ButtonFontSize = 12.0;
        public const double ButtonIconSize = 17.0;
        public const double CountFontSize = 11.0;

        public const double GroupLabelFontSize = 10.0;
        public const double GroupLabelPaddingH = 10.0;
        public const double GroupLabelPaddingBottom = 4.0;

        // Brand area (`.brand` + `.mark`: 29px mark + Lumen, tagline hidden)
        public const double BrandMarkSize = 29.0;
        public const double BrandMarkCornerRadius = 13.0;
        public const double BrandMarkGlyphSize = 19.0;
        public const double BrandMarkGradDegrees = 145.0;
        public static readonly (double Offset, Color Color)[] BrandMarkGradStops =
        {
            (0.00, V15WinColor.Hex("#bce9ff")),
            (0.55, V15WinColor.Hex("#8199fa")),
            (1.00, V15WinColor.Hex("#b9a0fd"))
        };
        public static readonly V15WinShadowSpec BrandMarkShadow = new(0, 4, 16, V15WinColor.Hex("#84b5ff50"));
        public const double BrandGap = 11.0;
        public const double BrandPaddingH = 6.0;
        public const double BrandPaddingBottom = 10.0;
        public const double BrandTitleFontSize = 15.0;
    }

    public static class Toolbar
    {
        // `.native-search` exact token (`lumen-v15-exact-tokens.md` line 222)
        public const double SearchHeight = 32.0;
        public const double SearchMinWidth = 140.0;
        public const double SearchMaxWidth = 285.0;
        public const double SearchViewportRatio = 0.19;
        public const double SearchCornerRadius = 8.0;
        public const double SearchPaddingH = 8.0;
        public const double SearchGap = 7.0;
        public static readonly Color SearchFocusBorder = V15WinColor.Hex("#8ea1ec");
        public static readonly Color SearchFocusRing = V15WinColor.Hex("#8095ee50");

        // Primary button (`#5279df` -> hover `#3e65cf`)
        public static readonly Color PrimaryBg = V15WinColor.Hex("#5279df");
        public static readonly Color PrimaryHoverBg = V15WinColor.Hex("#3e65cf");
        public const double PrimaryCornerRadius = 8.0;
        public const double PrimaryHeight = 32.0;
        public const double PrimaryFontSize = 12.0;

        // Section head & view tools
        public const double SectionHeadHeight = 32.0;
        public const double SectionHeadMarginBottom = 12.0;
        public const double SectionH2FontSize = 14.0;
        public const double SectionCountFontSize = 11.0;
        public const double ViewToolButtonSize = 30.0;
        public const double ViewToolButtonRadius = 9.0;
        public const double IconButtonSize = 32.0;
        public const double IconButtonRadius = 9.0;
        public const double IconGlyphSize = 17.0;

        public static double SearchWidthForWindow(double windowWidthDip)
            => Math.Clamp(Math.Round(windowWidthDip * SearchViewportRatio), SearchMinWidth, SearchMaxWidth);
    }

    public static class History
    {
        // `.native-row` exact token (`lumen-v15-exact-tokens.md` line 210)
        public const double RowHeight = 52.0;
        public const double RowGap = 7.0;
        public const double RowPaddingV = 6.0;
        public const double RowPaddingH = 9.0;
        public const double RowCornerRadius = 8.0;
        public const double RowBorderWidth = 1.0;
        public const double RowSelectedGradientDegrees = 105.0;

        public const double RowThumbSize = 28.0;
        public const double RowThumbIconSize = 26.0;
        public const double RowThumbCornerRadius = 6.0;
        public const double RowTitleFontSize = 13.0;
        public const double RowSubtitleFontSize = 11.0;
        public const double RowTimeFontSize = 11.0;
        public const double RowSourceIconSize = 16.0;
        public const double RowSourceFontSize = 11.0;
        public const double RowNarrowSourceCollapseWidth = 340.0;
        public const double GroupHeaderHeight = 28.0;
        public const double GroupHeaderFontSize = 11.0;

        // Gallery view
        public const double GalleryPaddingH = 15.0;
        public const double GalleryPaddingBottom = 16.0;
        public const double GalleryMinCardWidth = 155.0;
        public const double GalleryCardHeight = 170.0;
        public const double GalleryGap = 11.0;
        public const double GalleryCornerRadius = 10.0;
    }

    public static class Inspector
    {
        public const double ToolbarHeight = 48.0;
        public const double ToolbarPaddingH = 17.0;
        public const double ToolbarGap = 5.0;
        public const double ToolbarButtonSize = 32.0;
        public const double ToolbarGlyphSize = 18.0;
        public const double ToolbarButtonRadius = 9.0;
        public const double ToolbarTypeGlyphSize = 19.0;
        public const double ToolbarTypeFontSize = 12.5;

        public const double CopyMinWidth = 88.0;
        public const double CopyMaxWidth = 112.0;
        public const double CopyHeight = 34.0;
        public const double CopyCornerRadius = 9.0;
        public const double CopyGlyphSize = 16.0;
        public const double CopyFontSize = 12.0;
        public const double CopyGap = 7.0;
        public const double CopyPaddingH = 13.0;
        public static readonly Color CopyGradStart = V15WinColor.Hex("#687bd2");
        public static readonly Color CopyGradEnd = V15WinColor.Hex("#5265ba");
        public static readonly Color CopyHoverGradStart = V15WinColor.Hex("#7588db");
        public static readonly Color CopyHoverGradEnd = V15WinColor.Hex("#5c70c5");
        public static readonly Color CopySuccessBg = V15WinColor.Hex("#2f8f63");
        public static readonly Color CopyErrorBg = V15WinColor.Hex("#b34759");
        public const double CopyFeedbackResetDelayMs = 1100.0;

        public const double HeroCornerRadius = 13.0;
        public const double HeroMinHeight = 210.0;
        public const double TitleFontSize = 20.0;
        public const double MetaFontSize = 12.0;
        public const double MetaLabelFontSize = 11.0;
        public const double BottomBarHeight = 56.0;
    }

    public static class Settings
    {
        public const double MaxColumnWidth = 720.0;
        public const double GroupCornerRadius = 10.0;
        public const double RowMinHeight = 60.0;
        public const double ToggleWidth = 39.0;
        public const double ToggleHeight = 23.0;
        public const double ToggleKnobSize = 17.0;
        public static readonly Color ToggleOffBg = V15WinColor.Hex("#bac6d7");
        public static readonly Color ToggleOffDarkBg = V15WinColor.Hex("#39465c");
        public static readonly Color ToggleOnBg = V15WinColor.Hex("#6387e7");
    }
}

// MARK: - Reusable Pure Vector Icon Button (.nicon / .iconbtn)

public sealed class V15WinLibraryIconButton : Border
{
    private readonly Image _icon = new();
    private readonly ScaleTransform _pressScale = new(1.0, 1.0);

    private V15WinActionGlyph _glyph;
    private readonly double _glyphSize;
    private readonly bool _isDanger;
    private bool _isActive;
    private bool _isDark;
    private bool _isHovered;
    private bool _isPressed;
    private bool _isEnabledState = true;

    public event Action? Clicked;

    public V15WinLibraryIconButton(
        V15WinActionGlyph glyph,
        string tooltip,
        double size = V15WinLibTokens.Toolbar.IconButtonSize,
        double glyphSize = V15WinLibTokens.Toolbar.IconGlyphSize,
        double cornerRadius = V15WinLibTokens.Toolbar.IconButtonRadius,
        bool isDanger = false)
    {
        _glyph = glyph;
        _glyphSize = glyphSize;
        _isDanger = isDanger;

        Width = size;
        Height = size;
        CornerRadius = new CornerRadius(cornerRadius);
        Background = Brushes.Transparent;
        Cursor = Cursors.Hand;
        Focusable = true;
        FocusVisualStyle = null;
        ToolTip = tooltip;
        AutomationProperties.SetName(this, tooltip);

        RenderTransformOrigin = new Point(0.5, 0.5);
        RenderTransform = _pressScale;

        _icon.Width = glyphSize;
        _icon.Height = glyphSize;
        _icon.HorizontalAlignment = HorizontalAlignment.Center;
        _icon.VerticalAlignment = VerticalAlignment.Center;
        _icon.IsHitTestVisible = false;
        Child = _icon;

        MouseEnter += (_, _) =>
        {
            if (!_isEnabledState) return;
            _isHovered = true;
            UpdateVisual();
        };
        MouseLeave += (_, _) =>
        {
            _isHovered = false;
            _isPressed = false;
            UpdateVisual();
        };
        MouseLeftButtonDown += (_, e) =>
        {
            if (!_isEnabledState) return;
            _isPressed = true;
            CaptureMouse();
            UpdateVisual();
            e.Handled = true;
        };
        MouseLeftButtonUp += (_, e) =>
        {
            if (!_isPressed) return;
            _isPressed = false;
            ReleaseMouseCapture();
            var pt = e.GetPosition(this);
            var inside = pt.X >= 0 && pt.X <= ActualWidth && pt.Y >= 0 && pt.Y <= ActualHeight;
            UpdateVisual();
            if (_isEnabledState && inside)
            {
                Clicked?.Invoke();
            }
            e.Handled = true;
        };
        KeyDown += (_, e) =>
        {
            if (_isEnabledState && (e.Key == Key.Enter || e.Key == Key.Space))
            {
                Clicked?.Invoke();
                e.Handled = true;
            }
        };

        UpdateVisual();
    }

    public void SetGlyph(V15WinActionGlyph glyph, string? tooltip = null)
    {
        _glyph = glyph;
        if (tooltip is not null)
        {
            ToolTip = tooltip;
            AutomationProperties.SetName(this, tooltip);
        }
        UpdateVisual();
    }

    public void SetActive(bool active)
    {
        if (_isActive == active) return;
        _isActive = active;
        UpdateVisual();
    }

    public void SetEnabledState(bool enabled)
    {
        _isEnabledState = enabled;
        IsHitTestVisible = enabled;
        Focusable = enabled;
        Cursor = enabled ? Cursors.Hand : Cursors.Arrow;
        Opacity = enabled ? 1.0 : 0.42;
        if (!enabled)
        {
            _isHovered = false;
            _isPressed = false;
        }
        UpdateVisual();
    }

    public void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        UpdateVisual();
    }

    private void UpdateVisual()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        Color fg;
        Brush bg;

        if (_isDanger)
        {
            if (_isPressed)
            {
                fg = p.Danger;
                bg = V15WinColor.Brush(p.DangerPressBg);
            }
            else if (_isHovered)
            {
                fg = p.Danger;
                bg = V15WinColor.Brush(p.DangerHoverBg);
            }
            else
            {
                fg = p.SecondaryText;
                bg = Brushes.Transparent;
            }
        }
        else if (_isActive)
        {
            fg = p.ViewToolOnFg;
            bg = V15WinColor.Brush(p.ViewToolOnBg);
        }
        else if (_isHovered)
        {
            fg = p.Accent;
            bg = V15WinColor.Brush(p.IconHoverBg);
        }
        else
        {
            fg = p.SecondaryText;
            bg = Brushes.Transparent;
        }

        Background = bg;
        _icon.Source = V15WinGlyphs.ActionImage(_glyph, fg, 1.65);

        var targetScale = _isPressed ? 0.91 : 1.0;
        if (V15WinMotion.IsEnabled)
        {
            var dur = TimeSpan.FromMilliseconds(160);
            _pressScale.BeginAnimation(ScaleTransform.ScaleXProperty, new DoubleAnimation(targetScale, dur), HandoffBehavior.SnapshotAndReplace);
            _pressScale.BeginAnimation(ScaleTransform.ScaleYProperty, new DoubleAnimation(targetScale, dur), HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _pressScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
            _pressScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
            _pressScale.ScaleX = targetScale;
            _pressScale.ScaleY = targetScale;
        }
    }
}

// MARK: - In-Place Sliding V15 Toggle Switch (.toggle, 39×23, never recreated on click)

public sealed class V15WinLibraryToggleSwitch : Border
{
    private readonly Border _knob = new();
    private readonly TranslateTransform _knobTranslate = new();
    private bool _isOn;
    private bool _isDark;

    public event Action<bool>? Toggled;
    public bool IsOn => _isOn;

    public V15WinLibraryToggleSwitch(bool initialOn, string accessibleName)
    {
        _isOn = initialOn;

        Width = V15WinLibTokens.Settings.ToggleWidth;
        Height = V15WinLibTokens.Settings.ToggleHeight;
        CornerRadius = new CornerRadius(V15WinLibTokens.Settings.ToggleHeight * 0.5);
        Padding = new Thickness(3);
        Cursor = Cursors.Hand;
        Focusable = true;
        FocusVisualStyle = null;
        AutomationProperties.SetName(this, accessibleName);

        _knob.Width = V15WinLibTokens.Settings.ToggleKnobSize;
        _knob.Height = V15WinLibTokens.Settings.ToggleKnobSize;
        _knob.CornerRadius = new CornerRadius(V15WinLibTokens.Settings.ToggleKnobSize * 0.5);
        _knob.Background = Brushes.White;
        _knob.HorizontalAlignment = HorizontalAlignment.Left;
        _knob.VerticalAlignment = VerticalAlignment.Center;
        _knob.RenderTransform = _knobTranslate;
        _knob.Effect = new DropShadowEffect
        {
            Color = Color.FromArgb(48, 0, 0, 0),
            ShadowDepth = 1,
            Direction = 270,
            BlurRadius = 4,
            Opacity = 1.0
        };
        Child = _knob;

        MouseLeftButtonUp += (_, e) =>
        {
            SetChecked(!_isOn, animated: true, notify: true);
            e.Handled = true;
        };
        KeyDown += (_, e) =>
        {
            if (e.Key == Key.Space || e.Key == Key.Enter)
            {
                SetChecked(!_isOn, animated: true, notify: true);
                e.Handled = true;
            }
        };

        ApplyVisual(animated: false);
    }

    public void SetChecked(bool isOn, bool animated, bool notify = false)
    {
        if (_isOn == isOn)
        {
            ApplyVisual(animated: false);
            return;
        }
        _isOn = isOn;
        ApplyVisual(animated);
        if (notify) Toggled?.Invoke(_isOn);
    }

    public void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        ApplyVisual(animated: false);
    }

    private void ApplyVisual(bool animated)
    {
        var bgColor = _isOn
            ? V15WinLibTokens.Settings.ToggleOnBg
            : (_isDark ? V15WinLibTokens.Settings.ToggleOffDarkBg : V15WinLibTokens.Settings.ToggleOffBg);
        Background = V15WinColor.Brush(bgColor);

        var targetX = _isOn ? 16.0 : 0.0;
        if (animated && V15WinMotion.IsEnabled)
        {
            _knobTranslate.BeginAnimation(
                TranslateTransform.XProperty,
                new DoubleAnimation(targetX, TimeSpan.FromMilliseconds(220))
                {
                    EasingFunction = new V15WinCubicBezier(0.20, 0.80, 0.20, 1.00).CreateEase()
                },
                HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _knobTranslate.BeginAnimation(TranslateTransform.XProperty, null);
            _knobTranslate.X = targetX;
        }
    }
}

// MARK: - V15 Sidebar Brand Header (.brand + 29px .mark + Lumen, tagline hidden)

public sealed class V15WinLibraryBrandView : Grid
{
    private readonly Border _markBorder = new();
    private readonly Image _markGlyph = new();
    private readonly TextBlock _title = new();

    public V15WinLibraryBrandView()
    {
        Margin = new Thickness(
            V15WinLibTokens.Sidebar.BrandPaddingH,
            0,
            V15WinLibTokens.Sidebar.BrandPaddingH,
            V15WinLibTokens.Sidebar.BrandPaddingBottom);
        Height = V15WinLibTokens.Sidebar.BrandMarkSize;

        ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.Sidebar.BrandMarkSize) });
        ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.Sidebar.BrandGap) });
        ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        _markBorder.Width = V15WinLibTokens.Sidebar.BrandMarkSize;
        _markBorder.Height = V15WinLibTokens.Sidebar.BrandMarkSize;
        _markBorder.CornerRadius = new CornerRadius(V15WinLibTokens.Sidebar.BrandMarkCornerRadius);
        _markBorder.Background = V15WinColor.CreateLinearGradient(
            V15WinLibTokens.Sidebar.BrandMarkGradDegrees,
            V15WinLibTokens.Sidebar.BrandMarkGradStops);
        _markBorder.Effect = V15WinLibTokens.Sidebar.BrandMarkShadow.CreateEffect();

        _markGlyph.Width = V15WinLibTokens.Sidebar.BrandMarkGlyphSize;
        _markGlyph.Height = V15WinLibTokens.Sidebar.BrandMarkGlyphSize;
        _markGlyph.HorizontalAlignment = HorizontalAlignment.Center;
        _markGlyph.VerticalAlignment = VerticalAlignment.Center;
        _markGlyph.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Logo, Colors.White, 1.85);
        _markBorder.Child = _markGlyph;
        Grid.SetColumn(_markBorder, 0);
        Children.Add(_markBorder);

        // Tagline `<small>` is strictly hidden in V15 CSS (`display: none`).
        _title.Text = "Lumen";
        _title.FontFamily = V15WinTokens.Typography.DisplayFont;
        _title.FontSize = V15WinLibTokens.Sidebar.BrandTitleFontSize;
        _title.FontWeight = FontWeights.SemiBold;
        _title.VerticalAlignment = VerticalAlignment.Center;
        _title.TextTrimming = TextTrimming.CharacterEllipsis;
        Grid.SetColumn(_title, 2);
        Children.Add(_title);

        ApplyTheme(V15WinMotion.IsDarkTheme);
    }

    public void ApplyTheme(bool isDark)
    {
        var p = V15WinLibTokens.Palette(isDark);
        _title.Foreground = V15WinColor.Brush(p.Ink);
    }
}
