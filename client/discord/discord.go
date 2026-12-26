package discord

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"text/template"
	"time"

	discord "github.com/ikafly144/discord_social_sdk"
)

const maxVoiceLogEntries = 60

const ApplicationID uint64 = 1472154358291501171

// Localizer abstracts localized message formatting without coupling DiscordService to Fyne.
type Localizer interface {
	LocalizeKey(key, fallback string, data ...any) string
}

// Option configures optional dependencies for DiscordService.
type Option func(*DiscordService)

// WithLocalizer injects a UI-agnostic localizer into DiscordService.
func WithLocalizer(l Localizer) Option {
	return func(s *DiscordService) {
		s.localizer = l
	}
}

// WithTokenBroker injects a server-side Discord token broker into DiscordService.
func WithTokenBroker(b TokenBroker) Option {
	return func(s *DiscordService) {
		s.broker = b
	}
}

// SetTokenBroker configures the server-side Discord token broker after construction.
func (s *DiscordService) SetTokenBroker(b TokenBroker) {
	if s == nil {
		return
	}
	s.signInMu.Lock()
	s.broker = b
	s.signInMu.Unlock()
}

func (s *DiscordService) tokenBroker() TokenBroker {
	if s == nil {
		return nil
	}
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	return s.broker
}

func (s *DiscordService) localizeKey(key, fallback string, data ...any) string {
	if s != nil && s.localizer != nil {
		return s.localizer.LocalizeKey(key, fallback, data...)
	}
	if len(data) == 0 || data[0] == nil {
		return fallback
	}
	tmpl, err := template.New("localize").Option("missingkey=error").Parse(fallback)
	if err != nil {
		return fallback
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, data[0]); err != nil {
		return fallback
	}
	return b.String()
}

func NewDiscordService(client *discord.Client, opts ...Option) *DiscordService {
	ds := &DiscordService{
		client:                        client,
		relationShipChangedCallbacks:  make(map[int]func([]discord.UserHandle)),
		relationshipsUpdatedCallbacks: make(map[int]func()),
		activityInviteCallbacks:       make(map[int]func(*discord.ActivityInvite)),
		pendingCleanupLobbies:         make(map[uint64]pendingOrphanLobbyCleanup),
		joiningSecrets:                make(map[joiningSecretKey]int),
		lobbyChangedCallbacks:         make(map[int]func(uint64)),
		lobbyDeletedCallbacks:         make(map[int]func(uint64)),
		deviceChangeCallbacks:         make(map[int]func([]AudioDeviceInfo, []AudioDeviceInfo)),
		noAudioInputCallbacks:         make(map[int]func(bool)),
		clientReadyCallbacks:          make(map[int]func()),
		logoutCallbacks:               make(map[int]func()),
		blockListChangedCallbacks:     make(map[int]func()),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(ds)
		}
	}
	ds.voice = newVoiceManager(client)
	ds.resetReady()

	notifyRelChanged := func() {
		ds.notifyRelationshipsChanged()
		ds.notifyBlockListChanged()
	}
	client.SetRelationshipGroupsUpdatedCallback(func(_ uint64) {
		notifyRelChanged()
	})
	client.SetRelationshipCreatedCallback(func(_ uint64, _ bool) {
		notifyRelChanged()
	})
	client.SetRelationshipDeletedCallback(func(_ uint64, _ bool) {
		notifyRelChanged()
	})
	client.SetActivityInviteCreatedCallback(func(invite *discord.ActivityInvite) {
		ds.activityInviteMu.Lock()
		callbacks := make([]func(*discord.ActivityInvite), 0, len(ds.activityInviteCallbacks))
		for _, cb := range ds.activityInviteCallbacks {
			callbacks = append(callbacks, cb)
		}
		ds.activityInviteMu.Unlock()
		for _, cb := range callbacks {
			cb(invite)
		}
	})

	// Lobby change callbacks (registered once to conserve purego callback slots)
	notifyLobby := func(lobbyID uint64) {
		ds.lobbyMu.RLock()
		cbs := make([]func(uint64), 0, len(ds.lobbyChangedCallbacks))
		for _, cb := range ds.lobbyChangedCallbacks {
			cbs = append(cbs, cb)
		}
		ds.lobbyMu.RUnlock()
		for _, cb := range cbs {
			cb(lobbyID)
		}
	}
	client.SetLobbyUpdatedCallback(func(lobbyID uint64) {
		notifyLobby(lobbyID)
	})
	client.SetLobbyMemberAddedCallback(func(lobbyID uint64, _ uint64) {
		notifyLobby(lobbyID)
	})
	client.SetLobbyMemberRemovedCallback(func(lobbyID uint64, _ uint64) {
		notifyLobby(lobbyID)
	})
	client.SetLobbyMemberUpdatedCallback(func(lobbyID uint64, _ uint64) {
		notifyLobby(lobbyID)
	})
	client.SetLobbyDeletedCallback(func(lobbyID uint64) {
		ds.lobbyMu.Lock()
		ds.lobbyGen++
		delete(ds.pendingCleanupLobbies, lobbyID)
		if ds.activeLobbyID == lobbyID {
			ds.activeLobbyID = 0
			ds.activeLobbySecret = ""
		}
		delCbs := make([]func(uint64), 0, len(ds.lobbyDeletedCallbacks))
		for _, cb := range ds.lobbyDeletedCallbacks {
			delCbs = append(delCbs, cb)
		}
		ds.lobbyMu.Unlock()
		for _, cb := range delCbs {
			cb(lobbyID)
		}
		notifyLobby(lobbyID)
	})

	// Audio device & voice settings callbacks (registered once)
	client.SetDeviceChangeCallback(func(inputDevices []discord.AudioDevice, outputDevices []discord.AudioDevice) {
		inputs := convertAndDropAudioDevices(inputDevices)
		outputs := convertAndDropAudioDevices(outputDevices)

		ds.audioMu.RLock()
		cbs := make([]func([]AudioDeviceInfo, []AudioDeviceInfo), 0, len(ds.deviceChangeCallbacks))
		for _, cb := range ds.deviceChangeCallbacks {
			cbs = append(cbs, cb)
		}
		ds.audioMu.RUnlock()
		for _, cb := range cbs {
			cb(inputs, outputs)
		}
	})
	client.SetNoAudioInputCallback(func(inputDetected bool) {
		ds.audioMu.RLock()
		cbs := make([]func(bool), 0, len(ds.noAudioInputCallbacks))
		for _, cb := range ds.noAudioInputCallbacks {
			cbs = append(cbs, cb)
		}
		ds.audioMu.RUnlock()
		for _, cb := range cbs {
			cb(inputDetected)
		}
	})

	return ds
}

type DiscordService struct {
	client    *discord.Client
	localizer Localizer
	ready     chan struct{}
	readyOnce sync.Once

	idleActivityProvider func() *discord.Activity
	idleActivityCallback func(*discord.ClientResult)
	idleActivityEnabled  bool

	idleActivity    *discord.Activity
	currentActivity *discord.Activity
	activityGen     uint64
	activitySendMu  sync.Mutex
	activityMu      sync.Mutex

	queueMu sync.Mutex
	queue   []string

	signInMu             sync.Mutex
	broker               TokenBroker
	authGen              uint64
	signingIn            bool
	loggedIn             bool
	provisional          bool
	clientReady          bool
	cachedUserID         uint64
	clientStatus         discord.ClientStatus
	clientError          discord.ClientError
	clientErrorCode      int32
	clientReadyCallbacks map[int]func()
	nextClientReadyCbID  int
	logoutCallbacks      map[int]func()
	nextLogoutCbID       int

	relationShipChangedCallbacks  map[int]func([]discord.UserHandle)
	nextRelationshipCallbackID    int
	relationshipsUpdatedCallbacks map[int]func()
	nextRelationshipsUpdatedCbID  int
	relationshipsMu               sync.Mutex

	blockListMu               sync.RWMutex
	blockListChangedCallbacks map[int]func()
	nextBlockListCbID         int

	activityInviteCallbacks      map[int]func(*discord.ActivityInvite)
	nextActivityInviteCallbackID int
	activityInviteMu             sync.Mutex

	// Lock order: lobbyOpMu -> lobbyMu. Async SDK callbacks must never acquire lobbyOpMu.
	lobbyOpMu                  sync.Mutex
	lobbyMu                    sync.RWMutex
	lobbyGen                   uint64
	activeLobbyID              uint64
	activeLobbySecret          string
	leavingLobbyDone           chan struct{}
	pendingCleanupLobbies      map[uint64]pendingOrphanLobbyCleanup
	joiningSecrets             map[joiningSecretKey]int
	createOrJoinLobbyFn        func(secret string, lobbyMeta, memberMeta map[string]string, cb func(lobbyID uint64, err error))
	leaveLobbyFn               func(lobbyID uint64, cb func(err error))
	orphanLeaveRetryDelay      time.Duration
	lobbyChangedCallbacks      map[int]func(uint64)
	nextLobbyCallbackID        int
	lobbyDeletedCallbacks      map[int]func(uint64)
	nextLobbyDeletedCallbackID int

	voice *VoiceManager

	audioMu               sync.RWMutex
	deviceChangeCallbacks map[int]func([]AudioDeviceInfo, []AudioDeviceInfo)
	nextDeviceChangeCbID  int
	noAudioInputCallbacks map[int]func(bool)
	nextNoAudioInputCbID  int

	voiceLogsMu sync.Mutex
	voiceLogs   []string
}

type joiningSecretKey struct {
	authGen uint64
	secret  string
}

type pendingOrphanLobbyCleanup struct {
	gen         uint64
	secret      string
	retriesLeft int
}

func (s *DiscordService) AppendVoiceLog(level, msg string) {
	entry := fmt.Sprintf("[%s] %s: %s", time.Now().Format("15:04:05.000"), level, msg)
	s.voiceLogsMu.Lock()
	if len(s.voiceLogs) >= maxVoiceLogEntries {
		copy(s.voiceLogs, s.voiceLogs[1:])
		s.voiceLogs[len(s.voiceLogs)-1] = entry
	} else {
		s.voiceLogs = append(s.voiceLogs, entry)
	}
	s.voiceLogsMu.Unlock()
}

func (s *DiscordService) RecentVoiceLogs() []string {
	s.voiceLogsMu.Lock()
	defer s.voiceLogsMu.Unlock()
	if len(s.voiceLogs) == 0 {
		return nil
	}
	out := make([]string, len(s.voiceLogs))
	copy(out, s.voiceLogs)
	return out
}

func (s *DiscordService) ClientStatusInfo() (status discord.ClientStatus, statusName string, err discord.ClientError, code int32) {
	s.signInMu.Lock()
	status = s.clientStatus
	err = s.clientError
	code = s.clientErrorCode
	s.signInMu.Unlock()
	if s.client != nil {
		statusName = discord.ClientStatusToString(status)
	}
	return status, statusName, err, code
}

func (s *DiscordService) AddClientReadyCallback(cb func()) int {
	if cb == nil {
		return 0
	}
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	s.nextClientReadyCbID++
	id := s.nextClientReadyCbID
	s.clientReadyCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveClientReadyCallback(id int) {
	if id == 0 {
		return
	}
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	delete(s.clientReadyCallbacks, id)
}

func (s *DiscordService) AddLogoutCallback(cb func()) int {
	if cb == nil {
		return 0
	}
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	s.nextLogoutCbID++
	id := s.nextLogoutCbID
	s.logoutCallbacks[id] = cb
	return id
}

func (s *DiscordService) RemoveLogoutCallback(id int) {
	if id == 0 {
		return
	}
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	delete(s.logoutCallbacks, id)
}

func (s *DiscordService) OpenConnectedGamesSettings(cb func(error)) {
	if s.client == nil || !s.IsLoggedIn() {
		if cb != nil {
			cb(ErrNotLoggedIn)
		}
		return
	}
	s.client.OpenConnectedGamesSettingsInDiscord(func(res *discord.ClientResult) {
		if res == nil || !res.Successful() {
			err := clientResultError("open connected games settings", res)
			slog.Warn("Failed to open Discord Social Experience settings", "error", err)
			if cb != nil {
				cb(err)
			}
			return
		}
		if cb != nil {
			cb(nil)
		}
	})
}

func (s *DiscordService) Voice() *VoiceManager {
	return s.voice
}

func (s *DiscordService) AddActivityInviteCallback(callback func(*discord.ActivityInvite)) int {
	s.activityInviteMu.Lock()
	defer s.activityInviteMu.Unlock()
	id := s.nextActivityInviteCallbackID
	s.activityInviteCallbacks[id] = callback
	s.nextActivityInviteCallbackID++
	return id
}

func (s *DiscordService) RemoveActivityInviteCallback(id int) {
	s.activityInviteMu.Lock()
	defer s.activityInviteMu.Unlock()
	delete(s.activityInviteCallbacks, id)
}

func (s *DiscordService) resetReady() {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	s.resetReadyLocked()
}

func (s *DiscordService) resetReadyLocked() {
	s.markReadyLocked()
	s.readyOnce = sync.Once{}
	s.ready = make(chan struct{})
}

func (s *DiscordService) markReady() {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	s.markReadyLocked()
}

func (s *DiscordService) markReadyLocked() {
	if s.ready != nil {
		select {
		case <-s.ready:
		default:
			s.readyOnce.Do(func() {
				close(s.ready)
			})
		}
	}
}

func (s *DiscordService) Client() *discord.Client {
	return s.client
}

func (s *DiscordService) PushQueue(uri string) {
	s.queueMu.Lock()
	s.queue = append(s.queue, uri)
	s.queueMu.Unlock()
}

func (s *DiscordService) PopQueue() (string, bool) {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if len(s.queue) == 0 {
		return "", false
	}
	uri := s.queue[0]
	s.queue = s.queue[1:]
	return uri, true
}
