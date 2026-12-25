package musmgr

import (
	"fmt"
	"io"
	"os"
	"strings"
)

type commandFactory struct {
	apiURL        *string
	token         *string
	tokenFile     *string
	stdinFn       func() io.Reader
	resolvedToken string
	tokenLoaded   bool
}

func newCommandFactory(apiURL, token, tokenFile *string, stdinFn func() io.Reader) *commandFactory {
	return &commandFactory{
		apiURL:    apiURL,
		token:     token,
		tokenFile: tokenFile,
		stdinFn:   stdinFn,
	}
}

func resolveAdminAPIURL(explicitURL string) string {
	if trimmed := strings.TrimSpace(explicitURL); trimmed != "" {
		return trimmed
	}
	if derived, ok := deriveLocalAdminAPIURL(os.Getenv("ADMIN_ADDR"), os.Getenv("PATH_PREFIX")); ok {
		return derived
	}
	return ""
}

func (f *commandFactory) resolveToken() (string, error) {
	if f == nil {
		return "", fmt.Errorf("token not set (use --token / MUS_API_TOKEN or --token-file / MUS_API_TOKEN_FILE)")
	}
	if f.token != nil && strings.TrimSpace(*f.token) != "" {
		return strings.TrimSpace(*f.token), nil
	}
	if f.tokenFile != nil && strings.TrimSpace(*f.tokenFile) != "" {
		if !f.tokenLoaded {
			var stdin io.Reader
			if f.stdinFn != nil {
				stdin = f.stdinFn()
			}
			tok, err := readTokenFile(*f.tokenFile, stdin)
			if err != nil {
				return "", err
			}
			f.resolvedToken = tok
			f.tokenLoaded = true
		}
		return f.resolvedToken, nil
	}
	return "", fmt.Errorf("token not set (use --token / MUS_API_TOKEN or --token-file / MUS_API_TOKEN_FILE)")
}

func (f *commandFactory) newClient() (*apiClient, error) {
	var explicitURL string
	if f != nil && f.apiURL != nil {
		explicitURL = *f.apiURL
	}
	apiURL := resolveAdminAPIURL(explicitURL)
	if apiURL == "" {
		return nil, fmt.Errorf("api-url not set (use --api-url / MUS_API_URL, or enable loopback ADMIN_ADDR)")
	}
	token, err := f.resolveToken()
	if err != nil {
		return nil, err
	}
	return newAPIClient(apiURL, token)
}
