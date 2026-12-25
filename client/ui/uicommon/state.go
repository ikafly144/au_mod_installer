package uicommon

import (
	"errors"
	"log/slog"
	"sync"

	"uuid"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/data/binding"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/core"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

type Option func(*Config)

type Config struct {
	rest            rest.Client
	activityService *discord.DiscordService
	initial         bool
	proximitySim    bool
}

func WithRestClient(c rest.Client) func(*Config) {
	return func(cfg *Config) {
		cfg.rest = c
	}
}

func WithActivityService(a *discord.DiscordService) func(*Config) {
	return func(cfg *Config) {
		cfg.activityService = a
	}
}

func WithInitial(initial bool) func(*Config) {
	return func(cfg *Config) {
		cfg.initial = initial
	}
}

func WithProximitySim(sim bool) func(*Config) {
	return func(cfg *Config) {
		cfg.proximitySim = sim
	}
}

func NewState(w fyne.Window, version string, options ...Option) (*State, error) {
	var cfg Config
	for _, option := range options {
		option(&cfg)
	}

	var prefs fyne.Preferences
	if fyneApp := fyne.CurrentApp(); fyneApp != nil {
		prefs = fyneApp.Preferences()
	}
	app, err := core.New(
		version,
		cfg.rest,
		cfg.activityService,
		core.WithLocalizer(FyneLocalizer{}),
		core.WithPreferences(NewFynePreferencesStore(prefs)),
	)
	if err != nil {
		return nil, err
	}

	installations := app.DetectGameInstallations()
	detectedPath := ""
	if len(installations) > 0 {
		detectedPath = installations[0].Path
	} else if path, err := app.DetectGamePath(); err != nil {
		// TODO: インストールが正常に選択されていない状態でバグらないことを検証する
		slog.Warn("Failed to detect game path", "error", err)
	} else {
		detectedPath = path
	}

	var s State
	s = State{
		Version:             version,
		IsInitial:           cfg.initial,
		ProximitySimEnabled: cfg.proximitySim,
		Window:              w,
		Core:                app,
		SelectedGamePath:    binding.NewString(),
		DetectedGamePath:    detectedPath,
		CanLaunch:           binding.NewBool(),
		CanInstall:          binding.NewBool(),
		InstallSelect:       widget.NewSelect([]string{}, s.selectLauncher),
		ErrorText:           widget.NewRichTextFromMarkdown(""),

		ModInstalledInfo: widget.NewLabel(lang.LocalizeKey("installer.select_install_path", "Please select the installation path.")),
		Rest:             app.Rest,
		ProfileManager:   app.ProfileManager,
		ActiveProfile:    binding.BindPreferenceString("core.active_profile", fyne.CurrentApp().Preferences()),
	}

	if err := s.CanInstall.Set(true); err != nil {
		return nil, err
	}

	s.ModInstalledInfo.Wrapping = fyne.TextWrapWord
	s.ModInstalledInfo.TextStyle.Symbol = true
	s.ErrorText.Wrapping = fyne.TextWrapWord
	s.ErrorText.Hide()
	s.InstallSelect.PlaceHolder = lang.LocalizeKey("installer.select_install", "(Select Among Us)")
	s.configureInstallOptions(installations, detectedPath)
	if err := s.SelectedGamePath.Set(detectedPath); err != nil {
		return nil, err
	}

	app.OnGameStarted = func(profileID uuid.UUID, pid int) {
		if s.OnGameStarted != nil {
			s.OnGameStarted(profileID, pid)
		}
	}
	app.OnGameExited = func(profileID uuid.UUID) {
		if s.OnGameExited != nil {
			s.OnGameExited(profileID)
		}
		s.gameExitedMu.Lock()
		listeners := make([]func(uuid.UUID), len(s.onGameExitedListeners))
		copy(listeners, s.onGameExitedListeners)
		s.gameExitedMu.Unlock()
		for _, listener := range listeners {
			listener(profileID)
		}
	}
	app.OnLobbyInfoUpdated = func(info *core.IPCLobbyInfo) {
		if s.OnLobbyInfoUpdated != nil {
			s.OnLobbyInfoUpdated(info)
		}
	}
	app.OnProfileMetricsUpdated = func(profileID uuid.UUID) {
		if s.OnProfileMetricsUpdated != nil {
			s.OnProfileMetricsUpdated(profileID)
		}
	}

	return &s, nil
}

type State struct {
	Version   string
	IsInitial bool
	Window    fyne.Window
	// ModPath          string
	SelectedGamePath binding.String
	DetectedGamePath string
	CanLaunch        binding.Bool
	CanInstall       binding.Bool
	launchLock       sync.Mutex
	joinInfoLock     sync.Mutex
	dialogLock       sync.Mutex
	activeDialog     dialog.Dialog

	windowVisibilityMu sync.RWMutex
	isWindowVisible    bool

	gameExitedMu          sync.Mutex
	onGameExitedListeners []func(uuid.UUID)

	Core           *core.App
	Rest           rest.Client
	ProfileManager *profile.Manager

	ProximitySimEnabled bool
	voiceTestStopMu     sync.Mutex
	voiceTestStoppers   []func()

	ModInstalledInfo *widget.Label
	InstallSelect    *widget.Select
	InstallOptions   map[string]string
	installations    []core.DetectedInstallation
	ErrorText        *widget.RichText

	ActiveProfile binding.String
	SharedURI     string
	SharedArchive string

	ipcMu                   sync.RWMutex
	OnSharedURIReceived     func(uri string)
	OnSharedArchiveReceived func(path string)
	OnActivateReceived      func()
	OnDragStateChanged      func(preview DropPreview)
	OnDroppedURIs           func([]fyne.URI)
	OnGameStarted           func(profileID uuid.UUID, pid int)
	OnGameExited            func(profileID uuid.UUID)
	OnLobbyInfoUpdated      func(info *core.IPCLobbyInfo)
	OnProfileMetricsUpdated func(profileID uuid.UUID)
	ShowWindow              func()
	CloseIPC                func()

	pendingJoinInfo *core.LaunchJoinInfo
}

func (s *State) IsWindowVisible() bool {
	s.windowVisibilityMu.RLock()
	defer s.windowVisibilityMu.RUnlock()
	return s.isWindowVisible
}

func (s *State) SetWindowVisible(visible bool) {
	s.windowVisibilityMu.Lock()
	s.isWindowVisible = visible
	s.windowVisibilityMu.Unlock()
}

func (s *State) SetOnSharedURIReceived(fn func(uri string)) {
	s.ipcMu.Lock()
	s.OnSharedURIReceived = fn
	s.ipcMu.Unlock()
}

func (s *State) NotifySharedURI(uri string) {
	s.ipcMu.RLock()
	fn := s.OnSharedURIReceived
	s.ipcMu.RUnlock()
	if fn != nil {
		fn(uri)
	}
}

func (s *State) SetOnSharedArchiveReceived(fn func(path string)) {
	s.ipcMu.Lock()
	s.OnSharedArchiveReceived = fn
	s.ipcMu.Unlock()
}

func (s *State) NotifySharedArchive(path string) {
	s.ipcMu.RLock()
	fn := s.OnSharedArchiveReceived
	s.ipcMu.RUnlock()
	if fn != nil {
		fn(path)
	}
}

func (s *State) SetOnActivateReceived(fn func()) {
	s.ipcMu.Lock()
	s.OnActivateReceived = fn
	s.ipcMu.Unlock()
}

func (s *State) NotifyActivate() {
	s.ipcMu.RLock()
	fn := s.OnActivateReceived
	s.ipcMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (s *State) SetOnDragStateChanged(fn func(preview DropPreview)) {
	s.ipcMu.Lock()
	s.OnDragStateChanged = fn
	s.ipcMu.Unlock()
}

func (s *State) NotifyDragStateChanged(preview DropPreview) {
	s.ipcMu.RLock()
	fn := s.OnDragStateChanged
	s.ipcMu.RUnlock()
	if fn != nil {
		fn(preview)
	}
}

func (s *State) SetCloseIPC(fn func()) {
	s.ipcMu.Lock()
	s.CloseIPC = fn
	s.ipcMu.Unlock()
}

func (s *State) InvokeCloseIPC() {
	s.ipcMu.RLock()
	fn := s.CloseIPC
	s.ipcMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (s *State) AddOnGameExitedListener(listener func(uuid.UUID)) {
	if listener == nil {
		return
	}
	s.gameExitedMu.Lock()
	s.onGameExitedListeners = append(s.onGameExitedListeners, listener)
	s.gameExitedMu.Unlock()
}

// RegisterVoiceTestStopper registers a callback invoked when voice settings leave view or hide to tray.
func (s *State) RegisterVoiceTestStopper(fn func()) {
	if fn == nil {
		return
	}
	s.voiceTestStopMu.Lock()
	s.voiceTestStoppers = append(s.voiceTestStoppers, fn)
	s.voiceTestStopMu.Unlock()
}

// StopVoiceTests stops any active device tests without affecting active Discord voice calls.
func (s *State) StopVoiceTests() {
	s.voiceTestStopMu.Lock()
	stoppers := append([]func(){}, s.voiceTestStoppers...)
	s.voiceTestStopMu.Unlock()
	for _, fn := range stoppers {
		fn()
	}
}

func (s *State) ModInstallDir() string {
	path, err := s.SelectedGamePath.Get()
	if err != nil || path == "" {
		return ""
	}
	return path
}

type Tab interface {
	Tab() (*container.TabItem, error)
}

func (s *State) SetError(err error) {
	if err == nil {
		s.ClearError()
		return
	}
	s.ShowErrorDialog(errors.New(lang.LocalizeKey("common.error_occurred", "An error occurred: ") + err.Error()))
}

func (s *State) ShowErrorDialog(err error) {
	if err == nil || s.Window == nil {
		return
	}
	s.showDialog(func() dialog.Dialog {
		return dialog.NewError(err, s.Window)
	})
}

func (s *State) ShowInfoDialog(title, message string) {
	if title == "" || message == "" || s.Window == nil {
		return
	}
	s.showDialog(func() dialog.Dialog {
		return dialog.NewInformation(title, message, s.Window)
	})
}

func (s *State) showDialog(factory func() dialog.Dialog) {
	fyne.Do(func() {
		s.dialogLock.Lock()
		prev := s.activeDialog
		s.activeDialog = nil
		s.dialogLock.Unlock()

		if prev != nil {
			prev.Hide()
		}

		d := factory()
		d.SetOnClosed(func() {
			s.dialogLock.Lock()
			if s.activeDialog == d {
				s.activeDialog = nil
			}
			s.dialogLock.Unlock()
		})

		s.dialogLock.Lock()
		s.activeDialog = d
		s.dialogLock.Unlock()
		d.Show()
	})
}

func (s *State) ClearError() {
	fyne.Do(func() {
		s.ErrorText.Hide()

		s.dialogLock.Lock()
		d := s.activeDialog
		s.activeDialog = nil
		s.dialogLock.Unlock()
		if d != nil {
			d.Hide()
		}
	})
}

func (s *State) SetPendingJoinInfo(joinInfo *core.LaunchJoinInfo) {
	s.joinInfoLock.Lock()
	defer s.joinInfoLock.Unlock()
	if joinInfo == nil {
		s.pendingJoinInfo = nil
		return
	}
	cp := *joinInfo
	s.pendingJoinInfo = &cp
}

func (s *State) TakePendingJoinInfo() *core.LaunchJoinInfo {
	s.joinInfoLock.Lock()
	defer s.joinInfoLock.Unlock()
	if s.pendingJoinInfo == nil {
		return nil
	}
	cp := *s.pendingJoinInfo
	s.pendingJoinInfo = nil
	return &cp
}
