//go:build windows

package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
)

type dropOverlay struct {
	window   fyne.Window
	root     fyne.CanvasObject
	cardBg   *canvas.Rectangle
	icon     *widget.Icon
	title    *widget.Label
	subtitle *widget.Label
	visible  bool
}

func newDropOverlay(w fyne.Window) *dropOverlay {
	backdrop := canvas.NewRectangle(color.NRGBA{R: 0, G: 0, B: 0, A: 145})

	cardMinSize := canvas.NewRectangle(color.Transparent)
	cardMinSize.SetMinSize(fyne.NewSize(400, 160))

	cardBg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
	cardBg.StrokeColor = theme.Color(theme.ColorNamePrimary)
	cardBg.StrokeWidth = 2
	cardBg.CornerRadius = theme.InputRadiusSize() * 2

	icon := widget.NewIcon(theme.DocumentSaveIcon())
	iconHolder := container.NewGridWrap(fyne.NewSize(40, 40), icon)

	title := widget.NewLabelWithStyle("", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	title.Wrapping = fyne.TextWrapWord

	subtitle := widget.NewLabelWithStyle("", fyne.TextAlignCenter, fyne.TextStyle{})
	subtitle.Wrapping = fyne.TextWrapWord

	cardContent := container.NewPadded(
		container.NewVBox(
			layout.NewSpacer(),
			container.NewCenter(iconHolder),
			title,
			subtitle,
			layout.NewSpacer(),
		),
	)
	card := container.NewStack(cardMinSize, cardBg, cardContent)
	root := container.NewStack(backdrop, container.NewCenter(card))

	return &dropOverlay{
		window:   w,
		root:     root,
		cardBg:   cardBg,
		icon:     icon,
		title:    title,
		subtitle: subtitle,
	}
}

// Update updates the overlay content and ensures it is displayed above all window content and dialogs.
// Must be called on the Fyne UI thread.
func (o *dropOverlay) Update(preview uicommon.DropPreview) {
	if o == nil {
		return
	}
	if !preview.IsSupported() {
		o.Hide()
		return
	}

	o.cardBg.FillColor = theme.Color(theme.ColorNameBackground)
	o.cardBg.StrokeColor = theme.Color(theme.ColorNamePrimary)

	switch preview.Kind {
	case uicommon.DropPreviewProfileArchive:
		o.icon.SetResource(theme.DocumentSaveIcon())
		o.title.SetText(lang.LocalizeKey("dnd.overlay.profile_archive.title", "Drop to import profile archive"))
		if preview.Detail != "" {
			o.subtitle.SetText(preview.Detail)
		} else {
			o.subtitle.SetText(lang.LocalizeKey("dnd.overlay.profile_archive.subtitle", "Import settings and mods from this .aupack file."))
		}
	case uicommon.DropPreviewSharedProfileURI:
		o.icon.SetResource(theme.ContentPasteIcon())
		o.title.SetText(lang.LocalizeKey("dnd.overlay.shared_profile.title", "Drop to import shared profile"))
		o.subtitle.SetText(lang.LocalizeKey("dnd.overlay.shared_profile.subtitle", "Import the profile from this Mod of Us link."))
	case uicommon.DropPreviewJoinGameURI:
		o.icon.SetResource(theme.LoginIcon())
		o.title.SetText(lang.LocalizeKey("dnd.overlay.join_game.title", "Drop to join room"))
		o.subtitle.SetText(lang.LocalizeKey("dnd.overlay.join_game.subtitle", "Launch Among Us and join this room."))
	case uicommon.DropPreviewArchiveURL:
		o.icon.SetResource(theme.DownloadIcon())
		o.title.SetText(lang.LocalizeKey("dnd.overlay.archive_url.title", "Drop to import profile from URL"))
		if preview.Detail != "" {
			o.subtitle.SetText(preview.Detail)
		} else {
			o.subtitle.SetText(lang.LocalizeKey("dnd.overlay.archive_url.subtitle", "Download and import a profile archive from this link."))
		}
	default:
		o.Hide()
		return
	}

	if o.window == nil || o.window.Canvas() == nil {
		return
	}
	winCanvas := o.window.Canvas()
	o.root.Move(fyne.NewPos(0, 0))
	o.root.Resize(winCanvas.Size())
	if !o.visible {
		winCanvas.Overlays().Add(o.root)
		o.visible = true
	}
	o.root.Refresh()
}

// Hide removes only this overlay from the window canvas overlay stack,
// preserving any overlays (such as confirmation dialogs) opened above it.
// Must be called on the Fyne UI thread.
func (o *dropOverlay) Hide() {
	if o == nil || !o.visible {
		return
	}
	if o.window != nil && o.window.Canvas() != nil {
		overlays := o.window.Canvas().Overlays()
		list := overlays.List()
		targetIdx := -1
		for i, item := range list {
			if item == o.root {
				targetIdx = i
				break
			}
		}
		if targetIdx >= 0 {
			type savedOverlay struct {
				obj  fyne.CanvasObject
				pos  fyne.Position
				size fyne.Size
			}
			var above []savedOverlay
			for _, item := range list[targetIdx+1:] {
				above = append(above, savedOverlay{
					obj:  item,
					pos:  item.Position(),
					size: item.Size(),
				})
			}
			overlays.Remove(o.root)
			for _, s := range above {
				overlays.Add(s.obj)
				s.obj.Resize(s.size)
				s.obj.Move(s.pos)
			}
		}
	}
	o.visible = false
}
