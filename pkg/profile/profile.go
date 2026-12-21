package profile

import (
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"
	"time"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

const (
	SharedProfileSchemaV1 = 1
	SharedProfileSchemaV2 = 2
	SharedProfileVersion  = "2"
)

type ProfileFeature string

const (
	FeatureLauncherFeatures ProfileFeature = "launcher_features"
)

// NormalizeFeatures trims, deduplicates, and sorts feature flags into a non-nil slice.
func NormalizeFeatures(features []ProfileFeature) []ProfileFeature {
	if len(features) == 0 {
		return []ProfileFeature{}
	}
	out := make([]ProfileFeature, 0, len(features))
	for _, f := range features {
		trimmed := ProfileFeature(strings.TrimSpace(string(f)))
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return []ProfileFeature{}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type Profile struct {
	ID             uuid.UUID                    `json:"id"`
	Name           string                       `json:"name"`
	Author         string                       `json:"author"`
	Description    string                       `json:"description,omitempty"`
	ModVersions    map[string]modmgr.ModVersion `json:"mod_versions,omitempty"`
	Features       []ProfileFeature             `json:"features,omitzero"`
	UpdatedAt      time.Time                    `json:"updated_at"`
	PlayDurationNS int64                        `json:"play_duration_ns,omitzero"`
	LastLaunchedAt time.Time                    `json:"last_launched_at"`
}

type SharedProfile struct {
	SchemaVersion   int               `json:"-"`
	ID              uuid.UUID         `json:"id"`
	Name            string            `json:"name"`
	Author          string            `json:"author"`
	Description     string            `json:"description,omitempty"`
	ModVersions     map[string]string `json:"mod_versions,omitempty"` // map of mod ID to version ID
	Features        []ProfileFeature  `json:"features,omitempty"`
	LauncherVersion string            `json:"launcher_version,omitempty"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

type sharedProfileV1 struct {
	ID          uuid.UUID         `json:"id"`
	Name        string            `json:"name"`
	Author      string            `json:"author"`
	Description string            `json:"description,omitempty"`
	ModVersions map[string]string `json:"mod_versions,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

func (s SharedProfile) HasFeature(feature ProfileFeature) bool {
	return slices.Contains(s.Features, feature)
}

func (s SharedProfile) IsLobbyUtilsEnabled() bool {
	return s.HasFeature(FeatureLauncherFeatures)
}

// DecodeSharedProfileV1 decodes a legacy v1 shared profile JSON document and migrates it
// to the v2 SharedProfile model. Presence of lobby-utils in mod_versions sets
// FeatureLauncherFeatures; absence explicitly produces an empty feature set.
func DecodeSharedProfileV1(data []byte) (*SharedProfile, error) {
	var v1 sharedProfileV1
	if err := json.Unmarshal(data, &v1); err != nil {
		return nil, err
	}
	_, hasLegacyLobbyUtils := v1.ModVersions[modmgr.ModIDLobbyUtils]
	var modVersions map[string]string
	for modID, versionID := range v1.ModVersions {
		if modID == modmgr.ModIDLobbyUtils {
			continue
		}
		if modVersions == nil {
			modVersions = make(map[string]string, len(v1.ModVersions))
		}
		modVersions[modID] = versionID
	}
	features := []ProfileFeature{}
	if hasLegacyLobbyUtils {
		features = []ProfileFeature{FeatureLauncherFeatures}
	}
	return &SharedProfile{
		SchemaVersion: SharedProfileSchemaV1,
		ID:            v1.ID,
		Name:          v1.Name,
		Author:        v1.Author,
		Description:   v1.Description,
		ModVersions:   modVersions,
		Features:      features,
		UpdatedAt:     v1.UpdatedAt,
	}, nil
}

// DecodeSharedProfileV2 decodes a v2 shared profile JSON document and normalizes its features.
func DecodeSharedProfileV2(data []byte) (*SharedProfile, error) {
	var shared SharedProfile
	if err := json.Unmarshal(data, &shared); err != nil {
		return nil, err
	}
	shared.SchemaVersion = SharedProfileSchemaV2
	shared.Features = NormalizeFeatures(shared.Features)
	delete(shared.ModVersions, modmgr.ModIDLobbyUtils)
	return &shared, nil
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

func (p *Profile) HasFeature(feature ProfileFeature) bool {
	if p == nil {
		return false
	}
	if p.Features != nil {
		return slices.Contains(p.Features, feature)
	}
	if feature == FeatureLauncherFeatures {
		if _, ok := p.ModVersions[modmgr.ModIDLobbyUtils]; ok {
			return true
		}
		return len(p.ModVersions) > 0
	}
	return false
}

func (p *Profile) SetFeature(feature ProfileFeature, enabled bool) {
	if p == nil {
		return
	}
	feature = ProfileFeature(strings.TrimSpace(string(feature)))
	if feature == "" {
		return
	}
	var current []ProfileFeature
	if p.Features != nil {
		current = slices.Clone(p.Features)
	} else if p.HasFeature(FeatureLauncherFeatures) {
		current = []ProfileFeature{FeatureLauncherFeatures}
	}
	if enabled {
		current = append(current, feature)
	} else {
		filtered := current[:0]
		for _, f := range current {
			if f != feature {
				filtered = append(filtered, f)
			}
		}
		current = filtered
	}
	p.Features = NormalizeFeatures(current)
}

func (p *Profile) SetFeatures(features []ProfileFeature) {
	if p == nil {
		return
	}
	p.Features = NormalizeFeatures(features)
}

func (p *Profile) effectiveFeatures() []ProfileFeature {
	if p == nil {
		return []ProfileFeature{}
	}
	if p.Features != nil {
		return NormalizeFeatures(p.Features)
	}
	if p.HasFeature(FeatureLauncherFeatures) {
		return []ProfileFeature{FeatureLauncherFeatures}
	}
	return []ProfileFeature{}
}

func (p *Profile) IsLobbyUtilsEnabled() bool {
	return p.HasFeature(FeatureLauncherFeatures)
}

func (p *Profile) SetLobbyUtilsEnabled(enabled bool) {
	p.SetFeature(FeatureLauncherFeatures, enabled)
}

// NormalizeBundledMods migrates a legacy lobby-utils ModVersion entry into the
// FeatureLauncherFeatures flag and removes it from ModVersions. Returns true if changed.
func (p *Profile) NormalizeBundledMods() bool {
	if p == nil {
		return false
	}
	if _, ok := p.ModVersions[modmgr.ModIDLobbyUtils]; !ok {
		return false
	}
	if p.Features == nil {
		p.SetFeature(FeatureLauncherFeatures, true)
	}
	delete(p.ModVersions, modmgr.ModIDLobbyUtils)
	return true
}

func (p *Profile) MakeShared() SharedProfile {
	shared := SharedProfile{
		SchemaVersion: SharedProfileSchemaV2,
		ID:            p.ID,
		Name:          p.Name,
		Author:        p.Author,
		Description:   p.Description,
		Features:      p.effectiveFeatures(),
		UpdatedAt:     p.UpdatedAt,
		ModVersions:   make(map[string]string, len(p.ModVersions)),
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

// MatchesShared checks if the profile ID, mod versions, and feature flags match the shared profile.
func (p *Profile) MatchesShared(shared SharedProfile) bool {
	if p == nil || p.ID != shared.ID {
		return false
	}
	if !p.MatchesSharedModVersions(shared) {
		return false
	}
	if shared.SchemaVersion != 0 || shared.Features != nil {
		if !slices.Equal(p.effectiveFeatures(), NormalizeFeatures(shared.Features)) {
			return false
		}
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
	if p.Features != nil {
		copy.Features = slices.Clone(p.Features)
	}
	return copy
}
