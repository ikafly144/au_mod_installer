package voice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strings"
	"sync"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/hotkey"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

// Manager owns voice preference persistence, global hotkeys, optional simulator, and cleanup lifecycle.
type Manager struct {
	prefs          ports.PreferencesStore
	discord        *discord.DiscordService
	proximity      *proximity.Controller
	setSimMode     func(bool)
	onShutdownCore func()

	hotkeyMgr *hotkey.Manager
	sim       *proximity.Simulator

	cleanupMu    sync.Mutex
	cleanups     []func()
	prefsMu      sync.Mutex
	prefsChanged []func(Preferences)
}

// NewManager constructs a UI-agnostic voice subsystem manager.
func NewManager(prefs ports.PreferencesStore, ds *discord.DiscordService, prox *proximity.Controller, setSimMode func(bool), onClose func()) *Manager {
	if prefs == nil {
		prefs = ports.NopPreferencesStore{}
	}
	return &Manager{
		prefs:          prefs,
		discord:        ds,
		proximity:      prox,
		setSimMode:     setSimMode,
		onShutdownCore: onClose,
	}
}

// LoadPreferences reads current voice preferences from the configured store.
func (m *Manager) LoadPreferences() Preferences {
	if m == nil {
		return LoadPreferences(nil)
	}
	return LoadPreferences(m.prefs)
}

// SavePreferences persists vp to the configured store.
func (m *Manager) SavePreferences(vp Preferences) {
	if m == nil {
		return
	}
	SavePreferences(m.prefs, vp)
}

// SaveHostDefault persists the host default proximity VC flag, marks the first-time prompt completed,
// applies it immediately, and notifies listeners.
func (m *Manager) SaveHostDefault(enabled bool) {
	if m == nil {
		return
	}
	vp := m.LoadPreferences()
	vp.HostDefaultEnabled = enabled
	vp.HostDefaultPrompted = true
	m.SavePreferences(vp)
	m.ApplyPreferences(vp)
	m.NotifyPrefsChanged(vp)
}

// SaveUserVolume persists a single participant volume override.
func (m *Manager) SaveUserVolume(uid uint64, pct float32) {
	if m == nil {
		return
	}
	vp := m.LoadPreferences()
	if vp.UserPrefs.ParticipantVolumes == nil {
		vp.UserPrefs.ParticipantVolumes = make(map[uint64]float32)
	}
	vp.UserPrefs.ParticipantVolumes[uid] = pct
	m.SavePreferences(vp)
}

// SaveUserLocalMute persists a single participant local mute flag.
func (m *Manager) SaveUserLocalMute(uid uint64, muted bool) {
	if m == nil {
		return
	}
	vp := m.LoadPreferences()
	if vp.UserPrefs.LocalMuted == nil {
		vp.UserPrefs.LocalMuted = make(map[uint64]bool)
	}
	if muted {
		vp.UserPrefs.LocalMuted[uid] = true
	} else {
		delete(vp.UserPrefs.LocalMuted, uid)
	}
	m.SavePreferences(vp)
}

// RegisterCleanup registers a callback invoked during ShutdownSubsystem.
func (m *Manager) RegisterCleanup(fn func()) {
	if m == nil || fn == nil {
		return
	}
	m.cleanupMu.Lock()
	m.cleanups = append(m.cleanups, fn)
	m.cleanupMu.Unlock()
}

// RegisterPrefsChanged registers a listener invoked when preferences change externally (e.g. first-time prompt).
func (m *Manager) RegisterPrefsChanged(fn func(Preferences)) {
	if m == nil || fn == nil {
		return
	}
	m.prefsMu.Lock()
	m.prefsChanged = append(m.prefsChanged, fn)
	m.prefsMu.Unlock()
}

// NotifyPrefsChanged notifies registered listeners about updated voice preferences.
func (m *Manager) NotifyPrefsChanged(vp Preferences) {
	if m == nil {
		return
	}
	m.prefsMu.Lock()
	cbs := append([]func(Preferences){}, m.prefsChanged...)
	m.prefsMu.Unlock()
	for _, fn := range cbs {
		fn(vp)
	}
}

// Simulator returns the active proximity simulator when running in simulator mode.
func (m *Manager) Simulator() *proximity.Simulator {
	if m == nil {
		return nil
	}
	return m.sim
}

// ApplyPreferences pushes vp to the Proximity controller, DiscordService, and Hotkey manager.
func (m *Manager) ApplyPreferences(vp Preferences) {
	if m == nil {
		return
	}
	if m.proximity != nil {
		m.proximity.SetHostDefaultConfig(vp.HostDefaultEnabled, vp.HostDefaultPrompted)
		m.proximity.SetStereoEnabled(vp.StereoEnabled)
		m.proximity.SetDefaultHostConfig(vp.DefaultRoomConfig)
		m.proximity.SetUserPrefs(vp.UserPrefs)
	}
	if ds := m.discord; ds != nil {
		if vm := ds.Voice(); vm != nil {
			vm.SetAudioMode(vp.InputMode)
			vm.SetVADThreshold(vp.VADAuto, vp.VADThreshold)
			vm.SetPTTReleaseDelay(vp.PTTReleaseDelayMs)
		}
		if ds.IsClientReady() && ds.IsLoggedIn() {
			ds.SetInputVolume(vp.InputVolume)
			ds.SetOutputVolume(vp.OutputVolume)
			ds.ApplyAudioProcessing(vp.NoiseMode, vp.EchoCancellation, vp.AGC)
			ds.SetNoAudioInputMonitoring(vp.NoAudioAlert, -60.0)
			inID := vp.InputDeviceID
			if inID == "" {
				inID = ds.DefaultAudioDeviceID()
			}
			ds.SetInputDevice(inID, nil)
			outID := vp.OutputDeviceID
			if outID == "" {
				outID = ds.DefaultAudioDeviceID()
			}
			ds.SetOutputDevice(outID, nil)
		}
	}
	if m.hotkeyMgr != nil {
		m.hotkeyMgr.UpdateConfig(m.buildHotkeyConfig(vp))
	}
}

func (m *Manager) buildHotkeyConfig(vp Preferences) hotkey.Config {
	muteBind, err := hotkey.ParseBinding(vp.HotkeyMute)
	if err != nil {
		slog.Warn("Invalid mute hotkey binding", "binding", vp.HotkeyMute, "error", err)
	}
	deafBind, err := hotkey.ParseBinding(vp.HotkeyDeafen)
	if err != nil {
		slog.Warn("Invalid deafen hotkey binding", "binding", vp.HotkeyDeafen, "error", err)
	}
	pttBind, err := hotkey.ParseBinding(vp.HotkeyPTT)
	if err != nil {
		slog.Warn("Invalid PTT hotkey binding", "binding", vp.HotkeyPTT, "error", err)
	}

	return hotkey.Config{
		ToggleMute:   muteBind,
		ToggleDeafen: deafBind,
		PushToTalk:   pttBind,
		OnToggleMute: func() {
			if m.discord != nil && m.discord.Voice() != nil {
				vm := m.discord.Voice()
				vm.SetSelfMute(!vm.GetSelfMute())
			}
		},
		OnToggleDeafen: func() {
			if m.discord != nil && m.discord.Voice() != nil {
				vm := m.discord.Voice()
				vm.SetSelfDeaf(!vm.GetSelfDeaf())
			}
		},
		OnPTTChanged: func(active bool) {
			if m.proximity != nil {
				m.proximity.SetPTTActive(active)
			} else if m.discord != nil && m.discord.Voice() != nil {
				m.discord.Voice().SetPTTActive(active)
			}
		},
	}
}

// InitSubsystem initializes voice preferences, global hotkeys, optional simulator,
// and applies audio settings once the Discord client becomes ready.
func (m *Manager) InitSubsystem(ctx context.Context, simEnabled bool) {
	if m == nil {
		return
	}
	vp := m.LoadPreferences()
	m.hotkeyMgr = hotkey.NewManager(m.buildHotkeyConfig(vp))
	m.ApplyPreferences(vp)

	if simEnabled && m.proximity != nil {
		simCode := generateSimulatorLobbyCode()
		if m.setSimMode != nil {
			m.setSimMode(true)
		}
		m.proximity.SetRoomVoiceBackend(nil)
		m.proximity.SetHostRoomVoiceEnabled(true)
		m.sim = proximity.NewSimulator(simCode)
		m.sim.Start(ctx, m.proximity)
	}

	if ds := m.discord; ds != nil {
		cbID := ds.AddClientReadyCallback(func() {
			m.ApplyPreferences(m.LoadPreferences())
		})
		m.RegisterCleanup(func() {
			ds.RemoveClientReadyCallback(cbID)
		})
		go func() {
			ds.WaitReady()
			if !ds.IsLoggedIn() || !ds.IsClientReady() {
				return
			}
			m.ApplyPreferences(m.LoadPreferences())
		}()
	}
}

// ShutdownSubsystem stops hotkeys, simulator, registered cleanups, and disconnects active calls cleanly.
func (m *Manager) ShutdownSubsystem() {
	if m == nil {
		return
	}
	m.cleanupMu.Lock()
	cleanups := append([]func(){}, m.cleanups...)
	m.cleanups = nil
	m.cleanupMu.Unlock()
	for _, fn := range cleanups {
		fn()
	}
	if m.hotkeyMgr != nil {
		m.hotkeyMgr.Close()
		m.hotkeyMgr = nil
	}
	if m.sim != nil {
		m.sim.Stop()
		m.sim = nil
	}
	if m.onShutdownCore != nil {
		m.onShutdownCore()
	}
	if ds := m.discord; ds != nil {
		if vm := ds.Voice(); vm != nil {
			vm.EndAllCalls()
		}
		ds.LeaveProximityLobby(0, nil)
	}
}

func generateSimulatorLobbyCode() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "SIMVC1"
	}
	return "SIM" + strings.ToUpper(hex.EncodeToString(b[:]))
}
