package discord

import (
	"fmt"
	"log/slog"
	"strings"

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

	s.client.SendActivityInvite(userId, s.localizeKey("discord.invite_message", "Join {{.Name}} in Mod of Us!\n\n{{.Link}}",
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

func (s *DiscordService) SendActivityJoinRequest(userId uint64, callback func(error)) {
	if !s.IsLoggedIn() || s.client == nil {
		if callback != nil {
			callback(ErrNotLoggedIn)
		}
		return
	}
	s.client.SendActivityJoinRequest(userId, func(result *discord.ClientResult) {
		if result == nil || !result.Successful() {
			err := clientResultError("send activity join request", result)
			slog.Warn("Failed to send Discord activity join request", "error", err, "userId", userId)
			if callback != nil {
				callback(err)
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
	if s == nil || s.client == nil || invite == nil {
		if callback != nil {
			callback(ErrNotLoggedIn)
		}
		return
	}
	s.client.SendActivityJoinRequestReply(invite, func(result *discord.ClientResult) {
		if result == nil || !result.Successful() {
			err := clientResultError("send activity join request reply", result)
			slog.Warn("Failed to send Discord activity join request reply", "error", err)
			if callback != nil {
				callback(err)
			}
		} else {
			slog.Info("Successfully replied to Discord activity join request")
			if callback != nil {
				callback(nil)
			}
		}
	})
}

// SetActivityJoinCallback registers a handler invoked when Discord delivers a game join secret.
func (s *DiscordService) SetActivityJoinCallback(callback func(secret string)) {
	if s == nil || s.client == nil {
		return
	}
	s.client.SetActivityJoinCallback(callback)
}

// AcceptActivityInvite accepts an incoming Discord activity invite and returns the resolved join secret.
func (s *DiscordService) AcceptActivityInvite(invite *discord.ActivityInvite, callback func(secret string, err error)) {
	if s == nil || s.client == nil || invite == nil {
		if callback != nil {
			callback("", ErrNotLoggedIn)
		}
		return
	}
	s.client.AcceptActivityInvite(invite, func(result *discord.ClientResult, secret string) {
		if result == nil || !result.Successful() {
			err := clientResultError("accept activity invite", result)
			if callback != nil {
				callback("", err)
			}
			return
		}
		if callback != nil {
			callback(secret, nil)
		}
	})
}
