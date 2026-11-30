using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text.RegularExpressions;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Media.Imaging;
using System.Windows.Shapes;
using System.Windows.Threading;

namespace AihLumenClipboard.V15;

// MARK: - V15 Orbit Close Affordance (.clip-remove + ::before + .ico, §19.1)

/// <summary>
/// Independent 28×28 DIP circular close affordance anchored at top=4, right=7 inside
/// the card's shared liftContainer coordinate space (README-Lumen-V15.md §19.1).
/// - Hit area: 28×28; visual optical circle: 22×22 (3 DIP inset); vector X: 13×13 (1.9 stroke, round cap).
/// - Reveal timing: scale delay 85ms (240ms), opacity delay 145ms (100ms).
/// - Hover: scale 1.08, warm rose circle, X rotates 90° + scale 0.95 (280ms); Press: scale 0.88.
/// - Strictly isolated from card paste &amp; rail drag.
/// </summary>
public sealed class V15WinOrbitCloseButton : Grid
{
    private readonly Grid _transformHost = new();
    private readonly ScaleTransform _hostScale = new(V15WinTokens.Close.HiddenScale, V15WinTokens.Close.HiddenScale);
    private readonly Border _focusRing = new();
    private readonly Border _surfaceShadow = new();
    private readonly Border _surfaceCircle = new();
    private readonly Border _hoverFill = new();
    private readonly System.Windows.Shapes.Path _glyphPath = new();
    private readonly TransformGroup _glyphTransform = new();
    private readonly ScaleTransform _glyphScale = new(1.0, 1.0);
    private readonly RotateTransform _glyphRotate = new(0.0);

    private bool _isDark;
    private bool _isRevealed;
    private bool _isHovered;
    private bool _isPressed;
    private bool _isKeyboardFocused;
    private bool _isSuppressed;

    public event Action? Activated;
    public event Action<bool>? PointerHoverChanged;

    public V15WinOrbitCloseButton()
    {
        Width = V15WinTokens.Close.HitSize;
        Height = V15WinTokens.Close.HitSize;
        Background = Brushes.Transparent;
        Cursor = Cursors.Hand;
        ClipToBounds = false;
        ToolTip = "移除记录 (Delete)";
        AutomationProperties.SetHelpText(this, "移除此条剪贴板历史记录，不删除原文件");

        _transformHost.Width = V15WinTokens.Close.HitSize;
        _transformHost.Height = V15WinTokens.Close.HitSize;
        _transformHost.RenderTransformOrigin = new Point(0.5, 0.5);
        _transformHost.RenderTransform = _hostScale;
        _transformHost.Opacity = 0.0;
        _transformHost.ClipToBounds = false;

        // Focus-visible ring (`outline: 2px solid #6c9eff; outline-offset: 1px`)
        var ringPad = -(V15WinTokens.Close.FocusRingOffset + V15WinTokens.Close.FocusRingWidth * 0.5);
        _focusRing.Margin = new Thickness(ringPad);
        _focusRing.CornerRadius = new CornerRadius((V15WinTokens.Close.HitSize - ringPad * 2) * 0.5);
        _focusRing.BorderThickness = new Thickness(V15WinTokens.Close.FocusRingWidth);
        _focusRing.BorderBrush = V15WinColor.Brush(V15WinTokens.Close.FocusRingColor);
        _focusRing.Opacity = 0.0;
        _focusRing.IsHitTestVisible = false;
        _transformHost.Children.Add(_focusRing);

        // 22×22 visual circular optical surface (3 DIP inset inside 28×28 hit box)
        var inset = V15WinTokens.Close.SurfaceInset;
        var circleRadius = V15WinTokens.Close.SurfaceSize * 0.5;

        _surfaceShadow.Margin = new Thickness(inset, inset + 1.0, inset, Math.Max(0.0, inset - 1.0));
        _surfaceShadow.CornerRadius = new CornerRadius(circleRadius);
        _surfaceShadow.Background = Brushes.Transparent;
        _surfaceShadow.IsHitTestVisible = false;
        _transformHost.Children.Add(_surfaceShadow);

        _surfaceCircle.Margin = new Thickness(inset);
        _surfaceCircle.CornerRadius = new CornerRadius(circleRadius);
        _surfaceCircle.BorderThickness = new Thickness(V15WinTokens.Close.InnerBorderWidth);
        _surfaceCircle.IsHitTestVisible = false;

        _hoverFill.CornerRadius = new CornerRadius(circleRadius);
        _hoverFill.Opacity = 0.0;
        _hoverFill.IsHitTestVisible = false;
        _surfaceCircle.Child = _hoverFill;
        _transformHost.Children.Add(_surfaceCircle);

        // 13×13 vector X path with GPU-animated 90° rotation + 0.95 scale
        var gSize = V15WinTokens.Close.GlyphSize;
        _glyphTransform.Children.Add(_glyphScale);
        _glyphTransform.Children.Add(_glyphRotate);

        _glyphPath.Width = gSize;
        _glyphPath.Height = gSize;
        _glyphPath.Data = V15WinGlyphs.CreateCloseXGeometry(gSize);
        _glyphPath.StrokeThickness = V15WinGlyphs.CloseXStrokeThickness(gSize);
        _glyphPath.StrokeStartLineCap = PenLineCap.Round;
        _glyphPath.StrokeEndLineCap = PenLineCap.Round;
        _glyphPath.StrokeLineJoin = PenLineJoin.Round;
        _glyphPath.HorizontalAlignment = HorizontalAlignment.Center;
        _glyphPath.VerticalAlignment = VerticalAlignment.Center;
        _glyphPath.RenderTransformOrigin = new Point(0.5, 0.5);
        _glyphPath.RenderTransform = _glyphTransform;
        _glyphPath.IsHitTestVisible = false;
        _transformHost.Children.Add(_glyphPath);

        Children.Add(_transformHost);

        MouseEnter += OnCloseMouseEnter;
        MouseLeave += OnCloseMouseLeave;
        PreviewMouseLeftButtonDown += OnCloseMouseDown;
        PreviewMouseLeftButtonUp += OnCloseMouseUp;
        PreviewMouseMove += OnCloseMouseMove;

        ApplyAppearance(V15WinMotion.IsDarkTheme);
        ApplyHiddenImmediate();
    }

    public void ConfigureAccessibility(string itemTitle)
    {
        AutomationProperties.SetName(this, $"移除 {itemTitle}");
    }

    public void ApplyAppearance(bool isDark)
    {
        _isDark = isDark;
        if (isDark)
        {
            _surfaceCircle.Background = V15WinColor.CreateLinearGradient(
                V15WinTokens.Close.SurfaceGradientDegrees,
                V15WinTokens.Close.DarkSurfaceStart,
                V15WinTokens.Close.DarkSurfaceEnd);
            _hoverFill.Background = V15WinColor.Brush(V15WinTokens.Close.DarkHoverSurfaceFill);
        }
        else
        {
            _surfaceCircle.Background = V15WinColor.CreateLinearGradient(
                V15WinTokens.Close.SurfaceGradientDegrees,
                V15WinTokens.Close.LightSurfaceStart,
                V15WinTokens.Close.LightSurfaceEnd);
            _hoverFill.Background = V15WinColor.Brush(V15WinTokens.Close.LightHoverSurfaceFill);
        }
        ApplyInteractiveVisuals(animated: false);
    }

    public void SetSuppressed(bool suppressed)
    {
        _isSuppressed = suppressed;
        if (suppressed)
        {
            _isHovered = false;
            _isPressed = false;
            ApplyHiddenImmediate();
        }
    }

    public void SetKeyboardFocused(bool focused, bool animated)
    {
        if (_isKeyboardFocused == focused) return;
        _isKeyboardFocused = focused;
        if (animated && V15WinMotion.IsEnabled)
        {
            _focusRing.BeginAnimation(OpacityProperty, new DoubleAnimation(focused ? 1.0 : 0.0, TimeSpan.FromMilliseconds(160)), HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _focusRing.BeginAnimation(OpacityProperty, null);
            _focusRing.Opacity = focused ? 1.0 : 0.0;
        }
    }

    public void SetRevealed(bool revealed, bool animated)
    {
        if (_isSuppressed)
        {
            ApplyHiddenImmediate();
            return;
        }
        var effective = revealed || _isKeyboardFocused;
        if (effective == _isRevealed) return;
        _isRevealed = effective;
        IsHitTestVisible = effective;

        if (!effective)
        {
            _isHovered = false;
            _isPressed = false;
        }

        var useAnim = animated && V15WinMotion.IsEnabled;
        if (!useAnim)
        {
            _transformHost.BeginAnimation(OpacityProperty, null);
            _hostScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
            _hostScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
            _transformHost.Opacity = effective ? 1.0 : 0.0;
            var s = effective ? CurrentVisibleScale() : V15WinTokens.Close.HiddenScale;
            _hostScale.ScaleX = s;
            _hostScale.ScaleY = s;
            ApplyInteractiveVisuals(animated: false);
            return;
        }

        if (effective)
        {
            // Source: paste-lumen-v15.html line 195:
            // scale delay 85ms (240ms cubic-bezier(.2,.8,.2,1)), opacity delay 145ms (100ms)
            var targetScale = CurrentVisibleScale();
            var scaleEase = V15WinTokens.Close.ScaleCurve.CreateEase();
            var scaleAnimX = new DoubleAnimation(targetScale, TimeSpan.FromMilliseconds(V15WinTokens.Close.ScaleDurationMs))
            {
                BeginTime = TimeSpan.FromMilliseconds(V15WinTokens.Close.RevealScaleDelayMs),
                EasingFunction = scaleEase
            };
            var scaleAnimY = scaleAnimX.Clone();
            _hostScale.BeginAnimation(ScaleTransform.ScaleXProperty, scaleAnimX, HandoffBehavior.SnapshotAndReplace);
            _hostScale.BeginAnimation(ScaleTransform.ScaleYProperty, scaleAnimY, HandoffBehavior.SnapshotAndReplace);

            var opacityAnim = new DoubleAnimation(1.0, TimeSpan.FromMilliseconds(V15WinTokens.Close.OpacityDurationMs))
            {
                BeginTime = TimeSpan.FromMilliseconds(V15WinTokens.Close.RevealOpacityDelayMs),
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            };
            _transformHost.BeginAnimation(OpacityProperty, opacityAnim, HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            // Leave: 0ms delay, opacity fades out in 100ms, scale shrinks to 0.80 in 240ms
            _transformHost.BeginAnimation(
                OpacityProperty,
                new DoubleAnimation(0.0, TimeSpan.FromMilliseconds(V15WinTokens.Close.OpacityDurationMs))
                {
                    EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
                },
                HandoffBehavior.SnapshotAndReplace);

            AnimateHostScale(V15WinTokens.Close.HiddenScale, V15WinTokens.Close.ScaleDurationMs);
            ApplyInteractiveVisuals(animated: true);
        }
    }

    public void FreezeCompletedAnimationsForIdle()
    {
        var op = _isRevealed && !_isSuppressed ? 1.0 : 0.0;
        var s = _isRevealed && !_isSuppressed ? CurrentVisibleScale() : V15WinTokens.Close.HiddenScale;
        var hoverOp = _isHovered ? 1.0 : 0.0;
        var angle = _isHovered ? V15WinTokens.Close.HoverGlyphRotationDegrees : 0.0;
        var gScale = _isHovered ? V15WinTokens.Close.HoverGlyphScale : 1.0;

        _transformHost.BeginAnimation(OpacityProperty, null);
        _hostScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        _hostScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
        _focusRing.BeginAnimation(OpacityProperty, null);
        _hoverFill.BeginAnimation(OpacityProperty, null);
        _glyphRotate.BeginAnimation(RotateTransform.AngleProperty, null);
        _glyphScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        _glyphScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);

        _transformHost.Opacity = op;
        _hostScale.ScaleX = s;
        _hostScale.ScaleY = s;
        _focusRing.Opacity = _isKeyboardFocused ? 1.0 : 0.0;
        _hoverFill.Opacity = hoverOp;
        _glyphRotate.Angle = angle;
        _glyphScale.ScaleX = gScale;
        _glyphScale.ScaleY = gScale;
    }

    private void ApplyHiddenImmediate()
    {
        _isRevealed = false;
        IsHitTestVisible = false;
        _transformHost.BeginAnimation(OpacityProperty, null);
        _hostScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        _hostScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
        _focusRing.BeginAnimation(OpacityProperty, null);
        _transformHost.Opacity = 0.0;
        _focusRing.Opacity = 0.0;
        _hostScale.ScaleX = V15WinTokens.Close.HiddenScale;
        _hostScale.ScaleY = V15WinTokens.Close.HiddenScale;
        ApplyInteractiveVisuals(animated: false);
    }

    private double CurrentVisibleScale()
    {
        if (_isPressed) return V15WinTokens.Close.PressScale;
        if (_isHovered) return V15WinTokens.Close.HoverScale;
        return V15WinTokens.Close.RevealedScale;
    }

    private void ApplyInteractiveVisuals(bool animated)
    {
        var useAnim = animated && V15WinMotion.IsEnabled;

        if (_isRevealed)
        {
            var s = CurrentVisibleScale();
            if (useAnim) AnimateHostScale(s, _isPressed ? 140.0 : V15WinTokens.Close.ScaleDurationMs);
            else
            {
                _hostScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
                _hostScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
                _hostScale.ScaleX = s;
                _hostScale.ScaleY = s;
            }
        }

        if (_isDark)
        {
            _surfaceCircle.BorderBrush = V15WinColor.Brush(V15WinTokens.Close.DarkInnerBorderColor);
            _glyphPath.Stroke = V15WinColor.Brush(_isHovered ? V15WinTokens.Close.DarkHoverGlyphColor : V15WinTokens.Close.DarkGlyphColor);
            _surfaceShadow.Background = V15WinTokens.Close.DarkSurfaceShadow.SoftFillBrush(0.45);
        }
        else
        {
            _surfaceCircle.BorderBrush = V15WinColor.Brush(_isHovered ? V15WinTokens.Close.LightHoverBorderColor : V15WinTokens.Close.LightInnerBorderColor);
            _glyphPath.Stroke = V15WinColor.Brush(_isHovered ? V15WinTokens.Close.LightHoverGlyphColor : V15WinTokens.Close.LightGlyphColor);
            _surfaceShadow.Background = (_isHovered ? V15WinTokens.Close.LightHoverShadow : V15WinTokens.Close.LightSurfaceShadow).SoftFillBrush(0.45);
        }

        var targetHoverOp = _isHovered ? 1.0 : 0.0;
        var targetAngle = _isHovered ? V15WinTokens.Close.HoverGlyphRotationDegrees : 0.0;
        var targetGlyphScale = _isHovered ? V15WinTokens.Close.HoverGlyphScale : 1.0;

        if (useAnim)
        {
            _hoverFill.BeginAnimation(OpacityProperty, new DoubleAnimation(targetHoverOp, TimeSpan.FromMilliseconds(180)), HandoffBehavior.SnapshotAndReplace);
            var glyphEase = V15WinTokens.Close.GlyphHoverCurve.CreateEase();
            var glyphDur = TimeSpan.FromMilliseconds(V15WinTokens.Close.GlyphHoverDurationMs);
            _glyphRotate.BeginAnimation(RotateTransform.AngleProperty, new DoubleAnimation(targetAngle, glyphDur) { EasingFunction = glyphEase }, HandoffBehavior.SnapshotAndReplace);
            _glyphScale.BeginAnimation(ScaleTransform.ScaleXProperty, new DoubleAnimation(targetGlyphScale, glyphDur) { EasingFunction = glyphEase }, HandoffBehavior.SnapshotAndReplace);
            _glyphScale.BeginAnimation(ScaleTransform.ScaleYProperty, new DoubleAnimation(targetGlyphScale, glyphDur) { EasingFunction = glyphEase }, HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _hoverFill.BeginAnimation(OpacityProperty, null);
            _glyphRotate.BeginAnimation(RotateTransform.AngleProperty, null);
            _glyphScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
            _glyphScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
            _hoverFill.Opacity = targetHoverOp;
            _glyphRotate.Angle = targetAngle;
            _glyphScale.ScaleX = targetGlyphScale;
            _glyphScale.ScaleY = targetGlyphScale;
        }
    }

    private void AnimateHostScale(double scale, double durationMs)
    {
        var ease = V15WinTokens.Close.ScaleCurve.CreateEase();
        var dur = TimeSpan.FromMilliseconds(durationMs);
        _hostScale.BeginAnimation(ScaleTransform.ScaleXProperty, new DoubleAnimation(scale, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
        _hostScale.BeginAnimation(ScaleTransform.ScaleYProperty, new DoubleAnimation(scale, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
    }

    private void OnCloseMouseEnter(object sender, MouseEventArgs e)
    {
        if (!_isRevealed || _isSuppressed) return;
        _isHovered = true;
        ApplyInteractiveVisuals(animated: true);
        PointerHoverChanged?.Invoke(true);
    }

    private void OnCloseMouseLeave(object sender, MouseEventArgs e)
    {
        _isHovered = false;
        _isPressed = false;
        ApplyInteractiveVisuals(animated: true);
        PointerHoverChanged?.Invoke(false);
    }

    private void OnCloseMouseDown(object sender, MouseButtonEventArgs e)
    {
        if (!_isRevealed || _isSuppressed) return;
        _isPressed = true;
        ApplyInteractiveVisuals(animated: true);
        CaptureMouse();
        e.Handled = true;
    }

    private void OnCloseMouseMove(object sender, MouseEventArgs e)
    {
        if (_isPressed)
        {
            // Swallow micro-drags during press so events never bubble to rail drag-pan
            e.Handled = true;
        }
    }

    private void OnCloseMouseUp(object sender, MouseButtonEventArgs e)
    {
        var wasPressed = _isPressed;
        _isPressed = false;
        if (IsMouseCaptured) ReleaseMouseCapture();
        ApplyInteractiveVisuals(animated: true);
        e.Handled = true;

        if (!wasPressed || !_isRevealed || _isSuppressed) return;
        var pt = e.GetPosition(this);
        var hitRect = new Rect(-4, -4, ActualWidth + 8, ActualHeight + 8);
        if (hitRect.Contains(pt))
        {
            _isSuppressed = true;
            Activated?.Invoke();
        }
    }
}

// MARK: - Language-Aware Code Syntax Highlighter (Orbit Mini Code Box, §18.2 / A60)

internal static class V15WinOrbitCodeHighlighter
{
    private static readonly Dictionary<string, HashSet<string>> KeywordSets = new(StringComparer.OrdinalIgnoreCase)
    {
        ["js"] = new(StringComparer.Ordinal) { "async", "await", "function", "const", "let", "var", "return", "if", "else", "for", "while", "import", "export", "from", "default", "class", "new", "try", "catch", "true", "false", "null" },
        ["ts"] = new(StringComparer.Ordinal) { "async", "await", "function", "const", "let", "var", "return", "if", "else", "interface", "type", "enum", "export", "import", "from", "class", "public", "private", "readonly", "string", "number", "boolean", "void", "true", "false" },
        ["go"] = new(StringComparer.Ordinal) { "package", "import", "func", "type", "struct", "interface", "return", "if", "else", "for", "range", "go", "defer", "chan", "select", "case", "var", "const", "map", "nil", "true", "false" },
        ["py"] = new(StringComparer.Ordinal) { "def", "async", "await", "class", "import", "from", "return", "if", "elif", "else", "for", "in", "while", "with", "as", "try", "except", "None", "True", "False", "lambda", "yield" },
        ["rs"] = new(StringComparer.Ordinal) { "fn", "pub", "let", "mut", "struct", "enum", "impl", "trait", "use", "mod", "match", "if", "else", "for", "in", "return", "async", "await", "Self", "self", "true", "false" },
        ["cs"] = new(StringComparer.Ordinal) { "using", "namespace", "public", "private", "sealed", "class", "struct", "record", "enum", "var", "return", "if", "else", "for", "foreach", "async", "await", "new", "true", "false", "null", "void" },
        ["swift"] = new(StringComparer.Ordinal) { "struct", "class", "enum", "let", "var", "func", "return", "import", "if", "else", "guard", "for", "in", "switch", "case", "async", "await", "public", "private", "final", "true", "false", "nil" },
        ["php"] = new(StringComparer.Ordinal) { "function", "class", "public", "private", "protected", "return", "if", "else", "foreach", "as", "namespace", "use", "new", "echo", "true", "false", "null" },
        ["sql"] = new(StringComparer.OrdinalIgnoreCase) { "SELECT", "FROM", "WHERE", "INSERT", "INTO", "UPDATE", "SET", "DELETE", "CREATE", "TABLE", "JOIN", "LEFT", "ON", "GROUP", "BY", "ORDER", "LIMIT", "AS", "AND", "OR", "NULL" },
        ["sh"] = new(StringComparer.Ordinal) { "if", "then", "else", "fi", "for", "in", "do", "done", "export", "local", "return", "set", "echo", "case", "esac" },
        ["css"] = new(StringComparer.Ordinal) { "display", "position", "transition", "transform", "background", "color", "border", "padding", "margin", "flex", "grid", "opacity", "width", "height" }
    };

    private static readonly Regex TokenRegex = new(
        @"(?<comment>//[^\n]*|#[^\n]*|--[^\n]*)|(?<string>""(?:\\.|[^""\\])*""|'(?:\\.|[^'\\])*')|(?<phpvar>\$[A-Za-z_]\w*)|(?<number>\b\d+(?:\.\d+)?\b)|(?<word>\b[A-Za-z_]\w*\b)",
        RegexOptions.Compiled);

    public static void PopulateInlines(TextBlock target, string rawCode, string language, int maxLines = V15WinTokens.Body.CodeMaxLines)
    {
        target.Inlines.Clear();
        var lines = (rawCode ?? string.Empty).Replace("\r\n", "\n", StringComparison.Ordinal).Split('\n');
        var snippet = string.Join("\n", lines.Take(Math.Max(1, maxLines)));
        if (snippet.Length == 0) return;

        var lang = (language ?? "unknown").Trim().ToLowerInvariant();
        var baseBrush = V15WinColor.Brush(V15WinTokens.Body.CodeTextColor);

        // §18.2 / A60: Never color unrecognized code as JavaScript
        if (lang == "unknown")
        {
            target.Inlines.Add(new Run(snippet) { Foreground = baseBrush });
            return;
        }

        KeywordSets.TryGetValue(lang, out var keywords);
        var kwColor = lang switch
        {
            "go" => V15WinTokens.Body.CodeKeywordGo,
            "py" => V15WinTokens.Body.CodeKeywordPy,
            _ => V15WinTokens.Body.CodeKeyword
        };

        var cursor = 0;
        foreach (Match m in TokenRegex.Matches(snippet))
        {
            if (m.Index > cursor)
            {
                target.Inlines.Add(new Run(snippet[cursor..m.Index]) { Foreground = baseBrush });
            }

            Brush tokenBrush = baseBrush;
            if (m.Groups["comment"].Success)
            {
                tokenBrush = V15WinColor.Brush(V15WinTokens.Body.CodeComment);
            }
            else if (m.Groups["string"].Success)
            {
                tokenBrush = V15WinColor.Brush(V15WinTokens.Body.CodeString);
            }
            else if (m.Groups["phpvar"].Success && lang == "php")
            {
                tokenBrush = V15WinColor.Brush(V15WinTokens.Body.CodeVariablePhp);
            }
            else if (m.Groups["number"].Success)
            {
                tokenBrush = V15WinColor.Brush(V15WinTokens.Body.CodeNumber);
            }
            else if (m.Groups["word"].Success && keywords is not null && keywords.Contains(m.Value))
            {
                tokenBrush = V15WinColor.Brush(kwColor);
            }

            target.Inlines.Add(new Run(m.Value) { Foreground = tokenBrush });
            cursor = m.Index + m.Length;
        }

        if (cursor < snippet.Length)
        {
            target.Inlines.Add(new Run(snippet[cursor..]) { Foreground = baseBrush });
        }
    }
}

// MARK: - V15 Orbit Card Item Control (.rail-item + .clip.v10card + sibling .clip-remove)

/// <summary>
/// Complete V15 Orbit rail item hosting BOTH the card glass surface and the sibling 28/22/13 close
/// affordance inside ONE shared liftContainer coordinate space (README-Lumen-V15.md §19.1).
/// </summary>
public sealed class V15WinOrbitCardControl : Grid
{
    public LumenClipboardItem Item { get; private set; }
    public V15WinContentIdentity Identity { get; private set; }

    private int _slotIndex;
    private bool _isDark;
    private bool _glowEnabled = true;
    private bool _isSelected;
    private bool _isNear;
    private bool _isHovered;
    private bool _isKeyboardCardFocused;
    private bool _isKeyboardCloseFocused;
    private double _currentLift;
    private bool _isHeaderYielded;
    private string _bodyCacheKey = string.Empty;
    private int _asyncImageToken;

    // Shared lift coordinate space (`_cardSurface` + sibling `_closeButton`)
    private readonly Grid _liftContainer = new();
    private readonly TransformGroup _liftGroup = new();
    private readonly ScaleTransform _pasteScale = new(1.0, 1.0);
    private readonly TranslateTransform _liftTransform = new(0.0, 0.0);

    // Card surface layers (outer glow, outer shadow, clipped body, specular sheen, selected lightPass, borders)
    private readonly Grid _cardSurface = new();
    private readonly Border _selectedGlowHost = new();
    private readonly Border _shadowHost = new();
    private readonly Border _clippedSurface = new();
    private readonly Grid _surfaceInterior = new();
    private readonly Grid _contentLayout = new();
    private readonly Border _specularSheen = new();
    private readonly Border _selectedTopGlow = new();
    private readonly Border _selectedLightPass = new();
    private readonly Border _selectedInnerRing = new();
    private readonly Border _outerBorderOverlay = new();
    private readonly V15WinOrbitCloseButton _closeButton = new();

    // Header (.clip-head: exact 34 DIP height, y = 1 inside 1 DIP border -> center y = 18 == close hit 4 + 14)
    private readonly Grid _headerGrid = new();
    private readonly Image _kindGlyphImage = new();
    private readonly TextBlock _kindLabel = new();
    private readonly TextBlock _timeLabel = new();
    private readonly Border _headerRightYieldSpacer = new();
    private readonly DispatcherTimer _headerYieldLeaveTimer = new();

    // Body (.clip-main)
    private readonly Grid _bodyContainer = new();

    // Footer (.clip-foot: min-height 31 DIP, padding 8 12 10)
    private readonly Grid _footerGrid = new();
    private readonly Border _sourceIconBox = new();
    private readonly Image _sourceIconImage = new();
    private readonly TextBlock _sourceNameLabel = new();
    private readonly Image _pinIconImage = new();
    private readonly Border _keyBadgeBorder = new();
    private readonly TextBlock _keyBadgeLabel = new();

    // Drag vs click isolation & sheen throttle
    private Point? _mouseDownViewportPoint;
    private Point _lastSheenPt = new(-1, -1);

    public event Action<string, bool>? HoverChanged;
    public event Action<string>? PasteRequested;
    public event Action<string>? RemoveRequested;
    public event Action<string, FrameworkElement>? ContextMenuRequested;

    public V15WinOrbitCardControl(LumenClipboardItem item)
    {
        Item = item;
        Identity = item.GetV15Identity();

        Background = Brushes.Transparent;
        ClipToBounds = false;
        Cursor = Cursors.Hand;

        BuildHierarchy();
        Update(item, 0, V15WinMotion.IsDarkTheme, V15WinMotion.GlowEnabled);
        Unloaded += (_, _) => _headerYieldLeaveTimer.Stop();
    }

    private void BuildHierarchy()
    {
        _liftGroup.Children.Add(_pasteScale);
        _liftGroup.Children.Add(_liftTransform);

        _liftContainer.RenderTransformOrigin = new Point(0.5, 0.5);
        _liftContainer.RenderTransform = _liftGroup;
        _liftContainer.ClipToBounds = false;

        // 1. Card Surface
        _cardSurface.ClipToBounds = false;

        var cardRadius = new CornerRadius(V15WinTokens.Card.CornerRadius);

        // Zero-shader GPU halo & soft drop-shadow underlays (replaces expensive per-card DropShadowEffect without double-border artifacts)
        _selectedGlowHost.CornerRadius = new CornerRadius(V15WinTokens.Card.CornerRadius + 2);
        _selectedGlowHost.Margin = new Thickness(-2);
        _selectedGlowHost.BorderThickness = new Thickness(1.5);
        _selectedGlowHost.Background = Brushes.Transparent;
        _selectedGlowHost.Opacity = 0.0;
        _selectedGlowHost.IsHitTestVisible = false;
        _cardSurface.Children.Add(_selectedGlowHost);

        _shadowHost.CornerRadius = cardRadius;
        _shadowHost.Margin = new Thickness(2, 6, 2, -6);
        _shadowHost.BorderThickness = new Thickness(0);
        _shadowHost.IsHitTestVisible = false;
        _cardSurface.Children.Add(_shadowHost);

        _clippedSurface.CornerRadius = cardRadius;
        _clippedSurface.ClipToBounds = true;
        _clippedSurface.SizeChanged += OnClippedSurfaceSizeChanged;

        // Interior stack: content + optical overlays
        _contentLayout.Margin = new Thickness(V15WinTokens.Card.BorderWidth);
        _contentLayout.RowDefinitions.Add(new RowDefinition { Height = new GridLength(V15WinTokens.Header.Height) });
        _contentLayout.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _contentLayout.RowDefinitions.Add(new RowDefinition { Height = new GridLength(V15WinTokens.Footer.MinHeight) });

        BuildHeader();
        Grid.SetRow(_headerGrid, 0);
        _contentLayout.Children.Add(_headerGrid);

        _bodyContainer.Margin = new Thickness(
            V15WinTokens.Body.PaddingHorizontal,
            V15WinTokens.Body.PaddingTop,
            V15WinTokens.Body.PaddingHorizontal,
            V15WinTokens.Body.PaddingBottom);
        _bodyContainer.ClipToBounds = true;
        Grid.SetRow(_bodyContainer, 1);
        _contentLayout.Children.Add(_bodyContainer);

        BuildFooter();
        Grid.SetRow(_footerGrid, 2);
        _contentLayout.Children.Add(_footerGrid);

        _surfaceInterior.Children.Add(_contentLayout);

        // Optical overlays strictly above content inside clipped rounded body
        _specularSheen.Opacity = 0.0;
        _specularSheen.IsHitTestVisible = false;
        _surfaceInterior.Children.Add(_specularSheen);

        _selectedTopGlow.Height = V15WinTokens.Card.SelectedInnerHighlightHeight;
        _selectedTopGlow.VerticalAlignment = VerticalAlignment.Top;
        _selectedTopGlow.Opacity = 0.0;
        _selectedTopGlow.IsHitTestVisible = false;
        _surfaceInterior.Children.Add(_selectedTopGlow);

        _selectedLightPass.Background = V15WinColor.CreateLinearGradient(
            V15WinTokens.Card.SelectedLightPassDegrees,
            (0.10, Color.FromArgb(0, 255, 255, 255)),
            (0.30, V15WinTokens.Card.SelectedLightPassPeakColor),
            (0.48, Color.FromArgb(0, 255, 255, 255)));
        _selectedLightPass.Opacity = 0.0;
        _selectedLightPass.IsHitTestVisible = false;
        _surfaceInterior.Children.Add(_selectedLightPass);

        _selectedInnerRing.Margin = new Thickness(1);
        _selectedInnerRing.CornerRadius = new CornerRadius(Math.Max(0, V15WinTokens.Card.CornerRadius - 1));
        _selectedInnerRing.BorderThickness = new Thickness(1);
        _selectedInnerRing.Opacity = 0.0;
        _selectedInnerRing.IsHitTestVisible = false;
        _surfaceInterior.Children.Add(_selectedInnerRing);

        _outerBorderOverlay.CornerRadius = cardRadius;
        _outerBorderOverlay.BorderThickness = new Thickness(V15WinTokens.Card.BorderWidth);
        _outerBorderOverlay.IsHitTestVisible = false;
        _surfaceInterior.Children.Add(_outerBorderOverlay);

        _clippedSurface.Child = _surfaceInterior;
        _cardSurface.Children.Add(_clippedSurface);

        _liftContainer.Children.Add(_cardSurface);

        // 2. Sibling close affordance in exact same liftContainer coordinate space (§19.1)
        _closeButton.HorizontalAlignment = HorizontalAlignment.Right;
        _closeButton.VerticalAlignment = VerticalAlignment.Top;
        _closeButton.Margin = new Thickness(0, V15WinTokens.Close.TopOffset, V15WinTokens.Close.RightOffset, 0);
        _closeButton.Activated += () => RemoveRequested?.Invoke(Item.Id);
        _closeButton.PointerHoverChanged += entering =>
        {
            if (entering) HoverChanged?.Invoke(Item.Id, true);
        };
        _liftContainer.Children.Add(_closeButton);

        Children.Add(_liftContainer);

        _headerYieldLeaveTimer.Interval = TimeSpan.FromMilliseconds(V15WinTokens.Header.YieldLeaveDelayMs);
        _headerYieldLeaveTimer.Tick += (_, _) =>
        {
            _headerYieldLeaveTimer.Stop();
            if (!(_isHovered || _isKeyboardCardFocused || _isKeyboardCloseFocused))
            {
                _isHeaderYielded = false;
                AnimateHeaderRightSpacer(V15WinTokens.Header.PaddingRightDefault, animated: true);
            }
        };

        MouseEnter += OnCardMouseEnter;
        MouseLeave += OnCardMouseLeave;
        MouseMove += OnCardMouseMove;
        MouseLeftButtonDown += OnCardMouseLeftButtonDown;
        MouseLeftButtonUp += OnCardMouseLeftButtonUp;
        MouseRightButtonDown += OnCardMouseRightButtonDown;
    }

    private void BuildHeader()
    {
        _headerGrid.Height = V15WinTokens.Header.Height;
        _headerGrid.VerticalAlignment = VerticalAlignment.Top;
        _headerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto }); // left pad + glyph
        _headerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) }); // kind label (truncates first)
        _headerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto }); // time (never truncated)
        _headerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto }); // right yield spacer (12 <-> 43)

        _kindGlyphImage.Width = V15WinTokens.Header.GlyphSize;
        _kindGlyphImage.Height = V15WinTokens.Header.GlyphSize;
        _kindGlyphImage.Margin = new Thickness(V15WinTokens.Header.PaddingLeft, 0, V15WinTokens.Header.Gap, 0);
        _kindGlyphImage.VerticalAlignment = VerticalAlignment.Center;
        _kindGlyphImage.Stretch = Stretch.Uniform;
        Grid.SetColumn(_kindGlyphImage, 0);
        _headerGrid.Children.Add(_kindGlyphImage);

        _kindLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _kindLabel.FontSize = V15WinTokens.Header.KindFontSize;
        _kindLabel.FontWeight = FontWeights.Medium;
        _kindLabel.VerticalAlignment = VerticalAlignment.Center;
        _kindLabel.TextTrimming = TextTrimming.CharacterEllipsis;
        _kindLabel.TextWrapping = TextWrapping.NoWrap;
        _kindLabel.Margin = new Thickness(0, 0, V15WinTokens.Header.Gap, 0);
        Grid.SetColumn(_kindLabel, 1);
        _headerGrid.Children.Add(_kindLabel);

        _timeLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _timeLabel.FontSize = V15WinTokens.Header.TimeFontSize;
        _timeLabel.FontWeight = FontWeights.Normal;
        _timeLabel.VerticalAlignment = VerticalAlignment.Center;
        _timeLabel.HorizontalAlignment = HorizontalAlignment.Right;
        _timeLabel.TextWrapping = TextWrapping.NoWrap;
        Typography.SetNumeralAlignment(_timeLabel, FontNumeralAlignment.Tabular);
        Grid.SetColumn(_timeLabel, 2);
        _headerGrid.Children.Add(_timeLabel);

        _headerRightYieldSpacer.Width = V15WinTokens.Header.PaddingRightDefault;
        _headerRightYieldSpacer.IsHitTestVisible = false;
        Grid.SetColumn(_headerRightYieldSpacer, 3);
        _headerGrid.Children.Add(_headerRightYieldSpacer);
    }

    private void BuildFooter()
    {
        _footerGrid.MinHeight = V15WinTokens.Footer.MinHeight;
        _footerGrid.Margin = new Thickness(
            V15WinTokens.Footer.PaddingHorizontal,
            0,
            V15WinTokens.Footer.PaddingHorizontal,
            2);
        _footerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto }); // source icon
        _footerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) }); // source name
        _footerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto }); // pin
        _footerGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto }); // shortcut badge

        _sourceIconBox.Width = V15WinTokens.Footer.SourceIconSize;
        _sourceIconBox.Height = V15WinTokens.Footer.SourceIconSize;
        _sourceIconBox.CornerRadius = new CornerRadius(V15WinTokens.Footer.SourceIconCornerRadius);
        _sourceIconBox.ClipToBounds = true;
        _sourceIconBox.VerticalAlignment = VerticalAlignment.Center;
        _sourceIconBox.Margin = new Thickness(0, 0, V15WinTokens.Footer.Gap, 0);
        _sourceIconImage.Stretch = Stretch.UniformToFill;
        _sourceIconImage.HorizontalAlignment = HorizontalAlignment.Center;
        _sourceIconImage.VerticalAlignment = VerticalAlignment.Center;
        _sourceIconBox.Child = _sourceIconImage;
        Grid.SetColumn(_sourceIconBox, 0);
        _footerGrid.Children.Add(_sourceIconBox);

        _sourceNameLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _sourceNameLabel.FontSize = V15WinTokens.Footer.SourceNameFontSize;
        _sourceNameLabel.VerticalAlignment = VerticalAlignment.Center;
        _sourceNameLabel.TextTrimming = TextTrimming.CharacterEllipsis;
        _sourceNameLabel.TextWrapping = TextWrapping.NoWrap;
        _sourceNameLabel.Margin = new Thickness(0, 0, V15WinTokens.Footer.Gap, 0);
        Grid.SetColumn(_sourceNameLabel, 1);
        _footerGrid.Children.Add(_sourceNameLabel);

        _pinIconImage.Width = V15WinTokens.Footer.PinGlyphSize;
        _pinIconImage.Height = V15WinTokens.Footer.PinGlyphSize;
        _pinIconImage.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Pin, V15WinTokens.Footer.PinColor, 1.65);
        _pinIconImage.VerticalAlignment = VerticalAlignment.Center;
        _pinIconImage.Margin = new Thickness(0, 0, V15WinTokens.Footer.Gap, 0);
        Grid.SetColumn(_pinIconImage, 2);
        _footerGrid.Children.Add(_pinIconImage);

        _keyBadgeBorder.MinWidth = V15WinTokens.Footer.KeyMinWidth;
        _keyBadgeBorder.Height = V15WinTokens.Footer.KeyHeight;
        _keyBadgeBorder.CornerRadius = new CornerRadius(V15WinTokens.Footer.KeyCornerRadius);
        _keyBadgeBorder.Padding = new Thickness(4, 0, 4, 0);
        _keyBadgeBorder.VerticalAlignment = VerticalAlignment.Center;

        _keyBadgeLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _keyBadgeLabel.FontSize = V15WinTokens.Footer.KeyFontSize;
        _keyBadgeLabel.FontWeight = FontWeights.Medium;
        _keyBadgeLabel.HorizontalAlignment = HorizontalAlignment.Center;
        _keyBadgeLabel.VerticalAlignment = VerticalAlignment.Center;
        Typography.SetNumeralAlignment(_keyBadgeLabel, FontNumeralAlignment.Tabular);
        _keyBadgeBorder.Child = _keyBadgeLabel;
        Grid.SetColumn(_keyBadgeBorder, 3);
        _footerGrid.Children.Add(_keyBadgeBorder);
    }

    private void OnClippedSurfaceSizeChanged(object sender, SizeChangedEventArgs e)
    {
        if (e.NewSize.Width > 1 && e.NewSize.Height > 1)
        {
            var r = V15WinTokens.Card.CornerRadius;
            var clip = new RectangleGeometry(new Rect(0, 0, e.NewSize.Width, e.NewSize.Height), r, r);
            clip.Freeze();
            _clippedSurface.Clip = clip;
        }
    }

    // MARK: Data Binding & Interaction States

    public void Update(LumenClipboardItem nextItem, int slotIndex, bool isDark, bool glowEnabled)
    {
        var themeChanged = (_isDark != isDark) || (_glowEnabled != glowEnabled);
        Item = nextItem;
        Identity = nextItem.GetV15Identity();
        _slotIndex = slotIndex;
        _isDark = isDark;
        _glowEnabled = glowEnabled;

        _kindGlyphImage.Source = V15WinGlyphs.IdentityImage(Identity, isDark);
        _kindLabel.Text = Identity.DisplayName;
        var headBrush = V15WinColor.Brush(isDark ? V15WinTokens.Header.DarkColor : V15WinTokens.Header.LightColor);
        _kindLabel.Foreground = headBrush;
        _timeLabel.Text = nextItem.RelativeTime;
        _timeLabel.Foreground = headBrush;

        var sourceName = V15WinSourceAttribution.GetDisplayName(nextItem);
        _sourceNameLabel.Text = sourceName;
        _sourceNameLabel.Foreground = V15WinColor.Brush(isDark ? V15WinTokens.Footer.SourceDarkColor : V15WinTokens.Footer.SourceLightColor);

        var appIcon = V15WinSourceAttribution.GetSystemIcon(nextItem);
        if (appIcon is not null)
        {
            _sourceIconBox.Background = Brushes.Transparent;
            _sourceIconImage.Width = V15WinTokens.Footer.SourceIconSize;
            _sourceIconImage.Height = V15WinTokens.Footer.SourceIconSize;
            _sourceIconImage.Source = appIcon;
        }
        else
        {
            _sourceIconBox.Background = V15WinColor.Brush(V15WinTokens.Footer.SourceFallbackBackground);
            _sourceIconImage.Width = 11;
            _sourceIconImage.Height = 11;
            _sourceIconImage.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.More, Colors.White, 1.8);
        }

        _pinIconImage.Visibility = nextItem.Pinned ? Visibility.Visible : Visibility.Collapsed;
        UpdateShortcutBadge();

        _closeButton.ConfigureAccessibility(nextItem.DisplayTitle);
        _closeButton.ApplyAppearance(isDark);

        var textPrefix = nextItem.EffectiveText.Length > 64 ? nextItem.EffectiveText[..64] : nextItem.EffectiveText;
        var nextBodyKey = $"{nextItem.Id}:{nextItem.Sha256}:{Identity.GlyphId}:{(isDark ? 1 : 0)}:{textPrefix.GetHashCode(StringComparison.Ordinal)}:{nextItem.SafeFiles.Count}";
        if (themeChanged || !string.Equals(nextBodyKey, _bodyCacheKey, StringComparison.Ordinal))
        {
            _bodyCacheKey = nextBodyKey;
            RebuildBodyContent();
        }

        AutomationProperties.SetName(this, $"{Identity.DisplayName}，{nextItem.DisplayTitle}，来源 {sourceName}，{nextItem.RelativeTime}");
        ApplySurfaceBrushes(forceRefresh: themeChanged);
        ApplyCardAndCloseStates(animated: false, forceSurface: true);
    }

    public void UpdateSlotIndex(int index)
    {
        _slotIndex = index;
        UpdateShortcutBadge();
    }

    public void SetInteractionState(
        bool selected,
        bool near,
        bool hovered,
        bool keyboardCardFocused,
        bool keyboardCloseFocused,
        bool animated)
    {
        var wasSelected = _isSelected;
        var changed = (_isSelected != selected)
            || (_isNear != near)
            || (_isHovered != hovered)
            || (_isKeyboardCardFocused != keyboardCardFocused)
            || (_isKeyboardCloseFocused != keyboardCloseFocused);

        _isSelected = selected;
        _isNear = near;
        _isHovered = hovered;
        _isKeyboardCardFocused = keyboardCardFocused;
        _isKeyboardCloseFocused = keyboardCloseFocused;

        if (changed)
        {
            ApplyCardAndCloseStates(animated, forceSurface: false, becameSelected: selected && !wasSelected);
        }
    }

    public void SetSuppressCloseForMotion(bool suppressed) => _closeButton.SetSuppressed(suppressed);

    /// <summary>
    /// Captures a crisp 96-DPI RenderTargetBitmap of the card surface (excluding the close button)
    /// for real-texture soft dissolution and capture aggregation (§16.3, §18.4).
    /// </summary>
    public BitmapSource? CaptureCardSurfaceSnapshot()
    {
        try
        {
            var w = (int)Math.Round(_cardSurface.ActualWidth > 1 ? _cardSurface.ActualWidth : Width);
            var h = (int)Math.Round(_cardSurface.ActualHeight > 1 ? _cardSurface.ActualHeight : Height);
            if (w <= 2 || h <= 2) return null;

            _cardSurface.Measure(new Size(w, h));
            _cardSurface.Arrange(new Rect(0, 0, w, h));
            _cardSurface.UpdateLayout();

            var rtb = new RenderTargetBitmap(w, h, 96, 96, PixelFormats.Pbgra32);
            rtb.Render(_cardSurface);
            rtb.Freeze();
            return rtb;
        }
        catch
        {
            return null;
        }
    }

    public void PlayPasteConfirmation()
    {
        _closeButton.SetSuppressed(true);
        if (!V15WinMotion.IsEnabled) return;
        var dur = TimeSpan.FromMilliseconds(V15WinTokens.Card.PasteFeedbackDurationMs);
        var ease = new CubicEase { EasingMode = EasingMode.EaseOut };
        _liftTransform.BeginAnimation(TranslateTransform.YProperty, new DoubleAnimation(V15WinTokens.Card.PasteLiftOffsetY, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
        _pasteScale.BeginAnimation(ScaleTransform.ScaleXProperty, new DoubleAnimation(V15WinTokens.Card.PasteLiftScale, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
        _pasteScale.BeginAnimation(ScaleTransform.ScaleYProperty, new DoubleAnimation(V15WinTokens.Card.PasteLiftScale, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
        _liftContainer.BeginAnimation(OpacityProperty, new DoubleAnimation(V15WinTokens.Card.PasteLiftOpacity, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
    }

    public void ResetPasteConfirmation()
    {
        _closeButton.SetSuppressed(false);
        _liftTransform.BeginAnimation(TranslateTransform.YProperty, null);
        _pasteScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        _pasteScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
        _liftContainer.BeginAnimation(OpacityProperty, null);
        _liftTransform.Y = _currentLift;
        _pasteScale.ScaleX = 1.0;
        _pasteScale.ScaleY = 1.0;
        _liftContainer.Opacity = 1.0;
    }

    /// <summary>
    /// Detaches all residual FillBehavior.HoldEnd WPF AnimationClocks once Orbit enters idle sleep,
    /// preserving the exact resting visual frame with zero TimeManager overhead.
    /// </summary>
    public void FreezeCompletedAnimationsForIdle()
    {
        _headerYieldLeaveTimer.Stop();
        var revealAffordance = _isHovered || _isKeyboardCardFocused || _isKeyboardCloseFocused;
        _isHeaderYielded = revealAffordance;

        var targetLift = ResolveLiftTarget();
        _currentLift = targetLift;
        _liftTransform.BeginAnimation(TranslateTransform.YProperty, null);
        _liftTransform.Y = targetLift;

        _pasteScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
        _pasteScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
        _pasteScale.ScaleX = 1.0;
        _pasteScale.ScaleY = 1.0;

        _liftContainer.BeginAnimation(OpacityProperty, null);
        _liftContainer.Opacity = 1.0;

        var showSheen = _glowEnabled && (_isHovered || _isSelected || _isKeyboardCardFocused);
        _specularSheen.BeginAnimation(OpacityProperty, null);
        _specularSheen.Opacity = showSheen ? V15WinTokens.Card.SpecularSheenActiveOpacity : 0.0;

        var showSelectedAfter = _glowEnabled && _isSelected;
        _selectedLightPass.BeginAnimation(OpacityProperty, null);
        _selectedLightPass.Opacity = showSelectedAfter ? V15WinTokens.Card.SelectedLightPassSteadyOpacity : 0.0;

        _headerRightYieldSpacer.BeginAnimation(WidthProperty, null);
        _headerRightYieldSpacer.Width = revealAffordance
            ? V15WinTokens.Header.PaddingRightHover
            : V15WinTokens.Header.PaddingRightDefault;

        _closeButton.FreezeCompletedAnimationsForIdle();
    }

    private double ResolveLiftTarget()
    {
        // Exact CSS cascade priority (`paste-lumen-v15.html` lines 185-188):
        // selected (-7) > hover/focus-within (-5) > near (-2) > default (0)
        if (_isSelected) return V15WinTokens.Card.LiftSelected;
        if (_isHovered || _isKeyboardCardFocused || _isKeyboardCloseFocused) return V15WinTokens.Card.LiftHover;
        if (_isNear) return V15WinTokens.Card.LiftNear;
        return V15WinTokens.Card.LiftDefault;
    }

    private void ApplySurfaceBrushes(bool forceRefresh)
    {
        if (!forceRefresh && _clippedSurface.Background is not null) return;
        if (_isDark)
        {
            _clippedSurface.Background = V15WinColor.CreateLinearGradient(
                V15WinTokens.Card.DarkGradientDegrees,
                V15WinTokens.Card.DarkGradientStart,
                V15WinTokens.Card.DarkGradientEnd);
            _selectedTopGlow.Background = V15WinColor.CreateLinearGradient(
                180.0,
                (0.0, V15WinTokens.Card.DarkSelectedInnerHighlight),
                (0.40, V15WinColor.Hex("#c7e0ff1f")),
                (1.0, V15WinColor.Hex("#c7e0ff00")));
            _selectedInnerRing.BorderBrush = V15WinColor.Brush(V15WinTokens.Card.DarkSelectedInnerRing);
        }
        else
        {
            _clippedSurface.Background = V15WinColor.CreateLinearGradient(
                V15WinTokens.Card.LightGradientDegrees,
                V15WinTokens.Card.LightGradientStart,
                V15WinTokens.Card.LightGradientEnd);
            _selectedTopGlow.Background = V15WinColor.CreateLinearGradient(
                180.0,
                (0.0, V15WinTokens.Card.LightSelectedInnerHighlight),
                (0.40, V15WinColor.Hex("#ffffff44")),
                (1.0, V15WinColor.Hex("#ffffff00")));
            _selectedInnerRing.BorderBrush = V15WinColor.Brush(V15WinTokens.Card.LightSelectedInnerRing);
        }
        UpdateSpecularSheen(new Point(0.5, 0.0));
    }

    private void ApplyCardAndCloseStates(bool animated, bool forceSurface, bool becameSelected = false)
    {
        var revealAffordance = _isHovered || _isKeyboardCardFocused || _isKeyboardCloseFocused;

        // 1. Unified lift in shared coordinate space (320ms cubic-bezier(.2,.9,.25,1.2))
        var targetLift = ResolveLiftTarget();
        if (Math.Abs(targetLift - _currentLift) > 0.01)
        {
            _currentLift = targetLift;
            if (animated && V15WinMotion.IsEnabled)
            {
                _liftTransform.BeginAnimation(
                    TranslateTransform.YProperty,
                    new DoubleAnimation(targetLift, TimeSpan.FromMilliseconds(V15WinTokens.Card.LiftDurationMs))
                    {
                        EasingFunction = V15WinTokens.Card.LiftCurve.CreateEase()
                    },
                    HandoffBehavior.SnapshotAndReplace);
            }
            else
            {
                _liftTransform.BeginAnimation(TranslateTransform.YProperty, null);
                _liftTransform.Y = targetLift;
            }
        }

        // 2. Card border, lightweight zero-shader vertical gradient drop shadow, selected glow halo, specular sheen, lightPass
        if (_isSelected)
        {
            _outerBorderOverlay.BorderBrush = V15WinColor.Brush(_isDark
                ? V15WinTokens.Card.DarkSelectedBorderColor
                : V15WinTokens.Card.LightSelectedBorderColor);
            var selShadow = _isDark ? V15WinTokens.Card.DarkSelectedShadow : V15WinTokens.Card.LightSelectedShadow;
            _shadowHost.Background = V15WinColor.CreateLinearGradient(
                180.0,
                (0.0, Colors.Transparent),
                (0.55, V15WinColor.WithAlphaMultiplier(selShadow.Color, 0.25)),
                (1.0, V15WinColor.WithAlphaMultiplier(selShadow.Color, 0.65)));
            if (_glowEnabled)
            {
                var glowSpec = _isDark ? V15WinTokens.Card.DarkSelectedGlow : V15WinTokens.Card.LightSelectedGlow;
                _selectedGlowHost.BorderBrush = glowSpec.SoftRimBrush(0.75);
                _selectedGlowHost.Opacity = 1.0;
            }
            else
            {
                _selectedGlowHost.Opacity = 0.0;
            }
        }
        else
        {
            _outerBorderOverlay.BorderBrush = V15WinColor.Brush(_isDark
                ? V15WinTokens.Card.DarkBorderColor
                : V15WinTokens.Card.LightBorderColor);
            var idleShadow = _isDark ? V15WinTokens.Card.DarkShadow : V15WinTokens.Card.LightShadow;
            _shadowHost.Background = V15WinColor.CreateLinearGradient(
                180.0,
                (0.0, Colors.Transparent),
                (0.60, V15WinColor.WithAlphaMultiplier(idleShadow.Color, 0.20)),
                (1.0, V15WinColor.WithAlphaMultiplier(idleShadow.Color, 0.55)));
            _selectedGlowHost.Opacity = 0.0;
        }

        var showSheen = _glowEnabled && (_isHovered || _isSelected || _isKeyboardCardFocused);
        var showSelectedAfter = _glowEnabled && _isSelected;
        var sheenTarget = showSheen ? V15WinTokens.Card.SpecularSheenActiveOpacity : 0.0;

        if (animated && V15WinMotion.IsEnabled && !forceSurface)
        {
            _specularSheen.BeginAnimation(OpacityProperty, new DoubleAnimation(sheenTarget, TimeSpan.FromMilliseconds(250)), HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _specularSheen.BeginAnimation(OpacityProperty, null);
            _specularSheen.Opacity = sheenTarget;
        }

        _selectedTopGlow.Opacity = showSelectedAfter ? 0.90 : 0.0;
        _selectedInnerRing.Opacity = showSelectedAfter ? 0.95 : 0.0;

        if (becameSelected && showSelectedAfter && V15WinMotion.IsEnabled)
        {
            // `@keyframes lightPass .85s ease-out both` (0 -> 1.0 @ 40% -> 0.38)
            var kf = new DoubleAnimationUsingKeyFrames();
            kf.KeyFrames.Add(new LinearDoubleKeyFrame(0.0, KeyTime.FromTimeSpan(TimeSpan.Zero)));
            kf.KeyFrames.Add(new SplineDoubleKeyFrame(1.0, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(V15WinTokens.Card.SelectedLightPassDurationMs * 0.40)), new KeySpline(0.0, 0.0, 0.58, 1.0)));
            kf.KeyFrames.Add(new SplineDoubleKeyFrame(V15WinTokens.Card.SelectedLightPassSteadyOpacity, KeyTime.FromTimeSpan(TimeSpan.FromMilliseconds(V15WinTokens.Card.SelectedLightPassDurationMs)), new KeySpline(0.0, 0.0, 0.58, 1.0)));
            _selectedLightPass.BeginAnimation(OpacityProperty, kf, HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _selectedLightPass.BeginAnimation(OpacityProperty, null);
            _selectedLightPass.Opacity = showSelectedAfter ? V15WinTokens.Card.SelectedLightPassSteadyOpacity : 0.0;
        }

        // 3. Header time yield (`padding-right`: 12 <-> 43, 210ms, leave delay 100ms)
        UpdateHeaderTimeYield(revealAffordance, animated);

        // 4. Close affordance reveal + focus-visible ring
        _closeButton.SetKeyboardFocused(_isKeyboardCloseFocused, animated);
        _closeButton.SetRevealed(revealAffordance, animated);

        // 5. Footer shortcut key badge
        UpdateShortcutBadge();
    }

    private void UpdateHeaderTimeYield(bool expanded, bool animated)
    {
        _headerYieldLeaveTimer.Stop();
        var target = expanded ? V15WinTokens.Header.PaddingRightHover : V15WinTokens.Header.PaddingRightDefault;

        if (!animated || !V15WinMotion.IsEnabled)
        {
            _isHeaderYielded = expanded;
            AnimateHeaderRightSpacer(target, animated: false);
            return;
        }

        if (expanded)
        {
            if (_isHeaderYielded) return;
            _isHeaderYielded = true;
            AnimateHeaderRightSpacer(target, animated: true);
        }
        else
        {
            if (!_isHeaderYielded) return;
            // Leave delay 100ms so X hides before time glides back smoothly (§17.1, §19.1)
            _headerYieldLeaveTimer.Start();
        }
    }

    private void AnimateHeaderRightSpacer(double targetWidth, bool animated)
    {
        if (animated && V15WinMotion.IsEnabled)
        {
            _headerRightYieldSpacer.BeginAnimation(
                WidthProperty,
                new DoubleAnimation(targetWidth, TimeSpan.FromMilliseconds(V15WinTokens.Header.YieldDurationMs))
                {
                    EasingFunction = V15WinTokens.Header.YieldCurve.CreateEase()
                },
                HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _headerRightYieldSpacer.BeginAnimation(WidthProperty, null);
            _headerRightYieldSpacer.Width = targetWidth;
        }
    }

    private void UpdateShortcutBadge()
    {
        if (_slotIndex < 0 || _slotIndex >= 9)
        {
            _keyBadgeBorder.Visibility = Visibility.Collapsed;
            return;
        }
        _keyBadgeBorder.Visibility = Visibility.Visible;
        _keyBadgeLabel.Text = (_slotIndex + 1).ToString();

        if (_isSelected)
        {
            _keyBadgeBorder.Background = V15WinColor.Brush(V15WinTokens.Footer.KeySelectedBackground);
            _keyBadgeLabel.Foreground = V15WinColor.Brush(V15WinTokens.Footer.KeySelectedTextColor);
            _keyBadgeBorder.BorderBrush = _glowEnabled
                ? V15WinTokens.Footer.KeySelectedGlow.SoftRimBrush(0.75)
                : Brushes.Transparent;
            _keyBadgeBorder.BorderThickness = _glowEnabled ? new Thickness(1) : new Thickness(0);
        }
        else
        {
            _keyBadgeBorder.Background = V15WinColor.Brush(_isDark ? V15WinTokens.Footer.KeyDarkBackground : V15WinTokens.Footer.KeyLightBackground);
            _keyBadgeLabel.Foreground = V15WinColor.Brush(_isDark ? V15WinTokens.Footer.KeyDarkTextColor : V15WinTokens.Footer.KeyLightTextColor);
            _keyBadgeBorder.BorderBrush = Brushes.Transparent;
            _keyBadgeBorder.BorderThickness = new Thickness(0);
        }
    }

    private void UpdateSpecularSheen(Point normalizedPt)
    {
        if (Math.Abs(normalizedPt.X - _lastSheenPt.X) < 0.06 && Math.Abs(normalizedPt.Y - _lastSheenPt.Y) < 0.06)
        {
            return;
        }
        _lastSheenPt = normalizedPt;
        var sheenColor = _isDark ? V15WinTokens.Card.DarkSpecularSheen : V15WinTokens.Card.LightSpecularSheen;
        var brush = new RadialGradientBrush(sheenColor, Colors.Transparent)
        {
            Center = normalizedPt,
            GradientOrigin = normalizedPt,
            RadiusX = 0.56,
            RadiusY = 0.56
        };
        brush.Freeze();
        _specularSheen.Background = brush;
    }

    // MARK: Pointer Handling (Isolated from Close Button)

    private void OnCardMouseEnter(object sender, MouseEventArgs e)
    {
        HoverChanged?.Invoke(Item.Id, true);
    }

    private void OnCardMouseLeave(object sender, MouseEventArgs e)
    {
        HoverChanged?.Invoke(Item.Id, false);
    }

    private void OnCardMouseMove(object sender, MouseEventArgs e)
    {
        if (_glowEnabled && _clippedSurface.ActualWidth > 1 && _clippedSurface.ActualHeight > 1)
        {
            var pt = e.GetPosition(_clippedSurface);
            UpdateSpecularSheen(new Point(
                Math.Clamp(pt.X / _clippedSurface.ActualWidth, 0.0, 1.0),
                Math.Clamp(pt.Y / _clippedSurface.ActualHeight, 0.0, 1.0)));
        }
        if (!_isHovered)
        {
            HoverChanged?.Invoke(Item.Id, true);
        }
    }

    private void OnCardMouseLeftButtonDown(object sender, MouseButtonEventArgs e)
    {
        if (e.Handled) return;
        _mouseDownViewportPoint = e.GetPosition(Window.GetWindow(this));
    }

    private void OnCardMouseLeftButtonUp(object sender, MouseButtonEventArgs e)
    {
        if (e.Handled) return;
        var start = _mouseDownViewportPoint;
        _mouseDownViewportPoint = null;
        if (!start.HasValue) return;

        var end = e.GetPosition(Window.GetWindow(this));
        var dx = Math.Abs(end.X - start.Value.X);
        var dy = Math.Abs(end.Y - start.Value.Y);
        if (dx <= V15WinTokens.Rail.DragPanThreshold && dy <= V15WinTokens.Rail.DragPanThreshold)
        {
            PasteRequested?.Invoke(Item.Id);
            e.Handled = true;
        }
    }

    private void OnCardMouseRightButtonDown(object sender, MouseButtonEventArgs e)
    {
        ContextMenuRequested?.Invoke(Item.Id, this);
        e.Handled = true;
    }

    // MARK: Content-First Body Builder (§1.1, §18.2, §18.3)

    private void RebuildBodyContent()
    {
        _asyncImageToken++;
        _bodyContainer.Children.Clear();
        _bodyContainer.RowDefinitions.Clear();

        var ink = V15WinColor.Brush(_isDark ? V15WinTokens.Card.DarkInk : V15WinTokens.Card.LightInk);
        var secondaryInk = V15WinColor.Brush(_isDark ? V15WinTokens.Card.DarkSecondaryInk : V15WinTokens.Card.LightSecondaryInk);

        switch (Identity.Family)
        {
            case V15WinContentFamily.Text:
                BuildTextBody(Item.EffectiveText, ink);
                break;

            case V15WinContentFamily.Code:
                BuildCodeBody(Item.DisplayTitle, Item.EffectiveText, Identity.Language ?? "unknown", ink);
                break;

            case V15WinContentFamily.Color:
            {
                var raw = Item.EffectiveText.Trim();
                var swatch = V15WinColor.TryParseAnyColor(raw, out var parsed) ? parsed : V15WinColor.Hex("#7898e8");
                BuildColorSwatchBody(swatch, raw.ToUpperInvariant(), Item.DisplayTitle, ink);
                break;
            }
            case V15WinContentFamily.Image:
                BuildImageBody(Item.DisplayTitle, ink);
                break;

            case V15WinContentFamily.Link:
                BuildLinkBody(Item.EffectiveText.Trim(), ink, secondaryInk);
                break;

            case V15WinContentFamily.Document:
                BuildDocumentBody(Item.DisplayTitle, ink);
                break;

            case V15WinContentFamily.Audio:
                BuildMediaBody(Item.DisplayTitle, isVideo: false, isMusicGroup: false, ink);
                break;

            case V15WinContentFamily.Video:
                BuildMediaBody(Item.DisplayTitle, isVideo: true, isMusicGroup: false, ink);
                break;

            case V15WinContentFamily.Collection:
                if (Identity.GlyphId == "musicgroup")
                {
                    BuildMediaBody(Item.DisplayTitle, isVideo: false, isMusicGroup: true, ink);
                }
                else
                {
                    BuildFileCollectionBody(Item.DisplayTitle, Item.SafeFiles, ink, secondaryInk);
                }
                break;

            default:
                if (Item.SafeFiles.Count > 1)
                {
                    BuildFileCollectionBody(Item.DisplayTitle, Item.SafeFiles, ink, secondaryInk);
                }
                else
                {
                    BuildSemanticTileBody(Item.DisplayTitle, ink);
                }
                break;
        }
    }

    private static TextBlock MakeTitleLabel(string text, Brush ink, bool twoLines = false)
    {
        return new TextBlock
        {
            Text = text,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = V15WinTokens.Body.TitleFontSize,
            FontWeight = FontWeights.SemiBold,
            Foreground = ink,
            LineHeight = V15WinTokens.Body.TitleLineHeight,
            LineStackingStrategy = LineStackingStrategy.BlockLineHeight,
            TextTrimming = TextTrimming.CharacterEllipsis,
            TextWrapping = twoLines ? TextWrapping.Wrap : TextWrapping.NoWrap,
            MaxHeight = twoLines ? V15WinTokens.Body.TitleLineHeight * 2.05 : V15WinTokens.Body.TitleLineHeight * 1.15
        };
    }

    private void BuildTextBody(string text, Brush ink)
    {
        var tb = new TextBlock
        {
            Text = text,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = V15WinTokens.Body.TextFontSize,
            Foreground = ink,
            LineHeight = V15WinTokens.Body.TextLineHeight,
            LineStackingStrategy = LineStackingStrategy.BlockLineHeight,
            TextWrapping = TextWrapping.Wrap,
            TextTrimming = TextTrimming.CharacterEllipsis,
            MaxHeight = V15WinTokens.Body.TextLineHeight * V15WinTokens.Body.TextMaxLines + 2,
            VerticalAlignment = VerticalAlignment.Top
        };
        _bodyContainer.Children.Add(tb);
    }

    private void BuildCodeBody(string title, string code, string language, Brush ink)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var titleLabel = MakeTitleLabel(title, ink);
        titleLabel.Margin = new Thickness(0, 0, 0, V15WinTokens.Body.Gap);
        Grid.SetRow(titleLabel, 0);
        _bodyContainer.Children.Add(titleLabel);

        var codeBox = new Border
        {
            Background = V15WinColor.Brush(V15WinTokens.Body.CodeBackground),
            CornerRadius = new CornerRadius(V15WinTokens.Body.CodeCornerRadius),
            Padding = new Thickness(V15WinTokens.Body.CodePadding),
            ClipToBounds = true
        };

        var codeText = new TextBlock
        {
            FontFamily = V15WinTokens.Typography.MonoFont,
            FontSize = V15WinTokens.Body.CodeFontSize,
            LineHeight = V15WinTokens.Body.CodeLineHeight,
            LineStackingStrategy = LineStackingStrategy.BlockLineHeight,
            TextWrapping = TextWrapping.NoWrap,
            TextTrimming = TextTrimming.CharacterEllipsis
        };
        // §18.3: disable programming ligatures
        Typography.SetStandardLigatures(codeText, false);
        Typography.SetContextualLigatures(codeText, false);
        V15WinOrbitCodeHighlighter.PopulateInlines(codeText, code, language);
        codeBox.Child = codeText;

        Grid.SetRow(codeBox, 1);
        _bodyContainer.Children.Add(codeBox);
    }

    private void BuildColorSwatchBody(Color swatch, string hexLabel, string title, Brush ink)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var fgColor = V15WinColor.RelativeLuminance(swatch) > 0.62
            ? V15WinColor.Hex("#1d2b40")
            : Colors.White;

        var swatchGrid = new Grid();
        var hexText = new TextBlock
        {
            Text = hexLabel,
            FontFamily = V15WinTokens.Typography.MonoFont,
            FontSize = V15WinTokens.Body.SwatchFontSize,
            FontWeight = FontWeights.SemiBold,
            Foreground = V15WinColor.Brush(fgColor),
            HorizontalAlignment = HorizontalAlignment.Left,
            VerticalAlignment = VerticalAlignment.Bottom,
            Margin = new Thickness(11, 0, 0, 10)
        };
        var badgeText = new TextBlock
        {
            Text = "HEX",
            FontFamily = V15WinTokens.Typography.MonoFont,
            FontSize = V15WinTokens.Body.SwatchBadgeFontSize,
            FontWeight = FontWeights.Medium,
            Foreground = V15WinColor.Brush(V15WinColor.WithAlpha(fgColor, 0.70)),
            HorizontalAlignment = HorizontalAlignment.Right,
            VerticalAlignment = VerticalAlignment.Bottom,
            Margin = new Thickness(0, 0, 11, 11)
        };
        swatchGrid.Children.Add(hexText);
        swatchGrid.Children.Add(badgeText);

        var swatchBorder = new Border
        {
            Background = V15WinColor.Brush(swatch),
            CornerRadius = new CornerRadius(V15WinTokens.Body.VisualCornerRadius),
            ClipToBounds = true,
            Margin = new Thickness(0, 0, 0, V15WinTokens.Body.Gap),
            Child = swatchGrid
        };
        Grid.SetRow(swatchBorder, 0);
        _bodyContainer.Children.Add(swatchBorder);

        var titleLabel = MakeTitleLabel(title, ink);
        Grid.SetRow(titleLabel, 1);
        _bodyContainer.Children.Add(titleLabel);
    }

    private void BuildImageBody(string title, Brush ink)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var visualGrid = new Grid();
        var imgView = new Image
        {
            Stretch = Stretch.UniformToFill,
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Center
        };
        RenderOptions.SetBitmapScalingMode(imgView, BitmapScalingMode.HighQuality);

        var fallbackGlyph = new Image
        {
            Width = V15WinTokens.Body.VisualTileGlyphSize,
            Height = V15WinTokens.Body.VisualTileGlyphSize,
            Source = V15WinGlyphs.IdentityImage(Identity, _isDark),
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Center
        };

        visualGrid.Children.Add(imgView);
        visualGrid.Children.Add(fallbackGlyph);

        var well = new Border
        {
            Background = V15WinColor.Brush(_isDark ? V15WinTokens.Body.PaperWellDarkBackground : V15WinTokens.Body.PaperWellLightBackground),
            CornerRadius = new CornerRadius(V15WinTokens.Body.VisualCornerRadius),
            ClipToBounds = true,
            Margin = new Thickness(0, 0, 0, V15WinTokens.Body.Gap),
            Child = visualGrid
        };
        well.SizeChanged += (_, e) =>
        {
            if (e.NewSize.Width > 1 && e.NewSize.Height > 1)
            {
                var c = new RectangleGeometry(new Rect(0, 0, e.NewSize.Width, e.NewSize.Height), V15WinTokens.Body.VisualCornerRadius, V15WinTokens.Body.VisualCornerRadius);
                c.Freeze();
                well.Clip = c;
            }
        };
        Grid.SetRow(well, 0);
        _bodyContainer.Children.Add(well);

        var titleLabel = MakeTitleLabel(title, ink);
        Grid.SetRow(titleLabel, 1);
        _bodyContainer.Children.Add(titleLabel);

        void ApplyImage(BitmapSource bmp)
        {
            imgView.Source = bmp;
            fallbackGlyph.Visibility = Visibility.Collapsed;
        }

        var cacheKey = $"clip:{Item.Id}";
        if (LumenPreviewCache.Shared.GetImage(cacheKey) is { } cached)
        {
            ApplyImage(cached);
        }
        else if (Item.DecodeThumbnailImage() is { } thumb)
        {
            LumenPreviewCache.Shared.StoreImage(thumb, cacheKey);
            ApplyImage(thumb);
        }
        else if (Item.PrimaryFilePath is { } path && File.Exists(path) && LumenFormatters.DecodeBitmapImageFromFile(path, decodePixelWidth: 440) is { } fileImg)
        {
            LumenPreviewCache.Shared.StoreImage(fileImg, cacheKey);
            ApplyImage(fileImg);
        }
        else if (string.Equals(Item.Kind, "image", StringComparison.OrdinalIgnoreCase))
        {
            var token = _asyncImageToken;
            var targetId = Item.Id;
            _ = FetchImageAsync(targetId, cacheKey, token, ApplyImage);
        }
    }

    private async System.Threading.Tasks.Task FetchImageAsync(string targetId, string cacheKey, int token, Action<BitmapSource> apply)
    {
        try
        {
            var (data, _) = await LumenClipboardStore.Shared.Api.FetchItemContentAsync(targetId, retriesRemaining: 1).ConfigureAwait(false);
            var decoded = LumenFormatters.DecodeBitmapImage(data, decodePixelWidth: 440);
            if (decoded is null) return;
            LumenWpfHost.RunOnUi(() =>
            {
                if (_asyncImageToken != token || !string.Equals(Item.Id, targetId, StringComparison.Ordinal)) return;
                LumenPreviewCache.Shared.StoreImage(decoded, cacheKey);
                apply(decoded);
            });
        }
        catch { }
    }

    private void BuildLinkBody(string rawUrl, Brush ink, Brush secondaryInk)
    {
        Uri.TryCreate(rawUrl, UriKind.Absolute, out var parsed);
        var host = (parsed?.Host ?? rawUrl);
        if (host.StartsWith("www.", StringComparison.OrdinalIgnoreCase)) host = host[4..];
        var firstSeg = host.Split('.', StringSplitOptions.RemoveEmptyEntries).FirstOrDefault() ?? "URL";
        var markText = firstSeg.Length > 0
            ? char.ToUpperInvariant(firstSeg[0]) + firstSeg[1..]
            : "URL";
        var pathSummary = parsed is not null
            ? (parsed.AbsolutePath == "/" ? rawUrl : host + parsed.AbsolutePath)
            : rawUrl;

        var stack = new StackPanel { Orientation = Orientation.Vertical, Margin = new Thickness(0, 2, 0, 0) };

        var markRow = new StackPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 0, 0, 4) };
        markRow.Children.Add(new TextBlock
        {
            Text = markText,
            FontFamily = V15WinTokens.Typography.DisplayFont,
            FontSize = V15WinTokens.Body.LinkMarkFontSize,
            FontWeight = FontWeights.Bold,
            Foreground = ink,
            TextTrimming = TextTrimming.CharacterEllipsis,
            MaxWidth = 150,
            VerticalAlignment = VerticalAlignment.Center
        });
        var extColor = V15WinColor.WithAlpha(_isDark ? V15WinTokens.Card.DarkInk : V15WinTokens.Card.LightInk, 0.45);
        markRow.Children.Add(new Image
        {
            Width = 16,
            Height = 16,
            Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.External, extColor),
            Margin = new Thickness(6, 0, 0, 0),
            VerticalAlignment = VerticalAlignment.Center
        });
        stack.Children.Add(markRow);

        var titleLabel = MakeTitleLabel(Item.DisplayTitle, ink, twoLines: true);
        titleLabel.Margin = new Thickness(0, 0, 0, 4);
        stack.Children.Add(titleLabel);

        stack.Children.Add(new TextBlock
        {
            Text = host,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = V15WinTokens.Body.LinkDomainFontSize,
            Foreground = secondaryInk,
            Opacity = 0.75,
            TextTrimming = TextTrimming.CharacterEllipsis,
            Margin = new Thickness(0, 0, 0, 4)
        });

        stack.Children.Add(new TextBlock
        {
            Text = pathSummary,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = V15WinTokens.Body.LinkDescFontSize,
            Foreground = secondaryInk,
            Opacity = 0.72,
            TextWrapping = TextWrapping.Wrap,
            TextTrimming = TextTrimming.CharacterEllipsis,
            MaxHeight = 52
        });

        _bodyContainer.Children.Add(stack);
    }

    private void BuildDocumentBody(string title, Brush ink)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var well = new Border
        {
            Background = V15WinColor.Brush(_isDark ? V15WinTokens.Body.PaperWellDarkBackground : V15WinTokens.Body.PaperWellLightBackground),
            CornerRadius = new CornerRadius(V15WinTokens.Body.VisualCornerRadius),
            Margin = new Thickness(0, 0, 0, V15WinTokens.Body.Gap),
            Child = new Image
            {
                Width = V15WinTokens.Body.VisualTileGlyphSize,
                Height = V15WinTokens.Body.VisualTileGlyphSize,
                Source = V15WinGlyphs.IdentityImage(Identity, _isDark),
                HorizontalAlignment = HorizontalAlignment.Center,
                VerticalAlignment = VerticalAlignment.Center
            }
        };
        Grid.SetRow(well, 0);
        _bodyContainer.Children.Add(well);

        var titleLabel = MakeTitleLabel(title, ink);
        Grid.SetRow(titleLabel, 1);
        _bodyContainer.Children.Add(titleLabel);
    }

    private void BuildMediaBody(string title, bool isVideo, bool isMusicGroup, Brush ink)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var bg = isVideo
            ? V15WinColor.CreateLinearGradient(135.0, V15WinColor.Hex("#1b2a42"), V15WinColor.Hex("#2c4161"))
            : V15WinColor.CreateLinearGradient(135.0, V15WinColor.Hex("#9baed544"), V15WinColor.Hex("#b9a9d944"));

        var visualGrid = new Grid();
        if (isMusicGroup)
        {
            // `.v10covers`: 3-card tilted cover fan (-8°, 0°, +7°)
            Color[] colors = { V15WinColor.Hex("#6a7ec4"), V15WinColor.Hex("#8a65bd"), V15WinColor.Hex("#5f92b5") };
            double[] angles = { -8.0, 0.0, 7.0 };
            double[] xOff = { -26.0, 0.0, 26.0 };
            double[] yOff = { 3.0, -5.0, 3.0 };
            var audioId = V15WinContentIdentityRegistry.Shared.ResolveForCategory(V15WinLogicalCategory.Audio);

            for (var idx = 0; idx < 3; idx++)
            {
                var tg = new TransformGroup();
                tg.Children.Add(new RotateTransform(angles[idx]));
                tg.Children.Add(new TranslateTransform(xOff[idx], yOff[idx]));

                var tile = new Border
                {
                    Width = 46,
                    Height = 46,
                    CornerRadius = new CornerRadius(7),
                    Background = V15WinColor.Brush(colors[idx]),
                    HorizontalAlignment = HorizontalAlignment.Center,
                    VerticalAlignment = VerticalAlignment.Center,
                    RenderTransformOrigin = new Point(0.5, 0.5),
                    RenderTransform = tg,
                    Child = new Image
                    {
                        Width = 20,
                        Height = 20,
                        Source = V15WinGlyphs.IdentityImage(audioId, isDark: true, overrideColor: Colors.White),
                        HorizontalAlignment = HorizontalAlignment.Center,
                        VerticalAlignment = VerticalAlignment.Center
                    }
                };
                Panel.SetZIndex(tile, idx == 1 ? 2 : 1);
                visualGrid.Children.Add(tile);
            }
        }
        else if (isVideo)
        {
            var badge = new Border
            {
                Width = V15WinTokens.Body.VideoPlayBadgeSize,
                Height = V15WinTokens.Body.VideoPlayBadgeSize,
                CornerRadius = new CornerRadius(V15WinTokens.Body.VideoPlayBadgeSize * 0.5),
                Background = V15WinColor.Brush(V15WinTokens.Body.VideoPlayBadgeBackground),
                HorizontalAlignment = HorizontalAlignment.Center,
                VerticalAlignment = VerticalAlignment.Center,
                Child = new Image
                {
                    Width = 16,
                    Height = 16,
                    Margin = new Thickness(1, 0, 0, 0),
                    Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Play, Colors.White),
                    HorizontalAlignment = HorizontalAlignment.Center,
                    VerticalAlignment = VerticalAlignment.Center
                }
            };
            visualGrid.Children.Add(badge);
        }
        else
        {
            visualGrid.Children.Add(new Image
            {
                Width = V15WinTokens.Body.VisualTileGlyphSize,
                Height = V15WinTokens.Body.VisualTileGlyphSize,
                Source = V15WinGlyphs.IdentityImage(Identity, _isDark),
                HorizontalAlignment = HorizontalAlignment.Center,
                VerticalAlignment = VerticalAlignment.Center
            });
        }

        var visualBorder = new Border
        {
            Background = bg,
            CornerRadius = new CornerRadius(V15WinTokens.Body.VisualCornerRadius),
            ClipToBounds = true,
            Margin = new Thickness(0, 0, 0, V15WinTokens.Body.Gap),
            Child = visualGrid
        };
        Grid.SetRow(visualBorder, 0);
        _bodyContainer.Children.Add(visualBorder);

        var titleLabel = MakeTitleLabel(title, ink);
        Grid.SetRow(titleLabel, 1);
        _bodyContainer.Children.Add(titleLabel);
    }

    private void BuildFileCollectionBody(string title, IReadOnlyList<string> files, Brush ink, Brush secondaryInk)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var titleLabel = MakeTitleLabel(title, ink);
        titleLabel.Margin = new Thickness(0, 0, 0, 7);
        Grid.SetRow(titleLabel, 0);
        _bodyContainer.Children.Add(titleLabel);

        var list = new StackPanel { Orientation = Orientation.Vertical };
        foreach (var path in files.Take(4))
        {
            var memberId = V15WinContentIdentityRegistry.Shared.ResolveFilePath(path);
            var row = new Grid { Margin = new Thickness(0, 0, 0, 5) };
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

            var icon = new Image
            {
                Width = 13,
                Height = 13,
                Source = V15WinGlyphs.IdentityImage(memberId, _isDark),
                Margin = new Thickness(0, 0, 5, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
            Grid.SetColumn(icon, 0);
            row.Children.Add(icon);

            var fileName = System.IO.Path.GetFileName(path);
            if (string.IsNullOrEmpty(fileName)) fileName = path;
            var name = new TextBlock
            {
                Text = fileName,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 10.5,
                Foreground = secondaryInk,
                TextTrimming = TextTrimming.CharacterEllipsis,
                VerticalAlignment = VerticalAlignment.Center
            };
            Grid.SetColumn(name, 1);
            row.Children.Add(name);

            list.Children.Add(row);
        }

        if (files.Count > 4)
        {
            list.Children.Add(new TextBlock
            {
                Text = $"共 {files.Count} 项",
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 10.0,
                FontWeight = FontWeights.Medium,
                Foreground = secondaryInk,
                Opacity = 0.75
            });
        }

        Grid.SetRow(list, 1);
        _bodyContainer.Children.Add(list);
    }

    private void BuildSemanticTileBody(string title, Brush ink)
    {
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        _bodyContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        var titleLabel = MakeTitleLabel(title, ink);
        titleLabel.Margin = new Thickness(0, 0, 0, V15WinTokens.Body.Gap);
        Grid.SetRow(titleLabel, 0);
        _bodyContainer.Children.Add(titleLabel);

        var well = new Border
        {
            Background = V15WinColor.Brush(_isDark ? V15WinTokens.Body.PaperWellDarkBackground : V15WinTokens.Body.PaperWellLightBackground),
            CornerRadius = new CornerRadius(V15WinTokens.Body.VisualCornerRadius),
            Child = new Image
            {
                Width = V15WinTokens.Body.VisualTileGlyphSize,
                Height = V15WinTokens.Body.VisualTileGlyphSize,
                Source = V15WinGlyphs.IdentityImage(Identity, _isDark),
                HorizontalAlignment = HorizontalAlignment.Center,
                VerticalAlignment = VerticalAlignment.Center
            }
        };
        Grid.SetRow(well, 1);
        _bodyContainer.Children.Add(well);
    }
}
