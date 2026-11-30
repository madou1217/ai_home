using System;
using System.Collections.Generic;
using System.Collections.Specialized;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Threading;
using Microsoft.Win32;

namespace AihLumenClipboard.V15;

// MARK: - V15 Quick Look Invocation Source & Exact Peek Modal Tokens

public enum V15WinQuickLookSource
{
    Library,
    Orbit,
    Local
}

internal static class V15WinQLTokens
{
    public sealed record PaletteSpec(
        bool IsDark,
        Color Surface,
        Color Base,
        Color Line,
        Color Ink,
        Color Muted,
        Color CardRimBorder,
        Color SecondaryHoverBg,
        Color PrimaryBg,
        Color PrimaryHoverBg,
        Color PrimarySuccessBg,
        Color PrimaryErrorBg,
        Color NavHoverBg,
        Color Danger);

    // Windows platform surface tokens (`body[data-platform=win]`: light #f9fafc / dark #171b25)
    // + V15 Peek modal well (`--base`: light #f5f7fb / dark #141e2d) & actions (`#5279df`).
    public static readonly PaletteSpec Light = new(
        IsDark: false,
        Surface: V15WinColor.Hex("#f9fafc"),
        Base: V15WinColor.Hex("#f5f7fb"),
        Line: V15WinColor.Hex("#e2e6ee"),
        Ink: V15WinColor.Hex("#202634"),
        Muted: V15WinColor.Hex("#7a8190"),
        CardRimBorder: V15WinColor.Hex("#d8dfeb"),
        SecondaryHoverBg: V15WinColor.Hex("#dce6f43d"),
        PrimaryBg: V15WinColor.Hex("#5279df"),
        PrimaryHoverBg: V15WinColor.Hex("#3e65cf"),
        PrimarySuccessBg: V15WinColor.Hex("#2f8f63"),
        PrimaryErrorBg: V15WinColor.Hex("#b34759"),
        NavHoverBg: V15WinColor.Hex("#8192bf20"),
        Danger: V15WinColor.Hex("#b34759"));

    public static readonly PaletteSpec Dark = new(
        IsDark: true,
        Surface: V15WinColor.Hex("#171b25"),
        Base: V15WinColor.Hex("#141e2d"),
        Line: V15WinColor.Hex("#2c3c52"),
        Ink: V15WinColor.Hex("#e9edf7"),
        Muted: V15WinColor.Hex("#91a1bc"),
        CardRimBorder: V15WinColor.Hex("#ffffff1c"),
        SecondaryHoverBg: V15WinColor.Hex("#ffffff14"),
        PrimaryBg: V15WinColor.Hex("#5279df"),
        PrimaryHoverBg: V15WinColor.Hex("#3e65cf"),
        PrimarySuccessBg: V15WinColor.Hex("#2f8f63"),
        PrimaryErrorBg: V15WinColor.Hex("#f0a0ab"),
        NavHoverBg: V15WinColor.Hex("#8192bf24"),
        Danger: V15WinColor.Hex("#f0a0ab"));

    public static PaletteSpec Palette(bool isDark) => isDark ? Dark : Light;

    public const double DefaultWidth = 640.0;
    public const double MinCardWidth = 420.0;
    public const double MinCardHeight = 286.0;
    public const double MaxScreenWidthRatio = 0.90;
    public const double MaxScreenHeightRatio = 0.86;
    public const double CardCornerRadius = 19.0;
    public const double CardPadding = 23.0;

    public const double TitleRowHeight = 32.0;
    public const double TitleBottomMargin = 15.0;
    public const double FooterTopMargin = 15.0;
    public const double FooterRowHeight = 43.0;
    public const double ChromeVerticalOverhead = (CardPadding * 2) + TitleRowHeight + TitleBottomMargin + FooterTopMargin + FooterRowHeight + 2.0;

    public const double ContentCompactHeight = 240.0;
    public const double ContentRichHeight = 420.0;

    public const double EnterDurationMs = 200.0;
    public const double ExitDurationMs = 150.0;
    public const double SwitchDurationMs = 180.0;
    public const double CopyFeedbackMs = 1100.0;
    public const double OrbitPasteDismissMs = 200.0;
    public const double ErrorDisplayMs = 4200.0;
}

// MARK: - V15 Native Windows Quick Look Window (Strict Phase W3 Peek Modal Shell)

/// <summary>
/// Strict Paste Lumen V15 Windows Quick Look Peek Modal:
/// - 640 DIP resizable card surface (`#f9fafc` light / `#171b25` dark), 19 DIP radius, native DWM shadow.
/// - Title `h2` 20px / tight tracking / bottom margin 15 + right-aligned `‹ n / m ›` (32×32 hit, hidden when single).
/// - Content well `var(--base)` (`#f5f7fb` / `#141e2d`), 12 radius, 14 padding, min-height 135 (up to 420 for rich/media/PDF/Office/ZIP/Folder).
/// - 43 DIP bottom status bar + `关闭` (secondary) + `复制`/`粘贴` (primary `#5279df`, white text, padding 9 14, radius 10, 12/600).
/// - Reuses <see cref="LumenPreviewRegistry.Shared"/> renderers (PDF/Office/ZIP/URL/Folder/Media/Code/CSV/Text/Color/Image).
/// - Esc closes and restores original focus; ←/→ step items; Space toggles media play/pause; switching/closing stops playback, cancels parses, releases cache.
/// </summary>
public partial class V15WinQuickLookWindow : Window
{
    private enum PrimaryState { Idle, Confirmed, Error }

    private static V15WinQuickLookWindow? _shared;
    public static V15WinQuickLookWindow Shared
    {
        get
        {
            LumenWpfHost.EnsureInitialized();
            V15WinQuickLookRendererBootstrap.EnsureRegistered();
            _shared ??= new V15WinQuickLookWindow();
            return _shared;
        }
    }

    private readonly LumenPreviewCache _sessionCache = new();
    private readonly List<LumenPreviewItem> _queue = new();
    private readonly DispatcherTimer _primaryResetTimer = new();
    private readonly DispatcherTimer _errorResetTimer = new();
    private readonly DispatcherTimer _orbitDismissTimer = new();
    private readonly DispatcherTimer _enterWatchdogTimer = new();

    private V15WinQuickLookSource _source = V15WinQuickLookSource.Library;
    private int _activeIndex;
    private IPreviewRendererView? _activeRendererView;
    private int _renderEpoch;
    private int _transitionToken;
    private bool _isDark;
    private bool _isClosing;
    private bool _allowRealClose;
    private bool _hasUserResized;
    private bool _isProgrammaticResize;
    private bool _isResizingGrip;
    private Point _resizeStartScreenPt;
    private double _resizeStartW;
    private double _resizeStartH;

    private PrimaryState _primaryState = PrimaryState.Idle;
    private bool _primaryHovered;
    private bool _closeHovered;
    private bool _prevHovered;
    private bool _nextHovered;
    private bool _prevEnabled;
    private bool _nextEnabled;
    private string? _activeErrorMessage;

    private IntPtr _previousForegroundHwnd = IntPtr.Zero;
    private Window? _returnFocusWindow;
    private Action<string>? _onOrbitPasteSucceeded;
    private string? _pendingOrbitPastedId;
    private Guid _storeObserverId;

    public event Action<string>? ToastRequested;

    public V15WinQuickLookSource CurrentSource => _source;

    public bool IsPreviewVisible => IsVisible && Visibility == Visibility.Visible && !_isClosing;

    private V15WinQuickLookWindow()
    {
        LumenWpfHost.EnsureInitialized();
        V15WinQuickLookRendererBootstrap.EnsureRegistered();
        InitializeComponent();
        LumenWpfHost.AttachWindowInterop(this);

        FontFamily = V15WinTokens.Typography.UiFont;
        TitleText.FontFamily = V15WinTokens.Typography.DisplayFont;
        CounterText.FontFamily = V15WinTokens.Typography.UiFont;
        StatusMetaText.FontFamily = V15WinTokens.Typography.UiFont;
        CloseButtonText.FontFamily = V15WinTokens.Typography.UiFont;
        PrimaryButtonText.FontFamily = V15WinTokens.Typography.UiFont;

        Typography.SetNumeralAlignment(CounterText, FontNumeralAlignment.Tabular);
        Typography.SetNumeralAlignment(StatusMetaText, FontNumeralAlignment.Tabular);

        AutomationProperties.SetName(PrevButton, "上一项");
        AutomationProperties.SetName(NextButton, "下一项");
        AutomationProperties.SetName(CloseButton, "关闭预览");
        AutomationProperties.SetName(PrimaryButton, "复制或粘贴当前预览项");

        WireTimers();
        WireInteractions();

        _storeObserverId = LumenClipboardStore.Shared.AddObserver(ev =>
        {
            if (ev.Kind == LumenStoreEventKind.PreferencesUpdated)
            {
                ApplyTheme(reloadRenderer: IsPreviewVisible);
            }
        });

        SourceInitialized += (_, _) => ApplyWindowDwmRounding();
        SizeChanged += (_, _) =>
        {
            if (!_isProgrammaticResize && IsVisible && !_isClosing)
            {
                _hasUserResized = true;
            }
        };
        PreviewKeyDown += OnPreviewKeyDownHandler;
        DragOver += OnDragOverHandler;
        Drop += OnDropHandler;
        Closing += (_, e) =>
        {
            if (!_allowRealClose)
            {
                e.Cancel = true;
                CloseAnimated(restoreSourceFocus: true);
            }
        };

        ApplyTheme(reloadRenderer: false);
    }

    private void WireTimers()
    {
        _primaryResetTimer.Interval = TimeSpan.FromMilliseconds(V15WinQLTokens.CopyFeedbackMs);
        _primaryResetTimer.Tick += (_, _) =>
        {
            _primaryResetTimer.Stop();
            ResetPrimaryToIdle();
        };

        _errorResetTimer.Interval = TimeSpan.FromMilliseconds(V15WinQLTokens.ErrorDisplayMs);
        _errorResetTimer.Tick += (_, _) =>
        {
            _errorResetTimer.Stop();
            _activeErrorMessage = null;
            RefreshStatusMeta();
        };

        _orbitDismissTimer.Interval = TimeSpan.FromMilliseconds(V15WinQLTokens.OrbitPasteDismissMs);
        _orbitDismissTimer.Tick += (_, _) =>
        {
            _orbitDismissTimer.Stop();
            var pastedId = _pendingOrbitPastedId;
            var cb = _onOrbitPasteSucceeded;
            _pendingOrbitPastedId = null;
            CloseAnimated(restoreSourceFocus: false);
            if (!string.IsNullOrEmpty(pastedId))
            {
                cb?.Invoke(pastedId);
            }
        };

        _enterWatchdogTimer.Interval = TimeSpan.FromMilliseconds(V15WinQLTokens.EnterDurationMs + 100.0);
        _enterWatchdogTimer.Tick += (_, _) =>
        {
            _enterWatchdogTimer.Stop();
            if (IsVisible && !_isClosing)
            {
                RootCard.BeginAnimation(OpacityProperty, null);
                RootCard.Opacity = 1.0;
                CardGrid.BeginAnimation(OpacityProperty, null);
                CardGrid.Opacity = 1.0;
            }
        };
    }

    private void WireInteractions()
    {
        TitleRow.Background = Brushes.Transparent;
        TitleRow.MouseLeftButtonDown += (_, e) =>
        {
            if (e.ButtonState != MouseButtonState.Pressed) return;
            if (IsInsideElement(e.OriginalSource as DependencyObject, PagerPanel)) return;
            try { DragMove(); } catch { }
            e.Handled = true;
        };

        ResizeGrip.MouseLeftButtonDown += (_, e) =>
        {
            _isResizingGrip = true;
            _resizeStartScreenPt = PointToScreen(e.GetPosition(this));
            _resizeStartW = ActualWidth > 10 ? ActualWidth : Width;
            _resizeStartH = ActualHeight > 10 ? ActualHeight : Height;
            ResizeGrip.CaptureMouse();
            e.Handled = true;
        };
        ResizeGrip.MouseMove += (_, e) =>
        {
            if (!_isResizingGrip || e.LeftButton != MouseButtonState.Pressed) return;
            var cur = PointToScreen(e.GetPosition(this));
            var dpi = VisualTreeHelper.GetDpi(this);
            var scaleX = dpi.DpiScaleX > 0 ? dpi.DpiScaleX : 1.0;
            var scaleY = dpi.DpiScaleY > 0 ? dpi.DpiScaleY : 1.0;
            var dx = (cur.X - _resizeStartScreenPt.X) / scaleX;
            var dy = (cur.Y - _resizeStartScreenPt.Y) / scaleY;
            _hasUserResized = true;
            _isProgrammaticResize = true;
            try
            {
                Width = Math.Max(MinWidth, Math.Round(_resizeStartW + dx));
                Height = Math.Max(MinHeight, Math.Round(_resizeStartH + dy));
            }
            finally
            {
                _isProgrammaticResize = false;
            }
            e.Handled = true;
        };
        ResizeGrip.MouseLeftButtonUp += (_, e) =>
        {
            if (!_isResizingGrip) return;
            _isResizingGrip = false;
            if (ResizeGrip.IsMouseCaptured) ResizeGrip.ReleaseMouseCapture();
            e.Handled = true;
        };

        PrevButton.MouseEnter += (_, _) => { _prevHovered = true; UpdatePagerButtonColors(); };
        PrevButton.MouseLeave += (_, _) => { _prevHovered = false; UpdatePagerButtonColors(); };
        PrevButton.MouseLeftButtonUp += (_, e) => { if (_prevEnabled) StepQueue(-1); e.Handled = true; };
        PrevButton.KeyDown += (_, e) =>
        {
            if (_prevEnabled && (e.Key == Key.Enter || e.Key == Key.Space)) { StepQueue(-1); e.Handled = true; }
        };

        NextButton.MouseEnter += (_, _) => { _nextHovered = true; UpdatePagerButtonColors(); };
        NextButton.MouseLeave += (_, _) => { _nextHovered = false; UpdatePagerButtonColors(); };
        NextButton.MouseLeftButtonUp += (_, e) => { if (_nextEnabled) StepQueue(1); e.Handled = true; };
        NextButton.KeyDown += (_, e) =>
        {
            if (_nextEnabled && (e.Key == Key.Enter || e.Key == Key.Space)) { StepQueue(1); e.Handled = true; }
        };

        CloseButton.MouseEnter += (_, _) => { _closeHovered = true; UpdateActionButtonsVisual(); };
        CloseButton.MouseLeave += (_, _) => { _closeHovered = false; UpdateActionButtonsVisual(); };
        CloseButton.MouseLeftButtonUp += (_, e) => { CloseAnimated(restoreSourceFocus: true); e.Handled = true; };
        CloseButton.KeyDown += (_, e) =>
        {
            if (e.Key == Key.Enter || e.Key == Key.Space) { CloseAnimated(restoreSourceFocus: true); e.Handled = true; }
        };

        PrimaryButton.MouseEnter += (_, _) => { _primaryHovered = true; UpdateActionButtonsVisual(); };
        PrimaryButton.MouseLeave += (_, _) => { _primaryHovered = false; UpdateActionButtonsVisual(); };
        PrimaryButton.MouseLeftButtonUp += (_, e) => { PerformPrimaryAction(); e.Handled = true; };
        PrimaryButton.KeyDown += (_, e) =>
        {
            if (e.Key == Key.Enter || e.Key == Key.Space) { PerformPrimaryAction(); e.Handled = true; }
        };
    }

    private static bool IsInsideElement(DependencyObject? source, DependencyObject ancestor)
    {
        var cur = source;
        while (cur is not null)
        {
            if (ReferenceEquals(cur, ancestor)) return true;
            cur = cur is Visual
                ? VisualTreeHelper.GetParent(cur)
                : LogicalTreeHelper.GetParent(cur);
        }
        return false;
    }

    // MARK: Public Presentation & Lifecycle API

    public void Open(
        IReadOnlyList<LumenClipboardItem> clipboardItems,
        string? initialId = null,
        V15WinQuickLookSource source = V15WinQuickLookSource.Library,
        Window? ownerWindow = null,
        Action<string>? onOrbitPasteSucceeded = null)
    {
        var flattened = BuildClipboardPreviewQueue(clipboardItems);
        if (flattened.Count == 0) return;

        var startIdx = 0;
        if (!string.IsNullOrEmpty(initialId))
        {
            var found = flattened.FindIndex(x =>
                string.Equals(x.Id, initialId, StringComparison.Ordinal) ||
                string.Equals(x.ClipboardItem?.Id, initialId, StringComparison.Ordinal));
            if (found >= 0) startIdx = found;
        }

        CaptureFocusOriginIfOpening(ownerWindow);
        _source = source;
        _onOrbitPasteSucceeded = onOrbitPasteSucceeded;
        Present(flattened, startIdx);
    }

    public void PresentLocalFiles(IReadOnlyList<string> paths, Window? ownerWindow = null)
    {
        var items = BuildLocalPreviewItems(paths);
        if (items.Count == 0) return;

        CaptureFocusOriginIfOpening(ownerWindow);
        _source = V15WinQuickLookSource.Local;
        _onOrbitPasteSucceeded = null;
        Present(items, 0);
    }

    public void OpenLocalFilePicker(Window? owner = null)
    {
        var dlg = new OpenFileDialog
        {
            Title = "选择本地文件进行预览",
            Multiselect = true,
            CheckFileExists = true,
            Filter = "所有支持的文件|*.*|文档与表格|*.pdf;*.docx;*.xlsx;*.pptx;*.csv;*.tsv;*.txt;*.md;*.zip|媒体与图片|*.png;*.jpg;*.jpeg;*.webp;*.gif;*.mp3;*.wav;*.m4a;*.flac;*.mp4;*.mov;*.webm"
        };
        var ok = owner is not null && owner.IsVisible ? dlg.ShowDialog(owner) : dlg.ShowDialog();
        if (ok == true && dlg.FileNames.Length > 0)
        {
            PresentLocalFiles(dlg.FileNames, owner);
        }
    }

    public void Shutdown()
    {
        CancelTransientTimers();
        LumenClipboardStore.Shared.RemoveObserver(_storeObserverId);
        TeardownActiveRenderer(clearSessionCache: true);
        _allowRealClose = true;
        try { Close(); } catch { }
        if (ReferenceEquals(_shared, this)) _shared = null;
    }

    private void CaptureFocusOriginIfOpening(Window? ownerWindow)
    {
        if (!IsVisible || _isClosing)
        {
            _previousForegroundHwnd = LumenWin32.GetCurrentForegroundWindow();
            _returnFocusWindow = ownerWindow;
        }
        else if (ownerWindow is not null)
        {
            _returnFocusWindow = ownerWindow;
        }
    }

    private static List<LumenPreviewItem> BuildClipboardPreviewQueue(IReadOnlyList<LumenClipboardItem> items)
    {
        var result = new List<LumenPreviewItem>(items.Count);
        for (var i = 0; i < items.Count; i++)
        {
            var clip = items[i];
            if (clip.Kind == "file" && clip.SafeFiles.Count == 1 && clip.PrimaryFilePath is { } singlePath && Directory.Exists(singlePath))
            {
                var name = System.IO.Path.GetFileName(singlePath.TrimEnd('\\', '/'));
                result.Add(new LumenPreviewItem
                {
                    Id = clip.Id,
                    Title = string.IsNullOrEmpty(name) ? singlePath : name,
                    Subtitle = $"{clip.SourceLabel} · {clip.RelativeTime}",
                    Kind = LumenPreviewKind.File,
                    ClipboardItem = clip,
                    FileIndex = 0,
                    LocalPath = singlePath,
                    ByteSize = clip.ByteSize,
                    SeedIndex = i
                });
                continue;
            }
            var wrapped = LumenPreviewItem.FromClipboardItem(clip, i);
            if (wrapped.CollectionChildren.Count > 0)
            {
                result.AddRange(wrapped.CollectionChildren);
            }
            else
            {
                result.Add(wrapped);
            }
        }
        return result;
    }

    private static List<LumenPreviewItem> BuildLocalPreviewItems(IReadOnlyList<string> paths)
    {
        var result = new List<LumenPreviewItem>(paths.Count);
        for (var i = 0; i < paths.Count; i++)
        {
            var raw = (paths[i] ?? string.Empty).Trim();
            if (string.IsNullOrEmpty(raw)) continue;

            if (Directory.Exists(raw))
            {
                var trimmed = raw.TrimEnd('\\', '/');
                var name = System.IO.Path.GetFileName(trimmed);
                result.Add(new LumenPreviewItem
                {
                    Id = $"local-dir:{raw}",
                    Title = string.IsNullOrEmpty(name) ? raw : name,
                    Subtitle = "本地文件夹",
                    Kind = LumenPreviewKind.File,
                    LocalPath = raw,
                    ByteSize = 0,
                    SeedIndex = i
                });
                continue;
            }

            if (!File.Exists(raw)) continue;
            long size = 0;
            try { size = new FileInfo(raw).Length; } catch { }
            result.Add(new LumenPreviewItem
            {
                Id = $"local:{raw}",
                Title = System.IO.Path.GetFileName(raw),
                Subtitle = "本地文件",
                Kind = LumenPreviewItem.ClassifyFilePath(raw),
                LocalPath = raw,
                ByteSize = size,
                SeedIndex = i
            });
        }
        return result;
    }

    // MARK: Presentation, Dynamic 640 Sizing & Interruptible Fade

    private void Present(List<LumenPreviewItem> nextQueue, int startIndex)
    {
        CancelTransientTimers();
        _activeErrorMessage = null;
        _hasUserResized = false;

        TeardownActiveRenderer(clearSessionCache: true);

        _queue.Clear();
        _queue.AddRange(nextQueue);
        _activeIndex = Math.Clamp(startIndex, 0, Math.Max(0, _queue.Count - 1));

        ResetPrimaryToIdle();
        ApplyTheme(reloadRenderer: false);

        var initialItem = _queue[_activeIndex];
        var wasVisiblyOpen = IsVisible && !_isClosing;
        _isClosing = false;

        if (!wasVisiblyOpen)
        {
            PositionCenteredFor(initialItem);
        }
        else
        {
            ResizeKeepingCenterFor(initialItem);
        }

        MountActiveRenderer(animated: false);
        ShowAnimated(wasAlreadyVisible: wasVisiblyOpen);
    }

    private void ShowAnimated(bool wasAlreadyVisible)
    {
        _ = wasAlreadyVisible;
        _ = ++_transitionToken;
        _isClosing = false;
        _enterWatchdogTimer.Stop();

        // Always keep Window, OuterHost, RootCard, and CardGrid 100% opaque (Opacity = 1.0) on Frame 0.
        RootCard.BeginAnimation(OpacityProperty, null);
        RootCard.Opacity = 1.0;
        CardGrid.BeginAnimation(OpacityProperty, null);
        CardGrid.Opacity = 1.0;

        Show();
        Activate();
        Focus();
        ApplyWindowDwmRounding();
        UpdateLayout();
        InvalidateVisual();
    }

    public void CloseAnimated(bool restoreSourceFocus = true)
    {
        if (!IsVisible && !_isClosing) return;
        _ = ++_transitionToken;
        _isClosing = true;

        CancelTransientTimers();
        // Immediately stop media playback, cancel active parsing, and release session cache.
        TeardownActiveRenderer(clearSessionCache: true);

        // Hide directly on opaque surface without fading RootCard to 0 (prevents black backing flash).
        Hide();
        _isClosing = false;
        RootCard.BeginAnimation(OpacityProperty, null);
        RootCard.Opacity = 1.0;
        CardGrid.BeginAnimation(OpacityProperty, null);
        CardGrid.Opacity = 1.0;
        if (restoreSourceFocus)
        {
            RestoreCallerFocus();
        }
    }

    private void RestoreCallerFocus()
    {
        var returnWin = _returnFocusWindow;
        var prevHwnd = _previousForegroundHwnd;
        _returnFocusWindow = null;
        _previousForegroundHwnd = IntPtr.Zero;

        if (returnWin is not null && returnWin.IsVisible)
        {
            try
            {
                returnWin.Activate();
                return;
            }
            catch { }
        }
        if (prevHwnd != IntPtr.Zero)
        {
            LumenWin32.RestoreForegroundWindow(prevHwnd);
        }
    }

    private static double PreferredContentHeight(LumenPreviewItem item)
    {
        if (V15WinQuickLookRendererBootstrap.IsFolderItem(item)
            || V15WinQuickLookRendererBootstrap.IsZipItem(item)
            || V15WinQuickLookRendererBootstrap.IsCsvItem(item))
        {
            return V15WinQLTokens.ContentRichHeight;
        }

        return item.Kind.Tag switch
        {
            LumenPreviewKindTag.Pdf
                or LumenPreviewKindTag.Office
                or LumenPreviewKindTag.Audio
                or LumenPreviewKindTag.Video
                or LumenPreviewKindTag.Image
                or LumenPreviewKindTag.Code
                or LumenPreviewKindTag.Color
                or LumenPreviewKindTag.Link
                or LumenPreviewKindTag.Collection => V15WinQLTokens.ContentRichHeight,
            _ => V15WinQLTokens.ContentCompactHeight
        };
    }

    private (double Width, double Height) ComputeCardSize(LumenPreviewItem item, LumenMonitorInfo mon)
    {
        var scaleX = mon.ScaleX > 0 ? mon.ScaleX : 1.0;
        var scaleY = mon.ScaleY > 0 ? mon.ScaleY : 1.0;
        var workW = mon.WorkAreaPx.Width / scaleX;
        var workH = mon.WorkAreaPx.Height / scaleY;

        var w = Math.Clamp(V15WinQLTokens.DefaultWidth, V15WinQLTokens.MinCardWidth, Math.Max(V15WinQLTokens.MinCardWidth, Math.Floor(workW * V15WinQLTokens.MaxScreenWidthRatio)));
        var desiredH = V15WinQLTokens.ChromeVerticalOverhead + PreferredContentHeight(item);
        var maxH = Math.Max(V15WinQLTokens.MinCardHeight, Math.Floor(workH * V15WinQLTokens.MaxScreenHeightRatio));
        var h = Math.Clamp(desiredH, V15WinQLTokens.MinCardHeight, maxH);
        return (w, h);
    }

    private void PositionCenteredFor(LumenPreviewItem item)
    {
        var monitors = LumenWin32.EnumerateMonitors();
        var mon = LumenWin32.GetActiveMonitor(monitors);
        var scaleX = mon.ScaleX > 0 ? mon.ScaleX : 1.0;
        var scaleY = mon.ScaleY > 0 ? mon.ScaleY : 1.0;
        var workLeft = mon.WorkAreaPx.Left / scaleX;
        var workTop = mon.WorkAreaPx.Top / scaleY;
        var workW = mon.WorkAreaPx.Width / scaleX;
        var workH = mon.WorkAreaPx.Height / scaleY;

        var (w, h) = ComputeCardSize(item, mon);
        _isProgrammaticResize = true;
        try
        {
            Width = w;
            Height = h;
            Left = Math.Round(workLeft + Math.Max(0, (workW - w) * 0.5));
            Top = Math.Round(workTop + Math.Max(0, (workH - h) * 0.5));
        }
        finally
        {
            _isProgrammaticResize = false;
        }
    }

    private void ResizeKeepingCenterFor(LumenPreviewItem item)
    {
        if (_hasUserResized) return;
        var monitors = LumenWin32.EnumerateMonitors();
        var mon = LumenWin32.GetActiveMonitor(monitors);
        var scaleX = mon.ScaleX > 0 ? mon.ScaleX : 1.0;
        var scaleY = mon.ScaleY > 0 ? mon.ScaleY : 1.0;
        var workLeft = mon.WorkAreaPx.Left / scaleX;
        var workTop = mon.WorkAreaPx.Top / scaleY;
        var workW = mon.WorkAreaPx.Width / scaleX;
        var workH = mon.WorkAreaPx.Height / scaleY;

        var (w, h) = ComputeCardSize(item, mon);
        var curCx = Left + (ActualWidth > 10 ? ActualWidth : Width) * 0.5;
        var curCy = Top + (ActualHeight > 10 ? ActualHeight : Height) * 0.5;
        var nextLeft = Math.Clamp(Math.Round(curCx - w * 0.5), workLeft + 12, Math.Max(workLeft + 12, workLeft + workW - w - 12));
        var nextTop = Math.Clamp(Math.Round(curCy - h * 0.5), workTop + 12, Math.Max(workTop + 12, workTop + workH - h - 12));

        _isProgrammaticResize = true;
        try
        {
            Width = w;
            Height = h;
            Left = nextLeft;
            Top = nextTop;
        }
        finally
        {
            _isProgrammaticResize = false;
        }
    }

    private void ApplyWindowDwmRounding()
    {
        var p = V15WinQLTokens.Palette(_isDark);
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == IntPtr.Zero) return;

        // Opaque GPU surface: Win11 DWM rounded corners (DWMWCP_ROUND) + borderless rim (DWMWA_BORDER_COLOR=NONE)
        // with zero glass frame extension and explicit opaque HwndTarget clear color (#f9fafc / #171b25).
        LumenWin32.ApplyOpaqueDwmChrome(hwnd, _isDark, LumenWin32.DWMWCP_ROUND, hideBorder: true);
        if (HwndSource.FromHwnd(hwnd)?.CompositionTarget is { } ct)
        {
            ct.BackgroundColor = p.Surface;
        }
    }

    // MARK: Theme, Header & Footer Binding

    private void ApplyTheme(bool reloadRenderer)
    {
        _isDark = V15WinMotion.IsDarkTheme;
        var p = V15WinQLTokens.Palette(_isDark);

        Background = V15WinColor.Brush(p.Surface);
        OuterHost.Background = V15WinColor.Brush(p.Surface);
        RootCard.Background = V15WinColor.Brush(p.Surface);
        RootCard.BorderThickness = OperatingSystem.IsWindowsVersionAtLeast(10, 0, 22000)
            ? new Thickness(0)
            : new Thickness(1);
        RootCard.BorderBrush = V15WinColor.Brush(p.CardRimBorder);

        TitleText.Foreground = V15WinColor.Brush(p.Ink);
        CounterText.Foreground = V15WinColor.Brush(p.Muted);

        ContentWell.Background = V15WinColor.Brush(p.Base);
        ContentWell.BorderBrush = V15WinColor.Brush(p.Line);

        UpdatePagerButtonColors();
        UpdateActionButtonsVisual();
        RefreshStatusMeta();
        ApplyWindowDwmRounding();

        if (reloadRenderer && _activeIndex >= 0 && _activeIndex < _queue.Count && IsPreviewVisible)
        {
            TeardownActiveRenderer(clearSessionCache: false);
            MountActiveRenderer(animated: false);
        }
    }

    private void UpdateHeaderAndPager(LumenPreviewItem item)
    {
        TitleText.Text = string.IsNullOrWhiteSpace(item.Title) ? "内容预览" : item.Title;

        var showPager = _queue.Count > 1;
        PagerPanel.Visibility = showPager ? Visibility.Visible : Visibility.Collapsed;
        CounterText.Text = showPager ? $"{_activeIndex + 1} / {_queue.Count}" : string.Empty;
        _prevEnabled = showPager && _activeIndex > 0;
        _nextEnabled = showPager && _activeIndex < _queue.Count - 1;
        PrevButton.IsHitTestVisible = _prevEnabled;
        NextButton.IsHitTestVisible = _nextEnabled;
        PrevButton.Cursor = _prevEnabled ? Cursors.Hand : Cursors.Arrow;
        NextButton.Cursor = _nextEnabled ? Cursors.Hand : Cursors.Arrow;
        UpdatePagerButtonColors();
        RefreshStatusMeta();
    }

    private void UpdatePagerButtonColors()
    {
        var p = V15WinQLTokens.Palette(_isDark);
        PrevButton.Background = _prevEnabled && _prevHovered ? V15WinColor.Brush(p.NavHoverBg) : Brushes.Transparent;
        NextButton.Background = _nextEnabled && _nextHovered ? V15WinColor.Brush(p.NavHoverBg) : Brushes.Transparent;
        PrevIcon.Source = V15WinGlyphs.ActionImage(
            V15WinActionGlyph.Left,
            _prevEnabled ? (_prevHovered ? p.Ink : p.Muted) : V15WinColor.WithAlpha(p.Muted, 0.35),
            1.75);
        NextIcon.Source = V15WinGlyphs.ActionImage(
            V15WinActionGlyph.Right,
            _nextEnabled ? (_nextHovered ? p.Ink : p.Muted) : V15WinColor.WithAlpha(p.Muted, 0.35),
            1.75);
    }

    private void RefreshStatusMeta()
    {
        var p = V15WinQLTokens.Palette(_isDark);
        if (!string.IsNullOrEmpty(_activeErrorMessage))
        {
            StatusMetaText.Text = _activeErrorMessage;
            StatusMetaText.Foreground = V15WinColor.Brush(p.Danger);
            StatusMetaText.FontWeight = FontWeights.Medium;
            return;
        }

        StatusMetaText.Foreground = V15WinColor.Brush(p.Muted);
        StatusMetaText.FontWeight = FontWeights.Normal;
        if (_activeIndex < 0 || _activeIndex >= _queue.Count)
        {
            StatusMetaText.Text = string.Empty;
            return;
        }

        var item = _queue[_activeIndex];
        var parts = new List<string> { ResolveDisplayTypeLabel(item) };
        if (item.ClipboardItem is { } clip && V15WinLibraryPrefs.ShowSource)
        {
            var src = V15WinSourceAttribution.GetDisplayName(clip);
            if (!string.IsNullOrEmpty(src) && src != V15WinSourceAttribution.UnknownLabel)
            {
                parts.Add(src);
            }
        }
        var sizeStr = item.SizeLabel;
        if (!string.IsNullOrEmpty(sizeStr) && sizeStr != "未知" && sizeStr != "内容预览")
        {
            parts.Add(sizeStr);
        }
        StatusMetaText.Text = string.Join(" · ", parts);
    }

    private static string ResolveDisplayTypeLabel(LumenPreviewItem item)
    {
        if (V15WinQuickLookRendererBootstrap.IsFolderItem(item)) return "文件夹";
        if (V15WinQuickLookRendererBootstrap.IsZipItem(item)) return "ZIP 压缩包";
        if (V15WinQuickLookRendererBootstrap.IsCsvItem(item)) return "CSV 表格";
        if (item.ClipboardItem is { } clip && !item.FileIndex.HasValue)
        {
            return clip.GetV15Identity().DisplayName;
        }
        return item.Kind.DisplayLabel;
    }

    private string IdlePrimaryLabel => _source == V15WinQuickLookSource.Orbit ? "粘贴" : "复制";

    private void ResetPrimaryToIdle()
    {
        _primaryState = PrimaryState.Idle;
        PrimaryButtonText.Text = IdlePrimaryLabel;
        PrimaryButton.ToolTip = _source == V15WinQuickLookSource.Orbit ? "粘贴到原应用 (Enter)" : "复制到剪贴板 (Enter)";
        UpdateActionButtonsVisual();
    }

    private void FlashPrimaryConfirmed()
    {
        _primaryResetTimer.Stop();
        _activeErrorMessage = null;
        RefreshStatusMeta();
        _primaryState = PrimaryState.Confirmed;
        PrimaryButtonText.Text = "已复制";
        UpdateActionButtonsVisual();
        _primaryResetTimer.Start();
    }

    private void ShowInlineError(string message)
    {
        _errorResetTimer.Stop();
        _activeErrorMessage = message;
        RefreshStatusMeta();
        _primaryState = PrimaryState.Error;
        PrimaryButtonText.Text = "失败";
        UpdateActionButtonsVisual();
        _primaryResetTimer.Start();
        _errorResetTimer.Start();
        ToastRequested?.Invoke(message);
    }

    private void UpdateActionButtonsVisual()
    {
        var p = V15WinQLTokens.Palette(_isDark);

        // Secondary: 关闭
        CloseButton.Background = _closeHovered ? V15WinColor.Brush(p.SecondaryHoverBg) : Brushes.Transparent;
        CloseButton.BorderBrush = V15WinColor.Brush(p.Line);
        CloseButtonText.Foreground = V15WinColor.Brush(p.Ink);

        // Primary: 复制 / 粘贴 (#5279df, white text, padding 9 14, radius 10, 12/600)
        Color bg;
        V15WinActionGlyph glyph;
        switch (_primaryState)
        {
            case PrimaryState.Confirmed:
                bg = p.PrimarySuccessBg;
                glyph = V15WinActionGlyph.Check;
                break;
            case PrimaryState.Error:
                bg = p.PrimaryErrorBg;
                glyph = V15WinActionGlyph.CloseX;
                break;
            default:
                bg = _primaryHovered ? p.PrimaryHoverBg : p.PrimaryBg;
                glyph = V15WinActionGlyph.Copy;
                break;
        }

        PrimaryButton.Background = V15WinColor.Brush(bg);
        PrimaryButton.BorderBrush = V15WinColor.Brush(_primaryHovered ? V15WinColor.Hex("#ffffff38") : V15WinColor.Hex("#ffffff22"));
        PrimaryIcon.Source = V15WinGlyphs.ActionImage(glyph, Colors.White, 1.75);
    }

    // MARK: Renderer Mounting, Queue Navigation & Full Resource Cleanup

    private void TeardownActiveRenderer(bool clearSessionCache)
    {
        _renderEpoch++;
        if (_activeRendererView is not null)
        {
            try { _activeRendererView.Teardown(); } catch { }
            _activeRendererView = null;
        }
        StageHost.Children.Clear();
        if (clearSessionCache)
        {
            _sessionCache.ClearAll();
        }
    }

    private void MountActiveRenderer(bool animated)
    {
        if (_activeIndex < 0 || _activeIndex >= _queue.Count) return;
        var item = _queue[_activeIndex];
        var epoch = ++_renderEpoch;

        _activeErrorMessage = null;
        _errorResetTimer.Stop();
        UpdateHeaderAndPager(item);

        // Stop previous media playback, cancel active parsing, and release session cache before mounting next item.
        TeardownActiveRenderer(clearSessionCache: true);
        _renderEpoch = epoch;

        // Focused adapter context for existing LumenPreviewRegistry renderers.
        var ctx = new LumenPreviewContext
        {
            Store = LumenClipboardStore.Shared,
            Cache = _sessionCache,
            Palette = LumenPalette.Current(),
            OnStepQueue = (delta, _) => StepQueue(delta),
            OnSelectQueueIndex = idx => SelectQueueIndex(idx),
            OnToast = msg =>
            {
                if (_renderEpoch != epoch) return;
                HandleRendererToast(msg);
            },
            OnCopyItem = previewItem =>
            {
                if (_renderEpoch != epoch) return;
                _ = ExecuteCopyAsync(previewItem, epoch);
            }
        };

        var rendererView = LumenPreviewRegistry.Shared.CreateView(item, ctx);
        BlendRendererSurfaceIntoWell(rendererView);

        _activeRendererView = rendererView;
        StageHost.Children.Add(rendererView.Visual);

        if (animated && V15WinMotion.IsEnabled)
        {
            var visual = rendererView.Visual;
            visual.Opacity = 0.25;
            var shift = new TranslateTransform(0, 6);
            visual.RenderTransform = shift;
            var dur = TimeSpan.FromMilliseconds(V15WinQLTokens.SwitchDurationMs);
            var ease = new CubicEase { EasingMode = EasingMode.EaseOut };
            visual.BeginAnimation(OpacityProperty, new DoubleAnimation(0.25, 1.0, dur) { EasingFunction = ease });
            shift.BeginAnimation(TranslateTransform.YProperty, new DoubleAnimation(6.0, 0.0, dur) { EasingFunction = ease });
        }
    }

    private static void BlendRendererSurfaceIntoWell(IPreviewRendererView view)
    {
        if (view is LumenTextRendererView
            or LumenColorRendererView
            or LumenImageRendererView
            or LumenAudioRendererView
            or LumenCollectionRendererView
            or LumenFileFallbackRendererView)
        {
            if (view.Visual is Panel panel)
            {
                panel.Background = Brushes.Transparent;
            }
            else if (view.Visual is Control ctrl)
            {
                ctrl.Background = Brushes.Transparent;
            }
        }
    }

    private void StepQueue(int delta)
    {
        var next = _activeIndex + delta;
        if (next < 0 || next >= _queue.Count) return;
        SelectQueueIndex(next);
    }

    private void SelectQueueIndex(int idx)
    {
        if (idx < 0 || idx >= _queue.Count || idx == _activeIndex) return;
        _primaryResetTimer.Stop();
        ResetPrimaryToIdle();

        _activeIndex = idx;
        var nextItem = _queue[idx];
        ResizeKeepingCenterFor(nextItem);
        MountActiveRenderer(animated: true);
    }

    // MARK: Primary Copy / Orbit Paste Actions

    private void HandleRendererToast(string msg)
    {
        if (string.IsNullOrWhiteSpace(msg)) return;
        if (msg.StartsWith("已复制", StringComparison.Ordinal))
        {
            FlashPrimaryConfirmed();
            ToastRequested?.Invoke(msg);
        }
        else if (msg.Contains("失败", StringComparison.Ordinal) || msg.Contains("错误", StringComparison.Ordinal) || msg.Contains("无法", StringComparison.Ordinal))
        {
            ShowInlineError(msg);
        }
        else
        {
            ToastRequested?.Invoke(msg);
        }
    }

    private void PerformPrimaryAction()
    {
        if (_activeIndex < 0 || _activeIndex >= _queue.Count) return;
        var item = _queue[_activeIndex];
        var epoch = _renderEpoch;

        if (_source == V15WinQuickLookSource.Orbit && item.ClipboardItem is not null)
        {
            _ = ExecuteOrbitPasteAsync(item, epoch);
            return;
        }

        if (_activeRendererView is not null)
        {
            _activeRendererView.CopyPrimaryContent();
        }
        else
        {
            _ = ExecuteCopyAsync(item, epoch);
        }
    }

    private async Task ExecuteCopyAsync(LumenPreviewItem item, int epoch)
    {
        if (item.ClipboardItem is { } clip)
        {
            var (ok, err) = await LumenClipboardStore.Shared.CopyToOsClipboardAsync(clip.Id);
            if (_renderEpoch != epoch) return;
            if (ok)
            {
                FlashPrimaryConfirmed();
                ToastRequested?.Invoke("已复制到剪贴板");
            }
            else
            {
                ShowInlineError($"复制失败：{err ?? "未知错误"}");
            }
            return;
        }

        if (!string.IsNullOrEmpty(item.LocalPath) && (File.Exists(item.LocalPath) || Directory.Exists(item.LocalPath)))
        {
            try
            {
                var list = new StringCollection { item.LocalPath };
                Clipboard.SetFileDropList(list);
                FlashPrimaryConfirmed();
                ToastRequested?.Invoke("已复制文件引用");
            }
            catch (Exception ex)
            {
                ShowInlineError($"复制失败：{ex.Message}");
            }
            return;
        }

        if (!string.IsNullOrEmpty(item.InlineText))
        {
            try
            {
                Clipboard.SetText(item.InlineText);
                FlashPrimaryConfirmed();
                ToastRequested?.Invoke("已复制到剪贴板");
            }
            catch (Exception ex)
            {
                ShowInlineError($"复制失败：{ex.Message}");
            }
            return;
        }

        ShowInlineError("复制失败：当前内容不可用");
    }

    private async Task ExecuteOrbitPasteAsync(LumenPreviewItem item, int epoch)
    {
        var clip = item.ClipboardItem;
        if (clip is null)
        {
            await ExecuteCopyAsync(item, epoch);
            return;
        }

        var (ok, err) = await LumenClipboardStore.Shared.CopyToOsClipboardAsync(clip.Id);
        if (_renderEpoch != epoch) return;
        if (!ok)
        {
            ShowInlineError($"粘贴失败：{err ?? "未知错误"}");
            return;
        }

        FlashPrimaryConfirmed();
        if (!V15WinMotion.IsEnabled)
        {
            var cb = _onOrbitPasteSucceeded;
            CloseAnimated(restoreSourceFocus: false);
            cb?.Invoke(clip.Id);
            return;
        }

        _pendingOrbitPastedId = clip.Id;
        _orbitDismissTimer.Stop();
        _orbitDismissTimer.Start();
    }

    private void CancelTransientTimers()
    {
        _primaryResetTimer.Stop();
        _errorResetTimer.Stop();
        _orbitDismissTimer.Stop();
        _enterWatchdogTimer.Stop();
        _pendingOrbitPastedId = null;
    }

    // MARK: Keyboard Routing & Drag-and-Drop

    private static bool IsEditableFocus(IInputElement? focused)
    {
        return focused is PasswordBox || (focused is TextBox tb && !tb.IsReadOnly);
    }

    private bool IsShellActionFocus(IInputElement? focused)
    {
        return ReferenceEquals(focused, PrevButton)
            || ReferenceEquals(focused, NextButton)
            || ReferenceEquals(focused, CloseButton)
            || ReferenceEquals(focused, PrimaryButton)
            || focused is ButtonBase;
    }

    private void OnPreviewKeyDownHandler(object sender, KeyEventArgs e)
    {
        var key = e.Key == Key.System ? e.SystemKey : e.Key;
        var mods = Keyboard.Modifiers;
        var ctrl = (mods & ModifierKeys.Control) != 0;
        var focused = Keyboard.FocusedElement;

        // Esc ALWAYS closes Quick Look and returns focus to caller.
        if (key == Key.Escape)
        {
            CloseAnimated(restoreSourceFocus: true);
            e.Handled = true;
            return;
        }

        if (IsEditableFocus(focused)) return;

        switch (key)
        {
            case Key.Left:
                if (focused is Slider) return;
                if (_queue.Count > 1)
                {
                    StepQueue(-1);
                    e.Handled = true;
                }
                else if (_activeRendererView?.StepPage(-1) == true)
                {
                    e.Handled = true;
                }
                return;

            case Key.Right:
                if (focused is Slider) return;
                if (_queue.Count > 1)
                {
                    StepQueue(1);
                    e.Handled = true;
                }
                else if (_activeRendererView?.StepPage(1) == true)
                {
                    e.Handled = true;
                }
                return;

            case Key.Space:
                if (IsShellActionFocus(focused)) return;
                if (_activeRendererView?.TogglePlayPause() == true)
                {
                    e.Handled = true;
                    return;
                }
                CloseAnimated(restoreSourceFocus: true);
                e.Handled = true;
                return;

            case Key.Enter:
                if (IsShellActionFocus(focused)) return;
                PerformPrimaryAction();
                e.Handled = true;
                return;

            case Key.PageUp:
            case Key.OemOpenBrackets:
                if (_activeRendererView?.StepPage(-1) == true) e.Handled = true;
                return;

            case Key.PageDown:
            case Key.OemCloseBrackets:
                if (_activeRendererView?.StepPage(1) == true) e.Handled = true;
                return;

            case Key.OemPlus:
            case Key.Add:
                if (ctrl)
                {
                    _activeRendererView?.ZoomIn();
                    e.Handled = true;
                }
                return;

            case Key.OemMinus:
            case Key.Subtract:
                if (ctrl)
                {
                    _activeRendererView?.ZoomOut();
                    e.Handled = true;
                }
                return;

            case Key.D0:
            case Key.NumPad0:
                if (ctrl)
                {
                    _activeRendererView?.ResetZoom();
                    e.Handled = true;
                }
                return;

            case Key.C:
                if (ctrl)
                {
                    if (focused is TextBox tb && tb.SelectionLength > 0) return;
                    if (focused is FlowDocumentScrollViewer) return;
                    PerformPrimaryAction();
                    e.Handled = true;
                }
                return;
        }
    }

    private void OnDragOverHandler(object sender, DragEventArgs e)
    {
        if (e.Data.GetDataPresent(DataFormats.FileDrop))
        {
            e.Effects = DragDropEffects.Copy;
            e.Handled = true;
        }
    }

    private void OnDropHandler(object sender, DragEventArgs e)
    {
        if (!e.Data.GetDataPresent(DataFormats.FileDrop)) return;
        if (e.Data.GetData(DataFormats.FileDrop) is string[] files && files.Length > 0)
        {
            PresentLocalFiles(files, _returnFocusWindow);
            e.Handled = true;
        }
    }
}
