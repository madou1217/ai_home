using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Shapes;
using System.Windows.Threading;

namespace AihLumenClipboard.V15;

// MARK: - External Click-Through Category Bubble Window (.type-bubble)

/// <summary>
/// Non-activating click-through floating pill anchored above the leftmost Orbit window's
/// 38 DIP Optical Dots column so hover labels NEVER spill onto Orbit cards (§3.2, A05/A22/A23).
/// Exact styling from docs/architecture/lumen-v15-exact-tokens.md `.type-bubble`.
/// </summary>
public sealed class V15WinOpticalDotBubbleWindow : Window
{
    private const int WS_EX_TRANSPARENT = 0x00000020;
    private const double ShadowMargin = 18.0;

    private readonly Grid _hostGrid = new();
    private readonly Border _pillBorder = new();
    private readonly TextBlock _label = new();
    private readonly TranslateTransform _slideTransform = new();

    private bool _isDark;
    private bool _isShown;
    private bool _allowRealClose;

    public V15WinOpticalDotBubbleWindow()
    {
        Title = "Lumen Category Indicator";
        WindowStyle = WindowStyle.None;
        AllowsTransparency = true;
        ResizeMode = ResizeMode.NoResize;
        Topmost = true;
        ShowInTaskbar = false;
        ShowActivated = false;
        Focusable = false;
        IsHitTestVisible = false;
        WindowStartupLocation = WindowStartupLocation.Manual;
        Background = Brushes.Transparent;
        SizeToContent = SizeToContent.WidthAndHeight;

        _label.FontFamily = V15WinTokens.Typography.UiFont;
        _label.FontSize = V15WinTokens.Dots.BubbleFontSize;
        _label.FontWeight = FontWeights.Medium;
        _label.VerticalAlignment = VerticalAlignment.Center;
        _label.TextTrimming = TextTrimming.CharacterEllipsis;
        Typography.SetNumeralAlignment(_label, FontNumeralAlignment.Tabular);

        _pillBorder.CornerRadius = new CornerRadius(V15WinTokens.Dots.BubbleCornerRadius);
        _pillBorder.Padding = new Thickness(
            V15WinTokens.Dots.BubblePaddingHorizontal,
            V15WinTokens.Dots.BubblePaddingVertical,
            V15WinTokens.Dots.BubblePaddingHorizontal,
            V15WinTokens.Dots.BubblePaddingVertical);
        _pillBorder.Margin = new Thickness(ShadowMargin);
        _pillBorder.BorderThickness = new Thickness(1);
        _pillBorder.BorderBrush = V15WinTokens.Dots.BubbleShadow.SoftRimBrush(0.65);
        _pillBorder.Child = _label;

        _hostGrid.RenderTransform = _slideTransform;
        _hostGrid.Children.Add(_pillBorder);
        Content = _hostGrid;

        SourceInitialized += OnSourceInitialized;
        Closing += (_, e) =>
        {
            if (!_allowRealClose)
            {
                e.Cancel = true;
                HideImmediate();
            }
        };

        LumenWpfHost.AttachWindowInterop(this);
        ApplyAppearance(V15WinMotion.IsDarkTheme);
    }

    private void OnSourceInitialized(object? sender, EventArgs e)
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == IntPtr.Zero) return;
        LumenWin32.ApplyNonActivatingToolWindowStyle(hwnd);
        MakeClickThrough(hwnd);
        if (HwndSource.FromHwnd(hwnd) is { } src)
        {
            src.AddHook(WndProc);
        }
    }

    private static IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
    {
        if (msg == LumenWin32.WM_MOUSEACTIVATE)
        {
            handled = true;
            return new IntPtr(LumenWin32.MA_NOACTIVATE);
        }
        return IntPtr.Zero;
    }

    private static void MakeClickThrough(IntPtr hwnd)
    {
        var ex = GetWindowLongPtrSafe(hwnd, LumenWin32.GWL_EXSTYLE).ToInt64();
        ex |= LumenWin32.WS_EX_NOACTIVATE | LumenWin32.WS_EX_TOOLWINDOW | WS_EX_TRANSPARENT;
        SetWindowLongPtrSafe(hwnd, LumenWin32.GWL_EXSTYLE, new IntPtr(ex));
    }

    public void ApplyAppearance(bool isDark)
    {
        _isDark = isDark;
        if (isDark)
        {
            _pillBorder.Background = V15WinColor.Brush(V15WinTokens.Dots.BubbleDarkBackground);
            _pillBorder.BorderThickness = new Thickness(1);
            _pillBorder.BorderBrush = V15WinColor.Brush(V15WinTokens.Dots.BubbleDarkBorderColor);
            _label.Foreground = V15WinColor.Brush(V15WinTokens.Dots.BubbleDarkTextColor);
        }
        else
        {
            _pillBorder.Background = V15WinColor.Brush(V15WinTokens.Dots.BubbleLightBackground);
            _pillBorder.BorderThickness = new Thickness(0);
            _pillBorder.BorderBrush = Brushes.Transparent;
            _label.Foreground = V15WinColor.Brush(V15WinTokens.Dots.BubbleLightTextColor);
        }
    }

    public void ShowAt(string text, LumenWin32.RECT panelBoundsPx, LumenWin32.RECT workAreaPx, double scaleX, double scaleY)
    {
        _label.Text = text;
        _hostGrid.Measure(new Size(double.PositiveInfinity, double.PositiveInfinity));
        var desired = _hostGrid.DesiredSize;
        var winWDip = Math.Max(48.0, Math.Ceiling(desired.Width));
        var winHDip = Math.Max(40.0, Math.Ceiling(desired.Height));
        var pillHDip = Math.Max(20.0, winHDip - ShadowMargin * 2.0);

        var sx = scaleX > 0 ? scaleX : 1.0;
        var sy = scaleY > 0 ? scaleY : 1.0;
        var shadowPxX = (int)Math.Round(ShadowMargin * sx);
        var shadowPxY = (int)Math.Round(ShadowMargin * sy);
        var winWPx = Math.Max(1, (int)Math.Round(winWDip * sx));
        var winHPx = Math.Max(1, (int)Math.Round(winHDip * sy));
        var pillHPx = Math.Max(1, (int)Math.Round(pillHDip * sy));

        // Anchor directly above the leftmost Orbit shelf's 38 DIP dots column in physical screen pixels (Per-Monitor V2 DPI safe)
        var targetLeftPx = panelBoundsPx.Left + (int)Math.Round(6.0 * sx) - shadowPxX;
        var targetTopPx = panelBoundsPx.Top - pillHPx - (int)Math.Round(6.0 * sy) - shadowPxY;

        var minLeftPx = workAreaPx.Left - shadowPxX + (int)Math.Round(4.0 * sx);
        var maxLeftPx = Math.Max(minLeftPx, workAreaPx.Right - winWPx + shadowPxX - (int)Math.Round(4.0 * sx));
        targetLeftPx = Math.Clamp(targetLeftPx, minLeftPx, maxLeftPx);
        targetTopPx = Math.Max(workAreaPx.Top - shadowPxY + (int)Math.Round(4.0 * sy), targetTopPx);

        var wasShown = _isShown && IsVisible;
        _isShown = true;

        if (!wasShown)
        {
            _hostGrid.BeginAnimation(OpacityProperty, null);
            _slideTransform.BeginAnimation(TranslateTransform.XProperty, null);
            _hostGrid.Opacity = V15WinMotion.IsEnabled ? 0.0 : 1.0;
            _slideTransform.X = V15WinMotion.IsEnabled ? -5.0 : 0.0;
            Left = targetLeftPx / sx;
            Top = targetTopPx / sy;
            Show();
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd != IntPtr.Zero)
            {
                MakeClickThrough(hwnd);
                LumenWin32.SetBoundsPhysicalPx(hwnd, targetLeftPx, targetTopPx, winWPx, winHPx, topmost: true, noActivate: true);
            }

            if (V15WinMotion.IsEnabled)
            {
                _hostGrid.BeginAnimation(OpacityProperty, new DoubleAnimation(1.0, TimeSpan.FromMilliseconds(V15WinTokens.Dots.BubbleOpacityDurationMs))
                {
                    EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
                });
                _slideTransform.BeginAnimation(TranslateTransform.XProperty, new DoubleAnimation(-5.0, 0.0, TimeSpan.FromMilliseconds(V15WinTokens.Dots.BubbleTransformDurationMs))
                {
                    EasingFunction = V15WinTokens.Dots.BubbleTransformCurve.CreateEase()
                });
            }
        }
        else
        {
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd != IntPtr.Zero)
            {
                LumenWin32.SetBoundsPhysicalPx(hwnd, targetLeftPx, targetTopPx, winWPx, winHPx, topmost: true, noActivate: true);
            }
            _hostGrid.BeginAnimation(OpacityProperty, null);
            _hostGrid.Opacity = 1.0;
            _slideTransform.X = 0.0;
        }
    }

    public void HideBubble(bool immediate = false)
    {
        if (!_isShown && !IsVisible) return;
        _isShown = false;
        if (immediate || !V15WinMotion.IsEnabled)
        {
            HideImmediate();
            return;
        }
        var fade = new DoubleAnimation(0.0, TimeSpan.FromMilliseconds(V15WinTokens.Dots.BubbleOpacityDurationMs))
        {
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
        };
        fade.Completed += (_, _) =>
        {
            if (!_isShown) Hide();
        };
        _hostGrid.BeginAnimation(OpacityProperty, fade);
    }

    private void HideImmediate()
    {
        _hostGrid.BeginAnimation(OpacityProperty, null);
        _hostGrid.Opacity = 0.0;
        Hide();
    }

    public void Teardown()
    {
        _isShown = false;
        _allowRealClose = true;
        try { Close(); } catch { }
    }

    private static IntPtr GetWindowLongPtrSafe(IntPtr hWnd, int nIndex)
        => IntPtr.Size == 8 ? GetWindowLongPtr64(hWnd, nIndex) : new IntPtr(GetWindowLong32(hWnd, nIndex));

    private static IntPtr SetWindowLongPtrSafe(IntPtr hWnd, int nIndex, IntPtr dwNewLong)
        => IntPtr.Size == 8 ? SetWindowLongPtr64(hWnd, nIndex, dwNewLong) : new IntPtr(SetWindowLong32(hWnd, nIndex, dwNewLong.ToInt32()));

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW", SetLastError = true)]
    private static extern int GetWindowLong32(IntPtr hWnd, int nIndex);

    [DllImport("user32.dll", EntryPoint = "GetWindowLongPtrW", SetLastError = true)]
    private static extern IntPtr GetWindowLongPtr64(IntPtr hWnd, int nIndex);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongW", SetLastError = true)]
    private static extern int SetWindowLong32(IntPtr hWnd, int nIndex, int dwNewLong);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongPtrW", SetLastError = true)]
    private static extern IntPtr SetWindowLongPtr64(IntPtr hWnd, int nIndex, IntPtr dwNewLong);
}

// MARK: - Single Optical Dot Cell (.type-dot)

internal sealed class V15WinOpticalDotCell : Grid
{
    public V15WinLogicalCategory Category { get; }
    public int CategoryIndex { get; }

    private readonly Border _focusRing = new();
    private readonly Ellipse _dot = new();
    private readonly ScaleTransform _dotScale = new(1.0, 1.0);

    private bool _isVisibleInWindow = true;
    private bool _isActive;
    private bool _isEmpty;
    private bool _isEdge;
    private bool _isAwake;
    private bool _isHovered;
    private bool _isPressed;
    private bool _isKeyboardFocused;
    private bool _isDark;
    private bool _glowEnabled = true;

    public event Action<int>? HoverEntered;
    public event Action<V15WinLogicalCategory>? Clicked;

    public V15WinOpticalDotCell(V15WinLogicalCategory category, int index)
    {
        Category = category;
        CategoryIndex = index;
        Width = V15WinTokens.Dots.ColumnWidth;
        Height = V15WinTokens.Dots.StepHeight;
        Background = Brushes.Transparent;
        Cursor = Cursors.Hand;

        _focusRing.Margin = new Thickness(6, 4, 6, 4);
        _focusRing.CornerRadius = new CornerRadius(9);
        _focusRing.BorderThickness = new Thickness(1);
        _focusRing.BorderBrush = V15WinColor.Brush("#ffffff99");
        _focusRing.Opacity = 0.0;
        _focusRing.IsHitTestVisible = false;
        Children.Add(_focusRing);

        // Sole optical indicator: 5×5 circle (zero halo rings, zero ripples, zero spines per §3.2)
        _dot.Width = V15WinTokens.Dots.DotDiameter;
        _dot.Height = V15WinTokens.Dots.DotDiameter;
        _dot.HorizontalAlignment = HorizontalAlignment.Center;
        _dot.VerticalAlignment = VerticalAlignment.Center;
        _dot.RenderTransformOrigin = new Point(0.5, 0.5);
        _dot.RenderTransform = _dotScale;
        _dot.IsHitTestVisible = false;
        Children.Add(_dot);

        MouseEnter += OnMouseEnter;
        MouseLeave += OnMouseLeave;
        MouseLeftButtonDown += OnMouseLeftButtonDown;
        MouseLeftButtonUp += OnMouseLeftButtonUp;
    }

    private void OnMouseEnter(object sender, MouseEventArgs e)
    {
        if (!_isVisibleInWindow) return;
        _isHovered = true;
        ApplyVisualState(animated: true);
        HoverEntered?.Invoke(CategoryIndex);
    }

    private void OnMouseLeave(object sender, MouseEventArgs e)
    {
        _isHovered = false;
        _isPressed = false;
        ApplyVisualState(animated: true);
    }

    private void OnMouseLeftButtonDown(object sender, MouseButtonEventArgs e)
    {
        if (!_isVisibleInWindow) return;
        _isPressed = true;
        ApplyVisualState(animated: true);
        e.Handled = true;
    }

    private void OnMouseLeftButtonUp(object sender, MouseButtonEventArgs e)
    {
        var wasPressed = _isPressed;
        _isPressed = false;
        ApplyVisualState(animated: true);
        if (_isVisibleInWindow && wasPressed)
        {
            Clicked?.Invoke(Category);
        }
        e.Handled = true;
    }

    public void Configure(
        bool visibleInWindow,
        bool active,
        bool empty,
        bool edge,
        bool awake,
        bool keyboardFocused,
        int count,
        bool isDark,
        bool glowEnabled,
        bool animated)
    {
        _isVisibleInWindow = visibleInWindow;
        _isActive = active;
        _isEmpty = empty;
        _isEdge = edge;
        _isAwake = awake;
        _isKeyboardFocused = keyboardFocused;
        _isDark = isDark;
        _glowEnabled = glowEnabled;

        IsHitTestVisible = visibleInWindow;
        if (!visibleInWindow)
        {
            _isHovered = false;
            _isPressed = false;
        }

        AutomationProperties.SetName(this, $"{Category.GetLabel()} · {count} 条");
        ApplyVisualState(animated);
    }

    public double TargetScale()
    {
        if (_isPressed) return V15WinTokens.Dots.PressScale;
        if (_isAwake)
        {
            if (_isActive) return _isHovered ? V15WinTokens.Dots.HoverActiveScale : V15WinTokens.Dots.AwakeActiveScale;
            if (_isHovered || _isKeyboardFocused) return V15WinTokens.Dots.HoverScale;
            return V15WinTokens.Dots.AwakeScale;
        }
        if (_isActive) return V15WinTokens.Dots.IdleActiveScale;
        if (_isEdge) return V15WinTokens.Dots.IdleEdgeScale;
        return V15WinTokens.Dots.IdleScale;
    }

    public double TargetOpacity()
    {
        if (!_isVisibleInWindow) return 0.0;
        if (_isAwake)
        {
            if (_isActive || _isHovered || _isKeyboardFocused) return V15WinTokens.Dots.AwakeActiveOpacity;
            if (_isEmpty) return V15WinTokens.Dots.AwakeEmptyOpacity;
            return V15WinTokens.Dots.AwakeOpacity;
        }
        if (_isActive) return V15WinTokens.Dots.IdleActiveOpacity;
        if (_isEmpty) return V15WinTokens.Dots.IdleEmptyOpacity;
        return V15WinTokens.Dots.IdleOpacity;
    }

    public void ApplyVisualState(bool animated)
    {
        var scale = TargetScale();
        var opacity = TargetOpacity();
        var color = _isActive
            ? (_isDark ? V15WinTokens.Dots.DarkActiveDotColor : V15WinTokens.Dots.LightActiveDotColor)
            : (_isDark ? V15WinTokens.Dots.DarkDotColor : V15WinTokens.Dots.LightDotColor);

        _dot.Fill = V15WinColor.Brush(color);
        _focusRing.Opacity = (_isVisibleInWindow && _isKeyboardFocused) ? 1.0 : 0.0;

        if (_glowEnabled && _isActive && _isVisibleInWindow)
        {
            var spec = _isAwake ? V15WinTokens.Dots.AwakeActiveGlow : V15WinTokens.Dots.IdleActiveGlow;
            _dot.Stroke = spec.SoftRimBrush(0.75);
            _dot.StrokeThickness = _isAwake ? 1.2 : 0.8;
        }
        else
        {
            _dot.Stroke = null;
            _dot.StrokeThickness = 0.0;
        }

        if (animated && V15WinMotion.IsEnabled)
        {
            var scaleEase = V15WinTokens.Dots.ScaleCurve.CreateEase();
            var scaleDur = TimeSpan.FromMilliseconds(V15WinTokens.Dots.ScaleDurationMs);
            _dotScale.BeginAnimation(ScaleTransform.ScaleXProperty, new DoubleAnimation(scale, scaleDur) { EasingFunction = scaleEase }, HandoffBehavior.SnapshotAndReplace);
            _dotScale.BeginAnimation(ScaleTransform.ScaleYProperty, new DoubleAnimation(scale, scaleDur) { EasingFunction = scaleEase }, HandoffBehavior.SnapshotAndReplace);
            _dot.BeginAnimation(OpacityProperty, new DoubleAnimation(opacity, TimeSpan.FromMilliseconds(V15WinTokens.Dots.OpacityDurationMs)), HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _dotScale.BeginAnimation(ScaleTransform.ScaleXProperty, null);
            _dotScale.BeginAnimation(ScaleTransform.ScaleYProperty, null);
            _dot.BeginAnimation(OpacityProperty, null);
            _dotScale.ScaleX = scale;
            _dotScale.ScaleY = scale;
            _dot.Opacity = opacity;
        }
    }

    public void PlayScalePulse(double fromScale, double peakScale, double peakOpacity, double durationMs, double delayMs)
    {
        if (!_isVisibleInWindow || !V15WinMotion.IsEnabled) return;
        var endScale = TargetScale();
        var endOpacity = TargetOpacity();
        var begin = TimeSpan.FromMilliseconds(Math.Max(0, delayMs));
        var tMid = TimeSpan.FromMilliseconds(durationMs * 0.35);
        var tEnd = TimeSpan.FromMilliseconds(durationMs);

        var sx = new DoubleAnimationUsingKeyFrames { BeginTime = begin };
        sx.KeyFrames.Add(new LinearDoubleKeyFrame(fromScale, KeyTime.FromTimeSpan(TimeSpan.Zero)));
        sx.KeyFrames.Add(new SplineDoubleKeyFrame(peakScale, KeyTime.FromTimeSpan(tMid), new KeySpline(0.18, 0.80, 0.25, 1.00)));
        sx.KeyFrames.Add(new SplineDoubleKeyFrame(endScale, KeyTime.FromTimeSpan(tEnd), new KeySpline(0.18, 0.80, 0.25, 1.00)));

        var sy = sx.Clone();

        var op = new DoubleAnimationUsingKeyFrames { BeginTime = begin };
        op.KeyFrames.Add(new LinearDoubleKeyFrame(Math.Max(0.45, endOpacity), KeyTime.FromTimeSpan(TimeSpan.Zero)));
        op.KeyFrames.Add(new SplineDoubleKeyFrame(peakOpacity, KeyTime.FromTimeSpan(tMid), new KeySpline(0.18, 0.80, 0.25, 1.00)));
        op.KeyFrames.Add(new SplineDoubleKeyFrame(endOpacity, KeyTime.FromTimeSpan(tEnd), new KeySpline(0.18, 0.80, 0.25, 1.00)));

        _dotScale.BeginAnimation(ScaleTransform.ScaleXProperty, sx, HandoffBehavior.SnapshotAndReplace);
        _dotScale.BeginAnimation(ScaleTransform.ScaleYProperty, sy, HandoffBehavior.SnapshotAndReplace);
        _dot.BeginAnimation(OpacityProperty, op, HandoffBehavior.SnapshotAndReplace);
    }
}

// MARK: - V15 Optical Dots 3.0 Navigator (.type-dock)

/// <summary>
/// Strict V15 Optical Dots 3.0 vertical 5-point sliding navigator:
/// - 38 DIP column width (ClipToBounds = true), 26 DIP step, 5 × 26 = 130 DIP visible window.
/// - Fixed 10 logical categories, non-wrapping head/tail clamp.
/// - Hover wakes dots and plays directional neighbor pulse without auto-filtering.
/// - 900ms dormancy sleep timer after leaving hotzone or finishing input.
/// - Wheel accumulator (42px threshold, 180ms reset) for dot-column wheel &amp; Shift+Wheel on rail.
/// </summary>
public sealed class V15WinOpticalDotsControl : Grid
{
    private readonly V15WinLogicalCategory[] _categories = V15WinLogicalCategoryExtensions.AllOrdered;
    private readonly Canvas _windowClip = new();
    private readonly StackPanel _trackPanel = new();
    private readonly TranslateTransform _trackSlide = new();
    private readonly List<V15WinOpticalDotCell> _cells = new();
    private readonly V15WinOpticalDotBubbleWindow _bubbleWindow = new();
    private readonly DispatcherTimer _sleepTimer = new();
    private readonly Stopwatch _wheelClock = Stopwatch.StartNew();

    private V15WinLogicalCategory _activeCategory = V15WinLogicalCategory.All;
    private Dictionary<V15WinLogicalCategory, int> _counts = new();
    private bool _isDark;
    private bool _glowEnabled = true;

    private bool _isPointerInside;
    private bool _isFeedbackAwake;
    private int? _hoveredIndex;
    private int? _keyboardFocusedIndex;

    private double _wheelAccumulator;
    private double _lastWheelMs;

    public Func<(LumenWin32.RECT PanelBoundsPx, LumenWin32.RECT WorkAreaPx, double ScaleX, double ScaleY)?>? BubbleAnchorProvider { get; set; }
    public event Action<V15WinLogicalCategory>? CategorySelected;

    public V15WinLogicalCategory ActiveCategory => _activeCategory;
    public bool HasKeyboardFocus => _keyboardFocusedIndex.HasValue;
    private bool IsAwake => _isPointerInside || _isFeedbackAwake || _keyboardFocusedIndex.HasValue;

    public V15WinOpticalDotsControl()
    {
        Width = V15WinTokens.Dots.ColumnWidth;
        Background = Brushes.Transparent;
        ClipToBounds = true; // Strictly clip column to 38 DIP

        AutomationProperties.SetName(this, "剪贴板类型切换");

        _windowClip.Width = V15WinTokens.Dots.ColumnWidth;
        _windowClip.Height = V15WinTokens.Dots.WindowHeight;
        _windowClip.ClipToBounds = true;
        _windowClip.HorizontalAlignment = HorizontalAlignment.Left;
        _windowClip.VerticalAlignment = VerticalAlignment.Center;

        _trackPanel.Orientation = Orientation.Vertical;
        _trackPanel.Width = V15WinTokens.Dots.ColumnWidth;
        _trackPanel.RenderTransform = _trackSlide;
        Canvas.SetLeft(_trackPanel, 0);
        Canvas.SetTop(_trackPanel, 0);

        for (var i = 0; i < _categories.Length; i++)
        {
            var cell = new V15WinOpticalDotCell(_categories[i], i);
            cell.HoverEntered += HandleCellHover;
            cell.Clicked += HandleCellClick;
            _trackPanel.Children.Add(cell);
            _cells.Add(cell);
        }

        _windowClip.Children.Add(_trackPanel);
        Children.Add(_windowClip);

        _sleepTimer.Interval = TimeSpan.FromMilliseconds(V15WinTokens.Dots.SleepDelayMs);
        _sleepTimer.Tick += (_, _) =>
        {
            _sleepTimer.Stop();
            _isFeedbackAwake = false;
            if (!_isPointerInside && !_keyboardFocusedIndex.HasValue)
            {
                _bubbleWindow.HideBubble(immediate: false);
            }
            RefreshCells(animated: true);
        };

        MouseEnter += OnColumnMouseEnter;
        MouseLeave += OnColumnMouseLeave;
        PreviewMouseWheel += OnColumnMouseWheel;
        Unloaded += (_, _) => _sleepTimer.Stop();

        RefreshCells(animated: false);
    }

    public void ApplyAppearance(bool isDark, bool glowEnabled)
    {
        _isDark = isDark;
        _glowEnabled = glowEnabled;
        _bubbleWindow.ApplyAppearance(isDark);
        RefreshCells(animated: false);
    }

    public void UpdateState(V15WinLogicalCategory active, Dictionary<V15WinLogicalCategory, int> counts, bool animated)
    {
        var prevIdx = Array.IndexOf(_categories, _activeCategory);
        if (prevIdx < 0) prevIdx = 0;
        var nextIdx = Array.IndexOf(_categories, active);
        if (nextIdx < 0) nextIdx = 0;
        var changed = active != _activeCategory;

        _activeCategory = active;
        _counts = counts;

        if (_keyboardFocusedIndex.HasValue)
        {
            var start = WindowStartIndex(nextIdx);
            if (_keyboardFocusedIndex.Value < start || _keyboardFocusedIndex.Value >= start + V15WinTokens.Dots.VisibleCount)
            {
                _keyboardFocusedIndex = nextIdx;
            }
        }

        if (changed)
        {
            TriggerFeedbackWake(nextIdx);
        }
        RefreshCells(animated);
        ApplyTrackSlide(animated);

        if (changed && animated)
        {
            PlaySwitchStagger(nextIdx);
        }
    }

    public void StepCategory(int delta)
    {
        var cur = Array.IndexOf(_categories, _activeCategory);
        if (cur < 0) cur = 0;
        var next = Math.Clamp(cur + delta, 0, _categories.Length - 1); // non-wrapping (§3.2)
        if (next == cur)
        {
            TriggerFeedbackWake(cur);
            RefreshCells(animated: true);
            PlaySwitchStagger(cur);
            return;
        }
        CategorySelected?.Invoke(_categories[next]);
    }

    public void HandleTypeWheelDelta(int wheelDelta)
    {
        if (wheelDelta == 0) return;
        // Standard Win32 notch is ±120; map notch (120) -> 48px so one notch cleanly crosses 42px threshold
        var normalized = Math.Clamp(-(wheelDelta / 120.0) * 48.0, -240.0, 240.0);
        var now = _wheelClock.Elapsed.TotalMilliseconds;
        var sameDir = _wheelAccumulator == 0.0 || (normalized > 0) == (_wheelAccumulator > 0);
        if ((now - _lastWheelMs) > V15WinTokens.Dots.WheelResetIntervalMs || !sameDir)
        {
            _wheelAccumulator = 0.0;
        }
        _lastWheelMs = now;
        _wheelAccumulator += normalized;

        if (Math.Abs(_wheelAccumulator) >= V15WinTokens.Dots.WheelAccumulatorThreshold)
        {
            var step = _wheelAccumulator > 0 ? 1 : -1;
            _wheelAccumulator = 0.0;
            StepCategory(step);
        }
    }

    public void PulseCategoryDot(V15WinLogicalCategory category)
    {
        var idx = Array.IndexOf(_categories, category);
        if (idx < 0) return;
        var activeIdx = Math.Max(0, Array.IndexOf(_categories, _activeCategory));
        var start = WindowStartIndex(activeIdx);
        if (idx < start || idx >= start + V15WinTokens.Dots.VisibleCount) return;
        _cells[idx].PlayScalePulse(1.0, 1.9, 1.0, 300.0, 0.0);
    }

    public void FocusActiveDot()
    {
        var idx = Math.Max(0, Array.IndexOf(_categories, _activeCategory));
        _keyboardFocusedIndex = idx;
        _sleepTimer.Stop();
        RefreshCells(animated: true);
        ShowBubble(idx);
    }

    public void MoveKeyboardFocus(int delta)
    {
        var activeIdx = Math.Max(0, Array.IndexOf(_categories, _activeCategory));
        var start = WindowStartIndex(activeIdx);
        var end = start + V15WinTokens.Dots.VisibleCount - 1;
        var cur = _keyboardFocusedIndex ?? activeIdx;
        var next = Math.Clamp(cur + delta, start, end);
        _keyboardFocusedIndex = next;
        RefreshCells(animated: true);
        ShowBubble(next);
    }

    public bool ActivateFocusedDot()
    {
        if (!_keyboardFocusedIndex.HasValue) return false;
        var idx = _keyboardFocusedIndex.Value;
        if (idx < 0 || idx >= _categories.Length) return false;
        var cat = _categories[idx];
        if (cat == _activeCategory)
        {
            TriggerFeedbackWake(idx);
            RefreshCells(animated: true);
        }
        else
        {
            CategorySelected?.Invoke(cat);
        }
        return true;
    }

    public void ClearKeyboardFocus()
    {
        if (!_keyboardFocusedIndex.HasValue) return;
        _keyboardFocusedIndex = null;
        ScheduleSleepIfDormant();
        RefreshCells(animated: true);
    }

    public bool IsPointerInside => _isPointerInside;
    public event Action<bool>? PointerInsideChanged;

    public void FreezeForIdle()
    {
        _sleepTimer.Stop();
        _isFeedbackAwake = false;
        if (!_isPointerInside && !_keyboardFocusedIndex.HasValue)
        {
            _bubbleWindow.HideBubble(immediate: true);
        }
        ApplyTrackSlide(animated: false);
        RefreshCells(animated: false);
    }

    public void ResetTransientState()
    {
        _sleepTimer.Stop();
        _isPointerInside = false;
        _isFeedbackAwake = false;
        _hoveredIndex = null;
        _keyboardFocusedIndex = null;
        _wheelAccumulator = 0.0;
        _bubbleWindow.HideBubble(immediate: true);
        RefreshCells(animated: false);
    }

    public void Teardown()
    {
        _sleepTimer.Stop();
        _bubbleWindow.Teardown();
    }

    private void OnColumnMouseEnter(object sender, MouseEventArgs e)
    {
        _isPointerInside = true;
        _sleepTimer.Stop();
        PointerInsideChanged?.Invoke(true);
        RefreshCells(animated: true);
        var idx = _hoveredIndex ?? Math.Max(0, Array.IndexOf(_categories, _activeCategory));
        ShowBubble(idx);
    }

    private void OnColumnMouseLeave(object sender, MouseEventArgs e)
    {
        _isPointerInside = false;
        _hoveredIndex = null;
        PointerInsideChanged?.Invoke(false);
        ScheduleSleepIfDormant();
        RefreshCells(animated: true);
    }

    private void OnColumnMouseWheel(object sender, MouseWheelEventArgs e)
    {
        HandleTypeWheelDelta(e.Delta);
        e.Handled = true;
    }

    private void HandleCellHover(int nextIdx)
    {
        var prevHover = _hoveredIndex;
        _hoveredIndex = nextIdx;
        _isPointerInside = true;
        _sleepTimer.Stop();

        ShowBubble(nextIdx);
        RefreshCells(animated: true);

        // Directional neighbor stagger when sweeping pointer across visible dots (does NOT change active category)
        if (prevHover.HasValue && prevHover.Value != nextIdx && V15WinMotion.IsEnabled)
        {
            var dir = nextIdx > prevHover.Value ? 1 : -1;
            var activeIdx = Math.Max(0, Array.IndexOf(_categories, _activeCategory));
            var start = WindowStartIndex(activeIdx);
            for (var j = start; j < start + V15WinTokens.Dots.VisibleCount; j++)
            {
                var dist = Math.Abs(j - nextIdx);
                if (dist > 2) continue;
                var stepDir = j == nextIdx ? dir : (j > nextIdx ? 1 : -1);
                var delay = dist * V15WinTokens.Dots.HoverStaggerPerStepMs
                    + (stepDir == dir ? 0.0 : V15WinTokens.Dots.HoverStaggerReversePenaltyMs);
                var peak = (j == nextIdx) ? 1.80 : 1.40;
                _cells[j].PlayScalePulse(1.05, peak, 1.0, V15WinTokens.Dots.HoverStaggerDurationMs, delay);
            }
        }
    }

    private void HandleCellClick(V15WinLogicalCategory cat)
    {
        if (cat == _activeCategory)
        {
            var idx = Math.Max(0, Array.IndexOf(_categories, cat));
            TriggerFeedbackWake(idx);
            RefreshCells(animated: true);
            return;
        }
        CategorySelected?.Invoke(cat);
    }

    private void TriggerFeedbackWake(int categoryIdx)
    {
        _isFeedbackAwake = true;
        ShowBubble(categoryIdx);
        _sleepTimer.Stop();
        _sleepTimer.Start();
    }

    private void ScheduleSleepIfDormant()
    {
        if (_isPointerInside || _keyboardFocusedIndex.HasValue) return;
        _isFeedbackAwake = true;
        _sleepTimer.Stop();
        _sleepTimer.Start();
    }

    private void ShowBubble(int index)
    {
        if (Visibility != Visibility.Visible || index < 0 || index >= _categories.Length) return;
        var anchor = BubbleAnchorProvider?.Invoke();
        if (!anchor.HasValue) return;
        var cat = _categories[index];
        var count = _counts.TryGetValue(cat, out var c) ? c : 0;
        _bubbleWindow.ShowAt(
            $"{cat.GetLabel()} · {count}",
            anchor.Value.PanelBoundsPx,
            anchor.Value.WorkAreaPx,
            anchor.Value.ScaleX,
            anchor.Value.ScaleY);
    }

    private void PlaySwitchStagger(int nextIdx)
    {
        if (!V15WinMotion.IsEnabled) return;
        var start = WindowStartIndex(nextIdx);
        for (var j = start; j < start + V15WinTokens.Dots.VisibleCount; j++)
        {
            var dist = Math.Abs(j - nextIdx);
            var delay = dist * V15WinTokens.Dots.SwitchPulsePerStepMs;
            var peak = (j == nextIdx) ? 2.05 : 1.55;
            _cells[j].PlayScalePulse(1.0, peak, 1.0, V15WinTokens.Dots.SwitchPulseDurationMs, delay);
        }
    }

    private int WindowStartIndex(int activeIdx)
        => Math.Clamp(activeIdx - 2, 0, _categories.Length - V15WinTokens.Dots.VisibleCount);

    private void ApplyTrackSlide(bool animated)
    {
        var activeIdx = Math.Max(0, Array.IndexOf(_categories, _activeCategory));
        var start = WindowStartIndex(activeIdx);
        var targetY = -start * V15WinTokens.Dots.StepHeight;

        if (animated && V15WinMotion.IsEnabled)
        {
            _trackSlide.BeginAnimation(
                TranslateTransform.YProperty,
                new DoubleAnimation(targetY, TimeSpan.FromMilliseconds(V15WinTokens.Dots.TrackSlideDurationMs))
                {
                    EasingFunction = V15WinTokens.Dots.TrackSlideCurve.CreateEase()
                },
                HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            _trackSlide.BeginAnimation(TranslateTransform.YProperty, null);
            _trackSlide.Y = targetY;
        }
    }

    private void RefreshCells(bool animated)
    {
        var activeIdx = Math.Max(0, Array.IndexOf(_categories, _activeCategory));
        var start = WindowStartIndex(activeIdx);
        var end = start + V15WinTokens.Dots.VisibleCount - 1;
        var awake = IsAwake;

        for (var i = 0; i < _cells.Count; i++)
        {
            var cat = _categories[i];
            var visible = i >= start && i <= end;
            var count = _counts.TryGetValue(cat, out var c) ? c : 0;
            var isEdge = visible && ((i == start && start > 0) || (i == end && end < _categories.Length - 1));
            _cells[i].Configure(
                visibleInWindow: visible,
                active: i == activeIdx,
                empty: count == 0 && cat != V15WinLogicalCategory.All,
                edge: isEdge,
                awake: awake,
                keyboardFocused: _keyboardFocusedIndex == i,
                count: count,
                isDark: _isDark,
                glowEnabled: _glowEnabled,
                animated: animated);
        }
    }
}
