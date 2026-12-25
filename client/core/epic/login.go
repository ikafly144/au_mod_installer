package epic

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ikafly144/au_mod_installer/v2/client/platform/webview"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
)

// ErrCodeVerificationFailed indicates the Epic auth code could not be exchanged for a session.
var ErrCodeVerificationFailed = errors.New("epic auth code verification failed")

var exchangeCodePattern = regexp.MustCompile(`(?i)\b[a-f0-9]{32}\b`)

// ParseCodeFromClipboard extracts an Epic authorization/exchange code from clipboard JSON, URL, or raw text.
func ParseCodeFromClipboard(content string) (string, bool) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", false
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(content), &payload); err == nil {
		for _, key := range []string{"exchange_code", "code", "authorization_code", "authorizationCode"} {
			value, ok := payload[key].(string)
			if !ok {
				continue
			}
			value = strings.TrimSpace(value)
			if value != "" {
				return value, true
			}
		}
	}

	if u, err := url.Parse(content); err == nil {
		for _, key := range []string{"exchange_code", "code", "authorization_code"} {
			value := strings.TrimSpace(u.Query().Get(key))
			if value != "" {
				return value, true
			}
		}
	}

	if code := exchangeCodePattern.FindString(content); code != "" {
		return code, true
	}
	return "", false
}

// Service coordinates Epic Games authentication and session persistence.
type Service struct {
	api      *aumgr.EpicApi
	sessions *aumgr.EpicSessionManager
}

// New constructs a new Epic login Service.
func New(api *aumgr.EpicApi, sessions *aumgr.EpicSessionManager) *Service {
	return &Service{api: api, sessions: sessions}
}

// AuthURL returns the Epic Games OAuth authorization URL.
func (s *Service) AuthURL() string {
	return s.api.GetAuthUrl()
}

// HasValidSession reports whether a valid cached Epic session exists.
func (s *Service) HasValidSession() bool {
	if s == nil || s.sessions == nil {
		return false
	}
	_, err := s.sessions.GetValidSession(s.api)
	return err == nil
}

// StartWebViewLogin opens the embedded WebView2 login flow for AuthURL.
func (s *Service) StartWebViewLogin() (<-chan string, <-chan error, func()) {
	return webview.StartEpicWebView2Login(s.AuthURL())
}

// CompleteLoginWithCode exchanges code for an Epic session and persists it.
// Exchange errors wrap ErrCodeVerificationFailed so callers can allow retry.
func (s *Service) CompleteLoginWithCode(code string) error {
	session, err := s.api.LoginWithCode(code)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCodeVerificationFailed, err)
	}
	if err := s.sessions.Save(session); err != nil {
		return fmt.Errorf("failed to save epic session: %w", err)
	}
	return nil
}
