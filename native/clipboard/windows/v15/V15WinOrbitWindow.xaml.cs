using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Media.Imaging;
using System.Windows.Threading;

namespace AihLumenClipboard.V15;

// MARK: - Multi-Display Bottom-Row Continuous Topology (§4, §14.2, A01-A04, A70)

public readonly record struct V15WinViewportDescriptor(
    string Id,
    IntPtr MonitorHandle,
    int ViewportIndex,
    int TotalViewportCount,
    LumenWin32.RECT BoundsPx,
    LumenWin32.RECT WorkAreaPx,
    LumenWin32.RECT PanelBoundsPx,
    Rect PanelDip,
    Rect WorkAreaDip,
    double RailRangeLower,
    double RailRangeUpper,
    double ScaleX,
    double ScaleY,
    bool ShowsOpticalDots,
    bool IsPrimaryViewport)
{
    public double RailSpanWidth => Math.Max(1.0, RailRangeUpper - RailRangeLower);
}

public static class V15WinDisplayTopology
{
    private const double HorizontalContiguityToleranceDip = 32.0;
    private const double BottomEdgeAlignmentToleranceDip = 140.0;
    private const double VerticalOcclusionOverlapRatio = 0.25;

    /// <summary>
    /// In Windows top-down pixel coordinates (Top &lt; Bottom), a display's bottom edge is occluded
    /// when another display sits strictly below it with >=25% horizontal overlap (e.g. 1×2, 2×2).
    /// </summary>
    private static bool IsBottomEdgeExposed(LumenMonitorInfo candidate, IReadOnlyList<LumenMonitorInfo> all)
    {
        var candMidY = (candidate.BoundsPx.Top + candidate.BoundsPx.Bottom) * 0.5;
        foreach (var other in all)
        {
            if (other.Handle == candidate.Handle && other.BoundsPx.Equals(candidate.BoundsPx)) continue;
            var otherMidY = (other.BoundsPx.Top + other.BoundsPx.Bottom) * 0.5;
            var isBelow = other.BoundsPx.Bottom > candidate.BoundsPx.Bottom + 1 && otherMidY > candMidY;
            if (!isBelow) continue;
            var overlap = Math.Min(candidate.BoundsPx.Right, other.BoundsPx.Right)
                - Math.Max(candidate.BoundsPx.Left, other.BoundsPx.Left);
            if (overlap >= Math.Min(candidate.BoundsPx.Width, other.BoundsPx.Width) * VerticalOcclusionOverlapRatio)
            {
                return false;
            }
        }
        return true;
    }

    private static List<LumenMonitorInfo> ExtractBottomRowCandidates(List<LumenMonitorInfo> all)
    {
        if (all.Count <= 1) return all;
        var exposed = all.Where(m => IsBottomEdgeExposed(m, all)).ToList();
        var pool = exposed.Count > 0 ? exposed : all;
        var globalMaxBottom = pool.Max(m => m.BoundsPx.Bottom);
        var bottomTier = pool
            .Where(m => Math.Abs(m.BoundsPx.Bottom - globalMaxBottom) <= (int)Math.Round(BottomEdgeAlignmentToleranceDip * m.ScaleY))
            .ToList();
        var chosen = bottomTier.Count > 0 ? bottomTier : pool;
        chosen.Sort((a, b) =>
        {
            var cmpX = a.BoundsPx.Left.CompareTo(b.BoundsPx.Left);
            return cmpX != 0 ? cmpX : a.BoundsPx.Bottom.CompareTo(b.BoundsPx.Bottom);
        });
        return chosen;
    }

    private static bool AreHorizontallyContiguous(LumenMonitorInfo left, LumenMonitorInfo right)
    {
        var maxScaleX = Math.Max(left.ScaleX, right.ScaleX);
        var maxScaleY = Math.Max(left.ScaleY, right.ScaleY);
        var gapPx = right.BoundsPx.Left - left.BoundsPx.Right;
        if (Math.Abs(gapPx) > (int)Math.Round(HorizontalContiguityToleranceDip * maxScaleX)) return false;
        if (Math.Abs(right.BoundsPx.Bottom - left.BoundsPx.Bottom) > (int)Math.Round(BottomEdgeAlignmentToleranceDip * maxScaleY)) return false;

        var leftH = (int)Math.Round(V15WinTokens.Shell.HeightForScreenHeight(left.BoundsPx.Height / left.ScaleY) * left.ScaleY);
        var rightH = (int)Math.Round(V15WinTokens.Shell.HeightForScreenHeight(right.BoundsPx.Height / right.ScaleY) * right.ScaleY);
        var commonPxH = Math.Min(leftH, rightH);
        var overlapTop = Math.Max(left.WorkAreaPx.Bottom - commonPxH, right.WorkAreaPx.Bottom - commonPxH);
        var overlapBottom = Math.Min(left.WorkAreaPx.Bottom, right.WorkAreaPx.Bottom);
        return (overlapBottom - overlapTop) >= commonPxH * 0.45;
    }

    private static List<List<LumenMonitorInfo>> PartitionContiguousGroups(List<LumenMonitorInfo> sorted)
    {
        var groups = new List<List<LumenMonitorInfo>>();
        foreach (var mon in sorted)
        {
            if (groups.Count > 0 && AreHorizontallyContiguous(groups[^1][^1], mon))
            {
                groups[^1].Add(mon);
            }
            else
            {
                groups.Add(new List<LumenMonitorInfo> { mon });
            }
        }
        return groups;
    }

    private static List<LumenMonitorInfo> SelectWinningGroup(List<List<LumenMonitorInfo>> groups, IntPtr preferredHandle)
    {
        if (groups.Count == 0) return new List<LumenMonitorInfo>();
        if (preferredHandle != IntPtr.Zero)
        {
            var match = groups.FirstOrDefault(g => g.Any(m => m.Handle == preferredHandle));
            if (match is not null) return match;
        }
        return groups
            .OrderByDescending(g => g.Sum(m => m.WorkAreaPx.Width / m.ScaleX))
            .ThenByDescending(g => g.Any(m => m.IsPrimary) ? 1 : 0)
            .ThenBy(g => g[0].BoundsPx.Left)
            .First();
    }

    public static List<V15WinViewportDescriptor> ComputeViewports()
    {
        var all = LumenWin32.EnumerateMonitors();
        var active = LumenWin32.GetActiveMonitor(all);

        List<LumenMonitorInfo> participating;
        if (all.Count > 1)
        {
            var candidates = ExtractBottomRowCandidates(all);
            var groups = PartitionContiguousGroups(candidates);
            participating = SelectWinningGroup(groups, active.Handle);
            if (participating.Count == 0) participating = new List<LumenMonitorInfo> { active };
        }
        else
        {
            participating = all;
        }

        var commonHeightDip = participating.Min(m => V15WinTokens.Shell.HeightForScreenHeight(m.BoundsPx.Height / m.ScaleY));
        var primaryHandle = participating.Any(m => m.Handle == active.Handle)
            ? active.Handle
            : (participating.FirstOrDefault(m => m.IsPrimary).Handle != IntPtr.Zero
                ? participating.First(m => m.IsPrimary).Handle
                : participating[0].Handle);

        var result = new List<V15WinViewportDescriptor>(participating.Count);
        var railCursor = 0.0;

        for (var idx = 0; idx < participating.Count; idx++)
        {
            var mon = participating[idx];
            var showsDots = idx == 0;
            var scaleX = mon.ScaleX;
            var scaleY = mon.ScaleY;
            var heightPx = Math.Max(1, (int)Math.Round(commonHeightDip * scaleY));

            var panelPx = new LumenWin32.RECT
            {
                Left = mon.WorkAreaPx.Left,
                Top = mon.WorkAreaPx.Bottom - heightPx,
                Right = mon.WorkAreaPx.Right,
                Bottom = mon.WorkAreaPx.Bottom
            };

            var panelWidthDip = Math.Max(1.0, panelPx.Width / scaleX);
            var panelDip = new Rect(
                panelPx.Left / scaleX,
                panelPx.Top / scaleY,
                panelWidthDip,
                commonHeightDip);
            var workDip = new Rect(
                mon.WorkAreaPx.Left / scaleX,
                mon.WorkAreaPx.Top / scaleY,
                Math.Max(1.0, mon.WorkAreaPx.Width / scaleX),
                Math.Max(1.0, mon.WorkAreaPx.Height / scaleY));

            var stripSpan = Math.Max(1.0, panelWidthDip - (showsDots ? V15WinTokens.Rail.LeftShiftForDots : 0.0));
            var lower = railCursor;
            var upper = railCursor + stripSpan;
            railCursor = upper;

            var id = mon.Handle != IntPtr.Zero
                ? $"v15-win-mon-{mon.Handle.ToInt64()}"
                : $"v15-win-mon-{idx}";

            result.Add(new V15WinViewportDescriptor(
                Id: id,
                MonitorHandle: mon.Handle,
                ViewportIndex: idx,
                TotalViewportCount: participating.Count,
                BoundsPx: mon.BoundsPx,
                WorkAreaPx: mon.WorkAreaPx,
                PanelBoundsPx: panelPx,
                PanelDip: panelDip,
                WorkAreaDip: workDip,
                RailRangeLower: lower,
                RailRangeUpper: upper,
                ScaleX: scaleX,
                ScaleY: scaleY,
                ShowsOpticalDots: showsDots,
                IsPrimaryViewport: mon.Handle == primaryHandle));
        }

        return result;
    }
}

// MARK: - Per-Display WS_EX_NOACTIVATE Borderless Topmost Window (V15WinOrbitWindow.xaml)

public partial class V15WinOrbitWindow : Window
{
    private const int WM_MOUSEHWHEEL = 0x020E;

    private readonly TranslateTransform _railVerticalSlide = new();
    private readonly TranslateTransform _ghostVerticalSlide = new();
    private readonly DispatcherTimer _toastHideTimer = new();
    private bool _allowRealClose;
    private bool _toastShown;

    // Horizontal rail drag-pan state
    private double? _dragStartX;
    private double _dragStartScrollOffset;
    private bool _isDraggingRail;

    public V15WinViewportDescriptor Descriptor { get; private set; }
    public Dictionary<string, V15WinOrbitCardControl> MountedCards { get; } = new(StringComparer.Ordinal);
    public bool IsPointerInside => RootGrid.IsMouseOver || OpticalDots.IsPointerInside;

    public event Action<double>? RailWheelScrolled;
    public event Action<int>? ShiftWheelScrolled;
    public event Func<double>? DragPanBegan;
    public event Action<double>? DragPanMoved;
    public event Action? DisplayTopologyChanged;
    public event Action? ToastUndoRequested;
    public event Action? CloseRequested;
    public event Action<bool>? PointerInsideChanged;
    public event Action? PointerActivity;

    public V15WinOrbitWindow(V15WinViewportDescriptor descriptor)
    {
        Descriptor = descriptor;
        InitializeComponent();
        LumenWpfHost.AttachWindowInterop(this);

        AutomationProperties.SetName(RailViewportGrid, "跨屏连续剪贴板历史");

        RailCanvas.RenderTransform = _railVerticalSlide;
        CategoryExitGhost.RenderTransform = _ghostVerticalSlide;

        // Style EmptyLabel & Toast from V15WinTokens (zero WPF DropShadowEffect shaders)
        EmptyLabel.FontFamily = V15WinTokens.Typography.UiFont;
        EmptyLabel.Foreground = V15WinColor.Brush(V15WinTokens.Shell.EmptyTextColor);

        ToastBorder.Background = V15WinColor.Brush(V15WinTokens.Toast.Background);
        ToastBorder.BorderBrush = V15WinColor.Brush(V15WinTokens.Toast.BorderColor);
        ToastIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Check, V15WinTokens.Toast.TextColor, 1.8);
        ToastMessage.FontFamily = V15WinTokens.Typography.UiFont;
        ToastMessage.Foreground = V15WinColor.Brush(V15WinTokens.Toast.TextColor);
        ToastUndoLink.FontFamily = V15WinTokens.Typography.UiFont;
        ToastUndoLink.Foreground = V15WinColor.Brush(V15WinTokens.Toast.ActionColor);
        ToastUndoLink.MouseLeftButtonUp += (_, e) =>
        {
            DismissToast(immediate: true);
            ToastUndoRequested?.Invoke();
            e.Handled = true;
        };

        _toastHideTimer.Interval = TimeSpan.FromMilliseconds(V15WinTokens.Toast.AutoDismissDelayMs);
        _toastHideTimer.Tick += (_, _) =>
        {
            _toastHideTimer.Stop();
            DismissToast(immediate: false);
        };

        OpticalDots.BubbleAnchorProvider = () =>
        {
            if (!IsVisible) return null;
            return (Descriptor.PanelBoundsPx, Descriptor.WorkAreaPx, Descriptor.ScaleX, Descriptor.ScaleY);
        };

        // Wire pointer, wheel, and drag-pan events on rail viewport
        RailViewportGrid.PreviewMouseWheel += OnRailPreviewMouseWheel;
        RailViewportGrid.MouseMove += OnRailMouseMove;
        RailViewportGrid.MouseLeftButtonDown += OnRailMouseLeftButtonDown;
        RailViewportGrid.MouseLeftButtonUp += OnRailMouseLeftButtonUp;
        RootGrid.MouseEnter += (_, _) => PointerInsideChanged?.Invoke(true);
        RootGrid.MouseLeave += (_, _) => PointerInsideChanged?.Invoke(false);
        RootGrid.PreviewMouseDown += (_, _) => PointerActivity?.Invoke();
        RootGrid.PreviewMouseWheel += (_, _) => PointerActivity?.Invoke();
        RootGrid.MouseMove += (_, e) =>
        {
            PointerActivity?.Invoke();
            BackdropLayer.UpdatePointerX(e.GetPosition(RootGrid).X);
        };

        SourceInitialized += OnSourceInitialized;
        Closing += (_, e) =>
        {
            if (!_allowRealClose)
            {
                e.Cancel = true;
                CloseRequested?.Invoke();
            }
        };

        ApplyDescriptor(descriptor);
    }

    public void ApplyDescriptor(V15WinViewportDescriptor next)
    {
        Descriptor = next;
        var dotsW = next.ShowsOpticalDots ? V15WinTokens.Rail.LeftShiftForDots : 0.0;
        OpticalDots.Visibility = next.ShowsOpticalDots ? Visibility.Visible : Visibility.Collapsed;
        RailViewportGrid.Margin = new Thickness(dotsW, 0, 0, 0);
        ParticlesOverlay.RailRangeLowerBound = next.RailRangeLower;
        ParticlesOverlay.RailOriginOffsetX = dotsW;
    }

    public void ApplyAppearance(bool isDark, bool particlesEnabled, bool glowEnabled, bool isVisible, bool isSliding = false)
    {
        EnsureNonActivatingAndDwm(isDark, isSliding);
        BackdropLayer.ApplyAppearance(isDark, particlesEnabled, glowEnabled, isVisible);
        OpticalDots.ApplyAppearance(isDark, glowEnabled);
        EmptyLabel.Foreground = V15WinColor.Brush(isDark
            ? V15WinTokens.Shell.EmptyTextColor
            : V15WinColor.Hex("#223652"));
    }

    public void SetRootOpacity(double opacity)
    {
        RootGrid.BeginAnimation(UIElement.OpacityProperty, null);
        RootGrid.Opacity = Math.Clamp(opacity, 0.0, 1.0);
        Opacity = 1.0;
    }

    public double GetRootOpacity() => RootGrid.Opacity;

    public LumenWin32.RECT OffscreenBoundsPx()
    {
        const int margin = 20;
        var p = Descriptor.PanelBoundsPx;
        return new LumenWin32.RECT
        {
            Left = p.Left,
            Top = p.Bottom + margin,
            Right = p.Right,
            Bottom = p.Bottom + p.Height + margin
        };
    }

    public void ApplyPhysicalBounds(LumenWin32.RECT rectPx)
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd != IntPtr.Zero)
        {
            LumenWin32.SetBoundsPhysicalPx(hwnd, rectPx.Left, rectPx.Top, rectPx.Width, rectPx.Height, topmost: true, noActivate: true);
        }
        else
        {
            Left = rectPx.Left / Descriptor.ScaleX;
            Top = rectPx.Top / Descriptor.ScaleY;
            Width = Math.Max(1.0, rectPx.Width / Descriptor.ScaleX);
            Height = Math.Max(1.0, rectPx.Height / Descriptor.ScaleY);
        }
    }

    public void EnsureNonActivatingAndDwm(bool isDark, bool isSliding = false)
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == IntPtr.Zero) return;

        // Hardware-accelerated non-layered HWND (zero AllowsTransparency / WS_EX_LAYERED):
        // - Win11 with transparency enabled: DWMWA_BORDER_COLOR=NONE (removes 1px white border),
        //   DWMWA_WINDOW_CORNER_PREFERENCE=ROUND, DWMWA_SYSTEMBACKDROP_TYPE=NONE (prevents opaque inactive
        //   #F9F9F9 fallback on WS_EX_NOACTIVATE), and GPU Acrylic blur via SetWindowCompositionAttribute.
        // - Win10 / ReduceTransparency / RDP fallback: solid opaque GPU surface.
        var allowGlass = !V15WinMotion.IsReduceTransparencyActive;
        var dwmGlassApplied = LumenWin32.ApplyOrbitGlassBackdrop(
            hwnd,
            isDark,
            allowGlass,
            isSliding);

        if (dwmGlassApplied)
        {
            Background = Brushes.Transparent;
            if (HwndSource.FromHwnd(hwnd)?.CompositionTarget is { } ct)
            {
                ct.BackgroundColor = Colors.Transparent;
            }
            BackdropLayer.SetNativeDwmBackdropActive(true);
        }
        else
        {
            var opaqueColor = isDark
                ? V15WinColor.Hex("#132036")
                : V15WinColor.Hex("#d5e4f5");
            Background = V15WinColor.Brush(opaqueColor);
            if (HwndSource.FromHwnd(hwnd)?.CompositionTarget is { } ct)
            {
                ct.BackgroundColor = opaqueColor;
            }
            BackdropLayer.SetNativeDwmBackdropActive(false);
        }

        LumenWin32.ApplyNonActivatingToolWindowStyle(hwnd);
    }

    public void SetEmptyStateVisible(bool visible, string? message = null)
    {
        if (!string.IsNullOrEmpty(message))
        {
            EmptyLabel.Text = message;
        }
        EmptyLabel.Visibility = visible ? Visibility.Visible : Visibility.Collapsed;
    }

    public void PlayCategoryExitGhost(bool movingDown)
    {
        if (!V15WinMotion.IsEnabled) return;
        try
        {
            var w = (int)Math.Round(RailViewportGrid.ActualWidth);
            var h = (int)Math.Round(RailViewportGrid.ActualHeight);
            if (w <= 2 || h <= 2) return;

            var rtb = new RenderTargetBitmap(w, h, 96, 96, PixelFormats.Pbgra32);
            rtb.Render(RailCanvas);
            rtb.Freeze();

            CategoryExitGhost.Source = rtb;
            CategoryExitGhost.Visibility = Visibility.Visible;
            CategoryExitGhost.Opacity = 1.0;
            _ghostVerticalSlide.Y = 0.0;

            var dy = movingDown ? -V15WinTokens.Rail.CategoryExitOffsetY : V15WinTokens.Rail.CategoryExitOffsetY;
            var dur = TimeSpan.FromMilliseconds(V15WinTokens.Rail.CategoryExitDurationMs);
            var ease = V15WinTokens.Rail.CategoryExitCurve.CreateEase();

            var fade = new DoubleAnimation(1.0, 0.0, dur) { EasingFunction = ease };
            fade.Completed += (_, _) =>
            {
                CategoryExitGhost.BeginAnimation(OpacityProperty, null);
                _ghostVerticalSlide.BeginAnimation(TranslateTransform.YProperty, null);
                CategoryExitGhost.Visibility = Visibility.Collapsed;
                CategoryExitGhost.Source = null;
            };
            CategoryExitGhost.BeginAnimation(OpacityProperty, fade, HandoffBehavior.SnapshotAndReplace);
            _ghostVerticalSlide.BeginAnimation(TranslateTransform.YProperty, new DoubleAnimation(0.0, dy, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
        }
        catch { }
    }

    public void PlayCategoryEnterSlide(bool movingDown)
    {
        if (!V15WinMotion.IsEnabled) return;
        var fromY = movingDown ? V15WinTokens.Rail.CategoryEnterOffsetY : -V15WinTokens.Rail.CategoryEnterOffsetY;
        var dur = TimeSpan.FromMilliseconds(V15WinTokens.Rail.CategoryEnterDurationMs);
        var ease = V15WinTokens.Rail.CategoryEnterCurve.CreateEase();
        var fade = new DoubleAnimation(0.0, 1.0, dur) { EasingFunction = ease };
        fade.Completed += (_, _) =>
        {
            RailCanvas.BeginAnimation(OpacityProperty, null);
            _railVerticalSlide.BeginAnimation(TranslateTransform.YProperty, null);
            RailCanvas.Opacity = 1.0;
            _railVerticalSlide.Y = 0.0;
        };
        _railVerticalSlide.BeginAnimation(TranslateTransform.YProperty, new DoubleAnimation(fromY, 0.0, dur) { EasingFunction = ease }, HandoffBehavior.SnapshotAndReplace);
        RailCanvas.BeginAnimation(OpacityProperty, fade, HandoffBehavior.SnapshotAndReplace);
    }

    public void ShowToast(string message, bool showUndo)
    {
        _toastHideTimer.Stop();
        ToastMessage.Text = message;
        ToastUndoLink.Visibility = showUndo ? Visibility.Visible : Visibility.Collapsed;
        ToastBorder.Visibility = Visibility.Visible;
        _toastShown = true;

        if (V15WinMotion.IsEnabled)
        {
            ToastBorder.BeginAnimation(OpacityProperty, new DoubleAnimation(1.0, TimeSpan.FromMilliseconds(250))
            {
                EasingFunction = new CubicEase { EasingMode = EasingMode.EaseOut }
            }, HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            ToastBorder.BeginAnimation(OpacityProperty, null);
            ToastBorder.Opacity = 1.0;
        }
        _toastHideTimer.Start();
    }

    public void DismissToast(bool immediate = false)
    {
        _toastHideTimer.Stop();
        if (!_toastShown && ToastBorder.Visibility != Visibility.Visible) return;
        _toastShown = false;

        if (immediate || !V15WinMotion.IsEnabled)
        {
            ToastBorder.BeginAnimation(OpacityProperty, null);
            ToastBorder.Opacity = 0.0;
            ToastBorder.Visibility = Visibility.Collapsed;
            return;
        }

        var fade = new DoubleAnimation(0.0, TimeSpan.FromMilliseconds(220))
        {
            EasingFunction = new CubicEase { EasingMode = EasingMode.EaseIn }
        };
        fade.Completed += (_, _) =>
        {
            if (!_toastShown) ToastBorder.Visibility = Visibility.Collapsed;
        };
        ToastBorder.BeginAnimation(OpacityProperty, fade, HandoffBehavior.SnapshotAndReplace);
    }

    public void Teardown()
    {
        _toastHideTimer.Stop();
        BackdropLayer.Stop();
        OpticalDots.Teardown();
        ParticlesOverlay.DetachEngine();
        MountedCards.Clear();
        RailCanvas.Children.Clear();
        _allowRealClose = true;
        try { Close(); } catch { }
    }

    // MARK: Win32 Hooks (Non-Activating Layered Topmost Rail)

    private void OnSourceInitialized(object? sender, EventArgs e)
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == IntPtr.Zero) return;

        if (HwndSource.FromHwnd(hwnd) is { } src)
        {
            src.AddHook(WndProc);
        }
        EnsureNonActivatingAndDwm(V15WinMotion.IsDarkTheme);
    }

    private IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
    {
        switch (msg)
        {
            case LumenWin32.WM_MOUSEACTIVATE:
                handled = true;
                return new IntPtr(LumenWin32.MA_NOACTIVATE);

            case WM_MOUSEHWHEEL:
            {
                var delta = (short)((wParam.ToInt64() >> 16) & 0xFFFF);
                if (delta != 0)
                {
                    RailWheelScrolled?.Invoke(delta * 0.75);
                    handled = true;
                }
                break;
            }
            case LumenWin32.WM_DISPLAYCHANGE:
            case LumenWin32.WM_DPICHANGED:
                LumenWpfHost.RunOnUi(() => DisplayTopologyChanged?.Invoke());
                break;
        }
        return IntPtr.Zero;
    }

    // MARK: Wheel & Rail Drag-Pan (Strictly Isolated from Close Button)

    private void OnRailPreviewMouseWheel(object sender, MouseWheelEventArgs e)
    {
        if ((Keyboard.Modifiers & ModifierKeys.Shift) != 0)
        {
            ShiftWheelScrolled?.Invoke(e.Delta);
            e.Handled = true;
            return;
        }
        RailWheelScrolled?.Invoke(-e.Delta * 0.9);
        e.Handled = true;
    }

    private void OnRailMouseLeftButtonDown(object sender, MouseButtonEventArgs e)
    {
        if (e.Handled || IsInsideCloseButton(e.OriginalSource as DependencyObject)) return;
        _dragStartX = e.GetPosition(this).X;
        _dragStartScrollOffset = DragPanBegan?.Invoke() ?? 0.0;
        _isDraggingRail = false;
    }

    private void OnRailMouseMove(object sender, MouseEventArgs e)
    {
        if (!_dragStartX.HasValue || e.LeftButton != MouseButtonState.Pressed) return;
        var dx = e.GetPosition(this).X - _dragStartX.Value;
        if (!_isDraggingRail && Math.Abs(dx) > V15WinTokens.Rail.DragPanThreshold)
        {
            _isDraggingRail = true;
        }
        if (_isDraggingRail)
        {
            DragPanMoved?.Invoke(_dragStartScrollOffset - dx);
        }
    }

    private void OnRailMouseLeftButtonUp(object sender, MouseButtonEventArgs e)
    {
        _dragStartX = null;
        _isDraggingRail = false;
    }

    private static bool IsInsideCloseButton(DependencyObject? source)
    {
        var cur = source;
        while (cur is not null)
        {
            if (cur is V15WinOrbitCloseButton) return true;
            cur = cur is Visual or System.Windows.Media.Media3D.Visual3D
                ? VisualTreeHelper.GetParent(cur)
                : LogicalTreeHelper.GetParent(cur);
        }
        return false;
    }
}

// MARK: - V15 Shared Multi-Display Orbit Controller (Strict V15 Rewrite, Zero Legacy V7 UI)

/// <summary>
/// Pure Paste Lumen V15 Windows Orbit controller.
/// Coordinates 1..N per-display WS_EX_NOACTIVATE topmost WPF windows across the contiguous
/// bottom display row as ONE shared logical rail:
/// - Single 38 DIP Optical Dots 3.0 column on screen 0 only.
/// - Single shared scrollOffset, activeFilter, selectedClipId, hover coalescing, and monotonic clock.
/// - Two-phase soft dissolution (480ms front / 320-500ms particles / 0.58 peak alpha / 920ms hold / 420ms reflow).
/// - 900ms live capture aggregation &amp; in-place undo restoration via POST /items/{id}/restore.
/// - Full README §3.3 keyboard map (including Alt+Enter, Alt+V, Ctrl+Z, Tab/Shift+Tab, 1-9, Space, Delete, Esc).
/// </summary>
public sealed class V15WinOrbitController : IDisposable
{
    private enum KeyboardFocusTargetKind { None, Dots, Card, CloseButton }

    private sealed class ReservationSlot
    {
        public string ItemId { get; }
        public LumenClipboardItem Item { get; }
        public double Width { get; set; }
        public double Gap { get; set; }
        public Guid? ReflowAnimId { get; set; }
        public bool IsReflowing { get; set; }

        public ReservationSlot(LumenClipboardItem item, double width, double gap)
        {
            ItemId = item.Id;
            Item = item;
            Width = width;
            Gap = gap;
        }
    }

    private sealed class RailSlot
    {
        public LumenClipboardItem? LiveItem { get; }
        public ReservationSlot? Reservation { get; }
        public bool IsLive => LiveItem is not null;
        public string ItemId => LiveItem?.Id ?? Reservation!.ItemId;

        private RailSlot(LumenClipboardItem? live, ReservationSlot? res)
        {
            LiveItem = live;
            Reservation = res;
        }

        public static RailSlot FromLive(LumenClipboardItem item) => new(item, null);
        public static RailSlot FromReservation(ReservationSlot res) => new(null, res);
    }

    private const double IdleSleepDelayMs = 1800.0;

    private readonly LumenClipboardStore _store = LumenClipboardStore.Shared;
    private readonly V15WinOrbitParticleEngine _particleEngine = new();
    private readonly V15WinOrbitInputHook _inputHook = new();
    private readonly List<V15WinOrbitWindow> _viewports = new();
    private readonly List<RailSlot> _slots = new();
    private readonly HashSet<string> _aggregatingIds = new(StringComparer.Ordinal);
    private readonly Dictionary<V15WinLogicalCategory, double> _perFilterOffsets = new();
    private readonly DispatcherTimer _hoverClearTimer = new();
    private readonly DispatcherTimer _enterWatchdogTimer = new();
    private readonly DispatcherTimer _idleSleepTimer = new();

    private V15WinLogicalCategory _activeFilter = V15WinLogicalCategory.All;
    private string? _selectedClipId;
    private double _scrollOffset;
    private double _cardWidth = 200.0;
    private double _cardHeight = 242.0;
    private double _cardOriginY = V15WinTokens.Rail.PaddingTop;

    private bool _enabled = true;
    private bool _isVisible;
    private bool _hasShownOnce;
    private bool _isIdleSleeping;
    private bool _isLoadingItems;
    private bool _disposed;
    private bool _isContextMenuOpen;
    private bool _suppressNextItemsUpdatedReconcile;
    private int _transitionToken;
    private long _shownAtTickMs;
    private IntPtr _previousForegroundHwnd = IntPtr.Zero;
    private Guid _storeObserverId;
    private Guid? _scrollAnimId;
    private Guid? _frameAnimId;

    private string? _hoveredCardId;
    private string? _pendingHoverClearId;
    private KeyboardFocusTargetKind _focusKind = KeyboardFocusTargetKind.None;
    private string? _focusItemId;

    public event Action? OpenWorkspaceRequested;
    public event Action<string?>? OpenWorkspaceWithSelectionRequested;
    public event Action<bool>? VisibilityChanged;

    public bool IsAvailable
    {
        get
        {
            if (!_enabled) return false;
            if (!_store.IsConfigured) _store.EnsureConfiguredFromLocalConfig();
            return _store.IsConfigured;
        }
    }

    public bool IsEnabled => _enabled;
    public bool IsOrbitVisible => _isVisible && _viewports.Any(v => v.IsVisible);
    public bool HasVisibleViewport => _isVisible || _viewports.Any(v => v.IsVisible);

    /// <summary>
    /// Set by the host when Win32 RegisterHotKey already owns Alt+V so the LL hook passes Alt+V
    /// straight to RegisterHotKey (avoiding duplicate toggle and suppressing foreground Alt menu focus).
    /// </summary>
    public bool GlobalAltVHotKeyActive { get; set; }

    private V15WinOrbitWindow? LeftmostViewport => _viewports.Count > 0 ? _viewports[0] : null;
    private V15WinOrbitWindow? PrimaryViewport => _viewports.FirstOrDefault(v => v.Descriptor.IsPrimaryViewport) ?? LeftmostViewport;
    private double TotalViewportRailSpan => Math.Max(1.0, _viewports.Count > 0 ? _viewports[^1].Descriptor.RailRangeUpper : 1280.0);

    public V15WinOrbitController()
    {
        LumenWpfHost.EnsureInitialized();

        _hoverClearTimer.Interval = TimeSpan.FromMilliseconds(36); // 36ms bezel-crossing coalescing
        _hoverClearTimer.Tick += (_, _) =>
        {
            _hoverClearTimer.Stop();
            if (_pendingHoverClearId is not null && string.Equals(_hoveredCardId, _pendingHoverClearId, StringComparison.Ordinal))
            {
                _hoveredCardId = null;
                UpdateAllCardStates(animated: true);
            }
            _pendingHoverClearId = null;
            ScheduleIdleSleepIfQuiescent();
        };

        // Fail-safe watchdog guaranteeing Orbit reaches full visibility (Opacity=1, exact target bounds)
        // even if CompositionTarget.Rendering is throttled on a non-activating window.
        _enterWatchdogTimer.Interval = TimeSpan.FromMilliseconds(V15WinTokens.Shell.EnterDurationMs + 140.0);
        _enterWatchdogTimer.Tick += (_, _) =>
        {
            _enterWatchdogTimer.Stop();
            if (_disposed || !_isVisible) return;
            ForceFinalVisibleState();
        };

        // One-shot 1.8s idle-sleep timer: freezes static frame, ensures CompositionTarget.Rendering is detached,
        // and releases residual FillBehavior.HoldEnd AnimationClocks once pointer leaves & all animations settle.
        _idleSleepTimer.Interval = TimeSpan.FromMilliseconds(IdleSleepDelayMs);
        _idleSleepTimer.Tick += (_, _) =>
        {
            _idleSleepTimer.Stop();
            EnterIdleSleep();
        };
        _particleEngine.AllTasksCompleted += ScheduleIdleSleepIfQuiescent;

        RebuildViewports(isShowing: false);
        ApplyThemeToAllViewports();
        _storeObserverId = _store.AddObserver(HandleStoreEvent);
    }

    public void Configure(string? origin, string? managementKey, bool enabled, string? position = "bottom")
    {
        _ = position; // V15 Orbit anchors strictly to the bottom contiguous display row (§3.1, §4)
        _enabled = enabled;

        if (!string.IsNullOrWhiteSpace(origin) || !string.IsNullOrWhiteSpace(managementKey))
        {
            _store.Configure(origin, managementKey);
        }
        else if (enabled)
        {
            _store.EnsureConfiguredFromLocalConfig();
        }

        if (!enabled)
        {
            HideOrbit(restoreFocus: false);
        }
    }

    public void Toggle()
    {
        if (_disposed || (!_enabled && !LumenInstance.IsOpeningExplicitly) || LumenInstance.Resolve(new("toggle")) != LumenInstance.Result.Local) return;
        if (_isVisible) HideOrbit(restoreFocus: true);
        else ShowOrbit();
    }

    public void ShowOrbit()
    {
        if (_disposed || (!_enabled && !LumenInstance.IsOpeningExplicitly) || LumenInstance.Resolve(new("orbit")) != LumenInstance.Result.Local) return;
        _store.EnsureConfiguredFromLocalConfig();

        var wasAnyVisible = _viewports.Any(v => v.IsVisible);
        if (!wasAnyVisible)
        {
            var fg = LumenWin32.GetCurrentForegroundWindow();
            if (fg != IntPtr.Zero && !IsOwnOrbitHwnd(fg))
            {
                _previousForegroundHwnd = fg;
            }
        }

        var token = ++_transitionToken;
        _isVisible = true;
        if (!_hasShownOnce)
        {
            // Strict V15 parity with macOS: fresh launch always starts on "全部" (never persisted across restarts; remembered only within the current run).
            _hasShownOnce = true;
            _activeFilter = V15WinLogicalCategory.All;
            _perFilterOffsets.Clear();
            _scrollOffset = 0.0;
        }
        _shownAtTickMs = Environment.TickCount64;
        _enterWatchdogTimer.Stop();
        WakeFromIdle(scheduleNextSleep: false);
        CancelFrameAnimation();

        RebuildViewports(isShowing: false);
        _slots.Clear();
        foreach (var item in FilteredStoreItems()) _slots.Add(RailSlot.FromLive(item));
        _isLoadingItems = _store.IsConfigured && _slots.Count == 0;
        ReconcileSelection();
        _scrollOffset = ClampScrollOffset(GetSavedScrollOffset(_activeFilter));

        var isDark = V15WinMotion.IsDarkTheme;
        var slidingEnter = V15WinMotion.IsEnabled;
        var startBounds = new List<(V15WinOrbitWindow Vp, LumenWin32.RECT FromPx, LumenWin32.RECT ToPx, double FromOp)>(_viewports.Count);

        foreach (var vp in _viewports)
        {
            var hwnd = new WindowInteropHelper(vp).Handle;
            LumenWin32.RECT fromPx;
            if (wasAnyVisible && vp.IsVisible && hwnd != IntPtr.Zero && LumenWin32.TryGetWindowBoundsPx(hwnd, out var liveRect))
            {
                fromPx = liveRect;
            }
            else
            {
                fromPx = vp.OffscreenBoundsPx();
            }
            var toPx = vp.Descriptor.PanelBoundsPx;
            var fromOp = (wasAnyVisible && vp.IsVisible) ? vp.GetRootOpacity() : (slidingEnter ? 0.0 : 1.0);
            startBounds.Add((vp, fromPx, toPx, fromOp));

            if (!vp.IsVisible)
            {
                vp.SetRootOpacity(fromOp);
                vp.Left = fromPx.Left / vp.Descriptor.ScaleX;
                vp.Top = fromPx.Top / vp.Descriptor.ScaleY;
                vp.Width = Math.Max(1.0, vp.Descriptor.PanelDip.Width);
                vp.Height = Math.Max(1.0, vp.Descriptor.PanelDip.Height);
                vp.Show();
            }
            vp.EnsureNonActivatingAndDwm(isDark, isSliding: slidingEnter);
            vp.ApplyPhysicalBounds(slidingEnter ? fromPx : toPx);
            vp.UpdateLayout();
        }

        ApplyThemeToAllViewports(isSliding: slidingEnter);
        foreach (var vp in _viewports)
        {
            foreach (var card in vp.MountedCards.Values) card.ResetPasteConfirmation();
        }
        SyncMountedCardSlices(animated: false);
        UpdateAllCardStates(animated: false);
        UpdateEmptyLabels();
        UpdateOpticalDots(animated: false);

        InstallInputHook();
        VisibilityChanged?.Invoke(true);

        if (V15WinMotion.IsEnabled)
        {
            _enterWatchdogTimer.Start();
            _frameAnimId = _particleEngine.StartValueAnimation(
                V15WinTokens.Shell.EnterDurationMs,
                V15WinTokens.Shell.EnterCurve,
                eased =>
                {
                    if (_transitionToken != token) return;
                    foreach (var (vp, fromPx, toPx, fromOp) in startBounds)
                    {
                        vp.ApplyPhysicalBounds(LerpRect(fromPx, toPx, eased));
                        vp.SetRootOpacity(fromOp + (1.0 - fromOp) * eased);
                    }
                },
                () =>
                {
                    if (_transitionToken != token) return;
                    _enterWatchdogTimer.Stop();
                    _frameAnimId = null;
                    ForceFinalVisibleState();
                });

            if (!wasAnyVisible)
            {
                AnimateCardsArrivalStagger();
            }
        }
        else
        {
            ForceFinalVisibleState();
        }

        if (_store.IsConfigured)
        {
            _ = _store.RefreshItemsAsync();
        }
    }

    private void ForceFinalVisibleState()
    {
        CancelFrameAnimation();
        var isDark = V15WinMotion.IsDarkTheme;
        foreach (var vp in _viewports)
        {
            if (!vp.IsVisible) vp.Show();
            vp.ApplyPhysicalBounds(vp.Descriptor.PanelBoundsPx);
            vp.EnsureNonActivatingAndDwm(isDark, isSliding: false);
            vp.SetRootOpacity(1.0);
            vp.UpdateLayout();
            vp.BackdropLayer.InvalidateVisual();
            foreach (var (id, card) in vp.MountedCards)
            {
                if (_aggregatingIds.Contains(id)) continue;
                card.BeginAnimation(UIElement.OpacityProperty, null);
                card.Opacity = 1.0;
                card.RenderTransform = Transform.Identity;
            }
        }
        ScheduleIdleSleepIfQuiescent();
    }

    private bool HasAnyActivePointer()
    {
        if (_hoveredCardId is not null || _isContextMenuOpen) return true;
        foreach (var vp in _viewports)
        {
            if (vp.IsVisible && vp.IsPointerInside) return true;
        }
        return false;
    }

    private void WakeFromIdle(bool scheduleNextSleep = true)
    {
        _idleSleepTimer.Stop();
        if (_isIdleSleeping)
        {
            _isIdleSleeping = false;
            foreach (var vp in _viewports)
            {
                vp.BackdropLayer.SetIdleSleeping(false);
            }
        }
        if (scheduleNextSleep)
        {
            ScheduleIdleSleepIfQuiescent();
        }
    }

    private void ScheduleIdleSleepIfQuiescent()
    {
        if (_disposed || !_isVisible || _isIdleSleeping || HasAnyActivePointer() || _particleEngine.HasActiveTasks)
        {
            _idleSleepTimer.Stop();
            return;
        }
        _idleSleepTimer.Stop();
        _idleSleepTimer.Start();
    }

    private void EnterIdleSleep()
    {
        _idleSleepTimer.Stop();
        if (_disposed || !_isVisible || HasAnyActivePointer() || _particleEngine.HasActiveTasks)
        {
            return;
        }
        _isIdleSleeping = true;
        _hoverClearTimer.Stop();
        _pendingHoverClearId = null;
        _enterWatchdogTimer.Stop();
        _particleEngine.PauseForIdle();

        foreach (var vp in _viewports)
        {
            vp.BackdropLayer.SetIdleSleeping(true);
            vp.OpticalDots.FreezeForIdle();
            foreach (var card in vp.MountedCards.Values)
            {
                card.FreezeCompletedAnimationsForIdle();
            }
        }
    }

    public void HideOrbit(bool restoreFocus = true)
    {
        if (!_isVisible && !_viewports.Any(v => v.IsVisible)) return;
        var token = ++_transitionToken;
        _isVisible = false;
        _isLoadingItems = false;
        _isIdleSleeping = false;
        _idleSleepTimer.Stop();
        _enterWatchdogTimer.Stop();
        _hoverClearTimer.Stop();
        _pendingHoverClearId = null;

        if (V15WinQuickLookWindow.Shared.IsPreviewVisible
            && V15WinQuickLookWindow.Shared.CurrentSource == V15WinQuickLookSource.Orbit)
        {
            V15WinQuickLookWindow.Shared.CloseAnimated(restoreSourceFocus: false);
        }

        _perFilterOffsets[_activeFilter] = _scrollOffset;
        _inputHook.Uninstall();
        CancelScrollAnimation();
        CancelFrameAnimation();
        FinalizeAllPendingReservations();
        _particleEngine.StopAll();
        ClearTransientInteractions();

        foreach (var vp in _viewports)
        {
            vp.BackdropLayer.Stop();
            vp.OpticalDots.ResetTransientState();
            vp.DismissToast(immediate: true);
        }

        var restoreHwnd = restoreFocus ? _previousForegroundHwnd : IntPtr.Zero;
        _previousForegroundHwnd = IntPtr.Zero;

        void FinishHide()
        {
            foreach (var vp in _viewports)
            {
                vp.Hide();
                vp.SetRootOpacity(1.0);
            }
            if (restoreHwnd != IntPtr.Zero)
            {
                LumenWin32.RestoreForegroundWindow(restoreHwnd);
            }
            VisibilityChanged?.Invoke(false);
        }

        if (V15WinMotion.IsEnabled && _viewports.Any(v => v.IsVisible))
        {
            var isDark = V15WinMotion.IsDarkTheme;
            var anims = new List<(V15WinOrbitWindow Vp, LumenWin32.RECT FromPx, LumenWin32.RECT ToPx, double FromOp)>(_viewports.Count);
            foreach (var vp in _viewports)
            {
                vp.EnsureNonActivatingAndDwm(isDark, isSliding: true);
                var hwnd = new WindowInteropHelper(vp).Handle;
                LumenWin32.RECT fromPx;
                if (hwnd != IntPtr.Zero && LumenWin32.TryGetWindowBoundsPx(hwnd, out var live))
                {
                    fromPx = live;
                }
                else
                {
                    fromPx = vp.Descriptor.PanelBoundsPx;
                }
                anims.Add((vp, fromPx, vp.OffscreenBoundsPx(), vp.GetRootOpacity()));
            }

            _frameAnimId = _particleEngine.StartValueAnimation(
                V15WinTokens.Shell.ExitDurationMs,
                V15WinTokens.Shell.ExitCurve,
                eased =>
                {
                    if (_transitionToken != token) return;
                    foreach (var (vp, fromPx, toPx, fromOp) in anims)
                    {
                        vp.ApplyPhysicalBounds(LerpRect(fromPx, toPx, eased));
                        vp.SetRootOpacity(fromOp * (1.0 - eased));
                    }
                },
                () =>
                {
                    if (_transitionToken != token) return;
                    _frameAnimId = null;
                    FinishHide();
                });
        }
        else
        {
            FinishHide();
        }
    }

    public void Shutdown()
    {
        if (_disposed) return;
        _disposed = true;
        _isVisible = false;
        _store.RemoveObserver(_storeObserverId);
        _particleEngine.AllTasksCompleted -= ScheduleIdleSleepIfQuiescent;
        _inputHook.Dispose();
        _idleSleepTimer.Stop();
        _hoverClearTimer.Stop();
        _enterWatchdogTimer.Stop();
        CancelScrollAnimation();
        CancelFrameAnimation();
        _particleEngine.StopAll();
        foreach (var vp in _viewports) vp.Teardown();
        _viewports.Clear();
    }

    public void Dispose()
    {
        Shutdown();
        GC.SuppressFinalize(this);
    }

    // MARK: Store Events, Live Capture Aggregation (§16.4, A40-A44) & Undo (§17.2, A50)

    private void HandleStoreEvent(LumenStoreEvent ev)
    {
        if (_disposed) return;
        if (_isVisible) WakeFromIdle(scheduleNextSleep: true);
        switch (ev.Kind)
        {
            case LumenStoreEventKind.ItemsUpdated:
                _isLoadingItems = false;
                UpdateOpticalDots(animated: false);
                if (_suppressNextItemsUpdatedReconcile)
                {
                    _suppressNextItemsUpdatedReconcile = false;
                }
                else if (_isVisible)
                {
                    ReconcileSlotsWithStore(FilteredStoreItems());
                }
                break;

            case LumenStoreEventKind.Error:
                _isLoadingItems = false;
                if (_isVisible)
                {
                    UpdateEmptyLabels();
                }
                break;

            case LumenStoreEventKind.ItemsCaptured:
                if (ev.CapturedItems is { Count: > 0 } captured)
                {
                    HandleLiveCapturedItems(captured);
                }
                break;

            case LumenStoreEventKind.ItemRestored:
                if (ev.RestoredItem is { } restored)
                {
                    HandleRestoredItem(restored);
                }
                break;

            case LumenStoreEventKind.PreferencesUpdated:
                ApplyThemeToAllViewports();
                if (!V15WinMotion.IsEnabled || !_store.Preferences.Particles)
                {
                    FinalizeAllPendingReservations();
                    _particleEngine.StopAll();
                }
                UpdateAllCardStates(animated: false);
                break;
        }
    }

    private void HandleLiveCapturedItems(IReadOnlyList<LumenClipboardItem> captured)
    {
        UpdateOpticalDots(animated: true);
        // Never auto-pop Orbit when hidden, never disturb Quick Look or steal focus (A43, A44)
        if (!_isVisible || captured.Count == 0) return;

        var matching = new List<LumenClipboardItem>();
        foreach (var item in captured)
        {
            var cat = item.GetV15LogicalCategory();
            if (_activeFilter == V15WinLogicalCategory.All || cat == _activeFilter)
            {
                matching.Add(item);
            }
            else
            {
                // Non-matching category: NEVER switch active filter; only pulse dot if visible (A41)
                LeftmostViewport?.OpticalDots.PulseCategoryDot(cat);
            }
        }
        if (matching.Count == 0) return;

        _suppressNextItemsUpdatedReconcile = true;
        var wasEmpty = GetLiveItems().Count == 0;
        var oldGlobalX = CaptureLiveSlotGlobalXMap();
        var scrolledAway = _scrollOffset > V15WinTokens.Rail.PreserveViewportScrollThreshold;

        var inserted = new List<LumenClipboardItem>();
        for (var i = matching.Count - 1; i >= 0; i--)
        {
            var item = matching[i];
            if (_slots.Any(s => string.Equals(s.ItemId, item.Id, StringComparison.Ordinal))) continue;
            _slots.Insert(0, RailSlot.FromLive(item));
            inserted.Add(item);
        }
        if (inserted.Count == 0) return;

        // Preserve existing selection; select new item ONLY if category was empty (A40)
        if (wasEmpty || _selectedClipId is null)
        {
            _selectedClipId = inserted[^1].Id;
        }

        // Preserve scrolled viewport anchor if user is inspecting older items (A41)
        if (scrolledAway)
        {
            var addedSpan = inserted.Count * (_cardWidth + V15WinTokens.Rail.Gap);
            _scrollOffset = ClampScrollOffset(_scrollOffset + addedSpan);
        }

        SyncMountedCardSlices(animated: false);
        UpdateAllCardStates(animated: false);
        UpdateEmptyLabels();

        if (!scrolledAway && V15WinMotion.IsEnabled)
        {
            var excludeSet = new HashSet<string>(inserted.Select(x => x.Id), StringComparer.Ordinal);
            AnimateHorizontalShiftFrom(oldGlobalX, excludeSet);
        }

        if (!scrolledAway)
        {
            foreach (var item in inserted)
            {
                StartCaptureAggregationIfVisible(item);
            }
        }
    }

    private void StartCaptureAggregationIfVisible(LumenClipboardItem item)
    {
        var globalFrameOpt = GetGlobalFrameForSlot(item.Id);
        if (!globalFrameOpt.HasValue) return;
        var globalFrame = globalFrameOpt.Value;
        var visStart = _scrollOffset;
        var visEnd = visStart + TotalViewportRailSpan;
        if (globalFrame.Right <= visStart || globalFrame.Left >= visEnd) return;
        if (!V15WinMotion.IsEnabled) return;

        if (_store.Preferences.Particles)
        {
            var snapshot = CaptureSnapshotForItem(item.Id);
            Color? swatchColor = item.GetV15LogicalCategory() == V15WinLogicalCategory.Color && V15WinColor.TryParseAnyColor(item.EffectiveText, out var c)
                ? c
                : null;
            _aggregatingIds.Add(item.Id);
            SetMountedCardOpacity(item.Id, 0.0);

            _particleEngine.StartCapture(
                item.Id,
                item.GetV15LogicalCategory(),
                swatchColor,
                snapshot,
                globalFrame,
                _store.Preferences.Glow,
                () => GetGlobalFrameForSlot(item.Id),
                () =>
                {
                    _aggregatingIds.Remove(item.Id);
                    SetMountedCardOpacity(item.Id, 1.0);
                });
        }
        else
        {
            // Particles off, motion on: 300ms subtle rise + fade
            foreach (var vp in _viewports)
            {
                if (!vp.MountedCards.TryGetValue(item.Id, out var card)) continue;
                var tt = new TranslateTransform(0, 12);
                card.RenderTransform = tt;
                var dur = TimeSpan.FromMilliseconds(300);
                var ease = new V15WinCubicBezier(0.20, 0.80, 0.20, 1.00).CreateEase();
                tt.BeginAnimation(TranslateTransform.YProperty, new DoubleAnimation(12, 0, dur) { EasingFunction = ease });
                var fade = new DoubleAnimation(0, 1, dur);
                fade.Completed += (_, _) =>
                {
                    card.BeginAnimation(UIElement.OpacityProperty, null);
                    card.RenderTransform = Transform.Identity;
                    card.Opacity = 1.0;
                };
                card.BeginAnimation(UIElement.OpacityProperty, fade);
            }
        }
    }

    // MARK: Two-Phase Soft Dissolution (480ms front + 920ms hold + 420ms reflow, §17.2, §18.4)

    private void RemoveCard(string id)
    {
        var slotIdx = _slots.FindIndex(s => s.IsLive && string.Equals(s.ItemId, id, StringComparison.Ordinal));
        if (slotIdx < 0) return;
        var item = _slots[slotIdx].LiveItem!;

        if (string.Equals(_hoveredCardId, id, StringComparison.Ordinal)) _hoveredCardId = null;
        if (_focusKind is KeyboardFocusTargetKind.Card or KeyboardFocusTargetKind.CloseButton
            && string.Equals(_focusItemId, id, StringComparison.Ordinal))
        {
            _focusKind = KeyboardFocusTargetKind.None;
            _focusItemId = null;
        }

        var globalRectOpt = GetGlobalFrameForSlot(id);
        var isVisibleInRail = globalRectOpt.HasValue
            && globalRectOpt.Value.Right > _scrollOffset
            && globalRectOpt.Value.Left < _scrollOffset + TotalViewportRailSpan;

        var liveBefore = GetLiveItems();
        var liveIdx = liveBefore.FindIndex(x => string.Equals(x.Id, id, StringComparison.Ordinal));
        if (liveIdx < 0) liveIdx = 0;
        var wasSelected = string.Equals(_selectedClipId, id, StringComparison.Ordinal);

        var useTwoPhase = V15WinMotion.IsEnabled && isVisibleInRail && globalRectOpt.HasValue;
        var snapshot = useTwoPhase ? CaptureSnapshotForItem(id) : null;

        // Unmount live card immediately and suppress close button
        foreach (var vp in _viewports)
        {
            if (vp.MountedCards.Remove(id, out var card))
            {
                card.SetSuppressCloseForMotion(true);
                vp.RailCanvas.Children.Remove(card);
            }
        }
        _aggregatingIds.Remove(id);
        _particleEngine.CancelFieldTasks(id);

        if (useTwoPhase && globalRectOpt.HasValue)
        {
            // Phase 1: Lock exact footprint in a non-interactive reservation slot so
            // right-hand cards NEVER change X coordinate until all tail particles extinguish!
            var reservation = new ReservationSlot(item, _cardWidth, V15WinTokens.Rail.Gap);
            _slots[slotIdx] = RailSlot.FromReservation(reservation);

            Color? swatchColor = item.GetV15LogicalCategory() == V15WinLogicalCategory.Color && V15WinColor.TryParseAnyColor(item.EffectiveText, out var sc)
                ? sc
                : null;

            _particleEngine.StartDissolve(
                id,
                item.GetV15LogicalCategory(),
                swatchColor,
                snapshot,
                globalRectOpt.Value,
                _store.Preferences.Particles,
                _store.Preferences.Glow,
                () => GetGlobalFrameForSlot(id),
                () => BeginReservationReflow(reservation));
        }
        else
        {
            _slots.RemoveAt(slotIdx);
        }

        // Immediately advance logical selection & commit store delete (data decoupled from visual hold)
        var liveAfter = GetLiveItems();
        if (wasSelected)
        {
            _selectedClipId = liveAfter.Count == 0 ? null : liveAfter[Math.Min(liveIdx, liveAfter.Count - 1)].Id;
        }
        SyncMountedCardSlices(animated: false);
        UpdateAllCardStates(animated: true);
        UpdateEmptyLabels();

        _suppressNextItemsUpdatedReconcile = true;
        _ = DeleteCardOnServerAsync(id);
    }

    private async Task DeleteCardOnServerAsync(string id)
    {
        var (ok, _) = await _store.DeleteItemAsync(id).ConfigureAwait(false);
        LumenWpfHost.RunOnUi(() =>
        {
            if (_disposed) return;
            UpdateOpticalDots(animated: false);
            if (ok && _isVisible)
            {
                ShowToast("已移除剪贴板记录", showUndo: _store.CanUndoDelete);
            }
        });
    }

    private void BeginReservationReflow(ReservationSlot reservation)
    {
        if (!_slots.Any(s => ReferenceEquals(s.Reservation, reservation))) return;
        if (reservation.IsReflowing) return;
        reservation.IsReflowing = true;

        var startW = reservation.Width;
        var startGap = reservation.Gap;

        // Phase 2: 420ms continuous contraction of width and gap after particles finish (§18.4)
        reservation.ReflowAnimId = _particleEngine.StartValueAnimation(
            V15WinTokens.Particles.DissolveReflowDurationMs,
            V15WinTokens.Particles.DissolveReflowCurve,
            progress =>
            {
                var remaining = Math.Max(0.0, 1.0 - progress);
                reservation.Width = startW * remaining;
                reservation.Gap = startGap * remaining;
                _scrollOffset = ClampScrollOffset(_scrollOffset);
                SyncMountedCardSlices(animated: false);
            },
            () =>
            {
                _slots.RemoveAll(s => ReferenceEquals(s.Reservation, reservation));
                _scrollOffset = ClampScrollOffset(_scrollOffset);
                SyncMountedCardSlices(animated: false);
                UpdateAllCardStates(animated: false);
                UpdateEmptyLabels();
            });
    }

    private void FinalizeAllPendingReservations()
    {
        var any = false;
        foreach (var slot in _slots)
        {
            if (slot.Reservation is { } res)
            {
                _particleEngine.CancelFieldTasks(res.ItemId);
                _particleEngine.CancelValueAnimation(res.ReflowAnimId);
                res.ReflowAnimId = null;
                any = true;
            }
        }
        if (any)
        {
            _slots.RemoveAll(s => !s.IsLive);
            _scrollOffset = ClampScrollOffset(_scrollOffset);
        }
    }

    // MARK: Undo Restoration (§3.4, §17.2, A09, A50)

    private async Task UndoLastDeleteAsync()
    {
        var pendingTargetId = _store.PeekLastUndoItemId();
        var (ok, restored, err) = await _store.UndoLastDeleteAsync().ConfigureAwait(false);
        LumenWpfHost.RunOnUi(() =>
        {
            if (_disposed) return;
            if (ok && restored is not null)
            {
                if (!string.IsNullOrEmpty(pendingTargetId) && !string.Equals(pendingTargetId, restored.Id, StringComparison.Ordinal))
                {
                    CancelReservationById(pendingTargetId);
                }
                if (_isVisible) ShowToast("已恢复记录", showUndo: _store.CanUndoDelete);
            }
            else if (!string.IsNullOrEmpty(err) && _isVisible)
            {
                ShowToast(err, showUndo: false);
            }
        });
    }

    private void CancelReservationById(string oldId)
    {
        var idx = _slots.FindIndex(s => !s.IsLive && string.Equals(s.ItemId, oldId, StringComparison.Ordinal));
        if (idx < 0) return;
        if (_slots[idx].Reservation is { } res)
        {
            _particleEngine.CancelFieldTasks(res.ItemId);
            _particleEngine.CancelValueAnimation(res.ReflowAnimId);
            res.ReflowAnimId = null;
        }
        _slots.RemoveAt(idx);
    }

    private void HandleRestoredItem(LumenClipboardItem restored)
    {
        UpdateOpticalDots(animated: true);
        if (!_isVisible) return;

        var restoredCat = restored.GetV15LogicalCategory();
        var belongs = _activeFilter == V15WinLogicalCategory.All || restoredCat == _activeFilter;
        if (!belongs)
        {
            // Cross-category undo: update count & pulse dot without polluting current filter (A09)
            LeftmostViewport?.OpticalDots.PulseCategoryDot(restoredCat);
            _suppressNextItemsUpdatedReconcile = true;
            return;
        }

        _suppressNextItemsUpdatedReconcile = true;

        // Case 1: Undo during active dissolve or reflow -> reclaim reservation slot in place (A50)
        var resIdx = _slots.FindIndex(s => !s.IsLive && string.Equals(s.ItemId, restored.Id, StringComparison.Ordinal));
        if (resIdx >= 0 && _slots[resIdx].Reservation is { } res)
        {
            _particleEngine.CancelFieldTasks(res.ItemId);
            _particleEngine.CancelValueAnimation(res.ReflowAnimId);
            res.ReflowAnimId = null;
            _slots[resIdx] = RailSlot.FromLive(restored);
            _selectedClipId = restored.Id;
            SyncMountedCardSlices(animated: false);
            UpdateAllCardStates(animated: true);
            UpdateEmptyLabels();
            StartCaptureAggregationIfVisible(restored);
            ScrollCardIntoView(restored.Id, animated: true);
            return;
        }

        // Case 2: Already finalized -> reinsert at original logical sequence position
        var oldGlobalX = CaptureLiveSlotGlobalXMap();
        var filtered = FilteredStoreItems();
        var desiredLiveIdx = filtered.FindIndex(x => string.Equals(x.Id, restored.Id, StringComparison.Ordinal));
        if (desiredLiveIdx < 0) desiredLiveIdx = 0;

        if (!_slots.Any(s => string.Equals(s.ItemId, restored.Id, StringComparison.Ordinal)))
        {
            var insertIdx = SlotIndexForLiveIndex(desiredLiveIdx);
            _slots.Insert(insertIdx, RailSlot.FromLive(restored));
        }

        _selectedClipId = restored.Id;
        SyncMountedCardSlices(animated: false);
        UpdateAllCardStates(animated: true);
        UpdateEmptyLabels();
        if (V15WinMotion.IsEnabled)
        {
            AnimateHorizontalShiftFrom(oldGlobalX, new HashSet<string>(StringComparer.Ordinal) { restored.Id });
        }
        ScrollCardIntoView(restored.Id, animated: true);
        StartCaptureAggregationIfVisible(restored);
    }

    // MARK: Category Switching & Optical Dots (§3.2, A05, A06, A20-A23)

    private List<LumenClipboardItem> FilteredStoreItems(V15WinLogicalCategory? cat = null)
    {
        var target = cat ?? _activeFilter;
        if (target == V15WinLogicalCategory.All) return _store.Items.ToList();
        return _store.Items.Where(x => x.GetV15LogicalCategory() == target).ToList();
    }

    private Dictionary<V15WinLogicalCategory, int> ComputeCategoryCounts()
    {
        var map = new Dictionary<V15WinLogicalCategory, int> { [V15WinLogicalCategory.All] = _store.Items.Count };
        foreach (var item in _store.Items)
        {
            var cat = item.GetV15LogicalCategory();
            map[cat] = map.TryGetValue(cat, out var cur) ? cur + 1 : 1;
        }
        return map;
    }

    private void UpdateOpticalDots(bool animated)
    {
        LeftmostViewport?.OpticalDots.UpdateState(_activeFilter, ComputeCategoryCounts(), animated);
    }

    private void SelectCategory(V15WinLogicalCategory next)
    {
        WakeFromIdle(scheduleNextSleep: true);
        if (next == _activeFilter) return;
        var movingDown = (int)next > (int)_activeFilter;

        CancelScrollAnimation();
        FinalizeAllPendingReservations();
        _particleEngine.StopAll();
        foreach (var vp in _viewports) vp.PlayCategoryExitGhost(movingDown);

        _perFilterOffsets[_activeFilter] = _scrollOffset;
        _activeFilter = next;
        ClearTransientInteractions(preserveDotsFocus: _focusKind == KeyboardFocusTargetKind.Dots);

        _slots.Clear();
        foreach (var item in FilteredStoreItems(next)) _slots.Add(RailSlot.FromLive(item));
        ReconcileSelection();
        _scrollOffset = ClampScrollOffset(GetSavedScrollOffset(next));

        SyncMountedCardSlices(animated: false);
        UpdateAllCardStates(animated: false);
        UpdateEmptyLabels();
        UpdateOpticalDots(animated: true);

        if (_selectedClipId is not null)
        {
            ScrollCardIntoView(_selectedClipId, animated: false);
        }
        foreach (var vp in _viewports) vp.PlayCategoryEnterSlide(movingDown);
    }

    // MARK: Multi-Display Viewports & Hot-Plug (§4, A01-A04, A70)

    private void RebuildViewports(bool isShowing)
    {
        var descriptors = V15WinDisplayTopology.ComputeViewports();
        var existingById = _viewports.ToDictionary(v => v.Descriptor.Id, StringComparer.Ordinal);
        var nextList = new List<V15WinOrbitWindow>(descriptors.Count);

        foreach (var desc in descriptors)
        {
            V15WinOrbitWindow vp;
            if (existingById.Remove(desc.Id, out var reused))
            {
                reused.ApplyDescriptor(desc);
                vp = reused;
            }
            else
            {
                vp = new V15WinOrbitWindow(desc);
                WireViewport(vp);
                vp.ParticlesOverlay.AttachEngine(_particleEngine);
            }
            nextList.Add(vp);
        }

        foreach (var obsolete in existingById.Values)
        {
            obsolete.Teardown();
        }

        _viewports.Clear();
        _viewports.AddRange(nextList);
        UpdateMetricsFromDescriptors(descriptors);

        foreach (var vp in _viewports)
        {
            vp.ParticlesOverlay.AttachEngine(_particleEngine);
            if (isShowing)
            {
                vp.ApplyPhysicalBounds(vp.Descriptor.PanelBoundsPx);
            }
        }
    }

    private void UpdateMetricsFromDescriptors(List<V15WinViewportDescriptor> descriptors)
    {
        if (descriptors.Count == 0) return;
        var reference = descriptors.FirstOrDefault(d => d.IsPrimaryViewport);
        if (string.IsNullOrEmpty(reference.Id)) reference = descriptors[0];
        var commonH = descriptors.Min(d => d.PanelDip.Height);
        _cardWidth = V15WinTokens.Card.WidthForRailWidth(reference.RailSpanWidth);
        _cardHeight = V15WinTokens.Card.HeightForPanelHeight(commonH);
        var availV = Math.Max(_cardHeight, commonH - V15WinTokens.Rail.PaddingTop - V15WinTokens.Rail.PaddingBottom);
        _cardOriginY = V15WinTokens.Rail.PaddingTop + Math.Floor((availV - _cardHeight) * 0.5);
    }

    private void HandleDisplayTopologyChanged()
    {
        if (_disposed) return;
        CancelScrollAnimation();
        CancelFrameAnimation();
        FinalizeAllPendingReservations();
        _particleEngine.StopAll();

        var wasVisible = _isVisible;
        RebuildViewports(isShowing: wasVisible);
        ApplyThemeToAllViewports();
        _scrollOffset = ClampScrollOffset(_scrollOffset);

        if (wasVisible)
        {
            var isDark = V15WinMotion.IsDarkTheme;
            foreach (var vp in _viewports)
            {
                if (!vp.IsVisible) vp.Show();
                vp.EnsureNonActivatingAndDwm(isDark);
                vp.ApplyPhysicalBounds(vp.Descriptor.PanelBoundsPx);
                vp.SetRootOpacity(1.0);
            }
            SyncMountedCardSlices(animated: false);
            UpdateAllCardStates(animated: false);
            UpdateEmptyLabels();
            UpdateOpticalDots(animated: false);
        }
    }

    private void WireViewport(V15WinOrbitWindow vp)
    {
        vp.CloseRequested += () => HideOrbit(restoreFocus: true);
        vp.ToastUndoRequested += () => { WakeFromIdle(scheduleNextSleep: true); _ = UndoLastDeleteAsync(); };
        vp.OpticalDots.CategorySelected += SelectCategory;
        vp.OpticalDots.PointerInsideChanged += inside =>
        {
            if (inside) WakeFromIdle(scheduleNextSleep: false);
            else ScheduleIdleSleepIfQuiescent();
        };
        vp.PointerInsideChanged += inside =>
        {
            if (inside) WakeFromIdle(scheduleNextSleep: false);
            else ScheduleIdleSleepIfQuiescent();
        };
        vp.PointerActivity += () => WakeFromIdle(scheduleNextSleep: false);
        vp.ShiftWheelScrolled += delta =>
        {
            WakeFromIdle(scheduleNextSleep: true);
            LeftmostViewport?.OpticalDots.HandleTypeWheelDelta(delta);
        };
        vp.RailWheelScrolled += delta =>
        {
            WakeFromIdle(scheduleNextSleep: true);
            ScrollByDelta(delta);
        };
        vp.DragPanBegan += () =>
        {
            WakeFromIdle(scheduleNextSleep: false);
            CancelScrollAnimation();
            return _scrollOffset;
        };
        vp.DragPanMoved += nextOffset =>
        {
            WakeFromIdle(scheduleNextSleep: false);
            SetGlobalScrollOffset(nextOffset, animated: false);
        };
        vp.DisplayTopologyChanged += HandleDisplayTopologyChanged;
    }

    private void ApplyThemeToAllViewports(bool isSliding = false)
    {
        var isDark = V15WinMotion.IsDarkTheme;
        var particles = _store.Preferences.Particles;
        var glow = _store.Preferences.Glow;
        var live = GetLiveItems();
        foreach (var vp in _viewports)
        {
            vp.ApplyAppearance(isDark, particles, glow, _isVisible, isSliding);
            foreach (var card in vp.MountedCards.Values)
            {
                var idx = live.FindIndex(x => string.Equals(x.Id, card.Item.Id, StringComparison.Ordinal));
                card.Update(card.Item, Math.Max(0, idx), isDark, glow);
            }
        }
    }

    // MARK: Global Rail Geometry, Virtualization & Scroll Sync (A01-A03, A17)

    private (List<Rect> Frames, double TotalSpan) ComputeGlobalSlotGeometry()
    {
        var frames = new List<Rect>(_slots.Count);
        var cursorX = V15WinTokens.Rail.PaddingLeft;
        var y = _cardOriginY;

        for (var i = 0; i < _slots.Count; i++)
        {
            var slot = _slots[i];
            double w;
            double g;
            if (slot.IsLive)
            {
                w = _cardWidth;
                g = (i < _slots.Count - 1) ? V15WinTokens.Rail.Gap : 0.0;
            }
            else
            {
                w = slot.Reservation!.Width;
                g = (i < _slots.Count - 1) ? slot.Reservation.Gap : 0.0;
            }
            frames.Add(new Rect(cursorX, y, Math.Max(0.0, w), _cardHeight));
            cursorX += w + g;
        }

        return (frames, cursorX + V15WinTokens.Rail.PaddingRight);
    }

    private Rect? GetGlobalFrameForSlot(string itemId)
    {
        var idx = _slots.FindIndex(s => string.Equals(s.ItemId, itemId, StringComparison.Ordinal));
        if (idx < 0) return null;
        var (frames, _) = ComputeGlobalSlotGeometry();
        if (idx >= frames.Count) return null;
        var raw = frames[idx];
        return new Rect(raw.X - _scrollOffset, raw.Y, raw.Width, raw.Height);
    }

    private double MaxScrollOffset(double? totalSpan = null)
    {
        var span = totalSpan ?? ComputeGlobalSlotGeometry().TotalSpan;
        return Math.Max(0.0, span - TotalViewportRailSpan);
    }

    private double ClampScrollOffset(double proposed, double? totalSpan = null)
        => Math.Clamp(proposed, 0.0, MaxScrollOffset(totalSpan));

    private double GetSavedScrollOffset(V15WinLogicalCategory filter)
        => _perFilterOffsets.TryGetValue(filter, out var off) ? off : 0.0;

    private void ScrollByDelta(double delta)
    {
        CancelScrollAnimation();
        SetGlobalScrollOffset(_scrollOffset + delta, animated: false);
    }

    private void SetGlobalScrollOffset(double target, bool animated)
    {
        var clamped = ClampScrollOffset(target);
        if (!animated || !V15WinMotion.IsEnabled || Math.Abs(clamped - _scrollOffset) < 0.5)
        {
            _scrollOffset = clamped;
            SyncMountedCardSlices(animated: false);
            return;
        }
        CancelScrollAnimation();
        var start = _scrollOffset;
        _scrollAnimId = _particleEngine.StartValueAnimation(
            280.0,
            new V15WinCubicBezier(0.18, 0.85, 0.25, 1.00),
            p =>
            {
                _scrollOffset = start + (clamped - start) * p;
                SyncMountedCardSlices(animated: false);
            },
            () =>
            {
                _scrollOffset = clamped;
                _scrollAnimId = null;
                SyncMountedCardSlices(animated: false);
            });
    }

    private void CancelScrollAnimation()
    {
        _particleEngine.CancelValueAnimation(_scrollAnimId);
        _scrollAnimId = null;
    }

    private void CancelFrameAnimation()
    {
        _particleEngine.CancelValueAnimation(_frameAnimId);
        _frameAnimId = null;
    }

    private void ScrollCardIntoView(string itemId, bool animated)
    {
        var idx = _slots.FindIndex(s => string.Equals(s.ItemId, itemId, StringComparison.Ordinal));
        if (idx < 0) return;
        var (frames, totalSpan) = ComputeGlobalSlotGeometry();
        if (idx >= frames.Count) return;

        var rect = frames[idx];
        var visLeft = _scrollOffset;
        var visRight = visLeft + TotalViewportRailSpan;

        double target;
        if (rect.Left < visLeft + 18.0)
        {
            target = rect.Left - V15WinTokens.Rail.PaddingRight;
        }
        else if (rect.Right > visRight - 18.0)
        {
            target = rect.Right - TotalViewportRailSpan + V15WinTokens.Rail.PaddingRight;
        }
        else
        {
            return;
        }
        SetGlobalScrollOffset(ClampScrollOffset(target, totalSpan), animated);
    }

    /// <summary>
    /// Mounts ONLY the live card slices intersecting each physical display's railRange
    /// (with 1-card buffer), positioning each at localX = (globalX - scrollOffset) - railRangeLower.
    /// </summary>
    private void SyncMountedCardSlices(bool animated)
    {
        var (frames, totalSpan) = ComputeGlobalSlotGeometry();
        _scrollOffset = ClampScrollOffset(_scrollOffset, totalSpan);

        var isDark = V15WinMotion.IsDarkTheme;
        var glow = _store.Preferences.Glow;
        var margin = _cardWidth + V15WinTokens.Rail.Gap;

        var liveIndexById = new Dictionary<string, int>(StringComparer.Ordinal);
        var liveCounter = 0;
        foreach (var slot in _slots)
        {
            if (slot.IsLive) liveIndexById[slot.ItemId] = liveCounter++;
        }

        foreach (var vp in _viewports)
        {
            var lower = vp.Descriptor.RailRangeLower;
            var upper = vp.Descriptor.RailRangeUpper;
            var activeIds = new HashSet<string>(StringComparer.Ordinal);

            for (var i = 0; i < _slots.Count && i < frames.Count; i++)
            {
                var slot = _slots[i];
                if (!slot.IsLive) continue;
                var item = slot.LiveItem!;
                var g = frames[i];
                var scrolledMinX = g.Left - _scrollOffset;
                var scrolledMaxX = g.Right - _scrollOffset;

                if (scrolledMaxX < lower - margin || scrolledMinX > upper + margin) continue;

                var localX = scrolledMinX - lower;
                var liveIdx = liveIndexById.TryGetValue(item.Id, out var li) ? li : 0;
                activeIds.Add(item.Id);

                if (vp.MountedCards.TryGetValue(item.Id, out var existing))
                {
                    existing.Width = g.Width;
                    existing.Height = g.Height;
                    Canvas.SetLeft(existing, localX);
                    Canvas.SetTop(existing, g.Y);
                    existing.Update(item, liveIdx, isDark, glow);
                    existing.Opacity = _aggregatingIds.Contains(item.Id) ? 0.0 : 1.0;
                }
                else
                {
                    var card = new V15WinOrbitCardControl(item)
                    {
                        Width = g.Width,
                        Height = g.Height,
                        Opacity = _aggregatingIds.Contains(item.Id) ? 0.0 : 1.0
                    };
                    Canvas.SetLeft(card, localX);
                    Canvas.SetTop(card, g.Y);
                    card.Update(item, liveIdx, isDark, glow);
                    WireCard(card);
                    vp.RailCanvas.Children.Add(card);
                    vp.MountedCards[item.Id] = card;
                }
            }

            // Virtualization recycling for offscreen cards (A17)
            var stale = vp.MountedCards.Keys.Where(k => !activeIds.Contains(k)).ToArray();
            foreach (var s in stale)
            {
                if (vp.MountedCards.Remove(s, out var removed))
                {
                    vp.RailCanvas.Children.Remove(removed);
                }
            }
        }

        UpdateAllCardStates(animated);
    }

    private void WireCard(V15WinOrbitCardControl card)
    {
        card.HoverChanged += HandleCardHoverChanged;
        card.PasteRequested += id => _ = PasteAndDismissAsync(id);
        card.RemoveRequested += RemoveCard;
        card.ContextMenuRequested += PresentContextMenu;
    }

    private void UpdateAllCardStates(bool animated)
    {
        var live = GetLiveItems();
        var selIdx = live.FindIndex(x => string.Equals(x.Id, _selectedClipId, StringComparison.Ordinal));

        foreach (var vp in _viewports)
        {
            foreach (var (id, card) in vp.MountedCards)
            {
                var idx = live.FindIndex(x => string.Equals(x.Id, id, StringComparison.Ordinal));
                var isSel = string.Equals(id, _selectedClipId, StringComparison.Ordinal);
                var isNear = selIdx >= 0 && idx >= 0 && Math.Abs(idx - selIdx) == 1;
                var isHovered = string.Equals(id, _hoveredCardId, StringComparison.Ordinal);
                var isKeyCard = _focusKind == KeyboardFocusTargetKind.Card && string.Equals(_focusItemId, id, StringComparison.Ordinal);
                var isKeyClose = _focusKind == KeyboardFocusTargetKind.CloseButton && string.Equals(_focusItemId, id, StringComparison.Ordinal);

                Panel.SetZIndex(card, isSel ? 3 : (isHovered || isKeyCard || isKeyClose ? 2 : 1));
                card.SetInteractionState(isSel, isNear, isHovered, isKeyCard, isKeyClose, animated);
            }
        }
    }

    private void HandleCardHoverChanged(string itemId, bool entered)
    {
        if (entered)
        {
            WakeFromIdle(scheduleNextSleep: false);
            _hoverClearTimer.Stop();
            _pendingHoverClearId = null;
            if (!string.Equals(_hoveredCardId, itemId, StringComparison.Ordinal))
            {
                _hoveredCardId = itemId;
                _selectedClipId = itemId;
                UpdateAllCardStates(animated: true);
            }
        }
        else if (string.Equals(_hoveredCardId, itemId, StringComparison.Ordinal))
        {
            _pendingHoverClearId = itemId;
            _hoverClearTimer.Stop();
            _hoverClearTimer.Start();
        }
    }

    private void ReconcileSlotsWithStore(List<LumenClipboardItem> storeItems)
    {
        var pendingRes = new List<(int OrigIdx, ReservationSlot Res)>();
        var resIds = new HashSet<string>(StringComparer.Ordinal);
        for (var i = 0; i < _slots.Count; i++)
        {
            if (_slots[i].Reservation is { } r)
            {
                pendingRes.Add((i, r));
                resIds.Add(r.ItemId);
            }
        }

        _slots.Clear();
        foreach (var item in storeItems)
        {
            if (!resIds.Contains(item.Id)) _slots.Add(RailSlot.FromLive(item));
        }
        foreach (var (origIdx, res) in pendingRes)
        {
            _slots.Insert(Math.Clamp(origIdx, 0, _slots.Count), RailSlot.FromReservation(res));
        }

        ReconcileSelection();
        SyncMountedCardSlices(animated: false);
        UpdateEmptyLabels();
    }

    private void ReconcileSelection()
    {
        var live = GetLiveItems();
        if (_selectedClipId is not null && live.Any(x => string.Equals(x.Id, _selectedClipId, StringComparison.Ordinal)))
        {
            return;
        }
        _selectedClipId = live.Count > 0 ? live[0].Id : null;
    }

    private List<LumenClipboardItem> GetLiveItems()
    {
        var list = new List<LumenClipboardItem>(_slots.Count);
        foreach (var s in _slots)
        {
            if (s.LiveItem is { } item) list.Add(item);
        }
        return list;
    }

    private void UpdateEmptyLabels()
    {
        var isEmpty = _slots.Count == 0;
        string message;
        if (!_store.IsConfigured)
        {
            message = "尚未连接 AIH 剪贴板服务 · 请启动服务或按 Alt+↵ 打开管理窗口";
        }
        else if (_isLoadingItems)
        {
            message = "正在加载剪贴板历史…";
        }
        else if (!string.IsNullOrWhiteSpace(_store.LastError))
        {
            message = $"无法连接 AIH 剪贴板服务（{_store.LastError}）· 按 Alt+↵ 打开管理窗口";
        }
        else
        {
            message = _activeFilter == V15WinLogicalCategory.All ? "暂无剪贴板记录" : "该类型暂无记录";
        }
        var primary = PrimaryViewport;
        foreach (var vp in _viewports)
        {
            vp.SetEmptyStateVisible(isEmpty && ReferenceEquals(vp, primary), message);
        }
    }

    private void AnimateCardsArrivalStagger()
    {
        if (!V15WinMotion.IsEnabled) return;
        var live = GetLiveItems();
        var dur = TimeSpan.FromMilliseconds(V15WinTokens.Shell.CardArrivalDurationMs);
        var ease = V15WinTokens.Shell.CardArrivalCurve.CreateEase();

        foreach (var vp in _viewports)
        {
            foreach (var (id, card) in vp.MountedCards)
            {
                var idx = live.FindIndex(x => string.Equals(x.Id, id, StringComparison.Ordinal));
                if (idx < 0) continue;
                var clamped = Math.Min(idx, V15WinTokens.Shell.CardArrivalMaxStaggerIndex);
                var delay = TimeSpan.FromMilliseconds(clamped * V15WinTokens.Shell.CardArrivalStaggerMs);

                var tt = new TranslateTransform(0, V15WinTokens.Shell.CardArrivalOffsetY);
                card.RenderTransform = tt;
                card.Opacity = 0.0;

                tt.BeginAnimation(TranslateTransform.YProperty, new DoubleAnimation(V15WinTokens.Shell.CardArrivalOffsetY, 0.0, dur)
                {
                    BeginTime = delay,
                    EasingFunction = ease,
                    FillBehavior = FillBehavior.Stop
                });
                var fade = new DoubleAnimation(0.0, 1.0, dur)
                {
                    BeginTime = delay,
                    EasingFunction = ease
                };
                fade.Completed += (_, _) =>
                {
                    card.BeginAnimation(UIElement.OpacityProperty, null);
                    card.RenderTransform = Transform.Identity;
                    card.Opacity = _aggregatingIds.Contains(id) ? 0.0 : 1.0;
                };
                card.BeginAnimation(UIElement.OpacityProperty, fade);
            }
        }
    }

    private Dictionary<string, double> CaptureLiveSlotGlobalXMap()
    {
        var (frames, _) = ComputeGlobalSlotGeometry();
        var map = new Dictionary<string, double>(StringComparer.Ordinal);
        for (var i = 0; i < _slots.Count && i < frames.Count; i++)
        {
            if (_slots[i].LiveItem is { } item)
            {
                map[item.Id] = frames[i].Left - _scrollOffset;
            }
        }
        return map;
    }

    private void AnimateHorizontalShiftFrom(Dictionary<string, double> oldGlobalX, HashSet<string> excludingIds)
    {
        var (frames, _) = ComputeGlobalSlotGeometry();
        var newGlobalX = new Dictionary<string, double>(StringComparer.Ordinal);
        for (var i = 0; i < _slots.Count && i < frames.Count; i++)
        {
            if (_slots[i].LiveItem is { } item)
            {
                newGlobalX[item.Id] = frames[i].Left - _scrollOffset;
            }
        }

        var dur = TimeSpan.FromMilliseconds(V15WinTokens.Particles.CaptureReflowDurationMs);
        var ease = V15WinTokens.Particles.CaptureReflowCurve.CreateEase();

        foreach (var vp in _viewports)
        {
            foreach (var (id, card) in vp.MountedCards)
            {
                if (excludingIds.Contains(id)) continue;
                if (!oldGlobalX.TryGetValue(id, out var prevX) || !newGlobalX.TryGetValue(id, out var nextX)) continue;
                var dx = prevX - nextX;
                if (Math.Abs(dx) <= 0.5) continue;

                var tt = new TranslateTransform(dx, 0);
                card.RenderTransform = tt;
                var anim = new DoubleAnimation(dx, 0.0, dur) { EasingFunction = ease };
                anim.Completed += (_, _) => card.RenderTransform = Transform.Identity;
                tt.BeginAnimation(TranslateTransform.XProperty, anim);
            }
        }
    }

    private BitmapSource? CaptureSnapshotForItem(string itemId)
    {
        foreach (var vp in _viewports)
        {
            if (vp.MountedCards.TryGetValue(itemId, out var card))
            {
                var snap = card.CaptureCardSurfaceSnapshot();
                if (snap is not null) return snap;
            }
        }
        return null;
    }

    private void SetMountedCardOpacity(string itemId, double opacity)
    {
        foreach (var vp in _viewports)
        {
            if (vp.MountedCards.TryGetValue(itemId, out var card))
            {
                card.BeginAnimation(UIElement.OpacityProperty, null);
                card.Opacity = opacity;
            }
        }
    }

    private int SlotIndexForLiveIndex(int desiredLiveIdx)
    {
        var seen = 0;
        for (var i = 0; i < _slots.Count; i++)
        {
            if (seen >= desiredLiveIdx) return i;
            if (_slots[i].IsLive) seen++;
        }
        return _slots.Count;
    }

    private void ClearTransientInteractions(bool preserveDotsFocus = false)
    {
        _hoverClearTimer.Stop();
        _pendingHoverClearId = null;
        _hoveredCardId = null;
        if (!preserveDotsFocus)
        {
            _focusKind = KeyboardFocusTargetKind.None;
            _focusItemId = null;
            LeftmostViewport?.OpticalDots.ClearKeyboardFocus();
        }
    }

    // MARK: Paste, Toast & Context Menu

    private async Task PasteAndDismissAsync(string id)
    {
        _selectedClipId = id;
        foreach (var vp in _viewports)
        {
            if (vp.MountedCards.TryGetValue(id, out var card)) card.PlayPasteConfirmation();
        }

        var (ok, err) = await _store.CopyToOsClipboardAsync(id).ConfigureAwait(false);
        LumenWpfHost.RunOnUi(() =>
        {
            if (_disposed) return;
            if (ok)
            {
                HideOrbit(restoreFocus: true);
            }
            else
            {
                foreach (var vp in _viewports)
                {
                    if (vp.MountedCards.TryGetValue(id, out var card)) card.ResetPasteConfirmation();
                }
                SyncMountedCardSlices(animated: false);
                ShowToast($"复制失败：{err}", showUndo: false);
            }
        });
    }

    private void ShowToast(string message, bool showUndo)
    {
        var cursor = LumenWin32.GetCursorPositionPx();
        var target = _viewports.FirstOrDefault(v => v.Descriptor.BoundsPx.Contains(cursor.X, cursor.Y)) ?? PrimaryViewport;
        if (target is null) return;
        foreach (var vp in _viewports)
        {
            if (!ReferenceEquals(vp, target)) vp.DismissToast(immediate: true);
        }
        target.ShowToast(message, showUndo);
    }

    private void PresentContextMenu(string id, FrameworkElement placementTarget)
    {
        _selectedClipId = id;
        UpdateAllCardStates(animated: false);

        var item = _store.Items.FirstOrDefault(x => string.Equals(x.Id, id, StringComparison.Ordinal));
        var menu = new ContextMenu { PlacementTarget = placementTarget };

        var paste = new MenuItem { Header = "复制到剪贴板 (↵)" };
        paste.Click += (_, _) => _ = PasteAndDismissAsync(id);

        var peek = new MenuItem { Header = "完整预览 (Space)" };
        peek.Click += (_, _) => OpenQuickLook(id);

        var pin = new MenuItem { Header = item?.Pinned == true ? "取消固定" : "固定记录" };
        pin.Click += (_, _) => _ = _store.TogglePinAsync(id);

        var openApp = new MenuItem { Header = "在管理窗口查看 (Alt+↵)" };
        openApp.Click += (_, _) => OpenWorkspacePreservingSelection(id);

        var remove = new MenuItem { Header = "移除记录 (Delete)" };
        remove.Click += (_, _) => RemoveCard(id);

        menu.Items.Add(paste);
        menu.Items.Add(peek);
        menu.Items.Add(pin);
        menu.Items.Add(openApp);
        menu.Items.Add(new Separator());
        menu.Items.Add(remove);

        _isContextMenuOpen = true;
        WakeFromIdle(scheduleNextSleep: false);
        menu.Closed += (_, _) =>
        {
            _isContextMenuOpen = false;
            ScheduleIdleSleepIfQuiescent();
        };
        menu.IsOpen = true;
    }

    private void OpenQuickLook(string id)
    {
        var queue = FilteredStoreItems();
        if (queue.Count == 0) return;
        V15WinQuickLookWindow.Shared.Open(
            queue,
            id,
            V15WinQuickLookSource.Orbit,
            onOrbitPasteSucceeded: _ => HideOrbit(restoreFocus: true));
    }

    private void OpenWorkspacePreservingSelection(string? id)
    {
        HideOrbit(restoreFocus: false);
        if (OpenWorkspaceWithSelectionRequested is not null)
        {
            OpenWorkspaceWithSelectionRequested.Invoke(id);
        }
        else
        {
            OpenWorkspaceRequested?.Invoke();
        }
    }

    // MARK: Non-Activating Global Input Hook & Full README §3.3 Keyboard Map

    private void InstallInputHook()
    {
        _inputHook.Install(HandleGlobalVirtualKey, HandleGlobalMouseDown);
    }

    private void HandleGlobalMouseDown(int screenX, int screenY)
    {
        if (!_isVisible || _isContextMenuOpen) return;
        if (Environment.TickCount64 - _shownAtTickMs < 180) return;
        if (V15WinQuickLookWindow.Shared.IsPreviewVisible) return;

        foreach (var vp in _viewports)
        {
            if (!vp.IsVisible) continue;
            var hwnd = new WindowInteropHelper(vp).Handle;
            if (hwnd != IntPtr.Zero && LumenWin32.TryGetWindowBoundsPx(hwnd, out var rect) && rect.Contains(screenX, screenY))
            {
                return;
            }
        }
        HideOrbit(restoreFocus: false);
    }

    private bool HandleGlobalVirtualKey(int vkCode, bool ctrl, bool alt, bool shift)
    {
        if (!_isVisible) return false;
        if (V15WinQuickLookWindow.Shared.IsPreviewVisible) return false;

        // Alt+V toggles Orbit off while active (§3.3).
        // When RegisterHotKey already owns Alt+V, let it pass through so Win32 handles
        // non-repeat toggling and suppresses foreground Alt menu-bar activation cleanly.
        if (alt && !ctrl && !shift && vkCode == 0x56) // VK_V
        {
            if (GlobalAltVHotKeyActive) return false;
            if (Environment.TickCount64 - _shownAtTickMs < 260) return true;
            LumenWpfHost.RunOnUi(() => HideOrbit(restoreFocus: true));
            return true;
        }

        // Alt+Enter opens Native Library preserving selection (§3.3, A21)
        if (alt && !ctrl && !shift && vkCode == 0x0D) // VK_RETURN
        {
            LumenWpfHost.RunOnUi(() => OpenWorkspacePreservingSelection(_selectedClipId));
            return true;
        }

        if (alt) return false;

        // Ctrl+Z undo (§3.3, A09, A50)
        if (ctrl && !shift && vkCode == 0x5A) // VK_Z
        {
            if (_store.CanUndoDelete)
            {
                LumenWpfHost.RunOnUi(() => _ = UndoLastDeleteAsync());
                return true;
            }
            return false;
        }

        if (ctrl) return false;

        switch (vkCode)
        {
            case 0x1B: // VK_ESCAPE
                LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); HandleEscapeChain(); });
                return true;

            case 0x09: // VK_TAB (Tab / Shift+Tab cycles Optical Dots <-> Card <-> Close Button)
                LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); CycleKeyboardFocus(reverse: shift); });
                return true;

            case 0x26: // VK_UP -> previous category or dot keyboard focus
                if (Environment.TickCount64 - _shownAtTickMs < 180) return false;
                LumenWpfHost.RunOnUi(() =>
                {
                    WakeFromIdle(scheduleNextSleep: true);
                    var dots = LeftmostViewport?.OpticalDots;
                    if (dots is null) return;
                    if (_focusKind == KeyboardFocusTargetKind.Dots) dots.MoveKeyboardFocus(-1);
                    else dots.StepCategory(-1);
                });
                return true;

            case 0x28: // VK_DOWN -> next category or dot keyboard focus
                if (Environment.TickCount64 - _shownAtTickMs < 180) return false;
                LumenWpfHost.RunOnUi(() =>
                {
                    WakeFromIdle(scheduleNextSleep: true);
                    var dots = LeftmostViewport?.OpticalDots;
                    if (dots is null) return;
                    if (_focusKind == KeyboardFocusTargetKind.Dots) dots.MoveKeyboardFocus(1);
                    else dots.StepCategory(1);
                });
                return true;

            case 0x25: // VK_LEFT -> previous card
                LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); StepCardSelection(-1); });
                return true;

            case 0x27: // VK_RIGHT -> next card
                LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); StepCardSelection(1); });
                return true;

            case 0x24: // VK_HOME -> first card in active category
                LumenWpfHost.RunOnUi(() =>
                {
                    WakeFromIdle(scheduleNextSleep: true);
                    var live = GetLiveItems();
                    if (live.Count > 0) SelectCardByKeyboard(live[0].Id);
                });
                return true;

            case 0x23: // VK_END -> last card in active category
                LumenWpfHost.RunOnUi(() =>
                {
                    WakeFromIdle(scheduleNextSleep: true);
                    var live = GetLiveItems();
                    if (live.Count > 0) SelectCardByKeyboard(live[^1].Id);
                });
                return true;

            case 0x0D: // VK_RETURN
                LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); HandleEnterKey(); });
                return true;

            case 0x20: // VK_SPACE
                LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); HandleSpaceKey(); });
                return true;

            case 0x2E: // VK_DELETE
            case 0x08: // VK_BACK
                LumenWpfHost.RunOnUi(() =>
                {
                    WakeFromIdle(scheduleNextSleep: true);
                    if (_focusKind == KeyboardFocusTargetKind.Dots) return;
                    if (_selectedClipId is not null) RemoveCard(_selectedClipId);
                });
                return true;

            default:
            {
                if (_focusKind == KeyboardFocusTargetKind.Dots) return false;
                var digit = vkCode is >= 0x31 and <= 0x39 ? vkCode - 0x30
                    : (vkCode is >= 0x61 and <= 0x69 ? vkCode - 0x60 : 0);
                if (digit is >= 1 and <= 9)
                {
                    LumenWpfHost.RunOnUi(() => { WakeFromIdle(scheduleNextSleep: true); QuickPasteDigit(digit); });
                    return true;
                }
                return false;
            }
        }
    }

    private void HandleEscapeChain()
    {
        if (_isContextMenuOpen)
        {
            _isContextMenuOpen = false;
            return;
        }
        if (V15WinQuickLookWindow.Shared.IsPreviewVisible)
        {
            V15WinQuickLookWindow.Shared.CloseAnimated(restoreSourceFocus: true);
            return;
        }
        HideOrbit(restoreFocus: true);
    }

    private void HandleEnterKey()
    {
        switch (_focusKind)
        {
            case KeyboardFocusTargetKind.Dots:
                _ = LeftmostViewport?.OpticalDots.ActivateFocusedDot();
                break;
            case KeyboardFocusTargetKind.CloseButton:
                if (_focusItemId is not null) RemoveCard(_focusItemId);
                break;
            case KeyboardFocusTargetKind.Card:
                if (_focusItemId is not null) _ = PasteAndDismissAsync(_focusItemId);
                break;
            default:
                if (_selectedClipId is not null) _ = PasteAndDismissAsync(_selectedClipId);
                break;
        }
    }

    private void HandleSpaceKey()
    {
        switch (_focusKind)
        {
            case KeyboardFocusTargetKind.Dots:
                _ = LeftmostViewport?.OpticalDots.ActivateFocusedDot();
                break;
            case KeyboardFocusTargetKind.CloseButton:
                if (_focusItemId is not null) RemoveCard(_focusItemId);
                break;
            case KeyboardFocusTargetKind.Card:
                if (_focusItemId is not null) OpenQuickLook(_focusItemId);
                break;
            default:
                if (_selectedClipId is not null) OpenQuickLook(_selectedClipId);
                break;
        }
    }

    private void CycleKeyboardFocus(bool reverse)
    {
        var dots = LeftmostViewport?.OpticalDots;
        var live = GetLiveItems();
        var currentCardId = _selectedClipId ?? (live.Count > 0 ? live[0].Id : null);

        switch (_focusKind)
        {
            case KeyboardFocusTargetKind.None:
                if (reverse || currentCardId is null)
                {
                    dots?.FocusActiveDot();
                    _focusKind = KeyboardFocusTargetKind.Dots;
                    _focusItemId = null;
                }
                else
                {
                    dots?.ClearKeyboardFocus();
                    _focusKind = KeyboardFocusTargetKind.Card;
                    _focusItemId = currentCardId;
                    ScrollCardIntoView(currentCardId, animated: true);
                }
                break;

            case KeyboardFocusTargetKind.Card:
                if (reverse)
                {
                    dots?.FocusActiveDot();
                    _focusKind = KeyboardFocusTargetKind.Dots;
                    _focusItemId = null;
                }
                else
                {
                    dots?.ClearKeyboardFocus();
                    _focusKind = KeyboardFocusTargetKind.CloseButton;
                    _focusItemId = currentCardId;
                }
                break;

            case KeyboardFocusTargetKind.CloseButton:
                if (reverse && currentCardId is not null)
                {
                    dots?.ClearKeyboardFocus();
                    _focusKind = KeyboardFocusTargetKind.Card;
                    _focusItemId = currentCardId;
                }
                else
                {
                    dots?.FocusActiveDot();
                    _focusKind = KeyboardFocusTargetKind.Dots;
                    _focusItemId = null;
                }
                break;

            case KeyboardFocusTargetKind.Dots:
                dots?.ClearKeyboardFocus();
                if (currentCardId is not null)
                {
                    _focusKind = reverse ? KeyboardFocusTargetKind.CloseButton : KeyboardFocusTargetKind.Card;
                    _focusItemId = currentCardId;
                    ScrollCardIntoView(currentCardId, animated: true);
                }
                else
                {
                    _focusKind = KeyboardFocusTargetKind.None;
                    _focusItemId = null;
                }
                break;
        }

        UpdateAllCardStates(animated: true);
    }

    private void StepCardSelection(int delta)
    {
        var live = GetLiveItems();
        if (live.Count == 0) return;
        var idx = live.FindIndex(x => string.Equals(x.Id, _selectedClipId, StringComparison.Ordinal));
        if (idx < 0) idx = 0;
        var next = Math.Clamp(idx + delta, 0, live.Count - 1);
        SelectCardByKeyboard(live[next].Id);
    }

    private void SelectCardByKeyboard(string id)
    {
        LeftmostViewport?.OpticalDots.ClearKeyboardFocus();
        _selectedClipId = id;
        _focusKind = KeyboardFocusTargetKind.Card;
        _focusItemId = id;
        ScrollCardIntoView(id, animated: true);
        UpdateAllCardStates(animated: true);
    }

    private void QuickPasteDigit(int digit)
    {
        var live = GetLiveItems();
        if (digit < 1 || digit > live.Count) return;
        var target = live[digit - 1];
        _selectedClipId = target.Id;
        ScrollCardIntoView(target.Id, animated: true);
        _ = PasteAndDismissAsync(target.Id);
    }

    private bool IsOwnOrbitHwnd(IntPtr hwnd)
    {
        foreach (var vp in _viewports)
        {
            if (new WindowInteropHelper(vp).Handle == hwnd) return true;
        }
        return false;
    }

    private static LumenWin32.RECT LerpRect(LumenWin32.RECT a, LumenWin32.RECT b, double t)
    {
        int Lerp(int x, int y) => (int)Math.Round(x + (y - x) * t);
        return new LumenWin32.RECT
        {
            Left = Lerp(a.Left, b.Left),
            Top = Lerp(a.Top, b.Top),
            Right = Lerp(a.Right, b.Right),
            Bottom = Lerp(a.Bottom, b.Bottom)
        };
    }
}
