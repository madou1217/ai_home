using System.Windows;
using System.Windows.Controls;
using System.Windows.Markup;
using System.Windows.Media;
using System.Windows.Automation;
namespace AihLumenClipboard;

// Keep WPF ComboBox selection, keyboard and automation semantics. Only its visual
// template is customized. Resources are scoped per control for live theme changes.
internal static class LumenComboStyle
{
    private static readonly ControlTemplate Template = (ControlTemplate)XamlReader.Parse("""
<ControlTemplate xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation" xmlns:x="http://schemas.microsoft.com/winfx/2006/xaml" TargetType="ComboBox">
  <Grid>
    <Border x:Name="Frame" Background="{DynamicResource LumenComboSurface}" BorderBrush="{DynamicResource LumenComboBorder}" BorderThickness="1" CornerRadius="8"/>
    <ToggleButton Focusable="False" IsTabStop="False" ClickMode="Press" IsChecked="{Binding IsDropDownOpen, RelativeSource={RelativeSource TemplatedParent}, Mode=TwoWay}">
      <ToggleButton.Template><ControlTemplate TargetType="ToggleButton"><Border Background="Transparent"/></ControlTemplate></ToggleButton.Template>
    </ToggleButton>
    <Grid IsHitTestVisible="False" Margin="10,0,10,0">
      <Grid.ColumnDefinitions><ColumnDefinition Width="*"/><ColumnDefinition Width="12"/></Grid.ColumnDefinitions>
      <ContentPresenter VerticalAlignment="Center" Content="{TemplateBinding SelectionBoxItem}" ContentTemplate="{TemplateBinding SelectionBoxItemTemplate}" ContentTemplateSelector="{TemplateBinding ItemTemplateSelector}" Margin="0,0,6,0"/>
      <Path Grid.Column="1" Data="M 1,3 L 5,7 L 9,3" Stroke="{DynamicResource LumenComboMuted}" StrokeThickness="1.4" StrokeStartLineCap="Round" StrokeEndLineCap="Round" StrokeLineJoin="Round" HorizontalAlignment="Center" VerticalAlignment="Center"/>
    </Grid>
    <Popup x:Name="PART_Popup" IsOpen="{TemplateBinding IsDropDownOpen}" Placement="Bottom" VerticalOffset="4" AllowsTransparency="True" Focusable="False" PopupAnimation="{DynamicResource LumenComboAnimation}">
      <Border Background="{DynamicResource LumenComboSurface}" BorderBrush="{DynamicResource LumenComboBorder}" BorderThickness="1" CornerRadius="10" Padding="4" MinWidth="{Binding ActualWidth, RelativeSource={RelativeSource TemplatedParent}}" MaxWidth="360" MaxHeight="{TemplateBinding MaxDropDownHeight}">
        <ScrollViewer VerticalScrollBarVisibility="Auto" HorizontalScrollBarVisibility="Disabled" CanContentScroll="True"><ItemsPresenter KeyboardNavigation.DirectionalNavigation="Contained"/></ScrollViewer>
      </Border>
    </Popup>
  </Grid>
  <ControlTemplate.Triggers>
    <Trigger Property="IsMouseOver" Value="True"><Setter TargetName="Frame" Property="BorderBrush" Value="{DynamicResource LumenComboHoverBorder}"/></Trigger>
    <Trigger Property="IsKeyboardFocusWithin" Value="True"><Setter TargetName="Frame" Property="BorderBrush" Value="{DynamicResource LumenComboAccent}"/></Trigger>
    <Trigger Property="IsDropDownOpen" Value="True"><Setter TargetName="Frame" Property="BorderBrush" Value="{DynamicResource LumenComboAccent}"/></Trigger>
    <Trigger Property="IsEnabled" Value="False"><Setter TargetName="Frame" Property="Opacity" Value="0.5"/></Trigger>
  </ControlTemplate.Triggers>
</ControlTemplate>
""");
    private static readonly ControlTemplate ItemTemplate = (ControlTemplate)XamlReader.Parse("""
<ControlTemplate xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation" xmlns:x="http://schemas.microsoft.com/winfx/2006/xaml" TargetType="ComboBoxItem">
  <Border x:Name="Row" Padding="8,6" CornerRadius="6" Background="Transparent">
    <ContentPresenter VerticalAlignment="Center" />
  </Border>
  <ControlTemplate.Triggers>
    <Trigger Property="IsHighlighted" Value="True"><Setter TargetName="Row" Property="Background" Value="{DynamicResource LumenComboHighlight}"/></Trigger>
    <Trigger Property="IsSelected" Value="True"><Setter TargetName="Row" Property="Background" Value="{DynamicResource LumenComboHighlight}"/><Setter Property="FontWeight" Value="SemiBold"/></Trigger>
    <Trigger Property="IsEnabled" Value="False"><Setter Property="Opacity" Value="0.45"/></Trigger>
  </ControlTemplate.Triggers>
</ControlTemplate>
""");
    public static void Apply(ComboBox box, LumenPalette palette, string label)
    {
        box.Resources["LumenComboSurface"] = palette.Surface;
        box.Resources["LumenComboBorder"] = palette.Border;
        box.Resources["LumenComboMuted"] = palette.Muted;
        box.Resources["LumenComboHoverBorder"] = palette.BorderStrong;
        box.Resources["LumenComboAccent"] = palette.Accent;
        box.Resources["LumenComboHighlight"] = palette.AccentSoft;
        box.Resources["LumenComboAnimation"] = LumenMotion.IsEnabled ? System.Windows.Controls.Primitives.PopupAnimation.Fade : System.Windows.Controls.Primitives.PopupAnimation.None;
        box.Foreground = palette.Ink;
        box.FontFamily = LumenFonts.Ui;
        box.MinHeight = 28;
        box.MaxDropDownHeight = 300;
        box.Template = Template;
        var items = new Style(typeof(ComboBoxItem));
        items.Setters.Add(new Setter(Control.TemplateProperty, ItemTemplate));
        items.Setters.Add(new Setter(Control.ForegroundProperty, palette.Ink));
        items.Setters.Add(new Setter(Control.HorizontalContentAlignmentProperty, HorizontalAlignment.Stretch));
        box.ItemContainerStyle = items;
        if (!string.IsNullOrEmpty(label)) AutomationProperties.SetName(box, label);
    }
}
