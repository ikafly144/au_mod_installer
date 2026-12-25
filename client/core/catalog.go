package core

import (
	"fmt"

	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

// Mod retrieves metadata for a single mod by ID.
func (a *App) Mod(id string) (*modmgr.Mod, error) {
	return a.Rest.GetMod(id)
}

// ModVersion retrieves metadata for a specific mod version (or the latest version when versionID is empty).
func (a *App) ModVersion(modID, versionID string) (*modmgr.ModVersion, error) {
	if versionID == "" {
		mod, err := a.Mod(modID)
		if err != nil {
			return nil, err
		}
		if mod.LatestVersionID == "" {
			return nil, fmt.Errorf("mod %s has no latest version", modID)
		}
		versionID = mod.LatestVersionID
	}
	return a.Rest.GetModVersion(modID, versionID)
}
