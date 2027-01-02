package uitheme

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

type onBadgeIconResource struct {
	onBadge       *theme.ThemedResource
	lightFallback *theme.ThemedResource
	darkFallback  *theme.ThemedResource
}

var _ fyne.Resource = (*onBadgeIconResource)(nil)

// NewOnBadgeIcon wraps src so it is colorized with ColorNameOnBadge (white),
// falling back to a light color when AppTheme is not installed.
func NewOnBadgeIcon(src fyne.Resource) fyne.Resource {
	if src == nil {
		return nil
	}
	return &onBadgeIconResource{
		onBadge:       theme.NewColoredResource(src, ColorNameOnBadge),
		lightFallback: theme.NewColoredResource(src, theme.ColorNameBackground),
		darkFallback:  theme.NewColoredResource(src, theme.ColorNameForeground),
	}
}

func (r *onBadgeIconResource) resolve() *theme.ThemedResource {
	if _, _, _, a := theme.Color(ColorNameOnBadge).RGBA(); a > 0 {
		return r.onBadge
	}
	red, green, blue, _ := theme.Color(theme.ColorNameBackground).RGBA()
	if (red+green+blue)/3 > 0x8000 {
		return r.lightFallback
	}
	return r.darkFallback
}

func (r *onBadgeIconResource) Name() string {
	return "on_badge_" + r.resolve().Name()
}

func (r *onBadgeIconResource) Content() []byte {
	return r.resolve().Content()
}

// IndicatorBadge draws a colored circle badge with a theme-aware background border
// and a crisp white icon centered inside.
type IndicatorBadge struct {
	widget.BaseWidget
	bgColor color.NRGBA
	iconRes fyne.Resource
	size    float32
}

var _ fyne.Widget = (*IndicatorBadge)(nil)

// NewIndicatorBadge creates a circular badge with bgColor and a white-tinted iconRes.
func NewIndicatorBadge(bgColor color.NRGBA, iconRes fyne.Resource, size float32) *IndicatorBadge {
	b := &IndicatorBadge{
		bgColor: bgColor,
		iconRes: NewOnBadgeIcon(iconRes),
		size:    size,
	}
	b.ExtendBaseWidget(b)
	return b
}

func (b *IndicatorBadge) MinSize() fyne.Size {
	b.ExtendBaseWidget(b)
	return b.BaseWidget.MinSize()
}

func (b *IndicatorBadge) CreateRenderer() fyne.WidgetRenderer {
	b.ExtendBaseWidget(b)
	bg := canvas.NewCircle(b.bgColor)
	bg.StrokeColor = theme.Color(theme.ColorNameBackground)
	bg.StrokeWidth = 1

	icon := canvas.NewImageFromResource(b.iconRes)
	icon.FillMode = canvas.ImageFillContain

	return &indicatorBadgeRenderer{
		badge: b,
		bg:    bg,
		icon:  icon,
	}
}

type indicatorBadgeRenderer struct {
	badge *IndicatorBadge
	bg    *canvas.Circle
	icon  *canvas.Image
}

func (r *indicatorBadgeRenderer) Layout(size fyne.Size) {
	r.bg.Move(fyne.NewPos(0, 0))
	r.bg.Resize(size)

	iconSize := min(size.Width, size.Height) * 0.62
	r.icon.Resize(fyne.NewSquareSize(iconSize))
	r.icon.Move(fyne.NewPos((size.Width-iconSize)/2, (size.Height-iconSize)/2))
}

func (r *indicatorBadgeRenderer) MinSize() fyne.Size {
	return fyne.NewSquareSize(r.badge.size)
}

func (r *indicatorBadgeRenderer) Refresh() {
	r.bg.FillColor = r.badge.bgColor
	r.bg.StrokeColor = theme.Color(theme.ColorNameBackground)
	r.bg.Refresh()

	// Refresh canvas.Image directly so theme changes always re-colorize the SVG resource.
	r.icon.Resource = r.badge.iconRes
	r.icon.Refresh()
}

func (r *indicatorBadgeRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.icon}
}

func (r *indicatorBadgeRenderer) Destroy() {}

// SecondaryText renders a single-line, zero-padding secondary text that reacts to theme changes.
type SecondaryText struct {
	widget.BaseWidget
	Text      string
	Alignment fyne.TextAlign
	sizeScale float32
}

var _ fyne.Widget = (*SecondaryText)(nil)

// NewSecondaryText creates a compact secondary text widget scaled relative to theme.TextSize().
func NewSecondaryText(text string, align fyne.TextAlign, sizeScale float32) *SecondaryText {
	if sizeScale <= 0 {
		sizeScale = 1.0
	}
	w := &SecondaryText{
		Text:      text,
		Alignment: align,
		sizeScale: sizeScale,
	}
	w.ExtendBaseWidget(w)
	return w
}

func (w *SecondaryText) SetText(text string) {
	w.Text = text
	w.Refresh()
}

func (w *SecondaryText) MinSize() fyne.Size {
	w.ExtendBaseWidget(w)
	return w.BaseWidget.MinSize()
}

func (w *SecondaryText) CreateRenderer() fyne.WidgetRenderer {
	w.ExtendBaseWidget(w)
	txt := canvas.NewText(w.Text, SecondaryTextColor())
	txt.Alignment = w.Alignment
	txt.TextSize = theme.TextSize() * w.sizeScale
	return &secondaryTextRenderer{
		w:   w,
		txt: txt,
	}
}

type secondaryTextRenderer struct {
	w   *SecondaryText
	txt *canvas.Text
}

func (r *secondaryTextRenderer) Layout(size fyne.Size) {
	r.txt.Move(fyne.NewPos(0, 0))
	r.txt.Resize(size)
}

func (r *secondaryTextRenderer) MinSize() fyne.Size {
	return r.txt.MinSize()
}

func (r *secondaryTextRenderer) Refresh() {
	r.txt.Text = r.w.Text
	r.txt.Color = SecondaryTextColor()
	r.txt.Alignment = r.w.Alignment
	r.txt.TextSize = theme.TextSize() * r.w.sizeScale
	r.txt.Refresh()
}

func (r *secondaryTextRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.txt}
}

func (r *secondaryTextRenderer) Destroy() {}

// SecondaryLabel renders a theme-reactive secondary label using RichText with
// SecondaryTextColorName() instead of ColorNameDisabled.
type SecondaryLabel struct {
	widget.BaseWidget
	Text       string
	Alignment  fyne.TextAlign
	Wrapping   fyne.TextWrap
	Truncation fyne.TextTruncation
	TextStyle  fyne.TextStyle
	SizeName   fyne.ThemeSizeName

	provider *widget.RichText
}

var _ fyne.Widget = (*SecondaryLabel)(nil)

// NewSecondaryLabel creates a leading-aligned secondary label.
func NewSecondaryLabel(text string) *SecondaryLabel {
	return NewSecondaryLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{})
}

// NewSecondaryLabelWithStyle creates a secondary label with explicit alignment and text style.
func NewSecondaryLabelWithStyle(text string, align fyne.TextAlign, style fyne.TextStyle) *SecondaryLabel {
	l := &SecondaryLabel{
		Text:      text,
		Alignment: align,
		TextStyle: style,
	}
	l.ExtendBaseWidget(l)
	return l
}

func (l *SecondaryLabel) SetText(text string) {
	l.Text = text
	l.Refresh()
}

func (l *SecondaryLabel) MinSize() fyne.Size {
	l.ExtendBaseWidget(l)
	return l.BaseWidget.MinSize()
}

func (l *SecondaryLabel) Refresh() {
	if l.provider == nil {
		return
	}
	l.syncSegments()
	l.provider.Refresh()
	l.BaseWidget.Refresh()
}

func (l *SecondaryLabel) syncSegments() {
	sizeName := l.SizeName
	if sizeName == "" {
		sizeName = theme.SizeNameText
	}
	l.provider.Wrapping = l.Wrapping
	l.provider.Truncation = l.Truncation
	seg := l.provider.Segments[0].(*widget.TextSegment)
	seg.Style = widget.RichTextStyle{
		Alignment: l.Alignment,
		ColorName: SecondaryTextColorName(),
		Inline:    true,
		TextStyle: l.TextStyle,
		SizeName:  sizeName,
	}
	seg.Text = l.Text
}

func (l *SecondaryLabel) CreateRenderer() fyne.WidgetRenderer {
	l.ExtendBaseWidget(l)
	l.provider = widget.NewRichTextWithText(l.Text)
	l.syncSegments()
	return &secondaryLabelRenderer{l: l}
}

type secondaryLabelRenderer struct {
	l *SecondaryLabel
}

func (r *secondaryLabelRenderer) Layout(size fyne.Size) {
	r.l.provider.Move(fyne.NewPos(0, 0))
	r.l.provider.Resize(size)
}

func (r *secondaryLabelRenderer) MinSize() fyne.Size {
	return r.l.provider.MinSize()
}

func (r *secondaryLabelRenderer) Refresh() {
	r.l.syncSegments()
	r.l.provider.Refresh()
}

func (r *secondaryLabelRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.l.provider}
}

func (r *secondaryLabelRenderer) Destroy() {}

// ThemedRect renders a rectangle whose fill, stroke, and corner radius are
// re-evaluated from the active theme on every Refresh.
// When FillColor or StrokeColor is non-nil it takes precedence over FillName or StrokeName.
// When CornerRadiusSizeName is non-empty it takes precedence over CornerRadius.
type ThemedRect struct {
	widget.BaseWidget
	FillName             fyne.ThemeColorName
	FillColor            color.Color
	StrokeName           fyne.ThemeColorName
	StrokeColor          color.Color
	StrokeWidth          float32
	CornerRadius         float32
	CornerRadiusSizeName fyne.ThemeSizeName
	CornerRadiusScale    float32
	MinSizeOverride      fyne.Size
}

var _ fyne.Widget = (*ThemedRect)(nil)

// NewThemedRect creates a theme-reactive rectangle filled with fillName.
func NewThemedRect(fillName fyne.ThemeColorName) *ThemedRect {
	r := &ThemedRect{FillName: fillName}
	r.ExtendBaseWidget(r)
	return r
}

// NewThemedCardBg creates a theme-reactive card background matching standard list/grid cards.
func NewThemedCardBg() *ThemedRect {
	r := &ThemedRect{
		FillName:             theme.ColorNameBackground,
		StrokeName:           theme.ColorNameInputBorder,
		StrokeWidth:          1,
		CornerRadiusSizeName: theme.SizeNameInputRadius,
	}
	r.ExtendBaseWidget(r)
	return r
}

// NewThemedSurfaceRect creates a theme-reactive rounded surface rectangle with a fixed corner radius.
func NewThemedSurfaceRect(fillName fyne.ThemeColorName, cornerRadius float32) *ThemedRect {
	r := &ThemedRect{
		FillName:     fillName,
		CornerRadius: cornerRadius,
	}
	r.ExtendBaseWidget(r)
	return r
}

// NewThemedInputRadiusRect creates a theme-reactive rectangle using theme.SizeNameInputRadius.
func NewThemedInputRadiusRect(fillName fyne.ThemeColorName) *ThemedRect {
	r := &ThemedRect{
		FillName:             fillName,
		CornerRadiusSizeName: theme.SizeNameInputRadius,
	}
	r.ExtendBaseWidget(r)
	return r
}

// SetMinSize overrides the minimum size reported by the rectangle.
func (r *ThemedRect) SetMinSize(size fyne.Size) {
	r.MinSizeOverride = size
}

func (r *ThemedRect) MinSize() fyne.Size {
	r.ExtendBaseWidget(r)
	return r.BaseWidget.MinSize()
}

func (r *ThemedRect) resolveFill() color.Color {
	if r.FillColor != nil {
		return r.FillColor
	}
	if r.FillName != "" {
		return theme.Color(r.FillName)
	}
	return color.Transparent
}

func (r *ThemedRect) resolveStroke() color.Color {
	if r.StrokeColor != nil {
		return r.StrokeColor
	}
	if r.StrokeName != "" {
		return theme.Color(r.StrokeName)
	}
	return color.Transparent
}

func (r *ThemedRect) resolveCornerRadius() float32 {
	if r.CornerRadiusSizeName != "" {
		scale := r.CornerRadiusScale
		if scale <= 0 {
			scale = 1
		}
		return theme.Size(r.CornerRadiusSizeName) * scale
	}
	return r.CornerRadius
}

func (r *ThemedRect) CreateRenderer() fyne.WidgetRenderer {
	r.ExtendBaseWidget(r)
	rect := canvas.NewRectangle(r.resolveFill())
	rect.StrokeColor = r.resolveStroke()
	rect.StrokeWidth = r.StrokeWidth
	rect.CornerRadius = r.resolveCornerRadius()
	return &themedRectRenderer{w: r, rect: rect}
}

type themedRectRenderer struct {
	w    *ThemedRect
	rect *canvas.Rectangle
}

func (r *themedRectRenderer) Layout(size fyne.Size) {
	r.rect.Move(fyne.NewPos(0, 0))
	r.rect.Resize(size)
}

func (r *themedRectRenderer) MinSize() fyne.Size {
	return r.w.MinSizeOverride
}

func (r *themedRectRenderer) Refresh() {
	r.rect.FillColor = r.w.resolveFill()
	r.rect.StrokeColor = r.w.resolveStroke()
	r.rect.StrokeWidth = r.w.StrokeWidth
	r.rect.CornerRadius = r.w.resolveCornerRadius()
	r.rect.Refresh()
}

func (r *themedRectRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.rect}
}

func (r *themedRectRenderer) Destroy() {}

// ThemedCircle renders a circle whose fill and stroke are re-evaluated from the
// active theme on every Refresh.
// When FillColor or StrokeColor is non-nil it takes precedence over FillName or StrokeName.
type ThemedCircle struct {
	widget.BaseWidget
	FillName        fyne.ThemeColorName
	FillColor       color.Color
	StrokeName      fyne.ThemeColorName
	StrokeColor     color.Color
	StrokeWidth     float32
	MinSizeOverride fyne.Size
}

var _ fyne.Widget = (*ThemedCircle)(nil)

// NewStatusDot creates a circular status indicator with a fixed fill color and
// a theme-reactive outline stroke.
func NewStatusDot(fillColor color.Color, strokeName fyne.ThemeColorName, strokeWidth float32) *ThemedCircle {
	c := &ThemedCircle{
		FillColor:   fillColor,
		StrokeName:  strokeName,
		StrokeWidth: strokeWidth,
	}
	c.ExtendBaseWidget(c)
	return c
}

// SetMinSize overrides the minimum size reported by the circle.
func (c *ThemedCircle) SetMinSize(size fyne.Size) {
	c.MinSizeOverride = size
}

func (c *ThemedCircle) MinSize() fyne.Size {
	c.ExtendBaseWidget(c)
	return c.BaseWidget.MinSize()
}

func (c *ThemedCircle) resolveFill() color.Color {
	if c.FillColor != nil {
		return c.FillColor
	}
	if c.FillName != "" {
		return theme.Color(c.FillName)
	}
	return color.Transparent
}

func (c *ThemedCircle) resolveStroke() color.Color {
	if c.StrokeColor != nil {
		return c.StrokeColor
	}
	if c.StrokeName != "" {
		return theme.Color(c.StrokeName)
	}
	return color.Transparent
}

func (c *ThemedCircle) CreateRenderer() fyne.WidgetRenderer {
	c.ExtendBaseWidget(c)
	circle := canvas.NewCircle(c.resolveFill())
	circle.StrokeColor = c.resolveStroke()
	circle.StrokeWidth = c.StrokeWidth
	return &themedCircleRenderer{w: c, circle: circle}
}

type themedCircleRenderer struct {
	w      *ThemedCircle
	circle *canvas.Circle
}

func (r *themedCircleRenderer) Layout(size fyne.Size) {
	r.circle.Move(fyne.NewPos(0, 0))
	r.circle.Resize(size)
}

func (r *themedCircleRenderer) MinSize() fyne.Size {
	return r.w.MinSizeOverride
}

func (r *themedCircleRenderer) Refresh() {
	r.circle.FillColor = r.w.resolveFill()
	r.circle.StrokeColor = r.w.resolveStroke()
	r.circle.StrokeWidth = r.w.StrokeWidth
	r.circle.Refresh()
}

func (r *themedCircleRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.circle}
}

func (r *themedCircleRenderer) Destroy() {}
