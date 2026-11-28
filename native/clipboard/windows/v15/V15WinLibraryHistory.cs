using System;
using System.Collections.Generic;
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

// MARK: - Single 52 DIP V15 History List Row (.native-row, radius 8, 105deg gradient selection, NO left bar)

internal sealed class V15WinLibraryListRow : Border
{
    public string ItemId { get; private set; } = string.Empty;

    private readonly Border _thumbBorder = new();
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
    private bool _showSource = true;
    private bool _isPinned;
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

        // 1. Leading semantic thumbnail (28×28, radius 6)
        _thumbBorder.Width = V15WinLibTokens.History.RowThumbSize;
        _thumbBorder.Height = V15WinLibTokens.History.RowThumbSize;
        _thumbBorder.CornerRadius = new CornerRadius(V15WinLibTokens.History.RowThumbCornerRadius);
        _thumbBorder.BorderThickness = new Thickness(1);
        _thumbBorder.ClipToBounds = true;
        _thumbBorder.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(_thumbBorder, 0);
        grid.Children.Add(_thumbBorder);

        // 2. Title (13px SemiBold) + Non-repeating Metadata Subtitle (11px muted)
        // Use a 2-row Grid (not unbounded StackPanel) so long titles strictly clip/ellipsis without squeezing Source/Time.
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
            RowClicked?.Invoke(ItemId, Keyboard.Modifiers, e.ClickCount);
            e.Handled = true;
        };
        MouseRightButtonDown += (_, e) =>
        {
            RowContextMenuRequested?.Invoke(ItemId, this);
            e.Handled = true;
        };
    }

    public void Bind(LumenClipboardItem item, bool isSelected, bool isDark, bool showSource, bool narrowViewport)
    {
        ItemId = item.Id;
        _isSelected = isSelected;
        _isDark = isDark;
        _showSource = showSource;
        _isPinned = item.Pinned;

        var identity = item.GetV15Identity();
        var sourceName = V15WinSourceAttribution.GetDisplayName(item);
        var shellIcon = V15WinSourceAttribution.GetSystemIcon(item);
        var sourceBadgeColor = ResolveSourceBadgeColor(sourceName);

        _titleBlock.Text = item.DisplayTitle;
        _subtitleBlock.Text = BuildSubtitle(item, identity);
        _timeBlock.Text = item.RelativeTime;
        _pinIcon.Visibility = item.Pinned ? Visibility.Visible : Visibility.Collapsed;

        // Source column sizing & visibility (icon + name cleanly aligned left of time, never squeezed)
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

        // Semantic thumbnail (cached key avoids regenerating bitmap every selection change)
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
        var palette = new[]
        {
            V15WinColor.Hex("#546de1"),
            V15WinColor.Hex("#397eac"),
            V15WinColor.Hex("#378c72"),
            V15WinColor.Hex("#8a65b9"),
            V15WinColor.Hex("#b66b47"),
            V15WinColor.Hex("#488d9a")
        };
        var hash = 0;
        foreach (var ch in sourceName) hash = (hash * 31) + ch;
        return palette[Math.Abs(hash) % palette.Length];
    }

    private void BindThumbnail(LumenClipboardItem item, V15WinContentIdentity identity, bool isDark)
    {
        if (identity.Family == V15WinContentFamily.Color && V15WinColor.TryParseAnyColor(item.EffectiveText, out var swatch))
        {
            _thumbBorder.Background = V15WinColor.Brush(swatch);
            _thumbBorder.BorderBrush = V15WinColor.Brush(V15WinColor.Hex(isDark ? "#ffffff33" : "#1c2a4220"));
            _thumbBorder.Child = null;
            return;
        }

        if (identity.Family == V15WinContentFamily.Image)
        {
            var bmp = LumenPreviewCache.Shared.GetImage($"v15-thumb-{item.Id}")
                ?? item.DecodeThumbnailImage();
            if (bmp is not null)
            {
                LumenPreviewCache.Shared.StoreImage(bmp, $"v15-thumb-{item.Id}");
                _thumbBorder.Background = Brushes.Transparent;
                _thumbBorder.BorderBrush = V15WinColor.Brush(V15WinColor.Hex(isDark ? "#ffffff22" : "#8498b528"));
                _thumbBorder.Child = new Image { Source = bmp, Stretch = Stretch.UniformToFill };
                return;
            }
        }

        var wellColor = isDark
            ? V15WinColor.Hex("#ffffff0c")
            : V15WinColor.WithAlpha(identity.GetTintColor(isDark), 0.11);
        _thumbBorder.Background = V15WinColor.Brush(wellColor);
        _thumbBorder.BorderBrush = V15WinColor.Brush(V15WinColor.Hex(isDark ? "#ffffff16" : "#8498b525"));
        _thumbBorder.Child = new Image
        {
            Width = 19,
            Height = 19,
            Source = V15WinGlyphs.IdentityImage(identity, isDark),
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Center
        };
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

// MARK: - Responsive Gallery Card (.native-gallery .clip, height 170, radius 10)

internal sealed class V15WinLibraryGalleryCard : Border
{
    public string ItemId { get; }
    private readonly bool _isSelected;
    private readonly bool _isDark;
    private bool _isHovered;

    public event Action<string, ModifierKeys, int>? CardClicked;
    public event Action<string, FrameworkElement>? CardContextMenuRequested;

    public V15WinLibraryGalleryCard(LumenClipboardItem item, double cardWidth, bool isSelected, bool isDark, bool showSource)
    {
        ItemId = item.Id;
        _isSelected = isSelected;
        _isDark = isDark;

        Width = cardWidth;
        Height = V15WinLibTokens.History.GalleryCardHeight;
        CornerRadius = new CornerRadius(V15WinLibTokens.History.GalleryCornerRadius);
        BorderThickness = new Thickness(isSelected ? 1.5 : 1.0);
        ClipToBounds = true;
        Cursor = Cursors.Hand;
        Margin = new Thickness(0, 0, V15WinLibTokens.History.GalleryGap, V15WinLibTokens.History.GalleryGap);

        var p = V15WinLibTokens.Palette(isDark);
        var identity = item.GetV15Identity();
        var sourceName = V15WinSourceAttribution.GetDisplayName(item);
        var shellIcon = V15WinSourceAttribution.GetSystemIcon(item);
        var sourceColor = V15WinLibraryListRow.ResolveSourceBadgeColor(sourceName);

        var root = new Grid();
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(30) });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        root.RowDefinitions.Add(new RowDefinition { Height = new GridLength(28) });

        // Header
        var head = new Grid { Margin = new Thickness(10, 6, 10, 2) };
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(16) });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(6) });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        var glyph = new Image { Width = 15, Height = 15, Source = V15WinGlyphs.IdentityImage(identity, isDark), VerticalAlignment = VerticalAlignment.Center };
        Grid.SetColumn(glyph, 0);
        head.Children.Add(glyph);

        var kindTxt = new TextBlock
        {
            Text = identity.DisplayName,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 11.0,
            FontWeight = FontWeights.Medium,
            Foreground = V15WinColor.Brush(p.SecondaryText),
            VerticalAlignment = VerticalAlignment.Center,
            TextTrimming = TextTrimming.CharacterEllipsis
        };
        Grid.SetColumn(kindTxt, 2);
        head.Children.Add(kindTxt);

        var timeTxt = new TextBlock
        {
            Text = item.RelativeTime,
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 10.0,
            Foreground = V15WinColor.Brush(p.Muted),
            VerticalAlignment = VerticalAlignment.Center,
            Margin = new Thickness(6, 0, 0, 0)
        };
        Typography.SetNumeralAlignment(timeTxt, FontNumeralAlignment.Tabular);
        Grid.SetColumn(timeTxt, 3);
        head.Children.Add(timeTxt);

        Grid.SetRow(head, 0);
        root.Children.Add(head);

        // Content-first body
        var bodyWrap = new Border { Margin = new Thickness(10, 4, 10, 4), ClipToBounds = true };
        bodyWrap.Child = BuildCardBody(item, identity, p, isDark);
        Grid.SetRow(bodyWrap, 1);
        root.Children.Add(bodyWrap);

        // Footer
        var foot = new Grid { Margin = new Thickness(10, 2, 10, 6) };
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        foot.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        if (showSource)
        {
            var srcRow = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
            var badge = new Border
            {
                Width = 14,
                Height = 14,
                CornerRadius = new CornerRadius(3.5),
                Background = shellIcon is not null ? Brushes.Transparent : V15WinColor.Brush(sourceColor),
                ClipToBounds = true,
                Child = shellIcon is not null
                    ? (UIElement)new Image { Source = shellIcon, Stretch = Stretch.Uniform }
                    : new TextBlock
                    {
                        Text = sourceName.Length > 0 ? sourceName[..1].ToUpperInvariant() : "?",
                        FontSize = 8.5,
                        FontWeight = FontWeights.Bold,
                        Foreground = Brushes.White,
                        HorizontalAlignment = HorizontalAlignment.Center,
                        VerticalAlignment = VerticalAlignment.Center
                    }
            };
            srcRow.Children.Add(badge);
            srcRow.Children.Add(new TextBlock
            {
                Text = sourceName,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 10.5,
                Foreground = V15WinColor.Brush(p.Muted),
                Margin = new Thickness(5, 0, 0, 0),
                VerticalAlignment = VerticalAlignment.Center,
                TextTrimming = TextTrimming.CharacterEllipsis
            });
            Grid.SetColumn(srcRow, 0);
            foot.Children.Add(srcRow);
        }

        if (item.Pinned)
        {
            var pin = new Image
            {
                Width = 11,
                Height = 11,
                Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Pin, p.Accent, 1.75),
                VerticalAlignment = VerticalAlignment.Center
            };
            Grid.SetColumn(pin, 1);
            foot.Children.Add(pin);
        }

        Grid.SetRow(foot, 2);
        root.Children.Add(foot);
        Child = root;

        MouseEnter += (_, _) => { _isHovered = true; UpdateBorderAndBg(); };
        MouseLeave += (_, _) => { _isHovered = false; UpdateBorderAndBg(); };
        MouseLeftButtonDown += (_, e) => { CardClicked?.Invoke(ItemId, Keyboard.Modifiers, e.ClickCount); e.Handled = true; };
        MouseRightButtonDown += (_, e) => { CardContextMenuRequested?.Invoke(ItemId, this); e.Handled = true; };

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

        if (identity.Family == V15WinContentFamily.Image)
        {
            var bmp = LumenPreviewCache.Shared.GetImage($"v15-thumb-{item.Id}") ?? item.DecodeThumbnailImage();
            if (bmp is not null)
            {
                LumenPreviewCache.Shared.StoreImage(bmp, $"v15-thumb-{item.Id}");
                return new Border
                {
                    CornerRadius = new CornerRadius(7),
                    ClipToBounds = true,
                    Background = V15WinColor.Brush(p.PreviewWellBg),
                    Child = new Image { Source = bmp, Stretch = Stretch.UniformToFill }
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

// MARK: - V15 Library History Pane (Section Head + List/Gallery Content)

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
    private readonly ScrollViewer _scrollViewer = new();
    private readonly StackPanel _listContainer = new();
    private readonly WrapPanel _galleryContainer = new();
    private readonly TextBlock _emptyText = new();

    private readonly Dictionary<string, FrameworkElement> _elementById = new(StringComparer.Ordinal);
    private List<LumenClipboardItem> _lastItems = new();
    private HashSet<string> _lastSelectedIds = new(StringComparer.Ordinal);
    private V15WinLibraryViewMode _viewMode = V15WinLibraryViewMode.List;
    private V15WinLibrarySortMode _sortMode = V15WinLibrarySortMode.Newest;
    private bool _isDark;
    private bool _showSource = true;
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

        // 2. Scrollable List / Gallery Host
        _listContainer.Orientation = Orientation.Vertical;
        _listContainer.Margin = new Thickness(8, 0, 8, 16);

        _galleryContainer.Orientation = Orientation.Horizontal;
        _galleryContainer.Margin = new Thickness(V15WinLibTokens.History.GalleryPaddingH, 0, 4, V15WinLibTokens.History.GalleryPaddingBottom);

        _emptyText.FontFamily = V15WinTokens.Typography.UiFont;
        _emptyText.FontSize = 13.0;
        _emptyText.HorizontalAlignment = HorizontalAlignment.Center;
        _emptyText.VerticalAlignment = VerticalAlignment.Center;
        _emptyText.Margin = new Thickness(24, 48, 24, 24);
        _emptyText.TextAlignment = TextAlignment.Center;
        _emptyText.Visibility = Visibility.Collapsed;

        var contentHost = new Grid();
        contentHost.Children.Add(_listContainer);
        contentHost.Children.Add(_galleryContainer);
        contentHost.Children.Add(_emptyText);

        _scrollViewer.VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        _scrollViewer.HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled;
        _scrollViewer.Background = Brushes.Transparent;
        _scrollViewer.BorderThickness = new Thickness(0);
        _scrollViewer.Content = contentHost;
        _scrollViewer.SizeChanged += (_, _) =>
        {
            if (_lastItems.Count > 0)
            {
                RebuildVisualItems();
            }
        };

        Grid.SetRow(_scrollViewer, 1);
        Children.Add(_scrollViewer);

        ApplyTheme(V15WinMotion.IsDarkTheme);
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
        _lastItems = items;
        _lastSelectedIds = new HashSet<string>(selectedIds, StringComparer.Ordinal);
        _viewMode = viewMode;
        _sortMode = sortMode;
        _isDark = isDark;
        _showSource = showSource;

        SetViewMode(viewMode);
        SetSortMode(sortMode);

        if (items.Count == 0)
        {
            _elementById.Clear();
            _listContainer.Children.Clear();
            _galleryContainer.Children.Clear();
            _listContainer.Visibility = Visibility.Collapsed;
            _galleryContainer.Visibility = Visibility.Collapsed;
            _emptyText.Text = string.IsNullOrEmpty(emptyMessage) ? "暂无匹配的剪贴板记录" : emptyMessage;
            _emptyText.Visibility = Visibility.Visible;
            return;
        }

        _emptyText.Visibility = Visibility.Collapsed;
        RebuildVisualItems();
    }

    public void ScrollToItem(string id)
    {
        if (_elementById.TryGetValue(id, out var elem))
        {
            elem.BringIntoView();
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

        if (_lastItems.Count > 0)
        {
            RebuildVisualItems();
        }
    }

    private void RebuildVisualItems()
    {
        _elementById.Clear();
        _listContainer.Children.Clear();
        _galleryContainer.Children.Clear();

        var p = V15WinLibTokens.Palette(_isDark);
        var viewportW = _scrollViewer.ActualWidth > 40 ? _scrollViewer.ActualWidth : 520.0;

        if (_viewMode == V15WinLibraryViewMode.List)
        {
            _listContainer.Visibility = Visibility.Visible;
            _galleryContainer.Visibility = Visibility.Collapsed;

            var narrow = viewportW < V15WinLibTokens.History.RowNarrowSourceCollapseWidth;
            var groupByDate = _sortMode != V15WinLibrarySortMode.TitleAsc;
            string? lastGroup = null;

            foreach (var item in _lastItems)
            {
                if (groupByDate)
                {
                    var group = item.IsToday ? "今天" : (item.IsYesterday ? "昨天" : "更早");
                    if (!string.Equals(group, lastGroup, StringComparison.Ordinal))
                    {
                        lastGroup = group;
                        _listContainer.Children.Add(new TextBlock
                        {
                            Text = group,
                            FontFamily = V15WinTokens.Typography.UiFont,
                            FontSize = V15WinLibTokens.History.GroupHeaderFontSize,
                            FontWeight = FontWeights.SemiBold,
                            Foreground = V15WinColor.Brush(p.Muted),
                            Margin = new Thickness(9, _listContainer.Children.Count == 0 ? 2 : 12, 9, 4)
                        });
                    }
                }

                var row = new V15WinLibraryListRow();
                row.Bind(item, _lastSelectedIds.Contains(item.Id), _isDark, _showSource, narrow);
                row.RowClicked += (id, mods, clicks) => ItemClicked?.Invoke(id, mods, clicks);
                row.RowContextMenuRequested += (id, target) => ItemContextMenuRequested?.Invoke(id, target);
                _listContainer.Children.Add(row);
                _elementById[item.Id] = row;
            }
        }
        else
        {
            _listContainer.Visibility = Visibility.Collapsed;
            _galleryContainer.Visibility = Visibility.Visible;

            var usableW = Math.Max(180.0, viewportW - V15WinLibTokens.History.GalleryPaddingH * 2 - 14);
            var gap = V15WinLibTokens.History.GalleryGap;
            var cols = Math.Max(1, (int)Math.Floor((usableW + gap) / (V15WinLibTokens.History.GalleryMinCardWidth + gap)));
            var cardW = Math.Max(148.0, Math.Floor((usableW - (cols - 1) * gap) / cols));

            foreach (var item in _lastItems)
            {
                var card = new V15WinLibraryGalleryCard(item, cardW, _lastSelectedIds.Contains(item.Id), _isDark, _showSource);
                card.CardClicked += (id, mods, clicks) => ItemClicked?.Invoke(id, mods, clicks);
                card.CardContextMenuRequested += (id, target) => ItemContextMenuRequested?.Invoke(id, target);
                _galleryContainer.Children.Add(card);
                _elementById[item.Id] = card;
            }
        }
    }
}
