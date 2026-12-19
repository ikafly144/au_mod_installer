package profile

import (
	"maps"
	"slices"
	"strings"
	"time"

	"uuid"

	"github.com/ikafly144/au_mod_installer/pkg/modmgr"
)

type Profile struct {
	ID             uuid.UUID                    `json:"id"`
	Name           string                       `json:"name"`
	Author         string                       `json:"author"`
	Description    string                       `json:"description,omitempty"`
	ModVersions    map[string]modmgr.ModVersion `json:"mod_versions,omitempty"`
	LobbyUtils     *bool                        `json:"lobby_utils,omitempty"`
	UpdatedAt      time.Time                    `json:"updated_at"`
	PlayDurationNS int64                        `json:"play_duration_ns,omitzero"`
	LastLaunchedAt time.Time                    `json:"last_launched_at"`
}

const SharedProfileVersion = "1"

type SharedProfile struct {
	ID              uuid.UUID         `json:"id"`
	Name            string            `json:"name"`
	Author          string            `json:"author"`
	Description     string            `json:"description,omitempty"`
	ModVersions     map[string]string `json:"mod_versions,omitempty"` // map of mod ID to version ID
	LobbyUtils      *bool             `json:"lobby_utils,omitempty"`
	LauncherVersion string            `json:"launcher_version,omitempty"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

func (p *Profile) Versions() []modmgr.ModVersion {
	versions := make([]modmgr.ModVersion, 0, len(p.ModVersions))
	for _, v := range p.ModVersions {
		versions = append(versions, v)
	}
	slices.SortFunc(versions, func(a, b modmgr.ModVersion) int {
		return strings.Compare(a.ModID, b.ModID)
	})
	return versions
}

func (p *Profile) AddModVersion(version modmgr.ModVersion) {
	if p.ModVersions == nil {
		p.ModVersions = make(map[string]modmgr.ModVersion)
	}
	p.ModVersions[version.ModID] = version
}

func (p *Profile) RemoveModVersion(modID string) {
	delete(p.ModVersions, modID)
}

func (p *Profile) IsLobbyUtilsEnabled() bool {
	if p == nil {
		return false
	}
	if p.LobbyUtils != nil {
		return *p.LobbyUtils
	}
	if _, ok := p.ModVersions[modmgr.ModIDLobbyUtils]; ok {
		return true
	}
	return len(p.ModVersions) > 0
}

func (p *Profile) SetLobbyUtilsEnabled(enabled bool) {
	v := enabled
	p.LobbyUtils = &v
}

// NormalizeBundledMods migrates a legacy lobby-utils ModVersion entry into the
// LobbyUtils toggle flag and removes it from ModVersions. Returns true if changed.
func (p *Profile) NormalizeBundledMods() bool {
	if p == nil {
		return false
	}
	if _, ok := p.ModVersions[modmgr.ModIDLobbyUtils]; !ok {
		return false
	}
	if p.LobbyUtils == nil {
		p.SetLobbyUtilsEnabled(true)
	}
	delete(p.ModVersions, modmgr.ModIDLobbyUtils)
	return true
}

func (p *Profile) MakeShared() SharedProfile {
	enabled := p.IsLobbyUtilsEnabled()
	if p.LobbyUtils != nil {
		enabled = *p.LobbyUtils
	}
	shared := SharedProfile{
		ID:          p.ID,
		Name:        p.Name,
		Author:      p.Author,
		Description: p.Description,
		LobbyUtils:  &enabled,
		UpdatedAt:   p.UpdatedAt,
		ModVersions: make(map[string]string, len(p.ModVersions)),
	}

	for modID, version := range p.ModVersions {
		if modID == modmgr.ModIDLobbyUtils {
			continue
		}
		shared.ModVersions[modID] = version.VersionID
	}

	return shared
}

// MatchesSharedModVersions checks if the profile's mod versions match the shared profile's mod versions.
// Bundled lobby-utils entries are ignored on both sides for compatibility with legacy launchers.
func (p *Profile) MatchesSharedModVersions(shared SharedProfile) bool {
	if p == nil {
		return false
	}
	localCount := 0
	for modID := range p.ModVersions {
		if modID == modmgr.ModIDLobbyUtils {
			continue
		}
		localCount++
	}
	sharedCount := 0
	for modID, versionID := range shared.ModVersions {
		if modID == modmgr.ModIDLobbyUtils {
			continue
		}
		sharedCount++
		v, ok := p.ModVersions[modID]
		if !ok || v.VersionID != versionID {
			return false
		}
	}
	return localCount == sharedCount
}

// MatchesShared checks if the profile ID, mod versions, and explicit LobbyUtils toggle match the shared profile.
func (p *Profile) MatchesShared(shared SharedProfile) bool {
	if p == nil || p.ID != shared.ID {
		return false
	}
	if !p.MatchesSharedModVersions(shared) {
		return false
	}
	if shared.LobbyUtils != nil && p.IsLobbyUtilsEnabled() != *shared.LobbyUtils {
		return false
	}
	return true
}

func (p *Profile) PlayDuration() time.Duration {
	return time.Duration(p.PlayDurationNS)
}

func (p *Profile) AddPlayDuration(d time.Duration) {
	if d <= 0 {
		return
	}
	p.PlayDurationNS += int64(d)
}

func (p *Profile) Clone() Profile {
	copy := *p
	if p.ModVersions != nil {
		copy.ModVersions = make(map[string]modmgr.ModVersion, len(p.ModVersions))
		maps.Copy(copy.ModVersions, p.ModVersions)
	}
	if p.LobbyUtils != nil {
		v := *p.LobbyUtils
		copy.LobbyUtils = &v
	}
	return copy
}
