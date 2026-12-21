package discord

import (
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
	}
	ds.resetReady()
	notifyRelChanged := func() {
		ds.notifyRelationshipsChanged()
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
	activityGen     uint64
	activityMu      sync.Mutex
	activitySendMu  sync.Mutex

	queueMu sync.Mutex
	queue   []string

	signInMu     sync.Mutex
	signingIn    bool
	loggedIn     bool
	clientReady  bool
	authGen      uint64
	cachedUserID uint64

	relationShipChangedCallbacks map[int]func([]discord.UserHandle)
	nextRelationshipCallbackID   int
	relationshipsMu              sync.Mutex

	activityInviteCallbacks      map[int]func(*discord.ActivityInvite)
	nextActivityInviteCallbackID int
	activityInviteMu             sync.Mutex

	sentJoinRequestsMu sync.Mutex
	sentJoinRequests   map[uint64]time.Time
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
