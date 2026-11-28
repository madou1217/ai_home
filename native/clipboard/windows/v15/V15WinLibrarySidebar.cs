using System;
using System.Collections.Generic;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Media;

namespace AihLumenClipboard.V15;

// MARK: - Single V15 Sidebar Navigation Button (.nav button: 39 DIP, radius 9, font 12, NO left bar)

internal sealed class V15WinSidebarNavButton : Border
{
    public V15WinLibraryNavSection Section { get; }
    private readonly V15WinActionGlyph? _actionGlyph;
    private readonly V15WinLogicalCategory? _categoryGlyph;
    private readonly string _titleText;

    private readonly Border _topInsetHighlight = new();
    private readonly Image _iconView = new();
    private readonly TextBlock _titleLabel = new();
    private readonly TextBlock _countLabel = new();

    private bool _isSelected;
    private bool _isHovered;
    private bool _isDark;
    private bool _isCollapsedOut;

    public event Action<V15WinLibraryNavSection>? Selected;

    public V15WinSidebarNavButton(
        V15WinLibraryNavSection section,
        string title,
        V15WinActionGlyph? actionGlyph = null,
        V15WinLogicalCategory? categoryGlyph = null)
    {
        Section = section;
        _titleText = title;
        _actionGlyph = actionGlyph;
        _categoryGlyph = categoryGlyph;

        Height = V15WinLibTokens.Sidebar.ButtonHeight;
        CornerRadius = new CornerRadius(V15WinLibTokens.Sidebar.ButtonCornerRadius);
        Background = Brushes.Transparent;
        BorderThickness = new Thickness(0);
        Cursor = Cursors.Hand;
        Focusable = true;
        FocusVisualStyle = null;
        ClipToBounds = true;
        AutomationProperties.SetName(this, title);

        var host = new Grid();

        // Subtle 1px top inset highlight for Light selected state (`box-shadow: inset 0 1px 0 #fff9`)
        _topInsetHighlight.Height = 1.0;
        _topInsetHighlight.VerticalAlignment = VerticalAlignment.Top;
        _topInsetHighlight.IsHitTestVisible = false;
        _topInsetHighlight.Visibility = Visibility.Collapsed;
        host.Children.Add(_topInsetHighlight);

        var row = new Grid
        {
            Margin = new Thickness(V15WinLibTokens.Sidebar.ButtonPaddingH, 0, V15WinLibTokens.Sidebar.ButtonPaddingH, 0)
        };
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.Sidebar.ButtonIconSize) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.Sidebar.ButtonGap) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        _iconView.Width = V15WinLibTokens.Sidebar.ButtonIconSize;
        _iconView.Height = V15WinLibTokens.Sidebar.ButtonIconSize;
        _iconView.VerticalAlignment = VerticalAlignment.Center;
        _iconView.IsHitTestVisible = false;
        Grid.SetColumn(_iconView, 0);
        row.Children.Add(_iconView);

        _titleLabel.Text = title;
        _titleLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _titleLabel.FontSize = V15WinLibTokens.Sidebar.ButtonFontSize;
        _titleLabel.VerticalAlignment = VerticalAlignment.Center;
        _titleLabel.TextTrimming = TextTrimming.CharacterEllipsis;
        _titleLabel.IsHitTestVisible = false;
        Grid.SetColumn(_titleLabel, 2);
        row.Children.Add(_titleLabel);

        _countLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _countLabel.FontSize = V15WinLibTokens.Sidebar.CountFontSize;
        _countLabel.VerticalAlignment = VerticalAlignment.Center;
        _countLabel.Margin = new Thickness(6, 0, 0, 0);
        _countLabel.IsHitTestVisible = false;
        Typography.SetNumeralAlignment(_countLabel, FontNumeralAlignment.Tabular);
        Grid.SetColumn(_countLabel, 3);
        row.Children.Add(_countLabel);

        host.Children.Add(row);
        Child = host;

        MouseEnter += (_, _) =>
        {
            if (_isCollapsedOut) return;
            _isHovered = true;
            UpdateVisual();
        };
        MouseLeave += (_, _) =>
        {
            _isHovered = false;
            UpdateVisual();
        };
        MouseLeftButtonUp += (_, e) =>
        {
            if (_isCollapsedOut) return;
            Selected?.Invoke(Section);
            e.Handled = true;
        };
        KeyDown += (_, e) =>
        {
            if (!_isCollapsedOut && (e.Key == Key.Enter || e.Key == Key.Space))
            {
                Selected?.Invoke(Section);
                e.Handled = true;
            }
        };

        UpdateVisual();
    }

    public void SetSelected(bool selected)
    {
        if (_isSelected == selected) return;
        _isSelected = selected;
        UpdateVisual();
    }

    public void SetCount(int? count)
    {
        if (count.HasValue)
        {
            _countLabel.Text = count.Value.ToString();
            _countLabel.Visibility = Visibility.Visible;
            AutomationProperties.SetName(this, $"{_titleText}，{count.Value} 条");
        }
        else
        {
            _countLabel.Text = string.Empty;
            _countLabel.Visibility = Visibility.Collapsed;
            AutomationProperties.SetName(this, _titleText);
        }
    }

    public void SetCollapsedOut(bool collapsed)
    {
        _isCollapsedOut = collapsed;
        Focusable = !collapsed;
        IsHitTestVisible = !collapsed;
        if (collapsed) _isHovered = false;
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

        if (_isSelected)
        {
            bg = V15WinColor.Brush(p.NavSelectedBg);
            fg = p.NavSelectedText;
        }
        else if (_isHovered)
        {
            bg = V15WinColor.Brush(p.NavHoverBg);
            fg = p.Ink;
        }
        else
        {
            bg = Brushes.Transparent;
            fg = p.NavText;
        }

        Background = bg;
        _titleLabel.Foreground = V15WinColor.Brush(fg);
        _titleLabel.FontWeight = _isSelected ? FontWeights.SemiBold : FontWeights.Normal;
        _countLabel.Foreground = V15WinColor.Brush(_isSelected ? V15WinColor.WithAlpha(fg, 0.85) : p.NavCountText);

        if (_isSelected && p.NavSelectedTopHighlight.HasValue)
        {
            _topInsetHighlight.Background = V15WinColor.Brush(p.NavSelectedTopHighlight.Value);
            _topInsetHighlight.Visibility = Visibility.Visible;
        }
        else
        {
            _topInsetHighlight.Visibility = Visibility.Collapsed;
        }

        if (_actionGlyph.HasValue)
        {
            _iconView.Source = V15WinGlyphs.ActionImage(_actionGlyph.Value, _isSelected ? fg : p.NavText, 1.65);
        }
        else if (_categoryGlyph.HasValue)
        {
            var identity = V15WinContentIdentityRegistry.Shared.ResolveForCategory(_categoryGlyph.Value);
            _iconView.Source = V15WinGlyphs.IdentityImage(identity, _isDark, overrideColor: _isSelected ? fg : null);
        }
    }
}

// MARK: - V15 Library Sidebar (.sidebar, 192 DIP, Brand + 资料库 + 内容类型 + bottom 高级设置 ONLY)

/// <summary>
/// Strict V15 Library sidebar:
/// - 192 DIP fixed-width inner host clipped cleanly during 380ms continuous collapse.
/// - Padding 23 15 15 17, 29px gradient brand mark + "Lumen" (tagline hidden).
/// - 39 DIP / 9 radius / 12px nav buttons (strictly zero left colored bars).
/// - Bottom pinned: ONLY "高级设置" (strictly zero "本地资料库" block and zero footer).
/// </summary>
public sealed class V15WinLibrarySidebarView : Border
{
    private readonly Grid _shellGrid = new();
    private readonly Grid _innerHost = new();
    private readonly Border _rightDivider = new();
    private readonly Border _bottomWrap = new();
    private readonly TranslateTransform _collapseShift = new();
    private readonly V15WinLibraryBrandView _brandView = new();
    private readonly TextBlock _libraryGroupLabel = new();
    private readonly TextBlock _typesGroupLabel = new();
    private readonly Dictionary<V15WinLibraryNavSection, V15WinSidebarNavButton> _navButtons = new();
    private readonly V15WinSidebarNavButton _settingsButton;

    private V15WinLibraryNavSection _activeSection = V15WinLibraryNavSection.All;
    private bool _isDark;

    public event Action<V15WinLibraryNavSection>? SectionSelected;

    public V15WinLibrarySidebarView()
    {
        ClipToBounds = true;
        SnapsToDevicePixels = true;
        BorderThickness = new Thickness(0);

        // Inner container stays locked at 191 DIP (leaving 1 DIP for the crisp var(--a-line) right divider)
        // so labels never wrap or crush during 380ms continuous collapse.
        _innerHost.Width = V15WinLibTokens.Layout.SidebarWidth - 1.0;
        _innerHost.HorizontalAlignment = HorizontalAlignment.Left;
        _innerHost.RenderTransform = _collapseShift;
        _innerHost.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _innerHost.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        var scroll = new ScrollViewer
        {
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            Background = Brushes.Transparent,
            BorderThickness = new Thickness(0),
            Padding = new Thickness(
                V15WinLibTokens.Sidebar.PaddingLeft,
                V15WinLibTokens.Sidebar.PaddingTop,
                V15WinLibTokens.Sidebar.PaddingRight,
                4)
        };

        var navStack = new StackPanel { Orientation = Orientation.Vertical };
        navStack.Children.Add(_brandView);

        // Group 1: 资料库
        StyleGroupLabel(_libraryGroupLabel, "资料库");
        navStack.Children.Add(_libraryGroupLabel);

        var libraryGroup = new StackPanel
        {
            Orientation = Orientation.Vertical,
            Margin = new Thickness(0, 0, 0, V15WinLibTokens.Sidebar.NavGroupBottomSpacing)
        };
        AddNavButton(libraryGroup, V15WinLibraryNavSection.All, "所有记录", actionGlyph: V15WinActionGlyph.Grid);
        AddNavButton(libraryGroup, V15WinLibraryNavSection.Pinned, "已固定", actionGlyph: V15WinActionGlyph.Pin);
        AddNavButton(libraryGroup, V15WinLibraryNavSection.Recent, "最近记录", actionGlyph: V15WinActionGlyph.Clock);
        navStack.Children.Add(libraryGroup);

        // Group 2: 内容类型 (all 9 concrete categories: 文本/代码/链接/图片/颜色/文档/音频/视频/其他文件)
        StyleGroupLabel(_typesGroupLabel, "内容类型");
        navStack.Children.Add(_typesGroupLabel);

        var typesGroup = new StackPanel { Orientation = Orientation.Vertical };
        foreach (var cat in V15WinLogicalCategoryExtensions.FilterableCategories)
        {
            AddNavButton(typesGroup, V15WinLibraryNavSection.ForCategory(cat), cat.GetLabel(), categoryGlyph: cat);
        }
        navStack.Children.Add(typesGroup);

        scroll.Content = navStack;
        Grid.SetRow(scroll, 0);
        _innerHost.Children.Add(scroll);

        // Bottom pinned: ONLY 高级设置 (strictly zero "本地资料库" block / footer)
        _bottomWrap.BorderThickness = new Thickness(0, 1, 0, 0);
        _bottomWrap.Padding = new Thickness(
            V15WinLibTokens.Sidebar.PaddingLeft,
            6,
            V15WinLibTokens.Sidebar.PaddingRight,
            V15WinLibTokens.Sidebar.PaddingBottom);
        _settingsButton = new V15WinSidebarNavButton(
            V15WinLibraryNavSection.Settings,
            "高级设置",
            actionGlyph: V15WinActionGlyph.Settings);
        _settingsButton.SetCount(null);
        _settingsButton.Selected += sec => SectionSelected?.Invoke(sec);
        _navButtons[V15WinLibraryNavSection.Settings] = _settingsButton;
        _bottomWrap.Child = _settingsButton;
        Grid.SetRow(_bottomWrap, 1);
        _innerHost.Children.Add(_bottomWrap);

        _rightDivider.Width = 1.0;
        _rightDivider.HorizontalAlignment = HorizontalAlignment.Right;
        _rightDivider.VerticalAlignment = VerticalAlignment.Stretch;
        _rightDivider.SnapsToDevicePixels = true;
        _rightDivider.IsHitTestVisible = false;

        _shellGrid.Children.Add(_innerHost);
        _shellGrid.Children.Add(_rightDivider);
        Child = _shellGrid;

        SetActiveSection(V15WinLibraryNavSection.All);
        ApplyTheme(V15WinMotion.IsDarkTheme);
    }

    private static void StyleGroupLabel(TextBlock label, string text)
    {
        label.Text = text;
        label.FontFamily = V15WinTokens.Typography.UiFont;
        label.FontSize = V15WinLibTokens.Sidebar.GroupLabelFontSize;
        label.FontWeight = FontWeights.SemiBold;
        label.Margin = new Thickness(
            V15WinLibTokens.Sidebar.GroupLabelPaddingH,
            0,
            V15WinLibTokens.Sidebar.GroupLabelPaddingH,
            V15WinLibTokens.Sidebar.GroupLabelPaddingBottom);
    }

    private void AddNavButton(
        Panel container,
        V15WinLibraryNavSection section,
        string title,
        V15WinActionGlyph? actionGlyph = null,
        V15WinLogicalCategory? categoryGlyph = null)
    {
        var btn = new V15WinSidebarNavButton(section, title, actionGlyph, categoryGlyph);
        if (container.Children.Count > 0)
        {
            btn.Margin = new Thickness(0, V15WinLibTokens.Sidebar.NavGap, 0, 0);
        }
        btn.Selected += sec => SectionSelected?.Invoke(sec);
        _navButtons[section] = btn;
        container.Children.Add(btn);
    }

    public void SetActiveSection(V15WinLibraryNavSection section)
    {
        _activeSection = section;
        foreach (var (sec, btn) in _navButtons)
        {
            btn.SetSelected(sec == section);
        }
    }

    public void UpdateCounts(int allCount, int pinnedCount, int recentCount, Dictionary<V15WinLogicalCategory, int> byCategory)
    {
        if (_navButtons.TryGetValue(V15WinLibraryNavSection.All, out var allBtn)) allBtn.SetCount(allCount);
        if (_navButtons.TryGetValue(V15WinLibraryNavSection.Pinned, out var pinBtn)) pinBtn.SetCount(pinnedCount);
        if (_navButtons.TryGetValue(V15WinLibraryNavSection.Recent, out var recBtn)) recBtn.SetCount(recentCount);
        foreach (var cat in V15WinLogicalCategoryExtensions.FilterableCategories)
        {
            if (_navButtons.TryGetValue(V15WinLibraryNavSection.ForCategory(cat), out var btn))
            {
                btn.SetCount(byCategory.TryGetValue(cat, out var c) ? c : 0);
            }
        }
    }

    public void SetCollapsePresentation(double progress)
    {
        var clamped = Math.Clamp(progress, 0.0, 1.0);
        _innerHost.Opacity = clamped;
        _rightDivider.Opacity = clamped;
        _collapseShift.X = -(1.0 - clamped) * V15WinLibTokens.Layout.PaneCollapseShiftX;
        var collapsed = clamped < 0.02;
        IsHitTestVisible = !collapsed;
        foreach (var btn in _navButtons.Values)
        {
            btn.SetCollapsedOut(collapsed);
        }
    }

    public void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        var p = V15WinLibTokens.Palette(isDark);

        Background = V15WinColor.CreateLinearGradient(
            p.SidebarGradDegrees,
            (0.0, p.SidebarGradStart),
            (p.SidebarGradEndLocation, p.SidebarGradEnd),
            (1.0, p.SidebarGradEnd));
        _rightDivider.Background = V15WinColor.Brush(p.Line);
        _bottomWrap.BorderBrush = V15WinColor.Brush(V15WinColor.WithAlpha(p.Line, isDark ? 0.7 : 0.85));

        _brandView.ApplyTheme(isDark);
        _libraryGroupLabel.Foreground = V15WinColor.Brush(p.NavGroupLabel);
        _typesGroupLabel.Foreground = V15WinColor.Brush(p.NavGroupLabel);
        foreach (var btn in _navButtons.Values)
        {
            btn.ApplyTheme(isDark);
        }
    }
}
