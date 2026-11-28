using System;
using System.Collections.Concurrent;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Media.Effects;
using System.Windows.Media.Imaging;
using Microsoft.Win32;

namespace AihLumenClipboard.V15;

// MARK: - V15 Motion & Windows Accessibility Capabilities (§8, §18.4, §19.1, §19.2, A16)

/// <summary>
/// Standalone V15 Windows motion, transparency, and theme capability resolver.
/// Respects Windows system Reduce Motion (SystemParameters.ClientAreaAnimation) and
/// Reduce Transparency / High Contrast with highest priority over in-app toggles.
/// </summary>
public static class V15WinMotion
{
    public static bool IsSystemReduceMotionActive
    {
        get
        {
            try
            {
                return !SystemParameters.ClientAreaAnimation;
            }
            catch
            {
                return false;
            }
        }
    }

    public static bool IsEnabled =>
        LumenClipboardStore.Shared.Preferences.Motion && !IsSystemReduceMotionActive;

    public static bool IsReduceMotionActive => !IsEnabled;

    public static bool IsReduceTransparencyActive
    {
        get
        {
            try
            {
                if (SystemParameters.HighContrast) return true;
                using var key = Registry.CurrentUser.OpenSubKey(
                    @"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize", writable: false);
                var val = key?.GetValue("EnableTransparency");
                if (val is int intVal) return intVal == 0;
            }
            catch
            {
                // Non-fatal on restricted profiles.
            }
            return false;
        }
    }

    public static bool ParticlesEnabled =>
        LumenClipboardStore.Shared.Preferences.Particles && IsEnabled;

    public static bool GlowEnabled =>
        LumenClipboardStore.Shared.Preferences.Glow;

    public static bool IsDarkTheme =>
        LumenClipboardStore.Shared.Preferences.Theme == LumenThemeMode.Dark;
}

// MARK: - Exact CSS Color Parser, sRGB Math & CSS Gradient Geometry

/// <summary>
/// Exact CSS sRGB color parser supporting #RGB, #RGBA, #RRGGBB, and #RRGGBBAA
/// verbatim from docs/architecture/lumen-v15-exact-tokens.md and paste-lumen-v15.html.
/// Note: CSS 8-digit hex is #RRGGBBAA (alpha LAST), whereas WPF Color.FromArgb takes (A, R, G, B).
/// </summary>
public static class V15WinColor
{
    private static readonly ConcurrentDictionary<Color, SolidColorBrush> BrushCache = new();

    public static Color Hex(string raw)
    {
        if (TryParseHex(raw, out var color)) return color;
        return Colors.Black;
    }

    public static bool TryParseHex(string? raw, out Color color)
    {
        color = default;
        if (string.IsNullOrWhiteSpace(raw)) return false;
        var s = raw.Trim();
        if (s.StartsWith('#')) s = s[1..];
        string expanded;
        switch (s.Length)
        {
            case 3:
                expanded = $"{s[0]}{s[0]}{s[1]}{s[1]}{s[2]}{s[2]}ff";
                break;
            case 4:
                expanded = $"{s[0]}{s[0]}{s[1]}{s[1]}{s[2]}{s[2]}{s[3]}{s[3]}";
                break;
            case 6:
                expanded = s + "ff";
                break;
            case 8:
                expanded = s;
                break;
            default:
                return false;
        }
        foreach (var ch in expanded)
        {
            if (!Uri.IsHexDigit(ch)) return false;
        }
        if (!uint.TryParse(expanded, NumberStyles.HexNumber, CultureInfo.InvariantCulture, out var val))
        {
            return false;
        }
        var r = (byte)((val >> 24) & 0xFF);
        var g = (byte)((val >> 16) & 0xFF);
        var b = (byte)((val >> 8) & 0xFF);
        var a = (byte)(val & 0xFF);
        color = Color.FromArgb(a, r, g, b);
        return true;
    }

    public static bool TryParseAnyColor(string? raw, out Color color)
    {
        color = default;
        if (string.IsNullOrWhiteSpace(raw)) return false;
        var trimmed = raw.Trim();
        if (trimmed.StartsWith('#') && TryParseHex(trimmed, out color)) return true;

        var lower = trimmed.ToLowerInvariant();
        if ((lower.StartsWith("rgb(", StringComparison.Ordinal) || lower.StartsWith("rgba(", StringComparison.Ordinal))
            && lower.EndsWith(')'))
        {
            return TryParseRgbFunction(lower, out color);
        }
        if ((lower.StartsWith("hsl(", StringComparison.Ordinal) || lower.StartsWith("hsla(", StringComparison.Ordinal))
            && lower.EndsWith(')'))
        {
            return TryParseHslFunction(lower, out color);
        }
        return false;
    }

    private static bool TryParseRgbFunction(string lower, out Color color)
    {
        color = default;
        var open = lower.IndexOf('(');
        if (open < 0 || !lower.EndsWith(')')) return false;
        var inner = lower[(open + 1)..^1];
        var parts = inner.Split(new[] { ',', '/' }, StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);
        if (parts.Length is not (3 or 4)) return false;
        if (!double.TryParse(parts[0], NumberStyles.Float, CultureInfo.InvariantCulture, out var r) || r is < 0 or > 255) return false;
        if (!double.TryParse(parts[1], NumberStyles.Float, CultureInfo.InvariantCulture, out var g) || g is < 0 or > 255) return false;
        if (!double.TryParse(parts[2], NumberStyles.Float, CultureInfo.InvariantCulture, out var b) || b is < 0 or > 255) return false;
        var alpha = 1.0;
        if (parts.Length == 4)
        {
            if (!double.TryParse(parts[3], NumberStyles.Float, CultureInfo.InvariantCulture, out alpha) || alpha is < 0 or > 1) return false;
        }
        color = Color.FromArgb(
            (byte)Math.Round(alpha * 255.0),
            (byte)Math.Round(r),
            (byte)Math.Round(g),
            (byte)Math.Round(b));
        return true;
    }

    private static bool TryParseHslFunction(string lower, out Color color)
    {
        color = default;
        var open = lower.IndexOf('(');
        if (open < 0 || !lower.EndsWith(')')) return false;
        var inner = lower[(open + 1)..^1];
        var parts = inner.Split(new[] { ',', '/' }, StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);
        if (parts.Length is not (3 or 4)) return false;
        if (!parts[1].EndsWith('%') || !parts[2].EndsWith('%')) return false;
        var hRaw = parts[0].Replace("deg", string.Empty, StringComparison.Ordinal);
        if (!double.TryParse(hRaw, NumberStyles.Float, CultureInfo.InvariantCulture, out var h)) return false;
        if (!double.TryParse(parts[1][..^1], NumberStyles.Float, CultureInfo.InvariantCulture, out var sPct) || sPct is < 0 or > 100) return false;
        if (!double.TryParse(parts[2][..^1], NumberStyles.Float, CultureInfo.InvariantCulture, out var lPct) || lPct is < 0 or > 100) return false;
        var alpha = 1.0;
        if (parts.Length == 4)
        {
            if (!double.TryParse(parts[3], NumberStyles.Float, CultureInfo.InvariantCulture, out alpha) || alpha is < 0 or > 1) return false;
        }
        var hue = (((h % 360.0) + 360.0) % 360.0) / 360.0;
        var s = sPct / 100.0;
        var l = lPct / 100.0;
        var q = l < 0.5 ? l * (1.0 + s) : l + s - l * s;
        var p = 2.0 * l - q;
        static double HueToRgb(double pVal, double qVal, double tRaw)
        {
            var t = tRaw;
            if (t < 0) t += 1;
            if (t > 1) t -= 1;
            if (t < 1.0 / 6.0) return pVal + (qVal - pVal) * 6.0 * t;
            if (t < 0.5) return qVal;
            if (t < 2.0 / 3.0) return pVal + (qVal - pVal) * (2.0 / 3.0 - t) * 6.0;
            return pVal;
        }
        var rr = s == 0 ? l : HueToRgb(p, q, hue + 1.0 / 3.0);
        var gg = s == 0 ? l : HueToRgb(p, q, hue);
        var bb = s == 0 ? l : HueToRgb(p, q, hue - 1.0 / 3.0);
        color = Color.FromArgb(
            (byte)Math.Round(alpha * 255.0),
            (byte)Math.Round(Math.Clamp(rr, 0, 1) * 255.0),
            (byte)Math.Round(Math.Clamp(gg, 0, 1) * 255.0),
            (byte)Math.Round(Math.Clamp(bb, 0, 1) * 255.0));
        return true;
    }

    public static Color Mix(Color a, Color b, double ratio)
    {
        var t = Math.Clamp(ratio, 0.0, 1.0);
        return Color.FromArgb(
            (byte)Math.Round(a.A * (1.0 - t) + b.A * t),
            (byte)Math.Round(a.R * (1.0 - t) + b.R * t),
            (byte)Math.Round(a.G * (1.0 - t) + b.G * t),
            (byte)Math.Round(a.B * (1.0 - t) + b.B * t));
    }

    public static Color WithAlpha(Color color, double alpha01)
    {
        var a = (byte)Math.Round(Math.Clamp(alpha01, 0.0, 1.0) * 255.0);
        return Color.FromArgb(a, color.R, color.G, color.B);
    }

    public static Color WithAlphaMultiplier(Color color, double mult)
    {
        var a = (byte)Math.Round(Math.Clamp((color.A / 255.0) * mult, 0.0, 1.0) * 255.0);
        return Color.FromArgb(a, color.R, color.G, color.B);
    }

    public static double RelativeLuminance(Color color)
    {
        static double Linear(byte ch)
        {
            var c = ch / 255.0;
            return c <= 0.03928 ? c / 12.92 : Math.Pow((c + 0.055) / 1.055, 2.4);
        }
        return 0.2126 * Linear(color.R) + 0.7152 * Linear(color.G) + 0.0722 * Linear(color.B);
    }

    public static SolidColorBrush Brush(Color color)
    {
        return BrushCache.GetOrAdd(color, static c =>
        {
            var b = new SolidColorBrush(c);
            b.Freeze();
            return b;
        });
    }

    public static SolidColorBrush Brush(string hex) => Brush(Hex(hex));

    /// <summary>
    /// Converts a CSS linear-gradient(&lt;deg&gt;deg, ...) angle into exact WPF top-down unit-square
    /// (StartPoint, EndPoint) coordinates.
    /// CSS 0deg points north (up), 90deg east (right), 155deg toward lower-right.
    /// In WPF top-down coordinates (+Y downward), direction vector is (sin(rad), -cos(rad)).
    /// </summary>
    public static (Point Start, Point End) CssGradientPoints(double cssDegrees)
    {
        var rad = cssDegrees * Math.PI / 180.0;
        var dx = Math.Sin(rad);
        var dy = -Math.Cos(rad);
        return (new Point(0.5 - dx * 0.5, 0.5 - dy * 0.5), new Point(0.5 + dx * 0.5, 0.5 + dy * 0.5));
    }

    public static LinearGradientBrush CreateLinearGradient(double cssDegrees, Color start, Color end)
    {
        var (p0, p1) = CssGradientPoints(cssDegrees);
        var brush = new LinearGradientBrush(start, end, p0, p1);
        brush.Freeze();
        return brush;
    }

    public static LinearGradientBrush CreateLinearGradient(double cssDegrees, params (double Offset, Color Color)[] stops)
    {
        var (p0, p1) = CssGradientPoints(cssDegrees);
        var collection = new GradientStopCollection(stops.Length);
        foreach (var (offset, c) in stops)
        {
            collection.Add(new GradientStop(c, offset));
        }
        var brush = new LinearGradientBrush(collection, p0, p1);
        brush.Freeze();
        return brush;
    }
}

// MARK: - Exact CSS Cubic-Bezier Evaluator & WPF EasingFunctionBase

public readonly record struct V15WinCubicBezier(double X1, double Y1, double X2, double Y2)
{
    public double Evaluate(double x)
    {
        if (x <= 0.0) return 0.0;
        if (x >= 1.0) return 1.0;

        var t = x;
        for (var i = 0; i < 8; i++)
        {
            var cx = SampleX(t) - x;
            var dx = SampleDerivativeX(t);
            if (Math.Abs(cx) < 1e-6 || Math.Abs(dx) < 1e-6) break;
            t = Math.Clamp(t - cx / dx, 0.0, 1.0);
        }
        if (Math.Abs(SampleX(t) - x) > 1e-4)
        {
            double lo = 0.0, hi = 1.0;
            t = x;
            for (var i = 0; i < 14; i++)
            {
                var mid = SampleX(t);
                if (Math.Abs(mid - x) < 1e-6) break;
                if (x > mid) lo = t;
                else hi = t;
                t = 0.5 * (lo + hi);
            }
        }
        return SampleY(t);
    }

    private double SampleX(double t)
    {
        var u = 1.0 - t;
        return 3.0 * u * u * t * X1 + 3.0 * u * t * t * X2 + t * t * t;
    }

    private double SampleY(double t)
    {
        var u = 1.0 - t;
        return 3.0 * u * u * t * Y1 + 3.0 * u * t * t * Y2 + t * t * t;
    }

    private double SampleDerivativeX(double t)
    {
        var u = 1.0 - t;
        return 3.0 * u * u * X1 + 6.0 * u * t * (X2 - X1) + 3.0 * t * t * (1.0 - X2);
    }

    public V15WinCubicBezierEase CreateEase() => new(this);
}

/// <summary>
/// Custom WPF EasingFunctionBase supporting exact CSS cubic-bezier(x1, y1, x2, y2),
/// including spring-like overshoot curves (e.g. lift cubic-bezier(.2, .9, .25, 1.2)).
/// Always uses EaseIn mode so EaseInCore receives normalized time [0..1] directly.
/// </summary>
public sealed class V15WinCubicBezierEase : EasingFunctionBase
{
    private readonly V15WinCubicBezier _bezier;

    public V15WinCubicBezierEase(V15WinCubicBezier bezier)
    {
        _bezier = bezier;
        EasingMode = EasingMode.EaseIn;
    }

    protected override Freezable CreateInstanceCore() => new V15WinCubicBezierEase(_bezier);

    protected override double EaseInCore(double normalizedTime) => _bezier.Evaluate(normalizedTime);
}

// MARK: - V15 Shadow Spec & WPF DropShadowEffect Adapter

public readonly record struct V15WinShadowSpec(double OffsetX, double OffsetY, double BlurRadius, Color Color)
{
    public DropShadowEffect CreateEffect()
    {
        var depth = Math.Sqrt(OffsetX * OffsetX + OffsetY * OffsetY);
        // WPF DropShadowEffect Direction: 0 = right (+X), 90 = up (-Y), 270 = down (+Y).
        var direction = depth > 0.001
            ? (Math.Atan2(-OffsetY, OffsetX) * 180.0 / Math.PI + 360.0) % 360.0
            : 270.0;
        var effect = new DropShadowEffect
        {
            Color = Color.FromRgb(Color.R, Color.G, Color.B),
            Opacity = Color.A / 255.0,
            ShadowDepth = depth,
            Direction = direction,
            BlurRadius = BlurRadius,
            RenderingBias = RenderingBias.Performance
        };
        effect.Freeze();
        return effect;
    }
}

// MARK: - Exact Extracted V15 Visual Tokens (Windows Platform Baseline)

/// <summary>
/// Verbatim visual tokens extracted from:
/// - docs/architecture/lumen-v15-exact-tokens.md
/// - docs/design/v15/paste-lumen-v15.html (including body[data-platform=win] overrides)
/// - docs/design/v15/README-Lumen-V15.md (§19 > §18 > §17 > §16)
///
/// All dimensions are in WPF DIP (1 DIP == 1 CSS px at 100% / 96 DPI scale).
/// </summary>
public static class V15WinTokens
{
    // MARK: Windows Typography (`body[data-platform=win]`, paste-lumen-v15.html line 130)

    public static class Typography
    {
        public static readonly FontFamily UiFont = new("Segoe UI Variable Text, Segoe UI Variable, Segoe UI, Microsoft YaHei UI, Microsoft YaHei");
        public static readonly FontFamily DisplayFont = new("Segoe UI Variable Display, Segoe UI Variable, Segoe UI, Microsoft YaHei UI, Microsoft YaHei");
        public static readonly FontFamily MonoFont = new("Consolas, Cascadia Mono, Courier New");
    }

    // MARK: Windows App Management Window Platform Overrides (`body[data-platform=win]`, line 130 + line 29)

    public static class WinApp
    {
        public const double WindowCornerRadius = 9.0;       // body[data-platform=win] #app border-radius: 9px
        public const double TitleRowHeight = 42.0;          // body[data-platform=win] grid-template-rows: 42px minmax(0,1fr)
        public const double TitlePaddingLeft = 14.0;        // body[data-platform=win] .native-title padding: 0 0 0 14px
        public const double TitleGap = 10.0;                // body[data-platform=win] .native-title gap: 10px
        public const double WindowButtonWidth = 46.0;       // body[data-platform=win] .window-actions .nicon width: 46px
        public const double WindowButtonIconSize = 13.0;
        public const double TitleMarkSize = 20.0;
        public const double TitleMarkRadius = 5.0;
        public static readonly Color CloseHoverBackground = V15WinColor.Hex("#c42b1c");

        // Generic :is(#app,.bridge-app-copy) tokens inherited by Windows (line 29)
        public const double SidebarWidth = 192.0;
        public const double DetailMinWidth = 330.0;
        public const double DetailMaxWidth = 620.0;
        public const double DetailWidthRatio = 0.48;
        public const double SplitterWidth = 5.0;
        public const double PaneCollapseDurationMs = 380.0;
        public static readonly V15WinCubicBezier PaneCollapseCurve = new(0.28, 0.58, 0.26, 1.00);

        public static readonly Color LightBg = V15WinColor.Hex("#f9fafc");
        public static readonly Color LightPanel = V15WinColor.Hex("#f1f3f7");
        public static readonly Color LightInk = V15WinColor.Hex("#202634");
        public static readonly Color LightMuted = V15WinColor.Hex("#7a8190");
        public static readonly Color LightLine = V15WinColor.Hex("#e2e6ee");
        public static readonly Color LightAccent = V15WinColor.Hex("#546de1");

        public static readonly Color DarkBg = V15WinColor.Hex("#171b25");
        public static readonly Color DarkPanel = V15WinColor.Hex("#202531");
        public static readonly Color DarkInk = V15WinColor.Hex("#e9edf7");
        public static readonly Color DarkMuted = V15WinColor.Hex("#8d98aa");
        public static readonly Color DarkLine = V15WinColor.Hex("#303746");
        public static readonly Color DarkAccent = V15WinColor.Hex("#a0b0ff");
    }

    // MARK: Orbit Shell (.orbit / .shared-orbit)

    public static class Shell
    {
        public const double MinHeight = 218.0;
        public const double MaxHeight = 302.0;
        public const double ViewportHeightRatio = 0.31;

        // `.orbit` light: linear-gradient(180deg, #e6f4ff39, #b3d0ed55 42%, #9bb3db68)
        public static readonly Color LightGradientTop = V15WinColor.Hex("#e6f4ff39");
        public static readonly Color LightGradientMid = V15WinColor.Hex("#b3d0ed55");
        public const double LightGradientMidLocation = 0.42;
        public static readonly Color LightGradientBottom = V15WinColor.Hex("#9bb3db68");

        // `.dark .orbit`: linear-gradient(180deg, #152a4770, #101d36a8)
        public static readonly Color DarkGradientTop = V15WinColor.Hex("#152a4770");
        public static readonly Color DarkGradientBottom = V15WinColor.Hex("#101d36a8");

        // Reduce Transparency static fallback (§19.2)
        public static readonly Color LightReduceTransparencyFill = V15WinColor.Hex("#dbe7f7f2");
        public static readonly Color DarkReduceTransparencyFill = V15WinColor.Hex("#132036f5");

        // Top inset hairline & `.orbit:after` 2px specular rim
        public static readonly Color LightTopInsetLine = V15WinColor.Hex("#f6fcff");
        public static readonly Color DarkTopInsetLine = V15WinColor.Hex("#c2deff75");
        public const double TopSpecularHeight = 2.0;
        public static readonly (double Offset, Color Color)[] TopSpecularStops =
        {
            (0.00, V15WinColor.Hex("#e9faff12")),
            (0.20, V15WinColor.Hex("#d8efff70")),
            (0.70, V15WinColor.Hex("#e6edff90")),
            (1.00, V15WinColor.Hex("#ffffff00"))
        };
        public static readonly Color TopSpecularPointerPeak = V15WinColor.Hex("#ffffff");
        public static readonly Color TopSpecularPointerMid = V15WinColor.Hex("#d4f2ff");
        public static readonly Color TopSpecularPointerOuter = V15WinColor.Hex("#afd6ff70");
        public static readonly Color TopSpecularGlowColor = V15WinColor.Hex("#c7e8ff60");

        // `.orbit:before` pointer radial glow, secondary violet glow, oblique sheen
        public static readonly Color LightPointerGlow = V15WinColor.Hex("#e8f5ff9e");
        public static readonly Color LightSecondaryGlow = V15WinColor.Hex("#c5b8ff44");
        public const double LightObliqueSheenDegrees = 100.0;
        public static readonly Color LightObliqueSheenPeak = V15WinColor.Hex("#d8f5ff22");
        public const double LightObliqueSheenPeakLocation = 0.43;
        public static readonly Color DarkPointerGlow = V15WinColor.Hex("#8ab8ff55");
        public static readonly Color DarkSecondaryGlow = V15WinColor.Hex("#9378e42b");

        // `.orbit` enter/exit transitions
        public const double EnterDurationMs = 520.0;
        public static readonly V15WinCubicBezier EnterCurve = new(0.19, 1.0, 0.25, 1.0);
        public const double ExitDurationMs = 320.0;
        public static readonly V15WinCubicBezier ExitCurve = new(0.40, 0.0, 0.50, 1.0);

        // `.shared-orbit.open .rail-item` arrival stagger
        public const double CardArrivalDurationMs = 480.0;
        public static readonly V15WinCubicBezier CardArrivalCurve = new(0.18, 0.86, 0.26, 1.0);
        public const double CardArrivalStaggerMs = 15.0;
        public const int CardArrivalMaxStaggerIndex = 12;
        public const double CardArrivalOffsetY = 20.0;

        // `.orbit-empty`
        public static readonly Color EmptyTextColor = V15WinColor.Hex("#f1f5ff");
        public static readonly Color EmptyTextShadowColor = V15WinColor.Hex("#23344f");

        public static double HeightForScreenHeight(double screenHeightDip)
            => Math.Clamp(Math.Round(screenHeightDip * ViewportHeightRatio), MinHeight, MaxHeight);
    }

    // MARK: Orbit Rail (.shared-orbit .rail)

    public static class Rail
    {
        public const double LeftShiftForDots = 38.0;
        public const double PaddingLeft = 12.0;
        public const double PaddingRight = 25.0;
        public const double PaddingTop = 22.0;
        public const double PaddingBottom = 15.0;
        public const double Gap = 13.0;

        public const double DragPanThreshold = 7.0;
        public const double PreserveViewportScrollThreshold = 8.0;

        public const double CategoryExitDurationMs = 210.0;
        public static readonly V15WinCubicBezier CategoryExitCurve = new(0.35, 0.0, 0.30, 1.0);
        public const double CategoryExitOffsetY = 24.0;
        public const double CategoryEnterDurationMs = 370.0;
        public static readonly V15WinCubicBezier CategoryEnterCurve = new(0.18, 0.85, 0.25, 1.0);
        public const double CategoryEnterOffsetY = 22.0;
    }

    // MARK: Orbit Card (.clip + .rail .clip.v10card + .shared-orbit .rail-item .clip.v10card)

    public static class Card
    {
        public const double MinWidth = 166.0;
        public const double MaxWidth = 220.0;
        public const double WidthRailRatio = 0.143;

        public const double MinHeight = 148.0;
        public const double MaxHeight = 242.0;

        public const double CornerRadius = 16.0;
        public const double BorderWidth = 1.0;

        public static readonly Color LightBorderColor = V15WinColor.Hex("#ffffff95");
        public static readonly Color DarkBorderColor = V15WinColor.Hex("#9fb8df4a");
        public static readonly Color LightSelectedBorderColor = V15WinColor.Hex("#f8fcff");
        public static readonly Color DarkSelectedBorderColor = V15WinColor.Hex("#d4eaff");

        // Light: linear-gradient(155deg, #fbfdfff5, #e2eaf6ed)
        public const double LightGradientDegrees = 155.0;
        public static readonly Color LightGradientStart = V15WinColor.Hex("#fbfdfff5");
        public static readonly Color LightGradientEnd = V15WinColor.Hex("#e2eaf6ed");

        // Dark: linear-gradient(145deg, #344660ef, #202e44f2)
        public const double DarkGradientDegrees = 145.0;
        public static readonly Color DarkGradientStart = V15WinColor.Hex("#344660ef");
        public static readonly Color DarkGradientEnd = V15WinColor.Hex("#202e44f2");

        // Shadows (`lumen-v15-exact-tokens.md`)
        public static readonly V15WinShadowSpec LightShadow = new(0, 6, 18, V15WinColor.Hex("#142a4220"));
        public static readonly V15WinShadowSpec DarkShadow = new(0, 6, 18, V15WinColor.Hex("#050a1844"));
        public static readonly V15WinShadowSpec LightSelectedShadow = new(0, 12, 27, V15WinColor.Hex("#173b5840"));
        public static readonly V15WinShadowSpec LightSelectedGlow = new(0, 0, 19, V15WinColor.Hex("#c9edff8c"));
        public static readonly V15WinShadowSpec DarkSelectedShadow = new(0, 12, 25, V15WinColor.Hex("#00000055"));
        public static readonly V15WinShadowSpec DarkSelectedGlow = new(0, 0, 17, V15WinColor.Hex("#94caff70"));

        // Selected inner ring, top inset specular, and 122deg lightPass
        public static readonly Color LightSelectedInnerRing = V15WinColor.Hex("#ffffff");
        public static readonly Color DarkSelectedInnerRing = V15WinColor.Hex("#bcd9ff");
        public static readonly Color LightSelectedInnerHighlight = V15WinColor.Hex("#ffffff99");
        public static readonly Color DarkSelectedInnerHighlight = V15WinColor.Hex("#c7e0ff4a");
        public const double SelectedInnerHighlightHeight = 8.0;
        public const double SelectedLightPassDegrees = 122.0;
        public const double SelectedLightPassDurationMs = 850.0;
        public static readonly Color SelectedLightPassPeakColor = V15WinColor.Hex("#ffffff33");
        public const double SelectedLightPassSteadyOpacity = 0.38;

        // Pointer specular sheen (`.clip:before`)
        public static readonly Color LightSpecularSheen = V15WinColor.Hex("#ffffff99");
        public static readonly Color DarkSpecularSheen = V15WinColor.Hex("#b3d3ff55");
        public const double SpecularSheenActiveOpacity = 0.65;

        // Text inks
        public static readonly Color LightInk = V15WinColor.Hex("#20324b");
        public static readonly Color DarkInk = V15WinColor.Hex("#eaf1ff");
        public static readonly Color LightSecondaryInk = V15WinColor.Hex("#4c5c75");
        public static readonly Color DarkSecondaryInk = V15WinColor.Hex("#c1d0e5");

        // Unified Lift (`--v15-lift`, §19.1)
        public const double LiftDefault = 0.0;
        public const double LiftNear = -2.0;
        public const double LiftHover = -5.0;
        public const double LiftSelected = -7.0;
        public const double LiftDurationMs = 320.0;
        public static readonly V15WinCubicBezier LiftCurve = new(0.20, 0.90, 0.25, 1.20);

        // Paste confirmation lift
        public const double PasteLiftOffsetY = -22.0;
        public const double PasteLiftScale = 0.96;
        public const double PasteLiftOpacity = 0.30;
        public const double PasteFeedbackDurationMs = 250.0;

        public static double WidthForRailWidth(double railWidthDip)
            => Math.Clamp(Math.Round(railWidthDip * WidthRailRatio), MinWidth, MaxWidth);

        public static double HeightForPanelHeight(double panelHeightDip)
            => Math.Clamp(panelHeightDip - Rail.PaddingTop - Rail.PaddingBottom, MinHeight, MaxHeight);
    }

    // MARK: Card Header (.clip-head / .v10kind / .time)

    public static class Header
    {
        public const double Height = 34.0;
        public const double PaddingLeft = 12.0;
        public const double PaddingRightDefault = 12.0;
        public const double PaddingRightHover = 43.0; // yields 9 DIP to 28 DIP close hit, 12 DIP to 22 DIP surface

        public const double Gap = 7.0;
        public const double GlyphSize = 18.0;
        public const double KindFontSize = 11.0; // §18.3 & HTML line 180 `.clip .v10kind`
        public const double TimeFontSize = 10.5; // `lumen-v15-exact-tokens.md` & §18.3 tabular-nums

        public static readonly Color LightColor = V15WinColor.Hex("#61728a");
        public static readonly Color DarkColor = V15WinColor.Hex("#a9bbd4");

        // Time yield transition: 210ms cubic-bezier(.22,.8,.22,1), enter delay 0ms, leave delay 100ms
        public const double YieldDurationMs = 210.0;
        public const double YieldLeaveDelayMs = 100.0;
        public static readonly V15WinCubicBezier YieldCurve = new(0.22, 0.80, 0.22, 1.00);
    }

    // MARK: Close Affordance (.clip-remove + ::before + .ico, §19.1)

    public static class Close
    {
        public const double HitSize = 28.0;
        public const double TopOffset = 4.0;
        public const double RightOffset = 7.0;

        public const double SurfaceInset = 3.0;
        public const double SurfaceSize = 22.0;
        public const double SurfaceGradientDegrees = 145.0;

        public const double GlyphSize = 13.0;
        public const double GlyphGridStrokeWidth = 1.9;

        // Light surface
        public static readonly Color LightSurfaceStart = V15WinColor.Hex("#f9fbffff");
        public static readonly Color LightSurfaceEnd = V15WinColor.Hex("#e4ebf6f0");
        public const double InnerBorderWidth = 0.6;
        public static readonly Color LightInnerBorderColor = V15WinColor.Hex("#ffffffef");
        public static readonly V15WinShadowSpec LightSurfaceShadow = new(0, 1, 4, V15WinColor.Hex("#243b5c22"));

        public static readonly Color LightGlyphColor = V15WinColor.Hex("#53647b");
        public static readonly Color LightHoverGlyphColor = V15WinColor.Hex("#a63e55");
        public static readonly Color LightHoverSurfaceFill = V15WinColor.Hex("#fff1f3");
        public static readonly Color LightHoverBorderColor = V15WinColor.Hex("#ffffff");
        public static readonly V15WinShadowSpec LightHoverShadow = new(0, 2, 7, V15WinColor.Hex("#b9698130"));

        // Dark surface
        public static readonly Color DarkSurfaceStart = V15WinColor.Hex("#53637b");
        public static readonly Color DarkSurfaceEnd = V15WinColor.Hex("#394960");
        public static readonly Color DarkInnerBorderColor = V15WinColor.Hex("#c1d4ef55");
        public static readonly V15WinShadowSpec DarkSurfaceShadow = new(0, 1, 5, V15WinColor.Hex("#080f252e"));

        public static readonly Color DarkGlyphColor = V15WinColor.Hex("#d9e5f6");
        public static readonly Color DarkHoverGlyphColor = V15WinColor.Hex("#ffe0e6");
        public static readonly Color DarkHoverSurfaceFill = V15WinColor.Hex("#644454");

        // Scales, rotation & timings
        public const double HiddenScale = 0.80;
        public const double RevealedScale = 1.00;
        public const double HoverScale = 1.08;
        public const double PressScale = 0.88;
        public const double HoverGlyphRotationDegrees = 90.0;
        public const double HoverGlyphScale = 0.95;

        public const double OpacityDurationMs = 100.0;
        public const double RevealOpacityDelayMs = 145.0;
        public const double ScaleDurationMs = 240.0;
        public const double RevealScaleDelayMs = 85.0;
        public static readonly V15WinCubicBezier ScaleCurve = new(0.20, 0.80, 0.20, 1.00);
        public const double GlyphHoverDurationMs = 280.0;
        public static readonly V15WinCubicBezier GlyphHoverCurve = new(0.20, 0.80, 0.20, 1.00);

        public const double FocusRingWidth = 2.0;
        public const double FocusRingOffset = 1.0;
        public static readonly Color FocusRingColor = V15WinColor.Hex("#6c9eff");
    }

    // MARK: Card Body & Footer (.clip-main / .clip-foot / .key)

    public static class Body
    {
        public const double PaddingTop = 6.0;
        public const double PaddingHorizontal = 12.0;
        public const double PaddingBottom = 3.0;
        public const double Gap = 5.0;

        public const double TitleFontSize = 12.5;
        public const double TitleLineHeight = 16.875; // 12.5 * 1.35
        public const double TextFontSize = 13.0;
        public const double TextLineHeight = 20.28;   // 13 * 1.56
        public const int TextMaxLines = 6;

        public const double CodeFontSize = 10.5;
        public const double CodeLineHeight = 15.75;   // 10.5 * 1.5
        public static readonly Color CodeBackground = V15WinColor.Hex("#24344c");
        public const double CodeCornerRadius = 9.0;
        public const double CodePadding = 9.0;
        public static readonly Color CodeTextColor = V15WinColor.Hex("#d3e8fa");
        public const int CodeMaxLines = 9;

        public static readonly Color CodeKeyword = V15WinColor.Hex("#c5a4ff");
        public static readonly Color CodeKeywordGo = V15WinColor.Hex("#6bdad6");
        public static readonly Color CodeKeywordPy = V15WinColor.Hex("#f1ba8d");
        public static readonly Color CodeString = V15WinColor.Hex("#a8d7a2");
        public static readonly Color CodeFunction = V15WinColor.Hex("#9acbff");
        public static readonly Color CodeComment = V15WinColor.Hex("#8797ac");
        public static readonly Color CodeNumber = V15WinColor.Hex("#edb58a");
        public static readonly Color CodeVariablePhp = V15WinColor.Hex("#ffbb9f");

        public const double VisualCornerRadius = 9.0;
        public const double VisualTileGlyphSize = 42.0;
        public static readonly Color PaperWellLightBackground = V15WinColor.Hex("#c3d0e444");
        public static readonly Color PaperWellDarkBackground = V15WinColor.Hex("#ffffff14");
        public const double SwatchFontSize = 14.0;
        public const double SwatchBadgeFontSize = 9.0;
        public const double LinkMarkFontSize = 22.0;
        public const double LinkDomainFontSize = 10.0;
        public const double LinkDescFontSize = 11.5;
        public const double VideoPlayBadgeSize = 32.0;
        public static readonly Color VideoPlayBadgeBackground = V15WinColor.Hex("#1b2d4b88");
    }

    public static class Footer
    {
        public const double MinHeight = 31.0;
        public const double PaddingTop = 8.0;
        public const double PaddingHorizontal = 12.0;
        public const double PaddingBottom = 10.0;
        public const double Gap = 6.0;

        public const double SourceIconSize = 16.0;
        public const double SourceIconCornerRadius = 5.0;
        public static readonly Color SourceFallbackBackground = V15WinColor.Hex("#8296b4");
        public const double SourceNameFontSize = 11.0; // §18.3 & HTML line 116/180
        public static readonly Color SourceLightColor = V15WinColor.Hex("#78869d");
        public static readonly Color SourceDarkColor = V15WinColor.Hex("#a9bbd4");

        public const double PinGlyphSize = 12.0;
        public static readonly Color PinColor = V15WinColor.Hex("#6589d7");

        public const double KeyMinWidth = 19.0;
        public const double KeyHeight = 19.0;
        public const double KeyCornerRadius = 5.0;
        public const double KeyFontSize = 10.0;
        public static readonly Color KeyLightBackground = V15WinColor.Hex("#5a739c13");
        public static readonly Color KeyLightTextColor = V15WinColor.Hex("#657693");
        public static readonly Color KeyDarkBackground = V15WinColor.Hex("#aac4ff15");
        public static readonly Color KeyDarkTextColor = V15WinColor.Hex("#b1c5e5");
        public static readonly Color KeySelectedBackground = V15WinColor.Hex("#7596da");
        public static readonly Color KeySelectedTextColor = V15WinColor.Hex("#ffffff");
        public static readonly V15WinShadowSpec KeySelectedGlow = new(0, 0, 10, V15WinColor.Hex("#80aaff80"));
    }

    // MARK: Optical Dots 3.0 (.type-dock / .type-dot / .type-bubble)

    public static class Dots
    {
        public const double ColumnWidth = 38.0;
        public const double StepHeight = 26.0;
        public const int VisibleCount = 5;
        public const double WindowHeight = StepHeight * VisibleCount; // 130 DIP

        public const double DotDiameter = 5.0;
        public static readonly Color LightDotColor = V15WinColor.Hex("#e7f3ff");
        public static readonly Color LightActiveDotColor = V15WinColor.Hex("#f5faff");
        public static readonly Color DarkDotColor = V15WinColor.Hex("#d6eaff");
        public static readonly Color DarkActiveDotColor = V15WinColor.Hex("#ffffff");

        public const double IdleScale = 0.78;
        public const double IdleEdgeScale = 0.70;
        public const double IdleOpacity = 0.24;
        public const double IdleEmptyOpacity = 0.13;
        public const double IdleActiveScale = 1.12;
        public const double IdleActiveOpacity = 0.43;
        public static readonly V15WinShadowSpec IdleActiveGlow = new(0, 0, 5, V15WinColor.Hex("#e1f4ff50"));

        public const double AwakeScale = 1.00;
        public const double AwakeOpacity = 0.65;
        public const double AwakeEmptyOpacity = 0.26;
        public const double AwakeActiveScale = 1.80;
        public const double AwakeActiveOpacity = 1.00;
        public static readonly V15WinShadowSpec AwakeActiveGlow = new(0, 0, 9, V15WinColor.Hex("#c8eaff"));
        public const double HoverScale = 1.65;
        public const double HoverActiveScale = 1.85;
        public const double PressScale = 0.85;

        public const double TrackSlideDurationMs = 460.0;
        public static readonly V15WinCubicBezier TrackSlideCurve = new(0.18, 0.86, 0.22, 1.00);
        public const double ScaleDurationMs = 320.0;
        public static readonly V15WinCubicBezier ScaleCurve = new(0.20, 0.75, 0.20, 1.00);
        public const double OpacityDurationMs = 260.0;
        public const double SleepDelayMs = 900.0;
        public const double HoverStaggerDurationMs = 280.0;
        public const double HoverStaggerPerStepMs = 40.0;
        public const double HoverStaggerReversePenaltyMs = 20.0;
        public const double SwitchPulseDurationMs = 360.0;
        public const double SwitchPulsePerStepMs = 45.0;
        public const double WheelAccumulatorThreshold = 42.0;
        public const double WheelResetIntervalMs = 180.0;

        // Hover bubble (`.type-bubble`)
        public static readonly Color BubbleLightBackground = V15WinColor.Hex("#f5f9ffed");
        public static readonly Color BubbleLightTextColor = V15WinColor.Hex("#415a7d");
        public static readonly Color BubbleDarkBackground = V15WinColor.Hex("#263b58ef");
        public static readonly Color BubbleDarkTextColor = V15WinColor.Hex("#e8f3ff");
        public static readonly Color BubbleDarkBorderColor = V15WinColor.Hex("#b2cced66");
        public const double BubbleCornerRadius = 7.0;
        public const double BubblePaddingVertical = 6.0;
        public const double BubblePaddingHorizontal = 9.0;
        public const double BubbleFontSize = 11.0;
        public static readonly V15WinShadowSpec BubbleShadow = new(0, 6, 18, V15WinColor.Hex("#1d36552c"));
        public const double BubbleOpacityDurationMs = 250.0;
        public const double BubbleTransformDurationMs = 400.0;
        public static readonly V15WinCubicBezier BubbleTransformCurve = new(0.18, 0.86, 0.22, 1.00);
    }

    // MARK: Soft Dissolution & Capture Particles (§18.4)

    public static class Particles
    {
        public const double DissolveFrontDurationMs = 480.0;
        public const double DissolveFrontStartDelayMs = 15.0;
        public const double DissolveParticleLifeMinMs = 320.0;
        public const double DissolveParticleLifeRangeMs = 180.0; // 320..500ms
        public const double DissolveParticleStartBaseMs = 20.0;
        public const double DissolveParticlePhaseSpanMs = 365.0;
        public const double DissolvePeakAlpha = 0.58;
        public const double DissolveHoldDurationMs = 920.0;
        public const double DissolveNoParticlesHoldDurationMs = 180.0;
        public const double DissolveReflowDurationMs = 420.0;
        public static readonly V15WinCubicBezier DissolveReflowCurve = new(0.28, 0.58, 0.26, 1.00);
        public const double DissolveMaskAngleDegrees = 68.0;

        public const double CaptureDurationMs = 900.0;
        public const double CapturePeakAlpha = 0.58;
        public const double CaptureMaskAngleDegrees = 138.0;
        public const double CaptureReflowDurationMs = 460.0;
        public static readonly V15WinCubicBezier CaptureReflowCurve = new(0.16, 1.00, 0.25, 1.00);

        public static readonly Color[] FallbackPaletteCode =
        {
            V15WinColor.Hex("#a5c8f5"), V15WinColor.Hex("#b6a1eb"), V15WinColor.Hex("#91d6cb"), V15WinColor.Hex("#f4f9ff")
        };
        public static readonly Color[] FallbackPaletteImage =
        {
            V15WinColor.Hex("#88addb"), V15WinColor.Hex("#c5c8f2"), V15WinColor.Hex("#f4e1f6"), V15WinColor.Hex("#e7f8ff")
        };
        public static readonly Color[] FallbackPaletteLink =
        {
            V15WinColor.Hex("#b0dce5"), V15WinColor.Hex("#9bb9e9"), V15WinColor.Hex("#f0f8ff")
        };
        public static readonly Color[] FallbackPaletteDefault =
        {
            V15WinColor.Hex("#a9c8eb"), V15WinColor.Hex("#c6d7f5"), V15WinColor.Hex("#edf7ff"), V15WinColor.Hex("#f8fdff")
        };
    }

    // MARK: Floating Toast Banner (.toast)

    public static class Toast
    {
        public static readonly Color Background = V15WinColor.Hex("#20324de8");
        public static readonly Color BorderColor = V15WinColor.Hex("#ffffff38");
        public static readonly Color TextColor = V15WinColor.Hex("#ffffff");
        public static readonly Color ActionColor = V15WinColor.Hex("#b9d9ff");
        public const double CornerRadius = 13.0;
        public const double PaddingVertical = 11.0;
        public const double PaddingHorizontal = 17.0;
        public const double FontSize = 12.0;
        public const double Gap = 9.0;
        public const double AutoDismissDelayMs = 3200.0;
        public static readonly V15WinShadowSpec Shadow = new(0, 8, 28, V15WinColor.Hex("#10213a4d"));
    }
}

// MARK: - Windows Source Application Attribution Resolver (§5.1, §5.2, S01, A10)

/// <summary>
/// Resolves source application display names and real Windows shell icons without ever
/// substituting a device UUID for an unknown source application.
/// </summary>
public static class V15WinSourceAttribution
{
    public const string UnknownLabel = "来源未知";

    private static readonly ConcurrentDictionary<string, BitmapSource?> IconCache = new(StringComparer.OrdinalIgnoreCase);

    public static string GetDisplayName(LumenClipboardItem item)
    {
        var raw = (item.SourceApp ?? string.Empty).Trim();
        if (string.IsNullOrEmpty(raw) || string.Equals(raw, UnknownLabel, StringComparison.Ordinal))
        {
            return UnknownLabel;
        }
        if (raw.EndsWith(".exe", StringComparison.OrdinalIgnoreCase) && raw.Length > 4)
        {
            var baseName = Path.GetFileNameWithoutExtension(raw);
            if (!string.IsNullOrWhiteSpace(baseName)) return baseName;
        }
        return raw;
    }

    public static BitmapSource? GetSystemIcon(LumenClipboardItem item)
    {
        var raw = (item.SourceApp ?? string.Empty).Trim();
        if (string.IsNullOrEmpty(raw) || string.Equals(raw, UnknownLabel, StringComparison.Ordinal))
        {
            return null;
        }
        return IconCache.GetOrAdd(raw, ResolveAppIcon);
    }

    private static BitmapSource? ResolveAppIcon(string sourceApp)
    {
        try
        {
            if (File.Exists(sourceApp))
            {
                return LumenWin32.ExtractShellIcon(sourceApp);
            }
            var procName = sourceApp.EndsWith(".exe", StringComparison.OrdinalIgnoreCase)
                ? Path.GetFileNameWithoutExtension(sourceApp)
                : sourceApp;
            if (!string.IsNullOrWhiteSpace(procName))
            {
                var processes = Process.GetProcessesByName(procName);
                try
                {
                    foreach (var p in processes)
                    {
                        try
                        {
                            var exePath = p.MainModule?.FileName;
                            if (!string.IsNullOrWhiteSpace(exePath) && File.Exists(exePath))
                            {
                                return LumenWin32.ExtractShellIcon(exePath);
                            }
                        }
                        catch
                        {
                            // Access denied for elevated processes.
                        }
                    }
                }
                finally
                {
                    foreach (var p in processes)
                    {
                        try { p.Dispose(); } catch { }
                    }
                }
            }
        }
        catch
        {
            // Non-fatal fallback to neutral icon.
        }
        return null;
    }
}

// MARK: - Windows Global Hotkey Manager (Alt+V Default, §3.3 / §14.1)

/// <summary>
/// Registers a native Win32 RegisterHotKey (default Alt+V) on an invisible message-only HwndSource
/// so standalone aih-lumen.exe can toggle V15 Orbit globally without stealing foreground focus.
/// </summary>
public sealed class V15WinHotKeyManager : IDisposable
{
    public const int OrbitHotKeyId = 0x5615;
    private const int WM_HOTKEY = 0x0312;
    private const uint MOD_ALT = 0x0001;
    private const uint MOD_CONTROL = 0x0002;
    private const uint MOD_SHIFT = 0x0004;
    private const uint MOD_WIN = 0x0008;
    private const uint MOD_NOREPEAT = 0x4000;
    private const uint VK_V = 0x56;

    private HwndSource? _hwndSource;
    private Action? _onTriggered;
    private bool _registered;
    private bool _disposed;

    public bool IsRegistered => _registered;
    public string ActiveShortcut { get; private set; } = "Alt+V";

    public bool Register(string shortcut, Action onTriggered)
    {
        Unregister();
        _onTriggered = onTriggered;
        ActiveShortcut = string.IsNullOrWhiteSpace(shortcut) ? "Alt+V" : shortcut.Trim();

        var (mods, vk) = ParseShortcut(ActiveShortcut);
        EnsureMessageWindow();
        if (_hwndSource is null || _hwndSource.Handle == IntPtr.Zero) return false;

        _registered = RegisterHotKey(_hwndSource.Handle, OrbitHotKeyId, mods | MOD_NOREPEAT, vk);
        return _registered;
    }

    public void Unregister()
    {
        if (_registered && _hwndSource is not null && _hwndSource.Handle != IntPtr.Zero)
        {
            try { UnregisterHotKey(_hwndSource.Handle, OrbitHotKeyId); } catch { }
        }
        _registered = false;
        _onTriggered = null;
    }

    private void EnsureMessageWindow()
    {
        if (_hwndSource is not null && !_hwndSource.IsDisposed) return;
        var parameters = new HwndSourceParameters("LumenV15HotKeySink")
        {
            Width = 0,
            Height = 0,
            PositionX = 0,
            PositionY = 0,
            WindowStyle = 0,
            ParentWindow = new IntPtr(-3) // HWND_MESSAGE
        };
        _hwndSource = new HwndSource(parameters);
        _hwndSource.AddHook(WndProc);
    }

    private IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
    {
        if (msg == WM_HOTKEY && wParam.ToInt32() == OrbitHotKeyId)
        {
            handled = true;
            _onTriggered?.Invoke();
        }
        return IntPtr.Zero;
    }

    public static (uint Modifiers, uint VirtualKey) ParseShortcut(string raw)
    {
        uint mods = 0;
        uint vk = VK_V;
        var parts = (raw ?? "Alt+V").Split('+', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);
        foreach (var part in parts)
        {
            var token = part.ToLowerInvariant();
            switch (token)
            {
                case "alt":
                case "option":
                case "opt":
                    mods |= MOD_ALT;
                    break;
                case "ctrl":
                case "control":
                    mods |= MOD_CONTROL;
                    break;
                case "shift":
                    mods |= MOD_SHIFT;
                    break;
                case "win":
                case "cmd":
                case "super":
                    mods |= MOD_WIN;
                    break;
                case "space":
                    vk = 0x20;
                    break;
                default:
                    if (token.Length == 1 && token[0] is >= 'a' and <= 'z')
                    {
                        vk = (uint)char.ToUpperInvariant(token[0]);
                    }
                    else if (token.Length == 1 && token[0] is >= '0' and <= '9')
                    {
                        vk = (uint)token[0];
                    }
                    break;
            }
        }
        if (mods == 0) mods = MOD_ALT;
        return (mods, vk);
    }

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        Unregister();
        if (_hwndSource is not null)
        {
            try
            {
                _hwndSource.RemoveHook(WndProc);
                _hwndSource.Dispose();
            }
            catch { }
            _hwndSource = null;
        }
        GC.SuppressFinalize(this);
    }

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool RegisterHotKey(IntPtr hWnd, int id, uint fsModifiers, uint vk);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool UnregisterHotKey(IntPtr hWnd, int id);
}

// MARK: - V15 Non-Activating Input Hook (Supports Alt+Enter, Alt+V, Full §3.3 Keyboard Map, Outside Clicks)

/// <summary>
/// Installed ONLY while V15 Orbit is visible so keyboard navigation (including Alt+Enter, Alt+V,
/// Tab/Shift+Tab, arrows, 1-9, Enter, Space, Delete/Backspace, Ctrl+Z, Esc) and outside-click
/// dismissal work cleanly while every Orbit window remains WS_EX_NOACTIVATE.
/// </summary>
public sealed class V15WinOrbitInputHook : IDisposable
{
    private const int WH_KEYBOARD_LL = 13;
    private const int WH_MOUSE_LL = 14;
    private const int WM_KEYDOWN = 0x0100;
    private const int WM_SYSKEYDOWN = 0x0104;
    private const int WM_LBUTTONDOWN = 0x0201;
    private const int WM_RBUTTONDOWN = 0x0204;
    private const int VK_SHIFT = 0x10;
    private const int VK_CONTROL = 0x11;
    private const int VK_MENU = 0x12;
    private const int VK_LWIN = 0x5B;
    private const int VK_RWIN = 0x5C;

    private delegate IntPtr HookProc(int nCode, IntPtr wParam, IntPtr lParam);

    private static readonly HookProc StaticKeyboardProc = KeyboardCallback;
    private static readonly HookProc StaticMouseProc = MouseCallback;
    private static V15WinOrbitInputHook? _active;

    private IntPtr _kbHook = IntPtr.Zero;
    private IntPtr _mouseHook = IntPtr.Zero;
    private Func<int, bool, bool, bool, bool>? _onKeyDown;
    private Action<int, int>? _onMouseDown;

    public bool IsInstalled => _kbHook != IntPtr.Zero || _mouseHook != IntPtr.Zero;

    public void Install(Func<int, bool, bool, bool, bool> onKeyDown, Action<int, int> onMouseDown)
    {
        Uninstall();
        _onKeyDown = onKeyDown;
        _onMouseDown = onMouseDown;
        _active = this;
        var module = GetModuleHandleW(null);
        _kbHook = SetWindowsHookExW(WH_KEYBOARD_LL, StaticKeyboardProc, module, 0);
        _mouseHook = SetWindowsHookExW(WH_MOUSE_LL, StaticMouseProc, module, 0);
    }

    public void Uninstall()
    {
        if (_kbHook != IntPtr.Zero)
        {
            UnhookWindowsHookEx(_kbHook);
            _kbHook = IntPtr.Zero;
        }
        if (_mouseHook != IntPtr.Zero)
        {
            UnhookWindowsHookEx(_mouseHook);
            _mouseHook = IntPtr.Zero;
        }
        if (ReferenceEquals(_active, this))
        {
            _active = null;
        }
        _onKeyDown = null;
        _onMouseDown = null;
    }

    public void Dispose()
    {
        Uninstall();
        GC.SuppressFinalize(this);
    }

    private static IntPtr KeyboardCallback(int nCode, IntPtr wParam, IntPtr lParam)
    {
        var inst = _active;
        if (nCode >= 0 && inst is not null && lParam != IntPtr.Zero)
        {
            var msg = wParam.ToInt32();
            if (msg == WM_KEYDOWN || msg == WM_SYSKEYDOWN)
            {
                var kb = Marshal.PtrToStructure<KBDLLHOOKSTRUCT>(lParam);
                var ctrl = (GetAsyncKeyState(VK_CONTROL) & 0x8000) != 0;
                var alt = (GetAsyncKeyState(VK_MENU) & 0x8000) != 0;
                var shift = (GetAsyncKeyState(VK_SHIFT) & 0x8000) != 0;
                var win = (GetAsyncKeyState(VK_LWIN) & 0x8000) != 0 || (GetAsyncKeyState(VK_RWIN) & 0x8000) != 0;
                if (!win && inst._onKeyDown is not null)
                {
                    if (inst._onKeyDown((int)kb.vkCode, ctrl, alt, shift))
                    {
                        return new IntPtr(1);
                    }
                }
            }
        }
        return CallNextHookEx(inst?._kbHook ?? IntPtr.Zero, nCode, wParam, lParam);
    }

    private static IntPtr MouseCallback(int nCode, IntPtr wParam, IntPtr lParam)
    {
        var inst = _active;
        if (nCode >= 0 && inst is not null && lParam != IntPtr.Zero)
        {
            var msg = wParam.ToInt32();
            if (msg == WM_LBUTTONDOWN || msg == WM_RBUTTONDOWN)
            {
                var ms = Marshal.PtrToStructure<MSLLHOOKSTRUCT>(lParam);
                var cb = inst._onMouseDown;
                if (cb is not null)
                {
                    var x = ms.pt.X;
                    var y = ms.pt.Y;
                    LumenWpfHost.RunOnUi(() => cb(x, y));
                }
            }
        }
        return CallNextHookEx(inst?._mouseHook ?? IntPtr.Zero, nCode, wParam, lParam);
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct KBDLLHOOKSTRUCT
    {
        public uint vkCode;
        public uint scanCode;
        public uint flags;
        public uint time;
        public UIntPtr dwExtraInfo;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct MSLLHOOKSTRUCT
    {
        public LumenWin32.POINT pt;
        public uint mouseData;
        public uint flags;
        public uint time;
        public UIntPtr dwExtraInfo;
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr SetWindowsHookExW(int idHook, HookProc lpfn, IntPtr hMod, uint dwThreadId);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool UnhookWindowsHookEx(IntPtr hhk);

    [DllImport("user32.dll")]
    private static extern IntPtr CallNextHookEx(IntPtr hhk, int nCode, IntPtr wParam, IntPtr lParam);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr GetModuleHandleW(string? lpModuleName);

    [DllImport("user32.dll")]
    private static extern short GetAsyncKeyState(int vKey);
}
