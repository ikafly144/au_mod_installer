//go:build windows

package uicommon

import (
	"image/color"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"

	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

var crewmatePresetColors = map[string]color.NRGBA{
	"crewmate_red":    {R: 197, G: 17, B: 17, A: 255},
	"crewmate_blue":   {R: 19, G: 46, B: 209, A: 255},
	"crewmate_green":  {R: 17, G: 127, B: 45, A: 255},
	"crewmate_pink":   {R: 237, G: 84, B: 186, A: 255},
	"crewmate_orange": {R: 239, G: 125, B: 13, A: 255},
	"crewmate_yellow": {R: 245, G: 245, B: 87, A: 255},
	"crewmate_black":  {R: 63, G: 71, B: 78, A: 255},
	"crewmate_white":  {R: 214, G: 224, B: 240, A: 255},
	"crewmate_purple": {R: 107, G: 47, B: 187, A: 255},
	"crewmate_brown":  {R: 113, G: 73, B: 30, A: 255},
	"crewmate_cyan":   {R: 56, G: 254, B: 220, A: 255},
	"crewmate_lime":   {R: 80, G: 239, B: 57, A: 255},
	"crewmate_maroon": {R: 107, G: 43, B: 60, A: 255},
	"crewmate_rose":   {R: 236, G: 192, B: 211, A: 255},
	"crewmate_banana": {R: 255, G: 253, B: 190, A: 255},
	"crewmate_gray":   {R: 117, G: 133, B: 147, A: 255},
	"crewmate_tan":    {R: 145, G: 136, B: 119, A: 255},
	"crewmate_coral":  {R: 215, G: 100, B: 100, A: 255},
}

// CrewmatePresetColor returns the body color for one of the 18 Among Us avatar presets.
func CrewmatePresetColor(preset string) color.NRGBA {
	if c, ok := crewmatePresetColors[strings.ToLower(strings.TrimSpace(preset))]; ok {
		return c
	}
	return crewmatePresetColors[commonrest.DefaultAvatarPreset]
}

// PresenceStatusColor maps a unified presence status string to its indicator color.
func PresenceStatusColor(status string) color.Color {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case commonrest.PresenceStatusOnline, commonrest.PresenceStatusInMenu, commonrest.PresenceStatusInLobby, commonrest.PresenceStatusInGame:
		return discordStatusOnlineColor
	case "idle", "streaming":
		return discordStatusIdleColor
	case "dnd":
		return discordStatusDndColor
	default:
		return discordStatusOfflineColor
	}
}

// DiscordPresenceFromString converts a unified status string into discord.PresenceStatus.
func DiscordPresenceFromString(status string) discord.PresenceStatus {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case commonrest.PresenceStatusOnline, commonrest.PresenceStatusInMenu, commonrest.PresenceStatusInLobby, commonrest.PresenceStatusInGame:
		return discord.PresenceOnline
	case "idle", "streaming":
		return discord.PresenceIdle
	case "dnd":
		return discord.PresenceDnd
	default:
		return discord.PresenceOffline
	}
}

// NewPresetAvatarWidget renders a rounded-square crewmate preset avatar with a subtle visor
// highlight and bottom-right status indicator dot matching NewDiscordAvatarWidget dimensions.
func NewPresetAvatarWidget(preset string, status string, avatarSize, statusSize float32) fyne.CanvasObject {
	bodyColor := CrewmatePresetColor(preset)
	bg := canvas.NewRectangle(bodyColor)
	bg.CornerRadius = uitheme.IconCornerRadius
	bg.SetMinSize(fyne.NewSquareSize(avatarSize))

	visor := canvas.NewRectangle(color.NRGBA{R: 149, G: 202, B: 220, A: 235})
	visor.CornerRadius = avatarSize * 0.14

	statusDot := canvas.NewCircle(PresenceStatusColor(status))
	statusDot.StrokeColor = theme.Color(theme.ColorNameBackground)
	statusDot.StrokeWidth = 2

	return container.New(&presetAvatarLayout{
		avatarSize: avatarSize,
		statusSize: statusSize,
		inset:      1,
	}, bg, visor, statusDot)
}

type presetAvatarLayout struct {
	avatarSize float32
	statusSize float32
	inset      float32
}

func (l *presetAvatarLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 3 {
		return
	}
	bg, visor, status := objects[0], objects[1], objects[2]

	side := min(size.Width, size.Height)
	if l.avatarSize > 0 && side > l.avatarSize {
		side = l.avatarSize
	}
	if side < 0 {
		side = 0
	}
	offsetX := (size.Width - side) / 2
	offsetY := (size.Height - side) / 2
	bg.Move(fyne.NewPos(offsetX, offsetY))
	bg.Resize(fyne.NewSquareSize(side))

	visorW := side * 0.56
	visorH := side * 0.30
	visor.Resize(fyne.NewSize(visorW, visorH))
	visor.Move(fyne.NewPos(
		offsetX+(side-visorW)*0.68,
		offsetY+side*0.24,
	))

	dotSize := min(l.statusSize, side)
	if dotSize <= 0 {
		dotSize = side
	}
	status.Resize(fyne.NewSquareSize(dotSize))
	status.Move(fyne.NewPos(
		offsetX+side-dotSize-l.inset,
		offsetY+side-dotSize-l.inset,
	))
}

func (l *presetAvatarLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if l.avatarSize > 0 {
		return fyne.NewSquareSize(l.avatarSize)
	}
	if len(objects) == 0 {
		return fyne.NewSize(0, 0)
	}
	return objects[0].MinSize()
}

// NewUnifiedAvatarWidget renders a Discord avatar when discordUserID and avatarURL are present,
// otherwise falls back to a Mod of Us crewmate preset avatar.
func NewUnifiedAvatarWidget(cache *DiscordAvatarCache, discordUserID uint64, avatarURL, avatarPreset, status string, avatarSize, statusSize float32) fyne.CanvasObject {
	if discordUserID != 0 && strings.TrimSpace(avatarURL) != "" {
		return NewDiscordAvatarWidget(cache, discordUserID, avatarURL, DiscordPresenceFromString(status), avatarSize, statusSize)
	}
	return NewPresetAvatarWidget(avatarPreset, status, avatarSize, statusSize)
}
