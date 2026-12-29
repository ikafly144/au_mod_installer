//go:build windows

package uicommon

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ikafly144/au_mod_installer/v2/client/discord"
)

type cachedAudioDevices struct {
	mu      sync.Mutex
	input   discord.AudioDeviceInfo
	output  discord.AudioDeviceInfo
	inVol   float32
	outVol  float32
	hasVol  bool
	fetched time.Time
}

// ShowVoiceDebugDialog displays an auto-refreshing diagnostic modal for troubleshooting
// Discord client, lobby metadata, voice call, IPC v2, player linkage, and Voice SDK logs.
func ShowVoiceDebugDialog(state *State) {
	if state == nil || state.Window == nil {
		return
	}

	devCache := &cachedAudioDevices{}
	fetchDevices := func(force bool) {
		if state.Core == nil || state.Core.DiscordService == nil {
			return
		}
		ds := state.Core.DiscordService
		if !ds.IsClientReady() {
			return
		}
		devCache.mu.Lock()
		if !force && !devCache.fetched.IsZero() && time.Since(devCache.fetched) < 2*time.Second {
			devCache.mu.Unlock()
			return
		}
		devCache.fetched = time.Now()
		inVol := ds.GetInputVolume()
		outVol := ds.GetOutputVolume()
		devCache.inVol = inVol
		devCache.outVol = outVol
		devCache.hasVol = true
		devCache.mu.Unlock()

		ds.GetCurrentInputDevice(func(dev discord.AudioDeviceInfo) {
			devCache.mu.Lock()
			devCache.input = dev
			devCache.mu.Unlock()
		})
		ds.GetCurrentOutputDevice(func(dev discord.AudioDeviceInfo) {
			devCache.mu.Lock()
			devCache.output = dev
			devCache.mu.Unlock()
		})
	}

	textLabel := widget.NewLabel("")
	textLabel.TextStyle = fyne.TextStyle{Monospace: true}
	textLabel.Wrapping = fyne.TextWrapWord

	var latestTextMu sync.Mutex
	var latestText string
	var d *ClosableDialog

	isDebugAllowed := func() bool {
		if state.Core == nil || state.Core.Proximity == nil {
			return false
		}
		return state.Core.Proximity.SnapshotViewState().ActiveConfig.DebugMode
	}

	updateText := func(forceDevices bool) bool {
		if !isDebugAllowed() {
			if d != nil {
				fyne.Do(func() {
					d.Hide()
				})
			}
			return false
		}
		fetchDevices(forceDevices)
		report := buildVoiceDiagnosticReport(state, devCache)
		latestTextMu.Lock()
		latestText = report
		latestTextMu.Unlock()
		fyne.Do(func() {
			textLabel.SetText(report)
		})
		return true
	}

	copyLabel := lang.LocalizeKey("voice.debug.copy", "Copy Diagnostics")
	copiedLabel := lang.LocalizeKey("voice.debug.copied", "Copied")
	var copyBtn *widget.Button
	copyBtn = widget.NewButtonWithIcon(copyLabel, theme.ContentCopyIcon(), func() {
		latestTextMu.Lock()
		txt := latestText
		latestTextMu.Unlock()
		fyne.CurrentApp().Clipboard().SetContent(txt)
		copyBtn.SetText(copiedLabel)
		time.AfterFunc(1500*time.Millisecond, func() {
			fyne.Do(func() {
				copyBtn.SetText(copyLabel)
			})
		})
	})

	refreshBtn := widget.NewButtonWithIcon(
		lang.LocalizeKey("voice.debug.refresh", "Refresh"),
		theme.ViewRefreshIcon(),
		func() {
			go updateText(true)
		},
	)

	scroll := container.NewVScroll(container.NewPadded(textLabel))
	scroll.SetMinSize(fyne.NewSize(680, 480))

	toolbar := container.NewHBox(refreshBtn, copyBtn)
	body := container.NewBorder(toolbar, nil, nil, nil, scroll)

	d = NewClosableDialog(
		lang.LocalizeKey("voice.debug.title", "Voice Diagnostics"),
		body,
		state.Window,
	)

	ctx, cancel := context.WithCancel(context.Background())
	d.SetOnClosed(func() {
		cancel()
	})

	if !updateText(true) {
		cancel()
		return
	}
	d.Show()

	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !updateText(false) {
					return
				}
			}
		}
	}()
}

func buildVoiceDiagnosticReport(state *State, devCache *cachedAudioDevices) string {
	var b strings.Builder
	fmt.Fprintf(&b, "GeneratedAt: %s\n", time.Now().Format("2006-01-02 15:04:05.000"))

	if state.Core == nil || state.Core.Proximity == nil {
		b.WriteString("\nProximity controller is unavailable.\n")
		return b.String()
	}

	diag := state.Core.Proximity.SnapshotDiagnostics()
	ds := state.Core.DiscordService

	b.WriteString("\n=== [Discord Client] ===\n")
	fmt.Fprintf(&b, "RoomVCEnabled: %t  UserOptedIn: %t  RoomKey: %s\n", diag.RoomVCEnabled, diag.UserOptedIn, emptyDash(diag.RoomKey))
	fmt.Fprintf(&b, "RoomID: %s  ServerLobbyID: %d  Status: %s  SelfVoice: %s\n", emptyDash(diag.RoomID), diag.ServerDiscordLobbyID, emptyDash(diag.ServerLobbyStatus), emptyDash(diag.SelfVoiceStatus))
	if diag.ServerLobbyErrorCode != "" || !diag.ServerLobbyRetryAfter.IsZero() {
		retryStr := "-"
		if !diag.ServerLobbyRetryAfter.IsZero() {
			retryStr = diag.ServerLobbyRetryAfter.Format(time.RFC3339)
		}
		fmt.Fprintf(&b, "LobbyError: %s (permanent=%t, retry_after=%s)\n", emptyDash(diag.ServerLobbyErrorCode), diag.ServerLobbyErrorPermanent, retryStr)
	}
	fmt.Fprintf(&b, "RoomSession: active=%t  sse=%t  effHost=%d  authHost=%t  ver=%d\n", diag.RoomVoiceSessionActive, diag.RoomVoiceSSEConnected, diag.RoomVoiceEffectiveHostID, diag.RoomVoiceAuthorizedHost, diag.RoomVoiceVersion)
	fmt.Fprintf(&b, "LoggedIn: %t  ClientReady: %t  LocalUserID: %d\n", diag.DiscordLoggedIn, diag.DiscordClientReady, diag.LocalDiscordUID)
	if ds != nil {
		rawStatus, statusName, cErr, cCode := ds.ClientStatusInfo()
		fmt.Fprintf(&b, "ClientStatus: %s (%d)  ClientError: %d  Code: %d\n", statusName, rawStatus, cErr, cCode)
	}
	var sdkLobbyIDs []uint64
	if ds != nil {
		sdkLobbyIDs = ds.ActiveLobbyIDs()
	}
	fmt.Fprintf(&b, "ActiveLobbyID: %d  SDKLobbyIDs: %v\n", diag.ActiveLobbyID, sdkLobbyIDs)
	fmt.Fprintf(&b, "SecretKey: %s\n", emptyDash(diag.LobbySecretKey))
	fmt.Fprintf(&b, "IsHost: %t  HostVerified: %t  RateLimited: %t\n", diag.IsHost, diag.HostVerified, diag.RateLimited)
	if diag.RateLimited {
		fmt.Fprintf(&b, "RateLimitUntil: %s\n", diag.RateLimitUntil.Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "LastError: %s\n", emptyDash(diag.LastError))
	fmt.Fprintf(&b, "LobbyMetadata: %s\n", formatStringMap(diag.LobbyMetadata))

	b.WriteString("\n=== [Voice Call] ===\n")
	v := diag.Voice
	fmt.Fprintf(&b, "CallStatus: %s (%d)  ActiveLobbyID: %d  ChannelID: %d\n", emptyDash(v.StatusName), v.RawStatus, v.ActiveLobbyID, v.ChannelID)
	fmt.Fprintf(&b, "CallError: %d (%s)  Detail: %d  LastError: %s\n", v.LastCallError, emptyDash(v.LastCallErrorStr), v.LastCallErrorCode, emptyDash(v.LastError))
	fmt.Fprintf(&b, "AudioPipeline: DSP  StereoPan: %t  InputMode: %s\n", diag.StereoEnabled, emptyDash(string(v.InputMode)))
	fmt.Fprintf(&b, "VADAuto: %t  VADThreshold: %.1f dB  PTTDelay: %d ms  PTTActive: %t\n", v.VADAuto, v.VADThresholdDB, v.PTTReleaseDelayMs, v.PTTActive)
	fmt.Fprintf(&b, "SelfMute: %t  SelfDeaf: %t  NoAudioInput: %t\n", v.SelfMute, v.SelfDeaf, diag.NoAudioInput)
	if devCache != nil {
		devCache.mu.Lock()
		inDev, outDev := devCache.input, devCache.output
		inVol, outVol := devCache.inVol, devCache.outVol
		hasVol := devCache.hasVol
		devCache.mu.Unlock()
		if hasVol {
			fmt.Fprintf(&b, "InputVolume: %.0f%%  OutputVolume: %.0f%%\n", inVol, outVol)
		} else {
			b.WriteString("InputVolume: -  OutputVolume: -\n")
		}
		fmt.Fprintf(&b, "CurrentInputDevice: %s (id=%s, default=%t)\n", emptyDash(inDev.Name), emptyDash(inDev.ID), inDev.IsDefault)
		fmt.Fprintf(&b, "CurrentOutputDevice: %s (id=%s, default=%t)\n", emptyDash(outDev.Name), emptyDash(outDev.ID), outDev.IsDefault)
	}
	fmt.Fprintf(&b, "Call.GetParticipants: %v\n", v.CallParticipants)
	fmt.Fprintf(&b, "SpeakingUsers: %v\n", v.SpeakingUsers)

	b.WriteString("\n=== [Game / IPC v2] ===\n")
	fmt.Fprintf(&b, "IPCConnected: %t  IPCStale: %t  SnapshotAgeMs: %d\n", diag.IPCConnected, diag.IPCStale, diag.LastSnapshotAgeMs)
	fmt.Fprintf(&b, "InGameRoom: %t  LobbyCode: %s  Phase: %s  MapID: %d\n", diag.InGameRoom, emptyDash(diag.LobbyCode), diag.Phase, diag.MapID)
	fmt.Fprintf(&b, "MatchMaker: %s  Server: %s\n", emptyDash(diag.MatchMakerEndpoint), emptyDash(diag.ServerEndpoint))
	fmt.Fprintf(&b, "HostClientID: %d  LocalClientID: %d  LocalPlayerID: %d  Players: %d\n", diag.HostClientID, diag.LocalClientID, diag.LocalPlayerID, diag.PlayerCount)
	if len(diag.UnlinkedPlayers) == 0 {
		b.WriteString("UnlinkedPlayers: (none)\n")
	} else {
		parts := make([]string, 0, len(diag.UnlinkedPlayers))
		for _, p := range diag.UnlinkedPlayers {
			parts = append(parts, fmt.Sprintf("%s(cid=%d,pid=%d,local=%t)", p.Name, p.ClientID, p.PlayerID, p.IsLocal))
		}
		fmt.Fprintf(&b, "UnlinkedPlayers: %s\n", strings.Join(parts, ", "))
	}

	b.WriteString("\n=== [Members & Spatial Targets] ===\n")
	if len(diag.Members) == 0 {
		b.WriteString("(no lobby members)\n")
	} else {
		for _, m := range diag.Members {
			fmt.Fprintf(&b, "- UID=%d Name=%q Connected=%t InCall=%t InCallInfo=%t Speaking=%t RemoteMute=%t RemoteDeaf=%t\n",
				m.UserID, m.DisplayName, m.Connected, m.InCall, m.InCallInfo, m.IsSpeaking, m.IsRemoteMuted, m.IsRemoteDeaf)
			fmt.Fprintf(&b, "  Meta: %s\n", formatStringMap(m.RawMetadata))
			if m.LinkedPlayer != nil {
				lp := m.LinkedPlayer
				fmt.Fprintf(&b, "  Player: %q cid=%d pid=%d pos=(%.2f,%.2f) dead=%t vent=%t occ=%t(%.2f) local=%t\n",
					lp.Name, lp.ClientID, lp.PlayerID, lp.X, lp.Y, lp.IsDead, lp.InVent, lp.Occluded, lp.OcclusionFactor, lp.IsLocal)
			} else {
				b.WriteString("  Player: (unlinked)\n")
			}
			if m.Target != nil {
				fmt.Fprintf(&b, "  Target: gain=%.3f pan=%.2f muted=%t muffle=%.2f dist=%.2f reason=%s\n",
					m.Target.Gain, m.Target.Pan, m.Target.Muted, m.Target.MuffleFactor, m.Target.Distance, m.Target.Reason)
			}
			if m.Applied != nil {
				fmt.Fprintf(&b, "  AppliedSDK: vol=%.1f%% muted=%t\n", m.Applied.VolumePct, m.Applied.Muted)
			}
		}
	}

	b.WriteString("\n=== [Recent Discord Voice SDK Logs] ===\n")
	if ds == nil {
		b.WriteString("(DiscordService unavailable)\n")
	} else {
		logs := ds.RecentVoiceLogs()
		if len(logs) == 0 {
			b.WriteString("(no voice logs captured yet)\n")
		} else {
			start := 0
			if len(logs) > 50 {
				start = len(logs) - 50
			}
			for _, line := range logs[start:] {
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
	}

	return b.String()
}

func formatStringMap(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	cp := maps.Clone(m)
	keys := make([]string, 0, len(cp))
	for k := range cp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", k, cp[k]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
