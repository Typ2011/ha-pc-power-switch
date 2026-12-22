# The pairing window. pc-power-switch.exe runs this as the signed-in user.
# Exit codes: 6 = allowed, 7 = declined or no answer, anything else = the window failed.
param([Parameter(Mandatory)][string]$Ip, [Parameter(Mandatory)][string]$Code, [Parameter(Mandatory)][int]$Seconds)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName PresentationFramework, PresentationCore, WindowsBase

$personalize = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize'
$light = (Get-ItemProperty $personalize -ErrorAction SilentlyContinue).AppsUseLightTheme -ne 0

# Windows stores 8 shades of the accent color as RGBA; like Windows, use a dark one on light and vice versa.
$palette = (Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\Accent' -ErrorAction SilentlyContinue).AccentPalette
$i = if ($light) { 16 } else { 0 }
$accent = if ($palette.Count -ge 20) { '#{0:X2}{1:X2}{2:X2}' -f $palette[$i], $palette[$i + 1], $palette[$i + 2] }
          elseif ($light) { '#005FB8' } else { '#60CDFF' }

$c = if ($light) {
    @{ bg = '#FFFFFF'; foot = '#F3F3F3'; line = '#E5E5E5'; text = '#1B1B1B'; sub = '#5D5D5D'; box = '#F7F7F7'; boxLine = '#E0E0E0'; btn = '#FDFDFD'; btnLine = '#D0D0D0'; on = '#FFFFFF'; edge = '#C4C4C4' }
} else {
    @{ bg = '#2B2B2B'; foot = '#202020'; line = '#1C1C1C'; text = '#FFFFFF'; sub = '#C8C8C8'; box = '#363636'; boxLine = '#454545'; btn = '#373737'; btnLine = '#484848'; on = '#000000'; edge = '#4A4A4A' }
}
# Accent colors vary a lot in brightness, so pick the readable text color.
$rgb = [Windows.Media.ColorConverter]::ConvertFromString($accent)
$c.on = if (0.299 * $rgb.R + 0.587 * $rgb.G + 0.114 * $rgb.B -gt 140) { '#000000' } else { '#FFFFFF' }
$digits = -join ($Code.ToCharArray() | ForEach-Object {
    "<Border Width='56' Height='68' Margin='4,0' CornerRadius='6' Background='$($c.box)' BorderBrush='$($c.boxLine)' BorderThickness='1'><TextBlock Text='$_' FontSize='34' FontWeight='SemiBold' HorizontalAlignment='Center' VerticalAlignment='Center'/></Border>"
})
$xaml = @"
<Window xmlns='http://schemas.microsoft.com/winfx/2006/xaml/presentation' xmlns:x='http://schemas.microsoft.com/winfx/2006/xaml'
  Title='PC Power Switch' WindowStyle='None' AllowsTransparency='True' Background='Transparent' ResizeMode='NoResize' Topmost='True'
  WindowStartupLocation='CenterScreen' SizeToContent='WidthAndHeight' UseLayoutRounding='True'>
 <Grid Margin='32' Width='420' TextElement.Foreground='$($c.text)' TextElement.FontSize='14' TextElement.FontFamily='Segoe UI Variable Text, Segoe UI'>
  <Grid.Resources>
   <Style x:Key='focus'><Setter Property='Control.Template'><Setter.Value><ControlTemplate>
     <Border Margin='-3' CornerRadius='7' BorderThickness='2' BorderBrush='$($c.text)'/>
   </ControlTemplate></Setter.Value></Setter></Style>
   <Style TargetType='Button'>
    <Setter Property='Height' Value='34'/><Setter Property='FocusVisualStyle' Value='{StaticResource focus}'/>
    <Setter Property='FontFamily' Value='Segoe UI Variable Text, Segoe UI'/><Setter Property='FontSize' Value='14'/>
    <Setter Property='Background' Value='$($c.btn)'/><Setter Property='BorderBrush' Value='$($c.btnLine)'/><Setter Property='Foreground' Value='$($c.text)'/>
    <Setter Property='Template'><Setter.Value><ControlTemplate TargetType='Button'>
      <Border x:Name='b' CornerRadius='4' Background='{TemplateBinding Background}' BorderBrush='{TemplateBinding BorderBrush}' BorderThickness='1'>
        <ContentPresenter HorizontalAlignment='Center' VerticalAlignment='Center'/></Border>
      <ControlTemplate.Triggers>
        <Trigger Property='IsMouseOver' Value='True'><Setter TargetName='b' Property='Opacity' Value='0.88'/></Trigger>
        <Trigger Property='IsPressed' Value='True'><Setter TargetName='b' Property='Opacity' Value='0.7'/></Trigger>
      </ControlTemplate.Triggers></ControlTemplate></Setter.Value></Setter>
   </Style>
  </Grid.Resources>
  <Border CornerRadius='8' Background='$($c.bg)'><Border.Effect><DropShadowEffect BlurRadius='32' ShadowDepth='8' Direction='270' Opacity='0.35'/></Border.Effect></Border>
  <Border CornerRadius='8' Background='$($c.bg)' BorderBrush='$($c.edge)' BorderThickness='1'>
   <StackPanel>
    <StackPanel Margin='24,28,24,24'>
     <TextBlock Text='&#xE977;' FontFamily='Segoe Fluent Icons, Segoe MDL2 Assets' FontSize='36' Foreground='$accent' HorizontalAlignment='Center'/>
     <TextBlock Text='Allow Home Assistant to control this PC?' FontFamily='Segoe UI Variable Display, Segoe UI' FontSize='20' FontWeight='SemiBold' TextWrapping='Wrap' TextAlignment='Center' Margin='0,14,0,0'/>
     <TextBlock Foreground='$($c.sub)' TextAlignment='Center' TextWrapping='Wrap' Margin='0,8,0,0' Text='It will be able to turn this PC on and off.&#10;Request from $([Security.SecurityElement]::Escape($Ip))'/>
     <StackPanel Orientation='Horizontal' HorizontalAlignment='Center' Margin='0,22'>$digits</StackPanel>
     <TextBlock Foreground='$($c.sub)' TextAlignment='Center' TextWrapping='Wrap' Text='Only allow if Home Assistant shows the same code.'/>
    </StackPanel>
    <Border Height='3' Background='$($c.line)'><Border x:Name='bar' Background='$accent' RenderTransformOrigin='0,0.5'><Border.RenderTransform><ScaleTransform/></Border.RenderTransform></Border></Border>
    <Border Background='$($c.foot)' CornerRadius='0,0,7,7' Padding='24,20'>
     <UniformGrid Columns='2'>
      <Button x:Name='allow' Content='Allow' Margin='0,0,4,0' Background='$accent' BorderBrush='$accent' Foreground='$($c.on)'/>
      <Button x:Name='decline' Content='Decline' Margin='4,0,0,0' IsCancel='True'/>
     </UniformGrid>
    </Border>
   </StackPanel>
  </Border>
 </Grid>
</Window>
"@
$window = [Windows.Markup.XamlReader]::Parse($xaml)
$allow = $window.FindName('allow'); $decline = $window.FindName('decline'); $bar = $window.FindName('bar')

$script:allowed = $false
$allow.Add_Click({ $script:allowed = $true; $window.Close() })
$decline.Add_Click({ $window.Close() })
$window.Add_MouseLeftButtonDown({ $window.DragMove() })
$window.Add_ContentRendered({
    $window.Activate() | Out-Null
    $decline.Focus() | Out-Null
    $shrink = New-Object Windows.Media.Animation.DoubleAnimation 1, 0, ([Windows.Duration][TimeSpan]::FromSeconds($Seconds))
    $shrink.Add_Completed({ $window.Close() })
    $bar.RenderTransform.BeginAnimation([Windows.Media.ScaleTransform]::ScaleXProperty, $shrink)
})
if ([Windows.SystemParameters]::ClientAreaAnimation) {
    $window.Opacity = 0
    $window.Add_Loaded({
        $fade = New-Object Windows.Media.Animation.DoubleAnimation 0, 1, ([Windows.Duration][TimeSpan]::FromMilliseconds(180))
        $window.BeginAnimation([Windows.Window]::OpacityProperty, $fade)
    })
}
$window.ShowDialog() | Out-Null
if ($script:allowed) { exit 6 } else { exit 7 }
