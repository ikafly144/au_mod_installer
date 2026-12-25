package uicommon

import (
	"errors"
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

const (
	discordClydePathData         = `M107.7,8.07A105.15,105.15,0,0,0,81.47,0a72.06,72.06,0,0,0-3.36,6.83A97.68,97.68,0,0,0,49,6.83,72.37,72.37,0,0,0,45.64,0,105.89,105.89,0,0,0,19.39,8.09C2.79,32.65-1.71,56.6.54,80.21h0A105.73,105.73,0,0,0,32.71,96.36,77.7,77.7,0,0,0,39.6,85.25a68.42,68.42,0,0,1-10.85-5.18c.91-.66,1.8-1.34,2.66-2a75.57,75.57,0,0,0,64.32,0c.87.71,1.76,1.39,2.66,2a68.68,68.68,0,0,1-10.87,5.19,77,77,0,0,0,6.89,11.1A105.25,105.25,0,0,0,126.6,80.22h0C129.24,52.84,122.09,29.11,107.7,8.07ZM42.45,65.69C36.18,65.69,31,60,31,53s5-12.74,11.43-12.74S54,46,53.89,53,48.84,65.69,42.45,65.69Zm42.24,0C78.41,65.69,73.25,60,73.25,53s5-12.74,11.44-12.74S96.23,46,96.12,53,91.08,65.69,84.69,65.69Z`
	discordClydeWhiteSVG         = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 127.14 96.36"><path fill="#FFFFFF" d="` + discordClydePathData + `"/></svg>`
	discordClydeBlurpleSVG       = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 127.14 96.36"><path fill="#5865F2" d="` + discordClydePathData + `"/></svg>`
	discordClydeWhiteSquareSVG   = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 127.14 127.14"><g transform="translate(0, 15.39)"><path fill="#FFFFFF" d="` + discordClydePathData + `"/></g></svg>`
	discordClydeBlurpleSquareSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 127.14 127.14"><g transform="translate(0, 15.39)"><path fill="#5865F2" d="` + discordClydePathData + `"/></g></svg>`
	discordLogoAspectRatio       = float32(96.36 / 127.14)
)

var (
	discordClydeWhiteResource         = fyne.NewStaticResource("discord-clyde-white.svg", []byte(discordClydeWhiteSVG))
	discordClydeBlurpleResource       = fyne.NewStaticResource("discord-clyde-blurple.svg", []byte(discordClydeBlurpleSVG))
	discordClydeWhiteSquareResource   = fyne.NewStaticResource("discord-clyde-white-square.svg", []byte(discordClydeWhiteSquareSVG))
	discordClydeBlurpleSquareResource = fyne.NewStaticResource("discord-clyde-blurple-square.svg", []byte(discordClydeBlurpleSquareSVG))

	discordBlurpleColor         = color.NRGBA{R: 0x58, G: 0x65, B: 0xF2, A: 0xFF}
	discordBlurpleHoverColor    = color.NRGBA{R: 0x47, G: 0x52, B: 0xC4, A: 0xFF}
	discordBlurpleDisabledColor = color.NRGBA{R: 0x58, G: 0x65, B: 0xF2, A: 0x80}
)

// DiscordClydeWhiteResource returns the unaltered white Discord Clyde mark
// centered inside a square viewBox so Fyne buttons and menus never stretch it.
func DiscordClydeWhiteResource() fyne.Resource {
	return discordClydeWhiteSquareResource
}

// DiscordClydeBlurpleResource returns the unaltered Blurple Discord Clyde mark
// centered inside a square viewBox so Fyne buttons and menus never stretch it.
func DiscordClydeBlurpleResource() fyne.Resource {
	return discordClydeBlurpleSquareResource
}

// ShortAccountID returns a compact display form for UUID-like account IDs.
func ShortAccountID(id string) string {
	if len(id) > 16 {
		return id[:8] + "..." + id[len(id)-4:]
	}
	return id
}

// NewDiscordBadgeIcon returns an unaltered Blurple Discord Clyde badge icon.
func NewDiscordBadgeIcon(size float32) fyne.CanvasObject {
	img := canvas.NewImageFromResource(discordClydeBlurpleResource)
	img.FillMode = canvas.ImageFillContain
	img.SetMinSize(fyne.NewSize(size, size*discordLogoAspectRatio))
	return container.NewCenter(img)
}

// DiscordBlurpleButton renders a Discord-branded Blurple (#5865F2) button with
// the unaltered white Clyde mark per Discord Social SDK Branding Guidelines.
type DiscordBlurpleButton struct {
	widget.BaseWidget
	Text     string
	OnTapped func()
	disabled bool
	hovered  bool
	focused  bool
}

func NewDiscordBlurpleButton(label string, onTapped func()) *DiscordBlurpleButton {
	b := &DiscordBlurpleButton{
		Text:     label,
		OnTapped: onTapped,
	}
	b.ExtendBaseWidget(b)
	return b
}

func (b *DiscordBlurpleButton) SetText(label string) {
	b.Text = label
	b.Refresh()
}

func (b *DiscordBlurpleButton) Enable() {
	b.disabled = false
	b.Refresh()
}

func (b *DiscordBlurpleButton) Disable() {
	b.disabled = true
	b.hovered = false
	b.Refresh()
}

func (b *DiscordBlurpleButton) Disabled() bool {
	return b.disabled
}

func (b *DiscordBlurpleButton) Tapped(_ *fyne.PointEvent) {
	if b.disabled || b.OnTapped == nil {
		return
	}
	b.OnTapped()
}

func (b *DiscordBlurpleButton) MouseIn(*desktop.MouseEvent) {
	if b.disabled {
		return
	}
	b.hovered = true
	b.Refresh()
}

func (b *DiscordBlurpleButton) MouseOut() {
	b.hovered = false
	b.Refresh()
}

func (b *DiscordBlurpleButton) MouseMoved(*desktop.MouseEvent) {}

func (b *DiscordBlurpleButton) Cursor() desktop.Cursor {
	if b.disabled {
		return desktop.DefaultCursor
	}
	return desktop.PointerCursor
}

func (b *DiscordBlurpleButton) FocusGained() {
	b.focused = true
	b.Refresh()
}

func (b *DiscordBlurpleButton) FocusLost() {
	b.focused = false
	b.Refresh()
}

func (b *DiscordBlurpleButton) TypedRune(_ rune) {}

func (b *DiscordBlurpleButton) TypedKey(ev *fyne.KeyEvent) {
	if b.disabled || ev == nil || b.OnTapped == nil {
		return
	}
	if ev.Name == fyne.KeyReturn || ev.Name == fyne.KeyEnter || ev.Name == fyne.KeySpace {
		b.OnTapped()
	}
}

func (b *DiscordBlurpleButton) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(discordBlurpleColor)
	bg.CornerRadius = theme.InputRadiusSize()

	focusBorder := canvas.NewRectangle(color.Transparent)
	focusBorder.CornerRadius = theme.InputRadiusSize()
	focusBorder.StrokeColor = theme.Color(theme.ColorNameFocus)
	focusBorder.StrokeWidth = 2
	focusBorder.Hide()

	icon := canvas.NewImageFromResource(discordClydeWhiteResource)
	icon.FillMode = canvas.ImageFillContain
	icon.SetMinSize(fyne.NewSize(18, 18*discordLogoAspectRatio))

	txt := canvas.NewText(b.Text, color.White)
	txt.TextStyle = fyne.TextStyle{Bold: true}
	txt.TextSize = theme.TextSize()
	txt.Alignment = fyne.TextAlignCenter

	return &discordBlurpleButtonRenderer{
		btn:         b,
		bg:          bg,
		focusBorder: focusBorder,
		icon:        icon,
		txt:         txt,
	}
}

type discordBlurpleButtonRenderer struct {
	btn         *DiscordBlurpleButton
	bg          *canvas.Rectangle
	focusBorder *canvas.Rectangle
	icon        *canvas.Image
	txt         *canvas.Text
}

const (
	discordBtnPadX    = float32(14)
	discordBtnPadY    = float32(8)
	discordBtnIconGap = float32(8)
	discordBtnIconW   = float32(18)
)

func (r *discordBlurpleButtonRenderer) iconSize() fyne.Size {
	return fyne.NewSize(discordBtnIconW, discordBtnIconW*discordLogoAspectRatio)
}

func (r *discordBlurpleButtonRenderer) MinSize() fyne.Size {
	ts := r.txt.MinSize()
	is := r.iconSize()
	h := max(ts.Height, is.Height) + discordBtnPadY*2
	w := discordBtnPadX*2 + is.Width + discordBtnIconGap + ts.Width
	return fyne.NewSize(w, h)
}

func (r *discordBlurpleButtonRenderer) Layout(size fyne.Size) {
	r.bg.Move(fyne.NewPos(0, 0))
	r.bg.Resize(size)
	r.focusBorder.Move(fyne.NewPos(0, 0))
	r.focusBorder.Resize(size)

	is := r.iconSize()
	ts := r.txt.MinSize()
	totalW := is.Width + discordBtnIconGap + ts.Width
	startX := (size.Width - totalW) / 2
	if startX < discordBtnPadX/2 {
		startX = discordBtnPadX / 2
	}
	r.icon.Move(fyne.NewPos(startX, (size.Height-is.Height)/2))
	r.icon.Resize(is)
	r.txt.Move(fyne.NewPos(startX+is.Width+discordBtnIconGap, (size.Height-ts.Height)/2))
	r.txt.Resize(ts)
}

func (r *discordBlurpleButtonRenderer) Refresh() {
	switch {
	case r.btn.disabled:
		r.bg.FillColor = discordBlurpleDisabledColor
		r.txt.Color = color.NRGBA{R: 255, G: 255, B: 255, A: 180}
	case r.btn.hovered:
		r.bg.FillColor = discordBlurpleHoverColor
		r.txt.Color = color.White
	default:
		r.bg.FillColor = discordBlurpleColor
		r.txt.Color = color.White
	}
	r.bg.CornerRadius = theme.InputRadiusSize()
	r.bg.Refresh()

	r.focusBorder.StrokeColor = theme.Color(theme.ColorNameFocus)
	r.focusBorder.CornerRadius = theme.InputRadiusSize()
	if r.btn.focused && !r.btn.disabled {
		r.focusBorder.Show()
	} else {
		r.focusBorder.Hide()
	}
	r.focusBorder.Refresh()

	r.txt.Text = r.btn.Text
	r.txt.TextSize = theme.TextSize()
	r.txt.Refresh()
	r.icon.Refresh()
}

func (r *discordBlurpleButtonRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.icon, r.txt, r.focusBorder}
}

func (r *discordBlurpleButtonRenderer) Destroy() {}

var (
	_ fyne.Widget        = (*DiscordBlurpleButton)(nil)
	_ fyne.Disableable   = (*DiscordBlurpleButton)(nil)
	_ fyne.Tappable      = (*DiscordBlurpleButton)(nil)
	_ fyne.Focusable     = (*DiscordBlurpleButton)(nil)
	_ desktop.Hoverable  = (*DiscordBlurpleButton)(nil)
	_ desktop.Cursorable = (*DiscordBlurpleButton)(nil)
)

// StartDiscordAccountLinking presents the Discord contextual-education and age
// confirmation modal before launching the OAuth authorization flow, with success
// confirmation and retryable error states per Discord Social SDK guidelines.
func StartDiscordAccountLinking(state *State, onSuccess func()) {
	if state == nil || state.Core == nil || state.Core.DiscordService == nil {
		if state != nil {
			state.ShowErrorDialog(errors.New(lang.LocalizeKey("settings.discord_unavailable", "Discord is unavailable.")))
		}
		return
	}
	ds := state.Core.DiscordService
	if ds.IsSigningIn() {
		state.ShowInfoDialog(
			lang.LocalizeKey("settings.discord_login_in_progress_title", "Login In Progress"),
			lang.LocalizeKey("settings.discord_login_in_progress_message", "Discord login is already in progress."),
		)
		return
	}

	var modal *dialog.CustomDialog
	introLabel := widget.NewLabel(lang.LocalizeKey("discord.link_modal.intro", "Link your Discord account to unlock social and voice features in Mod of Us."))
	introLabel.Wrapping = fyne.TextWrapWord

	benefitsLabel := widget.NewLabel(
		"• " + lang.LocalizeKey("discord.link_modal.benefit_friends", "View Discord friends, send invites, and ask to join rooms") + "\n" +
			"• " + lang.LocalizeKey("discord.link_modal.benefit_voice", "Use proximity voice chat inside Among Us lobbies") + "\n" +
			"• " + lang.LocalizeKey("discord.link_modal.benefit_control", "Unlink your account anytime in Settings"),
	)
	benefitsLabel.Wrapping = fyne.TextWrapWord

	proceedBtn := NewDiscordBlurpleButton(lang.LocalizeKey("settings.discord_login", "Sign in with Discord"), nil)
	proceedBtn.Disable()

	ageCheck := widget.NewCheck(
		lang.LocalizeKey("discord.link_modal.age_confirm", "I confirm that I am at least 13 years old and meet the minimum age requirement in my country."),
		func(checked bool) {
			if checked {
				proceedBtn.Enable()
			} else {
				proceedBtn.Disable()
			}
		},
	)

	proceedBtn.OnTapped = func() {
		if !ageCheck.Checked {
			return
		}
		if modal != nil {
			modal.Hide()
		}
		startDiscordOAuth(state, onSuccess)
	}

	notNowBtn := widget.NewButton(lang.LocalizeKey("discord.link_modal.not_now", "Not Now"), func() {
		if modal != nil {
			modal.Hide()
		}
	})

	header := container.NewHBox(
		NewDiscordBadgeIcon(28),
		widget.NewLabelWithStyle(lang.LocalizeKey("discord.link_modal.title", "Connect Discord Account"), fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
	)
	content := container.NewVBox(
		header,
		widget.NewSeparator(),
		introLabel,
		benefitsLabel,
		widget.NewSeparator(),
		ageCheck,
	)

	modal = dialog.NewCustomWithoutButtons(
		lang.LocalizeKey("discord.link_modal.title", "Connect Discord Account"),
		container.NewPadded(content),
		state.Window,
	)
	modal.SetButtons([]fyne.CanvasObject{notNowBtn, proceedBtn})
	modal.Resize(fyne.NewSize(460, 340))
	modal.Show()
}

func startDiscordOAuth(state *State, onSuccess func()) {
	ds := state.Core.DiscordService
	var loginDialog *dialog.CustomDialog
	cancelled := false
	if ds.StartSignIn(func(success bool) {
		fyne.Do(func() {
			if loginDialog != nil {
				loginDialog.Hide()
			}
			if success {
				go func() {
					ds.WaitReady()
					connected := ds.IsLoggedIn() && ds.IsClientReady()
					fyne.Do(func() {
						if !connected {
							showDiscordLoginErrorWithRetry(state, onSuccess)
							return
						}
						if state.Core != nil && state.Core.Voice != nil {
							state.Core.Voice.ApplyPreferences(state.Core.Voice.LoadPreferences())
						}
						var doneDialog *dialog.CustomDialog
						msg := widget.NewLabel(lang.LocalizeKey("discord.link_success.message", "You successfully connected your Discord account. You can now use Discord friends and proximity voice chat."))
						msg.Wrapping = fyne.TextWrapWord
						doneDialog = dialog.NewCustom(
							lang.LocalizeKey("discord.link_success.title", "Discord Connected"),
							lang.LocalizeKey("common.ok", "OK"),
							container.NewPadded(msg),
							state.Window,
						)
						doneDialog.SetOnClosed(func() {
							if onSuccess != nil {
								onSuccess()
							}
						})
						doneDialog.Resize(fyne.NewSize(420, 180))
						doneDialog.Show()
					})
				}()
			} else if !cancelled {
				showDiscordLoginErrorWithRetry(state, onSuccess)
			}
		})
	}) {
		progress := widget.NewProgressBarInfinite()
		waitingLabel := widget.NewLabel(lang.LocalizeKey("settings.discord_login_waiting", "Please complete the Discord login in your browser."))
		waitingLabel.Wrapping = fyne.TextWrapWord
		loginDialog = dialog.NewCustom(
			lang.LocalizeKey("settings.discord_login_in_progress_title", "Login in progress"),
			lang.LocalizeKey("common.cancel", "Cancel"),
			container.NewVBox(waitingLabel, progress),
			state.Window,
		)
		loginDialog.SetOnClosed(func() {
			if ds.IsSigningIn() {
				cancelled = true
				ds.AbortSignIn()
			}
		})
		loginDialog.Resize(fyne.NewSize(420, 160))
		loginDialog.Show()
	} else {
		state.ShowInfoDialog(
			lang.LocalizeKey("settings.discord_login_in_progress_title", "Login In Progress"),
			lang.LocalizeKey("settings.discord_login_in_progress_message", "Discord login is already in progress."),
		)
	}
}

func showDiscordLoginErrorWithRetry(state *State, onSuccess func()) {
	msg := widget.NewLabel(lang.LocalizeKey("discord.link_error.message", "We were unable to connect your Discord account. Please try again."))
	msg.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustomConfirm(
		lang.LocalizeKey("discord.link_error.title", "Connection Failed"),
		lang.LocalizeKey("voice.action.retry", "Retry"),
		lang.LocalizeKey("common.close", "Close"),
		container.NewPadded(msg),
		func(retry bool) {
			if retry {
				startDiscordOAuth(state, onSuccess)
			}
		},
		state.Window,
	)
	d.Resize(fyne.NewSize(420, 180))
	d.Show()
}

// ConfirmDiscordLogout asks for confirmation before unlinking the Discord account
// and clearing friends, Rich Presence, and active voice calls.
func ConfirmDiscordLogout(state *State, onLoggedOut func()) {
	if state == nil || state.Core == nil || state.Core.DiscordService == nil {
		if state != nil {
			state.ShowErrorDialog(errors.New(lang.LocalizeKey("settings.discord_unavailable", "Discord is unavailable.")))
		}
		return
	}
	dialog.ShowConfirm(
		lang.LocalizeKey("discord.logout_confirm.title", "Disconnect Discord"),
		lang.LocalizeKey("discord.logout_confirm.message", "Disconnect your Discord account? Your Discord friends list, Rich Presence, and active voice chat session will be cleared."),
		func(confirm bool) {
			if !confirm {
				return
			}
			state.Core.DiscordService.Logout()
			if onLoggedOut != nil {
				onLoggedOut()
			}
		},
		state.Window,
	)
}
