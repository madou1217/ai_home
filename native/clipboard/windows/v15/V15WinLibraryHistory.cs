using System;
using System.Collections.Generic;
using System.Collections.ObjectModel;
using System.IO;
using System.Linq;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;

namespace AihLumenClipboard.V15;

// MARK: - Lightweight Virtualized Row & Gallery ViewModels (Zero Reflection Binding Overhead)

internal sealed class V15WinHistoryRowVm
{
    public bool IsGroupHeader { get; }
    public string? GroupLabel { get; }
    public bool IsFirstGroup { get; }
    public LumenClipboardItem? Item { get; private set; }

    public bool IsSelected { get; private set; }
    public bool IsDark { get; private set; }
    public bool ShowSource { get; private set; }
    public bool NarrowViewport { get; private set; }
    public double CardWidth { get; private set; }

    public Action<string, ModifierKeys, int>? OnClicked { get; }
    public Action<string, FrameworkElement>? OnContextMenu { get; }

    public event Action? VisualStateChanged;

    private V15WinHistoryRowVm(string groupLabel, bool isFirstGroup, bool isDark)
    {
        IsGroupHeader = true;
        GroupLabel = groupLabel;
        IsFirstGroup = isFirstGroup;
        IsDark = isDark;
    }

    private V15WinHistoryRowVm(
        LumenClipboardItem item,
        bool isSelected,
        bool isDark,
        bool showSource,
        bool narrowViewport,
        double cardWidth,
        Action<string, ModifierKeys, int>? onClicked,
        Action<string, FrameworkElement>? onContextMenu)
    {
        IsGroupHeader = false;
        Item = item;
        IsSelected = isSelected;
        IsDark = isDark;
        ShowSource = showSource;
        NarrowViewport = narrowViewport;
        CardWidth = cardWidth;
        OnClicked = onClicked;
        OnContextMenu = onContextMenu;
    }

    public static V15WinHistoryRowVm CreateHeader(string label, bool isFirst, bool isDark)
        => new(label, isFirst, isDark);

    public static V15WinHistoryRowVm CreateItem(
        LumenClipboardItem item,
        bool isSelected,
        bool isDark,
        bool showSource,
        bool narrowViewport,
        double cardWidth,
        Action<string, ModifierKeys, int>? onClicked,
        Action<string, FrameworkElement>? onContextMenu)
        => new(item, isSelected, isDark, showSource, narrowViewport, cardWidth, onClicked, onContextMenu);

    public void UpdateSelection(bool selected)
    {
        if (IsSelected == selected) return;
        IsSelected = selected;
        VisualStateChanged?.Invoke();
    }

    public void UpdateDisplayFlags(bool isDark, bool showSource, bool narrowViewport, double cardWidth)
    {
        if (IsDark == isDark
            && ShowSource == showSource
            && NarrowViewport == narrowViewport
            && Math.Abs(CardWidth - cardWidth) < 0.5)
        {
            return;
        }
        IsDark = isDark;
        ShowSource = showSource;
        NarrowViewport = narrowViewport;
        CardWidth = cardWidth;
        VisualStateChanged?.Invoke();
    }

    public void UpdateItem(LumenClipboardItem nextItem, bool isSelected, bool isDark, bool showSource, bool narrowViewport, double cardWidth)
    {
        Item = nextItem;
        IsSelected = isSelected;
        IsDark = isDark;
        ShowSource = showSource;
        NarrowViewport = narrowViewport;
        CardWidth = cardWidth;
        VisualStateChanged?.Invoke();
    }
}

internal sealed class V15WinGalleryRowVm
{
    public IReadOnlyList<V15WinHistoryRowVm> Cards { get; }

    public V15WinGalleryRowVm(IReadOnlyList<V15WinHistoryRowVm> cards)
    {
        Cards = cards;
    }
}

// MARK: - Recyclable List Row Control (52 DIP, radius 8, 105deg gradient selection, ZERO Effect, ZERO animations)

internal sealed class V15WinLibraryListRow : Border
{
    private static readonly Color[] SourcePalette =
    {
        V15WinColor.Hex("#546de1"),
        V15WinColor.Hex("#397eac"),
        V15WinColor.Hex("#378c72"),
        V15WinColor.Hex("#8a65b9"),
        V15WinColor.Hex("#b66b47"),
        V15WinColor.Hex("#488d9a")
    };

    public string ItemId { get; private set; } = string.Empty;

    private readonly Border _thumbBorder = new();
    private readonly Image _thumbImage = new();
    private readonly TextBlock _titleBlock = new();
    private readonly TextBlock _subtitleBlock = new();
    private readonly ColumnDefinition _sourceCol = new();
    private readonly Grid _sourcePanel = new();
    private readonly ColumnDefinition _sourceGapCol = new();
    private readonly Border _sourceBadge = new();
    private readonly Image _sourceIcon = new();
    private readonly TextBlock _sourceLetter = new();
    private readonly TextBlock _sourceName = new();
    private readonly TextBlock _timeBlock = new();
    private readonly Image _pinIcon = new();

    private bool _isSelected;
    private bool _isHovered;
    private bool _isDark;
    private bool _isPinned;
    private string _lastMetaKey = string.Empty;
    private string _lastThumbKey = string.Empty;

    public event Action<string, ModifierKeys, int>? RowClicked;
    public event Action<string, FrameworkElement>? RowContextMenuRequested;

    public V15WinLibraryListRow()
    {
        Height = V15WinLibTokens.History.RowHeight;
        CornerRadius = new CornerRadius(V15WinLibTokens.History.RowCornerRadius);
        BorderThickness = new Thickness(V15WinLibTokens.History.RowBorderWidth);
        Padding = new Thickness(
            V15WinLibTokens.History.RowPaddingH,
            V15WinLibTokens.History.RowPaddingV,
            V15WinLibTokens.History.RowPaddingH,
            V15WinLibTokens.History.RowPaddingV);
        Margin = new Thickness(0, 1, 0, 1);
        Background = Brushes.Transparent;
        BorderBrush = Brushes.Transparent;
        Cursor = Cursors.Hand;
        SnapsToDevicePixels = true;

        var grid = new Grid();
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.History.RowThumbSize) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.History.RowGap + 3) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });
        _sourceCol.Width = new GridLength(102);
        grid.ColumnDefinitions.Add(_sourceCol);
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(68) });

        // 1. Leading semantic thumbnail (28×28, radius 6) with reused Image element for zero-alloc recycling
        _thumbBorder.Width = V15WinLibTokens.History.RowThumbSize;
        _thumbBorder.Height = V15WinLibTokens.History.RowThumbSize;
        _thumbBorder.CornerRadius = new CornerRadius(V15WinLibTokens.History.RowThumbCornerRadius);
        _thumbBorder.BorderThickness = new Thickness(1);
        _thumbBorder.ClipToBounds = true;
        _thumbBorder.VerticalAlignment = VerticalAlignment.Center;
        _thumbImage.HorizontalAlignment = HorizontalAlignment.Center;
        _thumbImage.VerticalAlignment = VerticalAlignment.Center;
        _thumbBorder.Child = _thumbImage;
        Grid.SetColumn(_thumbBorder, 0);
        grid.Children.Add(_thumbBorder);

        // 2. Title (13px SemiBold) + Non-repeating Metadata Subtitle (11px muted)
        var textGrid = new Grid
        {
            VerticalAlignment = VerticalAlignment.Center,
            ClipToBounds = true
        };
        textGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        textGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        _titleBlock.FontFamily = V15WinTokens.Typography.UiFont;
        _titleBlock.FontSize = V15WinLibTokens.History.RowTitleFontSize;
        _titleBlock.FontWeight = FontWeights.SemiBold;
        _titleBlock.TextTrimming = TextTrimming.CharacterEllipsis;
        _titleBlock.TextWrapping = TextWrapping.NoWrap;
        Grid.SetRow(_titleBlock, 0);
        textGrid.Children.Add(_titleBlock);

        _subtitleBlock.FontFamily = V15WinTokens.Typography.UiFont;
        _subtitleBlock.FontSize = V15WinLibTokens.History.RowSubtitleFontSize;
        _subtitleBlock.Margin = new Thickness(0, 2, 0, 0);
        _subtitleBlock.TextTrimming = TextTrimming.CharacterEllipsis;
        _subtitleBlock.TextWrapping = TextWrapping.NoWrap;
        Typography.SetNumeralAlignment(_subtitleBlock, FontNumeralAlignment.Tabular);
        Grid.SetRow(_subtitleBlock, 1);
        textGrid.Children.Add(_subtitleBlock);

        Grid.SetColumn(textGrid, 2);
        grid.Children.Add(textGrid);

        // 3. Dedicated Source application column (icon + name cleanly left of time, never squeezed by title)
        _sourcePanel.VerticalAlignment = VerticalAlignment.Center;
        _sourcePanel.Margin = new Thickness(10, 0, 8, 0);
        _sourcePanel.ClipToBounds = true;
        _sourcePanel.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(V15WinLibTokens.History.RowSourceIconSize) });
        _sourceGapCol.Width = new GridLength(5);
        _sourcePanel.ColumnDefinitions.Add(_sourceGapCol);
        _sourcePanel.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });

        _sourceBadge.Width = V15WinLibTokens.History.RowSourceIconSize;
        _sourceBadge.Height = V15WinLibTokens.History.RowSourceIconSize;
        _sourceBadge.CornerRadius = new CornerRadius(4);
        _sourceBadge.VerticalAlignment = VerticalAlignment.Center;
        _sourceBadge.ClipToBounds = true;
        var badgeGrid = new Grid();
        _sourceIcon.Width = V15WinLibTokens.History.RowSourceIconSize;
        _sourceIcon.Height = V15WinLibTokens.History.RowSourceIconSize;
        _sourceIcon.Stretch = Stretch.Uniform;
        badgeGrid.Children.Add(_sourceIcon);
        _sourceLetter.FontFamily = V15WinTokens.Typography.UiFont;
        _sourceLetter.FontSize = 9.0;
        _sourceLetter.FontWeight = FontWeights.Bold;
        _sourceLetter.Foreground = Brushes.White;
        _sourceLetter.HorizontalAlignment = HorizontalAlignment.Center;
        _sourceLetter.VerticalAlignment = VerticalAlignment.Center;
        badgeGrid.Children.Add(_sourceLetter);
        _sourceBadge.Child = badgeGrid;
        Grid.SetColumn(_sourceBadge, 0);
        _sourcePanel.Children.Add(_sourceBadge);

        _sourceName.FontFamily = V15WinTokens.Typography.UiFont;
        _sourceName.FontSize = V15WinLibTokens.History.RowSourceFontSize;
        _sourceName.VerticalAlignment = VerticalAlignment.Center;
        _sourceName.TextTrimming = TextTrimming.CharacterEllipsis;
        _sourceName.TextWrapping = TextWrapping.NoWrap;
        Grid.SetColumn(_sourceName, 2);
        _sourcePanel.Children.Add(_sourceName);

        Grid.SetColumn(_sourcePanel, 3);
        grid.Children.Add(_sourcePanel);

        // 4. Trailing time (11px tabular-nums, right-aligned) + Pin glyph
        var endStack = new StackPanel
        {
            Orientation = Orientation.Vertical,
            HorizontalAlignment = HorizontalAlignment.Right,
            VerticalAlignment = VerticalAlignment.Center
        };
        _timeBlock.FontFamily = V15WinTokens.Typography.UiFont;
        _timeBlock.FontSize = V15WinLibTokens.History.RowTimeFontSize;
        _timeBlock.HorizontalAlignment = HorizontalAlignment.Right;
        _timeBlock.TextAlignment = TextAlignment.Right;
        _timeBlock.TextWrapping = TextWrapping.NoWrap;
        Typography.SetNumeralAlignment(_timeBlock, FontNumeralAlignment.Tabular);
        endStack.Children.Add(_timeBlock);

        _pinIcon.Width = 11.5;
        _pinIcon.Height = 11.5;
        _pinIcon.Margin = new Thickness(0, 3, 0, 0);
        _pinIcon.HorizontalAlignment = HorizontalAlignment.Right;
        _pinIcon.Visibility = Visibility.Collapsed;
        endStack.Children.Add(_pinIcon);

        Grid.SetColumn(endStack, 4);
        grid.Children.Add(endStack);

        Child = grid;

        MouseEnter += (_, _) =>
        {
            _isHovered = true;
            UpdateSurface();
        };
        MouseLeave += (_, _) =>
        {
            _isHovered = false;
            UpdateSurface();
        };
        MouseLeftButtonDown += (_, e) =>
        {
            if (!string.IsNullOrEmpty(ItemId)) RowClicked?.Invoke(ItemId, Keyboard.Modifiers, e.ClickCount);
            e.Handled = true;
        };
        MouseRightButtonDown += (_, e) =>
        {
            if (!string.IsNullOrEmpty(ItemId)) RowContextMenuRequested?.Invoke(ItemId, this);
            e.Handled = true;
        };
    }

    public void Bind(LumenClipboardItem item, bool isSelected, bool isDark, bool showSource, bool narrowViewport)
    {
        ItemId = item.Id;
        _isSelected = isSelected;
        _isDark = isDark;
        _isPinned = item.Pinned;
        _isHovered = IsMouseOver;

        var metaKey = $"{item.Id}|{item.LastSeenAtMs}|{(item.Pinned ? 1 : 0)}|{(isDark ? 1 : 0)}|{(showSource ? 1 : 0)}|{(narrowViewport ? 1 : 0)}|{item.RelativeTime}|{item.DisplayTitle}";
        if (string.Equals(_lastMetaKey, metaKey, StringComparison.Ordinal))
        {
            UpdateSurface();
            return;
        }
        _lastMetaKey = metaKey;

        var identity = item.GetV15Identity();
        var sourceName = V15WinSourceAttribution.GetDisplayName(item);
        var shellIcon = V15WinSourceAttribution.GetSystemIcon(item);
        var sourceBadgeColor = ResolveSourceBadgeColor(sourceName);

        _titleBlock.Text = item.DisplayTitle;
        _subtitleBlock.Text = BuildSubtitle(item, identity);
        _timeBlock.Text = item.RelativeTime;
        _pinIcon.Visibility = item.Pinned ? Visibility.Visible : Visibility.Collapsed;

        if (!showSource)
        {
            _sourceCol.Width = new GridLength(0);
            _sourcePanel.Visibility = Visibility.Collapsed;
        }
        else if (narrowViewport)
        {
            _sourceCol.Width = new GridLength(30);
            _sourceGapCol.Width = new GridLength(0);
            _sourcePanel.Visibility = Visibility.Visible;
            _sourceName.Visibility = Visibility.Collapsed;
        }
        else
        {
            _sourceCol.Width = new GridLength(102);
            _sourceGapCol.Width = new GridLength(5);
            _sourcePanel.Visibility = Visibility.Visible;
            _sourceName.Visibility = Visibility.Visible;
        }
        _sourceName.Text = sourceName;

        if (shellIcon is not null)
        {
            _sourceBadge.Background = Brushes.Transparent;
            _sourceIcon.Source = shellIcon;
            _sourceIcon.Visibility = Visibility.Visible;
            _sourceLetter.Visibility = Visibility.Collapsed;
        }
        else
        {
            _sourceBadge.Background = V15WinColor.Brush(sourceBadgeColor);
            _sourceIcon.Source = null;
            _sourceIcon.Visibility = Visibility.Collapsed;
            _sourceLetter.Text = sourceName.Length > 0 ? sourceName[..1].ToUpperInvariant() : "?";
            _sourceLetter.Visibility = Visibility.Visible;
        }

        var thumbKey = $"{item.Id}|{identity.GlyphId}|{identity.Language ?? string.Empty}|{(isDark ? 1 : 0)}|{(string.IsNullOrEmpty(item.ThumbnailDataUrl) ? 0 : 1)}";
        if (!string.Equals(_lastThumbKey, thumbKey, StringComparison.Ordinal))
        {
            _lastThumbKey = thumbKey;
            BindThumbnail(item, identity, isDark);
        }

        AutomationProperties.SetName(this, $"{identity.DisplayName}，{item.DisplayTitle}，{sourceName}，{item.RelativeTime}");
        UpdateSurface();
    }

    internal static Color ResolveSourceBadgeColor(string sourceName)
    {
        if (string.IsNullOrWhiteSpace(sourceName) || string.Equals(sourceName, V15WinSourceAttribution.UnknownLabel, StringComparison.Ordinal))
        {
            return V15WinColor.Hex("#7b889c");
        }
        var hash = 0;
        foreach (var ch in sourceName) hash = (hash * 31) + ch;
        return SourcePalette[Math.Abs(hash) % SourcePalette.Length];
    }

    private void BindThumbnail(LumenClipboardItem item, V15WinContentIdentity identity, bool isDark)
    {
        if (identity.Family == V15WinContentFamily.Color && V15WinColor.TryParseAnyColor(item.EffectiveText, out var swatch))
        {
            _thumbBorder.Background = V15WinColor.Brush(swatch);
            _thumbBorder.BorderBrush = V15WinColor.Brush(V15WinColor.Hex(isDark ? "#ffffff33" : "#1c2a4220"));
            _thumbImage.Source = null;
            _thumbImage.Visibility = Visibility.Collapsed;
            return;
        }

        if (identity.Family == V15WinContentFamily.Image || !string.IsNullOrEmpty(item.ThumbnailDataUrl))
        {
            var bmp = LumenPreviewCache.Shared.GetImage($"v15-thumb-{item.Id}")
                ?? item.DecodeThumbnailImage();
            if (bmp is not null)
            {
                LumenPreviewCache.Shared.StoreImage(bmp, $"v15-thumb-{item.Id}");
                _thumbBorder.Background = Brushes.Transparent;
                _thumbBorder.BorderBrush = V15WinColor.Brush(V15WinColor.Hex(isDark ? "#ffffff22" : "#8498b528"));
                _thumbImage.Width = V15WinLibTokens.History.RowThumbSize;
                _thumbImage.Height = V15WinLibTokens.History.RowThumbSize;
                _thumbImage.Stretch = Stretch.UniformToFill;
                _thumbImage.Source = bmp;
                _thumbImage.Visibility = Visibility.Visible;
                return;
            }
        }

        var wellColor = isDark
            ? V15WinColor.Hex("#ffffff0c")
            : V15WinColor.WithAlpha(identity.GetTintColor(isDark), 0.11);
        _thumbBorder.Background = V15WinColor.Brush(wellColor);
        _thumbBorder.BorderBrush = V15WinColor.Brush(V15WinColor.Hex(isDark ? "#ffffff16" : "#8498b525"));
        _thumbImage.Width = 19;
        _thumbImage.Height = 19;
        _thumbImage.Stretch = Stretch.Uniform;
        _thumbImage.Source = V15WinGlyphs.IdentityImage(identity, isDark);
        _thumbImage.Visibility = Visibility.Visible;
    }

    private static string BuildSubtitle(LumenClipboardItem item, V15WinContentIdentity identity)
    {
        // Strict V15 list subline: "类型 · 元数据/字符数/大小/域名" — NEVER repeats title or body text.
        if (identity.Family == V15WinContentFamily.Image)
        {
            var parts = new List<string> { identity.DisplayName };
            if (item.Width > 0 && item.Height > 0) parts.Add($"{item.Width}×{item.Height}");
            if (!string.IsNullOrEmpty(item.FormattedSize)) parts.Add(item.FormattedSize);
            return string.Join(" · ", parts);
        }

        if (identity.Family == V15WinContentFamily.Link)
        {
            var raw = (item.EffectiveText ?? string.Empty).Trim();
            if (Uri.TryCreate(raw, UriKind.Absolute, out var uri) && !string.IsNullOrEmpty(uri.Host))
            {
                return uri.Host;
            }
            return identity.DisplayName;
        }

        if (identity.Family == V15WinContentFamily.Color)
        {
            if (V15WinColor.TryParseAnyColor(item.EffectiveText, out var swatch))
            {
                return $"{identity.DisplayName} · RGB({swatch.R}, {swatch.G}, {swatch.B})";
            }
            return identity.DisplayName;
        }

        if (identity.Family == V15WinContentFamily.Code)
        {
            if (item.SafeFiles.Count > 0 && !string.IsNullOrEmpty(item.FormattedSize))
            {
                return $"{identity.DisplayName} · {item.FormattedSize}";
            }
            var normalized = (item.EffectiveText ?? string.Empty).Replace("\r\n", "\n");
            var lineCount = string.IsNullOrEmpty(normalized) ? 0 : normalized.Split('\n').Length;
            return lineCount > 0 ? $"{identity.DisplayName} · {lineCount} 行" : identity.DisplayName;
        }

        if (item.SafeFiles.Count > 0)
        {
            if (item.SafeFiles.Count > 1)
            {
                return $"{identity.DisplayName} · {item.SafeFiles.Count} 项";
            }
            return !string.IsNullOrEmpty(item.FormattedSize)
                ? $"{identity.DisplayName} · {item.FormattedSize}"
                : identity.DisplayName;
        }

        var charCount = (item.EffectiveText ?? string.Empty).Length;
        return $"{identity.DisplayName} · {charCount} 字符";
    }

    private void UpdateSurface()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _titleBlock.Foreground = V15WinColor.Brush(p.Ink);
        _subtitleBlock.Foreground = V15WinColor.Brush(p.Muted);
        _sourceName.Foreground = V15WinColor.Brush(p.Muted);
        _timeBlock.Foreground = V15WinColor.Brush(p.Muted);
        if (_isPinned)
        {
            _pinIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Pin, p.Accent, 1.75);
        }

        // Strict V15 gradient selection (`105deg #8295e529 → #8194e119`) + 1px full border — NO left colored bar!
        if (_isSelected)
        {
            Background = V15WinColor.CreateLinearGradient(
                V15WinLibTokens.History.RowSelectedGradientDegrees,
                p.RowSelectedGradStart,
                p.RowSelectedGradEnd);
            BorderBrush = V15WinColor.Brush(p.RowSelectedBorder);
        }
        else if (_isHovered)
        {
            Background = V15WinColor.Brush(p.RowHoverBg);
            BorderBrush = Brushes.Transparent;
        }
        else
        {
            Background = Brushes.Transparent;
            BorderBrush = Brushes.Transparent;
        }
    }
}

// MARK: - Recyclable Virtualized List Container Host

internal sealed class V15WinVirtualListRowHost : ContentControl
{
    private readonly V15WinLibraryListRow _row = new();
    private readonly TextBlock _groupHeader = new();
    private V15WinHistoryRowVm? _vm;

    public V15WinVirtualListRowHost()
    {
        Focusable = false;
        HorizontalContentAlignment = HorizontalAlignment.Stretch;
        VerticalContentAlignment = VerticalAlignment.Stretch;

        _groupHeader.FontFamily = V15WinTokens.Typography.UiFont;
        _groupHeader.FontSize = V15WinLibTokens.History.GroupHeaderFontSize;
        _groupHeader.FontWeight = FontWeights.SemiBold;

        _row.RowClicked += (id, mods, clicks) => _vm?.OnClicked?.Invoke(id, mods, clicks);
        _row.RowContextMenuRequested += (id, target) => _vm?.OnContextMenu?.Invoke(id, target);

        DataContextChanged += OnDataContextChanged;
        Loaded += (_, _) =>
        {
            if (_vm is null && DataContext is V15WinHistoryRowVm cur)
            {
                AttachVm(cur);
            }
        };
        Unloaded += (_, _) => DetachVm();
    }

    private void OnDataContextChanged(object sender, DependencyPropertyChangedEventArgs e)
    {
        DetachVm();
        if (e.NewValue is V15WinHistoryRowVm next)
        {
            AttachVm(next);
        }
        else
        {
            Content = null;
        }
    }

    private void AttachVm(V15WinHistoryRowVm next)
    {
        _vm = next;
        _vm.VisualStateChanged += ApplyFromVm;
        ApplyFromVm();
    }

    private void DetachVm()
    {
        if (_vm is not null)
        {
            _vm.VisualStateChanged -= ApplyFromVm;
            _vm = null;
        }
    }

    private void ApplyFromVm()
    {
        if (_vm is null) return;
        if (_vm.IsGroupHeader)
        {
            var p = V15WinLibTokens.Palette(_vm.IsDark);
            _groupHeader.Text = _vm.GroupLabel ?? string.Empty;
            _groupHeader.Foreground = V15WinColor.Brush(p.Muted);
            _groupHeader.Margin = new Thickness(9, _vm.IsFirstGroup ? 2 : 12, 9, 4);
            if (!ReferenceEquals(Content, _groupHeader)) Content = _groupHeader;
            return;
        }

        if (_vm.Item is { } item)
        {
            _row.Bind(item, _vm.IsSelected, _vm.IsDark, _vm.ShowSource, _vm.NarrowViewport);
            if (!ReferenceEquals(Content, _row)) Content = _row;
        }
    }
}

// MARK: - Recyclable Gallery Card (height 170, radius 10, ZERO Effect, ZERO per-card animations)

internal sealed class V15WinLibraryGalleryCard : Border
{
    public string ItemId { get; private set; } = string.Empty;

    private readonly Image _headerGlyph = new();
    private readonly TextBlock _headerKind = new();
    private readonly TextBlock _headerTime = new();
    private readonly Border _bodyWrap = new();
    private readonly StackPanel _sourceRow = new();
    private readonly Border _sourceBadge = new();
    private readonly Image _sourceIcon = new();
    private readonly TextBlock _sourceLetter = new();
    private readonly TextBlock _sourceName = new();
    private readonly Image _pinIcon = new();

    private V15WinHistoryRowVm? _vm;
    private bool _isSelected;
    private bool _isDark;
    private bool _isHovered;
    private string _lastBodyKey = string.Empty;

    public V15WinLibraryGalleryCard()
    {
        Height = V15WinLibTokens.History.GalleryCardHeight;
        CornerRadius = new CornerRadius(V15WinLibTokens.History.GalleryCornerRadius);
        BorderThickness = new Thickness(1.0);
        ClipToBounds = true;
        Cursor = Cursors.Hand;
        SnapsToDevicePixels = true;
        Margin = new Thickness(0, 0, V15WinLibTokens.History.GalleryGap, V15WinLibTokens.History.GalleryGap);

        var root = new Grid();
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(30) });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(28) });

        // Header
        var head = new Grid { Margin = new Thickness(10, 6, 10, 2) };
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(16) });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(6) });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        _headerGlyph.Width = 15;
        _headerGlyph.Height = 15;
        _headerGlyph.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(_headerGlyph, 0);
        head.Children.Add(_headerGlyph);

        _headerKind.FontFamily = V15WinTokens.Typography.UiFont;
        _headerKind.FontSize = 11.0;
        _headerKind.FontWeight = FontWeights.Medium;
        _headerKind.VerticalAlignment = VerticalAlignment.Center;
        _headerKind.TextTrimming = TextTrimming.CharacterEllipsis;
        Grid.SetColumn(_headerKind, 2);
        head.Children.Add(_headerKind);

        _headerTime.FontFamily = V15WinTokens.Typography.UiFont;
        _headerTime.FontSize = 10.0;
        _headerTime.VerticalAlignment = VerticalAlignment.Center;
        _headerTime.Margin = new Thickness(6, 0, 0, 0);
        Typography.SetNumeralAlignment(_headerTime, FontNumeralAlignment.Tabular);
        Grid.SetColumn(_headerTime, 3);
        head.Children.Add(_headerTime);

        Grid.SetRow(head, 0);
        root.Children.Add(head);

        // Body
        _bodyWrap.Margin = new Thickness(10, 4, 10, 4);
        _bodyWrap.ClipToBounds = true;
        Grid.SetRow(_bodyWrap, 1);
        root.Children.Add(_bodyWrap);

        // Footer
        var foot = new Grid { Margin = new Thickness(10, 2, 10, 6) };
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 0 });
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        _sourceRow.Orientation = Orientation.Horizontal;
        _sourceRow.VerticalAlignment = VerticalAlignment.Center;
        _sourceBadge.Width = 14;
        _sourceBadge.Height = 14;
        _sourceBadge.CornerRadius = new CornerRadius(3.5);
        _sourceBadge.ClipToBounds = true;
        var badgeGrid = new Grid();
        _sourceIcon.Stretch = Stretch.Uniform;
        badgeGrid.Children.Add(_sourceIcon);
        _sourceLetter.FontFamily = V15WinTokens.Typography.UiFont;
        _sourceLetter.FontSize = 8.5;
        _sourceLetter.FontWeight = FontWeights.Bold;
        _sourceLetter.Foreground = Brushes.White;
        _sourceLetter.HorizontalAlignment = HorizontalAlignment.Center;
        _sourceLetter.VerticalAlignment = VerticalAlignment.Center;
        badgeGrid.Children.Add(_sourceLetter);
        _sourceBadge.Child = badgeGrid;
        _sourceRow.Children.Add(_sourceBadge);

        _sourceName.FontFamily = V15WinTokens.Typography.UiFont;
        _sourceName.FontSize = 10.5;
        _sourceName.Margin = new Thickness(5, 0, 0, 0);
        _sourceName.VerticalAlignment = VerticalAlignment.Center;
        _sourceName.TextTrimming = TextTrimming.CharacterEllipsis;
        _sourceRow.Children.Add(_sourceName);

        Grid.SetColumn(_sourceRow, 0);
        foot.Children.Add(_sourceRow);

        _pinIcon.Width = 11;
        _pinIcon.Height = 11;
        _pinIcon.VerticalAlignment = VerticalAlignment.Center;
        _pinIcon.Visibility = Visibility.Collapsed;
        Grid.SetColumn(_pinIcon, 1);
        foot.Children.Add(_pinIcon);

        Grid.SetRow(foot, 2);
        root.Children.Add(foot);
        Child = root;

        MouseEnter += (_, _) => { _isHovered = true; UpdateBorderAndBg(); };
        MouseLeave += (_, _) => { _isHovered = false; UpdateBorderAndBg(); };
        MouseLeftButtonDown += (_, e) =>
        {
            if (!string.IsNullOrEmpty(ItemId)) _vm?.OnClicked?.Invoke(ItemId, Keyboard.Modifiers, e.ClickCount);
            e.Handled = true;
        };
        MouseRightButtonDown += (_, e) =>
        {
            if (!string.IsNullOrEmpty(ItemId)) _vm?.OnContextMenu?.Invoke(ItemId, this);
            e.Handled = true;
        };
        Unloaded += (_, _) => DetachVm();
    }

    public void AttachVm(V15WinHistoryRowVm? next)
    {
        DetachVm();
        if (next is null || next.Item is null)
        {
            Visibility = Visibility.Collapsed;
            return;
        }
        Visibility = Visibility.Visible;
        _vm = next;
        _vm.VisualStateChanged += ApplyFromVm;
        ApplyFromVm();
    }

    public void DetachVm()
    {
        if (_vm is not null)
        {
            _vm.VisualStateChanged -= ApplyFromVm;
            _vm = null;
        }
    }

    private void ApplyFromVm()
    {
        if (_vm?.Item is not { } item) return;
        ItemId = item.Id;
        _isSelected = _vm.IsSelected;
        _isDark = _vm.IsDark;
        _isHovered = IsMouseOver;
        Width = _vm.CardWidth;

        var p = V15WinLibTokens.Palette(_isDark);
        var identity = item.GetV15Identity();
        var sourceName = V15WinSourceAttribution.GetDisplayName(item);
        var shellIcon = V15WinSourceAttribution.GetSystemIcon(item);
        var sourceColor = V15WinLibraryListRow.ResolveSourceBadgeColor(sourceName);

        _headerGlyph.Source = V15WinGlyphs.IdentityImage(identity, _isDark);
        _headerKind.Text = identity.DisplayName;
        _headerKind.Foreground = V15WinColor.Brush(p.SecondaryText);
        _headerTime.Text = item.RelativeTime;
        _headerTime.Foreground = V15WinColor.Brush(p.Muted);

        _sourceRow.Visibility = _vm.ShowSource ? Visibility.Visible : Visibility.Collapsed;
        _sourceName.Text = sourceName;
        _sourceName.Foreground = V15WinColor.Brush(p.Muted);
        if (shellIcon is not null)
        {
            _sourceBadge.Background = Brushes.Transparent;
            _sourceIcon.Source = shellIcon;
            _sourceIcon.Visibility = Visibility.Visible;
            _sourceLetter.Visibility = Visibility.Collapsed;
        }
        else
        {
            _sourceBadge.Background = V15WinColor.Brush(sourceColor);
            _sourceIcon.Source = null;
            _sourceIcon.Visibility = Visibility.Collapsed;
            _sourceLetter.Text = sourceName.Length > 0 ? sourceName[..1].ToUpperInvariant() : "?";
            _sourceLetter.Visibility = Visibility.Visible;
        }

        if (item.Pinned)
        {
            _pinIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Pin, p.Accent, 1.75);
            _pinIcon.Visibility = Visibility.Visible;
        }
        else
        {
            _pinIcon.Visibility = Visibility.Collapsed;
        }

        var bodyKey = $"{item.Id}|{identity.GlyphId}|{item.LastSeenAtMs}|{( _isDark ? 1 : 0 )}|{(string.IsNullOrEmpty(item.ThumbnailDataUrl) ? 0 : 1)}";
        if (!string.Equals(_lastBodyKey, bodyKey, StringComparison.Ordinal))
        {
            _lastBodyKey = bodyKey;
            _bodyWrap.Child = BuildCardBody(item, identity, p, _isDark);
        }

        UpdateBorderAndBg();
    }

    private static UIElement BuildCardBody(LumenClipboardItem item, V15WinContentIdentity identity, V15WinLibPalette p, bool isDark)
    {
        if (identity.Family == V15WinContentFamily.Color && V15WinColor.TryParseAnyColor(item.EffectiveText, out var swatch))
        {
            var lum = V15WinColor.RelativeLuminance(swatch);
            var txtCol = lum > 0.52 ? Color.FromRgb(25, 36, 56) : Colors.White;
            return new Border
            {
                CornerRadius = new CornerRadius(7),
                Background = V15WinColor.Brush(swatch),
                Padding = new Thickness(9),
                Child = new TextBlock
                {
                    Text = item.EffectiveText.Trim(),
                    FontFamily = V15WinTokens.Typography.MonoFont,
                    FontSize = 12,
                    FontWeight = FontWeights.SemiBold,
                    Foreground = V15WinColor.Brush(txtCol),
                    VerticalAlignment = VerticalAlignment.Bottom,
                    TextTrimming = TextTrimming.CharacterEllipsis
                }
            };
        }

        if (identity.Family == V15WinContentFamily.Image || !string.IsNullOrEmpty(item.ThumbnailDataUrl))
        {
            var bmp = LumenPreviewCache.Shared.GetImage($"v15-thumb-{item.Id}") ?? item.DecodeThumbnailImage();
            if (bmp is not null)
            {
                LumenPreviewCache.Shared.StoreImage(bmp, $"v15-thumb-{item.Id}");
                var isPhoto = identity.Family == V15WinContentFamily.Image;
                return new Border
                {
                    CornerRadius = new CornerRadius(7),
                    ClipToBounds = true,
                    Background = V15WinColor.Brush(p.PreviewWellBg),
                    Child = new Image
                    {
                        Source = bmp,
                        Stretch = isPhoto ? Stretch.UniformToFill : Stretch.Uniform
                    }
                };
            }
        }

        if (identity.Family == V15WinContentFamily.Code)
        {
            var snippet = (item.EffectiveText ?? string.Empty).Replace("\r\n", "\n");
            var lines = snippet.Split('\n').Take(6);
            return new Border
            {
                CornerRadius = new CornerRadius(7),
                Background = V15WinColor.Brush(p.CodeWellBg),
                Padding = new Thickness(7, 6, 7, 6),
                Child = new TextBlock
                {
                    Text = string.Join("\n", lines),
                    FontFamily = V15WinTokens.Typography.MonoFont,
                    FontSize = 10.0,
                    LineHeight = 14.5,
                    Foreground = V15WinColor.Brush(p.CodeText),
                    TextTrimming = TextTrimming.CharacterEllipsis
                }
            };
        }

        if (item.SafeFiles.Count > 0)
        {
            var sp = new StackPanel
            {
                Orientation = Orientation.Vertical,
                VerticalAlignment = VerticalAlignment.Center,
                HorizontalAlignment = HorizontalAlignment.Center
            };
            sp.Children.Add(new Image
            {
                Width = 34,
                Height = 34,
                Source = V15WinGlyphs.IdentityImage(identity, isDark),
                HorizontalAlignment = HorizontalAlignment.Center
            });
            sp.Children.Add(new TextBlock
            {
                Text = item.DisplayTitle,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 11.5,
                FontWeight = FontWeights.SemiBold,
                Foreground = V15WinColor.Brush(p.Ink),
                Margin = new Thickness(0, 6, 0, 0),
                TextAlignment = TextAlignment.Center,
                TextTrimming = TextTrimming.CharacterEllipsis
            });
            return new Border
            {
                CornerRadius = new CornerRadius(7),
                Background = V15WinColor.Brush(p.PreviewWellBg),
                Padding = new Thickness(8),
                Child = sp
            };
        }

        return new TextBlock
        {
            Text = (item.EffectiveText ?? item.DisplayTitle).Trim(),
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 12.0,
            LineHeight = 18.0,
            Foreground = V15WinColor.Brush(p.Ink),
            TextWrapping = TextWrapping.Wrap,
            TextTrimming = TextTrimming.CharacterEllipsis
        };
    }

    private void UpdateBorderAndBg()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        BorderThickness = new Thickness(_isSelected ? 1.5 : 1.0);
        if (_isSelected)
        {
            Background = V15WinColor.CreateLinearGradient(
                145.0,
                p.GalleryCardGradStart,
                _isDark ? V15WinColor.Hex("#2a3c58") : V15WinColor.Hex("#edf2ff"));
            BorderBrush = V15WinColor.Brush(p.GalleryCardSelectedBorder);
        }
        else if (_isHovered)
        {
            Background = V15WinColor.CreateLinearGradient(145.0, p.GalleryCardGradStart, p.GalleryCardGradEnd);
            BorderBrush = V15WinColor.Brush(V15WinColor.Mix(p.GalleryCardBorder, p.Accent, 0.35));
        }
        else
        {
            Background = V15WinColor.CreateLinearGradient(145.0, p.GalleryCardGradStart, p.GalleryCardGradEnd);
            BorderBrush = V15WinColor.Brush(p.GalleryCardBorder);
        }
    }
}

// MARK: - Recyclable Virtualized Gallery Row Host (Chunked Row inside VirtualizingStackPanel)

internal sealed class V15WinVirtualGalleryRowHost : StackPanel
{
    private readonly List<V15WinLibraryGalleryCard> _pool = new();

    public V15WinVirtualGalleryRowHost()
    {
        Orientation = Orientation.Horizontal;
        Focusable = false;
        DataContextChanged += (_, e) => BindRow(e.NewValue as V15WinGalleryRowVm);
        Loaded += (_, _) => BindRow(DataContext as V15WinGalleryRowVm);
        Unloaded += (_, _) =>
        {
            foreach (var card in _pool) card.DetachVm();
        };
    }

    private void BindRow(V15WinGalleryRowVm? rowVm)
    {
        if (rowVm is null)
        {
            foreach (var c in _pool) c.AttachVm(null);
            return;
        }

        var count = rowVm.Cards.Count;
        while (_pool.Count < count)
        {
            var card = new V15WinLibraryGalleryCard();
            _pool.Add(card);
            Children.Add(card);
        }

        for (var i = 0; i < _pool.Count; i++)
        {
            if (i < count)
            {
                _pool[i].AttachVm(rowVm.Cards[i]);
            }
            else
            {
                _pool[i].AttachVm(null);
            }
        }
    }
}

// MARK: - V15 Virtualized Library History Pane (ListBox + VirtualizingStackPanel + Recycling for List & Gallery)

public sealed class V15WinLibraryHistoryView : Grid
{
    private readonly TextBlock _headingText = new();
    private readonly TextBlock _countText = new();
    private readonly Border _multiSelectChip = new();
    private readonly TextBlock _multiSelectText = new();
    private readonly ComboBox _sortCombo = new();
    private readonly Border _viewTogglePill = new();
    private readonly V15WinLibraryIconButton _listModeBtn;
    private readonly V15WinLibraryIconButton _galleryModeBtn;

    // Virtualized List & Virtualized Row-Chunked Gallery (VirtualizationMode.Recycling + Pixel scrolling)
    private readonly ListBox _listBox = new();
    private readonly ListBox _galleryListBox = new();
    private readonly TextBlock _emptyText = new();

    private readonly ObservableCollection<V15WinHistoryRowVm> _listVms = new();
    private readonly ObservableCollection<V15WinGalleryRowVm> _galleryRowVms = new();
    private readonly Dictionary<string, V15WinHistoryRowVm> _itemVmById = new(StringComparer.Ordinal);
    private readonly Dictionary<string, V15WinGalleryRowVm> _galleryRowByItemId = new(StringComparer.Ordinal);

    private List<LumenClipboardItem> _lastItems = new();
    private HashSet<string> _lastSelectedIds = new(StringComparer.Ordinal);
    private V15WinLibraryViewMode _viewMode = V15WinLibraryViewMode.List;
    private V15WinLibrarySortMode _sortMode = V15WinLibrarySortMode.Newest;
    private bool _isDark;
    private bool _showSource = true;
    private bool _lastNarrow;
    private int _lastGalleryCols = -1;
    private double _lastGalleryCardW = 160.0;
    private bool _suppressSortEvent;

    public event Action<string, ModifierKeys, int>? ItemClicked;
    public event Action<string, FrameworkElement>? ItemContextMenuRequested;
    public event Action<V15WinLibraryViewMode>? ViewModeChanged;
    public event Action<V15WinLibrarySortMode>? SortModeChanged;

    public V15WinLibraryHistoryView()
    {
        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });

        // 1. Section Head (Heading + Count + Sort + List/Gallery Toggle)
        var headGrid = new Grid
        {
            Margin = new Thickness(16, 14, 16, V15WinLibTokens.Toolbar.SectionHeadMarginBottom),
            MinHeight = V15WinLibTokens.Toolbar.SectionHeadHeight
        };
        headGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        headGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        var leftHead = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        _headingText.Text = "全部内容";
        _headingText.FontFamily = V15WinTokens.Typography.UiFont;
        _headingText.FontSize = V15WinLibTokens.Toolbar.SectionH2FontSize;
        _headingText.FontWeight = FontWeights.SemiBold;
        _headingText.VerticalAlignment = VerticalAlignment.Center;
        leftHead.Children.Add(_headingText);

        _countText.FontFamily = V15WinTokens.Typography.UiFont;
        _countText.FontSize = V15WinLibTokens.Toolbar.SectionCountFontSize;
        _countText.Margin = new Thickness(7, 1, 0, 0);
        _countText.VerticalAlignment = VerticalAlignment.Center;
        Typography.SetNumeralAlignment(_countText, FontNumeralAlignment.Tabular);
        leftHead.Children.Add(_countText);

        _multiSelectText.FontFamily = V15WinTokens.Typography.UiFont;
        _multiSelectText.FontSize = 10.5;
        _multiSelectText.FontWeight = FontWeights.SemiBold;
        _multiSelectChip.CornerRadius = new CornerRadius(6);
        _multiSelectChip.Padding = new Thickness(7, 2, 7, 2);
        _multiSelectChip.Margin = new Thickness(10, 0, 0, 0);
        _multiSelectChip.VerticalAlignment = VerticalAlignment.Center;
        _multiSelectChip.Visibility = Visibility.Collapsed;
        _multiSelectChip.Child = _multiSelectText;
        leftHead.Children.Add(_multiSelectChip);

        Grid.SetColumn(leftHead, 0);
        headGrid.Children.Add(leftHead);

        var rightTools = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };

        _sortCombo.FontFamily = V15WinTokens.Typography.UiFont;
        _sortCombo.FontSize = 11.5;
        _sortCombo.Width = 96;
        _sortCombo.Height = 28;
        _sortCombo.Margin = new Thickness(0, 0, 8, 0);
        _sortCombo.VerticalContentAlignment = VerticalAlignment.Center;
        foreach (var m in V15WinLibrarySortModeExtensions.AllModes)
        {
            _sortCombo.Items.Add(m.GetLabel());
        }
        _sortCombo.SelectedIndex = 0;
        _sortCombo.SelectionChanged += (_, _) =>
        {
            if (_suppressSortEvent) return;
            var idx = Math.Clamp(_sortCombo.SelectedIndex, 0, V15WinLibrarySortModeExtensions.AllModes.Length - 1);
            var next = V15WinLibrarySortModeExtensions.AllModes[idx];
            if (next != _sortMode)
            {
                _sortMode = next;
                SortModeChanged?.Invoke(next);
            }
        };
        rightTools.Children.Add(_sortCombo);

        _listModeBtn = new V15WinLibraryIconButton(
            V15WinActionGlyph.List,
            "列表视图",
            size: 28,
            glyphSize: 15,
            cornerRadius: 7);
        _listModeBtn.Clicked += () => ViewModeChanged?.Invoke(V15WinLibraryViewMode.List);

        _galleryModeBtn = new V15WinLibraryIconButton(
            V15WinActionGlyph.Grid,
            "画廊视图",
            size: 28,
            glyphSize: 15,
            cornerRadius: 7);
        _galleryModeBtn.Clicked += () => ViewModeChanged?.Invoke(V15WinLibraryViewMode.Gallery);

        var toggleStack = new StackPanel { Orientation = Orientation.Horizontal };
        toggleStack.Children.Add(_listModeBtn);
        toggleStack.Children.Add(_galleryModeBtn);
        _viewTogglePill.CornerRadius = new CornerRadius(8);
        _viewTogglePill.Padding = new Thickness(2);
        _viewTogglePill.Child = toggleStack;
        rightTools.Children.Add(_viewTogglePill);

        Grid.SetColumn(rightTools, 1);
        headGrid.Children.Add(rightTools);

        Grid.SetRow(headGrid, 0);
        Children.Add(headGrid);

        // 2. Virtualized ListBox (List View) + Virtualized Row-Chunked ListBox (Gallery View)
        ConfigureVirtualizedListBox(_listBox, typeof(V15WinVirtualListRowHost), new Thickness(8, 0, 8, 12));
        _listBox.ItemsSource = _listVms;

        ConfigureVirtualizedListBox(_galleryListBox, typeof(V15WinVirtualGalleryRowHost), new Thickness(V15WinLibTokens.History.GalleryPaddingH, 0, 4, V15WinLibTokens.History.GalleryPaddingBottom));
        _galleryListBox.ItemsSource = _galleryRowVms;
        _galleryListBox.Visibility = Visibility.Collapsed;

        _emptyText.FontFamily = V15WinTokens.Typography.UiFont;
        _emptyText.FontSize = 13.0;
        _emptyText.HorizontalAlignment = HorizontalAlignment.Center;
        _emptyText.VerticalAlignment = VerticalAlignment.Center;
        _emptyText.Margin = new Thickness(24, 48, 24, 24);
        _emptyText.TextAlignment = TextAlignment.Center;
        _emptyText.Visibility = Visibility.Collapsed;

        var contentHost = new Grid();
        contentHost.Children.Add(_listBox);
        contentHost.Children.Add(_galleryListBox);
        contentHost.Children.Add(_emptyText);
        contentHost.SizeChanged += OnViewportSizeChanged;

        Grid.SetRow(contentHost, 1);
        Children.Add(contentHost);

        ApplyTheme(V15WinMotion.IsDarkTheme);
    }

    private static void ConfigureVirtualizedListBox(ListBox lb, Type rowHostType, Thickness padding)
    {
        lb.Background = Brushes.Transparent;
        lb.BorderThickness = new Thickness(0);
        lb.Padding = padding;
        lb.Focusable = false;
        lb.HorizontalContentAlignment = HorizontalAlignment.Stretch;
        KeyboardNavigation.SetDirectionalNavigation(lb, KeyboardNavigationMode.None);

        VirtualizingPanel.SetIsVirtualizing(lb, true);
        VirtualizingPanel.SetVirtualizationMode(lb, VirtualizationMode.Recycling);
        VirtualizingPanel.SetScrollUnit(lb, ScrollUnit.Pixel);
        VirtualizingPanel.SetCacheLength(lb, new VirtualizationCacheLength(1, 1));
        VirtualizingPanel.SetCacheLengthUnit(lb, VirtualizationCacheLengthUnit.Page);

        ScrollViewer.SetCanContentScroll(lb, true);
        ScrollViewer.SetHorizontalScrollBarVisibility(lb, ScrollBarVisibility.Disabled);
        ScrollViewer.SetVerticalScrollBarVisibility(lb, ScrollBarVisibility.Auto);

        lb.ItemsPanel = new ItemsPanelTemplate(new FrameworkElementFactory(typeof(VirtualizingStackPanel)));
        lb.ItemTemplate = new DataTemplate { VisualTree = new FrameworkElementFactory(rowHostType) };

        // Minimal zero-chrome ListBoxItem template so WPF never paints default selection boxes or extra chrome layers
        var itemStyle = new Style(typeof(ListBoxItem));
        itemStyle.Setters.Add(new Setter(Control.PaddingProperty, new Thickness(0)));
        itemStyle.Setters.Add(new Setter(FrameworkElement.MarginProperty, new Thickness(0)));
        itemStyle.Setters.Add(new Setter(Control.BorderThicknessProperty, new Thickness(0)));
        itemStyle.Setters.Add(new Setter(Control.BackgroundProperty, Brushes.Transparent));
        itemStyle.Setters.Add(new Setter(FrameworkElement.FocusVisualStyleProperty, null));
        itemStyle.Setters.Add(new Setter(UIElement.FocusableProperty, false));
        itemStyle.Setters.Add(new Setter(Control.HorizontalContentAlignmentProperty, HorizontalAlignment.Stretch));
        var presenterFactory = new FrameworkElementFactory(typeof(ContentPresenter));
        itemStyle.Setters.Add(new Setter(Control.TemplateProperty, new ControlTemplate(typeof(ListBoxItem)) { VisualTree = presenterFactory }));
        lb.ItemContainerStyle = itemStyle;
    }

    public void ConfigureHeader(string heading, int totalCount, int selectedCount)
    {
        _headingText.Text = heading;
        _countText.Text = $"{totalCount} 条";
        if (selectedCount > 1)
        {
            _multiSelectText.Text = $"已选 {selectedCount} 项";
            _multiSelectChip.Visibility = Visibility.Visible;
        }
        else
        {
            _multiSelectChip.Visibility = Visibility.Collapsed;
        }
    }

    public void SetSortMode(V15WinLibrarySortMode mode)
    {
        _sortMode = mode;
        _suppressSortEvent = true;
        _sortCombo.SelectedIndex = Array.IndexOf(V15WinLibrarySortModeExtensions.AllModes, mode);
        _suppressSortEvent = false;
    }

    public void SetViewMode(V15WinLibraryViewMode mode)
    {
        _viewMode = mode;
        _listModeBtn.SetActive(mode == V15WinLibraryViewMode.List);
        _galleryModeBtn.SetActive(mode == V15WinLibraryViewMode.Gallery);
    }

    public void UpdateDisplay(
        List<LumenClipboardItem> items,
        HashSet<string> selectedIds,
        V15WinLibraryViewMode viewMode,
        V15WinLibrarySortMode sortMode,
        bool isDark,
        bool showSource,
        string? emptyMessage = null)
    {
        var flagsChanged = _isDark != isDark || _showSource != showSource;
        var structureChanged = _viewMode != viewMode
            || _sortMode != sortMode
            || !ItemsSequenceMatches(_lastItems, items);

        _viewMode = viewMode;
        _sortMode = sortMode;
        _isDark = isDark;
        _showSource = showSource;

        SetViewMode(viewMode);
        SetSortMode(sortMode);

        if (items.Count == 0)
        {
            _lastItems = new List<LumenClipboardItem>();
            _lastSelectedIds.Clear();
            _listVms.Clear();
            _galleryRowVms.Clear();
            _itemVmById.Clear();
            _galleryRowByItemId.Clear();
            _listBox.Visibility = Visibility.Collapsed;
            _galleryListBox.Visibility = Visibility.Collapsed;
            _emptyText.Text = string.IsNullOrEmpty(emptyMessage) ? "暂无匹配的剪贴板记录" : emptyMessage;
            _emptyText.Visibility = Visibility.Visible;
            return;
        }

        _emptyText.Visibility = Visibility.Collapsed;
        _listBox.Visibility = viewMode == V15WinLibraryViewMode.List ? Visibility.Visible : Visibility.Collapsed;
        _galleryListBox.Visibility = viewMode == V15WinLibraryViewMode.Gallery ? Visibility.Visible : Visibility.Collapsed;

        // Fast path: selection/theme/showSource changed without altering item sequence -> O(changed) in-place VM update!
        if (!structureChanged && _itemVmById.Count == items.Count)
        {
            UpdateSelectionAndFlagsInPlace(selectedIds, isDark, showSource, flagsChanged);
            return;
        }

        _lastItems = new List<LumenClipboardItem>(items);
        _lastSelectedIds = new HashSet<string>(selectedIds, StringComparer.Ordinal);
        RebuildVirtualizedModels();
    }

    public void ScrollToItem(string id)
    {
        if (_viewMode == V15WinLibraryViewMode.List)
        {
            if (_itemVmById.TryGetValue(id, out var vm))
            {
                _listBox.ScrollIntoView(vm);
            }
        }
        else
        {
            if (_galleryRowByItemId.TryGetValue(id, out var rowVm))
            {
                _galleryListBox.ScrollIntoView(rowVm);
            }
        }
    }

    public void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        var p = V15WinLibTokens.Palette(isDark);
        Background = V15WinColor.Brush(p.Bg);
        _headingText.Foreground = V15WinColor.Brush(p.Ink);
        _countText.Foreground = V15WinColor.Brush(p.Muted);
        _multiSelectChip.Background = V15WinColor.Brush(p.NavSelectedBg);
        _multiSelectText.Foreground = V15WinColor.Brush(p.NavSelectedText);
        _viewTogglePill.Background = V15WinColor.Brush(p.Panel);
        _emptyText.Foreground = V15WinColor.Brush(p.Muted);
        _listModeBtn.ApplyTheme(isDark);
        _galleryModeBtn.ApplyTheme(isDark);

        foreach (var vm in _listVms)
        {
            vm.UpdateDisplayFlags(isDark, _showSource, _lastNarrow, _lastGalleryCardW);
        }
        foreach (var vm in _itemVmById.Values)
        {
            vm.UpdateDisplayFlags(isDark, _showSource, _lastNarrow, _lastGalleryCardW);
        }
    }

    private void OnViewportSizeChanged(object sender, SizeChangedEventArgs e)
    {
        if (_lastItems.Count == 0) return;
        var viewportW = e.NewSize.Width > 40 ? e.NewSize.Width : 520.0;

        if (_viewMode == V15WinLibraryViewMode.List)
        {
            var nextNarrow = viewportW < V15WinLibTokens.History.RowNarrowSourceCollapseWidth;
            if (nextNarrow != _lastNarrow)
            {
                _lastNarrow = nextNarrow;
                foreach (var vm in _itemVmById.Values)
                {
                    vm.UpdateDisplayFlags(_isDark, _showSource, nextNarrow, _lastGalleryCardW);
                }
            }
        }
        else
        {
            var (cols, cardW) = ComputeGalleryLayout(viewportW);
            if (cols != _lastGalleryCols)
            {
                RebuildVirtualizedModels();
            }
            else if (Math.Abs(cardW - _lastGalleryCardW) >= 2.0)
            {
                _lastGalleryCardW = cardW;
                foreach (var vm in _itemVmById.Values)
                {
                    vm.UpdateDisplayFlags(_isDark, _showSource, _lastNarrow, cardW);
                }
            }
        }
    }

    private void UpdateSelectionAndFlagsInPlace(HashSet<string> nextSelected, bool isDark, bool showSource, bool flagsChanged)
    {
        // Update only items whose selection actually toggled — O(changed), typically O(2) even with 1000+ rows
        foreach (var prevId in _lastSelectedIds)
        {
            if (!nextSelected.Contains(prevId) && _itemVmById.TryGetValue(prevId, out var prevVm))
            {
                prevVm.UpdateSelection(false);
            }
        }
        foreach (var nextId in nextSelected)
        {
            if (!_lastSelectedIds.Contains(nextId) && _itemVmById.TryGetValue(nextId, out var nextVm))
            {
                nextVm.UpdateSelection(true);
            }
        }
        _lastSelectedIds = new HashSet<string>(nextSelected, StringComparer.Ordinal);

        if (!flagsChanged) return;

        foreach (var vm in _listVms)
        {
            vm.UpdateDisplayFlags(isDark, showSource, _lastNarrow, _lastGalleryCardW);
        }
        foreach (var vm in _itemVmById.Values)
        {
            vm.UpdateDisplayFlags(isDark, showSource, _lastNarrow, _lastGalleryCardW);
        }
    }

    private void RebuildVirtualizedModels()
    {
        var viewportW = ActualWidth > 40 ? ActualWidth : 520.0;
        _lastNarrow = viewportW < V15WinLibTokens.History.RowNarrowSourceCollapseWidth;
        var (cols, cardW) = ComputeGalleryLayout(viewportW);
        _lastGalleryCols = cols;
        _lastGalleryCardW = cardW;

        _itemVmById.Clear();
        _galleryRowByItemId.Clear();
        _listVms.Clear();
        _galleryRowVms.Clear();

        Action<string, ModifierKeys, int> onClick = (id, mods, clicks) => ItemClicked?.Invoke(id, mods, clicks);
        Action<string, FrameworkElement> onCtx = (id, target) => ItemContextMenuRequested?.Invoke(id, target);

        if (_viewMode == V15WinLibraryViewMode.List)
        {
            var groupByDate = _sortMode != V15WinLibrarySortMode.TitleAsc;
            string? lastGroup = null;

            foreach (var item in _lastItems)
            {
                if (groupByDate)
                {
                    var group = item.IsToday ? "今天" : (item.IsYesterday ? "昨天" : "更早");
                    if (!string.Equals(group, lastGroup, StringComparison.Ordinal))
                    {
                        var isFirst = _listVms.Count == 0;
                        lastGroup = group;
                        _listVms.Add(V15WinHistoryRowVm.CreateHeader(group, isFirst, _isDark));
                    }
                }

                var vm = V15WinHistoryRowVm.CreateItem(
                    item,
                    _lastSelectedIds.Contains(item.Id),
                    _isDark,
                    _showSource,
                    _lastNarrow,
                    cardW,
                    onClick,
                    onCtx);
                _listVms.Add(vm);
                _itemVmById[item.Id] = vm;
            }
        }
        else
        {
            var currentRow = new List<V15WinHistoryRowVm>(cols);
            foreach (var item in _lastItems)
            {
                var vm = V15WinHistoryRowVm.CreateItem(
                    item,
                    _lastSelectedIds.Contains(item.Id),
                    _isDark,
                    _showSource,
                    _lastNarrow,
                    cardW,
                    onClick,
                    onCtx);
                _itemVmById[item.Id] = vm;
                currentRow.Add(vm);

                if (currentRow.Count >= cols)
                {
                    var rowVm = new V15WinGalleryRowVm(currentRow);
                    _galleryRowVms.Add(rowVm);
                    foreach (var cardVm in currentRow) _galleryRowByItemId[cardVm.Item!.Id] = rowVm;
                    currentRow = new List<V15WinHistoryRowVm>(cols);
                }
            }
            if (currentRow.Count > 0)
            {
                var rowVm = new V15WinGalleryRowVm(currentRow);
                _galleryRowVms.Add(rowVm);
                foreach (var cardVm in currentRow) _galleryRowByItemId[cardVm.Item!.Id] = rowVm;
            }
        }
    }

    private static (int Cols, double CardWidth) ComputeGalleryLayout(double viewportW)
    {
        var usableW = Math.Max(180.0, viewportW - V15WinLibTokens.History.GalleryPaddingH * 2 - 18);
        var gap = V15WinLibTokens.History.GalleryGap;
        var cols = Math.Max(1, (int)Math.Floor((usableW + gap) / (V15WinLibTokens.History.GalleryMinCardWidth + gap)));
        var cardW = Math.Max(148.0, Math.Floor((usableW - (cols - 1) * gap) / cols));
        return (cols, cardW);
    }

    private static bool ItemsSequenceMatches(List<LumenClipboardItem> a, List<LumenClipboardItem> b)
    {
        if (a.Count != b.Count) return false;
        for (var i = 0; i < a.Count; i++)
        {
            if (!a[i].ContentEquals(b[i])) return false;
        }
        return true;
    }
}
