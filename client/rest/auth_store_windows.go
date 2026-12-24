//go:build windows

package rest

import (
	"encoding/json/v2"
	"fmt"

	"github.com/danieljoos/wincred"
)

const accountCredentialsKey = "au_mod_installer_account"

type wincredAccountStore struct{}

// NewDefaultCredentialStore returns the Windows Credential Manager-backed store.
func NewDefaultCredentialStore() AccountCredentialStore {
	return &wincredAccountStore{}
}

func (*wincredAccountStore) Load() (*AccountCredentials, bool) {
	cred, err := wincred.GetGenericCredential(accountCredentialsKey)
	if err != nil {
		return nil, false
	}
	var out AccountCredentials
	if err := json.Unmarshal(cred.CredentialBlob, &out); err != nil || out.RefreshToken == "" {
		return nil, false
	}
	return &out, true
}

func (*wincredAccountStore) Save(creds *AccountCredentials) error {
	if creds == nil {
		return fmt.Errorf("account credentials must not be nil")
	}
	blob, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	cred, err := wincred.GetGenericCredential(accountCredentialsKey)
	if err != nil {
		cred = wincred.NewGenericCredential(accountCredentialsKey)
	}
	cred.CredentialBlob = blob
	cred.Persist = wincred.PersistLocalMachine
	return cred.Write()
}

func (*wincredAccountStore) Clear() error {
	cred, err := wincred.GetGenericCredential(accountCredentialsKey)
	if err != nil {
		return nil
	}
	return cred.Delete()
}
