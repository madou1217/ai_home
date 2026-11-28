using System;
using System.Collections.Generic;
using System.Collections.Specialized;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Animation;
using System.Windows.Threading;

namespace AihLumenClipboard.V15;

// MARK: - Native Modal New Text Dialog (Ctrl+N)

internal sealed class V15WinNewTextDialog : Window
{
    private readonly TextBox _input = new();

    public string ResultText => _input.Text ?? string.Empty;

    public V15WinNewTextDialog(bool isDark)
    {
        Title = "新建剪贴板文本";
        Width = 480;
        Height = 310;
        MinWidth = 380;
        MinHeight = 250;
        WindowStyle = WindowStyle.SingleBorderWindow;
        ResizeMode = ResizeMode.NoResize;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        ShowInTaskbar = false;

        var p = V15WinLibTokens.Palette(isDark);
        Background = V15WinColor.Brush(p.Bg);
        FontFamily = V15WinTokens.Typography.UiFont;

        var root = new Grid { Margin = new Thickness(20, 16, 20, 16) };
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var hint = new TextBlock
        {
            Text = "输入文本、代码片段、链接或色值（不会覆盖现有记录）",
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 11.5,
            Foreground = V15WinColor.Brush(p.Muted),
            Margin = new Thickness(0, 0, 0, 10)
        };
        Grid.SetRow(hint, 0);
        root.Children.Add(hint);

        _input.AcceptsReturn = true;
        _input.AcceptsTab = true;
        _input.TextWrapping = TextWrapping.Wrap;
        _input.VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        _input.FontFamily = V15WinTokens.Typography.UiFont;
        _input.FontSize = 13.0;
        _input.Padding = new Thickness(10);
        _input.Background = V15WinColor.Brush(p.Panel);
        _input.Foreground = V15WinColor.Brush(p.Ink);
        _input.CaretBrush = V15WinColor.Brush(p.Accent);
        _input.BorderBrush = V15WinColor.Brush(p.Line);
        _input.BorderThickness = new Thickness(1);
        _input.PreviewKeyDown += (_, e) =>
        {
            if (e.Key == Key.Escape)
            {
                DialogResult = false;
                e.Handled = true;
            }
            else if (e.Key == Key.Enter && (Keyboard.Modifiers & ModifierKeys.Control) != 0)
            {
                CommitIfValid();
                e.Handled = true;
            }
        };
        Grid.SetRow(_input, 1);
        root.Children.Add(_input);

        var actions = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Right,
            Margin = new Thickness(0, 14, 0, 0)
        };

        var cancelBtn = new Border
        {
            CornerRadius = new CornerRadius(7),
            BorderThickness = new Thickness(1),
            BorderBrush = V15WinColor.Brush(p.Line),
            Background = Brushes.Transparent,
            Padding = new Thickness(14, 6, 14, 6),
            Margin = new Thickness(0, 0, 8, 0),
            Cursor = Cursors.Hand,
            Child = new TextBlock { Text = "取消", FontSize = 12, Foreground = V15WinColor.Brush(p.Ink) }
        };
        cancelBtn.MouseLeftButtonUp += (_, e) => { DialogResult = false; e.Handled = true; };
        actions.Children.Add(cancelBtn);

        var createBtn = new Border
        {
            CornerRadius = new CornerRadius(7),
            Background = V15WinColor.Brush(V15WinLibTokens.Toolbar.PrimaryBg),
            Padding = new Thickness(16, 6, 16, 6),
            Cursor = Cursors.Hand,
            Child = new TextBlock { Text = "创建 (Ctrl+↵)", FontSize = 12, FontWeight = FontWeights.SemiBold, Foreground = Brushes.White }
        };
        createBtn.MouseLeftButtonUp += (_, e) => { CommitIfValid(); e.Handled = true; };
        actions.Children.Add(createBtn);

        Grid.SetRow(actions, 2);
        root.Children.Add(actions);

        Content = root;

        SourceInitialized += (_, _) =>
        {
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd != IntPtr.Zero)
            {
                _ = LumenWin32.ApplyDwmBackdrop(hwnd, isDark, LumenWin32.DWMSBT_NONE, LumenWin32.DWMWCP_ROUND, extendGlassFrame: false);
            }
        };
        Loaded += (_, _) => _input.Focus();
    }

    private void CommitIfValid()
    {
        if (string.IsNullOrWhiteSpace(_input.Text)) return;
        DialogResult = true;
    }
}

// MARK: - V15 Native Windows Library Window (Strict V15 Phase W2 Rewrite)

/// <summary>
/// Strict Paste Lumen V15 Windows App Management Window:
/// - Real Windows standard system title bar and minimize/maximize/close buttons (no fake traffic lights).
/// - Windows `body[data-platform=win]` overrides: Segoe UI Variable, 42 DIP top row, DWM rounded corners.
/// - 192 DIP sidebar (29px brand mark + Lumen, 39 DIP / 9 radius / 12px nav, bottom-pinned 高级设置 only).
/// - 52 DIP / 8 radius list rows with 105deg gradient selection (zero left vertical bars) + Gallery view.
/// - clamp(140, 19vw, 285) × 32 DIP search (content + source), 5px draggable splitter, clamp(330, 48%, 620) Inspector.
/// - 380ms cubic-bezier(.28, .58, .26, 1) interruptible continuous collapse for Sidebar &amp; Inspector.
/// - Strictly zero global footer and zero "本地资料库" status block.
/// - Delete + Undo calls POST /items/{id}/restore (zero re-ingest).
/// </summary>
public partial class V15WinLibraryWindow : Window
{
    private struct PaneAnimation
    {
        public bool IsRunning;
        public double StartMs;
        public double FromWidth;
        public double ToWidth;
        public double FromProgress;
        public double ToProgress;
        public bool TargetExpanded;
    }

    private readonly LumenClipboardStore _store = LumenClipboardStore.Shared;
    private readonly Stopwatch _animClock = Stopwatch.StartNew();
    private readonly DispatcherTimer _toastHideTimer = new();

    private readonly V15WinLibraryIconButton _sidebarToggleBtn;
    private readonly V15WinLibraryIconButton _themeToggleBtn;
    private readonly V15WinLibraryIconButton _inspectorToggleBtn;

    private V15WinLibraryNavSection _activeSection = V15WinLibraryNavSection.All;
    private V15WinLibraryNavSection _lastLibrarySection = V15WinLibraryNavSection.All;
    private V15WinLibraryViewMode _viewMode;
    private V15WinLibrarySortMode _sortMode;
    private string _searchQuery = string.Empty;

    private List<LumenClipboardItem> _visibleItems = new();
    private HashSet<string> _selectedIds = new(StringComparer.Ordinal);
    private string? _primarySelectedId;
    private string? _selectionAnchorId;

    private bool _enabled = true;
    private bool _hasPositioned;
    private bool _allowRealClose;
    private bool _isDark;
    private bool _isSidebarExpanded = true;
    private bool _isInspectorExpanded = true;
    private double _sidebarCurrentWidth = V15WinLibTokens.Layout.SidebarWidth;
    private double _inspectorCurrentWidth = 420.0;
    private double? _preferredInspectorWidth;
    private PaneAnimation _sidebarAnim;
    private PaneAnimation _inspectorAnim;
    private bool _paneClockHooked;

    // 5px splitter drag state (synchronous, zero easing lag)
    private bool _isDraggingSplitter;
    private double _splitterDragStartScreenX;
    private double _splitterDragStartWidth;

    private bool _toastShown;
    private Guid _storeObserverId;

    public event Action? OpenOrbitRequested;
    public event Action<string>? OrbitHotkeyChanged;
    public event Action<string>? QuickOrbitPositionChanged;

    public bool IsAvailable
    {
        get
        {
            if (!_enabled) return false;
            if (!_store.IsConfigured) _store.EnsureConfiguredFromLocalConfig();
            return _store.IsConfigured;
        }
    }

    public V15WinLibraryWindow()
    {
        LumenWpfHost.EnsureInitialized();
        InitializeComponent();
        LumenWpfHost.AttachWindowInterop(this);

        FontFamily = V15WinTokens.Typography.UiFont;
        _viewMode = V15WinLibraryPrefs.ViewMode;
        _sortMode = V15WinLibraryPrefs.SortMode;
        _preferredInspectorWidth = V15WinLibraryPrefs.SavedInspectorWidth;

        // Topbar icon buttons
        _sidebarToggleBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Sidebar, "折叠 / 展开侧栏 (Ctrl+Alt+S)", 30, 16, 8);
        _sidebarToggleBtn.SetActive(true);
        _sidebarToggleBtn.Clicked += ToggleSidebar;
        SidebarToggleHost.Content = _sidebarToggleBtn;

        _themeToggleBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Moon, "切换浅色 / 深色主题 (Ctrl+Shift+D)", 30, 16, 8);
        _themeToggleBtn.Clicked += ToggleTheme;
        ThemeToggleHost.Content = _themeToggleBtn;

        _inspectorToggleBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Inspector, "折叠 / 展开预览面板 (Ctrl+Alt+I)", 30, 16, 8);
        _inspectorToggleBtn.SetActive(true);
        _inspectorToggleBtn.Clicked += ToggleInspector;
        InspectorToggleHost.Content = _inspectorToggleBtn;

        WireControls();
        WireStoreAndPrefs();
        ApplyTheme(_store.Preferences.Theme == LumenThemeMode.Dark);
        UpdateResponsiveGeometry(snapPanes: true);
        RebuildDataAndUi();

        SourceInitialized += (_, _) => ApplyWindowChromeTint();
        SizeChanged += (_, _) => UpdateResponsiveGeometry(snapPanes: false);
        PreviewKeyDown += OnWindowPreviewKeyDown;
        Closing += (_, e) =>
        {
            if (!_allowRealClose)
            {
                e.Cancel = true;
                Hide();
            }
        };
    }

    private void WireControls()
    {
        TopTitleText.FontFamily = V15WinTokens.Typography.UiFont;
        TopSubText.FontFamily = V15WinTokens.Typography.UiFont;
        SearchInput.FontFamily = V15WinTokens.Typography.UiFont;
        SearchPlaceholder.FontFamily = V15WinTokens.Typography.UiFont;
        SearchKbdText.FontFamily = V15WinTokens.Typography.MonoFont;
        OrbitButtonText.FontFamily = V15WinTokens.Typography.UiFont;
        ToastMessage.FontFamily = V15WinTokens.Typography.UiFont;
        ToastUndoLink.FontFamily = V15WinTokens.Typography.UiFont;

        // Search input
        SearchInput.TextChanged += (_, _) =>
        {
            _searchQuery = SearchInput.Text ?? string.Empty;
            UpdateSearchAffordances();
            if (_activeSection == V15WinLibraryNavSection.Settings && !string.IsNullOrEmpty(_searchQuery))
            {
                SelectSection(_lastLibrarySection);
            }
            else
            {
                RebuildDataAndUi();
            }
        };
        SearchInput.GotKeyboardFocus += (_, _) => UpdateSearchAffordances();
        SearchInput.LostKeyboardFocus += (_, _) => UpdateSearchAffordances();
        SearchBoxBorder.MouseLeftButtonDown += (_, _) => SearchInput.Focus();
        SearchClearBtn.MouseLeftButtonUp += (_, e) =>
        {
            SearchInput.Text = string.Empty;
            SearchInput.Focus();
            e.Handled = true;
        };

        // Topbar buttons
        NewItemButton.MouseEnter += (_, _) => NewItemButton.Background = V15WinColor.Brush(V15WinLibTokens.Toolbar.PrimaryHoverBg);
        NewItemButton.MouseLeave += (_, _) => NewItemButton.Background = V15WinColor.Brush(V15WinLibTokens.Toolbar.PrimaryBg);
        NewItemButton.MouseLeftButtonUp += (_, e) => { OpenNewTextModal(); e.Handled = true; };

        OrbitButton.MouseEnter += (_, _) => OrbitButton.Background = V15WinColor.Brush(V15WinLibTokens.Palette(_isDark).IconHoverBg);
        OrbitButton.MouseLeave += (_, _) => OrbitButton.Background = V15WinColor.Brush(V15WinLibTokens.Palette(_isDark).Panel);
        OrbitButton.MouseLeftButtonUp += (_, e) => { OpenOrbitRequested?.Invoke(); e.Handled = true; };

        // Sidebar
        SidebarView.SectionSelected += SelectSection;

        // History
        HistoryView.ItemClicked += HandleItemClick;
        HistoryView.ItemContextMenuRequested += PresentContextMenu;
        HistoryView.ViewModeChanged += mode =>
        {
            if (_viewMode == mode) return;
            _viewMode = mode;
            V15WinLibraryPrefs.ViewMode = mode;
            RebuildDataAndUi();
            if (_primarySelectedId is not null) HistoryView.ScrollToItem(_primarySelectedId);
        };
        HistoryView.SortModeChanged += mode =>
        {
            if (_sortMode == mode) return;
            _sortMode = mode;
            V15WinLibraryPrefs.SortMode = mode;
            RebuildDataAndUi();
        };

        // 5px Draggable Splitter (synchronous pointer drag, zero lag + keyboard ←/→)
        SplitterThumb.MouseEnter += (_, _) => UpdateSplitterHighlight(true);
        SplitterThumb.MouseLeave += (_, _) => { if (!_isDraggingSplitter) UpdateSplitterHighlight(false); };
        SplitterThumb.MouseLeftButtonDown += (_, e) =>
        {
            if (!_isInspectorExpanded || _activeSection == V15WinLibraryNavSection.Settings) return;
            StopPaneAnimation(ref _inspectorAnim);
            InspectorView.LockInnerWidth(null);
            _isDraggingSplitter = true;
            _splitterDragStartScreenX = PointToScreen(e.GetPosition(this)).X;
            _splitterDragStartWidth = _inspectorCurrentWidth;
            SplitterThumb.CaptureMouse();
            UpdateSplitterHighlight(true);
            e.Handled = true;
        };
        SplitterThumb.MouseMove += (_, e) =>
        {
            if (!_isDraggingSplitter) return;
            var screenX = PointToScreen(e.GetPosition(this)).X;
            var scaleX = Math.Max(0.5, LumenWin32.GetDpiScaleForWindow(this));
            var deltaDip = (screenX - _splitterDragStartScreenX) / scaleX;
            var bodyW = GetAvailableBodyWidth();
            var nextW = V15WinLibTokens.Layout.ClampedInspectorWidth(_splitterDragStartWidth - deltaDip, bodyW);
            _inspectorCurrentWidth = nextW;
            _preferredInspectorWidth = nextW;
            InspectorColumn.Width = new GridLength(nextW);
            e.Handled = true;
        };
        SplitterThumb.MouseLeftButtonUp += (_, e) =>
        {
            if (!_isDraggingSplitter) return;
            _isDraggingSplitter = false;
            SplitterThumb.ReleaseMouseCapture();
            UpdateSplitterHighlight(false);
            V15WinLibraryPrefs.SavedInspectorWidth = _inspectorCurrentWidth;
            e.Handled = true;
        };
        SplitterThumb.KeyDown += (_, e) =>
        {
            if (!_isInspectorExpanded) return;
            if (e.Key == Key.Left || e.Key == Key.Right)
            {
                var step = e.Key == Key.Left ? 20.0 : -20.0;
                var nextW = V15WinLibTokens.Layout.ClampedInspectorWidth(_inspectorCurrentWidth + step, GetAvailableBodyWidth());
                _inspectorCurrentWidth = nextW;
                _preferredInspectorWidth = nextW;
                InspectorColumn.Width = new GridLength(nextW);
                V15WinLibraryPrefs.SavedInspectorWidth = nextW;
                e.Handled = true;
            }
        };

        // Inspector
        InspectorView.CopyRequested += item => _ = CopySingleItemAsync(item);
        InspectorView.CopyRawTextRequested += CopyRawTextToClipboard;
        InspectorView.PinToggleRequested += items => _ = TogglePinAsync(items);
        InspectorView.DeleteRequested += DeleteItems;
        InspectorView.PreviewRequested += OpenQuickLook;
        InspectorView.BatchCopyRequested += BatchCopyItems;
        InspectorView.SaveEditedTextRequested += (id, txt) => _ = SaveEditedTextAsync(id, txt);

        // Settings
        SettingsView.ClearAllHistoryRequested += () => _ = ClearAllHistoryAsync();
        SettingsView.OrbitHotkeyChanged += hk =>
        {
            OrbitButton.ToolTip = $"呼出 Orbit 轨道 ({hk})";
            OrbitHotkeyChanged?.Invoke(hk);
            ShowToast($"Orbit 快捷键已更新为 {hk}", showUndo: false);
        };
        SettingsView.ToastRequested += msg => ShowToast(msg, showUndo: false);

        // Toast banner
        ToastBorder.Background = V15WinColor.Brush(V15WinTokens.Toast.Background);
        ToastBorder.BorderBrush = V15WinColor.Brush(V15WinTokens.Toast.BorderColor);
        ToastBorder.Effect = V15WinTokens.Toast.Shadow.CreateEffect();
        ToastIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Check, V15WinTokens.Toast.TextColor, 1.8);
        ToastMessage.Foreground = V15WinColor.Brush(V15WinTokens.Toast.TextColor);
        ToastUndoLink.Foreground = V15WinColor.Brush(V15WinTokens.Toast.ActionColor);
        ToastUndoLink.MouseLeftButtonUp += (_, e) =>
        {
            DismissToast(immediate: true);
            _ = UndoLastDeleteAsync();
            e.Handled = true;
        };

        _toastHideTimer.Interval = TimeSpan.FromMilliseconds(V15WinTokens.Toast.AutoDismissDelayMs);
        _toastHideTimer.Tick += (_, _) =>
        {
            _toastHideTimer.Stop();
            DismissToast(immediate: false);
        };

        OrbitButton.ToolTip = $"呼出 Orbit 轨道 ({V15WinLibraryPrefs.OrbitHotkey})";
    }

    private void WireStoreAndPrefs()
    {
        _storeObserverId = _store.AddObserver(HandleStoreEvent);
        V15WinLibraryPrefs.Changed += OnLocalLibraryPrefsChanged;
    }

    private void OnLocalLibraryPrefsChanged()
    {
        LumenWpfHost.RunOnUi(() =>
        {
            OrbitButton.ToolTip = $"呼出 Orbit 轨道 ({V15WinLibraryPrefs.OrbitHotkey})";
            RebuildDataAndUi();
        });
    }

    // MARK: Public Lifecycle API (Compatible with LumenStandaloneEntry & Program.cs)

    public void Configure(string? origin, string? managementKey, bool enabled)
    {
        _enabled = enabled;
        if (!string.IsNullOrWhiteSpace(origin) || !string.IsNullOrWhiteSpace(managementKey))
        {
            _store.Configure(origin, managementKey);
        }
        else if (enabled)
        {
            _store.EnsureConfiguredFromLocalConfig();
        }
        if (IsVisible && enabled && _store.IsConfigured)
        {
            _store.RefreshAll();
        }
    }

    public void ShowWorkspace(string? selectingItemId = null)
    {
        if (!_enabled) return;
        _store.EnsureConfiguredFromLocalConfig();

        if (!_hasPositioned)
        {
            _hasPositioned = true;
            PositionCenteredOnActiveMonitor();
        }

        if (_store.IsConfigured)
        {
            _store.RefreshAll();
        }

        if (!string.IsNullOrEmpty(selectingItemId))
        {
            SelectItemById(selectingItemId);
        }
        else
        {
            RebuildDataAndUi();
        }

        if (WindowState == WindowState.Minimized)
        {
            WindowState = WindowState.Normal;
        }
        Show();
        Activate();
        ApplyWindowChromeTint();
    }

    public void Shutdown()
    {
        _toastHideTimer.Stop();
        StopPaneClock();
        _store.RemoveObserver(_storeObserverId);
        V15WinLibraryPrefs.Changed -= OnLocalLibraryPrefsChanged;
        _allowRealClose = true;
        try { Close(); } catch { }
    }

    private void PositionCenteredOnActiveMonitor()
    {
        var monitors = LumenWin32.EnumerateMonitors();
        var mon = LumenWin32.GetActiveMonitor(monitors);
        var scaleX = mon.ScaleX > 0 ? mon.ScaleX : 1.0;
        var scaleY = mon.ScaleY > 0 ? mon.ScaleY : 1.0;
        var workW = mon.WorkAreaPx.Width / scaleX;
        var workH = mon.WorkAreaPx.Height / scaleY;
        Width = Math.Clamp(V15WinLibTokens.Layout.DefaultWindowWidth, MinWidth, Math.Max(MinWidth, workW - 48));
        Height = Math.Clamp(V15WinLibTokens.Layout.DefaultWindowHeight, MinHeight, Math.Max(MinHeight, workH - 48));
        Left = (mon.WorkAreaPx.Left / scaleX) + Math.Max(0, (workW - Width) * 0.5);
        Top = (mon.WorkAreaPx.Top / scaleY) + Math.Max(0, (workH - Height) * 0.5);
    }

    private void ApplyWindowChromeTint()
    {
        var hwnd = new WindowInteropHelper(this).Handle;
        if (hwnd == IntPtr.Zero) return;
        // Standard system title bar + Win11 rounded corners + matching light/dark caption bar.
        _ = LumenWin32.ApplyDwmBackdrop(
            hwnd,
            _isDark,
            LumenWin32.DWMSBT_NONE,
            LumenWin32.DWMWCP_ROUND,
            extendGlassFrame: false,
            allowWin10AcrylicFallback: false);
    }

    // MARK: Store Events & Theme Synchronization

    private void HandleStoreEvent(LumenStoreEvent ev)
    {
        switch (ev.Kind)
        {
            case LumenStoreEventKind.ItemsUpdated:
            case LumenStoreEventKind.ItemsCaptured:
            case LumenStoreEventKind.ItemRestored:
                RebuildDataAndUi();
                break;

            case LumenStoreEventKind.SettingsUpdated:
                SettingsView.SyncFromStore(animated: false);
                QuickOrbitPositionChanged?.Invoke(_store.Settings.QuickOrbitPosition);
                break;

            case LumenStoreEventKind.PreferencesUpdated:
                ApplyTheme(_store.Preferences.Theme == LumenThemeMode.Dark);
                SettingsView.SyncFromStore(animated: true);
                break;

            case LumenStoreEventKind.Error:
                if (_visibleItems.Count == 0)
                {
                    RebuildDataAndUi();
                }
                break;
        }
    }

    private void ToggleTheme()
    {
        _store.UpdatePreferences(p => p with
        {
            Theme = p.Theme == LumenThemeMode.Dark ? LumenThemeMode.Light : LumenThemeMode.Dark
        });
    }

    private void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        var p = V15WinLibTokens.Palette(isDark);

        Background = V15WinColor.Brush(p.Bg);
        RootGrid.Background = V15WinColor.Brush(p.Bg);
        TopBarBorder.Background = V15WinColor.Brush(p.Panel);
        TopBarBorder.BorderBrush = V15WinColor.Brush(p.Line);
        TopTitleText.Foreground = V15WinColor.Brush(p.Ink);
        TopSubText.Foreground = V15WinColor.Brush(p.Muted);

        SearchInput.Foreground = V15WinColor.Brush(p.Ink);
        SearchInput.CaretBrush = V15WinColor.Brush(p.Accent);
        SearchPlaceholder.Foreground = V15WinColor.Brush(p.Muted);
        SearchIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Search, p.SearchIconColor, 1.7);
        SearchClearIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.CloseX, p.Muted, 1.9);
        SearchKbdBadge.Background = V15WinColor.Brush(p.SearchKbdBg);
        SearchKbdText.Foreground = V15WinColor.Brush(p.SearchKbdFg);
        UpdateSearchAffordances();

        NewItemButton.Background = V15WinColor.Brush(V15WinLibTokens.Toolbar.PrimaryBg);
        NewItemIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Plus, Colors.White, 1.9);

        OrbitButton.Background = V15WinColor.Brush(p.Panel);
        OrbitButton.BorderBrush = V15WinColor.Brush(p.Line);
        OrbitButtonText.Foreground = V15WinColor.Brush(p.Ink);
        OrbitButtonIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Expand, p.Accent, 1.7);

        _sidebarToggleBtn.ApplyTheme(isDark);
        _themeToggleBtn.SetGlyph(isDark ? V15WinActionGlyph.Sun : V15WinActionGlyph.Moon, isDark ? "切换到浅色主题" : "切换到深色主题");
        _themeToggleBtn.ApplyTheme(isDark);
        _inspectorToggleBtn.ApplyTheme(isDark);

        UpdateSplitterHighlight(_isDraggingSplitter);

        SidebarView.ApplyTheme(isDark);
        HistoryView.ApplyTheme(isDark);
        InspectorView.ApplyTheme(isDark);
        SettingsView.ApplyTheme(isDark);
        ApplyWindowChromeTint();
    }

    private void UpdateSearchAffordances()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        var hasText = !string.IsNullOrEmpty(SearchInput.Text);
        var focused = SearchInput.IsKeyboardFocusWithin;

        SearchPlaceholder.Visibility = hasText ? Visibility.Collapsed : Visibility.Visible;
        SearchClearBtn.Visibility = hasText ? Visibility.Visible : Visibility.Collapsed;
        SearchKbdBadge.Visibility = (hasText || focused) ? Visibility.Collapsed : Visibility.Visible;

        SearchBoxBorder.Background = V15WinColor.Brush(focused ? p.Bg : p.SearchBg);
        SearchBoxBorder.BorderBrush = V15WinColor.Brush(focused ? V15WinLibTokens.Toolbar.SearchFocusBorder : p.SearchBorder);
    }

    private void UpdateSplitterHighlight(bool active)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        SplitterLine.Width = active ? 2.0 : 1.0;
        SplitterLine.Background = V15WinColor.Brush(active ? p.Accent : p.Line);
    }

    // MARK: 3-Pane Responsive Geometry & 380ms Continuous Collapse (§17.3)

    private double GetAvailableBodyWidth()
    {
        var total = ActualWidth > 100 ? ActualWidth : Width;
        var sideW = _isSidebarExpanded ? _sidebarCurrentWidth : 0.0;
        return Math.Max(360.0, total - sideW);
    }

    private void UpdateResponsiveGeometry(bool snapPanes)
    {
        var winW = ActualWidth > 100 ? ActualWidth : Width;
        // Exact token: `.native-search width: clamp(140px, 19vw, 285px)`
        SearchBoxBorder.Width = V15WinLibTokens.Toolbar.SearchWidthForWindow(winW);
        TopSubText.Visibility = winW >= 960 ? Visibility.Visible : Visibility.Collapsed;

        if (!_inspectorAnim.IsRunning && !_isDraggingSplitter && _isInspectorExpanded)
        {
            var clamped = V15WinLibTokens.Layout.ClampedInspectorWidth(_preferredInspectorWidth, GetAvailableBodyWidth());
            _inspectorCurrentWidth = clamped;
            if (snapPanes || InspectorColumn.Width.Value > 0)
            {
                InspectorColumn.Width = new GridLength(clamped);
            }
        }
    }

    private void ToggleSidebar()
    {
        var nextExpanded = !_isSidebarExpanded;
        _isSidebarExpanded = nextExpanded;
        _sidebarToggleBtn.SetActive(nextExpanded);

        var targetW = nextExpanded ? V15WinLibTokens.Layout.SidebarWidth : 0.0;
        var curW = SidebarColumn.Width.Value;
        var curProgress = Math.Clamp(curW / V15WinLibTokens.Layout.SidebarWidth, 0.0, 1.0);

        if (!V15WinMotion.IsEnabled)
        {
            StopPaneAnimation(ref _sidebarAnim);
            _sidebarCurrentWidth = targetW;
            SidebarColumn.Width = new GridLength(targetW);
            SidebarView.SetCollapsePresentation(nextExpanded ? 1.0 : 0.0);
            UpdateResponsiveGeometry(snapPanes: false);
            return;
        }

        _sidebarAnim = new PaneAnimation
        {
            IsRunning = true,
            StartMs = _animClock.Elapsed.TotalMilliseconds,
            FromWidth = curW,
            ToWidth = targetW,
            FromProgress = curProgress,
            ToProgress = nextExpanded ? 1.0 : 0.0,
            TargetExpanded = nextExpanded
        };
        EnsurePaneClockRunning();
    }

    private void ToggleInspector()
    {
        if (_activeSection == V15WinLibraryNavSection.Settings) return;
        var nextExpanded = !_isInspectorExpanded;
        _isInspectorExpanded = nextExpanded;
        _inspectorToggleBtn.SetActive(nextExpanded);

        var targetW = nextExpanded
            ? V15WinLibTokens.Layout.ClampedInspectorWidth(_preferredInspectorWidth, GetAvailableBodyWidth())
            : 0.0;
        var curW = InspectorColumn.Width.Value;
        var refW = Math.Max(V15WinLibTokens.Layout.InspectorMinWidth, nextExpanded ? targetW : Math.Max(curW, _inspectorCurrentWidth));
        var curProgress = Math.Clamp(curW / refW, 0.0, 1.0);

        if (!V15WinMotion.IsEnabled)
        {
            StopPaneAnimation(ref _inspectorAnim);
            _inspectorCurrentWidth = nextExpanded ? targetW : _inspectorCurrentWidth;
            InspectorView.LockInnerWidth(null);
            SplitterColumn.Width = new GridLength(nextExpanded ? V15WinLibTokens.Layout.SplitterWidth : 0.0);
            SplitterThumb.IsHitTestVisible = nextExpanded;
            SplitterThumb.Opacity = nextExpanded ? 1.0 : 0.0;
            InspectorColumn.Width = new GridLength(targetW);
            InspectorView.SetCollapsePresentation(nextExpanded ? 1.0 : 0.0);
            return;
        }

        // Lock inner inspector width during 380ms slide so text never wraps/crushes
        InspectorView.LockInnerWidth(refW);
        _inspectorAnim = new PaneAnimation
        {
            IsRunning = true,
            StartMs = _animClock.Elapsed.TotalMilliseconds,
            FromWidth = curW,
            ToWidth = targetW,
            FromProgress = curProgress,
            ToProgress = nextExpanded ? 1.0 : 0.0,
            TargetExpanded = nextExpanded
        };
        EnsurePaneClockRunning();
    }

    private void StopPaneAnimation(ref PaneAnimation anim)
    {
        anim.IsRunning = false;
        if (!_sidebarAnim.IsRunning && !_inspectorAnim.IsRunning)
        {
            StopPaneClock();
        }
    }

    private void EnsurePaneClockRunning()
    {
        if (_paneClockHooked) return;
        CompositionTarget.Rendering += OnPaneAnimationTick;
        _paneClockHooked = true;
    }

    private void StopPaneClock()
    {
        if (!_paneClockHooked) return;
        CompositionTarget.Rendering -= OnPaneAnimationTick;
        _paneClockHooked = false;
    }

    private void OnPaneAnimationTick(object? sender, EventArgs e)
    {
        var now = _animClock.Elapsed.TotalMilliseconds;
        var dur = V15WinLibTokens.Layout.PaneCollapseDurationMs;
        var curve = V15WinLibTokens.Layout.PaneCollapseCurve;

        if (_sidebarAnim.IsRunning)
        {
            var raw = Math.Clamp((now - _sidebarAnim.StartMs) / dur, 0.0, 1.0);
            var eased = curve.Evaluate(raw);
            var w = Math.Max(0.0, _sidebarAnim.FromWidth + (_sidebarAnim.ToWidth - _sidebarAnim.FromWidth) * eased);
            var prog = _sidebarAnim.FromProgress + (_sidebarAnim.ToProgress - _sidebarAnim.FromProgress) * eased;
            _sidebarCurrentWidth = w;
            SidebarColumn.Width = new GridLength(w);
            SidebarView.SetCollapsePresentation(prog);
            if (raw >= 1.0)
            {
                _sidebarAnim.IsRunning = false;
                _sidebarCurrentWidth = _sidebarAnim.ToWidth;
                SidebarColumn.Width = new GridLength(_sidebarAnim.ToWidth);
                SidebarView.SetCollapsePresentation(_sidebarAnim.ToProgress);
                UpdateResponsiveGeometry(snapPanes: false);
            }
        }

        if (_inspectorAnim.IsRunning)
        {
            var raw = Math.Clamp((now - _inspectorAnim.StartMs) / dur, 0.0, 1.0);
            var eased = curve.Evaluate(raw);
            var w = Math.Max(0.0, _inspectorAnim.FromWidth + (_inspectorAnim.ToWidth - _inspectorAnim.FromWidth) * eased);
            var prog = _inspectorAnim.FromProgress + (_inspectorAnim.ToProgress - _inspectorAnim.FromProgress) * eased;
            InspectorColumn.Width = new GridLength(w);
            SplitterColumn.Width = new GridLength(V15WinLibTokens.Layout.SplitterWidth * prog);
            SplitterThumb.Opacity = prog;
            SplitterThumb.IsHitTestVisible = prog > 0.5;
            InspectorView.SetCollapsePresentation(prog);

            if (raw >= 1.0)
            {
                _inspectorAnim.IsRunning = false;
                if (_inspectorAnim.TargetExpanded)
                {
                    _inspectorCurrentWidth = _inspectorAnim.ToWidth;
                }
                InspectorColumn.Width = new GridLength(_inspectorAnim.ToWidth);
                SplitterColumn.Width = new GridLength(_inspectorAnim.TargetExpanded ? V15WinLibTokens.Layout.SplitterWidth : 0.0);
                SplitterThumb.Opacity = _inspectorAnim.TargetExpanded ? 1.0 : 0.0;
                SplitterThumb.IsHitTestVisible = _inspectorAnim.TargetExpanded;
                InspectorView.SetCollapsePresentation(_inspectorAnim.ToProgress);
                InspectorView.LockInnerWidth(null);
            }
        }

        if (!_sidebarAnim.IsRunning && !_inspectorAnim.IsRunning)
        {
            StopPaneClock();
        }
    }

    // MARK: Section Switching, Filtering, Search (Content + Source) & Sorting

    private void SelectSection(V15WinLibraryNavSection section)
    {
        if (section == _activeSection) return;
        _activeSection = section;
        if (section.Kind != V15WinLibraryNavKind.Settings)
        {
            _lastLibrarySection = section;
        }

        SidebarView.SetActiveSection(section);
        TopTitleText.Text = section.PageTitle;
        TopSubText.Text = section.PageSubtitle;

        var isSettings = section.Kind == V15WinLibraryNavKind.Settings;
        _inspectorToggleBtn.SetEnabledState(!isSettings);
        LibraryBodyGrid.Visibility = isSettings ? Visibility.Collapsed : Visibility.Visible;
        SettingsView.Visibility = isSettings ? Visibility.Visible : Visibility.Collapsed;

        if (isSettings)
        {
            SettingsView.SyncFromStore(animated: false);
            return;
        }

        RebuildDataAndUi();
    }

    private void RebuildDataAndUi()
    {
        var allItems = _store.Items;
        UpdateSidebarCounts(allItems);

        // 1. Section filter
        var cutoff = DateTime.Now.AddHours(-24);
        IEnumerable<LumenClipboardItem> query = _activeSection.Kind switch
        {
            V15WinLibraryNavKind.Pinned => allItems.Where(x => x.Pinned),
            V15WinLibraryNavKind.Recent => allItems.Where(x => x.IsToday || x.LocalTimestamp >= cutoff),
            V15WinLibraryNavKind.Category when _activeSection.Category != V15WinLogicalCategory.All
                => allItems.Where(x => x.GetV15LogicalCategory() == _activeSection.Category),
            _ => allItems
        };

        // 2. Search filter (content + source + identity + filenames)
        var q = (_searchQuery ?? string.Empty).Trim();
        if (!string.IsNullOrEmpty(q))
        {
            query = query.Where(item => MatchesSearch(item, q));
        }

        // 3. Sort (最新优先 / 最早优先 / 按标题)
        var list = query.ToList();
        switch (_sortMode)
        {
            case V15WinLibrarySortMode.Newest:
                list.Sort((a, b) => EffectiveTimestampMs(b).CompareTo(EffectiveTimestampMs(a)));
                break;
            case V15WinLibrarySortMode.Oldest:
                list.Sort((a, b) => EffectiveTimestampMs(a).CompareTo(EffectiveTimestampMs(b)));
                break;
            case V15WinLibrarySortMode.TitleAsc:
                list.Sort((a, b) => StringComparer.CurrentCultureIgnoreCase.Compare(a.DisplayTitle, b.DisplayTitle));
                break;
        }

        _visibleItems = list;
        var validIds = new HashSet<string>(_visibleItems.Select(x => x.Id), StringComparer.Ordinal);
        _selectedIds.IntersectWith(validIds);
        if (_primarySelectedId is not null && !validIds.Contains(_primarySelectedId))
        {
            _primarySelectedId = null;
        }
        if (_selectedIds.Count == 0 && _visibleItems.Count > 0)
        {
            var firstId = _visibleItems[0].Id;
            _selectedIds.Add(firstId);
            _primarySelectedId = firstId;
            _selectionAnchorId = firstId;
        }
        else if (_primarySelectedId is null)
        {
            _primarySelectedId = _visibleItems.FirstOrDefault(x => _selectedIds.Contains(x.Id))?.Id;
        }

        SyncSelectionToViews();
    }

    private static long EffectiveTimestampMs(LumenClipboardItem item)
        => item.LastSeenAtMs > 0 ? item.LastSeenAtMs : item.CreatedAtMs;

    private static bool MatchesSearch(LumenClipboardItem item, string q)
    {
        if (item.DisplayTitle.Contains(q, StringComparison.OrdinalIgnoreCase)) return true;
        if (item.EffectiveText.Contains(q, StringComparison.OrdinalIgnoreCase)) return true;
        if (item.SourceLabel.Contains(q, StringComparison.OrdinalIgnoreCase)) return true;
        if (item.SourceApp.Contains(q, StringComparison.OrdinalIgnoreCase)) return true;
        var resolvedSource = V15WinSourceAttribution.GetDisplayName(item);
        if (resolvedSource.Contains(q, StringComparison.OrdinalIgnoreCase)) return true;
        if (item.GetV15Identity().DisplayName.Contains(q, StringComparison.OrdinalIgnoreCase)) return true;
        if (item.SafeFiles.Any(f => f.Contains(q, StringComparison.OrdinalIgnoreCase))) return true;
        return false;
    }

    private void UpdateSidebarCounts(IReadOnlyList<LumenClipboardItem> allItems)
    {
        var cutoff = DateTime.Now.AddHours(-24);
        var pinned = 0;
        var recent = 0;
        var byCat = new Dictionary<V15WinLogicalCategory, int>();
        foreach (var item in allItems)
        {
            if (item.Pinned) pinned++;
            if (item.IsToday || item.LocalTimestamp >= cutoff) recent++;
            var cat = item.GetV15LogicalCategory();
            byCat[cat] = byCat.TryGetValue(cat, out var cur) ? cur + 1 : 1;
        }
        SidebarView.UpdateCounts(allItems.Count, pinned, recent, byCat);
    }

    private void SyncSelectionToViews()
    {
        var showSource = V15WinLibraryPrefs.ShowSource;
        HistoryView.ConfigureHeader(_activeSection.SectionHeading, _visibleItems.Count, _selectedIds.Count);

        string? emptyMsg = null;
        if (_visibleItems.Count == 0)
        {
            if (!_store.IsConfigured)
            {
                emptyMsg = "尚未检测到 AIH 剪贴板服务配置 · 请启动本地服务后重试";
            }
            else if (!string.IsNullOrWhiteSpace(_store.LastError))
            {
                emptyMsg = $"无法连接 AIH 剪贴板服务（{_store.LastError}）";
            }
            else if (!string.IsNullOrWhiteSpace(_searchQuery))
            {
                emptyMsg = $"未找到与“{_searchQuery.Trim()}”匹配的记录";
            }
            else
            {
                emptyMsg = "暂无剪贴板记录";
            }
        }

        HistoryView.UpdateDisplay(_visibleItems, _selectedIds, _viewMode, _sortMode, _isDark, showSource, emptyMsg);
        var selectedModels = _visibleItems.Where(x => _selectedIds.Contains(x.Id)).ToList();
        InspectorView.UpdateSelection(selectedModels, _isDark, showSource);
    }

    private void SelectItemById(string id)
    {
        if (!_visibleItems.Any(x => string.Equals(x.Id, id, StringComparison.Ordinal)))
        {
            _activeSection = V15WinLibraryNavSection.All;
            _lastLibrarySection = V15WinLibraryNavSection.All;
            _searchQuery = string.Empty;
            SearchInput.Text = string.Empty;
            SidebarView.SetActiveSection(V15WinLibraryNavSection.All);
            LibraryBodyGrid.Visibility = Visibility.Visible;
            SettingsView.Visibility = Visibility.Collapsed;
            RebuildDataAndUi();
        }
        if (!_visibleItems.Any(x => string.Equals(x.Id, id, StringComparison.Ordinal))) return;
        _selectedIds = new HashSet<string>(StringComparer.Ordinal) { id };
        _primarySelectedId = id;
        _selectionAnchorId = id;
        SyncSelectionToViews();
        HistoryView.ScrollToItem(id);
    }

    private void HandleItemClick(string id, ModifierKeys mods, int clickCount)
    {
        if ((mods & ModifierKeys.Shift) != 0)
        {
            var anchor = _selectionAnchorId ?? _primarySelectedId;
            var aIdx = anchor is not null ? _visibleItems.FindIndex(x => string.Equals(x.Id, anchor, StringComparison.Ordinal)) : -1;
            var tIdx = _visibleItems.FindIndex(x => string.Equals(x.Id, id, StringComparison.Ordinal));
            if (aIdx >= 0 && tIdx >= 0)
            {
                var lo = Math.Min(aIdx, tIdx);
                var hi = Math.Max(aIdx, tIdx);
                _selectedIds = new HashSet<string>(_visibleItems.GetRange(lo, hi - lo + 1).Select(x => x.Id), StringComparer.Ordinal);
                _primarySelectedId = id;
            }
        }
        else if ((mods & ModifierKeys.Control) != 0)
        {
            if (!_selectedIds.Add(id))
            {
                _selectedIds.Remove(id);
                if (string.Equals(_primarySelectedId, id, StringComparison.Ordinal))
                {
                    _primarySelectedId = _visibleItems.FirstOrDefault(x => _selectedIds.Contains(x.Id))?.Id;
                }
            }
            else
            {
                _primarySelectedId = id;
                _selectionAnchorId = id;
            }
        }
        else
        {
            _selectedIds = new HashSet<string>(StringComparer.Ordinal) { id };
            _primarySelectedId = id;
            _selectionAnchorId = id;
        }

        SyncSelectionToViews();

        if (clickCount == 2)
        {
            var item = _visibleItems.FirstOrDefault(x => string.Equals(x.Id, id, StringComparison.Ordinal));
            if (item is not null) _ = CopySingleItemAsync(item);
        }
    }

    // MARK: Context Menu & Item Actions (Copy, Batch, Pin, Delete + /restore Undo, New, Edit, Space Preview)

    private void PresentContextMenu(string id, FrameworkElement placementTarget)
    {
        if (!_selectedIds.Contains(id))
        {
            _selectedIds = new HashSet<string>(StringComparer.Ordinal) { id };
            _primarySelectedId = id;
            _selectionAnchorId = id;
            SyncSelectionToViews();
        }
        var items = _visibleItems.Where(x => _selectedIds.Contains(x.Id)).ToList();
        if (items.Count == 0) return;

        var menu = new ContextMenu { PlacementTarget = placementTarget };

        var copyMi = new MenuItem { Header = items.Count > 1 ? $"批量复制 ({items.Count})" : "复制 (Enter)" };
        copyMi.Click += (_, _) => { if (items.Count > 1) BatchCopyItems(items); else _ = CopySingleItemAsync(items[0]); };
        menu.Items.Add(copyMi);

        var prevMi = new MenuItem { Header = "完整预览 (Space)" };
        prevMi.Click += (_, _) => OpenQuickLook(items);
        menu.Items.Add(prevMi);

        var allPinned = items.All(x => x.Pinned);
        var pinMi = new MenuItem { Header = allPinned ? "取消固定" : "固定记录" };
        pinMi.Click += (_, _) => _ = TogglePinAsync(items);
        menu.Items.Add(pinMi);

        if (items.Count == 1 && items[0].Kind is "text" or "link")
        {
            var editMi = new MenuItem { Header = "编辑文本" };
            editMi.Click += (_, _) =>
            {
                if (!_isInspectorExpanded) ToggleInspector();
                InspectorView.BeginInlineEdit();
            };
            menu.Items.Add(editMi);
        }

        menu.Items.Add(new Separator());
        var delMi = new MenuItem { Header = items.Count > 1 ? $"移除所选 ({items.Count})" : "移除记录 (Delete)" };
        delMi.Click += (_, _) => DeleteItems(items);
        menu.Items.Add(delMi);

        menu.IsOpen = true;
    }

    private async Task CopySingleItemAsync(LumenClipboardItem item)
    {
        var (ok, err) = await _store.CopyToOsClipboardAsync(item.Id);
        if (ok)
        {
            if (string.Equals(_primarySelectedId, item.Id, StringComparison.Ordinal))
            {
                InspectorView.CopyButton.ShowSuccess();
            }
            ShowToast("已复制到剪贴板", showUndo: false);
        }
        else
        {
            if (string.Equals(_primarySelectedId, item.Id, StringComparison.Ordinal))
            {
                InspectorView.CopyButton.ShowFailure();
            }
            ShowToast($"复制失败：{err}", showUndo: false);
        }
    }

    private void CopyRawTextToClipboard(string text)
    {
        try
        {
            Clipboard.SetText(text);
            ShowToast($"已复制 {text}", showUndo: false);
        }
        catch (Exception ex)
        {
            ShowToast($"写入剪贴板失败：{ex.Message}", showUndo: false);
        }
    }

    private void BatchCopyItems(IReadOnlyList<LumenClipboardItem> items)
    {
        if (items.Count == 0) return;
        if (items.Count == 1)
        {
            _ = CopySingleItemAsync(items[0]);
            return;
        }

        try
        {
            if (items.All(x => x.Kind == "file" && x.SafeFiles.Count > 0))
            {
                var existing = items.SelectMany(x => x.SafeFiles).Where(File.Exists).Distinct(StringComparer.OrdinalIgnoreCase).ToList();
                if (existing.Count == 0)
                {
                    ShowToast("所选文件已不存在，无法批量复制", showUndo: false);
                    return;
                }
                var dropList = new StringCollection();
                foreach (var p in existing) dropList.Add(p);
                Clipboard.SetFileDropList(dropList);
                ShowToast($"已复制 {existing.Count} 个文件到剪贴板", showUndo: false);
                return;
            }

            if (items.All(x => x.Kind is "text" or "link"))
            {
                var joined = string.Join(Environment.NewLine, items.Select(x => x.EffectiveText));
                Clipboard.SetText(joined);
                ShowToast($"已合并复制 {items.Count} 条文本", showUndo: false);
                return;
            }

            ShowToast("混合类型不支持直接合并写入剪贴板，请单项复制或批量预览", showUndo: false);
        }
        catch (Exception ex)
        {
            ShowToast($"批量复制失败：{ex.Message}", showUndo: false);
        }
    }

    private void OpenQuickLook(IReadOnlyList<LumenClipboardItem> selected)
    {
        if (selected.Count == 0) return;
        // Phase W2 bridge: reuses existing LumenPreviewWindow renderer container until Phase W3 Quick Look rewrite
        var queue = selected.Count > 1 ? selected : _visibleItems;
        var initialId = _primarySelectedId ?? selected[0].Id;
        LumenPreviewWindow.Shared.Open(queue, initialId);
    }

    private async Task TogglePinAsync(IReadOnlyList<LumenClipboardItem> items)
    {
        if (items.Count == 0) return;
        var nextPinned = !items.All(x => x.Pinned);
        if (items.Count == 1)
        {
            var (ok, _, err) = await _store.SetPinnedAsync(items[0].Id, nextPinned);
            ShowToast(ok ? (nextPinned ? "已固定记录" : "已取消固定") : $"更新固定状态失败：{err}", showUndo: false);
        }
        else
        {
            await _store.BatchSetPinnedAsync(items.Select(x => x.Id).ToList(), nextPinned);
            ShowToast(nextPinned ? $"已固定 {items.Count} 条记录" : $"已取消固定 {items.Count} 条记录", showUndo: false);
        }
    }

    private void DeleteItems(IReadOnlyList<LumenClipboardItem> items)
    {
        if (items.Count == 0) return;
        var deleteSet = new HashSet<string>(items.Select(x => x.Id), StringComparer.Ordinal);
        var firstIdx = _visibleItems.FindIndex(x => deleteSet.Contains(x.Id));
        if (firstIdx < 0) firstIdx = 0;
        var remaining = _visibleItems.Where(x => !deleteSet.Contains(x.Id)).ToList();
        var nextFocusId = remaining.Count > 0 ? remaining[Math.Min(firstIdx, remaining.Count - 1)].Id : null;

        _selectedIds = nextFocusId is not null
            ? new HashSet<string>(StringComparer.Ordinal) { nextFocusId }
            : new HashSet<string>(StringComparer.Ordinal);
        _primarySelectedId = nextFocusId;
        _selectionAnchorId = nextFocusId;

        if (items.Count == 1)
        {
            var id = items[0].Id;
            _ = DeleteSingleAsync(id);
            ShowToast("已移除记录（未删除原文件）", showUndo: true);
        }
        else
        {
            var ids = items.Select(x => x.Id).ToList();
            _ = DeleteBatchAsync(ids);
            ShowToast($"已移除 {ids.Count} 条记录", showUndo: true);
        }
    }

    private async Task DeleteSingleAsync(string id)
    {
        var (ok, err) = await _store.DeleteItemAsync(id, optimistic: true);
        if (!ok) ShowToast($"移除失败：{err}", showUndo: false);
    }

    private async Task DeleteBatchAsync(IReadOnlyList<string> ids)
    {
        var (ok, _, err) = await _store.BatchDeleteAsync(ids);
        if (!ok) ShowToast($"批量移除失败：{err}", showUndo: false);
    }

    private async Task UndoLastDeleteAsync()
    {
        if (!_store.CanUndoDelete)
        {
            ShowToast("没有可撤销的删除记录", showUndo: false);
            return;
        }
        // Strictly calls POST /items/{id}/restore (no re-ingest)
        var (ok, restored, err) = await _store.UndoLastDeleteAsync();
        if (ok && restored is not null)
        {
            RebuildDataAndUi();
            if (_visibleItems.Any(x => string.Equals(x.Id, restored.Id, StringComparison.Ordinal)))
            {
                _selectedIds = new HashSet<string>(StringComparer.Ordinal) { restored.Id };
                _primarySelectedId = restored.Id;
                _selectionAnchorId = restored.Id;
                SyncSelectionToViews();
                HistoryView.ScrollToItem(restored.Id);
            }
            ShowToast("已恢复移除的记录", showUndo: false);
        }
        else
        {
            ShowToast($"撤销失败：{err}", showUndo: false);
        }
    }

    private async Task ClearAllHistoryAsync()
    {
        var ids = _store.Items.Select(x => x.Id).ToList();
        if (ids.Count == 0)
        {
            ShowToast("历史记录已为空", showUndo: false);
            return;
        }
        var (ok, deleted, err) = await _store.BatchDeleteAsync(ids);
        ShowToast(ok ? $"已清空 {deleted} 条历史记录" : $"清空失败：{err}", showUndo: false);
    }

    private void OpenNewTextModal()
    {
        var dlg = new V15WinNewTextDialog(_isDark) { Owner = this };
        if (dlg.ShowDialog() == true && !string.IsNullOrWhiteSpace(dlg.ResultText))
        {
            _ = CreateNewTextAsync(dlg.ResultText);
        }
    }

    private async Task CreateNewTextAsync(string text)
    {
        var (ok, created, err) = await _store.CreateTextItemAsync(text);
        if (ok && created is not null)
        {
            if (_activeSection.Kind == V15WinLibraryNavKind.Settings)
            {
                SelectSection(V15WinLibraryNavSection.All);
            }
            SelectItemById(created.Id);
            ShowToast("已新建剪贴板记录", showUndo: false);
        }
        else
        {
            ShowToast($"新建失败：{err}", showUndo: false);
        }
    }

    private async Task SaveEditedTextAsync(string itemId, string newText)
    {
        var (ok, updated, err) = await _store.UpdateTextItemAsync(itemId, newText);
        if (ok && updated is not null)
        {
            _selectedIds = new HashSet<string>(StringComparer.Ordinal) { updated.Id };
            _primarySelectedId = updated.Id;
            _selectionAnchorId = updated.Id;
            RebuildDataAndUi();
            ShowToast("文本已保存", showUndo: false);
        }
        else
        {
            ShowToast($"保存失败：{err}", showUndo: false);
        }
    }

    // MARK: Toast Banner

    private void ShowToast(string message, bool showUndo)
    {
        _toastHideTimer.Stop();
        ToastMessage.Text = message;
        ToastUndoLink.Visibility = (showUndo && _store.CanUndoDelete) ? Visibility.Visible : Visibility.Collapsed;
        ToastBorder.Visibility = Visibility.Visible;
        _toastShown = true;

        if (V15WinMotion.IsEnabled)
        {
            ToastBorder.BeginAnimation(OpacityProperty, new DoubleAnimation(1.0, TimeSpan.FromMilliseconds(220)), HandoffBehavior.SnapshotAndReplace);
        }
        else
        {
            ToastBorder.BeginAnimation(OpacityProperty, null);
            ToastBorder.Opacity = 1.0;
        }
        _toastHideTimer.Start();
    }

    private void DismissToast(bool immediate)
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

        var fade = new DoubleAnimation(0.0, TimeSpan.FromMilliseconds(200));
        fade.Completed += (_, _) => { if (!_toastShown) ToastBorder.Visibility = Visibility.Collapsed; };
        ToastBorder.BeginAnimation(OpacityProperty, fade, HandoffBehavior.SnapshotAndReplace);
    }

    // MARK: Window-Scoped Keyboard Shortcuts (Respects Active Text Inputs)

    private void OnWindowPreviewKeyDown(object sender, KeyEventArgs e)
    {
        var mods = Keyboard.Modifiers;
        var ctrl = (mods & ModifierKeys.Control) != 0;
        var alt = (mods & ModifierKeys.Alt) != 0;
        var shift = (mods & ModifierKeys.Shift) != 0;
        var key = e.Key == Key.System ? e.SystemKey : e.Key;

        // Global shortcuts even while search has focus
        if (ctrl && !alt && !shift && key == Key.F)
        {
            if (_activeSection.Kind == V15WinLibraryNavKind.Settings) SelectSection(_lastLibrarySection);
            SearchInput.Focus();
            SearchInput.SelectAll();
            e.Handled = true;
            return;
        }
        if (ctrl && !alt && !shift && key == Key.N)
        {
            OpenNewTextModal();
            e.Handled = true;
            return;
        }
        if (ctrl && !alt && !shift && key == Key.OemComma)
        {
            SelectSection(V15WinLibraryNavSection.Settings);
            e.Handled = true;
            return;
        }
        if (ctrl && shift && !alt && key == Key.D)
        {
            ToggleTheme();
            e.Handled = true;
            return;
        }
        if (ctrl && alt && !shift && key == Key.S)
        {
            ToggleSidebar();
            e.Handled = true;
            return;
        }
        if (ctrl && alt && !shift && key == Key.I)
        {
            ToggleInspector();
            e.Handled = true;
            return;
        }

        if (key == Key.Escape)
        {
            if (InspectorView.IsInlineEditing)
            {
                InspectorView.CancelInlineEdit();
                e.Handled = true;
                return;
            }
            if (!string.IsNullOrEmpty(SearchInput.Text))
            {
                SearchInput.Text = string.Empty;
                e.Handled = true;
                return;
            }
            if (_selectedIds.Count > 1 && _primarySelectedId is not null)
            {
                _selectedIds = new HashSet<string>(StringComparer.Ordinal) { _primarySelectedId };
                SyncSelectionToViews();
                e.Handled = true;
                return;
            }
        }

        // Do not hijack keys while user is typing in any TextBox or operating a ComboBox
        if (Keyboard.FocusedElement is TextBox or ComboBox or ComboBoxItem || InspectorView.IsInlineEditing) return;

        if (!ctrl && !alt && !shift && key == Key.OemQuestion) // '/'
        {
            if (_activeSection.Kind == V15WinLibraryNavKind.Settings) SelectSection(_lastLibrarySection);
            SearchInput.Focus();
            e.Handled = true;
            return;
        }

        if (_activeSection.Kind == V15WinLibraryNavKind.Settings) return;

        if (ctrl && !alt && !shift && key == Key.A)
        {
            _selectedIds = new HashSet<string>(_visibleItems.Select(x => x.Id), StringComparer.Ordinal);
            if (_primarySelectedId is null && _visibleItems.Count > 0) _primarySelectedId = _visibleItems[0].Id;
            SyncSelectionToViews();
            e.Handled = true;
            return;
        }

        if (ctrl && !alt && !shift && key == Key.Z)
        {
            if (_store.CanUndoDelete)
            {
                _ = UndoLastDeleteAsync();
                e.Handled = true;
            }
            return;
        }

        if (!ctrl && !alt)
        {
            switch (key)
            {
                case Key.Space:
                {
                    var selected = _visibleItems.Where(x => _selectedIds.Contains(x.Id)).ToList();
                    if (selected.Count > 0)
                    {
                        OpenQuickLook(selected);
                        e.Handled = true;
                    }
                    return;
                }
                case Key.Enter:
                {
                    var selected = _visibleItems.Where(x => _selectedIds.Contains(x.Id)).ToList();
                    if (selected.Count > 1) BatchCopyItems(selected);
                    else if (selected.Count == 1) _ = CopySingleItemAsync(selected[0]);
                    e.Handled = true;
                    return;
                }
                case Key.Delete:
                case Key.Back:
                {
                    var selected = _visibleItems.Where(x => _selectedIds.Contains(x.Id)).ToList();
                    if (selected.Count > 0)
                    {
                        DeleteItems(selected);
                        e.Handled = true;
                    }
                    return;
                }
                case Key.Up:
                case Key.Down:
                {
                    StepSelection(key == Key.Down ? 1 : -1);
                    e.Handled = true;
                    return;
                }
            }
        }
    }

    private void StepSelection(int delta)
    {
        if (_visibleItems.Count == 0) return;
        var curIdx = _primarySelectedId is not null
            ? _visibleItems.FindIndex(x => string.Equals(x.Id, _primarySelectedId, StringComparison.Ordinal))
            : -1;
        var nextIdx = curIdx < 0 ? 0 : Math.Clamp(curIdx + delta, 0, _visibleItems.Count - 1);
        var nextId = _visibleItems[nextIdx].Id;
        _selectedIds = new HashSet<string>(StringComparer.Ordinal) { nextId };
        _primarySelectedId = nextId;
        _selectionAnchorId = nextId;
        SyncSelectionToViews();
        HistoryView.ScrollToItem(nextId);
    }
}
