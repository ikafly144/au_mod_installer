package uitheme

import (
	"encoding/xml"
	"image/color"
	"math"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func srgbToLinear(v float64) float64 {
	if v <= 0.03928 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func relativeLuminance(c color.Color) float64 {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	r := srgbToLinear(float64(n.R) / 255.0)
	g := srgbToLinear(float64(n.G) / 255.0)
	b := srgbToLinear(float64(n.B) / 255.0)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func contrastRatio(c1, c2 color.Color) float64 {
	l1 := relativeLuminance(c1)
	l2 := relativeLuminance(c2)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestAppThemeWCAGContrast(t *testing.T) {
	th := NewAppTheme(theme.DefaultTheme())

	lightBg := th.Color(theme.ColorNameBackground, theme.VariantLight)
	lightInputBg := th.Color(theme.ColorNameInputBackground, theme.VariantLight)
	lightButtonBg := th.Color(theme.ColorNameButton, theme.VariantLight)

	aaLightTokens := []struct {
		name  string
		color fyne.ThemeColorName
	}{
		{"Foreground", theme.ColorNameForeground},
		{"SecondaryText", ColorNameSecondaryText},
		{"PlaceHolder", theme.ColorNamePlaceHolder},
		{"Warning", theme.ColorNameWarning},
		{"Success", theme.ColorNameSuccess},
		{"Error", theme.ColorNameError},
	}
	for _, tc := range aaLightTokens {
		c := th.Color(tc.color, theme.VariantLight)
		assert.GreaterOrEqual(t, contrastRatio(c, lightBg), 4.5, "light %s vs background", tc.name)
		assert.GreaterOrEqual(t, contrastRatio(c, lightInputBg), 4.5, "light %s vs input background", tc.name)
		assert.GreaterOrEqual(t, contrastRatio(c, lightButtonBg), 4.5, "light %s vs button background", tc.name)
	}

	lightDisabled := th.Color(theme.ColorNameDisabled, theme.VariantLight)
	assert.GreaterOrEqual(t, contrastRatio(lightDisabled, lightBg), 4.5, "light Disabled vs background")
	assert.GreaterOrEqual(t, contrastRatio(lightDisabled, lightInputBg), 4.0, "light Disabled vs input background")
	assert.GreaterOrEqual(t, contrastRatio(lightDisabled, lightButtonBg), 4.0, "light Disabled vs button background")

	darkBg := th.Color(theme.ColorNameBackground, theme.VariantDark)
	darkButtonBg := th.Color(theme.ColorNameButton, theme.VariantDark)
	darkSecondary := th.Color(ColorNameSecondaryText, theme.VariantDark)
	darkDisabled := th.Color(theme.ColorNameDisabled, theme.VariantDark)
	assert.GreaterOrEqual(t, contrastRatio(darkSecondary, darkBg), 7.5, "dark SecondaryText vs background")
	assert.GreaterOrEqual(t, contrastRatio(darkDisabled, darkBg), 4.0, "dark Disabled vs background")
	assert.GreaterOrEqual(t, contrastRatio(darkDisabled, darkButtonBg), 3.3, "dark Disabled vs button background")

	onBadge := th.Color(ColorNameOnBadge, theme.VariantLight)
	assert.Equal(t, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, onBadge)
	assert.Equal(t, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}, th.Color(ColorNameOnBadge, theme.VariantDark))

	badgeFills := []struct {
		name string
		fill color.NRGBA
	}{
		{"RunningProfile", color.NRGBA{R: 0x2B, G: 0x8A, B: 0x4A, A: 0xFF}},
		{"LocalMute", color.NRGBA{R: 0xD2, G: 0x41, B: 0x41, A: 0xFF}},
		{"RemoteDeaf", color.NRGBA{R: 0x96, G: 0x23, B: 0x23, A: 0xFF}},
		{"RemoteMute", color.NRGBA{R: 0x6E, G: 0x73, B: 0x7D, A: 0xFF}},
		{"Unlinked", color.NRGBA{R: 0xB4, G: 0x69, B: 0x0E, A: 0xFF}},
	}
	for _, tc := range badgeFills {
		assert.GreaterOrEqual(t, contrastRatio(onBadge, tc.fill), 4.0, "white on %s badge", tc.name)
	}
}

type fixedVariantTheme struct {
	base    fyne.Theme
	variant fyne.ThemeVariant
}

func (t fixedVariantTheme) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	return t.base.Color(n, t.variant)
}

func (t fixedVariantTheme) Font(s fyne.TextStyle) fyne.Resource {
	return t.base.Font(s)
}

func (t fixedVariantTheme) Icon(n fyne.ThemeIconName) fyne.Resource {
	return t.base.Icon(n)
}

func (t fixedVariantTheme) Size(n fyne.ThemeSizeName) float32 {
	return t.base.Size(n)
}

func lightTestTheme() fyne.Theme {
	return fixedVariantTheme{base: theme.DefaultTheme(), variant: theme.VariantLight}
}

func darkTestTheme() fyne.Theme {
	return fixedVariantTheme{base: theme.DefaultTheme(), variant: theme.VariantDark}
}

func TestNewOnBadgeIconSVGColorization(t *testing.T) {
	a := test.NewTempApp(t)

	assert.Nil(t, NewOnBadgeIcon(nil))

	type themeCase struct {
		name      string
		th        fyne.Theme
		wantAnyOf []string
	}
	cases := []themeCase{
		{"AppTheme_Light", NewAppTheme(lightTestTheme()), []string{"#ffffff"}},
		{"AppTheme_Dark", NewAppTheme(darkTestTheme()), []string{"#ffffff"}},
		{"Default_Light", lightTestTheme(), []string{"#ffffff"}},
		{"Default_Dark", darkTestTheme(), []string{"#f3f3f3"}},
	}

	icons := []struct {
		name string
		get  func() fyne.Resource
	}{
		{"MediaPlay", theme.MediaPlayIcon},
		{"VolumeMute", theme.VolumeMuteIcon},
		{"Question", theme.QuestionIcon},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.Settings().SetTheme(tc.th)
			for _, ic := range icons {
				res := NewOnBadgeIcon(ic.get())
				require.NotNil(t, res)
				assert.True(t, strings.HasSuffix(res.Name(), ".svg"), "expected .svg suffix, got %q", res.Name())

				raw := res.Content()
				var doc struct {
					XMLName xml.Name `xml:"svg"`
				}
				require.NoError(t, xml.Unmarshal(raw, &doc))

				lower := strings.ToLower(string(raw))
				assert.NotContains(t, lower, "#565656")
				assert.NotContains(t, lower, "#262626")

				matched := false
				for _, want := range tc.wantAnyOf {
					if strings.Contains(lower, want) {
						matched = true
						break
					}
				}
				assert.True(t, matched, "%s/%s expected one of %v in SVG: %s", tc.name, ic.name, tc.wantAnyOf, lower)
			}
		})
	}
}

func TestIndicatorBadgeAndSecondaryWidgetsThemeSwitch(t *testing.T) {
	a := test.NewTempApp(t)
	a.Settings().SetTheme(NewAppTheme(lightTestTheme()))

	badge := NewIndicatorBadge(color.NRGBA{R: 0x2B, G: 0x8A, B: 0x4A, A: 0xFF}, theme.MediaPlayIcon(), 24)
	badgeRenderer := test.WidgetRenderer(badge).(*indicatorBadgeRenderer)
	assert.Equal(t, fyne.NewSquareSize(24), badge.MinSize())
	badge.Resize(fyne.NewSquareSize(24))
	assert.Equal(t, theme.Color(theme.ColorNameBackground), badgeRenderer.bg.StrokeColor)
	assert.Equal(t, color.NRGBA{R: 0x2B, G: 0x8A, B: 0x4A, A: 0xFF}, badgeRenderer.bg.FillColor)
	assert.Contains(t, strings.ToLower(string(badgeRenderer.icon.Resource.Content())), "#ffffff")

	secText := NewSecondaryText("Initial", fyne.TextAlignCenter, 0.76)
	secTextRenderer := test.WidgetRenderer(secText).(*secondaryTextRenderer)
	secText.Resize(secText.MinSize())
	assert.Equal(t, colorLightSecondaryText, secTextRenderer.txt.Color)
	secText.SetText("Updated")
	assert.Equal(t, "Updated", secTextRenderer.txt.Text)

	secLbl := NewSecondaryLabel("Hello")
	secLbl.Wrapping = fyne.TextWrapWord
	secLbl.Truncation = fyne.TextTruncateEllipsis
	secLblRenderer := test.WidgetRenderer(secLbl).(*secondaryLabelRenderer)
	require.NotNil(t, secLblRenderer)
	assert.Equal(t, ColorNameSecondaryText, secLbl.provider.Segments[0].(*widget.TextSegment).Style.ColorName)
	secLbl.SetText("World")
	assert.Equal(t, "World", secLbl.provider.Segments[0].(*widget.TextSegment).Text)
	assert.Equal(t, fyne.TextWrapWord, secLbl.provider.Wrapping)
	assert.Equal(t, fyne.TextTruncateEllipsis, secLbl.provider.Truncation)

	// Switch to dark theme and confirm widgets refresh properly.
	a.Settings().SetTheme(NewAppTheme(darkTestTheme()))
	badge.Refresh()
	secText.Refresh()
	secLbl.Refresh()
	assert.Equal(t, theme.Color(theme.ColorNameBackground), badgeRenderer.bg.StrokeColor)
	assert.Equal(t, colorDarkSecondaryText, secTextRenderer.txt.Color)
	assert.Equal(t, ColorNameSecondaryText, secLbl.provider.Segments[0].(*widget.TextSegment).Style.ColorName)

	// Switch back to raw default light theme to verify fallback paths.
	a.Settings().SetTheme(lightTestTheme())
	assert.Equal(t, theme.ColorNamePlaceHolder, SecondaryTextColorName())
	assert.Equal(t, theme.Color(theme.ColorNamePlaceHolder), SecondaryTextColor())
	secText.Refresh()
	secLbl.Refresh()
	badge.Refresh()
	assert.Equal(t, theme.Color(theme.ColorNamePlaceHolder), secTextRenderer.txt.Color)
	assert.Equal(t, theme.ColorNamePlaceHolder, secLbl.provider.Segments[0].(*widget.TextSegment).Style.ColorName)
	assert.Contains(t, strings.ToLower(string(badgeRenderer.icon.Resource.Content())), "#ffffff")

	assert.Equal(t, canvas.ImageFillContain, badgeRenderer.icon.FillMode)
}

func TestIconCornerRadius(t *testing.T) {
	assert.Equal(t, float32(6), IconCornerRadius)
	assert.Equal(t, float32(6), InnerIconCornerRadius(0))
	assert.Equal(t, float32(6), InnerIconCornerRadius(-1))
	assert.Equal(t, float32(4), InnerIconCornerRadius(2))
	assert.Equal(t, float32(0), InnerIconCornerRadius(10))
}

func TestThemedRectAndCircleThemeSwitch(t *testing.T) {
	a := test.NewTempApp(t)
	a.Settings().SetTheme(NewAppTheme(lightTestTheme()))

	card := NewThemedCardBg()
	cardRenderer := test.WidgetRenderer(card).(*themedRectRenderer)
	card.Resize(fyne.NewSize(100, 50))
	assert.Equal(t, theme.Color(theme.ColorNameBackground), cardRenderer.rect.FillColor)
	assert.Equal(t, theme.Color(theme.ColorNameInputBorder), cardRenderer.rect.StrokeColor)
	assert.Equal(t, theme.InputRadiusSize(), cardRenderer.rect.CornerRadius)
	assert.Equal(t, fyne.NewSize(100, 50), cardRenderer.rect.Size())

	surface := NewThemedSurfaceRect(theme.ColorNameInputBackground, IconCornerRadius)
	surface.SetMinSize(fyne.NewSquareSize(40))
	surfaceRenderer := test.WidgetRenderer(surface).(*themedRectRenderer)
	assert.Equal(t, fyne.NewSquareSize(40), surface.MinSize())
	assert.Equal(t, theme.Color(theme.ColorNameInputBackground), surfaceRenderer.rect.FillColor)
	assert.Equal(t, IconCornerRadius, surfaceRenderer.rect.CornerRadius)

	statusColor := color.NRGBA{R: 0x22, G: 0xAA, B: 0x44, A: 0xFF}
	dot := NewStatusDot(statusColor, theme.ColorNameBackground, 2)
	dotRenderer := test.WidgetRenderer(dot).(*themedCircleRenderer)
	assert.Equal(t, statusColor, dotRenderer.circle.FillColor)
	assert.Equal(t, theme.Color(theme.ColorNameBackground), dotRenderer.circle.StrokeColor)
	assert.Equal(t, float32(2), dotRenderer.circle.StrokeWidth)

	lightBg := theme.Color(theme.ColorNameBackground)
	lightBorder := theme.Color(theme.ColorNameInputBorder)
	lightInputBg := theme.Color(theme.ColorNameInputBackground)

	// Switch to dark theme and verify colors update on Refresh.
	a.Settings().SetTheme(NewAppTheme(darkTestTheme()))
	card.Refresh()
	surface.Refresh()
	dot.Refresh()

	assert.NotEqual(t, lightBg, cardRenderer.rect.FillColor)
	assert.Equal(t, theme.Color(theme.ColorNameBackground), cardRenderer.rect.FillColor)
	assert.NotEqual(t, lightBorder, cardRenderer.rect.StrokeColor)
	assert.Equal(t, theme.Color(theme.ColorNameInputBorder), cardRenderer.rect.StrokeColor)
	assert.NotEqual(t, lightInputBg, surfaceRenderer.rect.FillColor)
	assert.Equal(t, theme.Color(theme.ColorNameInputBackground), surfaceRenderer.rect.FillColor)
	assert.Equal(t, statusColor, dotRenderer.circle.FillColor)
	assert.Equal(t, theme.Color(theme.ColorNameBackground), dotRenderer.circle.StrokeColor)

	// Explicit color override takes precedence over theme name, and clearing restores theme lookup.
	customStroke := color.NRGBA{R: 0x2B, G: 0x8A, B: 0x4A, A: 0xFF}
	card.StrokeColor = customStroke
	card.Refresh()
	assert.Equal(t, customStroke, cardRenderer.rect.StrokeColor)
	card.StrokeColor = nil
	card.Refresh()
	assert.Equal(t, theme.Color(theme.ColorNameInputBorder), cardRenderer.rect.StrokeColor)
}
