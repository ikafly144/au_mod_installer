package uitheme

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

const (
	// ColorNameSecondaryText is the theme color name for readable secondary/meta text.
	ColorNameSecondaryText fyne.ThemeColorName = "modofus_secondary_text"
	// ColorNameOnBadge is the theme color name for icons rendered over colored indicator badges.
	ColorNameOnBadge fyne.ThemeColorName = "modofus_on_badge"
	// IconCornerRadius is the unified corner radius for icons, thumbnails, and avatars.
	IconCornerRadius = float32(6)
)

// InnerIconCornerRadius returns the concentric corner radius for an icon inset inside a rounded background.
func InnerIconCornerRadius(inset float32) float32 {
	if inset <= 0 {
		return IconCornerRadius
	}
	return max(IconCornerRadius-inset, 0)
}

var (
	colorOnBadge = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}

	colorLightForeground    = color.NRGBA{R: 0x26, G: 0x26, B: 0x26, A: 0xFF}
	colorLightSecondaryText = color.NRGBA{R: 0x5F, G: 0x63, B: 0x68, A: 0xFF}
	colorLightPlaceHolder   = color.NRGBA{R: 0x66, G: 0x66, B: 0x66, A: 0xFF}
	colorLightDisabled      = color.NRGBA{R: 0x76, G: 0x76, B: 0x76, A: 0xFF}
	colorLightWarning       = color.NRGBA{R: 0xB4, G: 0x53, B: 0x09, A: 0xFF}
	colorLightSuccess       = color.NRGBA{R: 0x18, G: 0x80, B: 0x38, A: 0xFF}
	colorLightError         = color.NRGBA{R: 0xC9, G: 0x2A, B: 0x2A, A: 0xFF}
	colorLightInputBorder   = color.NRGBA{R: 0xD0, G: 0xD0, B: 0xD4, A: 0xFF}

	colorDarkSecondaryText = color.NRGBA{R: 0xB2, G: 0xB2, B: 0xB2, A: 0xFF}
	colorDarkDisabled      = color.NRGBA{R: 0x7A, G: 0x7A, B: 0x80, A: 0xFF}
)

type appTheme struct {
	base fyne.Theme
}

var _ fyne.Theme = (*appTheme)(nil)

// NewAppTheme wraps base (or theme.DefaultTheme() when nil) with accessible
// light/dark palette overrides and custom semantic color tokens.
func NewAppTheme(base fyne.Theme) fyne.Theme {
	if base == nil {
		base = theme.DefaultTheme()
	}
	return &appTheme{base: base}
}

func (t *appTheme) isLightVariant(variant fyne.ThemeVariant) bool {
	if variant == theme.VariantLight {
		return true
	}
	if variant == theme.VariantDark {
		return false
	}
	r, g, b, _ := t.base.Color(theme.ColorNameBackground, variant).RGBA()
	return (r+g+b)/3 > 0x8000
}

func (t *appTheme) Color(name fyne.ThemeColorName, variant fyne.ThemeVariant) color.Color {
	if name == ColorNameOnBadge {
		return colorOnBadge
	}
	if t.isLightVariant(variant) {
		switch name {
		case theme.ColorNameForeground:
			return colorLightForeground
		case ColorNameSecondaryText:
			return colorLightSecondaryText
		case theme.ColorNamePlaceHolder:
			return colorLightPlaceHolder
		case theme.ColorNameDisabled:
			return colorLightDisabled
		case theme.ColorNameWarning:
			return colorLightWarning
		case theme.ColorNameSuccess:
			return colorLightSuccess
		case theme.ColorNameError:
			return colorLightError
		case theme.ColorNameInputBorder:
			return colorLightInputBorder
		}
	} else {
		switch name {
		case ColorNameSecondaryText:
			return colorDarkSecondaryText
		case theme.ColorNameDisabled:
			return colorDarkDisabled
		}
	}
	return t.base.Color(name, variant)
}

func (t *appTheme) Font(style fyne.TextStyle) fyne.Resource {
	return t.base.Font(style)
}

func (t *appTheme) Icon(name fyne.ThemeIconName) fyne.Resource {
	return t.base.Icon(name)
}

func (t *appTheme) Size(name fyne.ThemeSizeName) float32 {
	return t.base.Size(name)
}

// SecondaryTextColorName returns ColorNameSecondaryText when defined by the active
// theme, falling back to theme.ColorNamePlaceHolder otherwise.
func SecondaryTextColorName() fyne.ThemeColorName {
	c := theme.Color(ColorNameSecondaryText)
	if _, _, _, a := c.RGBA(); a > 0 {
		return ColorNameSecondaryText
	}
	return theme.ColorNamePlaceHolder
}

// SecondaryTextColor returns the resolved color for secondary text, falling back
// to theme.ColorNamePlaceHolder when ColorNameSecondaryText is unavailable.
func SecondaryTextColor() color.Color {
	c := theme.Color(ColorNameSecondaryText)
	if _, _, _, a := c.RGBA(); a > 0 {
		return c
	}
	return theme.Color(theme.ColorNamePlaceHolder)
}
