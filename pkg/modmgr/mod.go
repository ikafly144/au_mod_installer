package modmgr

import (
	"iter"
	"log/slog"
	"slices"

	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/aumgr"
)

type Mod struct {
	model.ModDetails
}

type ModType string

const (
	ModTypeMod     ModType = "mod"
	ModTypeLibrary ModType = "library"
	// Deprecated: should not be used anymore
	// ModPack will be represented as profile.Profile now
	ModTypeModPack ModType = "modpack"
)

const (
	ModIDLobbyUtils = "lobby-utils"
	ModIDBepInEx    = "bepinex"

	FeatureDirectJoin     = "direct_join"
	FeatureProximityVoice = "proximity_voice"
)

func (mt ModType) IsVisible() bool {
	switch mt {
	case ModTypeMod, ModTypeModPack:
		return true
	default:
		return false
	}
}

type ModVersion struct {
	model.ModVersionDetails
}

// Deprecated: use model.ModVersionDependency instead
type ModDependency struct {
	ID      string            `json:"id"`
	Version string            `json:"version,omitempty"`
	Type    ModDependencyType `json:"type"`
}

type ModDependencyType = model.DependencyType

const (
	ModDependencyTypeRequired ModDependencyType = model.DependencyTypeRequired
	ModDependencyTypeOptional ModDependencyType = model.DependencyTypeOptional
	ModDependencyTypeConflict ModDependencyType = model.DependencyTypeConflict
	ModDependencyTypeEmbedded ModDependencyType = model.DependencyTypeEmbedded
)

// Deprecated: use profile.Profile to represent mod packs now
type ModPack struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
}

func (m ModVersion) IsCompatible(launcherType aumgr.LauncherType, binaryType aumgr.BinaryType, gameVersion string) bool {
	if m.CompatibleFilesCount(binaryType) == 0 && len(m.Files) > 0 {
		return false
	}
	// Check game version compatibility
	supported := slices.Contains(m.GameVersions, gameVersion)
	return supported || len(m.GameVersions) == 0
}

func (m ModVersion) CompatibleFilesCount(binaryType aumgr.BinaryType) int {
	var count int
	for _, file := range m.Files {
		if binaryType.IsCompatibleWith(file.TargetPlatform) {
			count++
		}
	}
	return count
}

func (m ModVersion) Downloads(binaryType aumgr.BinaryType) iter.Seq[model.ModVersionFile] {
	return func(yield func(model.ModVersionFile) bool) {
		for _, file := range m.Files {
			if binaryType.IsCompatibleWith(file.TargetPlatform) {
				if !yield(file) {
					return
				}
			} else {
				slog.Info("Skipping incompatible file", "file", file, "binaryType", binaryType)
			}
		}
	}
}

func (m ModVersion) HasFeature(feature string) bool {
	if m.Features == nil {
		return false
	}
	value, ok := m.Features[feature]
	if !ok {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return v != "" && v != "false" && v != "0"
	default:
		return true
	}
}
