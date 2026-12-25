//go:build windows

package launcher

import (
	"errors"
	"fmt"
	_ "image/gif"
	_ "image/jpeg"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func (l *Launcher) createProfile() {
	baseName := lang.LocalizeKey("launcher.profile.default_name", "New Profile")
	name := baseName
	counter := 1
	existing := l.state.ProfileManager.List()
	for {
		found := false
		for _, prof := range existing {
			if prof.Name == name {
				found = true
				break
			}
		}
		if !found {
			break
		}
		counter++
		name = fmt.Sprintf("%s (%d)", baseName, counter)
	}

	prof := profile.Profile{
		ID:          uuid.New(),
		Name:        name,
		ModVersions: map[string]modmgr.ModVersion{},
		UpdatedAt:   time.Now(),
	}
	prof.SetLobbyUtilsEnabled(true)

	if err := l.state.ProfileManager.Add(prof); err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	l.refreshProfiles()

	// Select the new profile
	for i, pr := range l.profiles {
		if pr.ID == prof.ID {
			l.profileList.Select(i)
			break
		}
	}

	l.openProfileEditor(prof)
}

func (l *Launcher) deleteProfile(id uuid.UUID) {
	if id == uuid.Nil() {
		return
	}

	dialog.ShowConfirm(lang.LocalizeKey("profile.delete_confirm_title", "Delete Profile"), lang.LocalizeKey("profile.delete_confirm_message", "Are you sure you want to delete this profile?"), func(confirm bool) {
		if !confirm {
			return
		}

		if err := l.state.ProfileManager.Remove(id); err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		l.invalidateProfileIconCache(id)
		l.refreshProfiles()
		l.profileList.UnselectAll()
	}, l.state.Window)
}

func (l *Launcher) showDuplicateDialog(prof profile.Profile) {
	entry := widget.NewEntry()
	entry.SetText(prof.Name + " - Copy")
	entry.Validator = func(s string) error {
		if s == "" {
			return os.ErrInvalid
		}
		return nil
	}

	d := dialog.NewForm(lang.LocalizeKey("profile.duplicate_title", "Duplicate Profile"), lang.LocalizeKey("common.save", "Save"), lang.LocalizeKey("common.cancel", "Cancel"), []*widget.FormItem{
		widget.NewFormItem(lang.LocalizeKey("profile.name", "Profile Name"), entry),
	}, func(confirm bool) {
		if !confirm {
			return
		}
		newName := entry.Text

		newProf := prof.Clone()
		newProf.ID = uuid.New()
		newProf.Name = newName
		newProf.UpdatedAt = time.Now()

		if err := l.state.ProfileManager.Add(newProf); err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
		if err != nil {
			dialog.ShowError(err, l.state.Window)
			return
		}
		if len(iconPNG) > 0 {
			if err := l.state.ProfileManager.SaveIconPNG(newProf.ID, iconPNG); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
		}
		l.refreshProfiles()
	}, l.state.Window)
	d.Resize(fyne.NewSize(400, 200))
	d.Show()
}

func (l *Launcher) openProfileEditor(prof profile.Profile) {
	currentProfile := prof.Clone()
	currentProfile.NormalizeBundledMods()

	var saveBtn *widget.Button
	var removeIconBtn *widget.Button
	var d *dialog.CustomDialog
	nameEntry := widget.NewEntry()
	nameEntry.SetText(currentProfile.Name)
	nameEntry.OnChanged = func(s string) {
		if nameEntry.Validate() != nil {
			saveBtn.Disable()
		} else {
			saveBtn.Enable()
		}
	}
	nameEntry.Validator = func(s string) (err error) {
		if s == "" {
			return errors.New(lang.LocalizeKey("profile.error_name_empty", "Profile name cannot be empty"))
		}
		return nil
	}
	nameForm := widget.NewForm(widget.NewFormItem(lang.LocalizeKey("profile.name", "Profile Name"), nameEntry))

	lastLaunchedText := lang.LocalizeKey("profile.stats.never_launched", "Last Launch: Never")
	if !currentProfile.LastLaunchedAt.IsZero() {
		lastLaunchedText = lang.LocalizeKey("profile.stats.last_launched", "Last Launch: {{.Date}}", map[string]any{
			"Date": currentProfile.LastLaunchedAt.Format("2006-01-02 15:04:05"),
		})
	}
	playDurationText := lang.LocalizeKey("profile.stats.play_time", "Play Time: {{.Duration}}", map[string]any{
		"Duration": formatPlayDuration(currentProfile.PlayDuration()),
	})
	statsContent := container.NewVBox(
		widget.NewLabel(lastLaunchedText),
		widget.NewLabel(playDurationText),
	)
	statsCard := widget.NewCard(lang.LocalizeKey("profile.stats.title", "Play Stats"), "", statsContent)

	currentIconPNG, err := l.state.ProfileManager.LoadIconPNG(currentProfile.ID)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		currentIconPNG = nil
	}
	selectedIconPNG := []byte(nil)
	removeIcon := false

	iconPlaceholder := l.newProfileIconCanvasFromPNG(currentIconPNG, 128, uitheme.IconCornerRadius)
	selectIconBtn := widget.NewButtonWithIcon(lang.LocalizeKey("profile.icon.select", "Select Icon"), theme.FolderOpenIcon(), func() {
		l.showProfileIconSelectionDialog(currentProfile, func(iconPNG []byte) {
			selectedIconPNG = iconPNG
			currentIconPNG = iconPNG
			removeIcon = false
			l.refreshProfileIconCanvasFromPNG(iconPlaceholder, currentIconPNG, 128)
			removeIconBtn.Enable()
		})
	})
	removeIconBtn = widget.NewButtonWithIcon(lang.LocalizeKey("profile.icon.remove", "Remove Icon"), theme.DeleteIcon(), func() {
		selectedIconPNG = nil
		currentIconPNG = nil
		removeIcon = true
		l.refreshProfileIconCanvasFromPNG(iconPlaceholder, currentIconPNG, 128)
		removeIconBtn.Disable()
	})
	if len(currentIconPNG) == 0 {
		removeIconBtn.Disable()
	}
	iconArea := container.NewVBox(
		container.NewCenter(iconPlaceholder),
		container.NewGridWithRows(2, selectIconBtn, removeIconBtn),
	)

	modListBox := container.NewVBox()
	var modThumbs map[string]*canvas.Image
	updatesAvailable := make(map[string]string) // ModID -> LatestVersionID
	var applyLatestBtn *widget.Button
	var content *fyne.Container
	var scroll *container.Scroll
	var refreshModList func()

	applyLatestBtn = widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.apply_latest", "Apply Latest Version"),
		theme.DownloadIcon(),
		func() {
			if len(updatesAvailable) == 0 {
				return
			}
			updated := false
			for modID, latestID := range updatesAvailable {
				version, fetchErr := l.state.Rest.GetModVersion(modID, latestID)
				if fetchErr != nil {
					if updated {
						refreshModList()
					}
					dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_fetch_latest_version", "Failed to fetch latest version for {{.ModID}}:{{.VersionID}}: {{.Error}}", map[string]any{"ModID": modID, "VersionID": latestID, "Error": fetchErr.Error()})), l.state.Window)
					return
				}
				currentProfile.AddModVersion(*version)
				delete(updatesAvailable, modID)
				updated = true
			}
			applyLatestBtn.Hide()
			refreshModList()
		},
	)
	applyLatestBtn.Hide()
	initialLobbyUtils := currentProfile.IsLobbyUtilsEnabled()
	currentProfile.SetLobbyUtilsEnabled(initialLobbyUtils)
	lobbyUtilsCheck := widget.NewCheck(
		lang.LocalizeKey("profile.lobby_utils.enabled", "Enable Launcher Features"),
		func(b bool) {
			currentProfile.SetLobbyUtilsEnabled(b)
		},
	)
	lobbyUtilsCheck.SetChecked(initialLobbyUtils)

	refreshModList = func() {
		versions := currentProfile.Versions()
		modThumbs = make(map[string]*canvas.Image, len(versions))
		objects := make([]fyne.CanvasObject, 0, len(versions)*2)
		for i, v := range versions {
			if i > 0 {
				objects = append(objects, widget.NewSeparator())
			}
			modID := v.ModID
			thumb := l.newModThumbnailCanvas(modID, 64, uitheme.IconCornerRadius)
			modThumbs[modID] = thumb
			l.ensureModThumbnailLoaded(modID, func() {
				if currentThumb, ok := modThumbs[modID]; ok {
					l.refreshModThumbnailCanvas(currentThumb, modID, 64)
				}
			})
			thumbBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
			thumbBg.CornerRadius = uitheme.IconCornerRadius
			thumbArea := container.NewCenter(container.NewStack(thumbBg, container.NewCenter(thumb)))

			label := widget.NewLabel(v.ModID + " (" + v.VersionID + ")")
			label.Wrapping = fyne.TextWrapOff
			label.Truncation = fyne.TextTruncateEllipsis
			textObjs := []fyne.CanvasObject{label}
			buttonObjs := make([]fyne.CanvasObject, 0, 2)

			if latestID, ok := updatesAvailable[modID]; ok {
				badge := widget.NewLabel(lang.LocalizeKey("repository.update_available", "Update Available") + " (" + latestID + ")")
				badge.Importance = widget.WarningImportance
				badge.Wrapping = fyne.TextWrapOff
				badge.Truncation = fyne.TextTruncateEllipsis
				textObjs = append(textObjs, badge)

				latestVersionID := latestID
				updateBtn := widget.NewButtonWithIcon("", theme.DownloadIcon(), func() {
					version, fetchErr := l.state.Rest.GetModVersion(modID, latestVersionID)
					if fetchErr != nil {
						dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_fetch_latest_version", "Failed to fetch latest version for {{.ModID}}:{{.VersionID}}: {{.Error}}", map[string]any{"ModID": modID, "VersionID": latestVersionID, "Error": fetchErr.Error()})), l.state.Window)
						return
					}
					currentProfile.AddModVersion(*version)
					delete(updatesAvailable, modID)
					if len(updatesAvailable) == 0 {
						applyLatestBtn.Hide()
					}
					refreshModList()
				})
				buttonObjs = append(buttonObjs, updateBtn)
			}

			deleteBtn := widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
				currentProfile.RemoveModVersion(modID)
				delete(updatesAvailable, modID)
				if len(updatesAvailable) == 0 {
					applyLatestBtn.Hide()
				}
				refreshModList()
			})
			buttonObjs = append(buttonObjs, deleteBtn)

			textArea := container.NewVBox(textObjs...)
			buttonsArea := container.NewHBox(buttonObjs...)
			row := container.New(layout.NewBorderLayout(nil, nil, thumbArea, buttonsArea),
				thumbArea,
				buttonsArea,
				container.NewPadded(textArea),
			)
			objects = append(objects, container.NewPadded(row))
		}
		modListBox.Objects = objects
		modListBox.Refresh()
		if content != nil {
			content.Refresh()
		}
		if scroll != nil {
			scroll.Refresh()
		}
	}

	addModBtn := widget.NewButtonWithIcon(lang.LocalizeKey("profile.add_mod", "Add Mod"), theme.ContentAddIcon(), func() {
		l.showAddModDialog(func(addedMods []modmgr.ModVersion) {
			for _, m := range addedMods {
				currentProfile.AddModVersion(m)
			}
			refreshModList()
		})
	})

	saveBtn = widget.NewButtonWithIcon(lang.LocalizeKey("common.save", "Save"), theme.DocumentSaveIcon(),
		func() {
			if err := nameForm.Validate(); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			newName := nameEntry.Text
			if err := nameEntry.Validate(); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}

			oldID := prof.ID
			currentProfile.Name = newName
			currentProfile.UpdatedAt = time.Now()

			if err := l.state.ProfileManager.Add(currentProfile); err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			if removeIcon && selectedIconPNG == nil {
				if err := l.state.ProfileManager.RemoveIcon(currentProfile.ID); err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				l.invalidateProfileIconCache(currentProfile.ID)
			}
			if selectedIconPNG != nil {
				if err := l.state.ProfileManager.SaveIconPNG(currentProfile.ID, selectedIconPNG); err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				l.invalidateProfileIconCache(currentProfile.ID)
			}

			if oldID != currentProfile.ID {
				if err := l.state.ProfileManager.Remove(oldID); err != nil {
					slog.Warn("Failed to remove old profile", "error", err)
				}
				l.invalidateProfileIconCache(oldID)
			}

			l.refreshProfiles()
			for i, pr := range l.profiles {
				if pr.ID == currentProfile.ID {
					l.profileList.Select(i)
					break
				}
			}
			d.Dismiss()
		})

	content = container.NewVBox(
		container.NewBorder(
			nil,
			nil,
			iconArea,
			nil,
			container.NewBorder(
				nil,
				statsCard,
				nil,
				nil,
				nameForm,
			),
		),
		widget.NewSeparator(),
		lobbyUtilsCheck,
		widget.NewSeparator(),
		container.NewBorder(
			nil,
			nil,
			widget.NewLabel(lang.LocalizeKey("profile.mods", "Mods")),
			applyLatestBtn,
		),
		modListBox,
		addModBtn,
	)
	scroll = container.NewVScroll(container.NewPadded(content))
	refreshModList()

	installed := make(map[string]string)
	for _, v := range currentProfile.Versions() {
		if v.ModID == modmgr.ModIDLobbyUtils {
			continue
		}
		installed[v.ModID] = v.VersionID
	}
	if len(installed) > 0 && l.state.Rest != nil {
		go func(installed map[string]string) {
			updates, err := l.state.Rest.CheckForUpdates(installed)
			if err != nil {
				return
			}
			fyne.Do(func() {
				for modID, latest := range updates {
					if currentVer, ok := currentProfile.ModVersions[modID]; ok && currentVer.VersionID == installed[modID] {
						updatesAvailable[modID] = latest.VersionID
					}
				}
				if len(updatesAvailable) > 0 {
					applyLatestBtn.Show()
				} else {
					applyLatestBtn.Hide()
				}
				refreshModList()
			})
		}(installed)
	}

	d = dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("profile.edit_title", "Edit Profile"),
		scroll,
		l.state.Window,
	)
	d.SetButtons([]fyne.CanvasObject{
		widget.NewButtonWithIcon(lang.LocalizeKey("common.cancel", "Cancel"), theme.CancelIcon(), func() {
			d.Dismiss()
		}),
		saveBtn,
	})
	d.Resize(fyne.NewSize(500, 600))
	d.Show()
}

func (l *Launcher) showProfileIconSelectionDialog(prof profile.Profile, onSelect func([]byte)) {
	var d *dialog.CustomDialog
	selectFromExplorerBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("profile.icon.select_from_explorer", "Choose from Explorer"),
		theme.FolderOpenIcon(),
		func() {
			iconPNG, err := l.pickProfileIconFromExplorer()
			if err != nil {
				dialog.ShowError(err, l.state.Window)
				return
			}
			if len(iconPNG) == 0 {
				return
			}
			if onSelect != nil {
				onSelect(iconPNG)
			}
			d.Dismiss()
		},
	)

	modIDSet := map[string]struct{}{}
	modIDs := make([]string, 0, len(prof.Versions()))
	for _, version := range prof.Versions() {
		if version.ModID == "" {
			continue
		}
		if _, exists := modIDSet[version.ModID]; exists {
			continue
		}
		modIDSet[version.ModID] = struct{}{}
		modIDs = append(modIDs, version.ModID)
	}
	sort.Strings(modIDs)

	modsLabel := widget.NewLabelWithStyle(
		lang.LocalizeKey("profile.icon.select_from_mod_thumbnails", "Choose from MOD thumbnails"),
		fyne.TextAlignLeading,
		fyne.TextStyle{Bold: true},
	)

	var modArea fyne.CanvasObject
	if len(modIDs) == 0 {
		modArea = widget.NewLabel(lang.LocalizeKey("profile.icon.no_mods_in_profile", "No MODs in this profile."))
	} else {
		modGrid := container.NewGridWrap(fyne.NewSize(130, 148))
		for _, modID := range modIDs {
			thumb := l.newModThumbnailCanvas(modID, 88, uitheme.IconCornerRadius)
			l.ensureModThumbnailLoaded(modID, modGrid.Refresh)
			thumbBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
			thumbBg.CornerRadius = uitheme.IconCornerRadius

			name := widget.NewLabel(modID)
			name.Alignment = fyne.TextAlignCenter
			name.Wrapping = fyne.TextWrapOff
			name.Truncation = fyne.TextTruncateEllipsis

			itemBody := container.NewVBox(
				container.NewCenter(container.NewStack(thumbBg, container.NewCenter(thumb))),
				name,
			)
			item := uicommon.NewTappableContainer(itemBody, func() {
				iconPNG, err := l.profileIconPNGFromModThumbnail(modID)
				if err != nil {
					dialog.ShowError(err, l.state.Window)
					return
				}
				if onSelect != nil {
					onSelect(iconPNG)
				}
				d.Dismiss()
			})

			itemBg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
			itemBg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
			itemBg.StrokeWidth = 1
			itemBg.CornerRadius = theme.InputRadiusSize()
			modGrid.Add(container.NewStack(itemBg, container.NewPadded(item)))
		}
		scroll := container.NewVScroll(modGrid)
		scroll.SetMinSize(fyne.NewSize(0, 300))
		modArea = scroll
	}

	content := container.NewVBox(
		widget.NewLabel(lang.LocalizeKey("profile.icon.select_source_hint", "Select how to choose the profile icon.")),
		selectFromExplorerBtn,
		widget.NewSeparator(),
		modsLabel,
		modArea,
	)

	d = dialog.NewCustom(
		lang.LocalizeKey("profile.icon.select_source_title", "Select Profile Icon"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		content,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(560, 500))
	d.Show()
}

func (l *Launcher) showAddModDialog(onAdd func([]modmgr.ModVersion)) {
	contentBox := container.NewVBox()
	scroll := container.NewVScroll(contentBox)

	// Create dialog first
	var d *dialog.CustomDialog

	buildItem := func(modID, title, subtitle string, onTap func()) fyne.CanvasObject {
		thumb := l.newModThumbnailCanvas(modID, 80, uitheme.IconCornerRadius)
		l.ensureModThumbnailLoaded(modID, func() {
			l.refreshModThumbnailCanvas(thumb, modID, 80)
		})
		thumbBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
		thumbBg.CornerRadius = uitheme.IconCornerRadius
		thumbArea := container.NewCenter(container.NewStack(thumbBg, container.NewCenter(thumb)))

		titleLabel := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		titleLabel.Wrapping = fyne.TextWrapOff
		titleLabel.Truncation = fyne.TextTruncateEllipsis
		subtitleLabel := widget.NewLabel(subtitle)
		subtitleLabel.Wrapping = fyne.TextWrapOff
		subtitleLabel.Truncation = fyne.TextTruncateEllipsis
		textContainer := container.NewVBox(titleLabel, subtitleLabel)

		itemContent := container.New(layout.NewBorderLayout(nil, nil, thumbArea, nil),
			thumbArea,
			container.NewPadded(textContainer),
		)

		card := uicommon.NewTappableContainer(itemContent, onTap)
		bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
		bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
		bg.StrokeWidth = 1
		bg.CornerRadius = theme.InputRadiusSize()
		return container.NewStack(bg, container.NewPadded(card))
	}

	go func() {
		modIDs, err := l.state.Rest.GetModIDs(100, "", "")
		if err != nil {
			fyne.Do(func() {
				dialog.ShowError(err, l.state.Window)
			})
			return
		}
		filteredIDs := make([]string, 0, len(modIDs))
		for _, id := range modIDs {
			if id == modmgr.ModIDLobbyUtils {
				continue
			}
			filteredIDs = append(filteredIDs, id)
		}
		modIDs = filteredIDs
		fyne.Do(func() {
			contentBox.Objects = nil
			for range modIDs {
				contentBox.Add(buildItem("", lang.LocalizeKey("profile.loading_mod", "Loading mod details..."), "", nil))
			}
			endLabel := uitheme.NewSecondaryLabelWithStyle(lang.LocalizeKey("common.scroll_end_reached", "Reached the bottom."), fyne.TextAlignCenter, fyne.TextStyle{})
			contentBox.Add(container.NewCenter(endLabel))
			contentBox.Refresh()
		})

		for i, modID := range modIDs {
			go func(index int, id string) {
				mod, fetchErr := l.state.Rest.GetMod(id)
				fyne.Do(func() {
					if index >= len(contentBox.Objects) {
						return
					}
					if fetchErr != nil || mod == nil {
						if fetchErr != nil {
							slog.Warn("Failed to fetch mod details", "modID", id, "error", fetchErr)
						}
						title := lang.LocalizeKey("profile.failed_mod", "Failed to load mod '{{.ID}}'", map[string]any{"ID": id})
						subtitle := lang.LocalizeKey("profile.failed_mod_description", "Reopen this dialog to retry")
						contentBox.Objects[index] = buildItem(id, title, subtitle, nil)
						contentBox.Refresh()
						return
					}

					contentBox.Objects[index] = buildItem(mod.ID, mod.Name, mod.Author, func() {
						detailsDialog := l.newModDetailsDialog(mod, func(v modmgr.ModVersion) {
							onAdd([]modmgr.ModVersion{v})
							d.Dismiss()
						})
						detailsDialog.Show()
					})
					contentBox.Refresh()
				})
			}(i, modID)
		}
	}()

	d = dialog.NewCustom(
		lang.LocalizeKey("profile.add_mod_title", "Add Mods"),
		lang.LocalizeKey("common.cancel", "Cancel"),
		scroll,
		l.state.Window,
	)
	d.Resize(fyne.NewSize(600, 600))
	d.Show()
}

func (l *Launcher) newModDetailsDialog(mod *modmgr.Mod, onSelect func(modmgr.ModVersion)) *dialog.CustomDialog {
	loading := widget.NewProgressBarInfinite()
	loading.Start()

	type versionRow struct {
		versionID string
		version   *modmgr.ModVersion
		err       error
		loading   bool
	}

	var rows []versionRow
	var d *dialog.CustomDialog

	versionList := widget.NewList(
		func() int { return len(rows) },
		func() fyne.CanvasObject {
			return widget.NewButton("ver", nil)
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id >= len(rows) {
				return
			}
			row := rows[id]
			btn := item.(*widget.Button)

			btn.OnTapped = nil
			btn.Disable()

			switch {
			case row.loading:
				btn.SetText(lang.LocalizeKey("profile.loading_version", "Loading version '{{.ID}}'...", map[string]any{"ID": row.versionID}))
			case row.err != nil:
				btn.SetText(lang.LocalizeKey("profile.failed_version", "Failed to load version '{{.ID}}'", map[string]any{"ID": row.versionID}))
			case row.version != nil:
				btn.SetText(row.version.VersionID)
				btn.Enable()
				version := *row.version
				btn.OnTapped = func() {
					d.Dismiss()
					onSelect(version)
				}
			default:
				btn.SetText(lang.LocalizeKey("profile.unavailable_version", "Version '{{.ID}}' unavailable", map[string]any{"ID": row.versionID}))
			}
		},
	)

	description := widget.NewRichTextFromMarkdown(mod.Description)
	content := container.NewBorder(description,
		loading, nil, nil,
		description,
		loading,
		versionList,
	)

	d = dialog.NewCustom(mod.Name, lang.LocalizeKey("common.cancel", "Cancel"), content, l.state.Window)
	d.Resize(fyne.NewSize(400, 300))

	go func() {
		v, err := l.state.Rest.GetModVersionIDs(mod.ID, 100, "")
		if err != nil {
			fyne.Do(func() {
				d.Hide()
				dialog.ShowError(err, l.state.Window)
			})
			return
		}
		fyne.Do(func() {
			rows = make([]versionRow, len(v))
			for i, versionID := range v {
				rows[i] = versionRow{
					versionID: versionID,
					loading:   true,
				}
			}
			versionList.Refresh()
		})

		var wg sync.WaitGroup
		for i, id := range v {
			wg.Add(1)
			go func(index int, versionID string) {
				defer wg.Done()
				version, fetchErr := l.state.Rest.GetModVersion(mod.ID, versionID)
				fyne.Do(func() {
					if index >= len(rows) {
						return
					}
					rows[index].loading = false
					rows[index].err = fetchErr
					if fetchErr == nil && version != nil {
						rows[index].version = version
					}
					versionList.RefreshItem(index)
				})
			}(i, id)
		}
		wg.Wait()
		fyne.Do(loading.Hide)
	}()
	return d
}
