//go:build windows

package topbar

import (
	"context"
	"errors"
	"image/color"
	"strings"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const maxDisplayNameRunes = 32

func (y *YouBar) showProfileEditDialog() {
	if y.state == nil || y.state.Window == nil {
		return
	}
	fs := y.friendsService()
	if fs == nil {
		return
	}

	prof := fs.Profile()
	selectedPreset := commonrest.DefaultAvatarPreset
	currentName := ""
	currentVisibility := commonrest.PresenceVisibilityFriends
	currentCode := ""
	if prof != nil {
		if prof.AvatarPreset != "" {
			selectedPreset = prof.AvatarPreset
		}
		currentName = prof.DisplayName
		if prof.PresenceVisibility != "" {
			currentVisibility = prof.PresenceVisibility
		}
		currentCode = prof.FriendCode
	}

	previewSlot := container.NewStack()
	updatePreview := func() {
		status := commonrest.PresenceStatusOnline
		if currentVisibility == commonrest.PresenceVisibilityInvisible {
			status = commonrest.PresenceStatusOffline
		}
		previewSlot.Objects = []fyne.CanvasObject{
			uicommon.NewPresetAvatarWidget(selectedPreset, status, 56, 15),
		}
		previewSlot.Refresh()
	}

	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder(lang.LocalizeKey("profile_edit.display_name_placeholder", "Enter display name..."))
	nameEntry.SetText(currentName)

	// Avatar preset grid (6 columns x 3 rows = 18 official colors)
	borders := make(map[string]*uitheme.ThemedRect, len(commonrest.ValidAvatarPresets))
	swatchGrid := container.NewGridWithColumns(6)
	for _, preset := range commonrest.ValidAvatarPresets {
		p := preset
		border := uitheme.NewThemedRect("")
		border.CornerRadius = uitheme.IconCornerRadius + 2
		border.StrokeWidth = 2
		if p == selectedPreset {
			border.StrokeName = theme.ColorNamePrimary
			border.StrokeColor = nil
		} else {
			border.StrokeName = ""
			border.StrokeColor = color.Transparent
		}
		borders[p] = border

		swatch := canvas.NewRectangle(uicommon.CrewmatePresetColor(p))
		swatch.CornerRadius = uitheme.IconCornerRadius
		swatch.SetMinSize(fyne.NewSquareSize(30))

		cell := container.NewStack(border, container.NewPadded(swatch))
		tap := uicommon.NewTappableContainer(cell, func() {
			if prev, ok := borders[selectedPreset]; ok {
				prev.StrokeName = ""
				prev.StrokeColor = color.Transparent
				prev.Refresh()
			}
			selectedPreset = p
			if cur, ok := borders[selectedPreset]; ok {
				cur.StrokeName = theme.ColorNamePrimary
				cur.StrokeColor = nil
				cur.Refresh()
			}
			updatePreview()
		})
		swatchGrid.Add(tap)
	}

	labelFriends := lang.LocalizeKey("profile_edit.visibility_friends", "Visible to Friends")
	labelInvisible := lang.LocalizeKey("profile_edit.visibility_invisible", "Invisible")
	visRadio := widget.NewRadioGroup([]string{labelFriends, labelInvisible}, func(sel string) {
		if sel == labelInvisible {
			currentVisibility = commonrest.PresenceVisibilityInvisible
		} else {
			currentVisibility = commonrest.PresenceVisibilityFriends
		}
		updatePreview()
	})
	if currentVisibility == commonrest.PresenceVisibilityInvisible {
		visRadio.SetSelected(labelInvisible)
	} else {
		visRadio.SetSelected(labelFriends)
	}
	updatePreview()

	codeValueLbl := widget.NewLabelWithStyle(currentCode, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true, Bold: true})
	if currentCode == "" {
		codeValueLbl.SetText(lang.LocalizeKey("settings.modofus_account.unavailable", "Unavailable"))
	}
	var copyBtn *widget.Button
	copyBtn = widget.NewButtonWithIcon(
		lang.LocalizeKey("common.copy", "Copy"),
		theme.ContentCopyIcon(),
		func() {
			if currentCode == "" {
				return
			}
			fyne.CurrentApp().Clipboard().SetContent(currentCode)
			copyBtn.SetText(lang.LocalizeKey("common.copied", "Copied"))
		},
	)
	copyBtn.Importance = widget.LowImportance
	if currentCode == "" {
		copyBtn.Disable()
	}

	var rotating bool
	var rotateBtn *widget.Button
	rotateBtn = widget.NewButtonWithIcon(
		lang.LocalizeKey("profile_edit.rotate_code", "Rotate Code"),
		theme.ViewRefreshIcon(),
		func() {
			if rotating {
				return
			}
			dialog.ShowConfirm(
				lang.LocalizeKey("profile_edit.rotate_confirm_title", "Rotate Friend Code"),
				lang.LocalizeKey("profile_edit.rotate_confirm_message", "Generate a new friend code? The old code will stop working."),
				func(confirm bool) {
					if !confirm || rotating {
						return
					}
					rotating = true
					rotateBtn.Disable()
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						res, err := fs.RotateFriendCode(ctx)
						fyne.Do(func() {
							rotating = false
							rotateBtn.Enable()
							if err != nil {
								y.state.ShowErrorDialog(errors.New(lang.LocalizeKey("profile_edit.rotate_failed", "Failed to rotate friend code.")))
								return
							}
							if res != nil {
								currentCode = res.FriendCode
								codeValueLbl.SetText(currentCode)
								copyBtn.Enable()
								copyBtn.SetText(lang.LocalizeKey("common.copy", "Copy"))
							}
							y.Refresh()
						})
					}()
				},
				y.state.Window,
			)
		},
	)
	rotateBtn.Importance = widget.LowImportance

	var d *uicommon.ClosableDialog
	saveBtn := widget.NewButton(lang.LocalizeKey("common.save", "Save"), func() {
		name := strings.TrimSpace(nameEntry.Text)
		if name == "" {
			y.state.ShowErrorDialog(errors.New(lang.LocalizeKey("profile_edit.display_name_empty", "Display name cannot be empty.")))
			return
		}
		if utf8.RuneCountInString(name) > maxDisplayNameRunes {
			y.state.ShowErrorDialog(errors.New(lang.LocalizeKey("profile_edit.display_name_too_long", "Display name must be 32 characters or fewer.")))
			return
		}
		preset := selectedPreset
		vis := currentVisibility
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := fs.UpdateProfile(ctx, commonrest.UpdateProfileRequest{
				DisplayName:        &name,
				AvatarPreset:       &preset,
				PresenceVisibility: &vis,
			})
			fyne.Do(func() {
				if err != nil {
					y.state.ShowErrorDialog(errors.New(lang.LocalizeKey("profile_edit.save_failed", "Failed to save profile.")))
					return
				}
				if d != nil {
					d.Hide()
				}
				y.Refresh()
			})
		}()
	})
	saveBtn.Importance = widget.HighImportance

	form := container.NewVBox(
		container.NewCenter(previewSlot),
		widget.NewLabelWithStyle(lang.LocalizeKey("profile_edit.display_name_label", "Display Name"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		nameEntry,
		widget.NewLabelWithStyle(lang.LocalizeKey("profile_edit.avatar_label", "Avatar Color"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		swatchGrid,
		widget.NewLabelWithStyle(lang.LocalizeKey("profile_edit.visibility_label", "Presence Visibility"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		visRadio,
		widget.NewSeparator(),
		widget.NewLabelWithStyle(lang.LocalizeKey("topbar.you.friend_code", "Friend Code"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		container.NewBorder(nil, nil, nil, container.NewHBox(copyBtn, rotateBtn), codeValueLbl),
		widget.NewSeparator(),
		container.NewBorder(nil, nil, nil, saveBtn, container.NewStack()),
	)

	d = uicommon.NewClosableDialog(
		lang.LocalizeKey("profile_edit.title", "Edit Profile"),
		container.NewVScroll(container.NewPadded(form)),
		y.state.Window,
	)
	d.Resize(fyne.NewSize(420, 520))
	d.Show()
}
