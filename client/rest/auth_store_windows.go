//go:build windows

package rest

import (
	"encoding/json/v2"
	"fmt"

	"github.com/danieljoos/wincred"
)

type wincredAccountStore struct {
	key string
}

// NewDefaultCredentialStore returns the Windows Credential Manager-backed store scoped to serverURL.
func NewDefaultCredentialStore(serverURL string) AccountCredentialStore {
	return &wincredAccountStore{key: CredentialStoreKey(serverURL)}
}

func (s *wincredAccountStore) Load() (*AccountCredentials, bool) {
	cred, err := wincred.GetGenericCredential(s.key)
	if err != nil {
		return nil, false
	}
	var out AccountCredentials
	if err := json.Unmarshal(cred.CredentialBlob, &out); err != nil || out.RefreshToken == "" {
		return nil, false
	}
	return &out, true
}

func (s *wincredAccountStore) Save(creds *AccountCredentials) error {
	if creds == nil {
		return fmt.Errorf("account credentials must not be nil")
	}
	blob, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	cred, err := wincred.GetGenericCredential(s.key)
	if err != nil {
		cred = wincred.NewGenericCredential(s.key)
	}
	cred.CredentialBlob = blob
	cred.Persist = wincred.PersistLocalMachine
	return cred.Write()
}

func (s *wincredAccountStore) Clear() error {
	cred, err := wincred.GetGenericCredential(s.key)
	if err != nil {
		return nil
	}
	return cred.Delete()
}
