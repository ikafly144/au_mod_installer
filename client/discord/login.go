package discord

import (
	"encoding/json/v2"
	"log/slog"
	"time"

	"github.com/danieljoos/wincred"
	discord "github.com/ikafly144/discord_social_sdk"
)

const discordCredentialsKey = "au_mod_installer_discord"

func (s *DiscordService) Connect() {
	s.client.SetStatusChangedCallback(func(arg0 discord.ClientStatus, arg1 discord.ClientError, arg2 int32) {
		var readyCbs []func()
		if arg0 == discord.ClientStatusReady {
			s.signInMu.Lock()
			gen := s.authGen
			s.signInMu.Unlock()
			var uid uint64
			if user, ok := s.client.GetCurrentUserV2(); ok {
				uid = user.Id()
				user.Drop()
			}
			s.signInMu.Lock()
			if s.authGen != gen || !s.loggedIn {
				s.signInMu.Unlock()
				return
			}
			s.clientStatus = arg0
			s.clientError = arg1
			s.clientErrorCode = arg2
			s.clientReady = true
			if uid != 0 {
				s.cachedUserID = uid
			}
			if len(s.clientReadyCallbacks) > 0 {
				readyCbs = make([]func(), 0, len(s.clientReadyCallbacks))
				for _, cb := range s.clientReadyCallbacks {
					readyCbs = append(readyCbs, cb)
				}
			}
			s.signInMu.Unlock()
			slog.Info("Discord client is ready")
			s.markReady()
			s.resendCurrentActivity(gen)
			for _, cb := range readyCbs {
				go cb()
			}
		} else {
			s.signInMu.Lock()
			s.clientStatus = arg0
			s.clientError = arg1
			s.clientErrorCode = arg2
			s.clientReady = false
			if arg0 == discord.ClientStatusDisconnected {
				s.authGen++
				s.loggedIn = false
				s.cachedUserID = 0
			}
			s.signInMu.Unlock()
			if arg0 == discord.ClientStatusDisconnected {
				s.lobbyMu.Lock()
				clear(s.pendingCleanupLobbies)
				s.lobbyMu.Unlock()
				slog.Info("Discord client disconnected")
				s.markReady()
			}
		}
		slog.Info("Discord client status changed", "status", arg0, "error", arg1, "code", arg2)
	})
	s.Login(func(success bool) {
		if !success {
			slog.Warn("Discord login failed during Connect")
			s.markReady()
		}
	})
}

func (s *DiscordService) Disconnect() {
	s.client.Disconnect()
}

func (s *DiscordService) WaitReady() {
	s.signInMu.Lock()
	ch := s.ready
	s.signInMu.Unlock()
	<-ch
}

func (s *DiscordService) IsLoggedIn() bool {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	return s.loggedIn
}

func (s *DiscordService) IsSigningIn() bool {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	return s.signingIn
}

func (s *DiscordService) IsClientReady() bool {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	return s.clientReady
}

func (s *DiscordService) IsReady() bool {
	s.signInMu.Lock()
	ch := s.ready
	s.signInMu.Unlock()
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// IsConnecting reports whether Discord auto-connect or interactive sign-in is currently in progress.
func (s *DiscordService) IsConnecting() bool {
	if s == nil {
		return false
	}
	s.signInMu.Lock()
	signingIn := s.signingIn
	ch := s.ready
	s.signInMu.Unlock()
	if signingIn {
		return true
	}
	select {
	case <-ch:
		return false
	default:
		return true
	}
}

func (s *DiscordService) UserInfo() (*discord.UserHandle, bool) {
	if !s.IsLoggedIn() || !s.IsClientReady() {
		return nil, false
	}
	user, ok := s.client.GetCurrentUserV2()
	if !ok {
		return nil, false
	}
	return &user, true
}

func (s *DiscordService) StartSignIn(callback func(bool)) (started bool) {
	s.signInMu.Lock()
	if s.signingIn {
		s.signInMu.Unlock()
		return false
	}
	s.resetReadyLocked()
	s.authGen++
	s.signingIn = true
	s.signInMu.Unlock()

	codeVerifier := s.client.CreateAuthorizationCodeVerifier()
	authArgs := discord.NewAuthorizationArgs()
	authArgs.SetClientId(s.client.GetApplicationId())
	authArgs.SetScopes(discord.ClientGetDefaultCommunicationScopes())
	authArgs.SetCodeChallenge(new(codeVerifier.Challenge()))

	s.client.Authorize(authArgs, func(arg0 *discord.ClientResult, arg1, arg2 string) {
		if !arg0.Successful() {
			slog.Warn("Failed to authorize Discord client", "error", arg0.ErrorCode())
			s.signInMu.Lock()
			s.signingIn = false
			s.markReadyLocked()
			s.signInMu.Unlock()
			if callback != nil {
				callback(false)
			}
			return
		}
		s.client.GetToken(s.client.GetApplicationId(), arg1, codeVerifier.Verifier(), arg2,
			func(result *discord.ClientResult, accessToken, refreshToken string, tokenType discord.AuthorizationTokenType, expiresIn int32, scopes string) {
				if !result.Successful() {
					slog.Warn("Failed to get Discord token", "error", result.ErrorCode())
					s.signInMu.Lock()
					s.signingIn = false
					s.markReadyLocked()
					s.signInMu.Unlock()
					if callback != nil {
						callback(false)
					}
					return
				}
				creds := &discordCredentials{
					ClientID:     s.client.GetApplicationId(),
					AccessToken:  accessToken,
					RefreshToken: refreshToken,
					TokenType:    tokenType,
					ExpiresAt:    time.Now().Add(time.Duration(expiresIn) * time.Second).Unix(),
				}
				if err := s.saveCredentials(creds); err != nil {
					slog.Error("Failed to save Discord credentials", "error", err)
				}
				s.Login(func(success bool) {
					s.signInMu.Lock()
					s.signingIn = false
					if !success {
						s.markReadyLocked()
					}
					// loggedIn state is updated within s.Login callbacks
					s.signInMu.Unlock()
					if callback != nil {
						callback(success)
					}
				})
			})
	})
	return true
}

func (s *DiscordService) AbortSignIn() {
	s.client.AbortAuthorize()
	s.signInMu.Lock()
	s.signingIn = false
	s.markReadyLocked()
	s.signInMu.Unlock()
}

func (s *DiscordService) Login(callbacks ...func(bool)) {
	creds, ok := s.loadCredentials()
	if !ok {
		for _, callback := range callbacks {
			callback(false)
		}
		return
	}

	s.client.UpdateToken(creds.TokenType, creds.AccessToken, func(result *discord.ClientResult) {
		if !result.Successful() {
			slog.Warn("Failed to update Discord token", "error", result.ErrorCode())
			s.signInMu.Lock()
			s.authGen++
			s.loggedIn = false
			s.cachedUserID = 0
			s.signInMu.Unlock()
			s.client.Connect()
			for _, callback := range callbacks {
				callback(false)
			}
			return
		}
		s.signInMu.Lock()
		s.authGen++
		gen := s.authGen
		s.loggedIn = true
		s.cachedUserID = 0
		s.signInMu.Unlock()

		currentCreds := *creds
		s.client.SetTokenExpirationCallback(func() {
			s.signInMu.Lock()
			if s.authGen != gen || !s.loggedIn {
				s.signInMu.Unlock()
				return
			}
			clientID := currentCreds.ClientID
			refreshTok := currentCreds.RefreshToken
			s.signInMu.Unlock()

			s.client.RefreshToken(clientID, refreshTok, func(result *discord.ClientResult, accessToken, refreshToken string, tokenType discord.AuthorizationTokenType, expiresIn int32, scopes string) {
				s.signInMu.Lock()
				if s.authGen != gen {
					s.signInMu.Unlock()
					return
				}
				if !result.Successful() {
					slog.Warn("Failed to refresh Discord token", "error", result.ErrorCode())
					s.loggedIn = false
					s.signInMu.Unlock()
					return
				}
				currentCreds.AccessToken = accessToken
				currentCreds.RefreshToken = refreshToken
				currentCreds.TokenType = tokenType
				currentCreds.ExpiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second).Unix()
				updated := currentCreds
				s.loggedIn = true
				s.signInMu.Unlock()

				if err := s.saveCredentials(&updated); err != nil {
					slog.Error("Failed to save updated Discord credentials", "error", err)
				}
			})
		})
		slog.Info("Successfully logged in to Discord")
		s.client.Connect()
		for _, callback := range callbacks {
			callback(true)
		}
	})
}

func (s *DiscordService) Logout() {
	creds, hasCreds := s.loadCredentials()

	s.signInMu.Lock()
	s.authGen++
	logoutGen := s.authGen
	s.loggedIn = false
	s.clientReady = false
	s.cachedUserID = 0
	var logoutCbs []func()
	if len(s.logoutCallbacks) > 0 {
		logoutCbs = make([]func(), 0, len(s.logoutCallbacks))
		for _, cb := range s.logoutCallbacks {
			logoutCbs = append(logoutCbs, cb)
		}
	}
	s.signInMu.Unlock()

	if s.voice != nil {
		s.voice.EndAllCalls()
	}
	s.lobbyMu.Lock()
	s.lobbyGen++
	clear(s.pendingCleanupLobbies)
	clear(s.joiningSecrets)
	activeLobbyID := s.activeLobbyID
	s.lobbyMu.Unlock()
	if activeLobbyID != 0 {
		s.LeaveProximityLobby(activeLobbyID, nil)
	}

	s.activitySendMu.Lock()
	s.activityMu.Lock()
	s.currentActivity = nil
	s.idleActivity = nil
	s.activityGen++
	s.activityMu.Unlock()
	if s.client != nil {
		s.client.ClearRichPresence()
	}
	s.activitySendMu.Unlock()

	if err := s.clearCredentials(); err != nil {
		slog.Error("Failed to clear Discord credentials from storage", "error", err)
	}

	if hasCreds && s.client != nil {
		s.client.RevokeToken(creds.ClientID, creds.AccessToken, func(result *discord.ClientResult) {
			if result == nil || !result.Successful() {
				var code int32
				if result != nil {
					code = result.ErrorCode()
				}
				slog.Warn("Failed to revoke Discord token", "error", code)
			} else {
				slog.Info("Successfully revoked Discord token")
			}
			s.signInMu.Lock()
			stillLoggedOut := s.authGen == logoutGen && !s.loggedIn
			s.signInMu.Unlock()
			if stillLoggedOut {
				s.client.Disconnect()
			}
		})
	} else if s.client != nil {
		s.client.Disconnect()
	}

	s.clearRelationshipsUI()
	s.notifyBlockListChanged()
	for _, cb := range logoutCbs {
		go cb()
	}
}

type discordCredentials struct {
	ClientID     uint64                         `json:"client_id"`
	AccessToken  string                         `json:"access_token"`
	RefreshToken string                         `json:"refresh_token"`
	TokenType    discord.AuthorizationTokenType `json:"token_type"`
	ExpiresAt    int64                          `json:"expires_at"`
}

func (s *DiscordService) loadCredentials() (*discordCredentials, bool) {
	creds, err := wincred.GetGenericCredential(discordCredentialsKey)
	if err != nil {
		return nil, false
	}
	var discordCreds discordCredentials
	if err := json.Unmarshal(creds.CredentialBlob, &discordCreds); err != nil {
		return nil, false
	}
	return &discordCreds, true
}

func (s *DiscordService) saveCredentials(creds *discordCredentials) error {
	blob, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	cred, err := wincred.GetGenericCredential(discordCredentialsKey)
	if err != nil {
		cred = wincred.NewGenericCredential(discordCredentialsKey)
	}
	cred.CredentialBlob = blob
	cred.Persist = wincred.PersistLocalMachine
	return cred.Write()
}

func (s *DiscordService) clearCredentials() error {
	cred, err := wincred.GetGenericCredential(discordCredentialsKey)
	if err != nil {
		slog.Warn("No existing Discord credentials to clear", "error", err)
		return nil // Credential doesn't exist, consider it cleared
	}
	return cred.Delete()
}
