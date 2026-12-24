//go:build windows

package rest

import (
	"encoding/json/v2"
	"errors"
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

func (s *wincredAccountStore) Load() (*AccountCredentials, error) {
	cred, err := wincred.GetGenericCredential(s.key)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil, ErrCredentialsNotFound
		}
		return nil, fmt.Errorf("read account credentials from credential manager: %w", err)
	}
	var out AccountCredentials
	if err := json.Unmarshal(cred.CredentialBlob, &out); err != nil {
		return nil, fmt.Errorf("decode account credentials: %w", err)
	}
	if out.RefreshToken == "" {
		return nil, fmt.Errorf("stored account credentials missing refresh token")
	}
	return &out, nil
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
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil
		}
		return fmt.Errorf("read account credentials before clear: %w", err)
	}
	return cred.Delete()
}
