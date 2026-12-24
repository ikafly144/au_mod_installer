//go:build !windows

package rest

// NewDefaultCredentialStore returns an in-memory credential store on non-Windows platforms.
func NewDefaultCredentialStore() AccountCredentialStore {
	return NewMemoryCredentialStore()
}
