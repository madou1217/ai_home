using System;
using System.Collections.Generic;
using System.Linq;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;

namespace AihLumenClipboard.V15;

// MARK: - V15 Native Library Settings Page (.native-settings, max-width 720, zero alert cards, zero left bars)

public sealed class V15WinLibrarySettingsView : ScrollViewer
{
    private readonly StackPanel _centerColumn = new();
    private readonly List<TextBlock> _sectionHeaders = new();
    private readonly List<Border> _groupBorders = new();
    private readonly List<Border> _rowDividers = new();
    private readonly List<TextBlock> _rowTitles = new();
    private readonly List<TextBlock> _rowSubtitles = new();

    // Live in-place controls (never recreated on toggle)
    private readonly ComboBox _themeCombo = new();
    private readonly V15WinLibraryToggleSwitch _motionSwitch = new(true, "动态效果");
    private readonly V15WinLibraryToggleSwitch _glowSwitch = new(true, "光学高光与材质");
    private readonly V15WinLibraryToggleSwitch _particlesSwitch = new(true, "柔光粒子");

    private readonly V15WinLibraryToggleSwitch _showSourceSwitch = new(true, "显示复制来源");
    private readonly V15WinLibraryToggleSwitch _captureSwitch = new(false, "自动采集系统剪贴板");
    private readonly TextBox _excludeInput = new();
    private readonly Border _excludeAddBtn = new();
    private readonly WrapPanel _excludedChips = new();

    private readonly ComboBox _hotkeyCombo = new();
    private readonly TextBlock _shortcutSummary = new();

    private readonly ComboBox _retentionCombo = new();
    private readonly ComboBox _maxItemsCombo = new();
    private readonly V15WinLibraryToggleSwitch _syncSwitch = new(false, "跨设备剪贴板同步");
    private readonly Border _syncNowBtn = new();
    private readonly Border _clearHistoryBtn = new();

    private readonly int[] _retentionOptions = { 7, 30, 90, 365 };
    private readonly int[] _maxItemsOptions = { 100, 500, 1000, 5000 };

    private bool _isDark;
    private bool _suppressEvents;

    public event Action? ClearAllHistoryRequested;
    public event Func<string, string?>? OrbitHotkeyChanged;
    public event Action<string>? ToastRequested;

    public V15WinLibrarySettingsView()
    {
        VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled;
        BorderThickness = new Thickness(0);

        _centerColumn.Orientation = Orientation.Vertical;
        _centerColumn.MaxWidth = V15WinLibTokens.Settings.MaxColumnWidth;
        _centerColumn.HorizontalAlignment = HorizontalAlignment.Stretch;
        _centerColumn.Margin = new Thickness(24, 20, 24, 32);

        ConfigureControls();
        BuildSections();

        Content = _centerColumn;
        SyncFromStore(animated: false);
        ApplyTheme(V15WinMotion.IsDarkTheme);
    }

    private void ConfigureControls()
    {
        StyleCombo(_themeCombo, 118);
        _themeCombo.Items.Add("浅色");
        _themeCombo.Items.Add("深色");
        _themeCombo.SelectionChanged += (_, _) =>
        {
            if (_suppressEvents) return;
            var next = _themeCombo.SelectedIndex == 1 ? LumenThemeMode.Dark : LumenThemeMode.Light;
            LumenClipboardStore.Shared.UpdatePreferences(p => p with { Theme = next });
        };

        _motionSwitch.Toggled += enabled =>
            LumenClipboardStore.Shared.UpdatePreferences(p => p with { Motion = enabled });
        _glowSwitch.Toggled += enabled =>
            LumenClipboardStore.Shared.UpdatePreferences(p => p with { Glow = enabled });
        _particlesSwitch.Toggled += enabled =>
            LumenClipboardStore.Shared.UpdatePreferences(p => p with { Particles = enabled });

        _showSourceSwitch.Toggled += enabled => V15WinLibraryPrefs.ShowSource = enabled;
        _captureSwitch.Toggled += enabled => _ = PatchBoolSettingAsync("captureEnabled", enabled, "更新采集设置失败");

        _excludeInput.FontFamily = V15WinTokens.Typography.UiFont;
        _excludeInput.FontSize = 12;
        _excludeInput.Width = 196;
        _excludeInput.Height = 28;
        _excludeInput.Padding = new Thickness(8, 4, 8, 4);
        _excludeInput.VerticalContentAlignment = VerticalAlignment.Center;
        _excludeInput.ToolTip = "输入应用进程名（如 1Password、KeePass）";
        _excludeInput.KeyDown += (_, e) =>
        {
            if (e.Key == Key.Enter)
            {
                AddExcludedApp();
                e.Handled = true;
            }
        };

        StyleActionPill(_excludeAddBtn, "添加", isDanger: false, AddExcludedApp);

        StyleCombo(_hotkeyCombo, 128);
        foreach (var hk in V15WinLibraryPrefs.SupportedOrbitHotkeys)
        {
            _hotkeyCombo.Items.Add(hk);
        }
        _hotkeyCombo.SelectionChanged += (_, _) =>
        {
            if (_suppressEvents || _hotkeyCombo.SelectedIndex < 0) return;
            var chosen = V15WinLibraryPrefs.SupportedOrbitHotkeys[
                Math.Clamp(_hotkeyCombo.SelectedIndex, 0, V15WinLibraryPrefs.SupportedOrbitHotkeys.Length - 1)];
            var error = OrbitHotkeyChanged is null ? "快捷键服务不可用" : OrbitHotkeyChanged(chosen);
            if (error is not null)
            {
                SyncFromStore(animated: false);
                ToastRequested?.Invoke(error);
                return;
            }
            V15WinLibraryPrefs.OrbitHotkey = chosen;
            ToastRequested?.Invoke($"Orbit 快捷键已更新为 {chosen}");
        };

        _shortcutSummary.Text = "Ctrl+F 搜索 · Ctrl+N 新建 · Ctrl+A 全选 · Ctrl+Z 撤销 · Space 预览 · Enter 复制 · Delete 移除";
        _shortcutSummary.FontFamily = V15WinTokens.Typography.MonoFont;
        _shortcutSummary.FontSize = 11.0;
        _shortcutSummary.TextWrapping = TextWrapping.Wrap;
        _shortcutSummary.Margin = new Thickness(0, 6, 0, 0);

        StyleCombo(_retentionCombo, 118);
        foreach (var d in _retentionOptions) _retentionCombo.Items.Add($"{d} 天");
        _retentionCombo.SelectionChanged += (_, _) =>
        {
            if (_suppressEvents || _retentionCombo.SelectedIndex < 0) return;
            var days = _retentionOptions[Math.Clamp(_retentionCombo.SelectedIndex, 0, _retentionOptions.Length - 1)];
            _ = PatchIntSettingAsync("retentionDays", days, "更新保留期限失败");
        };

        StyleCombo(_maxItemsCombo, 118);
        foreach (var cap in _maxItemsOptions) _maxItemsCombo.Items.Add($"{cap} 条");
        _maxItemsCombo.SelectionChanged += (_, _) =>
        {
            if (_suppressEvents || _maxItemsCombo.SelectedIndex < 0) return;
            var maxItems = _maxItemsOptions[Math.Clamp(_maxItemsCombo.SelectedIndex, 0, _maxItemsOptions.Length - 1)];
            _ = PatchIntSettingAsync("maxItems", maxItems, "更新上限失败");
        };

        _syncSwitch.Toggled += enabled => _ = PatchBoolSettingAsync("syncEnabled", enabled, "更新同步开关失败");
        StyleActionPill(_syncNowBtn, "立即同步", isDanger: false, () => _ = TriggerSyncNowAsync());
        StyleActionPill(_clearHistoryBtn, "清空历史记录…", isDanger: true, ConfirmClearHistory);
    }

    private void BuildSections()
    {
        AddSection("外观与动效", new[]
        {
            BuildRow("界面主题", "在 Orbit 轨道与管理窗口间即时同步浅色 / 深色外观", _themeCombo),
            BuildRow("动态效果", "启用面板连续折叠、列表过渡与粒子动画（系统“减弱动态效果”优先级更高）", _motionSwitch),
            BuildRow("光学高光与材质", "Orbit 指针光泽、顶边高光与选中光带", _glowSwitch),
            BuildRow("柔光粒子", "卡片移除解构与实时捕获聚合粒子", _particlesSwitch)
        });

        var excludeRight = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        excludeRight.Children.Add(_excludeInput);
        _excludeAddBtn.Margin = new Thickness(6, 0, 0, 0);
        excludeRight.Children.Add(_excludeAddBtn);
        _excludedChips.Orientation = Orientation.Horizontal;
        _excludedChips.Margin = new Thickness(0, 8, 0, 0);

        AddSection("来源与隐私", new[]
        {
            BuildRow("显示复制来源", "在列表、画廊、Orbit 与详情面板中展示来源应用（仅控制展示，不停止采集）", _showSourceSwitch),
            BuildRow("自动采集系统剪贴板", "记录外部应用复制的文本、代码、链接、图片与文件集合", _captureSwitch),
            BuildRow("隐私排除应用", "来自排除列表的敏感内容不纳入剪贴板历史", excludeRight, _excludedChips)
        });

        var screenshot = new Button { Content = "截屏", Padding = new Thickness(12, 4, 12, 4) };
        screenshot.Click += (_, _) => LumenScreenshot.Capture();
        screenshot.IsVisibleChanged += (_, _) => {
            screenshot.Content = LumenScreenshot.Error is null ? "截屏" : "截屏 · 快捷键不可用";
            screenshot.ToolTip = LumenScreenshot.Error ?? LumenScreenshot.Shortcut;
        };
        AddSection("快捷键", new[]
        {
            BuildRow("呼出 Orbit 轨道", "Windows 默认 Alt+V，可在下方即时重绑", _hotkeyCombo),
            BuildRow("区域截屏", LumenScreenshot.Shortcut + " 拖选区域，松开复制到剪贴板", screenshot),
            BuildRow("管理窗口快捷键", "输入框激活时自动让出焦点，避免误触发全局动作", null, _shortcutSummary)
        });

        var syncRight = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        _syncNowBtn.Margin = new Thickness(0, 0, 10, 0);
        syncRight.Children.Add(_syncNowBtn);
        syncRight.Children.Add(_syncSwitch);

        AddSection("存储与同步", new[]
        {
            BuildRow("历史保留期限", "超出期限的非固定记录将按策略自动清理", _retentionCombo),
            BuildRow("最大历史记录数", "控制资料库容量上限（固定记录优先保留）", _maxItemsCombo),
            BuildRow("跨设备剪贴板同步", "通过已配置的 AIH 服务端在受信任设备间同步历史", syncRight),
            BuildRow("清空历史记录", "仅清空剪贴板历史条目，绝不删除磁盘上的原始文件", _clearHistoryBtn)
        });

        var check = new Button { Content = "检查更新", Padding = new Thickness(12, 4, 12, 4) };
        check.Click += async (_, _) => await DesktopRelease.Check("Lumen");
        AddSection("关于", new[] { BuildRow("Lumen", "版本 " + DesktopRelease.VersionText, check) });
        Loaded += async (_, _) => await DesktopRelease.Check("Lumen", automatic: true);
        RebuildExcludedChips();
    }

    private void AddSection(string title, UIElement[] rows)
    {
        var header = new TextBlock
        {
            Text = title,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 13.0,
            FontWeight = FontWeights.SemiBold,
            Margin = new Thickness(3, _sectionHeaders.Count == 0 ? 0 : 20, 0, 8)
        };
        _sectionHeaders.Add(header);
        _centerColumn.Children.Add(header);

        var stack = new StackPanel { Orientation = Orientation.Vertical };
        for (var i = 0; i < rows.Length; i++)
        {
            stack.Children.Add(rows[i]);
            if (i < rows.Length - 1)
            {
                var div = new Border { Height = 1 };
                _rowDividers.Add(div);
                stack.Children.Add(div);
            }
        }

        var group = new Border
        {
            CornerRadius = new CornerRadius(V15WinLibTokens.Settings.GroupCornerRadius),
            BorderThickness = new Thickness(1),
            Padding = new Thickness(16, 0, 16, 0),
            Child = stack
        };
        _groupBorders.Add(group);
        _centerColumn.Children.Add(group);
    }

    private UIElement BuildRow(string title, string subtitle, UIElement? rightControl, UIElement? extraBody = null)
    {
        var wrap = new StackPanel
        {
            Orientation = Orientation.Vertical,
            Margin = new Thickness(0, 12, 0, 12)
        };

        var top = new Grid { MinHeight = V15WinLibTokens.Settings.RowMinHeight - 24 };
        top.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        top.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        var labels = new StackPanel
        {
            Orientation = Orientation.Vertical,
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(0, 0, 16, 0)
        };
        var tbTitle = new TextBlock
        {
            Text = title,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 13.0,
            FontWeight = FontWeights.SemiBold
        };
        var tbSub = new TextBlock
        {
            Text = subtitle,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 11.0,
            TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(0, 3, 0, 0)
        };
        _rowTitles.Add(tbTitle);
        _rowSubtitles.Add(tbSub);
        labels.Children.Add(tbTitle);
        labels.Children.Add(tbSub);

        Grid.SetColumn(labels, 0);
        top.Children.Add(labels);

        if (rightControl is FrameworkElement fe)
        {
            fe.VerticalAlignment = VerticalAlignment.Center;
            Grid.SetColumn(fe, 1);
            top.Children.Add(fe);
        }

        wrap.Children.Add(top);
        if (extraBody is not null)
        {
            wrap.Children.Add(extraBody);
        }
        return wrap;
    }

    private static void StyleCombo(ComboBox combo, double width)
    {
        combo.Width = width;
        combo.Height = 30;
        combo.FontFamily = V15WinTokens.Typography.UiFont;
        combo.FontSize = 12.0;
        combo.VerticalContentAlignment = VerticalAlignment.Center;
    }

    private static void StyleActionPill(Border btn, string label, bool isDanger, Action onClick)
    {
        btn.CornerRadius = new CornerRadius(7);
        btn.BorderThickness = new Thickness(1);
        btn.Padding = new Thickness(11, 5, 11, 5);
        btn.Cursor = Cursors.Hand;
        btn.Tag = isDanger;
        btn.Child = new TextBlock
        {
            Text = label,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 12.0,
            FontWeight = FontWeights.Medium
        };
        btn.MouseLeftButtonUp += (_, e) => { onClick(); e.Handled = true; };
    }

    public void SyncFromStore(bool animated)
    {
        var store = LumenClipboardStore.Shared;
        var prefs = store.Preferences;
        var settings = store.Settings;

        _suppressEvents = true;
        try
        {
            _themeCombo.SelectedIndex = prefs.Theme == LumenThemeMode.Dark ? 1 : 0;
            _motionSwitch.SetChecked(prefs.Motion, animated);
            _glowSwitch.SetChecked(prefs.Glow, animated);
            _particlesSwitch.SetChecked(prefs.Particles, animated);

            _showSourceSwitch.SetChecked(V15WinLibraryPrefs.ShowSource, animated);
            _captureSwitch.SetChecked(settings.CaptureEnabled, animated);

            var hkIdx = Array.FindIndex(
                V15WinLibraryPrefs.SupportedOrbitHotkeys,
                h => string.Equals(h, V15WinLibraryPrefs.OrbitHotkey, StringComparison.OrdinalIgnoreCase));
            _hotkeyCombo.SelectedIndex = hkIdx >= 0 ? hkIdx : 0;

            var retIdx = Array.IndexOf(_retentionOptions, settings.RetentionDays);
            _retentionCombo.SelectedIndex = retIdx >= 0 ? retIdx : 1;

            var maxIdx = Array.IndexOf(_maxItemsOptions, settings.MaxItems);
            _maxItemsCombo.SelectedIndex = maxIdx >= 0 ? maxIdx : 1;

            _syncSwitch.SetChecked(settings.SyncEnabled, animated);
        }
        finally
        {
            _suppressEvents = false;
        }
        RebuildExcludedChips();
    }

    public void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        var p = V15WinLibTokens.Palette(isDark);

        Background = V15WinColor.Brush(p.Bg);
        foreach (var h in _sectionHeaders) h.Foreground = V15WinColor.Brush(p.Ink);
        foreach (var g in _groupBorders)
        {
            g.Background = V15WinColor.Brush(p.Bg);
            g.BorderBrush = V15WinColor.Brush(p.Line);
        }
        foreach (var d in _rowDividers) d.Background = V15WinColor.Brush(p.Line);
        foreach (var t in _rowTitles) t.Foreground = V15WinColor.Brush(p.Ink);
        foreach (var s in _rowSubtitles) s.Foreground = V15WinColor.Brush(p.Muted);

        _motionSwitch.ApplyTheme(isDark);
        _glowSwitch.ApplyTheme(isDark);
        _particlesSwitch.ApplyTheme(isDark);
        _showSourceSwitch.ApplyTheme(isDark);
        _captureSwitch.ApplyTheme(isDark);
        _syncSwitch.ApplyTheme(isDark);

        _excludeInput.Background = V15WinColor.Brush(p.Panel);
        _excludeInput.Foreground = V15WinColor.Brush(p.Ink);
        _excludeInput.CaretBrush = V15WinColor.Brush(p.Accent);
        _excludeInput.BorderBrush = V15WinColor.Brush(p.Line);
        _shortcutSummary.Foreground = V15WinColor.Brush(p.Muted);

        ApplyPillTheme(_excludeAddBtn, p);
        ApplyPillTheme(_syncNowBtn, p);
        ApplyPillTheme(_clearHistoryBtn, p);
        RebuildExcludedChips();
    }

    private static void ApplyPillTheme(Border btn, V15WinLibPalette p)
    {
        var isDanger = btn.Tag is true;
        btn.Background = V15WinColor.Brush(p.Panel);
        btn.BorderBrush = V15WinColor.Brush(isDanger ? V15WinColor.WithAlpha(p.Danger, 0.45) : p.Line);
        if (btn.Child is TextBlock tb)
        {
            tb.Foreground = V15WinColor.Brush(isDanger ? p.Danger : p.Ink);
        }
    }

    private void AddExcludedApp()
    {
        var text = (_excludeInput.Text ?? string.Empty).Trim();
        if (string.IsNullOrEmpty(text)) return;
        var next = V15WinLibraryPrefs.ExcludedApps.ToList();
        next.Add(text);
        V15WinLibraryPrefs.SetExcludedApps(next);
        _excludeInput.Text = string.Empty;
        RebuildExcludedChips();
    }

    private void RemoveExcludedApp(string appName)
    {
        var next = V15WinLibraryPrefs.ExcludedApps
            .Where(a => !string.Equals(a, appName, StringComparison.OrdinalIgnoreCase))
            .ToList();
        V15WinLibraryPrefs.SetExcludedApps(next);
        RebuildExcludedChips();
    }

    private void RebuildExcludedChips()
    {
        _excludedChips.Children.Clear();
        var p = V15WinLibTokens.Palette(_isDark);
        foreach (var app in V15WinLibraryPrefs.ExcludedApps)
        {
            var chip = new Border
            {
                CornerRadius = new CornerRadius(6),
                Background = V15WinColor.Brush(p.Panel),
                BorderBrush = V15WinColor.Brush(p.Line),
                BorderThickness = new Thickness(1),
                Padding = new Thickness(8, 3, 6, 3),
                Margin = new Thickness(0, 0, 6, 6)
            };
            var row = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
            row.Children.Add(new TextBlock
            {
                Text = app,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 11.5,
                Foreground = V15WinColor.Brush(p.Ink),
                VerticalAlignment = VerticalAlignment.Center
            });
            var closeX = new TextBlock
            {
                Text = "×",
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 12,
                Foreground = V15WinColor.Brush(p.Muted),
                Margin = new Thickness(6, 0, 0, 0),
                Cursor = Cursors.Hand,
                VerticalAlignment = VerticalAlignment.Center,
                ToolTip = $"移除 {app}"
            };
            var captured = app;
            closeX.MouseLeftButtonUp += (_, e) => { RemoveExcludedApp(captured); e.Handled = true; };
            row.Children.Add(closeX);
            chip.Child = row;
            _excludedChips.Children.Add(chip);
        }
    }

    private async System.Threading.Tasks.Task PatchBoolSettingAsync(string key, bool value, string errPrefix)
    {
        var (ok, _, err) = await LumenClipboardStore.Shared.PatchSettingsAsync(new Dictionary<string, object?> { [key] = value });
        if (!ok)
        {
            ToastRequested?.Invoke($"{errPrefix}：{err}");
            SyncFromStore(animated: true);
        }
    }

    private async System.Threading.Tasks.Task PatchIntSettingAsync(string key, int value, string errPrefix)
    {
        var (ok, _, err) = await LumenClipboardStore.Shared.PatchSettingsAsync(new Dictionary<string, object?> { [key] = value });
        if (!ok)
        {
            ToastRequested?.Invoke($"{errPrefix}：{err}");
            SyncFromStore(animated: true);
        }
    }

    private async System.Threading.Tasks.Task TriggerSyncNowAsync()
    {
        var (ok, err) = await LumenClipboardStore.Shared.TriggerSyncAsync();
        ToastRequested?.Invoke(ok ? "已触发跨设备同步" : $"同步失败：{err}");
    }

    private void ConfirmClearHistory()
    {
        var count = LumenClipboardStore.Shared.Items.Count;
        if (count == 0)
        {
            ToastRequested?.Invoke("历史记录已为空");
            return;
        }
        var res = MessageBox.Show(
            $"确定清空全部 {count} 条剪贴板历史记录吗？\n\n此操作仅移除历史列表，绝不会删除磁盘上的原始文件。",
            "清空历史记录",
            MessageBoxButton.YesNo,
            MessageBoxImage.Warning);
        if (res == MessageBoxResult.Yes)
        {
            ClearAllHistoryRequested?.Invoke();
        }
    }
}
