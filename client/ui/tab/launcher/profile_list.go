//go:build windows

package launcher

import (
	"errors"
	"fmt"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"os"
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

	"github.com/ikafly144/au_mod_installer/v2/client/core/profiles"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uicommon"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func (l *Launcher) setupProfileList() {
	l.profileList = widget.NewList(
		func() int {
			return len(l.profiles)
		},
		func() fyne.CanvasObject {
			img := l.newProfileIconCanvas(profile.Profile{}, launcherListThumbMinSize, uitheme.IconCornerRadius)
			imgBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
			imgBg.CornerRadius = uitheme.IconCornerRadius
			runningBadge := l.newRunningProfileBadge()
			runningBadge.Hide()
			imgArea := container.NewStack(imgBg, img, runningBadge)

			title := widget.NewLabel("Profile Name")
			title.TextStyle = fyne.TextStyle{Bold: true}
			title.SizeName = theme.SizeNameSubHeadingText
			title.Wrapping = fyne.TextWrapOff
			title.Truncation = fyne.TextTruncateEllipsis
			meta := widget.NewLabel("Last launched")
			meta.SizeName = theme.SizeNameCaptionText
			meta.TextStyle = fyne.TextStyle{Monospace: true}
			meta.Wrapping = fyne.TextWrapOff
			stats := widget.NewLabel("Mods and play time")
			stats.SizeName = theme.SizeNameCaptionText
			stats.Wrapping = fyne.TextWrapOff
			textArea := container.NewVBox(title, meta, stats)
			menuBtn := widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), nil)
			menuBtn.Importance = widget.LowImportance

			content := container.New(&launcherListItemLayout{
				minThumbSize: launcherListThumbMinSize,
				spacing:      theme.Padding(),
			},
				imgArea,
				menuBtn,
				container.NewPadded(textArea),
			)
			tappable := uicommon.NewTappableContainerWithSecondary(content, nil, nil)

			bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
			bg.StrokeColor = theme.Color(theme.ColorNameInputBorder)
			bg.StrokeWidth = 1
			bg.CornerRadius = theme.InputRadiusSize()

			return container.NewStack(bg, container.NewPadded(tappable))
		},
		func(id widget.ListItemID, item fyne.CanvasObject) {
			if id >= len(l.profiles) {
				return
			}
			prof := l.profiles[id]
			root := item.(*fyne.Container)
			bg := root.Objects[0].(*canvas.Rectangle)
			tappable := root.Objects[1].(*fyne.Container).Objects[0].(*uicommon.TappableContainer)
			content := tappable.Content.(*fyne.Container)

			imgArea := content.Objects[0].(*fyne.Container)
			img := imgArea.Objects[1].(*canvas.Image)
			runningBadge := imgArea.Objects[2]
			l.refreshProfileIconCanvas(img, prof, int(launcherListThumbMinSize))
			if l.state.Core.IsProfileRunning(prof.ID) {
				runningBadge.Show()
			} else {
				runningBadge.Hide()
			}

			textArea := content.Objects[2].(*fyne.Container).Objects[0].(*fyne.Container)
			title := textArea.Objects[0].(*widget.Label)
			meta := textArea.Objects[1].(*widget.Label)
			stats := textArea.Objects[2].(*widget.Label)
			menuBtn := content.Objects[1].(*widget.Button)
			title.SetText(prof.Name)
			meta.SetText(l.profileMetaText(prof))
			stats.SetText(lang.LocalizeKey("launcher.profile.stats", "Mods: {{.Mods}}  Play: {{.Duration}}", map[string]any{"Mods": len(prof.ModVersions), "Duration": formatPlayDuration(time.Duration(prof.PlayDurationNS))}))

			tappable.OnTapped = func() {
				l.profileList.Select(id)
			}
			tappable.OnSecondaryTapped = func(ev *fyne.PointEvent) {
				l.showProfileMenuAt(ev.AbsolutePosition, prof)
			}

			menuBtn.OnTapped = func() {
				l.showProfileMenuAt(fyne.CurrentApp().Driver().AbsolutePositionForObject(menuBtn).Add(fyne.NewPos(0, fyne.CanvasObject(menuBtn).Size().Height)), prof)
			}

			l.applyProfileBorderStyle(bg, prof.ID)
			bg.Refresh()
		},
	)

	l.profileList.OnSelected = func(id widget.ListItemID) {
		if id >= len(l.profiles) {
			return
		}
		l.selectedProfileID = l.profiles[id].ID
		_ = l.state.ActiveProfile.Set(l.selectedProfileID.String())
		l.checkLaunchState()
		l.refreshProfileGrid()
		l.profileList.Refresh()
	}
	l.profileList.OnUnselected = func(id widget.ListItemID) {
		l.selectedProfileID = uuid.Nil()
		l.checkLaunchState()
		l.refreshProfileGrid()
		l.profileList.Refresh()
	}
}

type launcherListItemLayout struct {
	minThumbSize float32
	spacing      float32
}

func (l *launcherListItemLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 3 {
		return
	}
	thumb := objects[0]
	menu := objects[1]
	body := objects[2]

	menuSize := menu.MinSize()
	menu.Resize(menuSize)
	menuX := size.Width - menuSize.Width
	if menuX < 0 {
		menuX = 0
	}
	menuY := (size.Height - menuSize.Height) / 2
	if menuY < 0 {
		menuY = 0
	}
	menu.Move(fyne.NewPos(menuX, menuY))

	thumbSide := max(size.Height, l.minThumbSize)
	maxThumbSide := size.Width - menuSize.Width - l.spacing*2
	if maxThumbSide < 0 {
		maxThumbSide = 0
	}
	if thumbSide > maxThumbSide {
		thumbSide = maxThumbSide
	}
	thumb.Resize(fyne.NewSize(thumbSide, thumbSide))
	// thumb.Move(fyne.NewPos(0, (size.Height-thumbSide)/2))

	bodyX := thumbSide + l.spacing
	bodyRight := menuX - l.spacing
	bodyWidth := bodyRight - bodyX
	if bodyWidth < 0 {
		bodyWidth = 0
	}
	body.Resize(fyne.NewSize(bodyWidth, size.Height))
	body.Move(fyne.NewPos(bodyX, 0))
}

func (l *launcherListItemLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if len(objects) < 3 {
		return fyne.NewSize(0, 0)
	}
	thumbMinSize := objects[0].MinSize()
	menuMinSize := objects[1].MinSize()
	bodyMinSize := objects[2].MinSize()

	thumbSide := max(l.minThumbSize, max(thumbMinSize.Width, thumbMinSize.Height))
	height := max(thumbSide, max(menuMinSize.Height, bodyMinSize.Height))
	width := thumbSide + l.spacing + bodyMinSize.Width + l.spacing + menuMinSize.Width
	return fyne.NewSize(width, height)
}

func (l *Launcher) setupProfileGrid() {
	l.profileGrid = container.New(&launcherProfileGridLayout{
		cardSize: fyne.NewSize(launcherGridCardWidth, launcherGridCardHeight),
		spacing:  theme.Padding(),
	})
	l.profileGridScroll = container.NewVScroll(l.profileGrid)
}

type launcherProfileGridLayout struct {
	cardSize fyne.Size
	spacing  float32
}

func (l *launcherProfileGridLayout) columnCount(width float32) int {
	if l.cardSize.Width <= 0 {
		return 1
	}
	cols := int((width + l.spacing) / (l.cardSize.Width + l.spacing))
	if cols < 1 {
		return 1
	}
	return cols
}

func (l *launcherProfileGridLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) == 0 {
		return
	}
	cols := l.columnCount(size.Width)

	gridWidth := float32(cols)*l.cardSize.Width + float32(cols-1)*l.spacing
	offsetX := (size.Width - gridWidth) / 2
	if offsetX < 0 {
		offsetX = 0
	}

	for i, obj := range objects {
		row := i / cols
		col := i % cols
		x := offsetX + float32(col)*(l.cardSize.Width+l.spacing)
		y := float32(row) * (l.cardSize.Height + l.spacing)
		obj.Move(fyne.NewPos(x, y))
		obj.Resize(l.cardSize)
	}
}

func (l *launcherProfileGridLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if l.cardSize.Width <= 0 || l.cardSize.Height <= 0 {
		return fyne.NewSize(0, 0)
	}
	if len(objects) == 0 {
		return fyne.NewSize(l.cardSize.Width, 0)
	}
	rows := len(objects)
	height := float32(rows)*l.cardSize.Height + float32(max(rows-1, 0))*l.spacing
	return fyne.NewSize(l.cardSize.Width, height)
}

func (l *Launcher) setupToolbar() {
	l.toggleViewButton = widget.NewButtonWithIcon("", theme.GridIcon(), func() {
		l.isGridView = !l.isGridView
		if l.isGridView {
			fyne.CurrentApp().Preferences().SetString(prefLauncherViewMode, viewModeGrid)
		} else {
			fyne.CurrentApp().Preferences().SetString(prefLauncherViewMode, viewModeList)
		}
		l.updateViewToggleButton()
		l.switchProfileView()
	})
	l.toggleViewButton.Importance = widget.LowImportance
	l.sortSelect = widget.NewSelect([]string{
		lang.LocalizeKey("launcher.sort.name", "Name"),
		lang.LocalizeKey("launcher.sort.playtime", "Play Time"),
		lang.LocalizeKey("launcher.sort.recent", "Recently Launched"),
	}, func(selected string) {
		switch selected {
		case lang.LocalizeKey("launcher.sort.playtime", "Play Time"):
			l.sortMode = profiles.SortModePlaytime
		case lang.LocalizeKey("launcher.sort.recent", "Recently Launched"):
			l.sortMode = profiles.SortModeRecent
		default:
			l.sortMode = profiles.SortModeName
		}
		fyne.CurrentApp().Preferences().SetString(prefLauncherSortMode, l.sortMode)
		l.refreshProfiles()
	})
	l.sortOrderButton = widget.NewButtonWithIcon("", theme.MoveDownIcon(), func() {
		l.sortDescending = !l.sortDescending
		fyne.CurrentApp().Preferences().SetBool(prefLauncherSortDescending, l.sortDescending)
		l.updateSortOrderButton()
		l.refreshProfiles()
	})
	l.sortOrderButton.Importance = widget.LowImportance
	l.sortSelect.SetSelected(l.sortModeLabel(l.sortMode))
	l.updateSortOrderButton()
	l.updateViewToggleButton()
}

func (l *Launcher) updateViewToggleButton() {
	if l.isGridView {
		l.toggleViewButton.SetIcon(theme.ListIcon())
		// l.toggleViewButton.SetText(lang.LocalizeKey("launcher.view.list", "List"))
		return
	}
	l.toggleViewButton.SetIcon(theme.GridIcon())
	// l.toggleViewButton.SetText(lang.LocalizeKey("launcher.view.grid", "Grid"))
}

func (l *Launcher) switchProfileView() {
	if l.profileViews == nil {
		return
	}
	if l.isGridView {
		l.refreshProfileGrid()
		l.profileGridScroll.Show()
		l.profileList.Hide()
		return
	}
	l.profileList.Show()
	l.profileGridScroll.Hide()
}

func (l *Launcher) refreshProfileGrid() {
	if l.profileGrid == nil || !l.isGridView {
		return
	}
	var items []fyne.CanvasObject
	for i, prof := range l.profiles {
		index := i
		p := prof

		iconSize := launcherGridIconAreaSize - launcherGridIconInset*2
		img := l.newProfileIconCanvas(p, iconSize, uitheme.InnerIconCornerRadius(launcherGridIconInset))

		text := widget.NewLabelWithStyle(prof.Name, fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
		text.Wrapping = fyne.TextWrapOff
		text.Truncation = fyne.TextTruncateEllipsis
		desc := uitheme.NewSecondaryText(l.profileMetaText(p), fyne.TextAlignLeading, 0.76)

		menuBtn := widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), nil)
		menuBtn.Importance = widget.LowImportance
		menuBtn.Resize(fyne.NewSquareSize(launcherGridMenuSize))
		menuBtn.Move(fyne.NewPos(
			launcherGridIconAreaSize-launcherGridMenuSize-launcherGridMenuInset,
			launcherGridMenuInset,
		))
		menuBtn.OnTapped = func() {
			l.showProfileMenuAt(fyne.CurrentApp().Driver().AbsolutePositionForObject(menuBtn).Add(fyne.NewPos(0, fyne.CanvasObject(menuBtn).Size().Height)), p)
		}

		runningBadge := l.newRunningProfileBadge()
		if !l.state.Core.IsProfileRunning(p.ID) {
			runningBadge.Hide()
		}

		iconAreaBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
		iconAreaBg.CornerRadius = uitheme.IconCornerRadius
		iconAreaBg.Resize(fyne.NewSquareSize(launcherGridIconAreaSize))
		iconAreaBg.SetMinSize(fyne.NewSquareSize(launcherGridIconAreaSize))
		img.Move(fyne.NewPos(launcherGridIconInset, launcherGridIconInset))
		img.Resize(fyne.NewSquareSize(iconSize))
		iconAreaSizer := canvas.NewRectangle(color.Transparent)
		iconAreaSizer.SetMinSize(fyne.NewSquareSize(launcherGridIconAreaSize))
		iconArea := container.NewStack(
			iconAreaSizer,
			container.NewWithoutLayout(iconAreaBg, img, menuBtn, runningBadge),
		)

		cardContent := container.NewBorder(
			nil,
			desc,
			nil,
			nil,
			container.NewVBox(
				container.New(
					layout.NewGridWrapLayout(
						fyne.NewSquareSize(launcherGridIconAreaSize),
					),
					iconArea,
				),
				text,
			),
		)
		tappable := uicommon.NewTappableContainerWithSecondary(cardContent, func() {
			l.profileList.Select(index)
		}, func(ev *fyne.PointEvent) {
			l.showProfileMenuAt(ev.AbsolutePosition, p)
		})

		bg := canvas.NewRectangle(theme.Color(theme.ColorNameBackground))
		bg.CornerRadius = theme.InputRadiusSize()
		l.applyProfileBorderStyle(bg, p.ID)

		items = append(items, container.NewStack(bg, container.NewPadded(tappable)))
	}
	if len(items) == 0 {
		items = append(items, container.NewCenter(widget.NewLabel(lang.LocalizeKey("launcher.no_profiles", "No profiles found."))))
	}
	fyne.Do(func() {
		l.profileGrid.Objects = items
		l.profileGrid.Refresh()
	})
}

func (l *Launcher) refreshProfiles() {
	l.profiles = l.state.ProfileManager.List()
	l.sortProfiles()
	l.profileList.Refresh()
	l.refreshProfileGrid()

	// Select active profile
	activeIDStr, _ := l.state.ActiveProfile.Get()
	if activeIDStr != "" {
		activeID, _ := uuid.Parse(activeIDStr)
		for i, p := range l.profiles {
			if p.ID == activeID {
				l.profileList.Select(i)
				break
			}
		}
	} else {
		l.profileList.UnselectAll()
		l.selectedProfileID = uuid.Nil()
		l.checkLaunchState()
		l.refreshProfileGrid()
	}
}

func (l *Launcher) sortProfiles() {
	profiles.Sort(l.profiles, l.sortMode, l.sortDescending)
}

func (l *Launcher) profileMetaText(p profile.Profile) string {
	if p.LastLaunchedAt.IsZero() {
		return lang.LocalizeKey("launcher.meta.never_launched", "Never launched")
	}
	return lang.LocalizeKey("launcher.meta.last_launched", "Last: {{.Date}}", map[string]any{
		"Date": p.LastLaunchedAt.Format("2006-01-02"),
	})
}

func (l *Launcher) updateSortOrderButton() {
	if l.sortDescending {
		l.sortOrderButton.SetIcon(theme.MoveDownIcon())
		return
	}
	l.sortOrderButton.SetIcon(theme.MoveUpIcon())
}

func (l *Launcher) sortModeLabel(mode string) string {
	switch mode {
	case profiles.SortModePlaytime:
		return lang.LocalizeKey("launcher.sort.playtime", "Play Time")
	case profiles.SortModeRecent:
		return lang.LocalizeKey("launcher.sort.recent", "Recently Launched")
	default:
		return lang.LocalizeKey("launcher.sort.name", "Name")
	}
}

func formatPlayDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSeconds := int64(d.Round(time.Second).Seconds())
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func (l *Launcher) showProfileMenuAt(pos fyne.Position, prof profile.Profile) {
	isBusy := l.state.Core.IsProfileBusy(prof.ID)
	editItem := fyne.NewMenuItem(lang.LocalizeKey("profile.edit", "Edit"), func() {
		l.openProfileEditor(prof)
	})
	syncItem := fyne.NewMenuItem(lang.LocalizeKey("profile.sync", "Sync (Clear & Re-download)"), func() {
		l.syncProfile(prof)
	})
	shareItem := fyne.NewMenuItem(lang.LocalizeKey("profile.share", "Share"), func() {
		l.shareProfile(prof)
	})
	openFolderItem := fyne.NewMenuItem(lang.LocalizeKey("profile.open_folder", "Open Folder"), func() {
		l.openProfileFolder(prof)
	})
	duplicateItem := fyne.NewMenuItem(lang.LocalizeKey("profile.duplicate", "Duplicate"), func() {
		l.showDuplicateDialog(prof)
	})
	deleteItem := fyne.NewMenuItem(lang.LocalizeKey("profile.delete", "Delete"), func() {
		l.deleteProfile(prof.ID)
	})
	if isBusy {
		editItem.Disabled = true
		syncItem.Disabled = true
		shareItem.Disabled = true
		openFolderItem.Disabled = true
		duplicateItem.Disabled = true
		deleteItem.Disabled = true
	}
	menu := fyne.NewMenu("",
		editItem,
		syncItem,
		shareItem,
		openFolderItem,
		duplicateItem,
		deleteItem,
	)
	widget.ShowPopUpMenuAtPosition(menu, l.state.Window.Canvas(), pos)
}

func (l *Launcher) openProfileFolder(prof profile.Profile) {
	dir, err := l.state.ProfileManager.ProfileDir(prof.ID)
	if err != nil {
		dialog.ShowError(err, l.state.Window)
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		dialog.ShowError(errors.New(lang.LocalizeKey("profile.error.failed_to_create_directory", "Failed to create profile directory: {{.Error}}", map[string]any{"Error": err.Error()})), l.state.Window)
		return
	}
	if err := l.state.ExplorerOpenFolder(dir); err != nil {
		dialog.ShowError(err, l.state.Window)
	}
}

// -- Profile Management Methods --
