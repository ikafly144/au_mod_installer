package discord

import (
	"log/slog"
	"sync"
	"time"

	discord "github.com/ikafly144/discord_social_sdk"
)

const ApplicationID uint64 = 1472154358291501171

func NewDiscordService(client *discord.Client) *DiscordService {
	ds := &DiscordService{
		client:                       client,
		relationShipChangedCallbacks: make(map[int]func([]discord.UserHandle)),
		activityInviteCallbacks:      make(map[int]func(*discord.ActivityInvite)),
		sentJoinRequests:             make(map[uint64]time.Time),
		lobbyChangedCallbacks:        make(map[int]func(uint64)),
		deviceChangeCallbacks:        make(map[int]func([]AudioDeviceInfo, []AudioDeviceInfo)),
		noAudioInputCallbacks:        make(map[int]func(bool)),
		voiceSettingsCallbacks:       make(map[int]func(ClientVoiceSettings)),
	}
	ds.voice = newVoiceManager(client)
	ds.resetReady()

	client.SetRelationshipGroupsUpdatedCallback(func(userId uint64) {
		ds.relationshipsMu.Lock()
		friends, err := ds.GetFriends()
		if err != nil {
			slog.Warn("Failed to get friends during relationship update", "error", err)
			ds.relationshipsMu.Unlock()
			return
		}
		for _, callback := range ds.relationShipChangedCallbacks {
			callback(friends)
		}
		ds.relationshipsMu.Unlock()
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
		if ds.activeLobbyID == lobbyID {
			ds.activeLobbyID = 0
			ds.activeLobbySecret = ""
		}
		ds.lobbyMu.Unlock()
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
	client.SetVoiceSettingsUpdatedCallback(func(settings *discord.VoiceSettings) {
		if settings == nil {
			return
		}
		snap := convertVoiceSettings(settings)
		ds.audioMu.RLock()
		cbs := make([]func(ClientVoiceSettings), 0, len(ds.voiceSettingsCallbacks))
		for _, cb := range ds.voiceSettingsCallbacks {
			cbs = append(cbs, cb)
		}
		ds.audioMu.RUnlock()
		for _, cb := range cbs {
			cb(snap)
		}
	})

	return ds
}

type DiscordService struct {
	client    *discord.Client
	ready     chan struct{}
	readyOnce sync.Once

	idleActivityProvider func() *discord.Activity
	idleActivityCallback func(*discord.ClientResult)
	idleActivityEnabled  bool

	idleActivity    *discord.Activity
	currentActivity *discord.Activity
	activityMu      sync.Mutex

	queueMu sync.Mutex
	queue   []string

	signInMu     sync.Mutex
	signingIn    bool
	loggedIn     bool
	clientReady  bool
	cachedUserID uint64

	relationShipChangedCallbacks map[int]func([]discord.UserHandle)
	nextRelationshipCallbackID   int
	relationshipsMu              sync.Mutex

	activityInviteCallbacks      map[int]func(*discord.ActivityInvite)
	nextActivityInviteCallbackID int
	activityInviteMu             sync.Mutex

	sentJoinRequestsMu sync.Mutex
	sentJoinRequests   map[uint64]time.Time

	lobbyMu               sync.RWMutex
	activeLobbyID         uint64
	activeLobbySecret     string
	lobbyChangedCallbacks map[int]func(uint64)
	nextLobbyCallbackID   int

	voice *VoiceManager

	audioMu                sync.RWMutex
	deviceChangeCallbacks  map[int]func([]AudioDeviceInfo, []AudioDeviceInfo)
	nextDeviceChangeCbID   int
	noAudioInputCallbacks  map[int]func(bool)
	nextNoAudioInputCbID   int
	voiceSettingsCallbacks map[int]func(ClientVoiceSettings)
	nextVoiceSettingsCbID  int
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
	if s.ready != nil {
		select {
		case <-s.ready:
		default:
			s.readyOnce.Do(func() {
				close(s.ready)
			})
		}
	}
	s.readyOnce = sync.Once{}
	s.ready = make(chan struct{})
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
