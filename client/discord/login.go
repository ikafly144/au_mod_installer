package discord

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danieljoos/wincred"
	discord "github.com/ikafly144/discord_social_sdk"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	discordCredentialsKey       = "au_mod_installer_discord"
	discordProvisionalTimeout   = 15 * time.Second
	discordTokenExchangeTimeout = 20 * time.Second
	discordTokenRefreshTimeout  = 15 * time.Second
	discordTokenRevokeTimeout   = 5 * time.Second
	discordRefreshLeadSeconds   = int64(60)
)

func isPermanentTokenError(err error) bool {
	var sc interface{ HTTPStatus() int }
	if errors.As(err, &sc) {
		code := sc.HTTPStatus()
		return code == http.StatusBadRequest || code == http.StatusUnauthorized || code == http.StatusForbidden
	}
	return false
}

func (s *DiscordService) Connect() {
	s.client.SetStatusChangedCallback(func(arg0 discord.ClientStatus, arg1 discord.ClientError, arg2 int32) {
		var (
			readyCbs []func()
			isProv   bool
			gen      uint64
		)
		if arg0 == discord.ClientStatusReady {
			s.signInMu.Lock()
			gen = s.authGen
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
			isProv = s.provisional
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
			slog.Info("Discord client is ready", "provisional", isProv)
			s.markReady()
			if !isProv {
				s.resendCurrentActivity(gen)
			}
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
				s.provisional = false
				s.cachedUserID = 0
			}
			s.signInMu.Unlock()
			if arg0 == discord.ClientStatusDisconnected {
				slog.Info("Discord client disconnected")
				s.markReady()
			}
		}
		slog.Info("Discord client status changed", "status", arg0, "error", arg1, "code", arg2)
	})
	s.Login(func(success bool) {
		if !success {
			slog.Info("No active full Discord session during Connect; attempting provisional connection")
			s.connectProvisional()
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

// IsLoggedIn reports whether a full (non-provisional) Discord account is logged in.
func (s *DiscordService) IsLoggedIn() bool {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	return s.loggedIn && !s.provisional
}

// IsProvisional reports whether the client is connected with a server-issued provisional Discord account.
func (s *DiscordService) IsProvisional() bool {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	return s.loggedIn && s.provisional
}

// IsSessionActive reports whether either a full or provisional Discord session is active.
func (s *DiscordService) IsSessionActive() bool {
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
	broker := s.tokenBroker()
	if broker == nil {
		slog.Warn("Cannot start Discord sign-in: token broker is not configured")
		return false
	}

	s.signInMu.Lock()
	if s.signingIn {
		s.signInMu.Unlock()
		return false
	}
	wasProvisional := s.loggedIn && s.provisional
	if !s.loggedIn {
		s.resetReadyLocked()
	}
	s.signInGen++
	signInGen := s.signInGen
	s.signingIn = true
	s.signInMu.Unlock()

	codeVerifier := s.client.CreateAuthorizationCodeVerifier()
	authArgs := discord.NewAuthorizationArgs()
	authArgs.SetClientId(s.client.GetApplicationId())
	authArgs.SetScopes(discord.ClientGetDefaultCommunicationScopes())
	authArgs.SetCodeChallenge(new(codeVerifier.Challenge()))

	failSignIn := func(notifyMergeFailed bool) {
		if notifyMergeFailed {
			s.client.ProvisionalUserMergeCompleted(false)
		}
		s.signInMu.Lock()
		if s.signInGen == signInGen {
			s.signingIn = false
			s.markReadyLocked()
		}
		s.signInMu.Unlock()
		if callback != nil {
			callback(false)
		}
	}

	s.client.Authorize(authArgs, func(arg0 *discord.ClientResult, code, redirectURI string) {
		if arg0 == nil || !arg0.Successful() {
			var errCode int32
			if arg0 != nil {
				errCode = arg0.ErrorCode()
			}
			slog.Warn("Failed to authorize Discord client", "error", errCode)
			failSignIn(wasProvisional)
			return
		}
		s.signInMu.Lock()
		stale := s.signInGen != signInGen
		s.signInMu.Unlock()
		if stale {
			if wasProvisional {
				s.client.ProvisionalUserMergeCompleted(false)
			}
			if callback != nil {
				callback(false)
			}
			return
		}

		verifier := codeVerifier.Verifier()
		appID := s.client.GetApplicationId()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), discordTokenExchangeTimeout)
			defer cancel()
			res, err := broker.ExchangeDiscordCode(ctx, commonrest.AuthDiscordTokenRequest{
				Code:             code,
				CodeVerifier:     verifier,
				RedirectURI:      redirectURI,
				MergeProvisional: wasProvisional,
			})
			if err != nil {
				slog.Warn("Failed to exchange Discord authorization code via server broker", "error", err)
				failSignIn(wasProvisional)
				return
			}

			s.signInMu.Lock()
			if s.signInGen != signInGen {
				s.signInMu.Unlock()
				if res.Merged {
					s.client.ProvisionalUserMergeCompleted(false)
				}
				if callback != nil {
					callback(false)
				}
				return
			}
			s.signInMu.Unlock()

			creds := &discordCredentials{
				ClientID:     appID,
				AccessToken:  res.AccessToken,
				RefreshToken: res.RefreshToken,
				TokenType:    discord.AuthorizationTokenTypeBearer,
				ExpiresAt:    res.ExpiresAt.Unix(),
			}
			if err := s.saveCredentials(creds); err != nil {
				slog.Error("Failed to save Discord credentials", "error", err)
			}
			s.loginWithCredentials(creds, res.Merged, func(success bool) {
				s.signInMu.Lock()
				if s.signInGen == signInGen {
					s.signingIn = false
				}
				if !success {
					s.markReadyLocked()
				}
				s.signInMu.Unlock()
				if callback != nil {
					callback(success)
				}
			})
		}()
	})
	return true
}

func (s *DiscordService) AbortSignIn() {
	s.client.AbortAuthorize()
	s.signInMu.Lock()
	s.signInGen++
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

	broker := s.tokenBroker()
	if broker == nil {
		s.loginWithCredentials(creds, false, callbacks...)
		return
	}

	s.signInMu.Lock()
	startGen := s.authGen
	s.signInMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), discordTokenRefreshTimeout)
		defer cancel()

		expiring := creds.ExpiresAt > 0 && time.Now().Unix() >= creds.ExpiresAt-discordRefreshLeadSeconds
		needsServerSync := false
		if !expiring {
			if me, meErr := broker.GetAuthMe(ctx); meErr == nil && me != nil && strings.TrimSpace(me.DiscordUserID) == "" {
				slog.Info("Stored Discord token is not linked on current server; refreshing via server broker to synchronize identity")
				needsServerSync = true
			}
		}

		if expiring || needsServerSync {
			if creds.RefreshToken == "" {
				slog.Warn("Stored Discord token requires server sync/refresh but has no refresh token")
				if expiring {
					for _, callback := range callbacks {
						callback(false)
					}
					return
				}
			} else {
				res, err := broker.RefreshDiscordToken(ctx, creds.RefreshToken)
				if err != nil {
					slog.Warn("Failed to refresh stored Discord token via server broker", "error", err)
					if isPermanentTokenError(err) {
						if clearErr := s.clearCredentials(); clearErr != nil {
							slog.Warn("Failed to clear rejected Discord credentials", "error", clearErr)
						}
						for _, callback := range callbacks {
							callback(false)
						}
						return
					}
					if expiring {
						for _, callback := range callbacks {
							callback(false)
						}
						return
					}
					// Token is still valid locally and failure was transient while only syncing
					// server identity: continue full login and retry server sync in background.
					s.signInMu.Lock()
					stale := s.authGen != startGen
					s.signInMu.Unlock()
					if stale {
						for _, callback := range callbacks {
							callback(false)
						}
						return
					}
					syncCreds := *creds
					allCallbacks := make([]func(bool), 0, len(callbacks)+1)
					allCallbacks = append(allCallbacks, callbacks...)
					allCallbacks = append(allCallbacks, func(loggedIn bool) {
						if loggedIn {
							s.scheduleServerCredentialSync(syncCreds)
						}
					})
					s.loginWithCredentials(creds, false, allCallbacks...)
					return
				}
				s.signInMu.Lock()
				stale := s.authGen != startGen
				s.signInMu.Unlock()
				if stale {
					for _, callback := range callbacks {
						callback(false)
					}
					return
				}
				updated := &discordCredentials{
					ClientID:     creds.ClientID,
					AccessToken:  res.AccessToken,
					RefreshToken: res.RefreshToken,
					TokenType:    discord.AuthorizationTokenTypeBearer,
					ExpiresAt:    res.ExpiresAt.Unix(),
				}
				if saveErr := s.saveCredentials(updated); saveErr != nil {
					slog.Error("Failed to save refreshed Discord credentials", "error", saveErr)
				}
				s.loginWithCredentials(updated, false, callbacks...)
				return
			}
		}

		s.signInMu.Lock()
		stale := s.authGen != startGen
		s.signInMu.Unlock()
		if stale {
			for _, callback := range callbacks {
				callback(false)
			}
			return
		}
		s.loginWithCredentials(creds, false, callbacks...)
	}()
}

var serverCredentialSyncBackoffs = []time.Duration{
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

func (s *DiscordService) scheduleServerCredentialSync(creds discordCredentials) {
	if creds.RefreshToken == "" {
		return
	}
	s.signInMu.Lock()
	if !s.loggedIn || s.provisional || s.broker == nil {
		s.signInMu.Unlock()
		return
	}
	gen := s.authGen
	s.signInMu.Unlock()

	go func() {
		for _, delay := range serverCredentialSyncBackoffs {
			time.Sleep(delay)

			s.signInMu.Lock()
			if s.authGen != gen || !s.loggedIn || s.provisional || s.broker == nil {
				s.signInMu.Unlock()
				return
			}
			broker := s.broker
			s.signInMu.Unlock()

			ctx, cancel := context.WithTimeout(context.Background(), discordTokenRefreshTimeout)
			res, err := broker.RefreshDiscordToken(ctx, creds.RefreshToken)
			cancel()
			if err != nil {
				slog.Warn("Background Discord server credential sync failed", "error", err)
				if isPermanentTokenError(err) {
					return
				}
				continue
			}

			s.signInMu.Lock()
			if s.authGen != gen || !s.loggedIn || s.provisional {
				s.signInMu.Unlock()
				return
			}
			s.signInMu.Unlock()

			updated := &discordCredentials{
				ClientID:     creds.ClientID,
				AccessToken:  res.AccessToken,
				RefreshToken: res.RefreshToken,
				TokenType:    discord.AuthorizationTokenTypeBearer,
				ExpiresAt:    res.ExpiresAt.Unix(),
			}
			if saveErr := s.saveCredentials(updated); saveErr != nil {
				slog.Error("Failed to save synced Discord credentials", "error", saveErr)
			}
			if s.client != nil {
				s.client.UpdateToken(discord.AuthorizationTokenTypeBearer, updated.AccessToken, func(updRes *discord.ClientResult) {
					if updRes == nil || !updRes.Successful() {
						var code int32
						if updRes != nil {
							code = updRes.ErrorCode()
						}
						slog.Warn("Failed to apply synced Discord token", "error", code)
					}
				})
			}
			slog.Info("Synchronized stored Discord credentials with server")
			return
		}
	}()
}

func (s *DiscordService) loginWithCredentials(creds *discordCredentials, mergedProvisional bool, callbacks ...func(bool)) {
	s.client.UpdateToken(discord.AuthorizationTokenTypeBearer, creds.AccessToken, func(result *discord.ClientResult) {
		ok := result != nil && result.Successful()
		if mergedProvisional {
			s.client.ProvisionalUserMergeCompleted(ok)
		}
		if !ok {
			var errCode int32
			if result != nil {
				errCode = result.ErrorCode()
			}
			slog.Warn("Failed to update Discord token", "error", errCode)
			s.signInMu.Lock()
			s.authGen++
			s.loggedIn = false
			s.provisional = false
			s.cachedUserID = 0
			s.signInMu.Unlock()
			for _, callback := range callbacks {
				callback(false)
			}
			return
		}
		s.signInMu.Lock()
		s.authGen++
		gen := s.authGen
		s.loggedIn = true
		s.provisional = false
		s.cachedUserID = 0
		currentCreds := *creds
		s.signInMu.Unlock()

		s.client.SetTokenExpirationCallback(func() {
			s.signInMu.Lock()
			if s.authGen != gen || !s.loggedIn || s.provisional {
				s.signInMu.Unlock()
				return
			}
			refreshTok := currentCreds.RefreshToken
			broker := s.broker
			s.signInMu.Unlock()

			if broker == nil || refreshTok == "" {
				slog.Warn("Cannot refresh expiring Discord token: broker or refresh token unavailable")
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), discordTokenRefreshTimeout)
				defer cancel()
				res, err := broker.RefreshDiscordToken(ctx, refreshTok)
				if err != nil {
					slog.Warn("Failed to refresh Discord token via server broker", "error", err)
					s.signInMu.Lock()
					if s.authGen == gen && !s.provisional {
						s.loggedIn = false
					}
					s.signInMu.Unlock()
					return
				}
				s.signInMu.Lock()
				if s.authGen != gen || s.provisional {
					s.signInMu.Unlock()
					return
				}
				currentCreds.AccessToken = res.AccessToken
				currentCreds.RefreshToken = res.RefreshToken
				currentCreds.TokenType = discord.AuthorizationTokenTypeBearer
				currentCreds.ExpiresAt = res.ExpiresAt.Unix()
				updated := currentCreds
				s.loggedIn = true
				s.signInMu.Unlock()

				if err := s.saveCredentials(&updated); err != nil {
					slog.Error("Failed to save updated Discord credentials", "error", err)
				}
				s.client.UpdateToken(discord.AuthorizationTokenTypeBearer, updated.AccessToken, func(updRes *discord.ClientResult) {
					if updRes == nil || !updRes.Successful() {
						var code int32
						if updRes != nil {
							code = updRes.ErrorCode()
						}
						slog.Warn("Failed to apply refreshed Discord token", "error", code)
					}
				})
			}()
		})
		slog.Info("Successfully logged in to Discord")
		s.client.Connect()
		for _, callback := range callbacks {
			callback(true)
		}
	})
}

func (s *DiscordService) connectProvisional() {
	s.signInMu.Lock()
	broker := s.broker
	if broker == nil || s.signingIn || s.loggedIn {
		s.signInMu.Unlock()
		if !s.signingIn && !s.loggedIn {
			s.markReady()
		}
		return
	}
	startGen := s.authGen
	s.signInMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), discordProvisionalTimeout)
		defer cancel()
		resp, err := broker.IssueDiscordProvisionalToken(ctx)
		if err != nil {
			slog.Info("Provisional Discord token unavailable; remaining in guest mode", "error", err)
			s.markReady()
			return
		}
		s.signInMu.Lock()
		if s.authGen != startGen || s.signingIn || s.loggedIn {
			s.signInMu.Unlock()
			return
		}
		s.signInMu.Unlock()

		s.client.UpdateToken(discord.AuthorizationTokenTypeBearer, resp.AccessToken, func(result *discord.ClientResult) {
			if result == nil || !result.Successful() {
				var errCode int32
				if result != nil {
					errCode = result.ErrorCode()
				}
				slog.Warn("Failed to update provisional Discord token", "error", errCode)
				s.markReady()
				return
			}
			s.signInMu.Lock()
			if s.authGen != startGen || s.signingIn || s.loggedIn {
				s.signInMu.Unlock()
				return
			}
			s.authGen++
			gen := s.authGen
			s.loggedIn = true
			s.provisional = true
			s.cachedUserID = 0
			s.signInMu.Unlock()

			s.client.SetTokenExpirationCallback(func() {
				s.signInMu.Lock()
				if s.authGen != gen || !s.loggedIn || !s.provisional {
					s.signInMu.Unlock()
					return
				}
				b := s.broker
				s.signInMu.Unlock()
				if b == nil {
					return
				}
				go func() {
					rCtx, rCancel := context.WithTimeout(context.Background(), discordProvisionalTimeout)
					defer rCancel()
					renewed, rErr := b.IssueDiscordProvisionalToken(rCtx)
					if rErr != nil {
						slog.Warn("Failed to renew provisional Discord token", "error", rErr)
						s.signInMu.Lock()
						stillProv := s.authGen == gen && s.provisional
						if stillProv {
							s.loggedIn = false
							s.provisional = false
						}
						s.signInMu.Unlock()
						if stillProv {
							s.client.Disconnect()
						}
						return
					}
					s.signInMu.Lock()
					if s.authGen != gen || !s.provisional {
						s.signInMu.Unlock()
						return
					}
					s.signInMu.Unlock()
					s.client.UpdateToken(discord.AuthorizationTokenTypeBearer, renewed.AccessToken, func(updRes *discord.ClientResult) {
						if updRes == nil || !updRes.Successful() {
							var code int32
							if updRes != nil {
								code = updRes.ErrorCode()
							}
							slog.Warn("Failed to apply renewed provisional Discord token", "error", code)
						}
					})
				}()
			})
			slog.Info("Connecting to Discord with server-issued provisional account")
			s.client.Connect()
		})
	}()
}

func (s *DiscordService) Logout() {
	creds, hasCreds := s.loadCredentials()

	s.signInMu.Lock()
	wasSigningIn := s.signingIn
	s.authGen++
	s.signInGen++
	logoutGen := s.authGen
	s.signingIn = false
	s.loggedIn = false
	s.provisional = false
	s.clientReady = false
	s.cachedUserID = 0
	if wasSigningIn {
		s.markReadyLocked()
	}
	broker := s.broker
	var logoutCbs []func()
	if len(s.logoutCallbacks) > 0 {
		logoutCbs = make([]func(), 0, len(s.logoutCallbacks))
		for _, cb := range s.logoutCallbacks {
			logoutCbs = append(logoutCbs, cb)
		}
	}
	s.signInMu.Unlock()

	if wasSigningIn && s.client != nil {
		s.client.AbortAuthorize()
	}

	if s.voice != nil {
		s.voice.EndAllCalls()
	}
	s.lobbyMu.Lock()
	s.activeLobbyID = 0
	s.lobbyMu.Unlock()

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

	if hasCreds && broker != nil && s.client != nil {
		tokenToRevoke := creds.RefreshToken
		if tokenToRevoke == "" {
			tokenToRevoke = creds.AccessToken
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), discordTokenRevokeTimeout)
			defer cancel()
			if err := broker.RevokeDiscordToken(ctx, tokenToRevoke); err != nil {
				slog.Warn("Failed to revoke Discord token via server broker", "error", err)
			} else {
				slog.Info("Successfully revoked Discord token")
			}
			s.signInMu.Lock()
			stillLoggedOut := s.authGen == logoutGen && !s.loggedIn
			s.signInMu.Unlock()
			if stillLoggedOut {
				s.client.Disconnect()
			}
		}()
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
