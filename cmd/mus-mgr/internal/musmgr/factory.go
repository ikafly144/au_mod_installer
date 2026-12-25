package musmgr

import "fmt"

type commandFactory struct {
	apiURL *string
	token  *string
}

func newCommandFactory(apiURL, token *string) *commandFactory {
	return &commandFactory{apiURL: apiURL, token: token}
}

func (f *commandFactory) newClient() (*apiClient, error) {
	if f == nil || f.apiURL == nil || *f.apiURL == "" {
		return nil, fmt.Errorf("api-url not set (use --api-url or MUS_API_URL)")
	}
	if f.token == nil || *f.token == "" {
		return nil, fmt.Errorf("token not set (use --token or MUS_API_TOKEN)")
	}
	return newAPIClient(*f.apiURL, *f.token)
}
