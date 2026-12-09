using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;

namespace AihLumenClipboard.V15;

// MARK: - V15 Compact Right-Aligned Copy Button (.v11-copy: min 88, max 112, height 34, radius 9)

public sealed class V15WinInspectorCopyButton : Border
{
    private enum FeedbackState { Idle, Success, Failure }

    private readonly Image _icon = new();
    private readonly TextBlock _label = new();
    private readonly DispatcherTimer _resetTimer = new();

    private FeedbackState _feedback = FeedbackState.Idle;
    private bool _isHovered;
    private bool _isPressed;
    private bool _isEnabledState = true;

    public event Action? Clicked;

    public V15WinInspectorCopyButton()
    {
        MinWidth = V15WinLibTokens.Inspector.CopyMinWidth;
        MaxWidth = V15WinLibTokens.Inspector.CopyMaxWidth;
        Height = V15WinLibTokens.Inspector.CopyHeight;
        CornerRadius = new CornerRadius(V15WinLibTokens.Inspector.CopyCornerRadius);
        Padding = new Thickness(V15WinLibTokens.Inspector.CopyPaddingH, 0, V15WinLibTokens.Inspector.CopyPaddingH, 0);
        BorderThickness = new Thickness(1);
        BorderBrush = V15WinColor.Brush(V15WinColor.Hex("#ffffff20"));
        Cursor = Cursors.Hand;
        Focusable = true;
        FocusVisualStyle = null;
        AutomationProperties.SetName(this, "复制当前记录 (Enter)");

        var row = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Center
        };
        _icon.Width = V15WinLibTokens.Inspector.CopyGlyphSize;
        _icon.Height = V15WinLibTokens.Inspector.CopyGlyphSize;
        _icon.VerticalAlignment = VerticalAlignment.Center;
        _icon.Margin = new Thickness(0, 0, V15WinLibTokens.Inspector.CopyGap, 0);
        row.Children.Add(_icon);

        _label.Text = "复制";
        _label.FontFamily = V15WinTokens.Typography.UiFont;
        _label.FontSize = V15WinLibTokens.Inspector.CopyFontSize;
        _label.FontWeight = FontWeights.Medium;
        _label.Foreground = Brushes.White;
        _label.VerticalAlignment = VerticalAlignment.Center;
        row.Children.Add(_label);

        Child = row;

        _resetTimer.Interval = TimeSpan.FromMilliseconds(V15WinLibTokens.Inspector.CopyFeedbackResetDelayMs);
        _resetTimer.Tick += (_, _) =>
        {
            _resetTimer.Stop();
            _feedback = FeedbackState.Idle;
            _label.Text = "复制";
            UpdateVisual();
        };

        MouseEnter += (_, _) => { _isHovered = true; UpdateVisual(); };
        MouseLeave += (_, _) => { _isHovered = false; _isPressed = false; UpdateVisual(); };
        MouseLeftButtonDown += (_, e) => { if (!_isEnabledState) return; _isPressed = true; UpdateVisual(); e.Handled = true; };
        MouseLeftButtonUp += (_, e) =>
        {
            if (!_isPressed) return;
            _isPressed = false;
            UpdateVisual();
            if (_isEnabledState) Clicked?.Invoke();
            e.Handled = true;
        };
        KeyDown += (_, e) =>
        {
            if (_isEnabledState && (e.Key == Key.Enter || e.Key == Key.Space))
            {
                Clicked?.Invoke();
                e.Handled = true;
            }
        };

        Unloaded += (_, _) => _resetTimer.Stop();
        UpdateVisual();
    }

    public void SetEnabledState(bool enabled)
    {
        _isEnabledState = enabled;
        IsHitTestVisible = enabled;
        Opacity = enabled ? 1.0 : 0.45;
    }

    public void ShowSuccess()
    {
        _resetTimer.Stop();
        _feedback = FeedbackState.Success;
        _label.Text = "已复制";
        UpdateVisual();
        _resetTimer.Start();
    }

    public void ShowFailure()
    {
        _resetTimer.Stop();
        _feedback = FeedbackState.Failure;
        _label.Text = "复制失败";
        UpdateVisual();
        _resetTimer.Start();
    }

    public void ResetImmediate()
    {
        _resetTimer.Stop();
        _feedback = FeedbackState.Idle;
        _label.Text = "复制";
        UpdateVisual();
    }

    private void UpdateVisual()
    {
        switch (_feedback)
        {
            case FeedbackState.Success:
                Background = V15WinColor.Brush(V15WinLibTokens.Inspector.CopySuccessBg);
                _icon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Check, Colors.White, 1.9);
                break;
            case FeedbackState.Failure:
                Background = V15WinColor.Brush(V15WinLibTokens.Inspector.CopyErrorBg);
                _icon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.CloseX, Colors.White, 1.9);
                break;
            default:
                Background = V15WinColor.CreateLinearGradient(
                    180.0,
                    _isHovered ? V15WinLibTokens.Inspector.CopyHoverGradStart : V15WinLibTokens.Inspector.CopyGradStart,
                    _isHovered ? V15WinLibTokens.Inspector.CopyHoverGradEnd : V15WinLibTokens.Inspector.CopyGradEnd);
                _icon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Copy, Colors.White, 1.65);
                break;
        }
        BorderBrush = V15WinColor.Brush(_isHovered ? V15WinColor.Hex("#ffffff38") : V15WinColor.Hex("#ffffff22"));
    }
}

// MARK: - V15 Native Library Inspector Pane (.inspector, clamp(330, 48%, 620), zero card chrome)

public sealed class V15WinLibraryInspectorView : Border
{
    private readonly Grid _innerHost = new();
    private readonly TranslateTransform _collapseShift = new();

    // Single-item pane
    private readonly Grid _singlePane = new();
    private readonly Image _toolbarTypeIcon = new();
    private readonly TextBlock _toolbarTypeLabel = new();
    private readonly V15WinLibraryIconButton _pinBtn;
    private readonly V15WinLibraryIconButton _editBtn;
    private readonly V15WinLibraryIconButton _previewBtn;
    private readonly V15WinLibraryIconButton _deleteBtn;

    private readonly ScrollViewer _detailScroll = new();
    private readonly StackPanel _detailStack = new();
    private readonly Border _heroWell = new();
    private readonly TextBlock _captionTitle = new();
    private readonly Border _metaDivider = new();
    private readonly Grid _metaGrid = new();

    // Inline editor inside heroWell
    private readonly Grid _editContainer = new();
    private readonly TextBox _editTextBox = new();
    private readonly Border _editSaveBtn = new();
    private readonly Border _editCancelBtn = new();

    // Bottom copy action bar
    private readonly Border _bottomBar = new();
    private readonly Border _enterKeycap = new();
    private readonly TextBlock _enterKeycapText = new();
    private readonly TextBlock _enterHintText = new();
    public V15WinInspectorCopyButton CopyButton { get; } = new();

    // Multi-select batch pane
    private readonly StackPanel _batchPane = new();
    private readonly Image _batchIcon = new();
    private readonly TextBlock _batchTitle = new();
    private readonly TextBlock _batchSub = new();
    private readonly WrapPanel _batchActions = new();

    // Empty state pane
    private readonly StackPanel _emptyPane = new();
    private readonly Image _emptyIcon = new();
    private readonly TextBlock _emptyText = new();

    private List<LumenClipboardItem> _selectedItems = new();
    private LumenClipboardItem? _activeItem;
    private bool _isDark;
    private bool _showSource = true;
    private bool _isEditing;
    private int _asyncLoadToken;

    public bool IsInlineEditing => _isEditing;

    public event Action<LumenClipboardItem>? CopyRequested;
    public event Action<string>? CopyRawTextRequested;
    public event Action<IReadOnlyList<LumenClipboardItem>>? PinToggleRequested;
    public event Action<IReadOnlyList<LumenClipboardItem>>? DeleteRequested;
    public event Action<IReadOnlyList<LumenClipboardItem>>? PreviewRequested;
    public event Action<IReadOnlyList<LumenClipboardItem>>? BatchCopyRequested;
    public event Action<string, string>? SaveEditedTextRequested;

    public V15WinLibraryInspectorView()
    {
        ClipToBounds = true;
        BorderThickness = new Thickness(0);

        _innerHost.RenderTransform = _collapseShift;

        // 1. Single-item layout
        _singlePane.RowDefinitions.Add(new RowDefinition { Height = new GridLength(V15WinLibTokens.Inspector.ToolbarHeight) });
        _singlePane.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _singlePane.RowDefinitions.Add(new RowDefinition { Height = new GridLength(V15WinLibTokens.Inspector.BottomBarHeight) });

        // 1a. 48 DIP Detail Toolbar
        var toolbar = new Grid
        {
            Margin = new Thickness(V15WinLibTokens.Inspector.ToolbarPaddingH, 0, V15WinLibTokens.Inspector.ToolbarPaddingH, 0)
        };
        toolbar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        toolbar.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(8) });
        toolbar.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        toolbar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });

        _toolbarTypeIcon.Width = V15WinLibTokens.Inspector.ToolbarTypeGlyphSize;
        _toolbarTypeIcon.Height = V15WinLibTokens.Inspector.ToolbarTypeGlyphSize;
        _toolbarTypeIcon.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(_toolbarTypeIcon, 0);
        toolbar.Children.Add(_toolbarTypeIcon);

        _toolbarTypeLabel.FontFamily = V15WinTokens.Typography.UiFont;
        _toolbarTypeLabel.FontSize = V15WinLibTokens.Inspector.ToolbarTypeFontSize;
        _toolbarTypeLabel.FontWeight = FontWeights.SemiBold;
        _toolbarTypeLabel.VerticalAlignment = VerticalAlignment.Center;
        _toolbarTypeLabel.TextTrimming = TextTrimming.CharacterEllipsis;
        Grid.SetColumn(_toolbarTypeLabel, 2);
        toolbar.Children.Add(_toolbarTypeLabel);

        _pinBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Pin, "固定 / 取消固定", V15WinLibTokens.Inspector.ToolbarButtonSize, V15WinLibTokens.Inspector.ToolbarGlyphSize, V15WinLibTokens.Inspector.ToolbarButtonRadius);
        _pinBtn.Clicked += () => { if (_activeItem is not null) PinToggleRequested?.Invoke(new[] { _activeItem }); };

        _editBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Edit, "编辑文本", V15WinLibTokens.Inspector.ToolbarButtonSize, V15WinLibTokens.Inspector.ToolbarGlyphSize, V15WinLibTokens.Inspector.ToolbarButtonRadius);
        _editBtn.Margin = new Thickness(V15WinLibTokens.Inspector.ToolbarGap, 0, 0, 0);
        _editBtn.Clicked += () =>
        {
            if (_isEditing) CancelInlineEdit();
            else BeginInlineEdit();
        };

        _previewBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Expand, "完整预览 (Space)", V15WinLibTokens.Inspector.ToolbarButtonSize, V15WinLibTokens.Inspector.ToolbarGlyphSize, V15WinLibTokens.Inspector.ToolbarButtonRadius);
        _previewBtn.Margin = new Thickness(V15WinLibTokens.Inspector.ToolbarGap, 0, 0, 0);
        _previewBtn.Clicked += () => { if (_activeItem is not null) PreviewRequested?.Invoke(new[] { _activeItem }); };

        _deleteBtn = new V15WinLibraryIconButton(V15WinActionGlyph.Trash, "移除记录 (Delete)", V15WinLibTokens.Inspector.ToolbarButtonSize, V15WinLibTokens.Inspector.ToolbarGlyphSize, V15WinLibTokens.Inspector.ToolbarButtonRadius, isDanger: true);
        _deleteBtn.Margin = new Thickness(V15WinLibTokens.Inspector.ToolbarGap, 0, 0, 0);
        _deleteBtn.Clicked += () => { if (_activeItem is not null) DeleteRequested?.Invoke(new[] { _activeItem }); };

        var toolActions = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        toolActions.Children.Add(_pinBtn);
        toolActions.Children.Add(_editBtn);
        toolActions.Children.Add(_previewBtn);
        toolActions.Children.Add(_deleteBtn);
        Grid.SetColumn(toolActions, 3);
        toolbar.Children.Add(toolActions);

        Grid.SetRow(toolbar, 0);
        _singlePane.Children.Add(toolbar);

        // 1b. Scrollable Hero Preview + Caption + Metadata
        _heroWell.CornerRadius = new CornerRadius(V15WinLibTokens.Inspector.HeroCornerRadius);
        _heroWell.BorderThickness = new Thickness(1);
        _heroWell.MinHeight = V15WinLibTokens.Inspector.HeroMinHeight;
        _heroWell.Margin = new Thickness(16, 4, 16, 0);
        _heroWell.Padding = new Thickness(18);
        _heroWell.ClipToBounds = true;

        BuildInlineEditor();

        _captionTitle.FontFamily = V15WinTokens.Typography.DisplayFont;
        _captionTitle.FontSize = 15.5;
        _captionTitle.FontWeight = FontWeights.SemiBold;
        _captionTitle.TextWrapping = TextWrapping.Wrap;
        _captionTitle.Margin = new Thickness(18, 14, 18, 0);

        _metaDivider.Height = 1;
        _metaDivider.Margin = new Thickness(18, 14, 18, 12);

        _metaGrid.Margin = new Thickness(18, 0, 18, 16);
        _metaGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        _metaGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        _detailStack.Orientation = Orientation.Vertical;
        _detailStack.Children.Add(_heroWell);
        _detailStack.Children.Add(_captionTitle);
        _detailStack.Children.Add(_metaDivider);
        _detailStack.Children.Add(_metaGrid);

        _detailScroll.VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        _detailScroll.HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled;
        _detailScroll.Background = Brushes.Transparent;
        _detailScroll.BorderThickness = new Thickness(0);
        _detailScroll.Content = _detailStack;
        Grid.SetRow(_detailScroll, 1);
        _singlePane.Children.Add(_detailScroll);

        // 1c. Compact Right-Aligned Bottom Bar (Enter hint + 88..112×34 Copy button)
        _bottomBar.BorderThickness = new Thickness(0, 1, 0, 0);
        _bottomBar.Padding = new Thickness(18, 0, 18, 0);

        var bottomRow = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Right,
            VerticalAlignment = VerticalAlignment.Center
        };
        _enterKeycapText.Text = "Enter";
        _enterKeycapText.FontFamily = V15WinTokens.Typography.UiFont;
        _enterKeycapText.FontSize = 10.5;
        _enterKeycap.CornerRadius = new CornerRadius(5);
        _enterKeycap.BorderThickness = new Thickness(1);
        _enterKeycap.Padding = new Thickness(6, 2, 6, 2);
        _enterKeycap.VerticalAlignment = VerticalAlignment.Center;
        _enterKeycap.Child = _enterKeycapText;
        bottomRow.Children.Add(_enterKeycap);

        _enterHintText.Text = "复制";
        _enterHintText.FontFamily = V15WinTokens.Typography.UiFont;
        _enterHintText.FontSize = 11.0;
        _enterHintText.Margin = new Thickness(6, 0, 12, 0);
        _enterHintText.VerticalAlignment = VerticalAlignment.Center;
        bottomRow.Children.Add(_enterHintText);

        CopyButton.Clicked += () => { if (_activeItem is not null) CopyRequested?.Invoke(_activeItem); };
        bottomRow.Children.Add(CopyButton);

        _bottomBar.Child = bottomRow;
        Grid.SetRow(_bottomBar, 2);
        _singlePane.Children.Add(_bottomBar);

        // 2. Multi-select batch pane
        _batchPane.Orientation = Orientation.Vertical;
        _batchPane.HorizontalAlignment = HorizontalAlignment.Center;
        _batchPane.VerticalAlignment = VerticalAlignment.Center;
        _batchPane.Margin = new Thickness(24);
        _batchPane.Visibility = Visibility.Collapsed;

        _batchIcon.Width = 52;
        _batchIcon.Height = 52;
        _batchIcon.HorizontalAlignment = HorizontalAlignment.Center;
        _batchPane.Children.Add(_batchIcon);

        _batchTitle.FontFamily = V15WinTokens.Typography.DisplayFont;
        _batchTitle.FontSize = 21;
        _batchTitle.FontWeight = FontWeights.SemiBold;
        _batchTitle.HorizontalAlignment = HorizontalAlignment.Center;
        _batchTitle.Margin = new Thickness(0, 14, 0, 4);
        _batchPane.Children.Add(_batchTitle);

        _batchSub.FontFamily = V15WinTokens.Typography.UiFont;
        _batchSub.FontSize = 12;
        _batchSub.HorizontalAlignment = HorizontalAlignment.Center;
        _batchSub.TextAlignment = TextAlignment.Center;
        _batchSub.Margin = new Thickness(0, 0, 0, 18);
        _batchPane.Children.Add(_batchSub);

        _batchActions.Orientation = Orientation.Horizontal;
        _batchActions.HorizontalAlignment = HorizontalAlignment.Center;
        _batchPane.Children.Add(_batchActions);

        // 3. Empty state pane
        _emptyPane.Orientation = Orientation.Vertical;
        _emptyPane.HorizontalAlignment = HorizontalAlignment.Center;
        _emptyPane.VerticalAlignment = VerticalAlignment.Center;
        _emptyPane.Margin = new Thickness(24);
        _emptyPane.Visibility = Visibility.Visible;

        _emptyIcon.Width = 44;
        _emptyIcon.Height = 44;
        _emptyIcon.HorizontalAlignment = HorizontalAlignment.Center;
        _emptyIcon.Opacity = 0.45;
        _emptyPane.Children.Add(_emptyIcon);

        _emptyText.Text = "选择一条记录以查看详情";
        _emptyText.FontFamily = V15WinTokens.Typography.UiFont;
        _emptyText.FontSize = 13;
        _emptyText.HorizontalAlignment = HorizontalAlignment.Center;
        _emptyText.Margin = new Thickness(0, 12, 0, 0);
        _emptyPane.Children.Add(_emptyText);

        _singlePane.Visibility = Visibility.Collapsed;

        _innerHost.Children.Add(_singlePane);
        _innerHost.Children.Add(_batchPane);
        _innerHost.Children.Add(_emptyPane);
        Child = _innerHost;

        ApplyTheme(V15WinMotion.IsDarkTheme);
    }

    private void BuildInlineEditor()
    {
        _editContainer.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        _editContainer.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });

        _editTextBox.AcceptsReturn = true;
        _editTextBox.AcceptsTab = true;
        _editTextBox.TextWrapping = TextWrapping.Wrap;
        _editTextBox.VerticalScrollBarVisibility = ScrollBarVisibility.Auto;
        _editTextBox.MinHeight = 170;
        _editTextBox.MaxHeight = 320;
        _editTextBox.Padding = new Thickness(10);
        _editTextBox.BorderThickness = new Thickness(1);
        _editTextBox.FontSize = 13.0;
        _editTextBox.PreviewKeyDown += (_, e) =>
        {
            if (e.Key == Key.Escape)
            {
                CancelInlineEdit();
                e.Handled = true;
            }
            else if (e.Key == Key.Enter && (Keyboard.Modifiers & ModifierKeys.Control) != 0)
            {
                CommitInlineEdit();
                e.Handled = true;
            }
        };
        Grid.SetRow(_editTextBox, 0);
        _editContainer.Children.Add(_editTextBox);

        var bar = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            HorizontalAlignment = HorizontalAlignment.Right,
            Margin = new Thickness(0, 10, 0, 0)
        };

        _editCancelBtn.CornerRadius = new CornerRadius(7);
        _editCancelBtn.BorderThickness = new Thickness(1);
        _editCancelBtn.Padding = new Thickness(12, 6, 12, 6);
        _editCancelBtn.Margin = new Thickness(0, 0, 8, 0);
        _editCancelBtn.Cursor = Cursors.Hand;
        _editCancelBtn.Child = new TextBlock
        {
            Text = "取消 (Esc)",
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 11.5
        };
        _editCancelBtn.MouseLeftButtonUp += (_, e) => { CancelInlineEdit(); e.Handled = true; };
        bar.Children.Add(_editCancelBtn);

        _editSaveBtn.CornerRadius = new CornerRadius(7);
        _editSaveBtn.Background = V15WinColor.Brush(V15WinLibTokens.Toolbar.PrimaryBg);
        _editSaveBtn.Padding = new Thickness(14, 6, 14, 6);
        _editSaveBtn.Cursor = Cursors.Hand;
        _editSaveBtn.Child = new TextBlock
        {
            Text = "保存 (Ctrl+↵)",
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 11.5,
            FontWeight = FontWeights.SemiBold,
            Foreground = Brushes.White
        };
        _editSaveBtn.MouseLeftButtonUp += (_, e) => { CommitInlineEdit(); e.Handled = true; };
        bar.Children.Add(_editSaveBtn);

        Grid.SetRow(bar, 1);
        _editContainer.Children.Add(bar);
    }

    public void LockInnerWidth(double? fixedWidth)
    {
        if (fixedWidth.HasValue && fixedWidth.Value > 10)
        {
            _innerHost.Width = fixedWidth.Value;
            _innerHost.HorizontalAlignment = HorizontalAlignment.Left;
        }
        else
        {
            _innerHost.Width = double.NaN;
            _innerHost.HorizontalAlignment = HorizontalAlignment.Stretch;
        }
    }

    public void SetCollapsePresentation(double progress)
    {
        var clamped = Math.Clamp(progress, 0.0, 1.0);
        _innerHost.Opacity = clamped;
        _collapseShift.X = (1.0 - clamped) * V15WinLibTokens.Layout.PaneCollapseShiftX;
        IsHitTestVisible = clamped >= 0.02;
    }

    public void UpdateSelection(IReadOnlyList<LumenClipboardItem> selected, bool isDark, bool showSource)
    {
        _isDark = isDark;
        _showSource = showSource;
        _selectedItems = selected.ToList();
        var prevId = _activeItem?.Id;

        if (_selectedItems.Count == 0)
        {
            _isEditing = false;
            _activeItem = null;
            _singlePane.Visibility = Visibility.Collapsed;
            _batchPane.Visibility = Visibility.Collapsed;
            _emptyPane.Visibility = Visibility.Visible;
            return;
        }

        if (_selectedItems.Count > 1)
        {
            _isEditing = false;
            _activeItem = null;
            _singlePane.Visibility = Visibility.Collapsed;
            _emptyPane.Visibility = Visibility.Collapsed;
            _batchPane.Visibility = Visibility.Visible;
            RenderBatchSummary();
            return;
        }

        var item = _selectedItems[0];
        if (!string.Equals(prevId, item.Id, StringComparison.Ordinal))
        {
            _isEditing = false;
            CopyButton.ResetImmediate();
        }
        _activeItem = item;
        _emptyPane.Visibility = Visibility.Collapsed;
        _batchPane.Visibility = Visibility.Collapsed;
        _singlePane.Visibility = Visibility.Visible;

        RenderSingleItem(item);

        // Hydrate full text asynchronously when truncated
        if (item.TextTruncated == true && string.IsNullOrEmpty(item.Text))
        {
            var token = ++_asyncLoadToken;
            var id = item.Id;
            _ = HydrateTextAsync(id, token);
        }
    }

    public void BeginInlineEdit()
    {
        if (_activeItem is null) return;
        if (_activeItem.Kind is not ("text" or "link")) return;
        _isEditing = true;
        _editBtn.SetActive(true);
        var identity = _activeItem.GetV15Identity();
        _editTextBox.FontFamily = identity.Family == V15WinContentFamily.Code
            ? V15WinTokens.Typography.MonoFont
            : V15WinTokens.Typography.UiFont;
        _editTextBox.Text = _activeItem.EffectiveText;
        ApplyEditColors();
        _heroWell.Child = _editContainer;
        _editTextBox.Focus();
        _editTextBox.CaretIndex = _editTextBox.Text.Length;
    }

    public void CancelInlineEdit()
    {
        if (!_isEditing) return;
        _isEditing = false;
        _editBtn.SetActive(false);
        if (_activeItem is not null)
        {
            RenderHeroContent(_activeItem);
        }
    }

    private void CommitInlineEdit()
    {
        if (!_isEditing || _activeItem is null) return;
        var nextText = _editTextBox.Text ?? string.Empty;
        if (string.IsNullOrWhiteSpace(nextText)) return;
        var id = _activeItem.Id;
        _isEditing = false;
        _editBtn.SetActive(false);
        SaveEditedTextRequested?.Invoke(id, nextText);
    }

    public void ApplyTheme(bool isDark)
    {
        _isDark = isDark;
        var p = V15WinLibTokens.Palette(isDark);

        Background = V15WinColor.Brush(p.Bg);
        _toolbarTypeLabel.Foreground = V15WinColor.Brush(p.Ink);
        _pinBtn.ApplyTheme(isDark);
        _editBtn.ApplyTheme(isDark);
        _previewBtn.ApplyTheme(isDark);
        _deleteBtn.ApplyTheme(isDark);

        _heroWell.Background = V15WinColor.Brush(p.PreviewWellBg);
        _heroWell.BorderBrush = V15WinColor.Brush(p.Line);
        _captionTitle.Foreground = V15WinColor.Brush(p.Ink);
        _metaDivider.Background = V15WinColor.Brush(p.Line);

        _bottomBar.Background = V15WinColor.Brush(p.Bg);
        _bottomBar.BorderBrush = V15WinColor.Brush(p.Line);
        _enterKeycap.BorderBrush = V15WinColor.Brush(p.Line);
        _enterKeycapText.Foreground = V15WinColor.Brush(p.SecondaryText);
        _enterHintText.Foreground = V15WinColor.Brush(p.SecondaryText);

        _batchIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Grid, p.Accent, 1.3);
        _batchTitle.Foreground = V15WinColor.Brush(p.Ink);
        _batchSub.Foreground = V15WinColor.Brush(p.Muted);

        _emptyIcon.Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.Logo, p.Muted, 1.4);
        _emptyText.Foreground = V15WinColor.Brush(p.Muted);

        ApplyEditColors();

        if (_activeItem is not null) RenderSingleItem(_activeItem);
        else if (_selectedItems.Count > 1) RenderBatchSummary();
    }

    private void ApplyEditColors()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _editTextBox.Background = V15WinColor.Brush(p.Bg);
        _editTextBox.Foreground = V15WinColor.Brush(p.Ink);
        _editTextBox.CaretBrush = V15WinColor.Brush(p.Accent);
        _editTextBox.BorderBrush = V15WinColor.Brush(p.Accent);
        _editCancelBtn.Background = Brushes.Transparent;
        _editCancelBtn.BorderBrush = V15WinColor.Brush(p.Line);
        if (_editCancelBtn.Child is TextBlock tb) tb.Foreground = V15WinColor.Brush(p.Ink);
    }

    private void RenderSingleItem(LumenClipboardItem item)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        var identity = item.GetV15Identity();
        var sourceName = V15WinSourceAttribution.GetDisplayName(item);

        // Top detail toolbar shows semantic glyph + "内容预览" so the type text is never duplicated with metadata.
        _toolbarTypeIcon.Source = V15WinGlyphs.IdentityImage(identity, _isDark);
        _toolbarTypeLabel.Text = "内容预览";
        _pinBtn.SetActive(item.Pinned);
        var canEdit = item.Kind is "text" or "link";
        _editBtn.Visibility = canEdit ? Visibility.Visible : Visibility.Collapsed;
        _editBtn.SetActive(_isEditing);

        if (!_isEditing)
        {
            RenderHeroContent(item);
        }

        // Single h heading: only display when the hero stage itself does not already render the same title/text verbatim.
        var heroAlreadyDisplaysTitle =
            (identity.Family == V15WinContentFamily.Text && item.SafeFiles.Count == 0)
            || identity.Family == V15WinContentFamily.Link
            || identity.Family == V15WinContentFamily.Color;
        if (heroAlreadyDisplaysTitle)
        {
            _captionTitle.Visibility = Visibility.Collapsed;
        }
        else
        {
            _captionTitle.Text = item.DisplayTitle;
            _captionTitle.Visibility = Visibility.Visible;
        }

        // Compact 2-column metadata grid in V15 order: 类型 / 来源应用 / 时间 / 大小 / 字符数 (or 文件数 / 尺寸)
        _metaGrid.Children.Clear();
        _metaGrid.RowDefinitions.Clear();
        var metaEntries = new List<(string Key, string Value)>
        {
            ("类型", identity.DisplayName)
        };
        if (_showSource)
        {
            metaEntries.Add(("来源应用", sourceName));
        }
        metaEntries.Add(("时间", item.LocalTimestamp.ToString("yyyy-MM-dd HH:mm", CultureInfo.InvariantCulture)));
        metaEntries.Add(("大小", string.IsNullOrEmpty(item.FormattedSize) ? "未知" : item.FormattedSize));
        if (item.SafeFiles.Count > 0)
        {
            metaEntries.Add(("文件数", $"{item.SafeFiles.Count} 项"));
        }
        else if (identity.Family == V15WinContentFamily.Image && item.Width > 0 && item.Height > 0)
        {
            metaEntries.Add(("尺寸", $"{item.Width} × {item.Height}"));
        }
        else if (!string.IsNullOrEmpty(item.EffectiveText))
        {
            metaEntries.Add(("字符数", $"{item.EffectiveText.Length} 字符"));
        }

        var rows = (metaEntries.Count + 1) / 2;
        for (var r = 0; r < rows; r++)
        {
            _metaGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        }
        for (var i = 0; i < metaEntries.Count; i++)
        {
            var (k, v) = metaEntries[i];
            var cell = new StackPanel
            {
                Orientation = Orientation.Vertical,
                Margin = new Thickness(0, 0, 12, 8)
            };
            cell.Children.Add(new TextBlock
            {
                Text = k,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 10.5,
                Foreground = V15WinColor.Brush(p.Muted)
            });
            var valTb = new TextBlock
            {
                Text = v,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 12.0,
                FontWeight = FontWeights.Medium,
                Foreground = V15WinColor.Brush(p.Ink),
                Margin = new Thickness(0, 2, 0, 0),
                TextWrapping = TextWrapping.Wrap
            };
            Typography.SetNumeralAlignment(valTb, FontNumeralAlignment.Tabular);
            cell.Children.Add(valTb);
            Grid.SetRow(cell, i / 2);
            Grid.SetColumn(cell, i % 2);
            _metaGrid.Children.Add(cell);
        }
    }

    private void RenderHeroContent(LumenClipboardItem item)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        var identity = item.GetV15Identity();
        _heroWell.Padding = new Thickness(18);
        _heroWell.Background = V15WinColor.Brush(p.PreviewWellBg);

        if (identity.Family == V15WinContentFamily.Color && V15WinColor.TryParseAnyColor(item.EffectiveText, out var swatch))
        {
            _heroWell.Child = BuildColorHero(swatch, item.EffectiveText.Trim(), p);
            return;
        }

        if (identity.Family == V15WinContentFamily.Image)
        {
            _heroWell.Child = BuildImageHero(item, identity, p);
            return;
        }

        if (identity.Family == V15WinContentFamily.Code)
        {
            _heroWell.Padding = new Thickness(0);
            _heroWell.Background = V15WinColor.Brush(p.CodeWellBg);
            _heroWell.Child = BuildCodeHero(item, identity, p);
            return;
        }

        if (identity.Family == V15WinContentFamily.Link)
        {
            _heroWell.Child = BuildLinkHero(item, p);
            return;
        }

        if (item.SafeFiles.Count > 0)
        {
            _heroWell.Child = BuildFilesHero(item, identity, p);
            return;
        }

        // Selectable plain text preview
        var textBox = new TextBox
        {
            Text = item.EffectiveText,
            IsReadOnly = true,
            BorderThickness = new Thickness(0),
            Background = Brushes.Transparent,
            Foreground = V15WinColor.Brush(p.Ink),
            FontFamily = V15WinTokens.Typography.UiFont,
            FontSize = 14.5,
            TextWrapping = TextWrapping.Wrap,
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            MaxHeight = 320
        };
        _heroWell.Child = textBox;
    }

    private UIElement BuildColorHero(Color swatch, string rawText, V15WinLibPalette p)
    {
        var stack = new StackPanel { Orientation = Orientation.Vertical };
        var lum = V15WinColor.RelativeLuminance(swatch);
        var onSwatch = lum > 0.52 ? Color.FromRgb(25, 36, 56) : Colors.White;
        var hex = $"#{swatch.R:X2}{swatch.G:X2}{swatch.B:X2}";
        var rgb = $"rgb({swatch.R}, {swatch.G}, {swatch.B})";
        var hsl = FormatHsl(swatch);

        var sample = new Border
        {
            Height = 136,
            CornerRadius = new CornerRadius(11),
            Background = V15WinColor.Brush(swatch),
            Padding = new Thickness(16),
            Child = new TextBlock
            {
                Text = rawText,
                FontFamily = V15WinTokens.Typography.MonoFont,
                FontSize = 20,
                FontWeight = FontWeights.SemiBold,
                Foreground = V15WinColor.Brush(onSwatch),
                VerticalAlignment = VerticalAlignment.Bottom
            }
        };
        stack.Children.Add(sample);

        var chips = new WrapPanel { Orientation = Orientation.Horizontal, Margin = new Thickness(0, 12, 0, 0) };
        foreach (var (lbl, val) in new[] { ("HEX", hex), ("RGB", rgb), ("HSL", hsl) })
        {
            var chip = new Border
            {
                CornerRadius = new CornerRadius(8),
                BorderThickness = new Thickness(1),
                BorderBrush = V15WinColor.Brush(p.Line),
                Background = V15WinColor.Brush(p.Bg),
                Padding = new Thickness(10, 6, 10, 6),
                Margin = new Thickness(0, 0, 8, 6),
                Cursor = Cursors.Hand,
                ToolTip = $"点击复制 {val}"
            };
            var cs = new StackPanel { Orientation = Orientation.Vertical };
            cs.Children.Add(new TextBlock { Text = lbl, FontSize = 9.5, Foreground = V15WinColor.Brush(p.Muted), FontFamily = V15WinTokens.Typography.UiFont });
            cs.Children.Add(new TextBlock { Text = val, FontSize = 11.5, Foreground = V15WinColor.Brush(p.Ink), FontFamily = V15WinTokens.Typography.MonoFont, Margin = new Thickness(0, 2, 0, 0) });
            chip.Child = cs;
            var capturedVal = val;
            chip.MouseLeftButtonUp += (_, e) => { CopyRawTextRequested?.Invoke(capturedVal); e.Handled = true; };
            chips.Children.Add(chip);
        }
        stack.Children.Add(chips);
        return stack;
    }

    private UIElement BuildImageHero(LumenClipboardItem item, V15WinContentIdentity identity, V15WinLibPalette p)
    {
        var host = new Grid();
        var img = new Image
        {
            MaxHeight = 290,
            Stretch = Stretch.Uniform,
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Center
        };
        RenderOptions.SetBitmapScalingMode(img, BitmapScalingMode.HighQuality);

        var fullKey = $"v15-full-img-{item.Id}";
        if (LumenPreviewCache.Shared.GetImage(fullKey) is { } fullBmp)
        {
            img.Source = fullBmp;
            return img;
        }

        if (item.DecodeThumbnailImage() is { } thumb)
        {
            img.Source = thumb;
        }
        else if (item.PrimaryFilePath is { } path && File.Exists(path) && LumenFormatters.DecodeBitmapImageFromFile(path, 960) is { } fileBmp)
        {
            LumenPreviewCache.Shared.StoreImage(fileBmp, fullKey);
            img.Source = fileBmp;
            return img;
        }

        var fallback = new StackPanel
        {
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Center,
            Visibility = img.Source is null ? Visibility.Visible : Visibility.Collapsed
        };
        fallback.Children.Add(new Image { Width = 44, Height = 44, Source = V15WinGlyphs.IdentityImage(identity, _isDark) });
        fallback.Children.Add(new TextBlock
        {
            Text = "加载图片中…",
            FontSize = 12,
            Foreground = V15WinColor.Brush(p.Muted),
            Margin = new Thickness(0, 8, 0, 0),
            HorizontalAlignment = HorizontalAlignment.Center
        });
        img.Visibility = img.Source is null ? Visibility.Collapsed : Visibility.Visible;

        host.Children.Add(fallback);
        host.Children.Add(img);

        if (LumenClipboardStore.Shared.IsConfigured)
        {
            var token = ++_asyncLoadToken;
            var targetId = item.Id;
            _ = FetchFullImageAsync(targetId, fullKey, token, img, fallback);
        }

        return host;
    }

    private UIElement BuildCodeHero(LumenClipboardItem item, V15WinContentIdentity identity, V15WinLibPalette p)
    {
        var scroll = new ScrollViewer
        {
            MaxHeight = 320,
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
            Padding = new Thickness(14, 12, 14, 12)
        };
        var raw = (item.EffectiveText ?? string.Empty).Replace("\r\n", "\n");
        var lines = raw.Split('\n');
        var maxLines = Math.Min(lines.Length, 160);

        var grid = new Grid();
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(14) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        var lnBlock = new TextBlock
        {
            FontFamily = V15WinTokens.Typography.MonoFont,
            FontSize = 12.0,
            LineHeight = 20.0,
            Foreground = V15WinColor.Brush(p.CodeLineNumber),
            TextAlignment = TextAlignment.Right,
            Text = string.Join("\n", Enumerable.Range(1, maxLines))
        };
        Typography.SetNumeralAlignment(lnBlock, FontNumeralAlignment.Tabular);
        Grid.SetColumn(lnBlock, 0);
        grid.Children.Add(lnBlock);

        var codeBlock = new TextBlock
        {
            FontFamily = V15WinTokens.Typography.MonoFont,
            FontSize = 12.0,
            LineHeight = 20.0,
            Foreground = V15WinColor.Brush(p.CodeText)
        };
        Typography.SetStandardLigatures(codeBlock, false);
        Typography.SetContextualLigatures(codeBlock, false);
        var slice = string.Join("\n", lines.Take(maxLines));
        V15WinOrbitCodeHighlighter.PopulateInlines(codeBlock, slice, identity.Language ?? "unknown", maxLines: maxLines);
        Grid.SetColumn(codeBlock, 2);
        grid.Children.Add(codeBlock);

        scroll.Content = grid;
        return scroll;
    }

    private UIElement BuildLinkHero(LumenClipboardItem item, V15WinLibPalette p)
    {
        var raw = item.EffectiveText.Trim();
        var host = Uri.TryCreate(raw, UriKind.Absolute, out var uri) ? uri.Host : raw;
        var stack = new StackPanel { Orientation = Orientation.Vertical, VerticalAlignment = VerticalAlignment.Center };

        stack.Children.Add(new TextBlock
        {
            Text = host,
            FontFamily = V15WinTokens.Typography.DisplayFont,
            FontSize = 20,
            FontWeight = FontWeights.SemiBold,
            Foreground = V15WinColor.Brush(p.Ink),
            TextWrapping = TextWrapping.Wrap
        });
        stack.Children.Add(new TextBlock
        {
            Text = raw,
            FontFamily = V15WinTokens.Typography.MonoFont,
            FontSize = 11.5,
            Foreground = V15WinColor.Brush(p.Accent),
            TextWrapping = TextWrapping.Wrap,
            Margin = new Thickness(0, 8, 0, 14)
        });

        if (uri is not null && (uri.Scheme == Uri.UriSchemeHttp || uri.Scheme == Uri.UriSchemeHttps))
        {
            var openBtn = new Border
            {
                CornerRadius = new CornerRadius(8),
                BorderThickness = new Thickness(1),
                BorderBrush = V15WinColor.Brush(p.Line),
                Background = V15WinColor.Brush(p.Bg),
                Padding = new Thickness(12, 6, 12, 6),
                HorizontalAlignment = HorizontalAlignment.Left,
                Cursor = Cursors.Hand
            };
            var row = new StackPanel { Orientation = Orientation.Horizontal };
            row.Children.Add(new Image { Width = 14, Height = 14, Source = V15WinGlyphs.ActionImage(V15WinActionGlyph.External, p.Accent, 1.7), Margin = new Thickness(0, 0, 6, 0) });
            row.Children.Add(new TextBlock { Text = "在默认浏览器打开", FontFamily = V15WinTokens.Typography.UiFont, FontSize = 12, Foreground = V15WinColor.Brush(p.Ink) });
            openBtn.Child = row;
            var urlToOpen = uri.AbsoluteUri;
            openBtn.MouseLeftButtonUp += (_, e) =>
            {
                try { Process.Start(new ProcessStartInfo(urlToOpen) { UseShellExecute = true }); } catch { }
                e.Handled = true;
            };
            stack.Children.Add(openBtn);
        }

        return stack;
    }

    private UIElement BuildFilesHero(LumenClipboardItem item, V15WinContentIdentity identity, V15WinLibPalette p)
    {
        var stack = new StackPanel { Orientation = Orientation.Vertical, HorizontalAlignment = HorizontalAlignment.Stretch };
        var thumb = LumenPreviewCache.Shared.GetImage($"v15-thumb-{item.Id}") ?? item.DecodeThumbnailImage();
        if (thumb is not null)
        {
            LumenPreviewCache.Shared.StoreImage(thumb, $"v15-thumb-{item.Id}");
            var thumbImg = new Image
            {
                Source = thumb,
                MaxHeight = 220,
                Stretch = Stretch.Uniform,
                HorizontalAlignment = HorizontalAlignment.Center
            };
            RenderOptions.SetBitmapScalingMode(thumbImg, BitmapScalingMode.HighQuality);
            stack.Children.Add(new Border
            {
                CornerRadius = new CornerRadius(9),
                BorderThickness = new Thickness(1),
                BorderBrush = V15WinColor.Brush(p.Line),
                Background = V15WinColor.Brush(p.Bg),
                Padding = new Thickness(6),
                Margin = new Thickness(0, 2, 0, 12),
                HorizontalAlignment = HorizontalAlignment.Center,
                ClipToBounds = true,
                Child = thumbImg
            });
        }
        else
        {
            stack.Children.Add(new Image
            {
                Width = 52,
                Height = 52,
                Source = V15WinGlyphs.IdentityImage(identity, _isDark),
                HorizontalAlignment = HorizontalAlignment.Center,
                Margin = new Thickness(0, 6, 0, 12)
            });
        }

        var isRemoteStub = !item.Materialized;
        var shown = item.SafeFiles.Take(6).ToList();
        foreach (var path in shown)
        {
            var trimmed = path.Trim().TrimEnd('/', '\\');
            var sepIdx = trimmed.LastIndexOfAny(new[] { '/', '\\' });
            var name = sepIdx >= 0 && sepIdx + 1 < trimmed.Length ? trimmed[(sepIdx + 1)..] : trimmed;
            if (string.IsNullOrEmpty(name)) name = path;
            var row = new Border
            {
                CornerRadius = new CornerRadius(7),
                Background = V15WinColor.Brush(p.Bg),
                BorderBrush = V15WinColor.Brush(p.Line),
                BorderThickness = new Thickness(1),
                Padding = new Thickness(10, 6, 10, 6),
                Margin = new Thickness(0, 0, 0, 6)
            };
            var inner = new StackPanel { Orientation = Orientation.Vertical };
            var titleText = isRemoteStub
                ? $"{name}（远端文件 · 待拉取）"
                : (System.IO.File.Exists(path) || System.IO.Directory.Exists(path) ? name : $"{name}（本地文件已移动或缺失）");
            var titleColor = isRemoteStub
                ? V15WinColor.Brush(p.Accent)
                : (System.IO.File.Exists(path) || System.IO.Directory.Exists(path) ? V15WinColor.Brush(p.Ink) : V15WinColor.Brush(p.Danger));
            inner.Children.Add(new TextBlock
            {
                Text = titleText,
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 12,
                FontWeight = FontWeights.SemiBold,
                Foreground = titleColor,
                TextTrimming = TextTrimming.CharacterEllipsis
            });
            inner.Children.Add(new TextBlock
            {
                Text = isRemoteStub ? $"来源路径：{path}" : path,
                FontFamily = V15WinTokens.Typography.MonoFont,
                FontSize = 10.5,
                Foreground = V15WinColor.Brush(p.Muted),
                TextTrimming = TextTrimming.CharacterEllipsis,
                Margin = new Thickness(0, 2, 0, 0)
            });
            row.Child = inner;
            stack.Children.Add(row);
        }

        if (item.SafeFiles.Count > shown.Count)
        {
            stack.Children.Add(new TextBlock
            {
                Text = $"另有 {item.SafeFiles.Count - shown.Count} 个项目…",
                FontFamily = V15WinTokens.Typography.UiFont,
                FontSize = 11.5,
                Foreground = V15WinColor.Brush(p.Muted),
                HorizontalAlignment = HorizontalAlignment.Center,
                Margin = new Thickness(0, 4, 0, 0)
            });
        }
        return stack;
    }

    private void RenderBatchSummary()
    {
        var p = V15WinLibTokens.Palette(_isDark);
        _batchTitle.Text = $"已选择 {_selectedItems.Count} 条记录";
        var byCat = _selectedItems
            .GroupBy(i => i.GetV15LogicalCategory())
            .Select(g => $"{g.Key.GetLabel()} {g.Count()}");
        _batchSub.Text = string.Join(" · ", byCat);

        _batchActions.Children.Clear();
        var allPinned = _selectedItems.All(x => x.Pinned);

        AddBatchButton("批量复制", V15WinActionGlyph.Copy, isPrimary: true, isDanger: false, () => BatchCopyRequested?.Invoke(_selectedItems));
        AddBatchButton("批量预览", V15WinActionGlyph.Expand, isPrimary: false, isDanger: false, () => PreviewRequested?.Invoke(_selectedItems));
        AddBatchButton(allPinned ? "取消固定" : "批量固定", V15WinActionGlyph.Pin, isPrimary: false, isDanger: false, () => PinToggleRequested?.Invoke(_selectedItems));
        AddBatchButton("批量移除", V15WinActionGlyph.Trash, isPrimary: false, isDanger: true, () => DeleteRequested?.Invoke(_selectedItems));
    }

    private void AddBatchButton(string label, V15WinActionGlyph glyph, bool isPrimary, bool isDanger, Action onClick)
    {
        var p = V15WinLibTokens.Palette(_isDark);
        var fg = isPrimary ? Colors.White : (isDanger ? p.Danger : p.Ink);
        var btn = new Border
        {
            CornerRadius = new CornerRadius(8),
            BorderThickness = new Thickness(isPrimary ? 0 : 1),
            BorderBrush = V15WinColor.Brush(isDanger ? V15WinColor.WithAlpha(p.Danger, 0.45) : p.Line),
            Background = isPrimary ? V15WinColor.Brush(V15WinLibTokens.Toolbar.PrimaryBg) : V15WinColor.Brush(p.Panel),
            Padding = new Thickness(12, 8, 12, 8),
            Margin = new Thickness(4),
            Cursor = Cursors.Hand
        };
        var row = new StackPanel { Orientation = Orientation.Horizontal, VerticalAlignment = VerticalAlignment.Center };
        row.Children.Add(new Image { Width = 14, Height = 14, Source = V15WinGlyphs.ActionImage(glyph, fg, 1.7), Margin = new Thickness(0, 0, 6, 0) });
        row.Children.Add(new TextBlock { Text = label, FontFamily = V15WinTokens.Typography.UiFont, FontSize = 12, FontWeight = FontWeights.Medium, Foreground = V15WinColor.Brush(fg) });
        btn.Child = row;
        btn.MouseLeftButtonUp += (_, e) => { onClick(); e.Handled = true; };
        _batchActions.Children.Add(btn);
    }

    private async Task HydrateTextAsync(string id, int token)
    {
        var hydrated = await LumenClipboardStore.Shared.HydrateItemDetailAsync(id).ConfigureAwait(false);
        if (hydrated is null) return;
        LumenWpfHost.RunOnUi(() =>
        {
            if (_asyncLoadToken != token || _activeItem is null || !string.Equals(_activeItem.Id, id, StringComparison.Ordinal)) return;
            _activeItem = hydrated;
            if (!_isEditing) RenderSingleItem(hydrated);
        });
    }

    private async Task FetchFullImageAsync(string id, string cacheKey, int token, Image targetImg, UIElement fallback)
    {
        try
        {
            var (data, _) = await LumenClipboardStore.Shared.Api.FetchItemContentAsync(id, retriesRemaining: 1).ConfigureAwait(false);
            var bmp = LumenFormatters.DecodeBitmapImage(data, decodePixelWidth: 960);
            if (bmp is null) return;
            LumenWpfHost.RunOnUi(() =>
            {
                if (_asyncLoadToken != token || _activeItem is null || !string.Equals(_activeItem.Id, id, StringComparison.Ordinal)) return;
                LumenPreviewCache.Shared.StoreImage(bmp, cacheKey);
                targetImg.Source = bmp;
                targetImg.Visibility = Visibility.Visible;
                fallback.Visibility = Visibility.Collapsed;
            });
        }
        catch { }
    }

    private static string FormatHsl(Color c)
    {
        var r = c.R / 255.0;
        var g = c.G / 255.0;
        var b = c.B / 255.0;
        var max = Math.Max(r, Math.Max(g, b));
        var min = Math.Min(r, Math.Min(g, b));
        var l = (max + min) * 0.5;
        double h = 0, s = 0;
        if (Math.Abs(max - min) > 1e-6)
        {
            var d = max - min;
            s = l > 0.5 ? d / (2.0 - max - min) : d / (max + min);
            if (Math.Abs(max - r) < 1e-6) h = (g - b) / d + (g < b ? 6.0 : 0.0);
            else if (Math.Abs(max - g) < 1e-6) h = (b - r) / d + 2.0;
            else h = (r - g) / d + 4.0;
            h *= 60.0;
        }
        return $"hsl({Math.Round(h)}, {Math.Round(s * 100)}%, {Math.Round(l * 100)}%)";
    }
}
