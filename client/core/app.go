package core

import (
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"uuid"

	sdk "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/core/epic"
	"github.com/ikafly144/au_mod_installer/v2/client/core/friends"
	"github.com/ikafly144/au_mod_installer/v2/client/core/invites"
	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
	"github.com/ikafly144/au_mod_installer/v2/client/core/updater"
	"github.com/ikafly144/au_mod_installer/v2/client/core/voice"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
	"github.com/ikafly144/au_mod_installer/v2/pkg/progress"
)

const (
	ProfileVersionV1               = "v1"
	ProfileVersionV2               = "v2"
	ProfileVersion                 = ProfileVersionV2
	ProfileArchiveDownloadTimeout  = 30 * time.Second
	ProfileArchiveDownloadMaxBytes = int64(64 << 20)
	maxSharedProfileURIJSONBytes   = int64(1 << 20)
)

type App struct {
	Version            string
	ConfigDir          string
	Rest               rest.Client
	ProfileManager     *profile.Manager
	EpicSessionManager *aumgr.EpicSessionManager
	EpicApi            *aumgr.EpicApi

	DiscordService *discord.DiscordService
	Proximity      *proximity.Controller
	Updater        *updater.Service
	Voice          *voice.Manager
	Epic           *epic.Service
	Invites        *invites.Manager
	Friends        *friends.Service
	BlockList      *friends.CompositeBlockListProvider

	// Running profile state
	ipcDispatchMu      sync.Mutex
	runningProfileMu   sync.Mutex
	runningProfileID   uuid.UUID
	launchingProfileID uuid.UUID
	launchingProfile   bool
	runningDirectJoin  bool
	runningProximity   bool
	runningGamePID     int
	runningStartedAt   time.Time
	lobbyPollStop      func()
	lobbyPollGen       uint64
	proximityIPCStop   context.CancelFunc
	proximityIPCGen    uint64
	lobbyInfo          *IPCLobbyInfo

	// Callbacks for state changes
	OnGameStarted           func(profileID uuid.UUID, pid int)
	OnGameExited            func(profileID uuid.UUID)
	OnLobbyInfoUpdated      func(info *IPCLobbyInfo)
	OnProfileMetricsUpdated func(profileID uuid.UUID)

	// Shared room state
	roomShareMu           sync.Mutex
	roomShareGenerating   bool
	roomShareCache        SharedRoomLink
	currentRoomModeKey    string
	currentRoomMode       string
	roomShareLinkOpGen    uint64
	roomShareHeartbeatGen uint64

	// Throttled native presence state
	presenceMu                 sync.Mutex
	lastNativePresence         commonrest.UpdatePresenceRequest
	lastNativePresenceAt       time.Time
	nativePresenceBackoffUntil time.Time
	nativePresenceInFlight     bool

	// Server-evaluated feature flags
	flags            flagsState
	discordReadyCbID int

	// UI-agnostic injected ports
	prefs     ports.PreferencesStore
	localizer ports.Localizer
}

type appOptions struct {
	prefs     ports.PreferencesStore
	localizer ports.Localizer
}

// Option configures optional dependencies for App.
type Option func(*appOptions)

// WithPreferences injects a UI-agnostic preferences store into App.
func WithPreferences(store ports.PreferencesStore) Option {
	return func(o *appOptions) {
		o.prefs = store
	}
}

// WithLocalizer injects a UI-agnostic localizer into App.
func WithLocalizer(l ports.Localizer) Option {
	return func(o *appOptions) {
		o.localizer = l
	}
}

// Preferences returns the configured PreferencesStore (never nil).
func (a *App) Preferences() ports.PreferencesStore {
	if a == nil || a.prefs == nil {
		return ports.NopPreferencesStore{}
	}
	return a.prefs
}

// Localizer returns the configured Localizer (never nil).
func (a *App) Localizer() ports.Localizer {
	if a == nil || a.localizer == nil {
		return ports.NopLocalizer{}
	}
	return a.localizer
}

func (a *App) localizeKey(key, fallback string, data ...any) string {
	return a.Localizer().LocalizeKey(key, fallback, data...)
}

const (
	RoomShareModePublic       = "public"
	RoomShareModeInviteOnly   = "invite_only"
	RoomShareModePrivate      = "private"
	PrefDefaultRoomVisibility = "default_room_visibility"
)

// NormalizeRoomShareMode normalizes a room share mode string, defaulting to public.
func NormalizeRoomShareMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RoomShareModePublic:
		return RoomShareModePublic
	case RoomShareModeInviteOnly:
		return RoomShareModeInviteOnly
	case RoomShareModePrivate:
		return RoomShareModePrivate
	default:
		return RoomShareModePublic
	}
}

// DefaultRoomShareMode returns the user's configured default visibility for newly hosted rooms,
// migrating cleanly from legacy auto_sharing / public_party preferences when unset.
func (a *App) DefaultRoomShareMode() string {
	prefs := a.Preferences()
	if raw := strings.TrimSpace(prefs.StringWithFallback(PrefDefaultRoomVisibility, "")); raw != "" {
		return NormalizeRoomShareMode(raw)
	}
	if !prefs.BoolWithFallback("auto_sharing", true) {
		return RoomShareModePrivate
	}
	if !prefs.BoolWithFallback("public_party", true) {
		return RoomShareModeInviteOnly
	}
	return RoomShareModePublic
}

// SetDefaultRoomShareMode persists the user's default visibility for newly hosted rooms.
func (a *App) SetDefaultRoomShareMode(mode string) {
	norm := NormalizeRoomShareMode(mode)
	prefs := a.Preferences()
	prefs.SetString(PrefDefaultRoomVisibility, norm)
	prefs.SetBool("auto_sharing", norm != RoomShareModePrivate)
	prefs.SetBool("public_party", norm == RoomShareModePublic)
}

type SharedRoomLink struct {
	RoomKey               string
	RoomID                string
	ShareMode             string
	ShareGeneration       uint64
	FriendsOpen           bool
	ShareExpiresAt        time.Time
	DiscordJoinURL        string
	ShareLinkURL          string
	ShareLinkExpiresAt    time.Time
	LastHeartbeatAt       time.Time
	InFlight              bool
	PendingForceHeartbeat bool
}

// HasActiveTempJoinLink reports whether an external temporary join link is active and unexpired.
func (s SharedRoomLink) HasActiveTempJoinLink(now time.Time) bool {
	return strings.TrimSpace(s.ShareLinkURL) != "" && s.ShareLinkExpiresAt.After(now)
}

const (
	discordMinJoinSecretLen = 2
	discordMaxJoinSecretLen = 128
	nativePresenceThrottle  = 20 * time.Second
)

// MatchesLobby reports whether this cached share link matches the running host lobby
// and profile without touching disk.
func (s SharedRoomLink) MatchesLobby(lobby *IPCLobbyInfo, profileID uuid.UUID) bool {
	if lobby == nil || !lobby.IsConnected || profileID == uuid.Nil() {
		return false
	}
	if lobby.IsHost != nil && !*lobby.IsHost {
		return false
	}
	code := strings.ToUpper(strings.TrimSpace(lobby.LobbyCode))
	ip := strings.TrimSpace(lobby.ServerIP)
	if code == "" || ip == "" || lobby.ServerPort <= 0 {
		return false
	}
	prefix := code + "|" + ip + "|" + fmt.Sprint(lobby.ServerPort) + "|"
	suffix := "|" + profileID.String()
	return strings.HasPrefix(s.RoomKey, prefix) && strings.HasSuffix(s.RoomKey, suffix)
}

func (a *App) activeJoinableShareForLobby(profileID uuid.UUID, lobby *IPCLobbyInfo, now time.Time) (SharedRoomLink, bool) {
	if lobby == nil || !lobby.IsConnected || lobby.GameState != "Joined" {
		return SharedRoomLink{}, false
	}
	if lobby.MaxPlayers <= 0 || lobby.JoinedPlayers <= 0 {
		return SharedRoomLink{}, false
	}
	share := a.GetSharedRoom()
	if !share.FriendsOpen {
		return SharedRoomLink{}, false
	}
	urlStr := strings.TrimSpace(share.DiscordJoinURL)
	if urlStr == "" || !share.ShareExpiresAt.After(now) {
		return SharedRoomLink{}, false
	}
	if !share.MatchesLobby(lobby, profileID) {
		return SharedRoomLink{}, false
	}
	if len(urlStr) < discordMinJoinSecretLen || len(urlStr) > discordMaxJoinSecretLen {
		slog.Warn("Shared room Discord join URL length outside Discord join secret bounds", "length", len(urlStr))
		return SharedRoomLink{}, false
	}
	share.DiscordJoinURL = urlStr
	return share, true
}

// HasActiveJoinableShare reports whether the local user is currently hosting an
// actively shared lobby that can accept Discord invites and join requests.
func (a *App) HasActiveJoinableShare() bool {
	a.runningProfileMu.Lock()
	profileID := a.runningProfileID
	lobby := a.lobbyInfo
	a.runningProfileMu.Unlock()
	if profileID == uuid.Nil() {
		return false
	}
	_, ok := a.activeJoinableShareForLobby(profileID, lobby, time.Now())
	return ok
}

// SetCurrentRoomShareMode records the selected visibility mode for the active room key.
func (a *App) SetCurrentRoomShareMode(roomKey, mode string) {
	a.roomShareMu.Lock()
	if roomKey == "" {
		a.currentRoomModeKey = ""
		a.currentRoomMode = ""
	} else {
		a.currentRoomModeKey = roomKey
		a.currentRoomMode = NormalizeRoomShareMode(mode)
	}
	a.roomShareMu.Unlock()
}

// ClearCurrentRoomShareMode clears the room-key-scoped visibility override.
func (a *App) ClearCurrentRoomShareMode() {
	a.roomShareMu.Lock()
	a.currentRoomModeKey = ""
	a.currentRoomMode = ""
	a.roomShareMu.Unlock()
}

// CurrentRoomShareModeForKey returns the effective visibility mode for roomKey,
// falling back to the user's configured default when unset for that room.
func (a *App) CurrentRoomShareModeForKey(roomKey string) string {
	a.roomShareMu.Lock()
	if roomKey != "" {
		if a.currentRoomModeKey == roomKey && a.currentRoomMode != "" {
			mode := a.currentRoomMode
			a.roomShareMu.Unlock()
			return mode
		}
		if a.roomShareCache.RoomKey == roomKey && a.roomShareCache.ShareMode != "" {
			mode := a.roomShareCache.ShareMode
			a.roomShareMu.Unlock()
			return mode
		}
	}
	a.roomShareMu.Unlock()
	return a.DefaultRoomShareMode()
}

// CurrentRoomShareMode returns the effective visibility mode for the currently hosted room.
func (a *App) CurrentRoomShareMode() string {
	a.runningProfileMu.Lock()
	profileID := a.runningProfileID
	lobby := a.lobbyInfo
	a.runningProfileMu.Unlock()

	if room, ok := a.CurrentRoomInfo(lobby); ok && profileID != uuid.Nil() {
		return a.CurrentRoomShareModeForKey(RoomKeyForCache(room, profileID))
	}
	a.roomShareMu.Lock()
	if a.currentRoomMode != "" {
		mode := a.currentRoomMode
		a.roomShareMu.Unlock()
		return mode
	}
	if a.roomShareCache.ShareMode != "" {
		mode := a.roomShareCache.ShareMode
		a.roomShareMu.Unlock()
		return mode
	}
	a.roomShareMu.Unlock()
	return a.DefaultRoomShareMode()
}

// IsCurrentRoomPublic reports whether the currently hosted room is set to public visibility.
func (a *App) IsCurrentRoomPublic() bool {
	return a.CurrentRoomShareMode() == RoomShareModePublic
}

func (a *App) GetSharedRoom() SharedRoomLink {
	a.roomShareMu.Lock()
	defer a.roomShareMu.Unlock()
	return a.roomShareCache
}

func (a *App) SetSharedRoom(link SharedRoomLink) {
	a.roomShareMu.Lock()
	a.roomShareCache = link
	a.roomShareLinkOpGen++
	if link.RoomKey != "" && link.ShareMode != "" {
		a.currentRoomModeKey = link.RoomKey
		a.currentRoomMode = NormalizeRoomShareMode(link.ShareMode)
	}
	a.roomShareMu.Unlock()
}

func (a *App) SetTempJoinLink(roomID, linkURL string, expiresAt time.Time) bool {
	a.roomShareMu.Lock()
	defer a.roomShareMu.Unlock()
	if roomID == "" || a.roomShareCache.RoomID != roomID {
		return false
	}
	a.roomShareCache.ShareLinkURL = linkURL
	a.roomShareCache.ShareLinkExpiresAt = expiresAt
	a.roomShareLinkOpGen++
	return true
}

func (a *App) ClearTempJoinLink(roomID string) (shouldDeleteShare bool) {
	a.roomShareMu.Lock()
	if a.roomShareCache.RoomID == roomID {
		a.roomShareCache.ShareLinkURL = ""
		a.roomShareCache.ShareLinkExpiresAt = time.Time{}
		a.roomShareLinkOpGen++
		shouldDeleteShare = !a.roomShareCache.FriendsOpen
	}
	a.roomShareMu.Unlock()
	return shouldDeleteShare
}

// ClearExpiredTempJoinLink clears the cached external temporary join link if it has expired.
func (a *App) ClearExpiredTempJoinLink(now time.Time) (expired bool, shouldDeleteShare bool) {
	a.roomShareMu.Lock()
	if a.roomShareCache.ShareLinkURL != "" && !a.roomShareCache.ShareLinkExpiresAt.After(now) {
		a.roomShareCache.ShareLinkURL = ""
		a.roomShareCache.ShareLinkExpiresAt = time.Time{}
		a.roomShareLinkOpGen++
		expired = true
		shouldDeleteShare = !a.roomShareCache.FriendsOpen && a.roomShareCache.RoomID != ""
	}
	a.roomShareMu.Unlock()
	return expired, shouldDeleteShare
}

func (a *App) UpdateSharedRoomMode(roomKey, mode string) (hasRoom bool, shouldDeleteShare bool) {
	norm := NormalizeRoomShareMode(mode)
	friendsOpen := norm != RoomShareModePrivate
	a.roomShareMu.Lock()
	a.roomShareLinkOpGen++
	if roomKey != "" {
		a.currentRoomModeKey = roomKey
		a.currentRoomMode = norm
	}
	if a.roomShareCache.RoomID != "" && a.roomShareCache.RoomKey == roomKey {
		hasRoom = true
		a.roomShareCache.ShareMode = norm
		a.roomShareCache.FriendsOpen = friendsOpen
		if !friendsOpen {
			a.roomShareCache.DiscordJoinURL = ""
			if !a.roomShareCache.HasActiveTempJoinLink(time.Now()) {
				shouldDeleteShare = true
			}
		}
	}
	a.roomShareMu.Unlock()
	return hasRoom, shouldDeleteShare
}

func (a *App) SetRoomShareGenerating(generating bool) {
	a.roomShareMu.Lock()
	a.roomShareGenerating = generating
	a.roomShareMu.Unlock()
}

func (a *App) IsRoomShareGenerating() bool {
	a.roomShareMu.Lock()
	defer a.roomShareMu.Unlock()
	return a.roomShareGenerating
}

func (a *App) InvalidateCachedRoomShareAsync() {
	a.roomShareMu.Lock()
	cache := a.roomShareCache
	a.roomShareCache = SharedRoomLink{}
	a.roomShareLinkOpGen++
	a.roomShareMu.Unlock()
	if cache.RoomID == "" || a.Rest == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.Rest.DeleteRoomShare(ctx, cache.RoomID); err != nil {
			slog.Warn("Failed to invalidate shared room link", "error", err, "room_id", cache.RoomID)
		}
	}()
}

// InvalidateCachedRoomShareSync clears the cached room share (preserving the room's selected
// visibility mode) and deletes the server-side share synchronously.
func (a *App) InvalidateCachedRoomShareSync() {
	a.roomShareMu.Lock()
	cache := a.roomShareCache
	a.roomShareCache = SharedRoomLink{}
	a.roomShareLinkOpGen++
	a.roomShareMu.Unlock()
	if cache.RoomID == "" || a.Rest == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.Rest.DeleteRoomShare(ctx, cache.RoomID); err != nil {
		slog.Warn("Failed to invalidate shared room link", "error", err, "room_id", cache.RoomID)
	}
}

func visibilityForShareMode(mode string) string {
	if mode == RoomShareModePublic {
		return commonrest.RoomVisibilityPublic
	}
	return commonrest.RoomVisibilityInviteOnly
}

func (a *App) currentRoomVisibility() string {
	return visibilityForShareMode(a.CurrentRoomShareMode())
}

func (a *App) resolveServerRelativeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || a.Rest == nil {
		return raw
	}
	base := strings.TrimRight(strings.TrimSpace(a.Rest.ServerBaseURL()), "/")
	if base == "" {
		return raw
	}
	return base + raw
}

func (a *App) HeartbeatRoomShareAsync() {
	a.heartbeatRoomShareAsync(false)
}

func (a *App) SyncRoomShareVisibilityAsync() {
	a.heartbeatRoomShareAsync(true)
}

func (a *App) heartbeatRoomShareAsync(force bool) {
	a.roomShareMu.Lock()
	if a.roomShareCache.RoomID == "" {
		a.roomShareMu.Unlock()
		return
	}
	if a.roomShareCache.InFlight {
		if force {
			a.roomShareCache.PendingForceHeartbeat = true
		}
		a.roomShareMu.Unlock()
		return
	}
	cache := a.roomShareCache
	a.roomShareMu.Unlock()

	// Check if current room matches
	a.runningProfileMu.Lock()
	profileID := a.runningProfileID
	lobby := a.lobbyInfo
	a.runningProfileMu.Unlock()

	room, ok := a.CurrentRoomInfo(lobby)
	if !ok {
		return
	}
	roomKey := RoomKeyForCache(room, profileID)
	if cache.RoomKey != roomKey {
		return
	}

	// Heartbeat periodically (every 30s) or when approaching expiration (< 5 min).
	now := time.Now()
	if !force && !cache.LastHeartbeatAt.IsZero() && now.Sub(cache.LastHeartbeatAt) < 30*time.Second && cache.ShareExpiresAt.After(now.Add(5*time.Minute)) {
		return
	}

	a.roomShareMu.Lock()
	if a.roomShareCache.RoomID != cache.RoomID {
		a.roomShareMu.Unlock()
		return
	}
	if a.roomShareCache.InFlight {
		if force {
			a.roomShareCache.PendingForceHeartbeat = true
		}
		a.roomShareMu.Unlock()
		return
	}
	a.roomShareCache.InFlight = true
	a.roomShareCache.PendingForceHeartbeat = false
	a.roomShareHeartbeatGen++
	hbGen := a.roomShareHeartbeatGen
	startLinkGen := a.roomShareLinkOpGen
	shareGen := a.roomShareCache.ShareGeneration
	friendsOpen := a.roomShareCache.FriendsOpen
	visibility := visibilityForShareMode(a.roomShareCache.ShareMode)
	a.roomShareMu.Unlock()

	var shareGenPtr *uint64
	if shareGen > 0 {
		shareGenPtr = &shareGen
	}

	var clientID, hostClientID int
	if a.Proximity != nil {
		voiceKey := proximity.ComputeRoomVoiceKey(room.MatchMakerIp, int(room.MatchMakerPort), room.ServerIP, int(room.ServerPort), room.LobbyCode)
		_, clientID, hostClientID, _ = a.Proximity.CurrentRoomIDForKey(voiceKey)
	}
	gameState := commonrest.RoomStateLobby
	if lobby != nil && strings.EqualFold(lobby.GameState, "Started") {
		gameState = commonrest.RoomStateInMatch
	}

	go func() {
		defer func() {
			var retryForce bool
			a.roomShareMu.Lock()
			if a.roomShareCache.RoomID == cache.RoomID && a.roomShareHeartbeatGen == hbGen {
				a.roomShareCache.InFlight = false
				if a.roomShareCache.PendingForceHeartbeat {
					a.roomShareCache.PendingForceHeartbeat = false
					retryForce = true
				}
			}
			a.roomShareMu.Unlock()
			if retryForce {
				a.heartbeatRoomShareAsync(true)
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rs, err := a.Rest.HeartbeatRoom(ctx, cache.RoomID, commonrest.RoomHeartbeatRequest{
			ClientID:        clientID,
			HostClientID:    hostClientID,
			State:           gameState,
			Visibility:      visibility,
			FriendsOpen:     &friendsOpen,
			ShareGeneration: shareGenPtr,
			Room:            &room,
		})
		if err != nil {
			slog.Warn("Failed to heartbeat shared room link", "error", err, "room_id", cache.RoomID)
			return
		}
		var refreshPresence bool
		a.roomShareMu.Lock()
		if a.roomShareCache.RoomID == cache.RoomID && a.roomShareLinkOpGen == startLinkGen {
			a.roomShareCache.LastHeartbeatAt = time.Now()
			if rs != nil && rs.Room.Share != nil {
				if !rs.Room.Share.ExpiresAt.IsZero() {
					a.roomShareCache.ShareExpiresAt = rs.Room.Share.ExpiresAt
				}
				if rs.Room.Share.ShareGeneration > 0 {
					a.roomShareCache.ShareGeneration = rs.Room.Share.ShareGeneration
				}
				newDiscordURL := a.resolveServerRelativeURL(rs.Room.Share.DiscordJoinURL)
				if a.roomShareCache.DiscordJoinURL != newDiscordURL {
					a.roomShareCache.DiscordJoinURL = newDiscordURL
					refreshPresence = true
				}
				if rs.Room.Share.JoinLink != nil && rs.Room.Share.JoinLink.URL != "" {
					a.roomShareCache.ShareLinkURL = a.resolveServerRelativeURL(rs.Room.Share.JoinLink.URL)
					a.roomShareCache.ShareLinkExpiresAt = rs.Room.Share.JoinLink.ExpiresAt
				} else {
					a.roomShareCache.ShareLinkURL = ""
					a.roomShareCache.ShareLinkExpiresAt = time.Time{}
				}
			}
		}
		a.roomShareMu.Unlock()
		if refreshPresence {
			a.RefreshRichPresence()
		}
	}()
}

func RoomKeyForCache(room commonrest.RoomInfo, profileID uuid.UUID) string {
	return strings.ToUpper(strings.TrimSpace(room.LobbyCode)) + "|" + strings.TrimSpace(room.ServerIP) + "|" + fmt.Sprint(room.ServerPort) + "|" + strings.TrimSpace(room.GameVersion) + "|" + strings.TrimSpace(room.LauncherVersion) + "|" + profileID.String()
}

func (a *App) GetLobbyInfo() *IPCLobbyInfo {
	a.runningProfileMu.Lock()
	defer a.runningProfileMu.Unlock()
	return a.lobbyInfo
}

func (a *App) StartActivityPolling(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.updateRichPresence()
			}
		}
	}()
}

func (a *App) RefreshRichPresence() {
	go a.updateRichPresence()
}

func (a *App) StartFriendsSync(ctx context.Context) {
	if a == nil || a.Friends == nil {
		return
	}
	a.Friends.Start(ctx)
}

func (a *App) buildNativePresenceRequest(profileID uuid.UUID, lobby *IPCLobbyInfo) commonrest.UpdatePresenceRequest {
	if profileID == uuid.Nil() {
		return commonrest.UpdatePresenceRequest{
			Status: commonrest.PresenceStatusOnline,
		}
	}
	req := commonrest.UpdatePresenceRequest{
		Status: commonrest.PresenceStatusInMenu,
	}
	if prof, ok := a.ProfileManager.Get(profileID); ok {
		req.ProfileName = prof.Name
	}
	if lobby != nil && lobby.IsConnected {
		if strings.EqualFold(lobby.GameState, "Started") {
			req.Status = commonrest.PresenceStatusInGame
		} else {
			req.Status = commonrest.PresenceStatusInLobby
		}
		req.PlayerCount = lobby.JoinedPlayers
		req.MaxPlayers = lobby.MaxPlayers
		share, canAcceptJoin := a.activeJoinableShareForLobby(profileID, lobby, time.Now())
		if canAcceptJoin {
			req.RoomID = share.RoomID
			req.Joinable = true
			req.RoomPrivacy = visibilityForShareMode(share.ShareMode)
		} else {
			req.RoomPrivacy = a.currentRoomVisibility()
		}
	}
	return req
}

func (a *App) syncNativePresenceAsync(profileID uuid.UUID, lobby *IPCLobbyInfo) {
	if a == nil || a.Friends == nil {
		return
	}
	req := a.buildNativePresenceRequest(profileID, lobby)
	now := time.Now()

	a.presenceMu.Lock()
	if a.nativePresenceInFlight {
		a.presenceMu.Unlock()
		return
	}
	if req == a.lastNativePresence && !a.lastNativePresenceAt.IsZero() && now.Sub(a.lastNativePresenceAt) < nativePresenceThrottle {
		a.presenceMu.Unlock()
		return
	}
	if !a.nativePresenceBackoffUntil.IsZero() && now.Before(a.nativePresenceBackoffUntil) {
		a.presenceMu.Unlock()
		return
	}
	a.nativePresenceInFlight = true
	a.presenceMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.Friends.UpdatePresence(ctx, req)

		a.presenceMu.Lock()
		a.nativePresenceInFlight = false
		if err != nil {
			a.nativePresenceBackoffUntil = time.Now().Add(nativePresenceThrottle)
		} else {
			a.lastNativePresence = req
			a.lastNativePresenceAt = time.Now()
			a.nativePresenceBackoffUntil = time.Time{}
		}
		a.presenceMu.Unlock()
		if err != nil {
			slog.Debug("Failed to update native presence", "error", err)
		}
	}()
}

func (a *App) updateRichPresence() {
	a.runningProfileMu.Lock()
	profileID := a.runningProfileID
	lobby := a.lobbyInfo
	runningStartedAt := a.runningStartedAt
	a.runningProfileMu.Unlock()

	a.syncNativePresenceAsync(profileID, lobby)

	if a.DiscordService == nil {
		return
	}

	if profileID == uuid.Nil() {
		a.DiscordService.ClearActivity()
		// Auto-stop sharing when game ends
		a.InvalidateCachedRoomShareAsync()
		return
	}

	prof, ok := a.ProfileManager.Get(profileID)
	if !ok {
		a.DiscordService.ClearActivity()
		return
	}

	act := sdk.NewActivity()
	act.SetType(sdk.ActivityTypesPlaying)
	act.SetName("Mod of Us")
	act.SetDetails(fmt.Sprintf("Playing %s", prof.Name))
	act.SetSupportedPlatforms(sdk.ActivityGamePlatformsDesktop)

	assets := sdk.NewActivityAssets()
	assets.SetLargeImage("icon")
	if a.Version != "" {
		assets.SetLargeText(fmt.Sprintf("Mod of Us %s", a.Version))
	} else {
		assets.SetLargeText("Mod of Us")
	}
	act.SetAssets(assets)

	if !runningStartedAt.IsZero() {
		timestamp := sdk.NewActivityTimestamps()
		timestamp.SetStart(uint64(runningStartedAt.UnixMilli()))
		act.SetTimestamps(timestamp)
	}

	if lobby != nil && lobby.IsConnected {
		if lobby.GameState == "Started" {
			act.SetState(a.localizeKey("discord.status.in_game", "In Game"))
		} else {
			act.SetState(a.localizeKey("discord.status.in_lobby", "In Lobby")) // TODO: More detailed state based on GameState?
		}
		share, canAcceptJoin := a.activeJoinableShareForLobby(profileID, lobby, time.Now())
		if lobby.MaxPlayers > 0 && lobby.JoinedPlayers > 0 {
			lobbyHash := discord.ComputeLobbyHashHex(lobby.MatchMakerIp, lobby.MatchMakerPort, lobby.ServerIP, lobby.ServerPort, lobby.LobbyCode)
			if partyID := discord.FormatPartyID(lobby.GameState, lobbyHash, canAcceptJoin); partyID != "" {
				p := sdk.NewActivityParty()
				p.SetId(partyID)
				p.SetMaxSize(int32(lobby.MaxPlayers))
				p.SetCurrentSize(int32(lobby.JoinedPlayers))
				if a.CurrentRoomShareMode() == RoomShareModePublic {
					p.SetPrivacy(sdk.ActivityPartyPrivacyPublic)
				} else {
					p.SetPrivacy(sdk.ActivityPartyPrivacyPrivate)
				}
				act.SetParty(p)
			}
		}
		if canAcceptJoin {
			secrets := sdk.NewActivitySecrets()
			secrets.SetJoin(share.DiscordJoinURL)
			act.SetSecrets(secrets)
		}
		// Heartbeat sharing if active
		a.HeartbeatRoomShareAsync()
	} else {
		act.SetState(a.localizeKey("discord.status.in_main_menu", "In Main Menu"))
	}

	a.DiscordService.SetActivity(act, func(d *sdk.ClientResult) {
		if !d.Successful() {
			slog.Warn("Failed to update Discord activity", "error", d.ErrorCode())
		}
	})
}

func New(version string, restClient rest.Client, activityService *discord.DiscordService, opts ...Option) (*App, error) {
	var cfg appOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.prefs == nil {
		cfg.prefs = ports.NopPreferencesStore{}
	}
	if cfg.localizer == nil {
		cfg.localizer = ports.NopLocalizer{}
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get user config dir: %w", err)
	}
	appConfigDir := filepath.Join(configDir, "au_mod_installer")
	profileManager, err := profile.NewManager(appConfigDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize profile manager at %s: %w", appConfigDir, err)
	}

	epicSessionManager, err := aumgr.NewEpicSessionManager(appConfigDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create epic session manager: %w", err)
	}

	a := &App{
		Version:            version,
		ConfigDir:          appConfigDir,
		Rest:               restClient,
		ProfileManager:     profileManager,
		EpicSessionManager: epicSessionManager,
		EpicApi:            aumgr.NewEpicApi(),
		DiscordService:     activityService,
		prefs:              cfg.prefs,
		localizer:          cfg.localizer,
	}
	a.initFlagsState()
	a.Updater = updater.New(restClient, a.Preferences(), version, a.IsAnyProfileBusy)
	a.Epic = epic.New(a.EpicApi, a.EpicSessionManager)
	var discordBlockProvider proximity.BlockListProvider
	if activityService != nil {
		discordBlockProvider = activityService
	}
	a.BlockList = friends.NewCompositeBlockListProvider(discordBlockProvider)
	if restClient != nil {
		a.Friends = friends.NewService(restClient, friends.WithBlocksUpdatedCallback(a.BlockList.SetNativeBlocks))
	}
	a.Invites = invites.NewManager(compositeInviteTransport{ds: activityService, friends: a.Friends}, invites.DefaultTTL, nil)

	if activityService != nil {
		a.Proximity = proximity.NewController(discordLobbyBackend{DiscordService: activityService, blockList: a.BlockList}, activityService.Voice())
		a.Proximity.SetHostVCFlagAllowed(false)
		a.Proximity.SetGuestVCJoinFlagAllowed(true)
		a.Proximity.SetRoomVoiceBackend(restRoomVoiceBackend{client: restClient})
		a.Proximity.SetLauncherVersion(version)
		a.discordReadyCbID = activityService.AddClientReadyCallback(func() {
			if !activityService.IsLoggedIn() {
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := a.RefreshFlags(ctx); err != nil {
					slog.Warn("Failed to refresh flags after Discord login", "error", err)
				}
			}()
		})
		activityService.AddNoAudioInputCallback(func(inputDetected bool) {
			if a.Proximity != nil {
				a.Proximity.SetNoAudioInputWarning(!inputDetected)
			}
		})
		activityService.AddLogoutCallback(func() {
			if a.Invites != nil {
				a.Invites.ClearAll()
			}
			if a.Proximity != nil {
				a.Proximity.OnDiscordLoggedOut()
			}
		})
	}
	a.Voice = voice.NewManager(a.Preferences(), a.DiscordService, a.Proximity, a.SetSimulatorMode, a.Close)

	return a, nil
}

type discordLobbyBackend struct {
	*discord.DiscordService
	blockList *friends.CompositeBlockListProvider
}

func (b discordLobbyBackend) IsLoggedIn() bool {
	return b.DiscordService != nil && b.IsSessionActive()
}

func (b discordLobbyBackend) BlockedUserIDs() []uint64 {
	if b.blockList != nil {
		return b.blockList.BlockedUserIDs()
	}
	if b.DiscordService != nil {
		return b.DiscordService.BlockedUserIDs()
	}
	return nil
}

func (b discordLobbyBackend) AddBlockListChangedCallback(cb func()) int {
	if b.blockList != nil {
		return b.blockList.AddBlockListChangedCallback(cb)
	}
	if b.DiscordService != nil {
		return b.DiscordService.AddBlockListChangedCallback(cb)
	}
	return 0
}

func (b discordLobbyBackend) RemoveBlockListChangedCallback(id int) {
	if b.blockList != nil {
		b.blockList.RemoveBlockListChangedCallback(id)
		return
	}
	if b.DiscordService != nil {
		b.DiscordService.RemoveBlockListChangedCallback(id)
	}
}

var (
	_ proximity.LobbyBackend      = discordLobbyBackend{}
	_ proximity.BlockListProvider = discordLobbyBackend{}
)

type restRoomVoiceBackend struct {
	client rest.Client
}

func mapProximityRoomVoiceError(err error) error {
	switch {
	case errors.Is(err, rest.ErrRoomVoiceInsecureTransport):
		slog.Warn("Room voice signaling disabled because server URL uses non-HTTPS external HTTP", "error", err)
		return proximity.ErrRoomVoiceUnavailable
	case errors.Is(err, rest.ErrRoomVoiceUnavailable), errors.Is(err, rest.ErrDiscordNotConfigured):
		return proximity.ErrRoomVoiceUnavailable
	case errors.Is(err, rest.ErrRoomVoiceUnauthorized):
		return proximity.ErrRoomVoiceUnauthorized
	case errors.Is(err, rest.ErrRoomVoiceForbidden):
		return proximity.ErrRoomVoiceForbidden
	case errors.Is(err, rest.ErrRoomVoiceConflict):
		return proximity.ErrRoomVoiceConflict
	case errors.Is(err, rest.ErrRoomVoiceRateLimited):
		return proximity.ErrRoomVoiceRateLimited
	case errors.Is(err, rest.ErrRoomVoiceFeatureNotEnabled):
		return proximity.ErrRoomVoiceFeatureNotEnabled
	case errors.Is(err, rest.ErrRoomVoiceVCCapacityReached):
		return proximity.ErrRoomVoiceVCCapacityReached
	case errors.Is(err, rest.ErrRoomNotFound):
		return proximity.ErrRoomNotFound
	case errors.Is(err, rest.ErrRoomClosed):
		return proximity.ErrRoomClosed
	default:
		return err
	}
}

func parseUint64OrZero(raw string) uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func roomVoiceStateFromView(view commonrest.RoomView, isAuthorizedHost bool, selfAccountID string) proximity.RoomVoiceState {
	members := make([]proximity.RoomVoiceMember, 0, len(view.Members))
	selfVoiceStatus := ""
	var selfDiscordUserID uint64
	for _, m := range view.Members {
		uid := parseUint64OrZero(m.DiscordUserID)
		if selfAccountID != "" && m.AccountID == selfAccountID {
			selfVoiceStatus = m.VoiceStatus
			selfDiscordUserID = uid
		}
		members = append(members, proximity.RoomVoiceMember{
			AccountID:     m.AccountID,
			DiscordUserID: uid,
			ClientID:      m.ClientID,
			Role:          m.Role,
			VoiceStatus:   m.VoiceStatus,
			VoiceError:    m.VoiceError,
		})
	}
	st := proximity.RoomVoiceState{
		RoomID:            view.RoomID,
		RoomKey:           view.RoomKey,
		State:             view.State,
		Enabled:           view.Voice.Enabled,
		Entitled:          view.Voice.Entitled,
		SelfVoiceStatus:   selfVoiceStatus,
		SelfDiscordUserID: selfDiscordUserID,
		VoiceConfig:       view.Voice.Config,
		HostAccountID:     view.HostAccountID,
		EffectiveHostID:   view.EffectiveHostClientID,
		IsAuthorizedHost:  isAuthorizedHost,
		Version:           view.Version,
		Members:           members,
		ExpiresAt:         view.ExpiresAt,
	}
	if view.Voice.Lobby != nil {
		st.DiscordLobbyID = parseUint64OrZero(view.Voice.Lobby.ID)
		st.LobbyStatus = view.Voice.Lobby.Status
		st.LobbyErrorCode = view.Voice.Lobby.ErrorCode
		st.LobbyErrorPermanent = view.Voice.Lobby.ErrorPermanent
		st.LobbyRetryAfter = view.Voice.Lobby.RetryAfter
	}
	return st
}

func roomVoiceStateFromSnapshot(rs *commonrest.RoomSnapshotResponse, selfAccountID string) proximity.RoomVoiceState {
	if rs == nil {
		return proximity.RoomVoiceState{}
	}
	return roomVoiceStateFromView(rs.Room, rs.IsAuthorizedHost, selfAccountID)
}

func (b restRoomVoiceBackend) selfAccountID() string {
	if b.client == nil {
		return ""
	}
	return b.client.AccountID()
}

func (b restRoomVoiceBackend) CreateOrJoinRoom(ctx context.Context, roomKey string, clientID, hostClientID int, voiceConfig map[string]string) (proximity.RoomVoiceState, error) {
	if b.client == nil {
		return proximity.RoomVoiceState{}, proximity.ErrRoomVoiceUnavailable
	}
	rs, err := b.client.CreateOrJoinRoom(ctx, commonrest.RoomCreateRequest{
		RoomKey:      roomKey,
		ClientID:     clientID,
		HostClientID: hostClientID,
		VoiceConfig:  voiceConfig,
	})
	if err != nil {
		return proximity.RoomVoiceState{}, mapProximityRoomVoiceError(err)
	}
	return roomVoiceStateFromSnapshot(rs, b.selfAccountID()), nil
}

func (b restRoomVoiceBackend) HeartbeatRoom(ctx context.Context, roomID string, clientID, hostClientID int, gameState string) (proximity.RoomVoiceState, error) {
	if b.client == nil {
		return proximity.RoomVoiceState{}, proximity.ErrRoomVoiceUnavailable
	}
	rs, err := b.client.HeartbeatRoom(ctx, roomID, commonrest.RoomHeartbeatRequest{
		ClientID:     clientID,
		HostClientID: hostClientID,
		State:        gameState,
	})
	if err != nil {
		return proximity.RoomVoiceState{}, mapProximityRoomVoiceError(err)
	}
	return roomVoiceStateFromSnapshot(rs, b.selfAccountID()), nil
}

func (b restRoomVoiceBackend) LeaveRoom(ctx context.Context, roomID string) error {
	if b.client == nil {
		return proximity.ErrRoomVoiceUnavailable
	}
	return mapProximityRoomVoiceError(b.client.LeaveRoom(ctx, roomID))
}

func (b restRoomVoiceBackend) UpdateRoomVoice(ctx context.Context, roomID string, enabled *bool, voiceConfig map[string]string) (proximity.RoomVoiceState, error) {
	if b.client == nil {
		return proximity.RoomVoiceState{}, proximity.ErrRoomVoiceUnavailable
	}
	rs, err := b.client.UpdateRoomVoice(ctx, roomID, commonrest.RoomVoiceUpdateRequest{
		Enabled: enabled,
		Config:  voiceConfig,
	})
	if err != nil {
		return proximity.RoomVoiceState{}, mapProximityRoomVoiceError(err)
	}
	return roomVoiceStateFromSnapshot(rs, b.selfAccountID()), nil
}

func (b restRoomVoiceBackend) SubscribeRoomEvents(ctx context.Context, roomID string, onEvent func(proximity.RoomVoiceState)) error {
	if b.client == nil {
		return proximity.ErrRoomVoiceUnavailable
	}
	selfID := b.client.AccountID()
	err := b.client.SubscribeRoomEvents(
		ctx,
		roomID,
		func(snap commonrest.RoomSnapshotResponse) {
			if onEvent != nil {
				onEvent(roomVoiceStateFromSnapshot(&snap, selfID))
			}
		},
		func(ev commonrest.RoomEvent) {
			if onEvent != nil {
				isHost := selfID != "" && ev.Room.HostAccountID == selfID
				onEvent(roomVoiceStateFromView(ev.Room, isHost, selfID))
			}
		},
	)
	return mapProximityRoomVoiceError(err)
}

func (a *App) Close() {
	a.StopLobbyPolling()
	a.StopProximityIPC()
	if a.DiscordService != nil && a.discordReadyCbID != 0 {
		a.DiscordService.RemoveClientReadyCallback(a.discordReadyCbID)
		a.discordReadyCbID = 0
	}
	if a.Invites != nil {
		a.Invites.Close()
	}
	if a.Proximity != nil {
		a.Proximity.Close()
	}
	if a.BlockList != nil {
		a.BlockList.Close()
	}
}

func (a *App) DetectGamePath() (string, error) {
	return aumgr.GetAmongUsDir()
}

type (
	LauncherType         = aumgr.LauncherType
	DetectedInstallation = aumgr.DetectedInstallation
)

const (
	LauncherUnknown   = aumgr.LauncherUnknown
	LauncherSteam     = aumgr.LauncherSteam
	LauncherEpicGames = aumgr.LauncherEpicGames
	LauncherMicrosoft = aumgr.LauncherMicrosoft
	LauncherItch      = aumgr.LauncherItch
)

func (a *App) DetectGameInstallations() []DetectedInstallation {
	return aumgr.DetectAmongUsInstallations()
}

func (a *App) DetectLauncherType(path string) LauncherType {
	return aumgr.DetectLauncherType(path)
}

func (a *App) ClearModCache() error {
	cacheDir := filepath.Join(a.ConfigDir, "mods")
	if _, err := os.Stat(cacheDir); err == nil {
		return os.RemoveAll(cacheDir)
	}
	return nil
}

func (a *App) HandleSharedProfile(uri string) (*profile.SharedProfile, error) {
	var ok bool
	if uri, ok = strings.CutPrefix(uri, "mod-of-us://profile/"); !ok {
		return nil, fmt.Errorf("invalid profile URI")
	}
	version, encoded, ok := strings.Cut(uri, "/")
	if !ok || encoded == "" {
		return nil, fmt.Errorf("invalid profile version")
	}
	if version != ProfileVersionV1 && version != ProfileVersionV2 {
		return nil, fmt.Errorf("unsupported profile version: %s", version)
	}

	reader, err := zlib.NewReader(base64.NewDecoder(base64.RawURLEncoding, strings.NewReader(encoded)))
	if err != nil {
		return nil, fmt.Errorf("failed to decode profile data: %w", err)
	}
	defer reader.Close()

	raw, err := io.ReadAll(io.LimitReader(reader, maxSharedProfileURIJSONBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read profile JSON: %w", err)
	}
	if int64(len(raw)) > maxSharedProfileURIJSONBytes {
		return nil, fmt.Errorf("profile data is too large")
	}

	var prof *profile.SharedProfile
	switch version {
	case ProfileVersionV2:
		prof, err = profile.DecodeSharedProfileV2(raw)
	case ProfileVersionV1:
		prof, err = profile.DecodeSharedProfileV1(raw)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to decode profile JSON: %w", err)
	}

	// Reset ID to avoid collision if it's a known one, but maybe better to let user decide?
	// For now, let's keep it but user should confirm import.
	return prof, nil
}

func (a *App) HandleSharedProfileArchive(reader io.ReaderAt, size int64) (*profile.SharedProfile, []byte, error) {
	prof, iconPNG, err := profile.DecodeSharedArchive(reader, size)
	if err != nil {
		return nil, nil, err
	}
	return prof, iconPNG, nil
}

func (a *App) HandleSharedProfileArchiveFile(path string) (*profile.SharedProfile, []byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read profile archive: %w", err)
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to stat profile archive: %w", err)
	}

	return a.HandleSharedProfileArchive(file, stat.Size())
}

func (a *App) ExportProfile(prof profile.Profile) (string, error) {
	builder := &strings.Builder{}
	b64 := base64.NewEncoder(base64.RawURLEncoding, builder)
	writer := zlib.NewWriter(b64)

	shared := prof.MakeShared()
	shared.LauncherVersion = versioning.NormalizeLauncherVersion(a.Version)
	if err := json.MarshalWrite(writer, shared); err != nil {
		_ = writer.Close()
		_ = b64.Close()
		return "", err
	}
	if err := writer.Close(); err != nil {
		_ = b64.Close()
		return "", err
	}
	if err := b64.Close(); err != nil {
		return "", err
	}

	return "mod-of-us://profile/" + ProfileVersionV2 + "/" + builder.String(), nil
}

func (a *App) ExportProfileArchive(prof profile.Profile, iconPNG []byte) ([]byte, error) {
	shared := prof.MakeShared()
	shared.LauncherVersion = versioning.NormalizeLauncherVersion(a.Version)
	return profile.EncodeSharedArchive(shared, iconPNG)
}

func (a *App) DownloadArchiveURLToTempFile(archiveURL string, progressListener progress.Progress) (string, error) {
	parsedURL, err := url.Parse(archiveURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse archive URL: %w", err)
	}
	if !strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https") {
		return "", fmt.Errorf("unsupported archive URL scheme: %s", parsedURL.Scheme)
	}

	ctx, cancel := context.WithTimeout(context.Background(), ProfileArchiveDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return "", fmt.Errorf("failed to create archive request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to download archive: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to download archive: unexpected status %s", resp.Status)
	}
	if resp.ContentLength > ProfileArchiveDownloadMaxBytes {
		return "", fmt.Errorf("archive is too large: %d bytes (max %d)", resp.ContentLength, ProfileArchiveDownloadMaxBytes)
	}
	if progressListener != nil {
		progressListener.SetValue(0)
		progressListener.Start()
		defer progressListener.Done()
	}

	tempFile, err := os.CreateTemp("", "mod-of-us-profile-url-*.aupack")
	if err != nil {
		return "", fmt.Errorf("failed to create temp archive file: %w", err)
	}
	tempPath := tempFile.Name()
	buf := progress.NewProgressWriter(0, 1, resp.ContentLength, progressListener, tempFile)
	written, copyErr := io.Copy(buf, io.LimitReader(resp.Body, ProfileArchiveDownloadMaxBytes+1))
	buf.Complete()
	closeErr := tempFile.Close()
	if copyErr != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("failed to save downloaded archive: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("failed to finalize downloaded archive: %w", closeErr)
	}
	if written > ProfileArchiveDownloadMaxBytes {
		_ = os.Remove(tempPath)
		return "", fmt.Errorf("archive is too large: more than %d bytes", ProfileArchiveDownloadMaxBytes)
	}
	return tempPath, nil
}

func (a *App) HandleJoinGameDownload(joinToken string, serverBase string) (*profile.SharedProfile, []byte, *LaunchJoinInfo, error) {
	client := rest.NewClient(serverBase)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rs, err := client.GetRoomJoinDownload(ctx, joinToken)
	if err != nil {
		return nil, nil, nil, err
	}

	tmpFile, err := os.CreateTemp("", "mod-of-us-join-*.aupack")
	if err != nil {
		return nil, nil, nil, err
	}
	defer os.Remove(tmpFile.Name())
	if _, err := tmpFile.Write(rs.Aupack); err != nil {
		_ = tmpFile.Close()
		return nil, nil, nil, err
	}
	stat, err := tmpFile.Stat()
	if err != nil {
		_ = tmpFile.Close()
		return nil, nil, nil, err
	}
	shared, iconPNG, err := a.HandleSharedProfileArchive(tmpFile, stat.Size())
	_ = tmpFile.Close()
	if err != nil {
		return nil, nil, nil, err
	}
	launcherVer := versioning.NormalizeLauncherVersion(rs.Room.LauncherVersion)
	if launcherVer == "" {
		launcherVer = versioning.NormalizeLauncherVersion(shared.LauncherVersion)
	}
	joinInfo := &LaunchJoinInfo{
		LobbyCode:       rs.Room.LobbyCode,
		ServerIP:        rs.Room.ServerIP,
		ServerPort:      rs.Room.ServerPort,
		MatchMakerIp:    rs.Room.MatchMakerIp,
		MatchMakerPort:  rs.Room.MatchMakerPort,
		GameVersion:     rs.Room.GameVersion,
		LauncherVersion: launcherVer,
		VoiceEnabled:    rs.VoiceEnabled,
	}
	return shared, iconPNG, joinInfo, nil
}

func (a *App) HandleImportReader(reader io.Reader, extension string) (*profile.SharedProfile, []byte, error) {
	if !strings.EqualFold(extension, ".aupack") {
		return nil, nil, fmt.Errorf("unsupported file extension: %s", extension)
	}

	tempFile, err := os.CreateTemp("", "mod-of-us-profile-*.aupack")
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create temp file: %w", err)
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath)
	if _, err := io.Copy(tempFile, reader); err != nil {
		_ = tempFile.Close()
		return nil, nil, fmt.Errorf("failed to save archive: %w", err)
	}

	stat, err := tempFile.Stat()
	if err != nil {
		_ = tempFile.Close()
		return nil, nil, fmt.Errorf("failed to stat temp file: %w", err)
	}

	shared, iconPNG, err := a.HandleSharedProfileArchive(tempFile, stat.Size())
	_ = tempFile.Close()
	return shared, iconPNG, err
}

func (a *App) ImportSharedProfile(shared *profile.SharedProfile, iconPNG []byte) (*profile.Profile, error) {
	prof := profile.Profile{
		ID:          shared.ID,
		Name:        shared.Name,
		Author:      shared.Author,
		Description: shared.Description,
		UpdatedAt:   time.Now(),
	}

	if p, ok := a.ProfileManager.Get(shared.ID); ok {
		prof.PlayDurationNS = p.PlayDurationNS
		prof.LastLaunchedAt = p.LastLaunchedAt
	}
	prof.SetFeatures(shared.Features)

	// Fetch mod version infos
	for modID, versionID := range shared.ModVersions {
		if modID == modmgr.ModIDLobbyUtils {
			continue
		}
		info, err := a.Rest.GetModVersion(modID, versionID)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch mod version info for %s:%s: %w", modID, versionID, err)
		}
		prof.AddModVersion(*info)
	}

	if err := a.ProfileManager.Add(prof); err != nil {
		return nil, err
	}
	if len(iconPNG) > 0 {
		if err := a.ProfileManager.SaveIconPNG(prof.ID, iconPNG); err != nil {
			return nil, err
		}
	}
	return &prof, nil
}

const (
	JoinGameVersionV3 = "v3"
)

type JoinGameLink struct {
	Version    string
	JoinToken  string
	ServerBase string
	ErrorType  string
}

func (a *App) ParseJoinGameURI(uri string) (*JoinGameLink, error) {
	slog.Info("parsing join game URI", "uri", uri)
	parsed, err := url.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("failed to parse join game URI: %w", err)
	}
	if !strings.EqualFold(parsed.Scheme, "mod-of-us") || !strings.EqualFold(parsed.Host, "join_game") {
		return nil, fmt.Errorf("invalid join game URI")
	}
	path := strings.TrimPrefix(parsed.Path, "/")
	version, joinToken, ok := strings.Cut(path, "/")
	if !ok || joinToken == "" || version != JoinGameVersionV3 {
		return nil, fmt.Errorf("unsupported join game URI version")
	}
	values := parsed.Query()
	serverBase := strings.TrimSpace(values.Get("server"))
	if serverBase == "" {
		return nil, fmt.Errorf("join game URI missing server")
	}
	if parsedServer, err := url.Parse(serverBase); err != nil || parsedServer.Scheme == "" || parsedServer.Host == "" {
		return nil, fmt.Errorf("invalid join game URI server")
	}
	return &JoinGameLink{
		Version:    version,
		JoinToken:  joinToken,
		ServerBase: serverBase,
		ErrorType:  strings.TrimSpace(values.Get("error_type")),
	}, nil
}
