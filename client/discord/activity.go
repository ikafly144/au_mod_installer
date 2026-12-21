package discord

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fyne.io/fyne/v2/lang"
	discord "github.com/ikafly144/discord_social_sdk"
)

func (s *DiscordService) SetIdleActivityEnabled(enabled bool) {
	s.activitySendMu.Lock()
	defer s.activitySendMu.Unlock()

	s.activityMu.Lock()
	if s.idleActivityEnabled == enabled {
		s.activityMu.Unlock()
		return
	}
	s.idleActivityEnabled = enabled
	if !enabled {
		if s.currentActivity != nil && s.currentActivity == s.idleActivity {
			s.currentActivity = nil
			s.idleActivity = nil
			s.activityGen++
			s.activityMu.Unlock()
			s.client.ClearRichPresence()
			return
		}
		s.activityMu.Unlock()
		return
	}
	s.activityMu.Unlock()
	s.updateIdleActivityLocked()
}

func (s *DiscordService) IsIdleActivityEnabled() bool {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	return s.idleActivityEnabled
}

func (s *DiscordService) SetIdleActivity(provider func() *discord.Activity, callback func(*discord.ClientResult)) {
	s.activitySendMu.Lock()
	defer s.activitySendMu.Unlock()

	s.activityMu.Lock()
	s.idleActivityProvider = provider
	s.idleActivityCallback = callback
	s.activityMu.Unlock()
	s.updateIdleActivityLocked()
}

func (s *DiscordService) updateIdleActivityLocked() {
	s.activityMu.Lock()
	if s.idleActivityProvider != nil && s.currentActivity == nil && s.idleActivityEnabled {
		activity := s.idleActivityProvider()
		s.idleActivity = activity
		callback := s.idleActivityCallback
		if activity != nil {
			s.currentActivity = activity
			s.activityGen++
			s.activityMu.Unlock()
			if callback == nil {
				callback = func(result *discord.ClientResult) {
					if !result.Successful() {
						slog.Warn("No callback set for idle activity update error", "error", result.ErrorCode())
					}
				}
			}
			s.client.UpdateRichPresence(activity, func(arg0 *discord.ClientResult) {
				if callback != nil {
					callback(arg0)
				}
			})
			return
		}
		s.activityMu.Unlock()
		return
	}
	if s.currentActivity == nil {
		s.idleActivity = nil
		s.activityGen++
		s.activityMu.Unlock()
		s.client.ClearRichPresence()
		return
	}
	s.activityMu.Unlock()
}

func (s *DiscordService) SetActivity(activity *discord.Activity, callback func(*discord.ClientResult)) {
	if activity == nil {
		slog.Warn("SetActivity called with nil activity")
		return
	}
	s.activitySendMu.Lock()
	defer s.activitySendMu.Unlock()

	s.activityMu.Lock()
	s.currentActivity = activity
	s.activityGen++
	if s.idleActivity != nil && activity != s.idleActivity {
		s.idleActivity = nil
	}
	s.activityMu.Unlock()

	s.client.UpdateRichPresence(activity, func(arg0 *discord.ClientResult) {
		if callback != nil {
			callback(arg0)
		}
	})
}

func (s *DiscordService) resendCurrentActivity(authGen uint64) {
	s.activitySendMu.Lock()
	defer s.activitySendMu.Unlock()

	s.signInMu.Lock()
	validAuth := s.authGen == authGen && s.loggedIn && s.clientReady
	s.signInMu.Unlock()
	if !validAuth || s.client == nil {
		return
	}

	s.activityMu.Lock()
	act := s.currentActivity
	gen := s.activityGen
	s.activityMu.Unlock()
	if act == nil {
		return
	}

	s.client.UpdateRichPresence(act, func(res *discord.ClientResult) {
		if res != nil && !res.Successful() {
			slog.Warn("Failed to re-send Rich Presence on reconnect", "error", res.ErrorCode(), "activityGen", gen)
		}
	})
}

func (s *DiscordService) ClearActivity() {
	s.activitySendMu.Lock()
	defer s.activitySendMu.Unlock()

	s.activityMu.Lock()
	s.currentActivity = nil
	s.activityGen++
	s.activityMu.Unlock()
	s.updateIdleActivityLocked()
}

func (s *DiscordService) CurrentActivity() (*discord.Activity, bool) {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	return s.currentActivity, s.currentActivity != nil
}

func (s *DiscordService) SendInvite(userId uint64, inviteUrl string) {
	s.SendInviteWithCallback(userId, inviteUrl, nil)
}

func (s *DiscordService) SendInviteWithCallback(userId uint64, inviteUrl string, cb func(error)) {
	s.activityMu.Lock()
	activity := s.currentActivity
	s.activityMu.Unlock()

	if activity == nil {
		slog.Warn("Cannot send invite, no current activity")
		if cb != nil {
			cb(fmt.Errorf("no current activity"))
		}
		return
	}

	name := ""
	if user, ok := s.UserInfo(); ok {
		if dName := strings.TrimSpace(user.DisplayName()); dName != "" {
			name = dName
		} else if uName := strings.TrimSpace(user.Username()); uName != "" {
			name = uName
		}
	}
	if name == "" {
		name = "Unknown"
	}

	s.client.SendActivityInvite(userId, lang.LocalizeKey("discord.invite_message", "Join {{.Name}} in Mod of Us!\n\n{{.Link}}",
		map[string]any{
			"Name": name,
			"Link": inviteUrl,
		}), func(result *discord.ClientResult) {
		if result == nil || !result.Successful() {
			err := clientResultError("send invite", result)
			slog.Warn("Failed to send Discord invite", "error", err)
			if cb != nil {
				cb(err)
			}
		} else {
			slog.Info("Successfully sent Discord invite")
			if cb != nil {
				cb(nil)
			}
		}
	})
}

const joinRequestTTL = 10 * time.Minute

func (s *DiscordService) RecordSentJoinRequest(userId uint64) {
	s.RecordSentJoinRequestWithVoice(userId, false)
}

func (s *DiscordService) RecordSentJoinRequestWithVoice(userId uint64, joinVC bool) {
	s.sentJoinRequestsMu.Lock()
	defer s.sentJoinRequestsMu.Unlock()
	if s.sentJoinRequests == nil {
		s.sentJoinRequests = make(map[uint64]sentJoinRequestRecord)
	}
	s.sentJoinRequests[userId] = sentJoinRequestRecord{
		sentAt: time.Now(),
		joinVC: joinVC,
	}
}

func (s *DiscordService) RemoveSentJoinRequest(userId uint64) {
	s.sentJoinRequestsMu.Lock()
	defer s.sentJoinRequestsMu.Unlock()
	delete(s.sentJoinRequests, userId)
}

func (s *DiscordService) ConsumeSentJoinRequest(userId uint64) bool {
	ok, _ := s.ConsumeSentJoinRequestWithVoice(userId)
	return ok
}

func (s *DiscordService) ConsumeSentJoinRequestWithVoice(userId uint64) (bool, bool) {
	s.sentJoinRequestsMu.Lock()
	defer s.sentJoinRequestsMu.Unlock()
	if s.sentJoinRequests == nil {
		return false, false
	}
	rec, ok := s.sentJoinRequests[userId]
	if !ok {
		return false, false
	}
	delete(s.sentJoinRequests, userId)
	if time.Since(rec.sentAt) > joinRequestTTL {
		return false, false
	}
	return true, rec.joinVC
}

func (s *DiscordService) SendActivityJoinRequest(userId uint64, callback func(error)) {
	s.SendActivityJoinRequestWithVoice(userId, false, callback)
}

func (s *DiscordService) SendActivityJoinRequestWithVoice(userId uint64, joinVC bool, callback func(error)) {
	s.RecordSentJoinRequestWithVoice(userId, joinVC)
	s.client.SendActivityJoinRequest(userId, func(result *discord.ClientResult) {
		if !result.Successful() {
			s.RemoveSentJoinRequest(userId)
			slog.Warn("Failed to send Discord activity join request", "error", result.ErrorCode(), "userId", userId)
			if callback != nil {
				callback(fmt.Errorf("failed with error code: %d", result.ErrorCode()))
			}
		} else {
			slog.Info("Successfully sent Discord activity join request", "userId", userId)
			if callback != nil {
				callback(nil)
			}
		}
	})
}

func (s *DiscordService) SendActivityJoinRequestReply(invite *discord.ActivityInvite, callback func(error)) {
	s.client.SendActivityJoinRequestReply(invite, func(result *discord.ClientResult) {
		if !result.Successful() {
			slog.Warn("Failed to send Discord activity join request reply", "error", result.ErrorCode())
			if callback != nil {
				callback(fmt.Errorf("failed with error code: %d", result.ErrorCode()))
			}
		} else {
			slog.Info("Successfully replied to Discord activity join request")
			if callback != nil {
				callback(nil)
			}
		}
	})
}
