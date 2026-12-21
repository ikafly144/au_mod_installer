package uitheme

import (
	"encoding/xml"
	"image/color"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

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
